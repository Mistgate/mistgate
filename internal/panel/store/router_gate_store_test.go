package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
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
	}
	report := func(last int64, login *routerlink.PollLogin, results ...routerlink.Result) RouterReport {
		return RouterReport{DeviceID: "dev_g", PublicKey: routerKey, Last: last, Trusted: true, Level: "full", RemoteLogin: true, ACMEAccount: "acct",
			Results: results, Login: login}
	}
	var last int64 // what the router has seen
	poll := func(login *routerlink.PollLogin, results ...routerlink.Result) RouterTurn {
		t.Helper()
		turn, err := st.TakeRouterPoll(ctx, report(last, login, results...), now)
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
		id := "lgn_" + string(rune('a'+n))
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

	// The router closes it.
	now = now.Add(time.Second)
	l = open()
	confirm(l)
	take(nil, "login.open")
	turn := poll(&routerlink.PollLogin{ID: l.ID, State: "closed", Code: "refused"})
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
	if m := members(); len(m) != 1 || m[0].LoginID != "" {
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
	if m := members(); m[0].LoginID != "" {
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

	// The gate went to another node while the sign-in was made: its addresses would lead to the old one.
	for _, was := range []RouterGate{{NodeID: "nod_h", Domain: here.Domain}, {NodeID: here.NodeID, Domain: "old.example.com"}} {
		if err := st.OpenRouterLogin(ctx, RouterLogin{ID: "lgn_y", DeviceID: "dev_g", PublicKey: routerKey, CommandID: "rcm_y"}, was, now); !errors.Is(err, ErrNotFound) {
			t.Fatalf("a sign-in for the gate as it was, %s %s: %v", was.NodeID, was.Domain, err)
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
	_, err = st.PruneRouters(ctx, now.Add(-30*24*time.Hour), now.Add(RouterLoginPreparingTTL))
	must(err)
	is("closed", LoginGateUnreachable)
	_, err = st.PruneRouters(ctx, now.Add(-30*24*time.Hour), now.Add(26*time.Hour))
	must(err)
	var left int
	must(st.R.QueryRowContext(ctx, `SELECT count(*) FROM router_login`).Scan(&left))
	if left != 0 {
		t.Fatalf("%d sign-ins kept after a day", left)
	}
}

// The role names the routers with an open sign-in first, then the live ones with the switch on, never more than it holds.
func TestRouterGateMembers(t *testing.T) {
	ctx, st, now := t.Context(), openTemp(t), time.Unix(1_800_000_000, 0)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_g', 'g', 1)`)
	exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_g', 'alice', 'grp_g', 1, x'01', x'02', 1)`)
	for i := range MaxRouterGateMembers + 6 {
		id, hash := fmt.Sprintf("dev_%03d", i), []byte(fmt.Sprintf("%032d", i))
		exec(`INSERT INTO device (id, user_id, kind, hwid_hash, key_hash, enrol_token_hash, first_seen_at, last_seen_at, created_at)
			VALUES (?, 'usr_g', 'link', ?, ?, ?, 1, 1, 1)`, id, hash, hash, hash)
		if err := st.BindRouter(ctx, id, hash, hash, now); err != nil {
			t.Fatal(err)
		}
		exec(`UPDATE router SET remote_login = 1 WHERE device_id = ?`, id)
	}
	// The last one, the switch off, has a sign-in that goes on; one that is over does not count.
	last := fmt.Sprintf("dev_%03d", MaxRouterGateMembers+5)
	exec(`UPDATE router SET remote_login = 0 WHERE device_id IN (?, 'dev_000')`, last)
	exec(`INSERT INTO router_login (id, device_id, public_key, command_id, addrs_json, actor, state, created_at)
		SELECT 'lgn_a', device_id, public_key, 'rcm_a', '[]', 'adm', 'preparing', ? FROM router WHERE device_id = ?`, now.Unix(), last)
	got, err := st.RouterGateMembers(ctx, now)
	if err != nil || len(got) != MaxRouterGateMembers || got[0].DeviceID != last || got[0].LoginID != "lgn_a" || got[1].DeviceID != "dev_001" || got[1].LoginID != "" {
		t.Fatalf("members = %d %+v, %v", len(got), got[:min(len(got), 2)], err)
	}
	got, err = st.RouterGateMembers(ctx, now.Add(RouterLoginPreparingTTL))
	if err != nil || got[0].DeviceID != "dev_001" || got[0].LoginID != "" {
		t.Fatalf("a sign-in that is over = %+v, %v", got[:min(len(got), 1)], err)
	}
}

// Every router asks every few minutes: a poll, and what follows a sign-in, must not be a new text each time (see
// TestStatementTextsDoNotChangeWithTheClock).
func TestRouterStatementTextsDoNotChangeWithTheClock(t *testing.T) {
	ctx, st, now := t.Context(), openTemp(t), time.Unix(1_800_000_000, 0)
	key := bytes.Repeat([]byte{1}, 32)
	for _, q := range []string{
		`INSERT INTO user_group (id, name, created_at) VALUES ('grp_g', 'g', 1)`,
		`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_g', 'alice', 'grp_g', 1, x'01', x'02', 1)`,
		`INSERT INTO device (id, user_id, kind, hwid_hash, key_hash, enrol_token_hash, first_seen_at, last_seen_at, created_at)
			VALUES ('dev_g', 'usr_g', 'link', x'` + strings.Repeat("07", 32) + `', x'` + strings.Repeat("01", 32) + `', x'` + strings.Repeat("08", 32) + `', 1, 1, 1)`,
		`INSERT INTO router_gate (one, node_id, domain, caa_required, set_at) VALUES (1, 'nod_g', 'r.example.com', 1, 1)`,
	} {
		if _, err := st.W.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.BindRouter(ctx, "dev_g", key, key, now); err != nil {
		t.Fatal(err)
	}
	cached := map[string]bool{}
	for n := range 2 {
		now := now.Add(time.Duration(n) * time.Minute)
		_, err := st.TakeRouterPoll(ctx, RouterReport{DeviceID: "dev_g", PublicKey: key, Trusted: true, Level: "full", RemoteLogin: true}, now)
		errs := []error{err}
		l := RouterLogin{ID: fmt.Sprint("lgn_t", n), DeviceID: "dev_g", PublicKey: key, CommandID: fmt.Sprint("rcm_t", n), Addrs: []string{"192.0.2.10"}}
		errs = append(errs, st.OpenRouterLogin(ctx, l, RouterGate{NodeID: "nod_g", Domain: "r.example.com"}, now), st.ConfirmRouterLogins(ctx, "nod_g", []string{l.ID}, now))
		_, err = st.RouterGateMembers(ctx, now)
		errs = append(errs, err)
		_, err = st.RouterLoginByID(ctx, l.ID, now)
		errs = append(errs, err)
		_, err = st.CloseRouterLogin(ctx, "dev_g", "", now)
		errs = append(errs, err)
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		for _, text := range st.cachedTexts() {
			if n == 1 && !cached[text] {
				t.Errorf("a minute later is a new text: %.200s", text)
			}
			cached[text] = true
		}
	}
}
