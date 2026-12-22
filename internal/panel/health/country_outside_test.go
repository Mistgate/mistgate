//go:build !js

package health

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"testing"
	"time"
)

// A probe whose tests did not all come back says nothing of a block: only a port it did connect to is taken from it.
func TestCountryJudgeUnfinishedProbeIsNotABlock(t *testing.T) {
	target := CountryTarget{Key: "de1", Ports: []uint16{443, 8443}}
	probe := func(n ObservedNode) ObservedProbe {
		n.Answered = true
		return ObservedProbe{Online: true, ControlOK: true, Eyeball: true, Nodes: map[string]ObservedNode{"de1": n}}
	}
	for _, tc := range []struct {
		name string
		node ObservedNode
		want string
	}{
		{"icmp only came back", ObservedNode{ICMPOK: true}, verdictUnknown},
		{"icmp silent, the ports did not come back", ObservedNode{}, verdictUnknown},
		{"one port of two came back shut", ObservedNode{ICMPOK: true, TCP: []ObservedPort{{Port: 443}}}, verdictUnknown},
		{"one port of two came back open", ObservedNode{ICMPOK: true, TCP: []ObservedPort{{Port: 443, OK: true}}}, verdictOK},
	} {
		verdict, _ := countryJudge(target, CountryObserved{Probes: []ObservedProbe{probe(tc.node), probe(tc.node)}}, nil)
		if verdict != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, verdict, tc.want)
		}
	}
}

func countryReasons(c *countryEnv, node string) string {
	c.t.Helper()
	return c.view(node).Reason
}

// An address a probe cannot be sent to, and a name nobody answered for, cost their own node its round and no other.
func TestCountryRoundSkipsWhatItCannotAsk(t *testing.T) {
	c := newCountryEnv(t)
	c.onlineNode("de1", "203.0.113.10")
	c.onlineNode("nl1", "10.0.0.5")
	c.onlineNode("fi1", "203.0.113.12")
	c.s.cfg.Resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "fi1.example.com" {
			return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}
		}
		return c.names[host], nil
	}
	c.tick()
	targets := c.src.roundsSnapshot()[0].Targets
	if len(targets) != 1 || targets[0].Key != "de1" {
		t.Fatalf("targets = %+v", targets)
	}
	for node, want := range map[string]string{"nl1": "target_refused", "fi1": "dns_failed"} {
		if got := countryReasons(c, node); got != want {
			t.Errorf("%s: reason %q, want %q", node, got, want)
		}
	}
	if got := c.verdicts("de1"); !slices.Equal(got, []string{verdictOK}) {
		t.Errorf("de1 = %v", got)
	}
}

// A name with a private and a public address is measured at the public one, whichever comes first.
func TestCountryRoundPrefersThePublicAddress(t *testing.T) {
	c := newCountryEnv(t)
	c.onlineNode("fi1", "203.0.113.12")
	c.s.cfg.Resolve = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.5"), netip.MustParseAddr("203.0.113.12")}, nil
	}
	c.tick()
	if targets := c.src.roundsSnapshot()[0].Targets; len(targets) != 1 || targets[0].IP != "203.0.113.12" {
		t.Fatalf("targets = %+v", targets)
	}
}

// A target the source refused is unknown, the rest of the round keeps its verdicts.
func TestCountryRoundRefusedTarget(t *testing.T) {
	c := newCountryEnv(t)
	c.onlineNode("de1", "203.0.113.10")
	c.onlineNode("nl1", "203.0.113.11")
	c.src.refused = []string{"nl1"}
	c.tick()
	if got := countryReasons(c, "nl1"); got != "target_refused" {
		t.Errorf("nl1: reason %q", got)
	}
	if got := c.verdicts("de1"); !slices.Equal(got, []string{verdictOK}) {
		t.Errorf("de1 = %v", got)
	}
}

// Whatever the source asks for, and whatever an earlier version stored, a hold ends within a day.
func TestCountryHoldHasACeiling(t *testing.T) {
	c := newCountryEnv(t)
	c.onlineNode("de1", "203.0.113.10")
	c.src.err = &CountryLimitError{Reset: 4000000000 * time.Second}
	start := c.clock.Now()
	c.tick()
	if d := c.s.countryHold(c.ctx).Sub(start); d <= 0 || d > countryMaxHold {
		t.Fatalf("held for %s", d)
	}
	if err := c.st.SetSettings(c.ctx, map[string]string{CountryHoldSetting: strconv.FormatInt(c.clock.Now().Unix()+4000000000, 10)}); err != nil {
		t.Fatal(err)
	}
	c.src.err = nil
	if !c.tick() {
		t.Error("a hold stored past the ceiling still stops the round")
	}
}

// A round asked by hand is "done" only when the source took the request.
func TestCountryNowTellsAFailedRound(t *testing.T) {
	for name, tc := range map[string]struct {
		set    func(*fakeCountrySource)
		reason string
	}{
		"failed":  {func(f *fakeCountrySource) { f.err = errors.New("globalping: request failed") }, "source_error"},
		"refused": {func(f *fakeCountrySource) { f.refused = []string{"n1"} }, "target_refused"},
		"off":     {func(f *fakeCountrySource) { f.err = ErrCountryStopped }, "off"},
	} {
		t.Run(name, func(t *testing.T) {
			n := newNowEnv(t)
			tc.set(n.src.fakeCountrySource)
			n.s.RunCountryNow(n.ctx, "n1")
			n.wait()
			got := n.s.countryNowViews(n.ctx, "n1")
			if st, why := stateOf(got[0], "globalping"); st != "failed" || why != tc.reason {
				t.Errorf("state %q reason %q, want failed %q", st, why, tc.reason)
			}
		})
	}
}

// A node with a private address is not asked for by hand either.
func TestCountryNowSkipsAPrivateAddress(t *testing.T) {
	n := newNowEnv(t)
	n.names["n1.example.com"] = []netip.Addr{netip.MustParseAddr("10.0.0.5")}
	v := n.s.RunCountryNow(n.ctx, "n1")
	n.wait()
	if st, why := stateOf(v, "globalping"); st != "skipped" || why != "no_address" {
		t.Errorf("state %q reason %q", st, why)
	}
}
