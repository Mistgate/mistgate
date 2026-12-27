//go:build js && wasm

package bridge

import (
	"context"
	"io"
	"log/slog"
	"syscall/js"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/app"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/fleet/firewallrpc"
	"github.com/mistgate/mistgate/internal/panel/health"
	"github.com/mistgate/mistgate/internal/panel/mirror/mirrorrpc"
	"github.com/mistgate/mistgate/internal/panel/proposal/proposalrpc"
	"github.com/mistgate/mistgate/internal/panel/protocols/builtin"
	"github.com/mistgate/mistgate/internal/panel/routergate/routergaterpc"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/telegram/usernotifyrpc"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// What the silent-port detector costs the evaluator pass in sequential D1 calls: the same passes are run by an evaluator with the
// detector and one without, on a fresh D1 each, and the difference is the detector's. A Worker's cron tick has a budget of calls
// (TestCronOpRunsEdgeTickAndReleasesFanout), so the detector must cost nothing where there is nothing to judge or hold.

// silentCalls runs the passes on a fresh D1 (set up by seed, which gets the pass hour) and returns the calls of each pass.
type silentPass struct {
	at   time.Time
	seed func(ctx context.Context, st *store.Store) // runs before the pass, outside the count
}

func silentCalls(t *testing.T, detector bool, setup func(ctx context.Context, t *testing.T, p *app.Panel), passes []silentPass) []int {
	t.Helper()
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
	built, err := app.Build(app.Config{
		Store: st, Vault: vlt, Auth: authSvc, Clock: time.Now, Logger: log, DataDir: edgeNoFilesystemDataDir, MasterKey: key,
		Instance: app.InstanceConfig{
			PublicURL: "https://example.com", AdminPrefix: "/admin/", RPID: "example.com",
			RPOrigins: []string{"https://example.com"}, AgentSNI: "agent.example.com", SubPrefix: "/sub/",
		},
		Remote: &cronTestRemote{}, AfterResponse: newEdgeTaskRunner().Run, ProposalAPI: proposalrpc.Handler,
		UserNotifyAPI: usernotifyrpc.Handler,
		FirewallAPI:   firewallrpc.Handler,
		SubMirrorAPI:  mirrorrpc.Handler,
		RouterGateAPI: routergaterpc.Handler,
	})
	if err != nil {
		t.Fatal(err)
	}
	if setup != nil {
		setup(ctx, t, built)
	}
	var now time.Time
	svc := health.New(st, vlt, builtin.Registry(), built.Fleet, health.Config{
		Edge: true, Log: log, Now: func() time.Time { return now }, RoundLease: app.EdgeRoundLease(st, log), StartGrace: time.Nanosecond,
	})
	if detector {
		svc.EnableSilentPorts()
	}
	var out []int
	for _, p := range passes {
		now = p.at
		if p.seed != nil {
			p.seed(ctx, st)
		}
		if _, err := st.W.ExecContext(ctx, `UPDATE job_lease SET expires_at = 0 WHERE name = 'health-eval'`); err != nil {
			t.Fatal(err)
		}
		pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		binding.Call("__beginQueryCount", "evaluator pass")
		svc.EvaluateOnce(pctx)
		counts := binding.Call("__endQueryCount")
		cancel()
		out = append(out, counts.Get("sequentialQueries").Int())
	}
	return out
}

// silentServer adds an active node with one Hysteria2 server.
func silentServer(ctx context.Context, t *testing.T, p *app.Panel) {
	t.Helper()
	at := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	if _, err := p.Store.CreateEnrollment(ctx, &store.NodeRow{ID: "nod_silent", Name: "de1.example.com", Address: "de1.example.com"}, "",
		[]byte("silent-enrollment-token"), "silent", at, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Store.NodeHello(ctx, "nod_silent", 1, store.HelloInfo{Instance: "silent"}, at); err != nil {
		t.Fatal(err)
	}
	prof, err := p.Access.CreateProfile(ctx, connect.NewRequest(&adminv1.CreateProfileRequest{Protocol: "hysteria2", Name: "hy2"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Access.CreateInbound(ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: prof.Msg.Profile.Id, NodeId: "nod_silent", PortOverride: 443})); err != nil {
		t.Fatal(err)
	}
}

func TestSilentPortDetectorCallBudget(t *testing.T) {
	at := time.Date(2026, 10, 9, 12, 20, 0, 0, time.UTC)
	next := func(d time.Duration) time.Time { return at.Add(d) }
	delta := func(name string, setup func(context.Context, *testing.T, *app.Panel), passes []silentPass) []int {
		off := silentCalls(t, false, setup, passes)
		on := silentCalls(t, true, setup, passes)
		d := make([]int, len(on))
		for i := range on {
			d[i] = on[i] - off[i]
		}
		t.Logf("%s: without the detector %v, with it %v, the detector adds %v", name, off, on, d)
		return d
	}
	same := func(name string, got, want []int) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %v, want %v", name, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("%s: the detector adds %v calls to the passes, want %v", name, got, want)
				return
			}
		}
	}

	// An empty fleet: nothing to judge, hold or clean, so nothing is read or written, in the hour of the first pass and the next.
	same("an empty fleet", delta("an empty fleet", nil, []silentPass{{at: at}, {at: next(time.Minute)}, {at: next(time.Hour)}}), []int{0, 0, 0})

	// A fleet with a server and nothing silent: the first pass of an hour counts (one batch of statistics and one write of the
	// result); the passes after it in the same hour cost nothing; the next hour counts again.
	same("a fleet of one server", delta("a fleet of one server", silentServer, []silentPass{{at: at}, {at: next(time.Minute)}, {at: next(10 * time.Minute)}, {at: next(time.Hour)}}),
		[]int{2, 0, 0, 2})

	// A stale result on an emptied fleet is cleared once.
	stale := func(ctx context.Context, st *store.Store) {
		if err := st.SetSilentPorts(ctx, store.SilentPorts{Hour: 1, Nodes: map[string][]store.SilentFinding{"nod_gone": {{InboundID: "inb_gone", State: "suspect", Reason: "partial", Port: 443}}}}); err != nil {
			t.Fatal(err)
		}
	}
	same("a stale result on an empty fleet", delta("a stale result on an empty fleet", nil, []silentPass{{at: at, seed: stale}, {at: next(time.Minute)}}), []int{1, 0})
}

