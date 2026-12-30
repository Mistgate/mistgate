package auth

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/buildinfo"
	"github.com/mistgate/mistgate/internal/panel/adminqr"
	"github.com/mistgate/mistgate/internal/panel/edition"
	"github.com/mistgate/mistgate/internal/panel/instance"
	"github.com/mistgate/mistgate/internal/panel/securitylimit"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// Handler returns the Connect path prefix (e.g. "/mistgate.admin.v1.AuthService/") and
// the handler. It does not check sessions itself: mount it behind RequireSession, which
// also covers every other service.
func (s *Service) Handler() (string, http.Handler) {
	return adminv1connect.NewAuthServiceHandler(s, connect.WithReadMaxBytes(64<<10))
}

func (s *Service) sessionToken(h http.Header) string {
	c, err := (&http.Request{Header: h}).Cookie(s.cookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

// HasSession reports whether r carries the cookie of a live admin session.
func (s *Service) HasSession(r *http.Request) bool {
	_, _, err := s.resolveSession(r.Context(), s.sessionToken(r.Header))
	return err == nil
}

var errUnauthenticated = connect.NewError(connect.CodeUnauthenticated, errors.New("not signed in"))

var authBucket = securitylimit.Bucket{Name: "auth", Burst: 10, Refill: 3 * time.Second}

// clientIP is the address of the client: the TCP peer, or the address a trusted proxy reports.
func (s *Service) clientIP(req connect.AnyRequest) netip.Addr {
	return s.trust.ClientIP(req.Peer().Addr, req.Header())
}

func (s *Service) rateLimited(ctx context.Context, req connect.AnyRequest) error {
	decision, err := s.lim.Take(ctx, authBucket, SourceKey(s.clientIP(req)))
	if err != nil || !decision.Allowed {
		return connect.NewError(connect.CodeResourceExhausted, errors.New("too many attempts, try again later"))
	}
	return nil
}

func ceremonyPutError(err error) error {
	if errors.Is(err, store.ErrAuthCeremonyLimit) {
		return connect.NewError(connect.CodeResourceExhausted, err)
	}
	return errInternal(err)
}

// waUser adapts an admin and its passkeys to webauthn.User.
type waUser struct {
	admin store.Admin
	creds []webauthn.Credential
}

func (u *waUser) WebAuthnID() []byte                         { return u.admin.UserHandle }
func (u *waUser) WebAuthnName() string                       { return u.admin.DisplayName }
func (u *waUser) WebAuthnDisplayName() string                { return u.admin.DisplayName }
func (u *waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func toCredential(p store.Passkey) webauthn.Credential {
	tr := make([]protocol.AuthenticatorTransport, len(p.Transports))
	for i, t := range p.Transports {
		tr[i] = protocol.AuthenticatorTransport(t)
	}
	return webauthn.Credential{
		ID:              p.CredentialID,
		PublicKey:       p.PublicKey,
		AttestationType: p.AttestationType,
		Transport:       tr,
		Flags:           webauthn.NewCredentialFlags(protocol.AuthenticatorFlags(p.Flags)),
		Authenticator:   webauthn.Authenticator{AAGUID: p.AAGUID, SignCount: p.SignCount},
	}
}

// Discoverable credentials and user verification are mandatory: sign-in has no username
// field, and a stolen security key alone must not open the panel. The server enforces
// the UV flag on the response because the ceremony records VerificationRequired.
var authSelection = protocol.AuthenticatorSelection{
	RequireResidentKey: protocol.ResidentKeyRequired(),
	ResidentKey:        protocol.ResidentKeyRequirementRequired,
	UserVerification:   protocol.VerificationRequired,
}

func toProtoAdmin(a store.Admin) *adminv1.Admin {
	role := adminv1.Role_ROLE_UNSPECIFIED
	switch a.Role {
	case store.RoleOwner:
		role = adminv1.Role_ROLE_OWNER
	case store.RoleHelper:
		role = adminv1.Role_ROLE_HELPER
	case store.RoleReadonly:
		role = adminv1.Role_ROLE_READONLY
	}
	return &adminv1.Admin{Id: a.ID, DisplayName: a.DisplayName, Role: role}
}

func errInternal(err error) error {
	return connect.NewError(connect.CodeInternal, errors.New("internal error")) // details went to slog
}

// GetLoginInfo is public: the brand, accent and language for the sign-in page and
// whether setup or the password form should be offered.
func (s *Service) GetLoginInfo(ctx context.Context, _ *connect.Request[adminv1.GetLoginInfoRequest]) (*connect.Response[adminv1.GetLoginInfoResponse], error) {
	set, err := instance.Load(ctx, s.st)
	if err != nil {
		s.log.Error("load instance settings", "err", err)
		return nil, errInternal(err)
	}
	n, err := s.st.AdminCount(ctx)
	if err != nil {
		s.log.Error("admin count", "err", err)
		return nil, errInternal(err)
	}
	pw, err := s.st.AnyPassword(ctx)
	if err != nil {
		s.log.Error("any password", "err", err)
		return nil, errInternal(err)
	}
	ts, err := loadTurnstile(ctx, s.st)
	if err != nil {
		s.log.Error("load turnstile settings", "err", err)
		return nil, errInternal(err)
	}
	resp := &adminv1.GetLoginInfoResponse{
		BrandHead: set.BrandHead, BrandTail: set.BrandTail, Accent: set.Accent, Language: set.Language,
		HasLogo: set.LogoSVG != "", SetupOpen: n == 0, PasswordLogin: pw && s.vault != nil,
	}
	if ts.Enabled {
		resp.TurnstileEnabled, resp.TurnstileSiteKey = true, ts.SiteKey
	}
	return connect.NewResponse(resp), nil
}

// BeginSetup starts creating the first admin: a passkey registration, or (method
// PASSWORD) a password + TOTP enrolment. options_json is the bare
// PublicKeyCredentialCreationOptionsJSON (no "publicKey" wrapper).
func (s *Service) BeginSetup(ctx context.Context, req *connect.Request[adminv1.BeginSetupRequest]) (*connect.Response[adminv1.BeginSetupResponse], error) {
	if err := s.rateLimited(ctx, req); err != nil {
		return nil, err
	}
	if err := s.checkTurnstile(ctx, req.Msg.TurnstileToken, s.clientIP(req), "setup"); err != nil {
		return nil, err
	}
	hash := hashToken(req.Msg.SetupToken)
	if err := s.st.CheckSetupToken(ctx, hash, s.now()); err != nil {
		if errors.Is(err, store.ErrSetupClosed) {
			return nil, errBadSetupToken
		}
		s.log.Error("check setup token", "err", err)
		return nil, errInternal(err)
	}
	name := strings.TrimSpace(req.Msg.DisplayName)
	if name == "" {
		name = "Owner"
	}
	if len([]rune(name)) > 64 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("display name is too long"))
	}
	admin := store.Admin{ID: store.NewID("adm_"), DisplayName: name, Role: store.RoleOwner, UserHandle: []byte(randomToken(32))}
	src := SourceKey(s.clientIP(req))

	if req.Msg.Method == adminv1.SetupMethod_SETUP_METHOD_PASSWORD {
		return s.beginSetupPassword(ctx, req.Msg, admin, hash, src)
	}

	creation, data, err := s.wa.BeginRegistration(&waUser{admin: admin}, webauthn.WithAuthenticatorSelection(authSelection))
	if err != nil {
		s.log.Error("begin registration", "err", err)
		return nil, errInternal(err)
	}
	opts, err := json.Marshal(creation.Response)
	if err != nil {
		return nil, errInternal(err)
	}
	id, err := s.putCeremony(ctx, &ceremony{kind: ceremonySetup, src: src, data: *data, tokenHash: hash, admin: admin})
	if err != nil {
		return nil, ceremonyPutError(err)
	}
	return connect.NewResponse(&adminv1.BeginSetupResponse{CeremonyId: id, OptionsJson: string(opts)}), nil
}

var errBadSetupToken = connect.NewError(connect.CodePermissionDenied, errors.New("setup link is invalid or expired"))

func (s *Service) beginSetupPassword(ctx context.Context, m *adminv1.BeginSetupRequest, admin store.Admin, tokenHash []byte, src string) (*connect.Response[adminv1.BeginSetupResponse], error) {
	if s.vault == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("password sign-in is not available on this server"))
	}
	login, err := normLogin(m.Login)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if err := checkPasswordPolicy(m.Password); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	pwHash, err := hashPassword(ctx, s.pepper, m.Password)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("server is busy, try again"))
	}
	secret := newTOTPSecret()
	id, err := s.putCeremony(ctx, &ceremony{kind: ceremonySetupPassword, src: src, tokenHash: tokenHash, admin: admin, login: login, pwHash: pwHash, totp: secret})
	if err != nil {
		return nil, ceremonyPutError(err)
	}
	uri := totpURI(s.brandName(ctx), login, secret)
	return connect.NewResponse(&adminv1.BeginSetupResponse{
		CeremonyId: id, TotpUri: uri, TotpSecret: b32.EncodeToString(secret), TotpQr: adminqr.Encode(uri),
	}), nil
}

