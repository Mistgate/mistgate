package warp

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/crypto/curve25519"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
	"github.com/mistgate/mistgate/internal/plugin"
)

// Fleet is what the module needs from the fleet module (*fleet.Fleet implements it).
type Fleet interface {
	// Live reads the durable liveness projection for the fleet in one statement.
	Live(ctx context.Context) ([]store.NodeLiveRow, error)
	// NodeLive reads one node's durable liveness projection.
	NodeLive(ctx context.Context, nodeID string) (store.NodeLiveRow, error)
	// StateChanged asks for a recompute of the desired state of the nodes. Deleting an account must reach the node as
	// a FULL state, because a delta cannot say "remove" (agent.proto, DesiredState.warp).
	StateChanged()
	// OnlineByInbound counts the open sessions of every inbound of the connected nodes.
	OnlineByInbound(ctx context.Context) map[string]int
	// WarpPauseApplied: the node confirmed a desired state that pauses its WARP (RestartWarp waits for it).
	WarpPauseApplied(ctx context.Context, nodeID string) bool
}

type noFleet struct{}

func (noFleet) Live(context.Context) ([]store.NodeLiveRow, error) { return nil, nil }
func (noFleet) NodeLive(context.Context, string) (store.NodeLiveRow, error) {
	return store.NodeLiveRow{}, nil
}
func (noFleet) StateChanged()                                  {}
func (noFleet) OnlineByInbound(context.Context) map[string]int { return nil }
func (noFleet) WarpPauseApplied(context.Context, string) bool  { return false }

// Config configures Service.
type Config struct {
	// StepUp is auth.Service.RequireStepUp: register, import and delete call it first. Required.
	StepUp func(context.Context) error
	// Actor returns the admin id for audit rows. Default: the signed-in admin.
	Actor func(context.Context) string
	// NewClient builds the Cloudflare client for the current Params. Default NewClient (uTLS); tests inject a fake API.
	NewClient func(Params) (*Client, error)
	// Resolver resolves the endpoint name of an imported profile, once. Default: the system resolver, IPv4 only.
	Resolver func(ctx context.Context, host string) ([]netip.Addr, error)
	// Backoff is the wait before each retry after HTTP 429; when the last retry is refused too, the owner is told to
	// import a wgcf profile. Default 3 s, 9 s.
	Backoff []time.Duration
	// Pause is the gap kept between two registrations (they are sequential, and Cloudflare rate-limits bursts).
	// Default: a random 2-5 s.
	Pause func() time.Duration
	// Sleep waits d or until ctx ends (tests replace it). Now is the clock.
	Sleep func(ctx context.Context, d time.Duration) error
	Now   func() time.Time
	Log   *slog.Logger
	// RestartPolls is how many times (restartPoll apart) RestartWarp looks whether the node applied the pause before
	// it resumes anyway. Default 80 (20 s).
	RestartPolls int
}

// restartPoll is the gap between two looks of RestartWarp at the node's applied state.
const restartPoll = 250 * time.Millisecond

// Service is the WARP module.
type Service struct {
	st  *store.Store
	v   *vault.Vault
	fl  Fleet
	cfg Config
	log *slog.Logger
	now func() time.Time

	mu      sync.Mutex // serialises every change of an account, and therefore every call to Cloudflare
	lastReg time.Time  // when the last registration call ended (mu)
	quiet   time.Time  // until when Cloudflare asked not to register again (mu)

	// The checks of the reach sites in flight and how the newest ended (reach_now.go: the VPS edition's).
	reachMu   sync.Mutex
	reachBusy map[string]bool      // node id -> a check is on
	reachAsk  map[string]time.Time // node id -> when the last check by hand started
	reachLast map[string]reachEnd  // node id -> how the newest check ended
	reachWG   sync.WaitGroup
}

// reachEnd is how a check of a node's reach sites ended: "ok", or "busy", "too_soon", "warp_down", "failed".
type reachEnd struct {
	how string
	at  time.Time
}

// New builds the module. fl may be nil.
func New(st *store.Store, v *vault.Vault, fl Fleet, cfg Config) (*Service, error) {
	if cfg.StepUp == nil {
		return nil, errors.New("warp: StepUp is required")
	}
	if v == nil {
		return nil, errors.New("warp: a vault is required")
	}
	if fl == nil {
		fl = noFleet{}
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Actor == nil {
		cfg.Actor = func(ctx context.Context) string {
			if a, ok := auth.AdminFrom(ctx); ok {
				return a.ID
			}
			return "unknown"
		}
	}
	if cfg.NewClient == nil {
		cfg.NewClient = NewClient
	}
	if cfg.Resolver == nil {
		cfg.Resolver = systemResolver
	}
	if cfg.Backoff == nil {
		cfg.Backoff = []time.Duration{3 * time.Second, 9 * time.Second}
	}
	if cfg.Pause == nil {
		cfg.Pause = func() time.Duration { return 2*time.Second + randDuration(3*time.Second) }
	}
	if cfg.RestartPolls <= 0 {
		cfg.RestartPolls = 80
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleep
	}
	return &Service{st: st, v: v, fl: fl, cfg: cfg, log: cfg.Log, now: cfg.Now}, nil
}

func randDuration(max time.Duration) time.Duration {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0
	}
	return time.Duration(n.Int64())
}

// Handler is the admin WarpService (see fleet.NodeHandler for how it is mounted behind the session).
func (s *Service) Handler(opts ...connect.HandlerOption) (string, http.Handler) {
	return adminv1connect.NewWarpServiceHandler(rpc{s}, append([]connect.HandlerOption{connect.WithReadMaxBytes(64 << 10)}, opts...)...)
}

// --- secrets -----------------------------------------------------------------------------------------------

