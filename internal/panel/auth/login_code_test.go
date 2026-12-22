package auth

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// The authenticator code cannot be guessed from ever new addresses by someone who knows the password: MaxCodeFailures wrong ones
// close the password sign-in of the login for a while, whatever the source, and the answer does not tell that the password is right.
func TestCodeGuessesCloseThePasswordSignIn(t *testing.T) {
	s, st, clock := newTestService(t)
	_, secret := passwordAdmin(t, s, st, "ada")
	*clock = clock.Add(31 * time.Second)
	s.sleep = func(context.Context, time.Duration) error { return nil }
	var lockouts []Event
	s.SetEventRunner(func(run func()) { run() })
	s.SetEventHook(func(e Event) {
		if e.Kind == EventLockout {
			lockouts = append(lockouts, e)
		}
	})
	attempt := loginFrom(t, s)
	n := 0
	from := func() string { n++; return fmt.Sprintf("203.0.%d.%d", n/200, n%200+1) }
	right := func() string { return totpCode(secret, totpStep(*clock)) }
	wrong := func() string {
		c := []byte(right())
		c[0] = '0' + (c[0]-'0'+5)%10 // not the code of this step, nor of its neighbours in this test's few steps
		return string(c)
	}

	for i := range MaxCodeFailures {
		if codeOf(attempt(from(), "ada", testPassword, wrong())) != connect.CodeUnauthenticated {
			t.Fatalf("guess %d", i)
		}
	}
	closed := failureOf(t, attempt(from(), "ada", testPassword, right()))
	if badPassword := failureOf(t, attempt(from(), "ada", "wrong password here", right())); !proto.Equal(closed, badPassword) {
		t.Errorf("the answer tells a right password from a wrong one: %v, %v", closed, badPassword)
	}
	if len(lockouts) != 1 || lockouts[0].Login != "ada" || !lockouts[0].Until.Equal(clock.Add(LockDuration)) {
		t.Errorf("the owner is told once, with the end of the lock: %+v", lockouts)
	}

	// attempts during the lock do not prolong it
	*clock = clock.Add(LockDuration - time.Minute)
	if codeOf(attempt(from(), "ada", testPassword, right())) != connect.CodeUnauthenticated {
		t.Fatal("the lock ended early")
	}
	*clock = clock.Add(time.Minute + time.Second)
	if err := attempt(from(), "ada", testPassword, right()); err != nil {
		t.Fatalf("still closed after the lock: %v", err)
	}

	// a good sign-in forgets the wrong codes before it
	for round := range 2 {
		for range MaxCodeFailures - 1 {
			_ = attempt(from(), "ada", testPassword, wrong())
		}
		*clock = clock.Add(31 * time.Second)
		if err := attempt(from(), "ada", testPassword, right()); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
	}
}

// The place is taken before the code is looked at: parallel guesses do not get more of them. A wrong password takes none.
func TestParallelCodeGuessesShareTheLimit(t *testing.T) {
	s, st, clock := newTestService(t)
	for round := range 5 { // enough of them read the count before the tenth is written
		login := fmt.Sprintf("ada%d", round)
		// the writer is busy: everybody reads "not closed" first, then they write one after another
		tx, err := st.W.BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var looked atomic.Int32
		var wg sync.WaitGroup
		for range 4 * MaxCodeFailures {
			wg.Go(func() {
				if c, err := s.reserveCode(context.Background(), login, true, *clock); err != nil {
					t.Error(err)
				} else if !c.refused {
					looked.Add(1)
				}
			})
		}
		time.Sleep(50 * time.Millisecond)
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		if looked.Load() != MaxCodeFailures {
			t.Errorf("%d codes looked at, want %d", looked.Load(), MaxCodeFailures)
		}
	}
	for range 2 * MaxCodeFailures {
		if c, err := s.reserveCode(context.Background(), "bob", false, *clock); err != nil || c.counted || c.refused {
			t.Fatalf("a wrong password counted as a wrong code: %+v %v", c, err)
		}
	}
	if c, err := s.reserveCode(context.Background(), "bob", true, *clock); err != nil || c.refused || c.Failures != 1 {
		t.Errorf("wrong passwords closed the sign-in: %+v %v", c, err)
	}
}

// The two ways out for an owner whose password someone knows: a new password from an open session, and the reset on the server.
func TestNewPasswordOpensTheClosedSignIn(t *testing.T) {
	for _, way := range []string{"change", "reset"} {
		t.Run(way, func(t *testing.T) {
			s, st, clock := newTestService(t)
			_, secret := passwordAdmin(t, s, st, "ada")
			cookie := signedInPassword(t, s, clock, "ada", testPassword, secret)
			for range MaxCodeFailures + 1 {
				if _, err := s.reserveCode(context.Background(), "ada", true, *clock); err != nil {
					t.Fatal(err)
				}
			}
			password := "a new password, not the known one"
			if way == "change" {
				if _, err := s.ChangePassword(authed(t, s, cookie), cookieReq(&adminv1.ChangePasswordRequest{CurrentPassword: testPassword, NewPassword: password}, cookie)); err != nil {
					t.Fatal(err)
				}
			} else {
				r, err := ResetLogin(context.Background(), st, s.vault, ResetLoginInput{Login: "ada"}, *clock)
				if err != nil {
					t.Fatal(err)
				}
				password, secret = r.Password, secretOf(t, r.TOTPSecret)
			}
			*clock = clock.Add(31 * time.Second)
			if _, err := login(s, "ada", password, totpCode(secret, totpStep(*clock))); err != nil {
				t.Errorf("still closed: %v", err)
			}
		})
	}
}

// The lock comes with the count, and telling about it waits until the answer is out: a right password must not take longer than a
// wrong one. A right code whose credential was replaced meanwhile is not a wrong code.
func TestLockIsToldAfterTheAnswer(t *testing.T) {
	s, st, clock := newTestService(t)
	_, secret := passwordAdmin(t, s, st, "ada")
	*clock = clock.Add(31 * time.Second)
	s.sleep = func(context.Context, time.Duration) error { return nil }
	var later []func()
	s.SetEventRunner(func(run func()) { later = append(later, run) })
	rows := func() (n int) {
		t.Helper()
		if err := st.R.QueryRow(`SELECT count(*) FROM audit WHERE action = 'lockout'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	attempt := loginFrom(t, s)
	for i := range MaxCodeFailures {
		_ = attempt(fmt.Sprintf("203.0.113.%d", i+1), "ada", testPassword, "000000")
	}
	if n := rows(); n != 0 {
		t.Fatalf("%d lockout rows written before the answer", n)
	}
	for _, run := range later {
		run()
	}
	if n := rows(); n != 1 {
		t.Errorf("%d lockout rows, want one", n)
	}

	*clock = clock.Add(LockDuration + time.Second)
	if _, err := st.W.Exec(`CREATE TRIGGER replaced AFTER UPDATE OF totp_step ON admin_password
		BEGIN UPDATE admin_password SET hash = hash || 'x' WHERE admin_id = NEW.admin_id; END`); err != nil {
		t.Fatal(err)
	}
	if codeOf(attempt("198.51.100.7", "ada", testPassword, totpCode(secret, totpStep(*clock)))) != connect.CodeUnauthenticated {
		t.Fatal("signed in with a replaced password")
	}
	if f, err := st.LoginFailures(context.Background(), codeLockPrefix+"ada", *clock, FailureWindow); err != nil || f.Failures != 0 {
		t.Errorf("a right code counted as a wrong one: %+v %v", f, err)
	}
}