// FinishSetup verifies the new credential (passkey, or the TOTP code for a password
// admin), consumes the setup token, creates the owner and signs them in.
func (s *Service) FinishSetup(ctx context.Context, req *connect.Request[adminv1.FinishSetupRequest]) (*connect.Response[adminv1.FinishSetupResponse], error) {
	if err := s.rateLimited(ctx, req); err != nil {
		return nil, err
	}
	c, ok, err := s.getCeremony(ctx, req.Msg.CeremonyId, ceremonySetup, ceremonySetupPassword)
	if err != nil {
		return nil, errInternal(err)
	}
	expired := func() error {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("registration expired, start again"))
	}
	if !ok {
		return nil, expired()
	}
	hash := hashToken(req.Msg.SetupToken)
	if subtle.ConstantTimeCompare(hash, c.tokenHash) != 1 {
		if _, err := s.st.ConsumeAuthCeremony(ctx, req.Msg.CeremonyId); err != nil {
			s.log.Error("consume setup ceremony after bad token", "err", err)
		}
		return nil, errBadSetupToken
	}
	now := s.now()
	ip := s.clientIP(req)
	method := "passkey"
	var step int64
	if c.kind == ceremonySetupPassword {
		method = "password"
		var valid bool
		step, valid = matchTOTP(c.totp, req.Msg.TotpCode, now)
		if !valid {
			recorded, err := s.failCeremony(ctx, req.Msg.CeremonyId)
			if err != nil {
				return nil, errInternal(err)
			}
			if !recorded {
				return nil, expired()
			}
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid code"))
		}
	}
	consumed, err := s.st.ConsumeAuthCeremony(ctx, req.Msg.CeremonyId)
	if err != nil {
		s.log.Error("consume setup ceremony", "err", err)
		return nil, errInternal(err)
	}
	if !consumed {
		return nil, expired()
	}
	var create func() error
	if c.kind == ceremonySetupPassword {
		sealed := s.vault.Seal(c.totp, TOTPSecretAAD(c.admin.ID))
		create = func() error {
			return s.st.CreateFirstAdminPassword(ctx, hash, now, c.admin,
				store.PasswordCred{Login: c.login, Hash: c.pwHash, TOTPSecret: sealed, TOTPStep: step})
		}
	} else {
		parsed, err := protocol.ParseCredentialCreationResponseBytes([]byte(req.Msg.CredentialJson))
		if err != nil {
			s.log.Info("setup: bad credential json", "err", err)
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid credential"))
		}
		cred, err := s.wa.CreateCredential(&waUser{admin: c.admin}, c.data, parsed)
		if err != nil {
			s.log.Info("setup: credential rejected", "err", err)
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("credential rejected"))
		}
		pk := passkeyFromCredential(c.admin.ID, "First passkey", cred)
		create = func() error { return s.st.CreateFirstAdmin(ctx, hash, now, c.admin, pk) }
	}
	if err := create(); err != nil {
		if errors.Is(err, store.ErrSetupClosed) {
			s.audit(ctx, "anonymous", "setup", "rejected", ip, nil)
			return nil, errBadSetupToken
		}
		s.log.Error("create first admin", "err", err)
		return nil, errInternal(err)
	}
	cookie, err := s.newSession(ctx, c.admin.ID, ip.String(), req.Header().Get("User-Agent"))
	if err != nil {
		s.log.Error("create session", "err", err)
		return nil, errInternal(err)
	}
	s.audit(ctx, c.admin.ID, "setup", "ok", ip, map[string]any{"method": method})
	s.emit(Event{Kind: EventSetup, AdminID: c.admin.ID, Method: method, IP: ip.String()})
	resp := connect.NewResponse(&adminv1.FinishSetupResponse{Admin: toProtoAdmin(c.admin)})
	resp.Header().Add("Set-Cookie", cookie.String())
	return resp, nil
}