// secrets is the sealed part of an account (warp_account.secret_enc, AAD = node id). token, reg_id and license are
// empty for an imported profile that came without wgcf-account.toml. Every formatting path prints [REDACTED].
// License is the account's own key as Cloudflare issued it; PlusKey is the paid WARP+ key the owner gave
// (SetWarpLicense), the one a re-registration binds to the new device. LicenseError is no secret: the code of the
// refusal when that bind failed, kept here so the account row needs no column for it.
type secrets struct {
	PrivateKey   string `json:"private_key"`
	Token        string `json:"token"`
	RegID        string `json:"reg_id"`
	License      string `json:"license"`
	PlusKey      string `json:"plus_key,omitempty"`
	LicenseError string `json:"license_error,omitempty"`
}

func (secrets) String() string       { return "[REDACTED]" }
func (secrets) GoString() string     { return "[REDACTED]" }
func (secrets) LogValue() slog.Value { return slog.StringValue("[REDACTED]") }
func (secrets) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte("[REDACTED]"))
}

func (s secrets) hasToken() bool { return s.Token != "" && s.RegID != "" }

func (s *Service) seal(nodeID string, x secrets) []byte {
	b, _ := json.Marshal(x)
	return s.v.Seal(b, nodeID)
}

func (s *Service) open(a store.WarpAccountRow) (secrets, error) {
	raw, err := s.v.Open(a.SecretEnc, a.NodeID)
	if err != nil {
		return secrets{}, err
	}
	var x secrets
	if err := json.Unmarshal(raw, &x); err != nil {
		return secrets{}, errors.New("warp secrets are not valid")
	}
	return x, nil
}

// --- errors ------------------------------------------------------------------------------------------------

// fail is an error for the client: a Connect code and a short machine key the UI localises.
func fail(code connect.Code, key string) error { return connect.NewError(code, errors.New(key)) }

func (s *Service) internal(what string, err error) error {
	s.log.Error("warp: "+what, "code", "warp_internal_error", "err", err)
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

// cloudflareErr maps what a call to Cloudflare returned to the client error, and logs the class (never a body). The
// HTTP status travels as "code: status=N" (the web errorVars format) so the owner sees what Cloudflare answered.
func (s *Service) cloudflareErr(nodeID, what string, err error) error {
	st := apiStatus(err)
	s.log.Warn("warp: cloudflare call failed", "code", "warp_cloudflare_call_failed", "node", nodeID, "call", what, "status", st, "err", err)
	switch {
	case st == http.StatusTooManyRequests:
		return fail(connect.CodeResourceExhausted, fmt.Sprintf("cloudflare_rate_limited: status=%d", st)) // import a wgcf profile instead
	case what == "refresh" && revoked(err):
		return fail(connect.CodeFailedPrecondition, "account_revoked")
	case st != 0:
		return fail(connect.CodeUnavailable, fmt.Sprintf("cloudflare_rejected: status=%d", st))
	}
	return fail(connect.CodeUnavailable, "cloudflare_unreachable")
}

// revoked: Cloudflare no longer knows the device (404, 410) or its token (401). A 403 can be a block of the panel's
// address, not of the account, so it does not count. Nor does a page that is not the API's own answer (no error code): the API
// says 404 in plain text about an address it does not have.
func revoked(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.Code != 0 && (e.Status == http.StatusUnauthorized || e.Status == http.StatusNotFound || e.Status == http.StatusGone)
}

// licenseFailure names why Cloudflare did not take a WARP+ key, as a code the card words. Cloudflare's text for a
// refusal is not documented and may change, so the words it carries ("limit", "invalid") are matched loosely, after
// the status.
func licenseFailure(err error) string {
	var ae *APIError
	if !errors.As(err, &ae) {
		return "cloudflare_unreachable"
	}
	m := strings.ToLower(ae.Message)
	switch {
	case ae.Status == http.StatusTooManyRequests:
		return "license_rate_limited"
	case ae.Status == http.StatusUnauthorized && revoked(err): // the device token, not the key
		return "account_revoked"
	case strings.Contains(m, "limit") || strings.Contains(m, "maximum") || strings.Contains(m, "too many"):
		return "license_device_limit"
	case strings.Contains(m, "licen") || strings.Contains(m, "invalid") || strings.Contains(m, "key"):
		return "license_invalid"
	case revoked(err):
		return "account_revoked"
	case ae.Status == http.StatusBadRequest || ae.Status == http.StatusUnprocessableEntity:
		return "license_invalid"
	}
	return "license_rejected"
}

var licenseCode = map[string]connect.Code{
	"license_invalid": connect.CodeInvalidArgument, "license_device_limit": connect.CodeFailedPrecondition,
	"license_rate_limited": connect.CodeResourceExhausted, "account_revoked": connect.CodeFailedPrecondition,
	"license_rejected": connect.CodeUnavailable, "cloudflare_unreachable": connect.CodeUnavailable,
}

// licenseErr is the client error for a refused key, and logs the class (never the key: SetLicense cuts it out of the text).
func (s *Service) licenseErr(nodeID string, err error) error {
	why := licenseFailure(err)
	s.log.Warn("warp: cloudflare did not take the license key", "code", "warp_license_failed", "node", nodeID, "reason", why, "status", apiStatus(err), "err", err)
	return fail(licenseCode[why], why)
}

func (s *Service) audit(ctx context.Context, actor, action string, params map[string]string) {
	b, _ := json.Marshal(params)
	if err := s.st.Audit(ctx, s.now(), store.AuditEntry{Actor: actor, Action: action, Params: string(b), Result: "ok"}); err != nil {
		s.log.Warn("warp: audit", "code", "warp_audit_failed", "action", action, "err", err)
	}
}

// --- nodes -------------------------------------------------------------------------------------------------

// node loads a node. mutating = a change that needs a live node row: retired nodes refuse it.
func (s *Service) node(ctx context.Context, id string, mutating bool) (store.NodeRow, error) {
	if id == "" {
		return store.NodeRow{}, fail(connect.CodeInvalidArgument, "node_id_required")
	}
	n, err := s.st.Node(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return store.NodeRow{}, fail(connect.CodeNotFound, "node_not_found")
	case err != nil:
		return store.NodeRow{}, s.internal("load node", err)
	case mutating && n.State == "retired":
		return store.NodeRow{}, fail(connect.CodeFailedPrecondition, "node_retired")
	}
	return n, nil
}

// supports is whether the node's agent (last Hello, or the live stream) lists warp/1.
func (s *Service) supports(n store.NodeRow) bool {
	return slices.Contains(n.AgentCaps, agentcap.Warp)
}

func (s *Service) liveNode(ctx context.Context, nodeID string) (store.NodeLiveRow, error) {
	return s.fl.NodeLive(ctx, nodeID)
}

func (s *Service) params(ctx context.Context) Params {
	raw, err := s.st.Setting(ctx, SettingKey)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.log.Warn("warp: read params", "code", "warp_params_read_failed", "err", err)
	}
	return parseParams(raw)
}

