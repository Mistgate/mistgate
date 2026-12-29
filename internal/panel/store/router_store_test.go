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

// routerStoreProof runs on SQLite (router_test.go) and on D1 (d1_limits_test.go).
func routerStoreProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	k1, k2 := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32) // keys of the device
	r1, r2 := bytes.Repeat([]byte{3}, 32), bytes.Repeat([]byte{4}, 32) // keys of two routers
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	is := func(what string, got, want error) {
		t.Helper()
		if !errors.Is(got, want) {
			t.Fatalf("%s: %v, want %v", what, got, want)
		}
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_r', 'g', 1)`)
	exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_r', 'alice', 'grp_r', 1, x'01', x'02', 1)`)
	device := func(id string, key []byte) {
		exec(`INSERT INTO device (id, user_id, kind, hwid_hash, key_hash, enrol_token_hash, first_seen_at, last_seen_at, created_at) VALUES (?, 'usr_r', 'link', ?, ?, ?, 1, 1, 1)`, id, bytes.Repeat([]byte(id[4:5]), 32), key, bytes.Repeat([]byte{8}, 32))
	}
	device("dev_r", k1)

	report := func(key []byte, last int64, results ...routerlink.Result) RouterReport {
		return RouterReport{DeviceID: "dev_r", PublicKey: key, Last: last, Trusted: true, Level: "full", Results: results}
	}
	poll := func(p RouterReport) RouterTurn {
		t.Helper()
		turn, err := st.TakeRouterPoll(ctx, p, now)
		if err != nil {
			t.Fatal(err)
		}
		return turn
	}
	seq := func(turn RouterTurn) int64 {
		if turn.Command == nil {
			return 0
		}
		return turn.Command.Seq
	}
	n := 0
	add := func(act string) string {
		t.Helper()
		n++
		id := fmt.Sprintf("rcm_%d", n)
		if err := st.AddRouterCommand(ctx, RouterCommand{ID: id, DeviceID: "dev_r", Act: act, Args: `{"a":1}`, Actor: "adm_1"}, now); err != nil {
			t.Fatalf("add %s: %v", act, err)
		}
		return id
	}
	state := func(id, want string) RouterCommand {
		t.Helper()
		list, err := st.RouterCommands(ctx, "dev_r", 200, now)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range list {
			if c.ID == id {
				if got := c.State + "/" + c.Code; got != want {
					t.Fatalf("%s is %s, want %s", id, got, want)
				}
				if open := c.State == RouterQueued || c.State == RouterGiven || c.State == routerlink.ResultStarted || c.State == routerlink.ResultWaiting; open != c.ClosedAt.IsZero() {
					t.Fatalf("%s is %s and closed at %v", id, c.State, c.ClosedAt)
				}
				return c
			}
		}
		t.Fatalf("no command %s", id)
		return RouterCommand{}
	}
	done := func(seq int64) routerlink.Result {
		return routerlink.Result{Seq: seq, Act: "subs.refresh", State: "done"}
	}

	// Binding.
	is("no router yet", st.AddRouterCommand(ctx, RouterCommand{ID: "x", DeviceID: "dev_r", Act: "a", Args: "{}"}, now), ErrNotFound)
	is("the device has another key", st.BindRouter(ctx, "dev_r", k2, r1, now), ErrNotFound)
	is("bind", st.BindRouter(ctx, "dev_r", k1, r1, now), nil)
	if r, err := st.Router(ctx, "dev_r"); err != nil || !r.SeenAt.IsZero() || !r.WatchUntil.IsZero() || !r.BoundAt.Equal(now) || r.Level != "unset" {
		t.Fatalf("a new router: %+v, %v", r, err)
	}

	// A command is given with the next number, again and again until the router has it; the one behind it waits.
	first, second := add("subs.refresh"), add("connect")
	is("the same command twice", st.AddRouterCommand(ctx, RouterCommand{ID: "x", DeviceID: "dev_r", Act: "subs.refresh", Args: "{}"}, now), ErrRouterCommandOpen)
	untrusted := report(r1, 7)
	untrusted.Trusted = false
	if turn := poll(untrusted); turn.Command != nil || !turn.NoState {
		t.Fatalf("a router with another key of the panel got %+v", turn)
	}
	state(first, "queued/")
	for range 3 {
		turn := poll(report(r1, 7))
		if seq(turn) != 8 || turn.Command.ID != first || turn.Command.Args != `{"a":1}` || !turn.Moving {
			t.Fatalf("turn = %+v, command %+v; want the first command as number 8", turn, turn.Command)
		}
	}
	is("the same hello again", st.BindRouter(ctx, "dev_r", k1, r1, now.Add(time.Hour)), nil)
	if r, _ := st.Router(ctx, "dev_r"); !r.BoundAt.Equal(now) || r.Level != "full" || r.LastSeq != 8 {
		t.Fatalf("a repeated hello changed the router: %+v", r)
	}
	state(first, "given/")
	if ok, err := st.CancelRouterCommand(ctx, "dev_r", first, now); ok || err != nil {
		t.Fatalf("a given command was cancelled: %v", err)
	}
	if turn := poll(report(r1, 8, routerlink.Result{Seq: 8, Act: "subs.refresh", State: "started"})); seq(turn) != 9 || turn.Command.ID != second {
		t.Fatalf("after the first was taken: %+v", turn.Command)
	}
	if c := state(first, "started/"); !c.TakenAt.Equal(now) {
		t.Fatalf("taken at %v", c.TakenAt)
	}
	if c := state(second, "given/"); !c.TakenAt.IsZero() {
		t.Fatalf("a command on its way was taken at %v", c.TakenAt)
	}
	// A result of another act under this number is not this command's.
	poll(report(r1, 8, routerlink.Result{Seq: 8, Act: "connect", State: "done"}))
	state(first, "started/")
	poll(report(r1, 8, done(8)))
	state(first, "done/")
	poll(report(r1, 8, routerlink.Result{Seq: 8, Act: "subs.refresh", State: "failed", Code: "failed"})) // it is over
	state(first, "done/")

	// The router has the number and says nothing of it; what it says later still counts.
	poll(report(r1, 9))
	state(second, "unknown/")
	poll(report(r1, 9, routerlink.Result{Seq: 9, Act: "connect", State: "failed", Code: "busy"}))
	state(second, "failed/busy")
	if turn := poll(report(r1, 9)); turn.Command != nil || !turn.Moving {
		t.Fatalf("nothing waits, a command ended just now: %+v", turn)
	}

	// Time.
	now = now.Add(time.Hour)
	if turn := poll(report(r1, 9)); turn.Moving {
		t.Fatal("still moving an hour after")
	}
	third, fourth := add("subs.refresh"), add("connect")
	poll(report(r1, 9))
	now = now.Add(RouterCommandTTL)
	state(third, "unknown/") // before any poll says so
	state(fourth, "expired/")
	fifth := add("subs.refresh")
	if turn := poll(report(r1, 9)); seq(turn) != 11 || turn.Command.ID != fifth {
		t.Fatalf("after a day: %+v", turn.Command)
	}
	if turn := poll(report(r1, 10, done(10))); seq(turn) != 11 {
		t.Fatalf("a late result: %+v", turn.Command)
	}
	if c := state(third, "done/"); !c.TakenAt.Equal(now) {
		t.Fatalf("taken at %v", c.TakenAt)
	}
	if c := state(first, "done/"); !c.TakenAt.Before(now) {
		t.Fatal("the time of the first moved")
	}
	state(fourth, "expired/")

	// Cancelling, and a panel that was restored and is behind its router.
	sixth := add("connect")
	if ok, err := st.CancelRouterCommand(ctx, "dev_r", sixth, now); !ok || err != nil {
		t.Fatalf("cancel: %v, %v", ok, err)
	}
	state(sixth, "cancelled/")
	poll(report(r1, 11, done(11)))
	seventh := add("subs.refresh")
	if turn := poll(report(r1, 40)); seq(turn) != 41 {
		t.Fatalf("the router has seen 40: %+v", turn.Command)
	}
	eighth := add("connect")

	// State: kept while it is not sent.
	withState := report(r1, 40)
	withState.State, withState.RemoteLogin, withState.ACMEAccount = `{"model":"m"}`, true, "acct"
	if turn := poll(withState); turn.NoState {
		t.Error("the state was not kept")
	}
	at := now
	now = now.Add(time.Minute)
	poll(report(r1, 40))
	if r, err := st.Router(ctx, "dev_r"); err != nil || r.State != `{"model":"m"}` || !r.StateAt.Equal(at) || !r.SeenAt.Equal(now) || r.RemoteLogin || r.LastSeq != 41 {
		t.Fatalf("router = %+v, %v", r, err)
	}
	for _, until := range []time.Duration{time.Hour, time.Minute} {
		is("watch", st.WatchRouter(ctx, "dev_r", now.Add(until)), nil)
	}
	if turn := poll(report(r1, 40)); !turn.WatchUntil.Equal(now.Add(time.Hour)) {
		t.Errorf("watched until %v", turn.WatchUntil)
	}

	// Another router: only once the device itself has a new key. The commands of the one before end, the numbers go on.
	is("another router", st.BindRouter(ctx, "dev_r", k1, r2, now), ErrRouterBound)
	exec(`UPDATE device SET key_hash = ? WHERE id = 'dev_r'`, k2)
	is("a command for an old binding", st.AddRouterCommand(ctx, RouterCommand{ID: "x", DeviceID: "dev_r", Act: "connect", Args: "{}"}, now), ErrNotFound)
	is("another router, new device key", st.BindRouter(ctx, "dev_r", k2, r2, now), nil)
	if r, err := st.Router(ctx, "dev_r"); err != nil || !r.SeenAt.IsZero() || r.Level != "unset" {
		t.Errorf("the other router has not asked yet: %+v, %v", r, err)
	}
	state(seventh, "unknown/")
	state(eighth, "cancelled/")
	_, err := st.TakeRouterPoll(ctx, report(r1, 41), now)
	is("a poll of the router before", err, ErrRouterStale)
	add("subs.refresh")
	if turn := poll(report(r2, 0)); seq(turn) != 42 || !turn.NoState {
		t.Fatalf("the new router: %+v, %+v", turn, turn.Command)
	}

	// Pruning: old commands, more than 200 of a router, and everything of a removed device.
	for i := range 203 {
		exec(`INSERT INTO router_command (id, device_id, act, state, created_at, closed_at) VALUES (?, 'dev_r', 'x', 'done', ?, 1)`, fmt.Sprintf("old_%03d", i), now.Unix()-1000+int64(i))
	}
	exec(`INSERT INTO router_command (id, device_id, act, state, created_at, closed_at) VALUES ('ancient', 'dev_two', 'x', 'done', 5, 5), ('fresh', 'dev_two', 'x', 'done', ?, 5), ('orphan', 'dev_gone', 'x', 'done', ?, 5)`, now.Unix(), now.Unix())
	device("dev_two", bytes.Repeat([]byte{9}, 32))
	if _, _, err := st.PruneRouters(ctx, now.Add(-30*24*time.Hour), now); err != nil {
		t.Fatal(err)
	}
	if list, err := st.RouterCommands(ctx, "dev_r", 300, now); err != nil || len(list) != 200 || list[0].State != RouterGiven {
		t.Fatalf("%d commands kept, %v", len(list), err)
	}
	for id, want := range map[string]int{"dev_two": 1, "dev_gone": 0} {
		if list, err := st.RouterCommands(ctx, id, 9, now); err != nil || len(list) != want {
			t.Fatalf("%s: %+v, %v", id, list, err)
		}
	}
	exec(`UPDATE device SET revoked_at = 5 WHERE id = 'dev_r'`)
	is("bind to a removed device", st.BindRouter(ctx, "dev_r", k2, r2, now), ErrNotFound)
	if _, _, err := st.PruneRouters(ctx, now.Add(-30*24*time.Hour), now); err != nil {
		t.Fatal(err)
	}
	_, err = st.Router(ctx, "dev_r")
	is("the router of a removed device", err, ErrNotFound)
}