// TOTPSecretAAD is the vault AAD for an admin's password-login authenticator secret.
func TOTPSecretAAD(adminID string) string { return adminID + "/totp" }

func passkeyFromCredential(adminID, name string, cred *webauthn.Credential) store.Passkey {
	tr := make([]string, len(cred.Transport))
	for i, t := range cred.Transport {
		tr[i] = string(t)
	}
	return store.Passkey{
		ID: store.NewID("pk_"), AdminID: adminID, CredentialID: cred.ID, PublicKey: cred.PublicKey,
		AttestationType: cred.AttestationType, SignCount: cred.Authenticator.SignCount,
		AAGUID: cred.Authenticator.AAGUID, Transports: tr, Flags: byte(cred.Flags.ProtocolValue()),
		Name: name,
	}
}

// BeginLogin starts a discoverable-credential assertion.
// options_json is the bare PublicKeyCredentialRequestOptionsJSON (no "publicKey" wrapper).
func (s *Service) BeginLogin(ctx context.Context, req *connect.Request[adminv1.BeginLoginRequest]) (*connect.Response[adminv1.BeginLoginResponse], error) {
	if err := s.rateLimited(ctx, req); err != nil {
		return nil, err
	}
	if err := s.checkTurnstile(ctx, req.Msg.TurnstileToken, s.clientIP(req), "login"); err != nil {
		return nil, err
	}
	assertion, data, err := s.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		s.log.Error("begin login", "err", err)
		return nil, errInternal(err)
	}
	opts, err := json.Marshal(assertion.Response)
	if err != nil {
		return nil, errInternal(err)
	}
	id, err := s.putCeremony(ctx, &ceremony{kind: ceremonyLogin, src: SourceKey(s.clientIP(req)), data: *data})
	if err != nil {
		return nil, ceremonyPutError(err)
	}
	return connect.NewResponse(&adminv1.BeginLoginResponse{CeremonyId: id, OptionsJson: string(opts)}), nil
}

