package access

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// Something else changes the person between the read of a call and its first write. The status that is left must be the one the
// row gives, and the nodes must hear of it when the call changed it. The test holds the only writing connection: the call reads,
// waits for its write, the other change goes in, then the call goes on.
func TestStatusFollowsWhatLandedBetweenReadAndWrite(t *testing.T) {
	edit := func(m *adminv1.UpdateUserRequest) func(*env, string) error {
		return func(e *env, id string) error {
			m.UserId = id
			_, err := e.s.UpdateUser(e.ctx, connect.NewRequest(m))
			return err
		}
	}
	rename := func() func(*env, string) error { return edit(&adminv1.UpdateUserRequest{Name: new("bob")}) }
	sweep := func(e *env, _ string) error { _, err := e.s.Sweep(e.ctx); return err }
	const (
		start    = `UPDATE user SET quota_bytes = 1000, used_bytes = 400, status = 'active' WHERE id = ?`
		over     = `UPDATE user SET quota_bytes = 1000, used_bytes = 1000, status = 'limited' WHERE id = ?`
		overLate = `UPDATE user SET quota_bytes = 1000, used_bytes = 1000, status = 'active' WHERE id = ?` // booked, not recomputed yet
	)
	for _, c := range []struct {
		name, before string
		call         func(*env, string) error
		lands        string
		want         string
		told         bool // the call changed the status, so it tells the nodes
	}{
		{"an edit, the traffic runs out", start, rename(), over, StatusLimited, false},
		{"an edit, the traffic runs out and is not recomputed yet", start, rename(), overLate, StatusLimited, true},
		{"an edit, the traffic is reset", over, rename(), start, StatusActive, false},
		{"an edit that raises the quota, the old one runs out", start, edit(&adminv1.UpdateUserRequest{Name: new("bob"), QuotaBytes: new(uint64(5000))}),
			`UPDATE user SET used_bytes = 1000, status = 'limited' WHERE id = ?`, StatusActive, true},
		{"the sweep ends the term, it is extended", `UPDATE user SET expires_at = 1000, status = 'active' WHERE id = ?`, sweep,
			`UPDATE user SET expires_at = 4000000000, status = 'active' WHERE id = ?`, StatusActive, false},
		{"the sweep limits, the traffic is reset", overLate, sweep, start, StatusActive, false},
		{"the sweep lifts the limit, the person is switched off", `UPDATE user SET status = 'limited' WHERE id = ?`, sweep,
			`UPDATE user SET disabled = 1, status = 'disabled' WHERE id = ?`, StatusDisabled, false},
		{"the sweep begins a new period, the person is switched off",
			`UPDATE user SET quota_bytes = 1000, used_bytes = 1000, status = 'limited', quota_reset = 'month', period_start = 1000 WHERE id = ?`, sweep,
			`UPDATE user SET disabled = 1, status = 'disabled' WHERE id = ?`, StatusDisabled, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			id := e.user("alice", e.group("g1"), nil).User.Id
			e.sql(c.before, id)
			e.resetNotify()

			w := must(e.st.W.Conn(e.ctx))
			waits := e.st.W.Stats().WaitCount
			done := make(chan error, 1)
			go func() { done <- c.call(e, id) }()
			for e.st.W.Stats().WaitCount == waits {
				select {
				case err := <-done:
					t.Fatalf("the call ended without a write: %v", err)
				case <-time.After(time.Millisecond):
				}
			}
			must(w.ExecContext(e.ctx, c.lands, id))
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}

			if got := must(e.st.Access().User(e.ctx, id)).Status; got != c.want {
				t.Errorf("status %q, want %q", got, c.want)
			}
			if told := e.notify.n.Load() > 0; told != c.told {
				t.Errorf("nodes told: %v, want %v", told, c.told)
			}
		})
	}
}

// The rule is written twice, in ComputeStatus and in the SQL of the store: they agree on every edge.
func TestStoredStatusIsComputeStatus(t *testing.T) {
	e := newEnv(t)
	id := e.user("alice", e.group("g1"), nil).User.Id
	now := e.clock.Unix()
	for _, disabled := range []bool{false, true} {
		for _, expires := range []any{nil, int64(0), now - 1, now, now + 1} {
			for _, quota := range []uint64{0, 1000} {
				for _, used := range []uint64{0, 999, 1000, 1001} {
					e.sql(`UPDATE user SET disabled = ?, expires_at = ?, quota_bytes = ?, used_bytes = ? WHERE id = ?`,
						disabled, expires, int64(quota), int64(used), id)
					u := must(e.st.Access().User(e.ctx, id))
					want := ComputeStatus(u.Disabled, u.ExpiresAt, u.QuotaBytes, u.UsedBytes, e.clock)
					e.sql(`UPDATE user SET status = ? WHERE id = ?`, map[bool]string{true: StatusLimited, false: StatusActive}[want == StatusActive], id)
					if !must(e.st.Access().SetUserStatus(e.ctx, id, e.clock)) {
						t.Error("a changed status is not reported")
					}
					if must(e.st.Access().SetUserStatus(e.ctx, id, e.clock)) {
						t.Error("the same status is reported as changed")
					}
					if got := must(e.st.Access().User(e.ctx, id)).Status; got != want {
						t.Errorf("disabled %v, expires %v (now %d), quota %d, used %d: stored %q, computed %q", disabled, expires, now, quota, used, got, want)
					}
				}
			}
		}
	}
}

// A call that fails or is given up half way still tells the nodes what it changed.
func TestStatusChangeIsToldWhenTheCallBreaksOff(t *testing.T) {
	t.Run("a reset of two people fails on the second", func(t *testing.T) {
		e := newEnv(t)
		g := e.group("g1")
		a, b := e.user("alice", g, nil).User.Id, e.user("bob", g, nil).User.Id
		e.sql(`UPDATE user SET quota_bytes = 1000, used_bytes = 1000, status = 'limited'`)
		first := must(e.st.Access().UsersByIDs(e.ctx, []string{a, b}))[0].ID
		e.sql(`CREATE TRIGGER fail_second BEFORE UPDATE OF used_bytes ON user WHEN NEW.id <> '` + first + `' BEGIN SELECT raise(ABORT, 'broken'); END`)
		e.resetNotify()
		if _, err := e.s.ResetUserTraffic(e.ctx, req(&adminv1.ResetUserTrafficRequest{UserIds: []string{a, b}})); err == nil {
			t.Fatal("the reset did not fail")
		}
		if got := must(e.st.Access().User(e.ctx, first)).Status; got != StatusActive || e.notify.n.Load() == 0 {
			t.Fatalf("the first person is %s, nodes told %d times", got, e.notify.n.Load())
		}
	})
	t.Run("the caller hangs up after the switch-off is written", func(t *testing.T) {
		e := newEnv(t)
		id := e.user("alice", e.group("g1"), nil).User.Id
		e.resetNotify()
		ctx, cancel := context.WithCancel(e.ctx)
		defer cancel()
		// The clock is first read for the recompute, after the write.
		now := e.s.now
		e.s.now = func() time.Time { cancel(); return now() }
		_, _ = e.s.SetUsersEnabled(ctx, req(&adminv1.SetUsersEnabledRequest{UserIds: []string{id}}))
		if ctx.Err() == nil {
			t.Fatal("the caller did not hang up")
		}
		if got := must(e.st.Access().User(e.ctx, id)).Status; got != StatusDisabled || e.notify.n.Load() == 0 {
			t.Fatalf("the person is %s, nodes told %d times", got, e.notify.n.Load())
		}
	})
}
