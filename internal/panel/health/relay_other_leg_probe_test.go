package health

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The probe of the family a relay on leg "auto" is not on (Fleet.ProbeRelayOtherLeg) is made while the relay's monitor fails and,
// for a relay that stands on IPv6 with the owner's return on, while it is healthy. These tests pin who gets it and how often.

const caps6 = "relay-forward/1 relay-forward/2"

// otherLegEnv is a UDP relay fi1 -> de1 on leg "auto" whose client probe always fails; the entry carries the IPv6 leg and the
// exit has an IPv6 address, so the other family has a target.
func otherLegEnv(t *testing.T) (*env, string) {
	t.Helper()
	e, _, id := newRelayMonitorEnv(t, func(c *Config) {
		c.Dialers = map[string]Dialer{"hysteria2": func(context.Context, Target, DialOptions) (Tunnel, error) {
			return nil, errors.New("probe dial failed")
		}}
	})
	e.exec(`UPDATE node SET agent_caps = ? WHERE id = 'fi1'`, caps6)
	e.exec(`UPDATE node SET ipv6_entry = '2001:db8::7' WHERE id = 'de1'`)
	e.fl.otherLeg = e.storingProbe(store.RelayStage{Status: "ok"})
	e.s.EnableRelayLegProposals(nil) // the probes are the automaton's
	return e, id
}

// storingProbe is what the real fleet does around the leg check: it stores NextOtherLeg of the stage the test says the other
// family has, made for the target the other family has now.
func (e *env) storingProbe(stage store.RelayStage) func(context.Context, string) (store.RelayOtherLeg, error) {
	return func(ctx context.Context, id string) (store.RelayOtherLeg, error) {
		link, err := e.st.RelayLink(ctx, id)
		if err != nil {
			return store.RelayOtherLeg{}, err
		}
		e.s.invalidateSnapshot()
		sn, err := e.s.snapshot(ctx)
		if err != nil {
			return store.RelayOtherLeg{}, err
		}
		doctors, err := e.st.IPv6Doctors(ctx)
		if err != nil {
			return store.RelayOtherLeg{}, err
		}
		exit := sn.targets[link.InboundID]
		family := link.OtherFamily()
		to := ""
		if host, ok := exit.node.Addrs(doctors).LegHost(family); ok {
			to = exit.in.RelayExit(host, exit.spec.Listen.Port).String()
		}
		stage.At, stage.Family = e.clock.Now().Unix(), family
		prev, _ := link.OtherLeg()
		o := store.NextOtherLeg(prev, family, to, link.Network, stage, store.RelayStage{})
		return o, e.st.SetRelayOtherLeg(ctx, id, o)
	}
}

func (e *env) relayRound(t *testing.T, id string) {
	t.Helper()
	if _, ok := e.s.roundRelay(e.ctx, relayTargetID(id)); !ok {
		t.Fatal("relay client-eye round was skipped")
	}
}

func (e *env) probes() int {
	e.fl.mu.Lock()
	defer e.fl.mu.Unlock()
	return len(e.fl.otherCalls)
}

func TestFailingAutoRelayIsProbedOncePerDiagnosisAndThenWhenDue(t *testing.T) {
	e, id := otherLegEnv(t)
	e.fl.otherLeg = e.storingProbe(store.RelayStage{Status: "fail", Code: "timeout"}) // the other family is dead too

	e.relayRound(t, id)
	if n := e.probes(); n != 1 {
		t.Fatalf("probes after the first failed round = %d, want 1", n)
	}
	e.relayRound(t, id) // the same diagnosis: nothing more
	if n := e.probes(); n != 1 {
		t.Fatalf("a repeated failed round probed again: %d", n)
	}
	e.clock.Advance(relayAutoCheckInterval) // the diagnosis is due again; one failure waits 30 minutes
	e.relayRound(t, id)
	if n := e.probes(); n != 2 {
		t.Fatalf("probes after 30 minutes = %d, want 2", n)
	}
	e.clock.Advance(relayAutoCheckInterval) // two failures wait an hour: the diagnosis runs, the probe is not due
	e.relayRound(t, id)
	if n := e.probes(); n != 2 {
		t.Fatalf("the probe of a dead family came before its pause: %d", n)
	}
	e.clock.Advance(relayAutoCheckInterval)
	e.relayRound(t, id)
	if n := e.probes(); n != 3 {
		t.Fatalf("probes after the pause = %d, want 3", n)
	}
}