var errSignInFailed = connect.NewError(connect.CodeUnauthenticated, errors.New("sign-in failed"))

// FinishLogin verifies the assertion and opens a session.
func (s *Service) FinishLogin(ctx context.Context, req *connect.Request[adminv1.FinishLoginRequest]) (*connect.Response[adminv1.FinishLoginResponse], error) {
	if err := s.rateLimited(ctx, req); err != nil {
		return nil, err
	}
	ip := s.clientIP(req)
	fail := func(reason string, err error) error {
		s.log.Info("login failed", "reason", reason, "err", err, "ip", ip)
		s.audit(ctx, "anonymous", "login", "fail", ip, nil)
		s.emit(Event{Kind: EventSignInFailed, Method: "passkey", IP: ip.String()})
		return errSignInFailed
	}
	c, err := s.takeCeremony(ctx, req.Msg.CeremonyId, ceremonyLogin, nil)
	if errors.Is(err, errCeremonyGone) {
		return nil, fail("unknown or expired ceremony", nil)
	}
	if err != nil {
		return nil, fail("could not take ceremony", err)
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes([]byte(req.Msg.CredentialJson))
	if err != nil {
		return nil, fail("bad credential json", err)
	}
	lookup := func(rawID, userHandle []byte) (webauthn.User, error) {
		pk, err := s.st.PasskeyByCredentialID(ctx, rawID)
		if err != nil {
			return nil, err
		}
		admin, err := s.st.Admin(ctx, pk.AdminID)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(admin.UserHandle, userHandle) {
			return nil, errors.New("user handle mismatch")
		}
		pks, err := s.st.PasskeysByAdmin(ctx, admin.ID)
		if err != nil {
			return nil, err
		}
		u := &waUser{admin: admin}
		for _, p := range pks {
			u.creds = append(u.creds, toCredential(p))
		}
		return u, nil
	}
	user, cred, err := s.wa.ValidatePasskeyLogin(lookup, c.data, parsed)
	if err != nil {
		return nil, fail("assertion rejected", err)
	}
	if cred.Authenticator.CloneWarning {
		return nil, fail("sign counter went backwards (cloned authenticator?)", nil)
	}
	admin := user.(*waUser).admin
	if err := s.st.TouchPasskey(ctx, cred.ID, cred.Authenticator.SignCount, byte(cred.Flags.ProtocolValue()), s.now()); err != nil {
		s.log.Error("touch passkey", "err", err)
		return nil, errInternal(err)
	}
	cookie, err := s.newSession(ctx, admin.ID, ip.String(), req.Header().Get("User-Agent"))
	if err != nil {
		s.log.Error("create session", "err", err)
		return nil, errInternal(err)
	}
	s.audit(ctx, admin.ID, "login", "ok", ip, map[string]any{"method": "passkey"})
	s.emit(Event{Kind: EventSignIn, AdminID: admin.ID, Method: "passkey", IP: ip.String()})
	resp := connect.NewResponse(&adminv1.FinishLoginResponse{Admin: toProtoAdmin(admin)})
	resp.Header().Add("Set-Cookie", cookie.String())
	return resp, nil
}

// signInFailure is the UNAUTHENTICATED error of a failed password sign-in, carrying the
// attempts left or the unlock time.
func signInFailure(f store.LoginFailure, now time.Time) error {
	d := &adminv1.SignInFailure{AttemptsLeft: int32(max(0, MaxSignInFailures-f.Failures))}
	if f.Locked(now) {
		d.AttemptsLeft, d.LockedUntilUnix = 0, f.LockedUntil.Unix()
	}
	e := connect.NewError(connect.CodeUnauthenticated, errors.New("sign-in failed"))
	if detail, err := connect.NewErrorDetail(d); err == nil {
		e.AddDetail(detail)
	}
	return e
}

// PasswordLogin signs an admin in with login + password + authenticator code. Every
// failure looks the same whatever was wrong and whether the login exists. Five failures
// lock one login from one source for LockDuration (a stranger's guesses lock his own pair, not the
// owner's from another address), ten from one source lock the source, and a locked pair or source is
// refused without looking at the credentials. A login's failures from all sources only slow its checks
// down (loginSlowdown*), except those with the right password and a wrong code: MaxCodeFailures of them close the
// password sign-in of the login for LockDuration, and nothing in the answer tells that the password was right. A code
// is single-use.
func (s *Service) PasswordLogin(ctx context.Context, req *connect.Request[adminv1.PasswordLoginRequest]) (*connect.Response[adminv1.PasswordLoginResponse], error) {
	if err := s.rateLimited(ctx, req); err != nil {
		return nil, err
	}
	ip := s.clientIP(req)
	if err := s.checkTurnstile(ctx, req.Msg.TurnstileToken, ip, "login_password"); err != nil {
		return nil, err
	}
	now := s.now()
	login, err := normLogin(req.Msg.Login)
	if err != nil || len(req.Msg.Password) > maxPasswordBytes {
		return nil, signInFailure(store.LoginFailure{}, now) // cannot be a real login: nothing to count against
	}
	prior, err := s.st.LoginFailures(ctx, pairLockKey(login, ip), now, FailureWindow)
	if err != nil {
		s.log.Error("login failures", "err", err)
		return nil, errInternal(err)
	}
	// The address is locked too (whatever login it tried): guessing many logins from one place, or one
	// login from a place that has already failed a lot, gets nowhere.
	priorSrc, err := s.st.LoginFailures(ctx, sourceLockPrefix+SourceKey(ip), now, FailureWindow)
	if err != nil {
		s.log.Error("source failures", "err", err)
		return nil, errInternal(err)
	}
	if prior.Locked(now) || priorSrc.Locked(now) {
		s.audit(ctx, "anonymous", "login_password", "locked", ip, nil)
		if priorSrc.Locked(now) {
			prior = priorSrc
		}
		return nil, signInFailure(prior, now)
	}

	cred, err := s.st.PasswordByLogin(ctx, login)
	found := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.log.Error("password lookup", "err", err)
		return nil, errInternal(err)
	}
	f, fs, wide, err := s.reservePasswordAttempt(ctx, login, ip, now)
	if err != nil {
		s.log.Error("reserve password login attempt", "code", "password_login_attempt_reserve_failed", "err", err)
		return nil, errInternal(err)
	}
	pairKey, srcKey, wideKey := passwordFailureKeys(login, ip)
	if fs.Failures > MaxSourceFailures {
		s.releaseFailures(ctx, pairKey, wideKey)
		s.audit(ctx, "anonymous", "login_password", "locked", ip, nil)
		return nil, signInFailure(fs, now)
	}
	if f.Failures > MaxSignInFailures {
		s.releaseFailures(ctx, srcKey, wideKey)
		s.audit(ctx, "anonymous", "login_password", "locked", ip, nil)
		return nil, signInFailure(f, now)
	}
	// Slowdown of a login that many sources are guessing at. It waits here, before the password check, so no
	// argon2 slot is held meanwhile; the same wait for a login that does not exist.
	if d := loginSlowdown(wide.Failures); d > 0 {
		if err := s.sleep(ctx, d); err != nil {
			s.releasePasswordAttempt(ctx, login, ip)
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("server is busy, try again"))
		}
	}
	ok, step := false, int64(0)
	var hash string
	if found {
		hash = cred.Hash
	} else {
		hash, err = spoofHash(ctx)
		if err != nil {
			s.releasePasswordAttempt(ctx, login, ip)
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("server is busy, try again"))
		}
	}
	pwOK, err := verifyPassword(ctx, s.pepper, hash, req.Msg.Password)
	if err != nil {
		s.releasePasswordAttempt(ctx, login, ip)
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("server is busy, try again"))
	}
	code, err := s.reserveCode(ctx, login, pwOK, now)
	if err != nil {
		s.releasePasswordAttempt(ctx, login, ip)
		s.log.Error("reserve authenticator code attempt", "code", "password_login_code_reserve_failed", "err", err)
		return nil, errInternal(err)
	}
	release := func() {
		s.releasePasswordAttempt(ctx, login, ip)
		if code.counted {
			s.releaseFailures(ctx, failureKey{codeLockPrefix + login, MaxCodeFailures})
		}
	}
	if found && s.vault != nil {
		if secret, err := s.vault.Open(cred.TOTPSecret, TOTPSecretAAD(cred.AdminID)); err != nil {
			s.log.Error("cannot open TOTP secret (wrong master key?)", "admin", cred.AdminID)
		} else {
			var codeOK bool
			step, codeOK = matchTOTP(secret, req.Msg.TotpCode, now)
			ok = pwOK && codeOK && !code.refused
		}
	}
	if ok { // a code that was already used (or an older one) is a replay
		if ok, err = s.st.AdvanceTOTPStep(ctx, cred.AdminID, step); err != nil {
			release()
			s.log.Error("advance totp step", "err", err)
			return nil, errInternal(err)
		}
	}
	if !ok {
		s.codeFailed(ctx, login, cred, ip, code)
		return nil, s.passwordFailed(ctx, login, cred, found, ip, now, f, fs)
	}

	admin, err := s.st.Admin(ctx, cred.AdminID)
	if err != nil {
		release()
		s.log.Error("admin of password login", "err", err)
		return nil, errInternal(err)
	}
	cookie, err := s.newSession(ctx, admin.ID, ip.String(), req.Header().Get("User-Agent"), cred)
	if errors.Is(err, store.ErrNotFound) { // the password or the code was replaced while this sign-in was checked
		if code.counted { // its code was right
			s.releaseFailures(ctx, failureKey{codeLockPrefix + login, MaxCodeFailures})
		}
		f, failureErr := s.st.LoginFailures(ctx, pairLockKey(login, ip), now, FailureWindow)
		if failureErr != nil {
			s.log.Error("read changed-credential login failures", "code", "changed_credential_login_state_read_failed", "err", failureErr)
			return nil, errInternal(failureErr)
		}
		fs, failureErr := s.st.LoginFailures(ctx, sourceLockPrefix+SourceKey(ip), now, FailureWindow)
		if failureErr != nil {
			s.log.Error("read changed-credential source failures", "code", "changed_credential_source_state_read_failed", "err", failureErr)
			return nil, errInternal(failureErr)
		}
		if f.Locked(now) || fs.Locked(now) {
			s.releaseFailures(ctx, srcKey, wideKey)
			s.audit(ctx, "anonymous", "login_password", "locked", ip, nil)
			if fs.Locked(now) {
				f = fs
			}
			return nil, signInFailure(f, now)
		}
		return nil, s.passwordFailed(ctx, login, cred, found, ip, now, f, fs)
	}
	if err != nil {
		release()
		s.log.Error("create session", "err", err)
		return nil, errInternal(err)
	}
	s.releaseFailures(ctx, srcKey) // the pair, the login and its wrong codes are cleared with the session
	if found && s.pepper != nil && needsRehash(cred.Hash) {
		s.upgradePasswordHash(ctx, cred, req.Msg.Password)
	}
	s.audit(ctx, admin.ID, "login", "ok", ip, map[string]any{"method": "password"})
	s.emit(Event{Kind: EventSignIn, AdminID: admin.ID, Login: login, Method: "password", IP: ip.String()})
	resp := connect.NewResponse(&adminv1.PasswordLoginResponse{Admin: toProtoAdmin(admin)})
	resp.Header().Add("Set-Cookie", cookie.String())
	return resp, nil
}