// follow has the poll bring the number the router was given last, as a router that knows it does.
func follow(t *testing.T, st *Store, p RouterReport) RouterReport {
	t.Helper()
	next := NewID("trn_")
	turn, err := st.RenewRouterTurn(context.Background(), p.DeviceID, p.PublicKey, NewID("trn_"))
	if err != nil {
		t.Fatal(err)
	}
	p.Turn, p.NextTurn = &turn, next
	return p
}

// routerTurnProof: of two polls with the same number one is taken, also when they come at once; the other changes nothing. It runs on
// SQLite (router_test.go) and on D1 (d1_limits_test.go).
func routerTurnProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	dev, other, key := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), bytes.Repeat([]byte{3}, 32)
	for _, q := range []string{
		`INSERT INTO user_group (id, name, created_at) VALUES ('grp_n', 'g', 1)`,
		`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_n', 'alice', 'grp_n', 1, x'01', x'02', 1)`,
	} {
		if _, err := st.W.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO device (id, user_id, kind, hwid_hash, key_hash, enrol_token_hash, first_seen_at, last_seen_at, created_at)
		VALUES ('dev_n', 'usr_n', 'link', ?, ?, ?, 1, 1, 1)`, bytes.Repeat([]byte{7}, 32), dev, bytes.Repeat([]byte{8}, 32)); err != nil {
		t.Fatal(err)
	}
	bind := func(key2 []byte) {
		t.Helper()
		if err := st.BindRouter(ctx, "dev_n", key2, key, now); err != nil {
			t.Fatal(err)
		}
	}
	router := func() Router {
		t.Helper()
		r, err := st.Router(ctx, "dev_n")
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	poll := func(turn *string, next string, last int64) error {
		_, err := st.TakeRouterPoll(ctx, RouterReport{DeviceID: "dev_n", PublicKey: key, Trusted: true, Level: "full", Last: last, Turn: turn, NextTurn: next}, now)
		return err
	}
	renew := func(first, want string) {
		t.Helper()
		if got, err := st.RenewRouterTurn(ctx, "dev_n", key, first); err != nil || got != want {
			t.Fatalf("the number = %q, %v, want %q", got, err, want)
		}
	}
	stale := func(what string, turn *string) {
		t.Helper()
		before := router()
		now = now.Add(time.Minute)
		if err := poll(turn, "never", before.LastSeq+5); !errors.Is(err, ErrRouterStale) {
			t.Fatalf("%s: %v, want ErrRouterStale", what, err)
		}
		if after := router(); !after.SeenAt.Equal(before.SeenAt) || after.LastSeq != before.LastSeq || after.Turn != before.Turn {
			t.Fatalf("%s changed the router: %+v, was %+v", what, after, before)
		}
	}
	text := func(s string) *string { return &s }

	bind(dev)
	renew("", "")
	if err := poll(nil, "unused", 0); err != nil || router().Turn != "" {
		t.Fatalf("a router that does not know the number: %v, %+v", err, router())
	}
	stale("the first poll with the field", text(""))
	stale("a number the panel never gave", text("a"))
	renew("a", "a")
	renew("b", "a")
	stale("no number", text(""))
	stale("a version without the field", nil)
	if err := poll(text("a"), "b", 1); err != nil || router().Turn != "b" || router().LastSeq != 1 {
		t.Fatalf("the next poll: %v, %+v", err, router())
	}
	stale("the same poll again", text("a"))

	const at = 8
	errs := make(chan error, at)
	var start sync.WaitGroup
	start.Add(1)
	for i := range at {
		go func() {
			start.Wait()
			errs <- poll(text("b"), fmt.Sprint("c", i), 2)
		}()
	}
	start.Done()
	taken := 0
	for range at {
		switch err := <-errs; {
		case err == nil:
			taken++
		case !errors.Is(err, ErrRouterStale):
			t.Fatal(err)
		}
	}
	if taken != 1 {
		t.Fatalf("%d of %d equal polls were taken, want 1", taken, at)
	}

	held := router().Turn
	bind(dev)
	renew("d", held) // the same hello changes nothing
	if _, err := st.W.ExecContext(ctx, `UPDATE device SET key_hash = ? WHERE id = 'dev_n'`, other); err != nil {
		t.Fatal(err)
	}
	bind(other)
	renew("", "")
	if _, err := st.RenewRouterTurn(ctx, "dev_n", other, "e"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another router's key: %v", err)
	}
}
