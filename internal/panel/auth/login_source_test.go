package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
)

// loginFrom serves the auth handler over HTTP behind a trusted proxy, so each attempt can come from its own address.
func loginFrom(t *testing.T, s *Service) func(from, login, pw, code string) error {
	t.Helper()
	s.trust = NewProxyTrust(mustProxies(t, "127.0.0.0/8"))
	mux := http.NewServeMux()
	p, h := s.Handler()
	mux.Handle(p, s.RequireSession(h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cli := adminv1connect.NewAuthServiceClient(srv.Client(), srv.URL)
	return func(from, login, pw, code string) error {
		r := connect.NewRequest(&adminv1.PasswordLoginRequest{Login: login, Password: pw, TotpCode: code})
		r.Header().Set("X-Forwarded-For", from)
		_, err := cli.PasswordLogin(context.Background(), r)
		return err
	}
}

// A stranger's wrong guesses lock his own address for the login, not the owner's sign-in from elsewhere.
func TestStrangerCannotLockOwnerOut(t *testing.T) {
	s, st, clock := newTestService(t)
	_, secret := passwordAdmin(t, s, st, "ada")
	*clock = clock.Add(31 * time.Second) // setup used the current authenticator step; a code works once
	attempt := loginFrom(t, s)

	const stranger, owner = "203.0.113.50", "198.51.100.7"
	for i := range MaxSignInFailures + 3 {
		if codeOf(attempt(stranger, "ada", "wrong password here", "000000")) != connect.CodeUnauthenticated {
			t.Fatalf("guess %d", i)
		}
	}
	// The stranger is locked even with the right credentials ...
	good := totpCode(secret, totpStep(*clock))
	if f := failureOf(t, attempt(stranger, "ada", testPassword, good)); f.LockedUntilUnix == 0 || f.AttemptsLeft != 0 {
		t.Fatalf("stranger not locked: %+v", f)
	}
	// ... and the owner, from another address, gets in with the code the stranger could not use.
	if err := attempt(owner, "ada", testPassword, good); err != nil {
		t.Fatalf("owner locked out by a stranger: %v", err)
	}
}

// One login guessed from many addresses is slowed down, never locked, and the slowdown is capped.
func TestLoginFromManySourcesIsSlowedNotLocked(t *testing.T) {
	s, st, clock := newTestService(t)
	_, secret := passwordAdmin(t, s, st, "ada")
	*clock = clock.Add(31 * time.Second)
	var mu sync.Mutex
	var waits []time.Duration
	s.sleep = func(_ context.Context, d time.Duration) error {
		mu.Lock()
		waits = append(waits, d)
		mu.Unlock()
		return nil
	}
	attempt := loginFrom(t, s)

	for i := range 30 { // 30 addresses, one wrong guess each: no pair or source gets near its limit
		if codeOf(attempt(fmt.Sprintf("203.0.113.%d", i+1), "ada", "wrong password here", "000000")) != connect.CodeUnauthenticated {
			t.Fatalf("guess %d", i)
		}
	}
	mu.Lock()
	n, last := len(waits), time.Duration(0)
	if n > 0 {
		last = waits[n-1]
	}
	for i, d := range waits {
		if d <= 0 || d > loginSlowdownMax || (i > 0 && d < waits[i-1]) {
			t.Errorf("wait %d = %v: want growing, within (0, %v]", i, d, loginSlowdownMax)
		}
	}
	mu.Unlock()
	if n != 30-loginSlowdownFree || last != loginSlowdownMax {
		t.Fatalf("%d waits, last %v; want %d, %v", n, last, 30-loginSlowdownFree, loginSlowdownMax)
	}
	// The owner is slowed too, but signs in, and that ends the slowdown.
	if err := attempt("198.51.100.7", "ada", testPassword, totpCode(secret, totpStep(*clock))); err != nil {
		t.Fatalf("owner refused while the login is guessed from everywhere: %v", err)
	}
	mu.Lock()
	n = len(waits)
	mu.Unlock()
	if err := attempt("198.51.100.8", "ada", "wrong password here", "000000"); codeOf(err) != connect.CodeUnauthenticated {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(waits) != n {
		t.Errorf("slowdown survived a successful sign-in: %v", waits[n:])
	}
}

func TestLoginSlowdownIsBounded(t *testing.T) {
	for n, want := range map[int]time.Duration{0: 0, loginSlowdownFree: 0, loginSlowdownFree + 1: loginSlowdownStep, 1 << 30: loginSlowdownMax} {
		if got := loginSlowdown(n); got != want {
			t.Errorf("loginSlowdown(%d) = %v, want %v", n, got, want)
		}
	}
}

// The slowdown wait ends with the request instead of holding the goroutine, and takes its reservations back.
func TestLoginSlowdownEndsWithTheRequest(t *testing.T) {
	s, st, clock := newTestService(t)
	passwordAdmin(t, s, st, "ada")
	*clock = clock.Add(31 * time.Second)
	for range loginSlowdownFree {
		if _, err := st.RecordLoginFailure(context.Background(), "ada", *clock, loginNeverLocks, FailureWindow, LockDuration); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.sleep = func(ctx context.Context, d time.Duration) error { // the client leaves while the server waits
		cancel()
		return sleepCtx(ctx, d)
	}
	_, err := s.PasswordLogin(ctx, connect.NewRequest(&adminv1.PasswordLoginRequest{Login: "ada", Password: testPassword, TotpCode: "000000"}))
	if codeOf(err) != connect.CodeUnavailable {
		t.Fatalf("cancelled during the wait: %v", err)
	}
	assertNoLoginFailure(t, st, adaPair, *clock)
	assertNoLoginFailure(t, st, sourceLockPrefix+"unknown", *clock)
	if f, _ := st.LoginFailures(context.Background(), "ada", *clock, FailureWindow); f.Failures != loginSlowdownFree {
		t.Fatalf("the login count kept the cancelled attempt: %+v", f)
	}
}