func (s *Service) upgradePasswordHash(ctx context.Context, cred store.PasswordCred, pw string) {
	newHash, err := hashPassword(ctx, s.pepper, pw)
	if err != nil {
		s.log.Warn("upgrade password hash", "admin", cred.AdminID, "err", err)
		return
	}
	if _, err := s.st.UpgradePasswordHash(ctx, cred.AdminID, cred.Hash, newHash); err != nil {
		s.log.Warn("upgrade password hash", "admin", cred.AdminID, "err", err)
	}
}

// passwordFailed reports a reserved password sign-in attempt that failed proof. Only real
// logins are named in the audit log and events: a mistyped password in the login field
// must not end up there.
// failureKey is one counter in login_failure and the failure limit it locks at.
type failureKey struct {
	key string
	max int
}

// pairLockKey is the lock row of one login from one source.
func pairLockKey(login string, ip netip.Addr) string {
	return pairLockPrefix + login + "|" + SourceKey(ip)
}

// passwordFailureKeys are the counters of a password attempt: the login from this source (locks at
// MaxSignInFailures), the source (MaxSourceFailures), and the login from everywhere (never locks; it only slows).
func passwordFailureKeys(login string, ip netip.Addr) (pair, source, wide failureKey) {
	return failureKey{pairLockKey(login, ip), MaxSignInFailures},
		failureKey{sourceLockPrefix + SourceKey(ip), MaxSourceFailures},
		failureKey{login, loginNeverLocks}
}

