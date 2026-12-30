package auth

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/securitylimit"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

func init() {
	// Cheap argon2 for the unit tests; the httpserver tests run the real cost.
	argon.time, argon.memKiB, argon.threads = 1, 8, 1
}

func newTestService(t *testing.T) (*Service, *store.Store, *time.Time) {
	t.Helper()
	clock := time.Now()
	clockPtr := &clock
	limiter := authTestLimiter{Memory: securitylimit.NewMemory(func() time.Time { return *clockPtr }, 0)}
	return newTestServiceWithLimiter(t, limiter, clockPtr)
}

func newTestServiceWithLimiter(t *testing.T, limiter securitylimit.Limiter, clock *time.Time) (*Service, *store.Store, *time.Time) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	v, err := vault.New(bytes.Repeat([]byte{3}, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(st, Config{RPID: "localhost", Origins: []string{"http://localhost:8081"}, Vault: v, Limiter: limiter}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return *clock }
	s.sleep = func(context.Context, time.Duration) error { return nil } // the slowdown is checked by its own tests
	return s, st, clock
}

type authTestLimiter struct {
	*securitylimit.Memory
}

func (l authTestLimiter) Take(ctx context.Context, b securitylimit.Bucket, key string) (securitylimit.Decision, error) {
	if b.Name == "auth" {
		return securitylimit.Decision{Allowed: true}, nil
	}
	return l.Memory.Take(ctx, b, key)
}

func TestAuthBurstRateLimit(t *testing.T) {
	clock := time.Now()
	clockPtr := &clock
	limiter := securitylimit.NewMemory(func() time.Time { return *clockPtr }, 0)
	s, _, limiterClock := newTestServiceWithLimiter(t, limiter, clockPtr)
	req := connect.NewRequest(&adminv1.BeginSetupRequest{})
	for i := 0; i < 10; i++ {
		if err := s.rateLimited(context.Background(), req); err != nil {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	if err := s.rateLimited(context.Background(), req); codeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("11th rapid attempt: %v", err)
	}
	*limiterClock = limiterClock.Add(3 * time.Second)
	if err := s.rateLimited(context.Background(), req); err != nil {
		t.Fatalf("attempt after one refill: %v", err)
	}
}

func makeAdmin(t *testing.T, s *Service, st *store.Store) store.Admin {
	t.Helper()
	ctx := context.Background()
	tok, err := IssueSetupToken(ctx, st, s.now())
	if err != nil {
		t.Fatal(err)
	}
	a := store.Admin{ID: store.NewID("adm_"), DisplayName: "A", Role: store.RoleOwner, UserHandle: []byte("h")}
	pk := store.Passkey{ID: store.NewID("pk_"), AdminID: a.ID, CredentialID: []byte("c"), PublicKey: []byte("k")}
	if err := st.CreateFirstAdmin(ctx, hashToken(tok), s.now(), a, pk); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestSessionLifetimes(t *testing.T) {
	s, st, clock := newTestService(t)
	ctx := context.Background()
	a := makeAdmin(t, s, st)

	cookie, err := s.newSession(ctx, a.ID, "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	if !cookie.Secure || !cookie.HttpOnly || cookie.Name != "__Host-sid" || cookie.Path != "/" || cookie.Domain != "" {
		t.Fatalf("cookie: %+v", cookie)
	}
	if got, err := s.resolve(ctx, cookie.Value); err != nil || got.ID != a.ID {
		t.Fatalf("fresh session: %v", err)
	}

	// Activity within the idle window keeps the session alive for longer than 12 h in total...
	for range 4 {
		*clock = clock.Add(SessionIdleTTL - time.Hour)
		if _, err := s.resolve(ctx, cookie.Value); err != nil {
			t.Fatalf("active session expired at %v: %v", clock.Sub(time.Now()), err)
		}
	}
	// ...but 12 h of silence ends it, and it is gone for good.
	*clock = clock.Add(SessionIdleTTL)
	if _, err := s.resolve(ctx, cookie.Value); err == nil {
		t.Fatal("idle session still valid")
	}
	*clock = clock.Add(-SessionIdleTTL + time.Minute)
	if _, err := s.resolve(ctx, cookie.Value); err == nil {
		t.Fatal("expired session came back")
	}

	// The 30 day absolute limit applies however active the session is.
	cookie, _ = s.newSession(ctx, a.ID, "", "")
	start := *clock
	for clock.Add(6 * time.Hour).Before(start.Add(SessionMaxAge)) {
		*clock = clock.Add(6 * time.Hour)
		if _, err := s.resolve(ctx, cookie.Value); err != nil {
			t.Fatalf("session died early after %v: %v", clock.Sub(start), err)
		}
	}
	*clock = start.Add(SessionMaxAge)
	if _, err := s.resolve(ctx, cookie.Value); err == nil {
		t.Fatal("session outlived the absolute limit")
	}

	// Only the hash is stored.
	cookie, _ = s.newSession(ctx, a.ID, "", "")
	var n int
	st.R.QueryRow(`SELECT count(*) FROM session WHERE token_hash = ?`, []byte(cookie.Value)).Scan(&n)
	if n != 0 {
		t.Error("plaintext session token stored")
	}
}

// Logout is public: a call without a session (none, or a forged cookie) must not write to the audit log, which is
// never pruned, or anyone who reaches the admin could grow it at the request rate. A real logout is audited once.
func TestLogoutAuditsOnlyARealSession(t *testing.T) {
	s, st, _ := newTestService(t)
	ctx := context.Background()
	a := makeAdmin(t, s, st)
	count := func() int {
		t.Helper()
		rows, err := st.ListAudit(ctx, "", 0, 500)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, r := range rows {
			if r.Action == "logout" {
				n++
			}
		}
		return n
	}
	logout := func(cookie string) {
		t.Helper()
		req := connect.NewRequest(&adminv1.LogoutRequest{})
		if cookie != "" {
			req.Header().Set("Cookie", CookieName+"="+cookie)
		}
		resp, err := s.Logout(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if c := resp.Header().Get("Set-Cookie"); !strings.Contains(c, CookieName+"=") || !strings.Contains(c, "Max-Age=0") {
			t.Errorf("logout did not clear the cookie: %q", c)
		}
	}
	for range 50 {
		logout("")
		logout("forged-session-token")
	}
	if n := count(); n != 0 {
		t.Fatalf("anonymous logouts wrote %d audit rows", n)
	}
	cookie, err := s.newSession(ctx, a.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	logout(cookie.Value)
	if n := count(); n != 1 {
		t.Fatalf("a real logout wrote %d audit rows, want 1", n)
	}
	if _, err := s.resolve(ctx, cookie.Value); err == nil {
		t.Fatal("the session survived the logout")
	}
	logout(cookie.Value) // the cookie of a session that is gone: nothing more to audit
	if n := count(); n != 1 {
		t.Fatalf("a second logout with a dead cookie was audited: %d rows", n)
	}
}

// A logout ends the remote sign-in to a router that the admin has open: the nodes are told and the journal says so.
func TestLogoutEndsRouterSignIns(t *testing.T) {
	s, st, _ := newTestService(t)
	ctx := context.Background()
	a := makeAdmin(t, s, st)
	told := 0
	s.SetRouterLoginsEnded(func() { told++ })
	byID := false // through EndSession of the current session, which is a logout too
	logout := func() {
		t.Helper()
		cookie, err := s.newSession(ctx, a.ID, "", "")
		if err != nil {
			t.Fatal(err)
		}
		req := connect.NewRequest(&adminv1.LogoutRequest{})
		req.Header().Set("Cookie", CookieName+"="+cookie.Value)
		if byID {
			end := connect.NewRequest(&adminv1.EndSessionRequest{Id: hex.EncodeToString(hashToken(cookie.Value))})
			end.Header().Set("Cookie", CookieName+"="+cookie.Value)
			_, err = s.EndSession(context.WithValue(ctx, adminKey{}, a), end)
		} else {
			_, err = s.Logout(ctx, req)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.resolve(ctx, cookie.Value); err == nil {
			t.Fatal("the session is still there")
		}
	}
	logout()
	if told != 0 {
		t.Fatal("the nodes were told of a logout without a sign-in")
	}
	for _, q := range []string{
		`INSERT INTO user_group (id, name, created_at) VALUES ('grp_g', 'g', 1)`,
		`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_g', 'alice', 'grp_g', 1, x'01', x'02', 1)`,
		`INSERT INTO device (id, user_id, kind, hwid_hash, key_hash, enrol_token_hash, first_seen_at, last_seen_at, created_at)
			VALUES ('dev_g', 'usr_g', 'link', zeroblob(32), zeroblob(32), zeroblob(32), 1, 1, 1)`,
		`INSERT INTO router_login (id, device_id, public_key, command_id, addrs_json, actor, created_at) VALUES ('lgn_1', 'dev_g', zeroblob(32), 'rcm_1', '[]', '` + a.ID + `', 1)`,
	} {
		if _, err := st.W.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	logout()
	if told != 1 {
		t.Fatalf("the nodes were told %d times, want 1", told)
	}
	rows, err := st.ListAudit(ctx, "", 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(rows, func(r store.AuditRow) bool {
		return r.Action == "router_login_closed" && r.Actor == a.ID && strings.Contains(r.Params, "lgn_1") && strings.Contains(r.Params, "dev_g")
	}) {
		t.Fatal("the end of the sign-in is not in the journal")
	}

	if _, err := st.W.ExecContext(ctx, `UPDATE router_login SET state = 'preparing', closed_at = 0`); err != nil {
		t.Fatal(err)
	}
	byID = true
	logout()
	if told != 2 {
		t.Fatalf("ending the current session: the nodes were told %d times in all, want 2", told)
	}
}

func TestCeremonyGetConsumeWrongKindAndExpires(t *testing.T) {
	s, _, clock := newTestService(t)
	ctx := context.Background()
	id, err := s.putCeremony(ctx, &ceremony{kind: "login"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.getCeremony(ctx, id, "setup"); err != nil || ok {
		t.Fatal("ceremony of the wrong kind accepted")
	}
	if _, ok, err := s.getCeremony(ctx, id, "login"); err != nil || ok {
		t.Fatal("wrong-kind finish did not consume the ceremony")
	}
	id, _ = s.putCeremony(ctx, &ceremony{kind: "login"})
	_, ok, err := s.getCeremony(ctx, id, "login")
	if err != nil || !ok {
		t.Fatal("fresh ceremony rejected")
	}
	if consumed, err := s.st.ConsumeAuthCeremony(ctx, id); err != nil || !consumed {
		t.Fatalf("consume ceremony: consumed=%v err=%v", consumed, err)
	}
	if _, ok, err := s.getCeremony(ctx, id, "login"); err != nil || ok {
		t.Fatal("consumed ceremony was reused")
	}
	id, _ = s.putCeremony(ctx, &ceremony{kind: "login"})
	*clock = clock.Add(CeremonyTTL + time.Second)
	if _, ok, err := s.getCeremony(ctx, id, "login"); err != nil || ok {
		t.Fatal("expired ceremony accepted")
	}
}

func TestSetupTokenIssue(t *testing.T) {
	s, st, _ := newTestService(t)
	ctx := context.Background()
	t1, err := IssueSetupToken(ctx, st, s.now())
	if err != nil || len(t1) < 43 {
		t.Fatalf("token: %q %v", t1, err)
	}
	t2, _ := IssueSetupToken(ctx, st, s.now())
	if t1 == t2 {
		t.Fatal("tokens repeat")
	}
	if err := st.CheckSetupToken(ctx, hashToken(t1), s.now()); !errors.Is(err, store.ErrSetupClosed) {
		t.Fatal("older token still valid after a new one was issued")
	}
	if err := st.CheckSetupToken(ctx, hashToken(t2), s.now()); err != nil {
		t.Fatal(err)
	}
	if err := st.CheckSetupToken(ctx, hashToken(t2), s.now().Add(SetupTokenTTL+time.Second)); !errors.Is(err, store.ErrSetupClosed) {
		t.Fatal("token outlived its 30 minute TTL")
	}
	makeAdmin(t, s, st)
	if _, err := IssueSetupToken(ctx, st, s.now()); !errors.Is(err, ErrAdminExists) {
		t.Fatalf("token issued although an admin exists: %v", err)
	}
}