// --- register ----------------------------------------------------------------------------------------------

// newKey makes a WireGuard key pair: private and public, base64.
func newKey() (priv, pub string, err error) {
	var k [32]byte
	if _, err = rand.Read(k[:]); err != nil {
		return "", "", err
	}
	k[0] &= 248
	k[31] = (k[31] & 127) | 64
	p, err := curve25519.X25519(k[:], curve25519.Basepoint)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(k[:]), base64.StdEncoding.EncodeToString(p), nil
}

// maxQuietWait is the longest Retry-After a registration waits out itself; after a longer one the owner is told at once, and
// nothing is sent until it is over.
const maxQuietWait = 10 * time.Second

// registerTime is what a registration needs of its caller's time. With less left it is not sent: Cloudflare could make a device
// whose answer comes too late to be stored.
const registerTime = 10 * time.Second

// timeToRegister tells whether a registration that begins after d leaves ctx enough time for its answer.
func timeToRegister(ctx context.Context, d time.Duration) bool {
	end, ok := ctx.Deadline()
	return !ok || time.Until(end) >= max(d, 0)+registerTime
}

// beforeRegister is how long the next registration has to wait: what Cloudflare asked for and the gap to the previous one.
func (s *Service) beforeRegister() time.Duration {
	wait := s.quiet.Sub(s.now())
	if !s.lastReg.IsZero() {
		wait = max(wait, s.cfg.Pause()-s.now().Sub(s.lastReg))
	}
	return wait
}

// waitToRegister waits d before a registration, or says at once that there would be no time left for it.
func (s *Service) waitToRegister(ctx context.Context, d time.Duration) error {
	if !timeToRegister(ctx, d) {
		return context.DeadlineExceeded
	}
	if d <= 0 {
		return nil
	}
	return s.cfg.Sleep(ctx, d)
}

// registerWith creates a device at Cloudflare (sequential, with the gap and the 429 back-off) and returns the account row
// for node n, not yet stored. The caller holds s.mu.
func (s *Service) registerWith(ctx context.Context, n store.NodeRow, p Params, tosURL, acceptedBy string) (store.WarpAccountRow, secrets, error) {
	client, err := s.cfg.NewClient(p)
	if err != nil {
		return store.WarpAccountRow{}, secrets{}, s.internal("cloudflare client", err)
	}
	priv, pub, err := newKey()
	if err != nil {
		return store.WarpAccountRow{}, secrets{}, s.internal("make key", err)
	}
	if wait := s.quiet.Sub(s.now()); wait > maxQuietWait { // Cloudflare asked to be left alone for longer than a click waits
		return store.WarpAccountRow{}, secrets{}, s.cloudflareErr(n.ID, "register", &APIError{Status: http.StatusTooManyRequests, RetryAfter: wait})
	}
	if err := s.waitToRegister(ctx, s.beforeRegister()); err != nil {
		return store.WarpAccountRow{}, secrets{}, fail(connect.CodeUnavailable, "cloudflare_unreachable")
	}
	var reg Registration
	for try := 0; ; try++ {
		reg, err = client.Register(ctx, p, pub, s.now())
		s.lastReg = s.now()
		var ae *APIError
		if !errors.As(err, &ae) || ae.Status != http.StatusTooManyRequests {
			break
		}
		s.quiet = s.lastReg.Add(min(ae.RetryAfter, time.Hour))
		if try >= len(s.cfg.Backoff) || ae.RetryAfter > maxQuietWait || s.waitToRegister(ctx, max(s.cfg.Backoff[try], ae.RetryAfter)) != nil {
			break
		}
	}
	if err != nil {
		return store.WarpAccountRow{}, secrets{}, s.cloudflareErr(n.ID, "register", err)
	}
	now := s.now()
	row := store.WarpAccountRow{
		NodeID: n.ID, Source: store.WarpRegistered, PeerPublicKey: reg.PeerPublicKey,
		EndpointV4: reg.EndpointV4, EndpointV6: reg.EndpointV6, Ports: reg.Ports,
		AddressV4: reg.AddressV4, AddressV6: reg.AddressV6, MTU: 1280, ClientID: reg.ClientID,
		// Reserved bytes are recorded (client_id) but not stamped until the live check against Cloudflare
		// shows they matter; flip UseReserved here when it does.
		UseReserved: false, AccountType: reg.AccountType, Enabled: true,
		TOSURL: tosURL, TOSAcceptedBy: acceptedBy, TOSAcceptedAt: now,
		RegisteredWith: p.APIVersion + " " + p.UserAgent, CreatedAt: now, UpdatedAt: now,
	}
	x := secrets{PrivateKey: priv, Token: reg.Token, RegID: reg.ID, License: reg.License}
	return row, x, nil
}

// forget deletes a device at Cloudflare without failing the caller: used to not leave a device behind when the
// local insert failed, and for the old device after a re-registration. Bounded by its own short timeout.
func (s *Service) forget(nodeID string, p Params, x secrets) bool {
	if !x.hasToken() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := s.cfg.NewClient(p)
	if err != nil {
		return false
	}
	if err := c.Delete(ctx, p, x.RegID, x.Token); err != nil {
		s.log.Warn("warp: delete device at cloudflare failed", "code", "warp_cloudflare_device_delete_failed", "node", nodeID, "status", apiStatus(err), "err", err)
		return false
	}
	return true
}