// loginSlowdown is the wait before checking the password of a login that has failed n times from all sources.
func loginSlowdown(n int) time.Duration {
	if n <= loginSlowdownFree {
		return 0
	}
	return min(loginSlowdownMax, time.Duration(n-loginSlowdownFree)*loginSlowdownStep)
}

// reservePasswordAttempt counts the pair and the source (each locks one reservation beyond the last allowed proof)
// and the login from everywhere (only for the slowdown) before password verification.
func (s *Service) reservePasswordAttempt(ctx context.Context, login string, ip netip.Addr, now time.Time) (pair, source, wide store.LoginFailure, err error) {
	keys := [3]failureKey{}
	keys[0], keys[1], keys[2] = passwordFailureKeys(login, ip)
	var got [3]store.LoginFailure
	for i, k := range keys {
		headroom := reservationLockHeadroom
		if k.max == loginNeverLocks {
			headroom = 0
		}
		if got[i], err = s.st.RecordLoginFailure(ctx, k.key, now, k.max+headroom, FailureWindow, LockDuration); err != nil {
			s.releaseFailures(ctx, keys[:i]...)
			return store.LoginFailure{}, store.LoginFailure{}, store.LoginFailure{}, err
		}
	}
	return got[0], got[1], got[2], nil
}

// codeTry is one attempt with the right password at the authenticator code.
type codeTry struct {
	store.LoginFailure
	counted bool // it takes one of the login's MaxCodeFailures
	refused bool // the login has used them up: the code does not count, right or wrong
}

