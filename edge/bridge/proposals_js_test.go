//go:build js && wasm

package bridge

import (
	"context"
	"io"
	"log/slog"
	"syscall/js"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/app"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/fleet/firewallrpc"
	"github.com/mistgate/mistgate/internal/panel/mirror/mirrorrpc"
	"github.com/mistgate/mistgate/internal/panel/proposal/proposalrpc"
	"github.com/mistgate/mistgate/internal/panel/routergate/routergaterpc"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/telegram/usernotifyrpc"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// What the proposals work costs a cron tick in sequential D1 calls: the same warm tick is run on an empty system and with a
// proposal that applies, and the difference is the work's. On an empty system it is the one read of the proposals that apply
// (already inside the cold tick of TestCronOpRunsEdgeTickAndReleasesFanout), and no lease; with one proposal applying it adds the
// round lease (the product has no applier of any kind yet, so the proposal stays applying and nothing else is written).
func TestCronProposalsWorkCost(t *testing.T) {
	ctx := context.Background()
	binding := js.Global().Get("__d1")
	binding.Call("__reset")
	st, err := store.OpenD1(ctx, binding)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	key := make([]byte, vault.KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	vlt, err := vault.New(key)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	authSvc, err := auth.New(st, auth.Config{RPID: "example.com", Origins: []string{"https://example.com"}, Vault: vlt}, log)
	if err != nil {
		t.Fatal(err)
	}
	runner := newEdgeTaskRunner()
	built, err := app.Build(app.Config{
		Store: st, Vault: vlt, Auth: authSvc, Clock: time.Now, Logger: log, DataDir: edgeNoFilesystemDataDir, MasterKey: key,
		Instance: app.InstanceConfig{
			PublicURL: "https://example.com", AdminPrefix: "/admin/", RPID: "example.com",
			RPOrigins: []string{"https://example.com"}, AgentSNI: "agent.example.com", SubPrefix: "/sub/",
		},
		Remote: &cronTestRemote{}, AfterResponse: runner.Run, ProposalAPI: proposalrpc.Handler,
		UserNotifyAPI: usernotifyrpc.Handler,
		FirewallAPI:   firewallrpc.Handler,
		SubMirrorAPI:  mirrorrpc.Handler,
		RouterGateAPI: routergaterpc.Handler,
	})
	if err != nil {
		t.Fatal(err)
	}
	stateMu.Lock()
	previous := state
	state = &edgeState{store: st, fleet: built.Fleet, panel: built, handler: built.Handler, afterResponse: runner}
	stateMu.Unlock()
	t.Cleanup(func() {
		stateMu.Lock()
		state = previous
		stateMu.Unlock()
	})

	// a minute that is none of 10 (the fan-out), 17 (retention) and the multiples of five (the Telegram watcher); each tick starts with the evaluator's lease expired
	tick := func(minute int) int {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, `UPDATE job_lease SET expires_at = 0`); err != nil {
			t.Fatal(err)
		}
		args := js.Global().Get("Object").New()
		at := time.Date(2026, 12, 1, 12, minute, 0, 0, time.UTC)
		args.Set("at", at.UnixMilli())
		binding.Call("__beginQueryCount", "proposals tick")
		ended := false
		defer func() {
			if !ended {
				binding.Call("__endQueryCount")
			}
		}()
		out, err := cron([]js.Value{args}, testTicks...)
		if err != nil {
			t.Fatal(err)
		}
		awaitCronPromise(t, out.Get("waitUntil"))
		counts := binding.Call("__endQueryCount")
		ended = true
		return counts.Get("sequentialQueries").Int()
	}
	tick(3) // the cold tick: caches, settings
	empty := tick(4)
	if _, _, err := st.InsertProposal(ctx, store.NewProposal{Kind: "port_move", NodeID: "nod_a", Subject: "inb_1", Reason: "silent_port",
		Status: store.ProposalApplying, Change: store.ProposalChange{Field: "port", From: "8443", To: "2087"}}, time.Date(2026, 12, 1, 12, 4, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	applying := tick(6) // not a fifth minute: the Telegram watcher reads once more then
	if got := applying - empty; got != 1 {
		t.Fatalf("a proposal that applies costs %d more sequential D1 calls than an empty system (%d against %d), want 1 (the round lease)", got, applying, empty)
	}
	if p, err := st.OpenProposals(ctx, "port_move"); err != nil || len(p) != 1 || p[0].Status != store.ProposalApplying {
		t.Fatalf("the proposal of a kind with no applier changed: %+v, %v", p, err)
	}
}