// register makes a new device at Cloudflare for the node. replace: the node has an account already (Cloudflare revoked
// it) and the new one takes its place in one step, as AutoReregister does: the old account stays until the new one is
// stored, then its device is deleted at Cloudflare.
func (s *Service) register(ctx context.Context, nodeID string, acceptTOS bool, tosShown string, replace bool) (store.WarpAccountRow, error) {
	if !acceptTOS {
		return store.WarpAccountRow{}, fail(connect.CodeInvalidArgument, "tos_not_accepted")
	}
	tosURL, err := cleanTOSURL(tosShown)
	if err != nil {
		return store.WarpAccountRow{}, err
	}
	n, err := s.node(ctx, nodeID, true)
	if err != nil {
		return store.WarpAccountRow{}, err
	}
	if !s.supports(n) {
		return store.WarpAccountRow{}, fail(connect.CodeFailedPrecondition, "agent too old")
	}
	// A browser that goes away must not leave a device at Cloudflare that the panel never stored.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	actor := s.cfg.Actor(ctx)

	s.mu.Lock()
	defer s.mu.Unlock()
	old, err := s.st.WarpAccount(ctx, nodeID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		replace = false // nothing to replace: a plain registration
	case err != nil:
		return store.WarpAccountRow{}, s.internal("load account", err)
	case !replace:
		return store.WarpAccountRow{}, fail(connect.CodeFailedPrecondition, "account_exists")
	}
	p := s.params(ctx)
	row, x, err := s.registerWith(ctx, n, p, tosURL, actor)
	if err != nil {
		return store.WarpAccountRow{}, err
	}
	oldSecrets, _ := s.open(old)   // unreadable (wrong master key): only the local account goes
	x.PlusKey = oldSecrets.PlusKey // the owner's key outlives the account; it is bound below, once the old device is gone
	row.SecretEnc = s.seal(nodeID, x)
	if replace {
		if err := s.st.ReplaceWarpAccount(ctx, row); err != nil {
			s.forget(nodeID, p, x)
			return store.WarpAccountRow{}, s.accountErr("replace account", err)
		}
		remote := s.forget(nodeID, p, oldSecrets)
		// After the old device is deleted: while it lives it holds a place of the key, and a key at its limit of devices would refuse the new one.
		license := "none"
		if oldSecrets.PlusKey != "" {
			license = s.carryLicense(ctx, p, oldSecrets.PlusKey, &row, &x)
		}
		s.log.Info("warp: account registered again", "node", nodeID, "admin", actor, "old_deleted", remote)
		s.audit(ctx, actor, "warp_reregister", map[string]string{"node_id": nodeID, "node": n.Name, "tos_url": tosURL, "api": p.APIVersion,
			"old_deleted": fmt.Sprint(remote), "license": license})
		s.fl.StateChanged()
		return row, nil
	}
	if err := s.st.CreateWarpAccount(ctx, row); err != nil {
		s.forget(nodeID, p, x)
		if errors.Is(err, store.ErrConflict) {
			return store.WarpAccountRow{}, fail(connect.CodeFailedPrecondition, "account_exists")
		}
		return store.WarpAccountRow{}, s.internal("store account", err)
	}
	s.log.Info("warp: account registered", "node", nodeID, "admin", actor)
	s.audit(ctx, actor, "warp_register", map[string]string{"node_id": nodeID, "node": n.Name, "tos_url": tosURL, "api": p.APIVersion})
	s.fl.StateChanged()
	return row, nil
}

// cleanTOSURL is the terms URL stored with the acceptance: what the UI showed, which must be an https URL; empty = TOSURL.
func cleanTOSURL(shown string) (string, error) {
	shown = strings.TrimSpace(shown)
	if shown == "" {
		return TOSURL, nil
	}
	u, err := url.Parse(shown)
	if err != nil || u.Scheme != "https" || u.Host == "" || len(shown) > 300 || strings.ContainsFunc(shown, func(r rune) bool { return r < 0x21 || r > 0x7e }) {
		return "", fail(connect.CodeInvalidArgument, "bad_tos_url")
	}
	return shown, nil
}

// --- import ------------------------------------------------------------------------------------------------

func (s *Service) importAccount(ctx context.Context, nodeID, profileText, accountText string) (store.WarpAccountRow, error) {
	n, err := s.node(ctx, nodeID, true)
	if err != nil {
		return store.WarpAccountRow{}, err
	}
	if !s.supports(n) {
		return store.WarpAccountRow{}, fail(connect.CodeFailedPrecondition, "agent too old")
	}
	bad := func(err error) error { return connect.NewError(connect.CodeInvalidArgument, err) }
	pr, err := parseProfile(profileText)
	if err != nil {
		return store.WarpAccountRow{}, bad(err)
	}
	var ac account
	if strings.TrimSpace(accountText) != "" {
		if ac, err = parseAccount(accountText); err != nil {
			return store.WarpAccountRow{}, bad(err)
		}
		if ac.privateKey != "" && ac.privateKey != pr.privateKey {
			return store.WarpAccountRow{}, bad(errors.New("the account file belongs to another profile"))
		}
	}
	ep, err := endpointV4(ctx, s.cfg.Resolver, pr.endpointHost)
	if err != nil {
		return store.WarpAccountRow{}, bad(err)
	}
	now := s.now()
	ports := []uint16{pr.endpointPort}
	for _, d := range defaultPorts {
		if d != pr.endpointPort {
			ports = append(ports, d)
		}
	}
	row := store.WarpAccountRow{
		NodeID: nodeID, Source: store.WarpImported, PeerPublicKey: pr.peerPublicKey, EndpointV4: ep, Ports: ports,
		AddressV4: pr.addressV4, AddressV6: pr.addressV6, MTU: pr.mtu, Enabled: true, CreatedAt: now, UpdatedAt: now,
	}
	x := secrets{PrivateKey: pr.privateKey, Token: ac.accessToken, RegID: ac.deviceID, License: ac.licenseKey}
	row.AccountType = s.accountTypeOf(ctx, nodeID, x)
	row.SecretEnc = s.seal(nodeID, x)
	actor := s.cfg.Actor(ctx)

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.st.CreateWarpAccount(ctx, row); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return store.WarpAccountRow{}, fail(connect.CodeFailedPrecondition, "account_exists")
		}
		return store.WarpAccountRow{}, s.internal("store account", err)
	}
	s.log.Info("warp: account imported", "node", nodeID, "admin", actor, "with_token", ac.accessToken != "")
	s.audit(ctx, actor, "warp_import", map[string]string{"node_id": nodeID, "node": n.Name, "with_token": fmt.Sprint(ac.accessToken != "")})
	s.fl.StateChanged()
	return row, nil
}