// The pass that gathers the second source of a finding that is suspect (here, one stored for the server) reads what the Cloudflare
// edition has of it, and writes the result only when it changed.
func TestSilentPortEvidencePassCalls(t *testing.T) {
	at := time.Date(2026, 10, 9, 12, 20, 0, 0, time.UTC)
	h2 := time.Date(2026, 10, 9, 11, 0, 0, 0, time.UTC).Unix()
	var inbound string
	setup := func(ctx context.Context, t *testing.T, p *app.Panel) {
		silentServer(ctx, t, p)
		ins, err := p.Store.FleetInbounds(ctx, "nod_silent", false)
		if err != nil || len(ins) != 1 {
			t.Fatalf("inbounds %v, %v", ins, err)
		}
		inbound = ins[0].ID
	}
	suspect := func(ctx context.Context, st *store.Store) {
		err := st.SetSilentPorts(ctx, store.SilentPorts{Hour: h2, Nodes: map[string][]store.SilentFinding{"nod_silent": {
			{InboundID: inbound, Profile: "hy2", Protocol: "hysteria2", Network: "udp", Port: 443, State: "suspect", Reason: "partial", Since: h2 - 3600}}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	passes := []silentPass{{at: at, seed: suspect}, {at: at.Add(time.Minute)}, {at: at.Add(11 * time.Minute)}}
	off := silentCalls(t, false, setup, passes)
	on := silentCalls(t, true, setup, passes)
	d := make([]int, len(on))
	for i := range on {
		d[i] = on[i] - off[i]
	}
	t.Logf("evidence: without the detector %v, with it %v, the detector adds %v", off, on, d)
	// the first pass reads the country, the TCP checks and the app's reports and stores the result once; a pass inside ten minutes
	// reads nothing; the next gathers again (the time of the gathering is stored with it)
	if want := []int{4, 0, 4}; d[0] != want[0] || d[1] != want[1] || d[2] != want[2] {
		t.Errorf("the detector adds %v calls to the passes, want %v", d, want)
	}
}
