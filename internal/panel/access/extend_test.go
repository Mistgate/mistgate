package access

import (
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// A bulk extension that fails changes nobody, so the repeat the caller makes adds the days once. The status follows the new
// term in the same write.
func TestExtendUsersIsAllOrNothing(t *testing.T) {
	e := newEnv(t)
	g := e.group("g1")
	var ids []string
	for _, n := range []string{"alice", "bob", "carol", "dave"} {
		ids = append(ids, e.user(n, g, nil).User.Id)
	}
	base := e.clock.AddDate(0, 0, -3).Unix() // ran out three days ago
	e.sql(`UPDATE user SET expires_at = ?, status = 'expired'`, base)
	e.sql(`UPDATE user SET disabled = 1, status = 'disabled' WHERE id = ?`, ids[1])
	e.sql(`UPDATE user SET quota_bytes = 10, used_bytes = 10 WHERE id = ?`, ids[2])
	e.sql(`UPDATE user SET expires_at = NULL, status = 'active' WHERE id = ?`, ids[3])
	e.sql(`CREATE TRIGGER fail_one BEFORE UPDATE OF expires_at ON user WHEN NEW.id = '` + ids[2] + `' BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	call := func() error {
		_, err := e.s.ExtendUsers(e.ctx, connect.NewRequest(&adminv1.ExtendUsersRequest{UserIds: ids, Days: 30}))
		return err
	}
	if call() == nil {
		t.Fatal("the call must fail")
	}
	e.sql(`DROP TRIGGER fail_one`)
	before := e.notify.n.Load()
	if err := call(); err != nil {
		t.Fatal(err)
	}
	if e.notify.n.Load() == before {
		t.Error("the nodes were not told of the people who are back")
	}
	for i, want := range []string{StatusActive, StatusDisabled, StatusLimited, StatusActive} {
		got := must(e.st.Access().User(e.ctx, ids[i]))
		if got.Status != want {
			t.Errorf("%s: status %s, want %s", got.Name, got.Status, want)
		}
		if i == 3 {
			if !got.ExpiresAt.IsZero() {
				t.Errorf("%s had no term and got one", got.Name)
			}
		} else if got.ExpiresAt.Unix() != e.clock.Unix()+30*86400 {
			t.Errorf("%s: term end %v", got.Name, got.ExpiresAt)
		}
	}
}

// The status is part of the write, not of the recompute after it; and once the terms are written, a recompute that fails does
// not fail the call, which the caller would repeat.
func TestExtendUsersAfterTheWrite(t *testing.T) {
	e := newEnv(t)
	id := e.user("alice", e.group("g1"), nil).User.Id
	ran := e.clock.AddDate(0, 0, -3).Unix()
	e.sql(`UPDATE user SET expires_at = ?, status = 'expired'`, ran)
	if n, err := e.st.Access().ExtendUsers(e.ctx, []string{id}, e.clock, 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if got := must(e.st.Access().User(e.ctx, id)); got.Status != StatusActive {
		t.Fatalf("status %s right after the write", got.Status)
	}
	e.sql(`UPDATE user SET quota_reset = 'month', period_start = 1`) // a period that is due: the recompute writes
	e.sql(`CREATE TRIGGER no_reset BEFORE UPDATE OF period_start ON user BEGIN SELECT RAISE(ABORT, 'too many queries'); END`)
	res, err := e.s.ExtendUsers(e.ctx, connect.NewRequest(&adminv1.ExtendUsersRequest{UserIds: []string{id}, Days: 1}))
	if err != nil || len(res.Msg.Users) != 1 {
		t.Fatal(res, err)
	}
}