// accountTypeOf asks Cloudflare for the type of an imported account ("free" or "plus"); "" without a token or when
// Cloudflare does not answer: an import must not fail on it, and the next read of the account fills it in.
func (s *Service) accountTypeOf(ctx context.Context, nodeID string, x secrets) string {
	if !x.hasToken() {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	p := s.params(ctx)
	c, err := s.cfg.NewClient(p)
	if err != nil {
		return ""
	}
	reg, err := c.Get(ctx, p, x.RegID, x.Token)
	if err != nil {
		s.log.Warn("warp: read the type of an imported account failed", "code", "warp_account_type_failed", "node", nodeID, "status", apiStatus(err), "err", err)
		return ""
	}
	return reg.AccountType
}

// --- WARP+ license key -------------------------------------------------------------------------------------

// cleanLicense checks what the owner typed before Cloudflare is asked: a WARP+ key is three groups of letters and digits
// joined by dashes (26 characters today); the check is loose so that a change of the format does not lock the box.
func cleanLicense(key string) (string, error) {
	key = strings.TrimSpace(key)
	if len(key) < 16 || len(key) > 64 || strings.ContainsFunc(key, func(r rune) bool {
		return r != '-' && (r < '0' || r > '9') && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z')
	}) {
		return "", fail(connect.CodeInvalidArgument, "license_invalid")
	}
	return key, nil
}

// bindLicense binds key to the account's device at Cloudflare and reads the device back: the account type it reports
// now. "" (and no error) when the bind went through but the read did not: the next read of the account fills it in.
func (s *Service) bindLicense(ctx context.Context, nodeID string, p Params, x secrets, key string) (string, error) {
	c, err := s.cfg.NewClient(p)
	if err != nil {
		return "", err
	}
	if err := c.SetLicense(ctx, p, x.RegID, x.Token, key); err != nil {
		return "", err
	}
	reg, err := c.Get(ctx, p, x.RegID, x.Token)
	if err != nil {
		s.log.Warn("warp: read the account after binding a license failed", "code", "warp_account_type_failed", "node", nodeID, "status", apiStatus(err), "err", err)
		return "", nil
	}
	return reg.AccountType, nil
}

// carryLicense binds the owner's key of the replaced account to the new device (row and x: the new account, which is stored
// already and whose old device is gone) and stores the result. A refusal does not fail the re-registration: the account stays
// "free" and x.LicenseError says why, which the card shows. It returns "applied", or that reason.
func (s *Service) carryLicense(ctx context.Context, p Params, key string, row *store.WarpAccountRow, x *secrets) string {
	x.PlusKey = key // kept either way: the owner's key outlives a refusal, the next re-registration tries it again
	license := "applied"
	typ, err := s.bindLicense(ctx, row.NodeID, p, *x, key)
	if err != nil {
		x.LicenseError = licenseFailure(err)
		s.log.Warn("warp: the license key was not bound to the new device", "code", "warp_license_carry_failed", "node", row.NodeID, "reason", x.LicenseError, "status", apiStatus(err), "err", err)
		license = x.LicenseError
	} else if typ != "" {
		row.AccountType = typ
	}
	row.SecretEnc = s.seal(row.NodeID, *x)
	if err := s.st.SetWarpSecret(ctx, row.NodeID, row.SecretEnc, row.AccountType, s.now()); err != nil {
		s.log.Warn("warp: the license result was not stored", "code", "warp_license_store_failed", "node", row.NodeID, "err", err)
	}
	return license
}

// setLicense is "Set the WARP+ key": bind it to the node's device, keep it sealed with the account's secrets and take the
// account type Cloudflare reports. Nothing is stored when Cloudflare refuses.
func (s *Service) setLicense(ctx context.Context, nodeID, key string) (store.WarpAccountRow, error) {
	key, err := cleanLicense(key)
	if err != nil {
		return store.WarpAccountRow{}, err
	}
	n, err := s.node(ctx, nodeID, true)
	if err != nil {
		return store.WarpAccountRow{}, err
	}
	// A browser that goes away must not leave a key bound at Cloudflare that the panel never stored.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	actor := s.cfg.Actor(ctx)

	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.st.WarpAccount(ctx, nodeID)
	if err != nil {
		return store.WarpAccountRow{}, s.accountErr("load account", err)
	}
	x, err := s.open(a)
	if err != nil {
		return store.WarpAccountRow{}, s.internal("open secrets (wrong master key?)", err)
	}
	if !x.hasToken() {
		return store.WarpAccountRow{}, fail(connect.CodeFailedPrecondition, "no_token")
	}
	typ, err := s.bindLicense(ctx, nodeID, s.params(ctx), x, key)
	if err != nil {
		return store.WarpAccountRow{}, s.licenseErr(nodeID, err)
	}
	x.PlusKey, x.LicenseError = key, ""
	if typ != "" {
		a.AccountType = typ
	}
	if err := s.st.SetWarpSecret(ctx, nodeID, s.seal(nodeID, x), a.AccountType, s.now()); err != nil {
		return store.WarpAccountRow{}, s.accountErr("store license", err)
	}
	s.log.Info("warp: license key set", "node", nodeID, "admin", actor, "type", a.AccountType)
	s.audit(ctx, actor, "warp_license", map[string]string{"node_id": nodeID, "node": n.Name, "account_type": a.AccountType})
	return s.st.WarpAccount(ctx, nodeID)
}

// --- enable, refresh, delete -------------------------------------------------------------------------------

func (s *Service) setEnabled(ctx context.Context, nodeID string, enabled bool) (store.WarpAccountRow, error) {
	if _, err := s.node(ctx, nodeID, false); err != nil {
		return store.WarpAccountRow{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.st.SetWarpEnabled(ctx, nodeID, enabled, s.now()); err != nil {
		return store.WarpAccountRow{}, s.accountErr("set enabled", err)
	}
	row, err := s.st.WarpAccount(ctx, nodeID)
	if err != nil {
		return store.WarpAccountRow{}, s.accountErr("load account", err)
	}
	action := "warp_disable"
	if enabled {
		action = "warp_enable"
	}
	s.audit(ctx, s.cfg.Actor(ctx), action, map[string]string{"node_id": nodeID})
	s.fl.StateChanged()
	return row, nil
}

// restart is "Restart WARP": pause, wait until the node confirms the paused state (or restartPolls run out), resume.
// The resume always goes out, on a context the caller cannot cancel: the call must never leave WARP paused. It
// reports whether the node confirmed the pause.
func (s *Service) restart(ctx context.Context, nodeID string) (store.WarpAccountRow, bool, error) {
	n, err := s.node(ctx, nodeID, true)
	if err != nil {
		return store.WarpAccountRow{}, false, err
	}
	live, err := s.liveNode(ctx, nodeID)
	if err != nil {
		return store.WarpAccountRow{}, false, s.internal("load live node", err)
	}
	if !live.Connected {
		return store.WarpAccountRow{}, false, fail(connect.CodeFailedPrecondition, "node_offline")
	}
	ctx = context.WithoutCancel(ctx)
	actor := s.cfg.Actor(ctx)
	// Held from the pause to the resume: an owner's pause (setEnabled) in between waits and then wins, instead of being
	// undone by the resume. Nothing the node's apply needs takes it: Spec only reads, and the fleet calls RefreshByNode and
	// AutoReregister off the stream's goroutine.
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.st.WarpAccount(ctx, nodeID)
	switch {
	case err != nil:
		return store.WarpAccountRow{}, false, s.accountErr("load account", err)
	case !a.Enabled:
		return store.WarpAccountRow{}, false, fail(connect.CodeFailedPrecondition, "account_paused")
	}
	if err := s.st.SetWarpEnabled(ctx, nodeID, false, s.now()); err != nil {
		return store.WarpAccountRow{}, false, s.accountErr("pause", err)
	}
	s.fl.StateChanged()
	confirmed := s.waitApplied(ctx, nodeID)
	if err := s.st.SetWarpEnabled(ctx, nodeID, true, s.now()); err != nil {
		return store.WarpAccountRow{}, false, s.accountErr("resume", err)
	}
	s.fl.StateChanged()
	s.audit(ctx, actor, "warp_restart", map[string]string{"node_id": nodeID, "node": n.Name, "confirmed": fmt.Sprint(confirmed)})
	row, err := s.st.WarpAccount(ctx, nodeID)
	if err != nil {
		return store.WarpAccountRow{}, false, s.accountErr("load account", err)
	}
	return row, confirmed, nil
}

// waitApplied reports whether the node confirmed a state with WARP paused within restartPolls looks. Any other applied
// change (a recompute that still had WARP on) does not count: the tunnel would not have been torn down.
func (s *Service) waitApplied(ctx context.Context, nodeID string) bool {
	for range s.cfg.RestartPolls {
		if s.fl.WarpPauseApplied(ctx, nodeID) {
			return true
		}
		if s.cfg.Sleep(ctx, restartPoll) != nil {
			return false
		}
	}
	return false
}

// warpInbounds lists the node's enabled profiles whose exit is WARP, with their open sessions now.
func (s *Service) warpInbounds(ctx context.Context, nodeID string) ([]*adminv1.WarpInbound, error) {
	rows, err := s.st.FleetInbounds(ctx, nodeID, true)
	if err != nil {
		return nil, err
	}
	online := s.fl.OnlineByInbound(ctx)
	var out []*adminv1.WarpInbound
	for _, r := range rows {
		var v struct {
			Egress string `json:"egress"`
		}
		if json.Unmarshal([]byte(r.Settings), &v) == nil && v.Egress == "warp" {
			out = append(out, &adminv1.WarpInbound{InboundId: r.ID, ProfileName: r.ProfileName, Online: uint32(online[r.ID])})
		}
	}
	return out, nil
}

func (s *Service) accountErr(what string, err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return fail(connect.CodeFailedPrecondition, "no_account")
	}
	return s.internal(what, err)
}

// refresh reads the account back from Cloudflare. A token that Cloudflare no longer accepts marks the account
// "needs attention" (the owner decides) instead of touching it. The caller holds s.mu.
func (s *Service) refreshLocked(ctx context.Context, nodeID, actor string) (store.WarpAccountRow, error) {
	a, err := s.st.WarpAccount(ctx, nodeID)
	if err != nil {
		return store.WarpAccountRow{}, s.accountErr("load account", err)
	}
	x, err := s.open(a)
	if err != nil {
		return store.WarpAccountRow{}, s.internal("open secrets (wrong master key?)", err)
	}
	if !x.hasToken() {
		return store.WarpAccountRow{}, fail(connect.CodeFailedPrecondition, "no_token")
	}
	p := s.params(ctx)
	c, err := s.cfg.NewClient(p)
	if err != nil {
		return store.WarpAccountRow{}, s.internal("cloudflare client", err)
	}
	reg, err := c.Get(ctx, p, x.RegID, x.Token)
	if err != nil {
		if revoked(err) {
			if aerr := s.st.SetWarpAttention(ctx, nodeID, attentionRevoked, s.now()); aerr != nil {
				s.log.Warn("warp: record attention", "code", "warp_attention_record_failed", "node", nodeID, "err", aerr)
			}
		}
		return store.WarpAccountRow{}, s.cloudflareErr(nodeID, "refresh", err)
	}
	err = s.st.UpdateWarpRefresh(ctx, nodeID, store.WarpRefresh{Attention: a.Attention, AttentionAt: a.UpdatedAt, PeerPublicKey: reg.PeerPublicKey, EndpointV4: reg.EndpointV4,
		EndpointV6: reg.EndpointV6, Ports: reg.Ports, AddressV4: reg.AddressV4, AddressV6: reg.AddressV6, ClientID: reg.ClientID,
		UseReserved: a.UseReserved && reg.ClientID != "", AccountType: reg.AccountType}, s.now())
	if err != nil {
		return store.WarpAccountRow{}, s.accountErr("store refresh", err)
	}
	s.audit(ctx, actor, "warp_refresh", map[string]string{"node_id": nodeID})
	s.fl.StateChanged()
	return s.st.WarpAccount(ctx, nodeID)
}

// RefreshByNode is for the fleet module: a node whose WARP cannot heal itself asked the panel to read the account
// again (agent.proto warp ladder, read-only at Cloudflare). It creates nothing.
func (s *Service) RefreshByNode(ctx context.Context, nodeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.refreshLocked(ctx, nodeID, "system")
	return err
}

func (s *Service) delete(ctx context.Context, nodeID, confirmName string) (remoteDeleted bool, err error) {
	n, err := s.node(ctx, nodeID, false)
	if err != nil {
		return false, err
	}
	if confirmName != n.Name {
		return false, fail(connect.CodeInvalidArgument, "confirm_name_mismatch")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.st.WarpAccount(ctx, nodeID)
	if err != nil {
		return false, s.accountErr("load account", err)
	}
	x, err := s.open(a)
	if err != nil {
		s.log.Error("warp: open secrets (wrong master key?); deleting the local account only", "code", "warp_secret_open_failed", "node", nodeID, "err", err)
	}
	remote := s.forget(nodeID, s.params(ctx), x)
	if err := s.st.DeleteWarpAccount(ctx, nodeID); err != nil {
		return false, s.accountErr("delete account", err)
	}
	actor := s.cfg.Actor(ctx)
	s.log.Info("warp: account deleted", "node", nodeID, "admin", actor, "remote_deleted", remote)
	s.audit(ctx, actor, "warp_delete", map[string]string{"node_id": nodeID, "node": n.Name, "tos_url": a.TOSURL, "remote_deleted": fmt.Sprint(remote)})
	s.fl.StateChanged()
	return remote, nil
}

// What the check before an automatic replacement found (warp_account.attention, GetWarpResponse.attention_reason).
const (
	attentionRevoked    = "revoked"
	attentionLadder     = "down_after_ladder"  // the node's own words: it ran out of ways to recover
	attentionChecking   = "account_checking"   // the panel is asking Cloudflare now
	attentionAlive      = "account_alive"      // Cloudflare knows the account: the link is what is down
	attentionUnanswered = "account_unanswered" // no answer, a rate limit, a refusal that says nothing about the account
)

// accountCheckTimeout bounds that question, below the 25 s the Cloudflare edition has for the whole job.
const accountCheckTimeout = 15 * time.Second

// attentionShown is the attention the card gets. A check cut off by a restart of the panel must not read "checking" for good.
func attentionShown(a store.WarpAccountRow, now time.Time) string {
	if a.Attention == attentionChecking && now.Sub(a.UpdatedAt) > 2*time.Minute {
		return attentionLadder
	}
	return a.Attention
}

// confirmRevoked asks Cloudflare whether the account is really gone and records the answer for the card. Only a plain
// "revoked" is a yes. The records step from one state to the next, so a tunnel that came up meanwhile (it clears the
// attention), or another trouble of the node, wins and nothing is replaced. The caller holds s.mu.
func (s *Service) confirmRevoked(ctx context.Context, a store.WarpAccountRow, x secrets, p Params) (bool, error) {
	c, err := s.cfg.NewClient(p)
	if err != nil {
		return false, s.internal("cloudflare client", err)
	}
	if ok, err := s.st.MoveWarpAttention(ctx, a.NodeID, a.Attention, attentionChecking, s.now()); err != nil || !ok {
		return false, err
	}
	getCtx, cancel := context.WithTimeout(ctx, accountCheckTimeout)
	_, err = c.Get(getCtx, p, x.RegID, x.Token)
	cancel()
	found := attentionUnanswered
	switch {
	case err == nil:
		found = attentionAlive
	case revoked(err):
		found = attentionRevoked
	}
	s.log.Info("warp: account checked before a replacement", "node", a.NodeID, "found", found, "status", apiStatus(err), "err", err)
	// the answer is recorded also when the caller's time ran out on the question
	setCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	ok, err := s.st.MoveWarpAttention(setCtx, a.NodeID, attentionChecking, found, s.now())
	return ok && found == attentionRevoked, err
}

// AutoReregister is for the fleet module, when a node reports that its WARP needs attention: with the owner's
// auto_reregister switch on (off by default; turning it on accepts the terms for future accounts too), an account
// that came from a registration is replaced by a new registration once Cloudflare confirms that it is revoked
// (confirmRevoked), at most once an hour per node. Without that answer the account stays, and the node's next round of
// its ladder, about 10 minutes later, asks again. The old account stays until the new one is stored. It reports whether
// a new account was made.
func (s *Service) AutoReregister(ctx context.Context, nodeID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.params(ctx)
	if !p.AutoReregister {
		return false, nil
	}
	a, err := s.st.WarpAccount(ctx, nodeID)
	if err != nil || a.Source != store.WarpRegistered || a.Attention != attentionLadder && a.Attention != attentionRevoked {
		return false, nil // another trouble of the node (a table in use) is not the account's, and its words stay on the card
	}
	old, err := s.open(a)
	if err != nil {
		return false, s.internal("open secrets (wrong master key?)", err)
	}
	if !old.hasToken() {
		return false, nil // nothing to ask Cloudflare with, so nothing can confirm that the account is gone
	}
	if gone, err := s.confirmRevoked(ctx, a, old, p); err != nil || !gone {
		return false, err
	}
	key := "warp.auto_reregister." + nodeID
	var last time.Time
	raw, err := s.st.Setting(ctx, key)
	if err == nil {
		ns, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil {
			return false, s.internal("read auto-registration limit", parseErr)
		}
		last = time.Unix(0, ns)
	} else if !errors.Is(err, store.ErrNotFound) {
		return false, s.internal("read auto-registration limit", err)
	}
	now := s.now()
	if !last.IsZero() && now.Sub(last) < time.Hour {
		return false, nil
	}
	// nothing would be sent, so the hour is not spent on it; the second is for the two calls below
	if s.quiet.Sub(now) > maxQuietWait || !timeToRegister(ctx, s.beforeRegister()+time.Second) {
		return false, nil
	}
	n, err := s.node(ctx, nodeID, true)
	if err != nil {
		return false, err
	}
	attemptAt := s.now()
	if err := s.st.SetSettings(ctx, map[string]string{key: strconv.FormatInt(attemptAt.UnixNano(), 10)}); err != nil {
		return false, s.internal("save auto-registration limit", err)
	}
	row, x, err := s.registerWith(ctx, n, p, TOSURL, "auto")
	if err != nil {
		return false, err
	}
	x.PlusKey = old.PlusKey // bound below, once the old device is gone (see register)
	row.SecretEnc = s.seal(nodeID, x)
	row.Enabled, row.CreatedAt = a.Enabled, a.CreatedAt
	if err := s.st.ReplaceWarpAccount(ctx, row); err != nil {
		s.forget(nodeID, p, x)
		return false, s.internal("replace account", err)
	}
	s.forget(nodeID, p, old)
	license := "none"
	if old.PlusKey != "" {
		license = s.carryLicense(ctx, p, old.PlusKey, &row, &x)
	}
	s.log.Info("warp: account re-registered automatically", "node", nodeID)
	s.audit(ctx, "system", "warp_reregister", map[string]string{"node_id": nodeID, "node": n.Name, "tos_url": TOSURL, "license": license})
	s.fl.StateChanged()
	return true, nil
}

// --- for the fleet module ----------------------------------------------------------------------------------

// Spec is the node's WarpSpec for the desired state: nil when the node has no account. An account that is paused
// (enabled = false) is returned with Enabled false, which tears the tunnel down on the node and makes every inbound
// with egress "warp" fail closed. The caller must send it only to a stream that listed agentcap.Warp.
func (s *Service) Spec(ctx context.Context, nodeID string) (*plugin.WarpSpec, error) {
	a, err := s.st.WarpAccount(ctx, nodeID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	x, err := s.open(a)
	if err != nil {
		return nil, fmt.Errorf("warp account of %s: %w", nodeID, err)
	}
	return specOf(a, x.PrivateKey), nil
}

func specOf(a store.WarpAccountRow, privateKey string) *plugin.WarpSpec {
	sp := &plugin.WarpSpec{
		Enabled: a.Enabled, PrivateKey: privateKey, PeerPublicKey: a.PeerPublicKey, EndpointV4: a.EndpointV4,
		// Never the IPv6 endpoint. Dead IPv6 that looks configured black-holes the tunnel;
		// send it once the panel has a preflight that proves IPv6 to Cloudflare works from the node.
		EndpointV6: "", Ports: a.Ports, AddressV4: a.AddressV4, AddressV6: a.AddressV6, MTU: uint16(a.MTU), Backend: "auto",
	}
	if a.UseReserved {
		if id, err := base64.StdEncoding.DecodeString(a.ClientID); err == nil && len(id) >= 3 {
			sp.Reserved = id[:3]
		}
	}
	return sp
}

// exitCountry takes a node's word for the country of its exit only as two letters, never "XX" (Cloudflare: unknown).
func exitCountry(v string) string {
	v = strings.ToUpper(v)
	if len(v) != 2 || v[0] < 'A' || v[0] > 'Z' || v[1] < 'A' || v[1] > 'Z' || v == "XX" {
		return ""
	}
	return v
}

// StoreHealth keeps the last WarpHealth a node reported (StatsBatch.warp), for GetWarp and the node badge. A node
// without an account is ignored.
func (s *Service) StoreHealth(ctx context.Context, nodeID string, h *agentv1.WarpHealth) error {
	if h == nil {
		return nil
	}
	health := proto.Clone(h).(*agentv1.WarpHealth)
	health.Backend = store.CleanClip(health.Backend, 32)
	health.Endpoint = store.CleanClip(health.Endpoint, 64)
	health.WarpFlag = store.CleanClip(health.WarpFlag, 16)
	health.Colo = store.CleanClip(health.Colo, 16)
	health.ExitCountry = exitCountry(health.ExitCountry)
	health.LastError = store.CleanClip(health.LastError, 128)
	if health.ProbeCloudflare != nil {
		health.ProbeCloudflare.FailureCode = store.CleanClip(health.ProbeCloudflare.FailureCode, 64)
	}
	if health.ProbeOther != nil {
		health.ProbeOther.FailureCode = store.CleanClip(health.ProbeOther.FailureCode, 64)
	}
	b, err := protojson.Marshal(health)
	if err != nil {
		return err
	}
	if err := s.st.SetWarpHealth(ctx, nodeID, string(b), s.now()); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return nil
}

// NeedsAttention records (or clears, with "") why the owner has to decide; the node event warp_needs_attention
// {reason} ends here. A node without an account is ignored.
func (s *Service) NeedsAttention(ctx context.Context, nodeID, reason string) error {
	if err := s.st.SetWarpAttention(ctx, nodeID, reason, s.now()); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return nil
}