// reserveCode counts the attempt before its code is looked at, so parallel guesses cannot pass the limit. The last one allowed
// sets the lock in the same write; a good sign-in with it clears the row, lock and all. A wrong password takes the same reads
// and writes. An attempt during the lock is refused and does not prolong it.
func (s *Service) reserveCode(ctx context.Context, login string, pwOK bool, now time.Time) (codeTry, error) {
	prior, err := s.st.LoginFailures(ctx, codeLockPrefix+login, now, FailureWindow)
	if err != nil {
		return codeTry{}, err
	}
	counted := pwOK && !prior.Locked(now)
	key := wrongPasswordPrefix + login
	if counted {
		key = codeLockPrefix + login
	}
	f, err := s.st.RecordLoginFailure(ctx, key, now, MaxCodeFailures, FailureWindow, LockDuration)
	if err != nil {
		return codeTry{}, err
	}
	if !counted {
		return codeTry{LoginFailure: prior, refused: pwOK}, nil
	}
	return codeTry{LoginFailure: f, counted: true, refused: f.Failures > MaxCodeFailures}, nil
}

// codeFailed records that the wrong codes of a login are used up, once for each lock. It runs beside the answer, which would
// otherwise take longer for a right password than for a wrong one.
func (s *Service) codeFailed(ctx context.Context, login string, cred store.PasswordCred, ip netip.Addr, code codeTry) {
	if !code.counted || code.Failures != MaxCodeFailures {
		return
	}
	s.runEvent(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseLoginFailureTimeout)
		defer cancel()
		s.audit(ctx, cred.AdminID, "lockout", "locked", ip, map[string]any{"login": login, "source": "*", "until": code.LockedUntil.Unix()})
	})
	s.emit(Event{Kind: EventLockout, AdminID: cred.AdminID, Login: login, Method: "password", IP: ip.String(), Until: code.LockedUntil})
}

func (s *Service) releasePasswordAttempt(ctx context.Context, login string, ip netip.Addr) {
	pair, source, wide := passwordFailureKeys(login, ip)
	s.releaseFailures(ctx, pair, source, wide)
}

// releaseFailures returns one reserved attempt of each counter.
func (s *Service) releaseFailures(ctx context.Context, keys ...failureKey) {
	for _, k := range keys {
		if err := s.releaseLoginFailure(ctx, k.key, k.max); err != nil {
			s.log.Warn("release password login attempt", "code", "password_login_attempt_release_failed", "err", err)
		}
	}
}

const releaseLoginFailureTimeout = 5 * time.Second

// withLoginFailureCleanup gives failure-counter cleanup a bounded context that survives client disconnects.
func (s *Service) withLoginFailureCleanup(ctx context.Context, cleanup func(context.Context) error) error {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseLoginFailureTimeout)
	defer cancel()
	return cleanup(cleanupCtx)
}

// releaseLoginFailure returns one reserved attempt without relying on the request connection.
func (s *Service) releaseLoginFailure(ctx context.Context, login string, maxFailures int) error {
	return s.withLoginFailureCleanup(ctx, func(cleanupCtx context.Context) error {
		return s.st.ReleaseLoginFailure(cleanupCtx, login, maxFailures)
	})
}

// clearLoginFailures resets a successful proof's failure counter without relying on the request connection.
func (s *Service) clearLoginFailures(ctx context.Context, login string) error {
	return s.withLoginFailureCleanup(ctx, func(cleanupCtx context.Context) error {
		return s.st.ClearLoginFailures(cleanupCtx, login)
	})
}

