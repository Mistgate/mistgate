package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// relayLegStoreProof runs on SQLite and on D1 (relay_leg_test.go and d1_store_test.go): the probe of the other family lives in
// check_json.other_leg, has one writer, and the other writers of check_json (the check, the monitor, ForTarget's view) keep it.
func relayLegStoreProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	relayFixture(t, st)
	if err := st.CreateRelay(ctx, Relay{ID: "rly_a", InboundID: "inb_de1_hy", ViaNodeID: "nod_fi1", Network: "udp", Port: 8443}, now); err != nil {
		t.Fatal(err)
	}
	if _, ok := mustRelay(t, st, "rly_a").OtherLeg(); ok {
		t.Fatal("a new relay has a probe of the other family")
	}
	if err := st.SetRelayOtherLeg(ctx, "rly_missing", RelayOtherLeg{Family: "6"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a relay that is not there: %v", err)
	}

	// a probe alone is no check: the relay still has none
	probe := RelayOtherLeg{Family: "6", To: "[2001:db8::10]:443", Network: "udp",
		Leg:          RelayStage{Status: "ok", Verdict: "ok", Sender: "nod_fi1", Sent: 150, Got: 150, At: now.Unix()},
		ReverseReach: RelayStage{Status: "fail", Code: "timeout", Family: "6", At: now.Unix()},
		OKStreak:     2, OKAt: now.Unix(), FailStreak: 0}
	if err := st.SetRelayOtherLeg(ctx, "rly_a", probe); err != nil {
		t.Fatal(err)
	}
	l := mustRelay(t, st, "rly_a")
	if _, ok := l.Check(); ok {
		t.Fatal("a probe of the other family made a check")
	}
	got, ok := l.OtherLeg()
	if !ok || got != probe {
		t.Fatalf("the stored probe = %+v %v; want %+v", got, ok, probe)
	}
	if !strings.Contains(l.CheckJSON, `"ok_streak":2`) || strings.Contains(l.CheckJSON, "2.0") {
		t.Fatalf("a count was not stored as an integer: %s", l.CheckJSON)
	}

	// the other writers leave it alone, and so does the view of a target that changed
	c := RelayCheck{At: now.Unix(), Network: "udp", Port: 8443, To: "192.0.2.10:443", Leg: RelayStage{Status: "ok"}, Path: RelayStage{Status: "ok"}}
	c.Settle()
	if err := st.SetRelayCheck(ctx, "rly_a", c); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRelayMonitorCheck(ctx, "rly_a", RelayMonitorCheck{AtUnix: now.Unix(), OK: true}); err != nil {
		t.Fatal(err)
	}
	l = mustRelay(t, st, "rly_a")
	if got, ok := l.OtherLeg(); !ok || got != probe {
		t.Fatalf("a check or a monitor round changed the probe: %+v %v", got, ok)
	}
	if check, ok := l.Check(); !ok || check.To != c.To || !check.OK || check.Monitor == nil {
		t.Fatalf("the probe took the check with it: %+v %v", check, ok)
	}
	if got, ok := l.ForTarget("", "").OtherLeg(); !ok || got != probe {
		t.Fatalf("ForTarget dropped the probe: %+v %v", got, ok)
	}
	c.To = "192.0.2.10:8443" // another target: the check's own evidence goes, the probe of the other family is not part of it
	if err := st.SetRelayCheck(ctx, "rly_a", c); err != nil {
		t.Fatal(err)
	}
	if got, ok := mustRelay(t, st, "rly_a").OtherLeg(); !ok || got != probe {
		t.Fatalf("a check of a new target changed the probe: %+v %v", got, ok)
	}

	// the writer replaces its own member, and only it
	next := NextOtherLeg(probe, "6", probe.To, "udp", RelayStage{Status: "fail", Code: "broken", At: now.Add(time.Hour).Unix()}, RelayStage{})
	if err := st.SetRelayOtherLeg(ctx, "rly_a", next); err != nil {
		t.Fatal(err)
	}
	l = mustRelay(t, st, "rly_a")
	if got, ok := l.OtherLeg(); !ok || got != next || got.OKStreak != 0 || got.FailStreak != 1 {
		t.Fatalf("the replaced probe = %+v %v; want %+v", got, ok, next)
	}
	if check, ok := l.Check(); !ok || check.To != "192.0.2.10:8443" {
		t.Fatalf("the probe's writer changed the check: %+v %v", check, ok)
	}
}