func TestOtherLegProbeNeedsAnAutoLegTheBridgeDoesNotServe(t *testing.T) {
	for _, tc := range []struct{ name, set string }{
		{"pinned to IPv4", `leg = 'ipv4'`},
		{"pinned to IPv6", `leg = 'ipv6', active_leg = '6'`},
		{"a TCP relay the bridge serves", `network = 'tcp'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, id := otherLegEnv(t)
			e.exec(`UPDATE relay SET `+tc.set+` WHERE id = ?`, id)
			e.relayRound(t, id)
			if n := e.probes(); n != 0 {
				t.Fatalf("probes = %d, want none", n)
			}
		})
	}
}

func TestOtherLegProbeNeedsTheEntryToCarryIPv6WhenTheOtherFamilyIsIPv6(t *testing.T) {
	e, id := otherLegEnv(t)
	e.exec(`UPDATE node SET agent_caps = 'relay-forward/1' WHERE id = 'fi1'`)
	e.relayRound(t, id)
	if n := e.probes(); n != 0 {
		t.Fatalf("an entry without relay-forward/2 was asked to probe IPv6: %d", n)
	}
	// on IPv6 the other family is IPv4, which every entry carries
	e.exec(`UPDATE relay SET active_leg = '6' WHERE id = ?`, id)
	e.clock.Advance(relayAutoCheckInterval)
	e.relayRound(t, id)
	if n := e.probes(); n != 1 {
		t.Fatalf("probes of IPv4 from an old entry = %d, want 1", n)
	}
}

func TestOtherLegProbeIgnoresAStaleProbeOfAnotherTarget(t *testing.T) {
	e, id := otherLegEnv(t)
	// a fresh pass, but made for an address the exit no longer has
	stale := store.RelayOtherLeg{Family: store.RelayFamily6, To: "[2001:db8::99]:443", Network: "udp", Leg: store.RelayStage{Status: "ok", At: e.clock.Now().Unix()}}
	if err := e.st.SetRelayOtherLeg(e.ctx, id, stale); err != nil {
		t.Fatal(err)
	}
	e.relayRound(t, id)
	if n := e.probes(); n != 1 {
		t.Fatalf("a probe of an old target held the new one back: %d probes", n)
	}
}

func TestOtherLegProbeHasItsOwnBudget(t *testing.T) {
	e, id := otherLegEnv(t)
	var checkLeft, probeLeft time.Duration
	e.fl.mu.Lock()
	e.fl.relayCheck = func(ctx context.Context, _ string, _ ...string) (store.RelayCheck, error) {
		d, ok := ctx.Deadline()
		if !ok {
			t.Error("CheckRelay has no deadline")
		}
		checkLeft = time.Until(d)
		time.Sleep(50 * time.Millisecond) // whatever it spends does not count against the probe
		return store.RelayCheck{}, nil
	}
	e.fl.mu.Unlock()
	inner := e.fl.otherLeg
	e.fl.otherLeg = func(ctx context.Context, id string) (store.RelayOtherLeg, error) {
		d, ok := ctx.Deadline()
		if !ok {
			t.Error("the probe has no deadline")
		}
		probeLeft = time.Until(d)
		return inner(ctx, id)
	}
	e.relayRound(t, id)
	if e.probes() != 1 {
		t.Fatal("no probe")
	}
	if checkLeft <= 0 || checkLeft > roundBudget {
		t.Fatalf("CheckRelay got %v, want at most %v", checkLeft, roundBudget)
	}
	if probeLeft <= roundBudget || probeLeft > relayOtherLegBudget {
		t.Fatalf("the probe got %v, want more than the diagnosis's %v and at most %v", probeLeft, roundBudget, relayOtherLegBudget)
	}
}

func TestOtherLegProbeSurvivesAFailedCheck(t *testing.T) {
	e, id := otherLegEnv(t)
	e.fl.mu.Lock()
	e.fl.relayCheck = func(context.Context, string, ...string) (store.RelayCheck, error) {
		return store.RelayCheck{}, errors.New("entry offline")
	}
	e.fl.mu.Unlock()
	e.relayRound(t, id)
	if n := e.probes(); n != 1 {
		t.Fatalf("a failed CheckRelay stopped the probe: %d", n)
	}
}

// A relay that works is not diagnosed, so nothing probes it unless it stands on IPv6 and the owner wants it back.
func TestHealthyRelayIsProbedOnlyForTheReturnToIPv4(t *testing.T) {
	p := newProbeServer(t)
	p.srv.Config.Handler.(*http.ServeMux).HandleFunc("/download", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, relayDownloadBytes)) })
	setup := func(t *testing.T, sql string) (*env, string) {
		e, _, id := newRelayMonitorEnv(t, func(c *Config) {
			c.Probe204URL, c.ProbeTraceURL = p.url204, p.urlTr
			c.ProbeDownloadURL = strings.Replace(p.url204, "/generate_204", "/download", 1)
			c.Dialers = map[string]Dialer{"hysteria2": func(context.Context, Target, DialOptions) (Tunnel, error) { return p.tunnel(), nil }}
		})
		e.exec(`UPDATE node SET agent_caps = ? WHERE id = 'fi1'`, caps6)
		e.exec(`UPDATE node SET ipv6_entry = '2001:db8::7' WHERE id = 'de1'`)
		e.exec(`UPDATE relay SET `+sql+` WHERE id = ?`, id)
		e.fl.otherLeg = e.storingProbe(store.RelayStage{Status: "ok"})
		e.s.EnableRelayLegProposals(nil)
		return e, id
	}

	for _, tc := range []struct{ name, set string }{
		{"on IPv4", `leg_return = 1`},
		{"on IPv6 without the return", `active_leg = '6'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, id := setup(t, tc.set)
			e.relayRound(t, id)
			if n := e.probes(); n != 0 {
				t.Fatalf("probes = %d, want none", n)
			}
		})
	}

	t.Run("on IPv6 with the return and proven: without a diagnosis", func(t *testing.T) {
		e, id := setup(t, `active_leg = '6', leg_return = 1`)
		ok := store.RelayStage{Status: "ok"}
		check := store.RelayCheck{At: e.clock.Now().Unix(), Network: "udp", Port: 8443, To: "[2001:db8::7]:443", Leg: ok, Path: ok}
		check.Settle()
		if err := e.st.SetRelayCheck(e.ctx, id, check); err != nil {
			t.Fatal(err)
		}
		e.relayRound(t, id)
		if n := e.probes(); n != 1 || len(e.fl.relayCalls) != 0 {
			t.Fatalf("%d probes and %d diagnoses, want 1 and none", n, len(e.fl.relayCalls))
		}
	})

	t.Run("on IPv6 with the return: every half hour", func(t *testing.T) {
		e, id := setup(t, `active_leg = '6', leg_return = 1`)
		e.relayRound(t, id)
		if n := e.probes(); n != 1 {
			t.Fatalf("first round: %d probes, want 1", n)
		}
		e.clock.Advance(relayAutoCheckInterval - time.Minute)
		e.relayRound(t, id)
		if n := e.probes(); n != 1 {
			t.Fatalf("after 29 minutes: %d probes, want 1", n)
		}
		e.clock.Advance(time.Minute)
		e.relayRound(t, id)
		if n := e.probes(); n != 2 {
			t.Fatalf("after 30 minutes: %d probes, want 2", n)
		}
		e.clock.Advance(relayAutoCheckInterval)
		e.relayRound(t, id)
		if n := e.probes(); n != 3 {
			t.Fatalf("after an hour: %d probes, want 3", n)
		}
		link, err := e.st.RelayLink(e.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if o, ok := link.OtherLeg(); !ok || o.Family != store.RelayFamily4 || o.OKStreak != 3 {
			t.Fatalf("the stored probe = %+v ok=%v, want IPv4 with 3 counted passes", o, ok)
		}
		if !slices.Equal(e.fl.otherCalls, []string{id, id, id}) {
			t.Fatalf("probed %v", e.fl.otherCalls)
		}
	})
}
