package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/routerlink"
)

// routerGateStoreProof runs on SQLite (router_gate_test.go) and on D1 (d1_limits_test.go): the order of a remote sign-in.
func routerGateStoreProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	devKey, routerKey, newKey := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{3}, 32), bytes.Repeat([]byte{4}, 32)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_g', 'g', 1)`)
	exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_g', 'alice', 'grp_g', 1, x'01', x'02', 1)`)
	exec(`INSERT INTO device (id, user_id, kind, hwid_hash, key_hash, enrol_token_hash, first_seen_at, last_seen_at, created_at)
		VALUES ('dev_g', 'usr_g', 'link', ?, ?, ?, 1, 1, 1)`, bytes.Repeat([]byte{7}, 32), devKey, bytes.Repeat([]byte{8}, 32))
	exec(`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_g', 'g', '192.0.2.10', 'active', 1), ('nod_h', 'h', '192.0.2.11', 'active', 1)`)

	here := RouterGate{NodeID: "nod_g", Domain: "r.example.com"}
	gate := func() {
		t.Helper()
		must(st.SetRouterGate(ctx, "nod_g", "r.example.com", true, now))
		must(st.SetRouterGateStatus(ctx, "nod_g", "gate.r.example.com", "", "pin", 0, 0, now))
		var err error
		here, err = st.RouterGate(ctx)
		must(err)
	}
	report := func(last int64, login *routerlink.PollLogin, results ...routerlink.Result) RouterReport {
		return RouterReport{DeviceID: "dev_g", PublicKey: routerKey, Last: last, Trusted: true, Level: "full", RemoteLogin: true, ACMEAccount: "acct",
			Results: results, Login: login}
	}
	var last int64 // what the router has seen
	poll := func(login *routerlink.PollLogin, results ...routerlink.Result) RouterTurn {
		t.Helper()
		turn, err := st.TakeRouterPoll(ctx, follow(t, st, report(last, login, results...)), now)
		must(err)
		return turn
	}
	// take polls until the next command is given and then has the router mark it seen.
	take := func(login *routerlink.PollLogin, act string) RouterCommand {
		t.Helper()
		turn := poll(login)
		if turn.Command == nil || turn.Command.Act != act {
			t.Fatalf("given %+v, want %s", turn.Command, act)
		}
		last = turn.Command.Seq
		return *turn.Command
	}
	n := 0
	open := func() RouterLogin {
		t.Helper()
		n++
		id := fmt.Sprintf("lgn_%02d", n) // the newest of one second is the last by name
		l := RouterLogin{ID: id, DeviceID: "dev_g", PublicKey: routerKey, CommandID: "rcm_" + id, Addrs: []string{"192.0.2.10"}, Actor: "adm_1"}
		must(st.OpenRouterLogin(ctx, l, here, now))
		return l
	}
	login := func() RouterLogin {
		t.Helper()
		l, err := st.LatestRouterLogin(ctx, "dev_g", now)
		must(err)
		return l
	}
	is := func(state, code string) {
		t.Helper()
		if l := login(); l.State != state || l.Code != code || (state == "closed") == l.ClosedAt.IsZero() {
			t.Fatalf("sign-in %s is %s/%s, want %s/%s", l.ID, l.State, l.Code, state, code)
		}
	}
	confirm := func(l RouterLogin) {
		t.Helper()
		must(st.ConfirmRouterLogins(ctx, "nod_g", []string{l.ID}, now))
	}
	members := func() []RouterGateMember {
		t.Helper()
		m, err := st.RouterGateMembers(ctx, now)
		must(err)
		return m
	}
	commands := func(act, state string) int {
		t.Helper()
		var c int
		must(st.R.QueryRowContext(ctx, `SELECT count(*) FROM router_command WHERE act = ? AND (? = '' OR state = ?)`, act, state, state).Scan(&c))
		return c
	}
	live := func(l RouterLogin, state string) *routerlink.PollLogin {
		return &routerlink.PollLogin{ID: l.ID, State: state}
	}

	must(st.BindRouter(ctx, "dev_g", devKey, routerKey, now))
	poll(nil)
	if err := st.OpenRouterLogin(ctx, RouterLogin{ID: "lgn_x", DeviceID: "dev_g", PublicKey: routerKey, CommandID: "rcm_x"}, here, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("opened without a gate: %v", err)
	}
	gate()

	// Two at once: one of them wins.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := []string{"lgn_one", "lgn_two"}[i]
			errs[i] = st.OpenRouterLogin(ctx, RouterLogin{ID: id, DeviceID: "dev_g", PublicKey: routerKey, CommandID: "rcm_" + id, Addrs: []string{"192.0.2.10"}}, here, now)
		}()
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) || !errors.Is(errors.Join(errs...), ErrRouterLoginOpen) {
		t.Fatalf("two sign-ins at once: %v", errs)
	}
	if m := members(); len(m) != 1 || m[0].State != RouterLoginPreparing {
		t.Fatalf("members = %+v", m)
	}

	// Closed while the node has not confirmed: nothing for the router.
	if id, err := st.CloseRouterLogin(ctx, "dev_g", "", now); err != nil || id == "" {
		t.Fatalf("close = %q, %v", id, err)
	}
	is("closed", LoginEndedPanel)
	if id, err := st.CloseRouterLogin(ctx, "dev_g", "", now); err != nil || id != "" {
		t.Fatalf("closed twice: %q, %v", id, err)
	}
	confirm(login())
	if turn := poll(nil); turn.Command != nil || commands("login.open", "") != 0 || commands("login.close", "") != 0 {
		t.Fatalf("after closing before the confirmation: %+v", turn.Command)
	}

	// The node confirms: one command that names the sign-in and nothing else, and a repeat adds none.
	now = now.Add(time.Second)
	l := open()
	if turn := poll(nil); turn.Command != nil {
		t.Fatalf("a command before the node confirmed: %+v", turn.Command)
	}
	must(st.ConfirmRouterLogins(ctx, "nod_h", []string{l.ID}, now)) // another node's word
	is("preparing", "")
	confirm(l)
	confirm(l)
	is("asking", "")
	var args string
	must(st.R.QueryRowContext(ctx, `SELECT args_json FROM router_command WHERE id = ?`, l.CommandID).Scan(&args))
	if args != `{"id":"`+l.ID+`"}` || commands("login.open", "") != 1 {
		t.Fatalf("the command holds %s", args)
	}

	// A router whose version does not bring the number of the last answer is not told to open: its polls could be sent again.
	exec(`UPDATE router SET turn = ''`)
	if turn, err := st.TakeRouterPoll(ctx, report(last, nil), now); err != nil || turn.Command != nil {
		t.Fatalf("an old version got %+v, %v", turn.Command, err)
	}
	is("asking", "")

	// Closed after the confirmation and before the hand-out: the command is taken back.
	_, err := st.CloseRouterLogin(ctx, "dev_g", l.ID, now)
	must(err)
	if turn := poll(nil); turn.Command != nil || commands("login.open", "cancelled") != 1 || commands("login.close", "") != 0 {
		t.Fatalf("closed before the hand-out: %+v", turn.Command)
	}

	// Closed after the hand-out, the router has not said it has it: login.close goes out next, before what waits.
	now = now.Add(time.Second)
	l = open()
	confirm(l)
	if turn := poll(nil); turn.Command == nil || turn.Command.Act != "login.open" {
		t.Fatalf("given %+v", turn.Command)
	} else {
		must(st.AddRouterCommand(ctx, RouterCommand{ID: "rcm_refresh", DeviceID: "dev_g", Act: "subs.refresh", Args: "{}"}, now.Add(-time.Minute)))
		_, err = st.CloseRouterLogin(ctx, "dev_g", "", now)
		must(err)
		last = turn.Command.Seq - 1
	}
	c := take(nil, "login.close")
	if c.Args != `{"id":"`+l.ID+`"}` {
		t.Fatalf("login.close args %s", c.Args)
	}
	take(nil, "subs.refresh")

	// A late word of a closed sign-in does not bring it back.
	poll(live(l, "ready"))
	is("closed", LoginEndedPanel)
	// The node cut the link at once: the router met the site and closed the sign-in with a reason of its own.
	poll(&routerlink.PollLogin{ID: l.ID, State: "closed", Code: "gate_refused"})
	is("closed", LoginEndedPanel)

	// The whole way: states, the first ready, a foreign id, an unknown state, then closed after it was taken.
	now = now.Add(time.Second)
	l = open()
	confirm(l)
	take(nil, "login.open")
	poll(live(l, "waiting_consent"))
	is("waiting_consent", "")
	poll(live(l, "ready"))
	ready := now
	now = now.Add(time.Minute)
	poll(live(l, "connecting"))
	poll(live(l, "ready"))
	if got := login(); !got.ReadyAt.Equal(ready) {
		t.Fatalf("ready at %v, want the first %v", got.ReadyAt, ready)
	}
	poll(live(l, "something_new"))
	poll(&routerlink.PollLogin{ID: "lgn_other", State: "closed", Code: "idle"})
	is("ready", "")
	_, err = st.CloseRouterLogin(ctx, "dev_g", "", now)
	must(err)
	take(live(l, "ready"), "login.close")

	// A logout ends the sign-ins of its admin with the session, and nobody else's.
	now = now.Add(time.Second)
	l = open()
	confirm(l)
	take(nil, "login.open")
	exec(`INSERT INTO admin (id, display_name, role, user_handle, created_at) VALUES ('adm_1', 'alice', 'owner', x'01', 1), ('adm_2', 'bob', 'owner', x'02', 1)`)
	for admin, hash := range map[string][]byte{"adm_1": {1}, "adm_2": {2}} {
		must(st.CreateSession(ctx, Session{TokenHash: hash, AdminID: admin, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}))
	}
	if ended, err := st.EndSession(ctx, []byte{2}, "adm_2", now); err != nil || len(ended) != 0 {
		t.Fatalf("another admin's logout ended %v, %v", ended, err)
	}
	is("asking", "")
	if ended, err := st.EndSession(ctx, []byte{1}, "adm_1", now); err != nil || len(ended) != 1 || ended[0] != (EndedRouterLogin{ID: l.ID, DeviceID: "dev_g"}) {
		t.Fatalf("the logout ended %v, %v", ended, err)
	}
	is("closed", LoginEndedPanel)
	var sessions int
	must(st.R.QueryRowContext(ctx, `SELECT count(*) FROM session`).Scan(&sessions))
	if sessions != 0 || len(members()) != 0 {
		t.Fatalf("%d sessions and %d routers of the gate are left", sessions, len(members()))
	}
	take(live(l, "ready"), "login.close")

	// A reset of the admin's login ends them too, and nobody else's. It may run in another process, so the node hears of it at the next
	// poll, with the router.
	now = now.Add(time.Second)
	l = open()
	confirm(l)
	take(nil, "login.open")
	for _, admin := range []string{"adm_2", "adm_1"} {
		is("asking", "")
		_, err := st.ResetPasswordLogin(ctx, PasswordCred{AdminID: admin, Login: admin, Hash: "h", TOTPSecret: []byte{1}}, true, nil, nil, now,
			AuditEntry{Actor: "cli", Action: "reset_login", Result: "ok"})
		must(err)
	}
	is("closed", LoginEndedPanel)
	turn := poll(live(l, "ready"))
	if turn.Command == nil || turn.Command.Act != "login.close" || !turn.GateMoved {
		t.Fatalf("after the reset the router gets %+v, the node is told: %v", turn.Command, turn.GateMoved)
	}
	last = turn.Command.Seq
	if turn = poll(nil); turn.GateMoved {
		t.Fatal("the node is told again")
	}

	// So does the end of any session of that admin, alone or with a new password, authenticator or passkey. What is refused, and what
	// another admin does, ends nothing.
	exec(`INSERT INTO passkey (id, admin_id, credential_id, public_key, created_at) VALUES ('pk_1', 'adm_1', x'01', x'01', 1), ('pk_2', 'adm_2', x'02', x'02', 1)`)
	for _, end := range []func(admin, id string) (EndedSessions, error){
		func(admin, _ string) (EndedSessions, error) {
			return st.DeleteOtherSessions(ctx, admin, []byte("keep"), now)
		},
		func(admin, _ string) (EndedSessions, error) {
			return st.DeleteAdminSession(ctx, admin, []byte("s"+admin), now)
		},
		func(admin, _ string) (EndedSessions, error) {
			return st.SetPasswordHash(ctx, admin, "new", []byte("keep"), now)
		},
		func(admin, _ string) (EndedSessions, error) {
			return st.SetTOTPSecret(ctx, admin, []byte{2}, 1, []byte("keep"), now)
		},
		func(admin, id string) (EndedSessions, error) {
			return st.DeletePasskey(ctx, admin, "pk_"+id, []byte("keep"), now)
		},
	} {
		now = now.Add(time.Second)
		l = open()
		confirm(l)
		take(nil, "login.open")
		exec(`DELETE FROM session`)
		for _, admin := range []string{"adm_1", "adm_2"} {
			must(st.CreateSession(ctx, Session{TokenHash: []byte("s" + admin), AdminID: admin, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}))
		}
		if got, err := end("adm_2", "2"); err != nil || got.Count != 1 || len(got.RouterLogins) != 0 {
			t.Fatalf("another admin ended %+v, %v", got, err)
		}
		is("asking", "")
		if got, err := end("adm_1", "1"); err != nil || got.Count != 1 || len(got.RouterLogins) != 1 || got.RouterLogins[0] != (EndedRouterLogin{ID: l.ID, DeviceID: "dev_g"}) {
			t.Fatalf("ended %+v, %v", got, err)
		}
		is("closed", LoginEndedPanel)
		take(live(l, "ready"), "login.close")
	}
	now = now.Add(time.Second)
	l = open()
	confirm(l)
	take(nil, "login.open")
	must(st.CreateSession(ctx, Session{TokenHash: []byte("s"), AdminID: "adm_1", CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}))
	exec(`DELETE FROM admin_password`)
	exec(`INSERT INTO passkey (id, admin_id, credential_id, public_key, created_at) VALUES ('pk_3', 'adm_1', x'03', x'03', 1)`)
	for want, refused := range map[error][]func() (EndedSessions, error){
		ErrNotFound: {
			func() (EndedSessions, error) { return st.DeleteAdminSession(ctx, "adm_1", []byte("nope"), now) },
			func() (EndedSessions, error) { return st.SetPasswordHash(ctx, "adm_1", "new", nil, now) },
			func() (EndedSessions, error) { return st.SetTOTPSecret(ctx, "adm_1", []byte{2}, 1, nil, now) },
			func() (EndedSessions, error) { return st.DeletePasskey(ctx, "adm_1", "pk_nope", nil, now) },
		},
		ErrLastMethod: {func() (EndedSessions, error) { return st.DeletePasskey(ctx, "adm_1", "pk_3", nil, now) }},
	} {
		for i, f := range refused {
			if got, err := f(); !errors.Is(err, want) || got.Count != 0 {
				t.Fatalf("%d: %+v, %v, want %v", i, got, err, want)
			}
			is("asking", "")
		}
	}
	must(st.R.QueryRowContext(ctx, `SELECT count(*) FROM session WHERE admin_id = 'adm_1'`).Scan(&sessions))
	if sessions != 1 {
		t.Fatalf("%d sessions are left after what was refused, want 1", sessions)
	}
	_, err = st.CloseRouterLogin(ctx, "dev_g", "", now)
	must(err)
	take(live(l, "ready"), "login.close")

	// So does a new link of the person, and not one of somebody else.
	now = now.Add(time.Second)
	l = open()
	confirm(l)
	take(nil, "login.open")
	exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_h', 'bob', 'grp_g', 1, x'03', x'04', 1)`)
	must(st.Access().SetSubToken(ctx, "usr_h", []byte{5}, []byte{6}, now))
	is("asking", "")
	must(st.Access().SetSubToken(ctx, "usr_g", []byte{7}, []byte{8}, now))
	is("closed", LoginEndedPanel)
	take(live(l, "ready"), "login.close")

	// The router closes it.
	now = now.Add(time.Second)
	l = open()
	confirm(l)
	take(nil, "login.open")
	turn = poll(&routerlink.PollLogin{ID: l.ID, State: "closed", Code: "refused"})
	is("closed", "refused")
	if !turn.GateMoved {
		t.Fatal("the node is not told of a sign-in the router closed")
	}

	// The router restarted: it has the command and says nothing of a sign-in. With a full list the result may not have fit.
	now = now.Add(time.Second)
	l = open()
	confirm(l)
	take(nil, "login.open")
	full := make([]routerlink.Result, routerlink.MaxResults)
	for i := range full {
		full[i] = routerlink.Result{Seq: 1, Act: "subs.refresh", State: "done"}
	}
	poll(nil, full...)
	is("asking", "")
	var state string
	if must(st.R.QueryRowContext(ctx, `SELECT state FROM router_command WHERE id = ?`, l.CommandID).Scan(&state)); state != RouterGiven {
		t.Fatalf("a command left out of a full list is %s, not waiting for its result", state)
	}
	poll(nil)
	is("closed", LoginInterrupted)

	// login.open failed.
	now = now.Add(time.Second)
	l = open()
	confirm(l)
	seq := take(nil, "login.open").Seq
	poll(nil, routerlink.Result{Seq: seq - 1, Act: "login.open", State: "failed", Code: "busy"}) // of another command
	is("closed", LoginInterrupted)                                                               // (no sign-in named: this one is over too)
	l = open()
	confirm(l)
	seq = take(nil, "login.open").Seq
	poll(live(l, "connecting"), routerlink.Result{Seq: seq - 100, Act: "login.open", State: "failed", Code: "busy"})
	is("connecting", "")
	poll(nil, routerlink.Result{Seq: seq, Act: "login.open", State: "failed", Code: "not_allowed"})
	is("closed", "not_allowed")

	// Time: each step has its own end, and it holds before anything sweeps.
	poll(nil)
	now = now.Add(time.Hour)
	gate()
	l = open()
	now = now.Add(RouterLoginPreparingTTL)
	if m := members(); len(m) != 0 {
		t.Fatalf("a sign-in the node never confirmed is still in the role: %+v", m)
	}
	confirm(l)
	is("preparing", "")
	if turn := poll(nil); turn.Command != nil {
		t.Fatalf("given %+v", turn.Command)
	}
	is("closed", LoginGateUnreachable)

	gate()
	l = open()
	confirm(l)
	now = now.Add(RouterLoginAskingTTL)
	gate()
	if turn := poll(nil); turn.Command != nil || commands("login.open", "cancelled") != 2 {
		t.Fatalf("after the router did not answer: %+v", turn.Command)
	}
	is("closed", LoginNoAnswer)

	l = open()
	confirm(l)
	take(nil, "login.open")
	poll(live(l, "active"))
	now = now.Add(RouterLoginTTL)
	if m := members(); len(m) != 0 {
		t.Fatalf("a sign-in past its term is still in the role: %+v", m)
	}
	take(live(l, "active"), "login.close")
	is("closed", LoginMaxTime)

	// Another "Open" closes what is over by itself.
	gate()
	open()
	now = now.Add(RouterLoginPreparingTTL)
	gate()
	l = open()
	is("preparing", "")

	// No pin, an error or an old report of the gate: login.open waits.
	confirm(l)
	for _, status := range []struct {
		code, pin string
		age       time.Duration
	}{{"", "", 0}, {"front_down", "pin", 0}, {"", "pin", RouterGateStatusTTL}} {
		must(st.SetRouterGateStatus(ctx, "nod_g", "gate.r.example.com", status.code, status.pin, 0, 0, now.Add(-status.age)))
		if turn := poll(nil); turn.Command != nil {
			t.Fatalf("given %+v with the gate %+v", turn.Command, status)
		}
	}
	must(st.SetRouterGateStatus(ctx, "nod_g", "gate.other.example.com", "", "pin", 0, 0, now)) // of another name
	if turn := poll(nil); turn.Command != nil {
		t.Fatal("a report of another name counted")
	}
	gate()
	take(nil, "login.open")
	poll(live(l, "connecting"))

	// The gate again: the same node and domain keep the sign-in, another ends it.
	must(st.SetRouterGate(ctx, "nod_g", "r.example.com", false, now.Add(time.Hour)))
	is("connecting", "")
	if g, err := st.RouterGate(ctx); err != nil || g.CAARequired || g.Pin != "pin" || !g.SetAt.Before(now.Add(time.Second)) {
		t.Fatalf("gate = %+v, %v", g, err)
	}
	must(st.SetRouterGate(ctx, "nod_h", "r.example.com", true, now))
	is("closed", LoginEndedPanel)
	if g, err := st.RouterGate(ctx); err != nil || g.Pin != "" || !g.StatusAt.IsZero() {
		t.Fatalf("the status of the gate before stayed: %+v, %v", g, err)
	}
	take(nil, "login.close")

	// Removing the gate, and retiring its node.
	gate()
	open()
	if was, err := st.RemoveRouterGate(ctx, now); err != nil || !was {
		t.Fatal(was, err)
	}
	is("closed", LoginEndedPanel)
	if was, err := st.RemoveRouterGate(ctx, now); err != nil || was {
		t.Fatal(was, err)
	}
	now = now.Add(time.Second)
	gate()
	open()
	must(st.RetireNode(ctx, "nod_g", now))
	is("closed", LoginEndedPanel)
	if _, err := st.RouterGate(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the gate outlived its node: %v", err)
	}
	if err := st.SetRouterGate(ctx, "nod_g", "r.example.com", true, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a retired node became the gate: %v", err)
	}
	exec(`UPDATE node SET state = 'active' WHERE id = 'nod_g'`)

	// Asking for the record again gives new names even within the second of the choice before.
	gate()
	first := here.SetAt
	must(st.SetRouterGate(ctx, "nod_g", "r.example.com", false, now))
	gate()
	if !here.SetAt.After(first) {
		t.Fatalf("set at %v, and again at %v", first, here.SetAt)
	}

	// A revoked or blocked device: out of the role and of the hand-out at once, closed when looked at.
	for _, column := range []string{"revoked_at", "blocked_at"} {
		now = now.Add(time.Second)
		gate()
		poll(nil)
		l = open()
		confirm(l)
		exec(`UPDATE device SET ` + column + ` = 5 WHERE id = 'dev_g'`)
		if m := members(); len(m) != 0 {
			t.Fatalf("%s: members = %+v", column, m)
		}
		if _, err := st.RouterLoginByID(ctx, l.ID, now); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: the sign-in can still be handed out: %v", column, err)
		}
		if swept, err := st.SweepRouterLogins(ctx, "dev_g", now); err != nil || !swept {
			t.Fatal(column, swept, err)
		}
		is("closed", LoginDeviceRemoved)
		if commands("login.open", "queued") != 0 {
			t.Fatal(column, "the command still waits")
		}
		exec(`UPDATE device SET ` + column + ` = NULL WHERE id = 'dev_g'`)
	}

	// The gate went to another node while the sign-in was made: its addresses would lead to the old one. Or it began to ask for the
	// CAA record, which nobody looked at for this sign-in.
	for _, was := range []RouterGate{{NodeID: "nod_h", Domain: here.Domain, SetAt: here.SetAt}, {NodeID: here.NodeID, Domain: "old.example.com", SetAt: here.SetAt},
		{NodeID: here.NodeID, Domain: here.Domain, SetAt: here.SetAt.Add(-time.Second)}} {
		if err := st.OpenRouterLogin(ctx, RouterLogin{ID: "lgn_y", DeviceID: "dev_g", PublicKey: routerKey, CommandID: "rcm_y"}, was, now); !errors.Is(err, ErrNotFound) {
			t.Fatalf("a sign-in for the gate as it was, %+v: %v", was, err)
		}
	}

	// Switched off at home, or a level without remote sign-in, and allowed again: the sign-in from before must not open the router.
	for _, off := range []struct {
		remote      bool
		level, code string
	}{{false, "full", LoginSwitchOff}, {false, "subscription", LoginSwitchOff}, {true, "subscription", LoginLevelChanged}, {true, "unset", LoginLevelChanged}} {
		for _, step := range []string{"preparing", "queued", "given", "restarted", "ready", "closed at home"} {
			name := off.code + " " + off.level + ", " + step
			now = now.Add(time.Second)
			gate()
			poll(nil)
			l = open()
			if step != "preparing" {
				confirm(l)
			}
			var says *routerlink.PollLogin
			code := off.code
			switch step {
			case "given": // the answer that carried it was lost
				if turn := poll(nil); turn.Command == nil || turn.Command.ID != l.CommandID {
					t.Fatalf("%s: login.open was not given: %+v", name, turn.Command)
				}
			case "restarted", "ready", "closed at home":
				take(nil, "login.open")
				if step == "ready" {
					says = live(l, "ready")
				} else if step == "closed at home" {
					says, code = &routerlink.PollLogin{ID: l.ID, State: "closed", Code: "ended_home"}, "ended_home"
				}
			}
			r := report(last, says)
			r.RemoteLogin, r.Level = off.remote, off.level
			turn, err := st.TakeRouterPoll(ctx, follow(t, st, r), now)
			must(err)
			is("closed", code)
			if !turn.GateMoved || turn.Login != "" {
				t.Fatalf("%s: the node is not told: %+v", name, turn)
			}
			// The router hears of the end in the same answer when it may have the command and did not end the sign-in itself.
			if told := step == "given" || step == "restarted" || step == "ready"; told != (turn.Command != nil) || told && (turn.Command.Act != "login.close" ||
				turn.Command.Args != `{"id":"`+l.ID+`"}`) {
				t.Fatalf("%s: answered with %+v", name, turn.Command)
			} else if told {
				last = turn.Command.Seq
			}
			confirm(l) // the node's late word
			if turn := poll(nil); turn.Command != nil {
				t.Fatalf("%s: allowed again, given %+v", name, turn.Command)
			}
			is("closed", code)
			var left int
			must(st.R.QueryRowContext(ctx, `SELECT count(*) FROM router_command WHERE id = ? AND closed_at = 0`, l.CommandID).Scan(&left))
			if left != 0 {
				t.Fatalf("%s: login.open is still open", name)
			}
		}
	}

	// The same router with a new key of the device (its link was changed): the command ends with the sign-in, given or not.
	for i, state := range []string{"cancelled", "unknown"} {
		now = now.Add(time.Second)
		gate()
		poll(nil)
		l = open()
		must(st.ConfirmRouterLogins(ctx, "nod_g", []string{l.ID}, now))
		if i == 1 {
			if turn := poll(nil); turn.Command == nil || turn.Command.ID != l.CommandID {
				t.Fatalf("login.open was not given: %+v", turn.Command)
			}
		}
		devKey = bytes.Repeat([]byte{byte(20 + i)}, 32)
		exec(`UPDATE device SET key_hash = ? WHERE id = 'dev_g'`, devKey)
		must(st.BindRouter(ctx, "dev_g", devKey, routerKey, now))
		is("closed", LoginDeviceRemoved)
		var got string
		must(st.R.QueryRowContext(ctx, `SELECT state FROM router_command WHERE id = ?`, l.CommandID).Scan(&got))
		if got != state {
			t.Fatalf("the command of the ended sign-in is %s, want %s", got, state)
		}
	}

	// Another binding ends it.
	now = now.Add(time.Second)
	gate()
	poll(nil)
	l = open()
	exec(`UPDATE device SET key_hash = ? WHERE id = 'dev_g'`, newKey)
	must(st.BindRouter(ctx, "dev_g", newKey, newKey, now))
	is("closed", LoginDeviceRemoved)

	// A day after, a closed sign-in is gone; the hourly pass closes what is over.
	routerKey = newKey
	last = 0
	poll(nil)
	l = open()
	_, closed, err := st.PruneRouters(ctx, now.Add(-30*24*time.Hour), now.Add(RouterLoginPreparingTTL))
	must(err)
	if closed != 1 {
		t.Fatalf("%d sign-ins closed, want 1: the node has to hear of it", closed)
	}
	is("closed", LoginGateUnreachable)
	_, closed, err = st.PruneRouters(ctx, now.Add(-30*24*time.Hour), now.Add(26*time.Hour))
	must(err)
	if closed != 0 {
		t.Fatalf("%d sign-ins closed, want none", closed)
	}
	var left int
	must(st.R.QueryRowContext(ctx, `SELECT count(*) FROM router_login`).Scan(&left))
	if left != 0 {
		t.Fatalf("%d sign-ins kept after a day", left)
	}
}