func (s *Service) passwordFailed(ctx context.Context, login string, cred store.PasswordCred, found bool, ip netip.Addr, now time.Time, f, fs store.LoginFailure) error {
	if f.Failures >= MaxSignInFailures {
		current, err := s.st.LockLoginFailure(ctx, pairLockKey(login, ip), MaxSignInFailures, now, FailureWindow, LockDuration)
		if err != nil {
			s.log.Error("lock failed password sign-in", "code", "password_login_lock_failed", "err", err)
		} else {
			f = current
		}
	}
	if fs.Failures >= MaxSourceFailures {
		current, err := s.st.LockLoginFailure(ctx, sourceLockPrefix+SourceKey(ip), MaxSourceFailures, now, FailureWindow, LockDuration)
		if err != nil {
			s.log.Error("lock failed source sign-in", "code", "source_login_lock_failed", "err", err)
		} else {
			fs = current
		}
	}
	if fs.Locked(now) && !f.Locked(now) {
		f = fs // report the lock that applies to this client
		s.audit(ctx, "anonymous", "lockout", "locked", ip, map[string]any{"source": SourceKey(ip), "until": fs.LockedUntil.Unix()})
	}
	actor, named := "anonymous", ""
	if found {
		actor, named = cred.AdminID, login
	}
	s.log.Info("password login failed", "ip", ip, "failures", f.Failures)
	s.audit(ctx, actor, "login", "fail", ip, map[string]any{"method": "password", "login": nonEmpty(named, "?")})
	s.emit(Event{Kind: EventSignInFailed, AdminID: cred.AdminID, Login: named, Method: "password", IP: ip.String()})
	if f.Locked(now) {
		s.audit(ctx, actor, "lockout", "locked", ip, map[string]any{"login": nonEmpty(named, "?"), "source": SourceKey(ip), "until": f.LockedUntil.Unix()})
		s.emit(Event{Kind: EventLockout, AdminID: cred.AdminID, Login: named, Method: "password", IP: ip.String(), Until: f.LockedUntil})
	}
	return signInFailure(f, now)
}

func nonEmpty(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// Logout deletes the session (if any), ends the remote sign-ins to routers that its admin has open, and clears the cookie.
// Only the end of a real session is audited: the procedure is public, and an audit row per anonymous call would let anyone who
// reaches the admin grow the audit log (pruned only after its retention, 400 days by default) and the database at the admin
// request rate.
func (s *Service) Logout(ctx context.Context, req *connect.Request[adminv1.LogoutRequest]) (*connect.Response[adminv1.LogoutResponse], error) {
	if tok := s.sessionToken(req.Header()); tok != "" {
		admin, err := s.resolve(ctx, tok) // deletes a session that is over
		if err == nil {
			err = s.signOut(ctx, admin.ID, hashToken(tok), "logout", s.clientIP(req))
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.log.Error("sign out", "code", "logout_failed", "err", err)
			return nil, errInternal(err)
		}
	}
	resp := connect.NewResponse(&adminv1.LogoutResponse{})
	resp.Header().Add("Set-Cookie", s.clearedCookie().String())
	return resp, nil
}

// signOut ends the admin's own session h and the remote sign-ins to routers that they have open; action is its line in the journal.
func (s *Service) signOut(ctx context.Context, adminID string, h []byte, action string, ip netip.Addr) error {
	ended, err := s.st.EndSession(ctx, h, adminID, s.now())
	if err != nil {
		return err
	}
	s.audit(ctx, adminID, action, "ok", ip, nil)
	s.routerLoginsClosed(ctx, adminID, ip, ended)
	return nil
}

// routerLoginsClosed says in the journal which remote sign-ins to routers ended with sessions of the admin, and tells the gate's node.
func (s *Service) routerLoginsClosed(ctx context.Context, adminID string, ip netip.Addr, ended []store.EndedRouterLogin) {
	for _, l := range ended {
		s.audit(ctx, adminID, "router_login_closed", "ok", ip, map[string]any{"device": l.DeviceID, "id": l.ID})
	}
	if len(ended) > 0 && s.routerLoginsEnded != nil {
		s.routerLoginsEnded()
	}
}

// Me returns the signed-in admin.
func (s *Service) Me(ctx context.Context, _ *connect.Request[adminv1.MeRequest]) (*connect.Response[adminv1.MeResponse], error) {
	admin, ok := AdminFrom(ctx)
	if !ok {
		return nil, errUnauthenticated
	}
	edge := s.edge.Load()
	resp := &adminv1.MeResponse{
		Admin: toProtoAdmin(admin), Version: buildinfo.Version, SourceUrl: s.sourceURL,
		Edition: edition.Name(edge), Unavailable: edition.Unavailable(edge),
	}
	if sourceStars := s.sourceStars.Load(); sourceStars != nil {
		if stars, ok := (*sourceStars)(); ok && stars >= 0 {
			sourceStars := uint32(stars)
			resp.SourceStars = &sourceStars
		}
	}
	if sess, ok := sessionFrom(ctx); ok {
		if until := s.stepUpUntil(sess); !until.IsZero() {
			resp.StepUpUntilUnix = until.Unix()
		}
	}
	return connect.NewResponse(resp), nil
}
