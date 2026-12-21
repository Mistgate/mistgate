package health

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/store"
)

const (
	tH1 = int64(500 * silentHour)
	tH2 = tH1 + silentHour
)

// A device of a case: stay is served by the server in both hours, move by another server and not by this one, idle by nobody.
func stay(user string) silentDev {
	return silentDev{User: user, LastBefore: tH1 - silentHour, Hours: 3, DirectH1: true, DirectH2: true}
}
func move(user string) silentDev {
	return silentDev{User: user, LastBefore: tH1 - silentHour, Hours: 3, ElseH1: true, ElseH2: true}
}
func idle(user string) silentDev {
	return silentDev{User: user, LastBefore: tH1 - silentHour, Hours: 3}
}

// devs makes n devices with `mk`, each of its own person unless `people` is positive (then they share that many people).
func devs(n, people int, mk func(string) silentDev) []silentDev {
	var out []silentDev
	for i := range n {
		u := fmt.Sprintf("usr%d", i)
		if people > 0 {
			u = fmt.Sprintf("usr%d", i%people)
		}
		out = append(out, mk(u))
	}
	return out
}

// A case that passes every guard and has no devices yet; the tests fill Devs and change what they probe.
func caseWith(mod func(*silentCase), groups ...[]silentDev) silentCase {
	c := silentCase{
		silentServer: silentServer{NodeID: "nod_a", InboundID: "inb_1", ProfileID: "prf_1", Profile: "Fast", Protocol: "hysteria2", Network: "udp", Port: 8443,
			AgentLinks: true, Connected: true, LastConnected: tH1 - silentHour, TriesKnown: true},
		H1: tH1, H2: tH2, Since: tH1 - 48*silentHour, SamplesH1: 60, SamplesH2: 60, OthersServed: true, Tries: 0,
	}
	for _, g := range groups {
		c.Devs = append(c.Devs, g...)
	}
	if mod != nil {
		mod(&c)
	}
	return c
}

func TestJudgeSilentTable(t *testing.T) {
	cases := []struct {
		name         string
		c            silentCase
		state, why   string
		wantBaseline int
		wantMoved    int
		wantStayed   int
	}{
		// guards, each on both sides of its edge
		{"agent too old", caseWith(func(c *silentCase) { c.AgentLinks = false }, devs(8, 0, move)), silentNotJudged, reasonAgentOld, 0, 0, 0},
		{"agent not connected", caseWith(func(c *silentCase) { c.Connected = false }, devs(8, 0, move)), silentNotJudged, reasonReconnect, 0, 0, 0},
		{"reconnected inside the window", caseWith(func(c *silentCase) { c.LastConnected = tH1 - 600 + 1 }, devs(8, 0, move)), silentNotJudged, reasonReconnect, 0, 0, 0},
		{"reconnected exactly at the margin is fine", caseWith(func(c *silentCase) { c.LastConnected = tH1 - 600 }, devs(8, 0, move)), silentSilent, "", 8, 8, 0},
		{"stats gap in h1", caseWith(func(c *silentCase) { c.SamplesH1 = 29 }, devs(8, 0, move)), silentNotJudged, reasonStatsGap, 0, 0, 0},
		{"stats gap in h2", caseWith(func(c *silentCase) { c.SamplesH2 = 29 }, devs(8, 0, move)), silentNotJudged, reasonStatsGap, 0, 0, 0},
		{"enough samples", caseWith(func(c *silentCase) { c.SamplesH1, c.SamplesH2 = 30, 30 }, devs(8, 0, move)), silentSilent, "", 8, 8, 0},
		{"warming up after a change", caseWith(func(c *silentCase) { c.Since = tH1 - 24*3600 + 1 }, devs(8, 0, move)), silentNotJudged, reasonWarmingUp, 0, 0, 0},
		{"warm exactly at 24 hours", caseWith(func(c *silentCase) { c.Since = tH1 - 24*3600 }, devs(8, 0, func(u string) silentDev {
			d := move(u)
			d.LastBefore = tH1 - 24*3600
			return d
		})), silentSilent, "", 8, 8, 0},
		{"four devices are too few", caseWith(nil, devs(4, 0, move)), silentNotJudged, reasonFewDevices, 4, 0, 0},
		{"five devices are enough", caseWith(nil, devs(5, 0, move)), silentSilent, "", 5, 5, 0},
		{"devices from before the last change do not count", caseWith(func(c *silentCase) { c.Since = tH1 - 30*silentHour }, devs(4, 0, move), devs(3, 0, func(u string) silentDev {
			d := move(u)
			d.LastBefore = tH1 - 40*silentHour
			return d
		})), silentNotJudged, reasonFewDevices, 4, 0, 0},

		// a device counts in the baseline from three different hours of it: a visitor that looked in once or twice does not
		{"two hours is a visitor", caseWith(nil, devs(4, 0, move), devs(1, 0, func(u string) silentDev {
			d := move(u)
			d.Hours = 2
			return d
		})), silentNotJudged, reasonFewDevices, 4, 0, 0},
		{"visitors do not make a departure", caseWith(nil, devs(5, 0, idle), devs(4, 0, func(u string) silentDev {
			d := move(u)
			d.Hours = 1
			return d
		})), silentOK, "", 0, 0, 0},
		{"three hours is enough, four too", caseWith(nil, devs(4, 0, func(u string) silentDev {
			d := move(u)
			d.Hours = 4
			return d
		}), devs(1, 0, move)), silentSilent, "", 5, 5, 0},

		// the thresholds of silent and suspect
		{"moved 3 of 3 people", caseWith(nil, devs(3, 0, move), devs(3, 0, idle)), silentSilent, "", 6, 3, 0},
		{"moved 2 is few", caseWith(nil, devs(2, 0, move), devs(4, 0, idle)), silentSuspect, reasonFewMoved, 6, 2, 0},
		{"moved 1 is few", caseWith(nil, devs(1, 0, move), devs(5, 0, idle)), silentSuspect, reasonFewMoved, 6, 1, 0},
		{"moved 0 is fine", caseWith(nil, devs(6, 0, idle)), silentOK, "", 0, 0, 0},
		{"one person only", caseWith(nil, devs(3, 1, move), devs(3, 0, idle)), silentSuspect, reasonOnePerson, 6, 3, 0},
		{"two people", caseWith(nil, devs(3, 2, move), devs(3, 0, idle)), silentSilent, "", 6, 3, 0},
		{"stayed 1, moved 4: the edge of silent", caseWith(nil, devs(1, 0, stay), devs(4, 0, move)), silentSilent, "", 5, 4, 1},
		{"stayed 1, moved 3: partial", caseWith(nil, devs(1, 0, stay), devs(3, 0, move), devs(1, 0, idle)), silentSuspect, reasonPartial, 5, 3, 1},
		{"stayed 2, moved 4: the edge of suspect", caseWith(nil, devs(2, 0, stay), devs(4, 0, move)), silentSuspect, reasonPartial, 6, 4, 2},
		{"stayed 2, moved 3: most still come", caseWith(nil, devs(2, 0, stay), devs(3, 0, move)), silentOK, "", 0, 0, 0},
		{"stayed 1, moved 2: the edge of suspect with few", caseWith(nil, devs(1, 0, stay), devs(2, 0, move), devs(2, 0, idle)), silentSuspect, reasonFewMoved, 5, 2, 1},
		{"stayed 1, moved 1: not suspect", caseWith(nil, devs(1, 0, stay), devs(1, 0, move), devs(3, 0, idle)), silentOK, "", 0, 0, 0},

		{"moved seen only in h2", caseWith(nil, devs(5, 0, func(u string) silentDev {
			d := move(u)
			d.ElseH1 = false
			return d
		})), silentSilent, "", 5, 5, 0},
		{"moved seen only in h1", caseWith(nil, devs(5, 0, func(u string) silentDev {
			d := move(u)
			d.ElseH2 = false
			return d
		})), silentSilent, "", 5, 5, 0},
		{"stayed in h1 only is stayed", caseWith(nil, devs(1, 0, func(u string) silentDev {
			d := stay(u)
			d.DirectH2 = false
			return d
		}), devs(3, 0, move), devs(1, 0, idle)), silentSuspect, reasonPartial, 5, 3, 1},
		{"stayed in h2 only is stayed", caseWith(nil, devs(1, 0, func(u string) silentDev {
			d := stay(u)
			d.DirectH1 = false
			return d
		}), devs(3, 0, move), devs(1, 0, idle)), silentSuspect, reasonPartial, 5, 3, 1},
		{"two people, partial", caseWith(nil, devs(1, 0, stay), devs(3, 2, move), devs(1, 0, idle)), silentSuspect, reasonPartial, 5, 3, 1},
		{"empty in h2 but not h1, and most people still come", caseWith(nil, devs(2, 0, func(u string) silentDev {
			d := stay(u)
			d.DirectH2 = false
			return d
		}), devs(4, 0, move)), silentSuspect, reasonPartial, 6, 4, 2},

		// the server is not empty in both hours
		{"empty in h2 only", caseWith(nil, devs(5, 0, move), devs(3, 0, func(u string) silentDev {
			return silentDev{User: u, DirectH1: true} // new devices that came in h1 and left again
		})), silentSuspect, reasonOneHour, 5, 5, 0},
		{"served in h2 only is not one_hour", caseWith(nil, devs(5, 0, move), devs(3, 0, func(u string) silentDev {
			return silentDev{User: u, DirectH2: true}
		})), silentSuspect, reasonPartial, 5, 5, 0},
		{"one new device in each hour is still empty", caseWith(nil, devs(5, 0, move), []silentDev{{User: "n1", DirectH1: true}, {User: "n2", DirectH2: true}}), silentSilent, "", 5, 5, 0},
		{"two new devices in an hour are not empty", caseWith(nil, devs(5, 0, move), []silentDev{{User: "n1", DirectH1: true}, {User: "n2", DirectH1: true}, {User: "n3", DirectH2: true}}), silentSuspect, reasonOneHour, 5, 5, 0},

		// the other servers of the node
		{"the others of the node are quiet", caseWith(func(c *silentCase) { c.OthersServed = false }, devs(6, 0, move)), silentSuspect, reasonNodeQuiet, 6, 6, 0},
		{"the only server of its node", caseWith(func(c *silentCase) { c.OthersServed, c.OnlyServer = false, true }, devs(6, 0, move)), silentSilent, "", 6, 6, 0},

		// what the quiet server saw
		{"no variant: the engine does not show attempts", caseWith(func(c *silentCase) { c.TriesKnown = false }, devs(6, 0, move)), silentSilent, "", 6, 6, 0},
		{"nothing arrives", caseWith(func(c *silentCase) { c.Tries = 0 }, devs(6, 0, move)), silentSilent, "", 6, 6, 0},
		{"two attempts say nothing", caseWith(func(c *silentCase) { c.Tries = 2 }, devs(6, 0, move)), silentSilent, "", 6, 6, 0},
		{"three attempts that do not finish", caseWith(func(c *silentCase) { c.Tries = 3 }, devs(6, 0, move)), silentSilent, "", 6, 6, 0},

		// an open alert: held while the server is empty, whatever the baseline became, closed by people coming back
		{"open: one device in the last hour holds", caseWith(func(c *silentCase) {
			c.Open = true
			c.Devs = []silentDev{{User: "u", DirectH2: true}}
		}), silentSilent, reasonHeld, 0, 0, 0},
		{"open: nobody left holds with no baseline", caseWith(func(c *silentCase) { c.Open = true }), silentSilent, reasonHeld, 0, 0, 0},
		{"open: two devices in the last hour close", caseWith(func(c *silentCase) {
			c.Open = true
			c.Devs = []silentDev{{User: "u", DirectH2: true}, {User: "v", DirectH2: true}}
		}), silentOK, "", 0, 0, 0},
		{"open: people in h1 only still hold", caseWith(func(c *silentCase) {
			c.Open = true
			c.Devs = []silentDev{{User: "u", DirectH1: true}, {User: "v", DirectH1: true}, {User: "w", DirectH1: true}}
		}), silentSilent, reasonHeld, 0, 0, 0},
		{"open: a guard that fails is not judged", caseWith(func(c *silentCase) { c.Open, c.Connected = true, false }), silentNotJudged, reasonReconnect, 0, 0, 0},
		{"open: stats gap is not judged", caseWith(func(c *silentCase) { c.Open, c.SamplesH2 = true, 0 }), silentNotJudged, reasonStatsGap, 0, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := judgeSilent(tc.c)
			if r.State != tc.state || r.Reason != tc.why || r.Baseline != tc.wantBaseline || r.Moved != tc.wantMoved || r.Stayed != tc.wantStayed {
				t.Fatalf("got %s/%q baseline %d moved %d stayed %d, want %s/%q baseline %d moved %d stayed %d",
					r.State, r.Reason, r.Baseline, r.Moved, r.Stayed, tc.state, tc.why, tc.wantBaseline, tc.wantMoved, tc.wantStayed)
			}
		})
	}
}

func TestJudgeSilentVariantAndSince(t *testing.T) {
	for _, tc := range []struct {
		tries int64
		known bool
		want  string
	}{{0, true, variantNothingArrives}, {1, true, ""}, {2, true, ""}, {3, true, variantHandshakeFail}, {40, true, variantHandshakeFail}, {0, false, ""}, {9, false, ""}} {
		r := judgeSilent(caseWith(func(c *silentCase) { c.Tries, c.Unfinished, c.TriesKnown = tc.tries, tc.tries, tc.known }, devs(6, 0, move)))
		if r.State != silentSilent || r.Variant != tc.want {
			t.Errorf("tries %d known %v: %s variant %q, want silent %q", tc.tries, tc.known, r.State, r.Variant, tc.want)
		}
	}
	// the held alert keeps saying what the server sees
	if r := judgeSilent(caseWith(func(c *silentCase) { c.Open, c.Tries, c.Unfinished = true, 5, 5 })); r.Variant != variantHandshakeFail {
		t.Errorf("held variant = %q", r.Variant)
	}
	// since: the hour after the newest hour the server served a device; people served in h1 push it to h2
	moved := devs(6, 0, move)
	moved[0].LastBefore = tH1 - 5*silentHour
	moved[1].LastBefore = tH1 - 3*silentHour
	if r := judgeSilent(caseWith(nil, moved)); r.Since != tH1 {
		t.Errorf("since = %d, want %d", r.Since, tH1)
	}
	withH2 := append(devs(5, 0, move), silentDev{User: "n", DirectH2: true})
	if r := judgeSilent(caseWith(nil, withH2)); r.State != silentSilent || r.Since != tH2+silentHour {
		t.Errorf("since with a device in h2 = %d (%s), want %d", r.Since, r.State, tH2+silentHour)
	}
	withH1 := append(devs(5, 0, move), silentDev{User: "n", DirectH1: true})
	if r := judgeSilent(caseWith(nil, withH1)); r.State != silentSilent || r.Since != tH1+silentHour {
		t.Errorf("since with a device in h1 = %d (%s), want %d", r.Since, r.State, tH1+silentHour)
	}
}

func TestJudgeAddress(t *testing.T) {
	quiet := func(inbound string, port uint16, mod func(*silentResult)) silentResult {
		r := silentResult{silentServer: silentServer{NodeID: "nod_a", InboundID: inbound, Port: port}, State: silentSilent,
			Baseline: 10, Moved: 8, People: 4, Stayed: 0, Since: tH1, Variant: variantNothingArrives}
		if mod != nil {
			mod(&r)
		}
		return r
	}
	fine := silentResult{silentServer: silentServer{NodeID: "nod_a", InboundID: "inb_ok", Port: 443}, State: silentOK}
	fewDevices := silentResult{silentServer: silentServer{NodeID: "nod_a", InboundID: "inb_few", Port: 2053}, State: silentNotJudged, Reason: reasonFewDevices}
	cases := []struct {
		name  string
		rs    []silentResult
		ok    bool
		ports []uint16
	}{
		{"two ports silent", []silentResult{quiet("a", 8443, nil), quiet("b", 443, nil)}, true, []uint16{443, 8443}},
		{"three ports, one alive", []silentResult{quiet("a", 8443, nil), quiet("b", 443, nil), fine}, false, nil},
		{"one judged server is not an address", []silentResult{quiet("a", 8443, nil), fewDevices}, false, nil},
		{"two servers on one port", []silentResult{quiet("a", 8443, nil), quiet("b", 8443, nil)}, false, nil},
		{"servers that cannot be judged are left out", []silentResult{quiet("a", 8443, nil), quiet("b", 443, nil), fewDevices}, true, []uint16{443, 8443}},
		{"a server that is warming up is left out", []silentResult{quiet("a", 8443, nil), quiet("b", 443, nil),
			{silentServer: silentServer{InboundID: "c", Port: 2053}, State: silentNotJudged, Reason: reasonWarmingUp}}, true, []uint16{443, 8443}},
		{"the agent reconnected: nothing is known about the node", []silentResult{quiet("a", 8443, nil), quiet("b", 443, nil),
			{silentServer: silentServer{InboundID: "c", Port: 2053}, State: silentNotJudged, Reason: reasonReconnect}}, false, nil},
		{"old agent", []silentResult{quiet("a", 8443, nil), quiet("b", 443, nil),
			{silentServer: silentServer{InboundID: "c", Port: 2053}, State: silentNotJudged, Reason: reasonAgentOld}}, false, nil},
		{"a statistics gap", []silentResult{quiet("a", 8443, nil), quiet("b", 443, nil),
			{silentServer: silentServer{InboundID: "c", Port: 2053}, State: silentNotJudged, Reason: reasonStatsGap}}, false, nil},
		{"quiet because the node is quiet counts", []silentResult{
			quiet("a", 8443, func(r *silentResult) { r.State, r.Reason = silentSuspect, reasonNodeQuiet }),
			quiet("b", 443, func(r *silentResult) { r.State, r.Reason = silentSuspect, reasonNodeQuiet })}, true, []uint16{443, 8443}},
		{"people on IPv6 stay: the node as a whole keeps them", []silentResult{quiet("a", 8443, func(r *silentResult) { r.Stayed = 3 }),
			quiet("b", 443, func(r *silentResult) { r.Stayed = 3 })}, false, nil},
		{"the node keeps a quarter of what moved", []silentResult{quiet("a", 8443, func(r *silentResult) { r.Moved, r.Stayed = 4, 1 }),
			quiet("b", 443, func(r *silentResult) { r.Moved, r.Stayed = 4, 1 })}, true, []uint16{443, 8443}},
		{"the node keeps more than a quarter", []silentResult{quiet("a", 8443, func(r *silentResult) { r.Moved, r.Stayed = 4, 1 }),
			quiet("b", 443, func(r *silentResult) { r.Moved, r.Stayed = 3, 1 })}, false, nil},
		{"nothing on the node", nil, false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, ok := judgeAddress(tc.rs)
			if ok != tc.ok || !reflect.DeepEqual(r.Ports, tc.ports) {
				t.Fatalf("got %v ports %v, want %v ports %v", ok, r.Ports, tc.ok, tc.ports)
			}
			if ok && (r.State != silentSilent || r.InboundID != "" || r.NodeID != "nod_a") {
				t.Fatalf("address result = %+v", r)
			}
		})
	}
	r, _ := judgeAddress([]silentResult{quiet("a", 8443, nil), quiet("b", 443, nil)})
	if r.Moved != 16 || r.Baseline != 20 || r.People != 8 || r.Since != tH1 || r.Variant != variantNothingArrives {
		t.Errorf("address sums = %+v", r)
	}
	r, _ = judgeAddress([]silentResult{quiet("a", 8443, func(r *silentResult) { r.Since = tH2 }),
		quiet("b", 443, func(r *silentResult) { r.Variant = variantHandshakeFail })})
	if r.Since != tH2 || r.Variant != "" {
		t.Errorf("mixed servers: since %d variant %q, want the later since and no variant", r.Since, r.Variant)
	}
}

func TestApplyProfileRule(t *testing.T) {
	mk := func(node, profile, state, reason string) silentResult {
		return silentResult{silentServer: silentServer{NodeID: node, ProfileID: profile, InboundID: node + profile}, State: state, Reason: reason}
	}
	states := func(rs []silentResult) string {
		out := ""
		for _, r := range rs {
			out += r.State + "/" + r.Reason + " "
		}
		return out
	}
	t.Run("silent on every node where it was judged", func(t *testing.T) {
		rs := []silentResult{mk("n1", "p", silentSilent, ""), mk("n2", "p", silentSilent, ""), mk("n3", "p", silentNotJudged, reasonFewDevices)}
		applyProfileRule(rs)
		want := "suspect/profile_everywhere suspect/profile_everywhere not_judged/few_devices "
		if got := states(rs); got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	})
	t.Run("another node serves it", func(t *testing.T) {
		rs := []silentResult{mk("n1", "p", silentSilent, ""), mk("n2", "p", silentSilent, ""), mk("n3", "p", silentOK, "")}
		applyProfileRule(rs)
		if got := states(rs); got != "silent/ silent/ ok/ " {
			t.Fatalf("got %s", got)
		}
	})
	t.Run("one node is a port, not a group change", func(t *testing.T) {
		rs := []silentResult{mk("n1", "p", silentSilent, "")}
		applyProfileRule(rs)
		if got := states(rs); got != "silent/ " {
			t.Fatalf("got %s", got)
		}
	})
	t.Run("two nodes of two", func(t *testing.T) {
		rs := []silentResult{mk("n1", "p", silentSilent, ""), mk("n2", "p", silentSuspect, reasonNodeQuiet), mk("n1", "q", silentOK, "")}
		applyProfileRule(rs)
		if got := states(rs); got != "suspect/profile_everywhere suspect/profile_everywhere ok/ " {
			t.Fatalf("got %s", got)
		}
	})
	t.Run("a suspect port is not a silent one", func(t *testing.T) {
		rs := []silentResult{mk("n1", "p", silentSilent, ""), mk("n2", "p", silentSuspect, reasonPartial)}
		applyProfileRule(rs)
		if got := states(rs); got != "silent/ suspect/partial " {
			t.Fatalf("got %s", got)
		}
	})
}

func TestConfirmOf(t *testing.T) {
	const since = int64(100000)
	local := map[string]bool{"msk1": true, "spb1": true}
	ev := func(source, verdict, by string, at int64) store.SilentEvidence {
		return store.SilentEvidence{Source: source, Verdict: verdict, By: by, At: at, Count: 1}
	}
	cases := []struct {
		name string
		ev   []store.SilentEvidence
		want string
	}{
		{"nothing", nil, ""},
		{"newest says closed", []store.SilentEvidence{ev("tcp_check", "open", "msk1", since), ev("port_check", "closed", "spb1", since+60)}, "confirmed"},
		{"newest says open", []store.SilentEvidence{ev("tcp_check", "closed", "msk1", since), ev("own_probe", "open", "probe1", since+60)}, "refuted"},
		{"a sender outside the country is ignored", []store.SilentEvidence{ev("tcp_check", "closed", "msk1", since), ev("port_check", "open", "fra1", since+60)}, "confirmed"},
		{"a local path probe decides", []store.SilentEvidence{ev("path_probe", "closed", "msk1", since+60)}, "confirmed"},
		{"a country check can be the newest", []store.SilentEvidence{ev("tcp_check", "closed", "msk1", since+10), ev("country_check", "open", "", since+20)}, "refuted"},
		{"only a foreign sender", []store.SilentEvidence{ev("path_probe", "closed", "fra1", since+60)}, ""},
		{"own probes and country checks need no sender", []store.SilentEvidence{ev("own_probe", "closed", "probe1", since+10), ev("country_check", "open", "", since+5)}, "confirmed"},
		{"the panel's check and the app's reports never decide", []store.SilentEvidence{ev("panel_check", "closed", "", since+60), ev("client_report", "no_answer", "", since+60)}, ""},
		{"evidence from before the silence", []store.SilentEvidence{ev("tcp_check", "closed", "msk1", since-3600-1)}, ""},
		{"an hour before is still about it", []store.SilentEvidence{ev("tcp_check", "closed", "msk1", since-3600)}, "confirmed"},
		{"another verdict says nothing", []store.SilentEvidence{ev("tcp_check", "closed", "msk1", since), ev("tcp_check", "other", "msk1", since+60)}, "confirmed"},
		{"a tie is not a confirmation", []store.SilentEvidence{ev("tcp_check", "closed", "msk1", since+60), ev("own_probe", "open", "probe1", since+60)}, "refuted"},
		{"a tie the other way round", []store.SilentEvidence{ev("own_probe", "open", "probe1", since+60), ev("tcp_check", "closed", "msk1", since+60)}, "refuted"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := confirmOf(tc.ev, since, local); got != tc.want {
				t.Fatalf("confirmOf = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSilentWindow(t *testing.T) {
	h := int64(700 * silentHour)
	for _, tc := range []struct{ now, h2 int64 }{
		{h + 3600 + 600, h}, // the hour is closed ten minutes after it ends
		{h + 3600 + 600 - 1, h - 3600},
		{h + 7200 + 600 - 1, h},
		{h + 7200 + 600, h + 3600},
	} {
		if h1, h2 := silentWindow(tc.now); h2 != tc.h2 || h1 != tc.h2-3600 {
			t.Errorf("silentWindow(%d) = %d, %d; want h2 %d", tc.now, h1, h2, tc.h2)
		}
	}
}

// The index turns the store's rows into what the verdict needs: a relay key of the server and another node's server are "something
// else", the IPv6 key is the server itself (the store marks both direct), a server without a since is just changed.
func TestSilentIndexCase(t *testing.T) {
	d := func(node, inbound, dev, user string, direct bool, last int64, h1, h2 bool) store.SilentDevice {
		return store.SilentDevice{NodeID: node, InboundID: inbound, DeviceID: dev, UserID: user, Direct: direct, LastBefore: last, Hours: map[bool]int64{true: 7, false: 0}[last > 0], InH1: h1, InH2: h2}
	}
	in := store.SilentInput{
		Devices: []store.SilentDevice{
			d("nod_a", "inb_1", "dev1", "u1", true, tH1-silentHour, false, false),  // served here before, now by another node
			d("nod_b", "inb_9", "dev1", "u1", true, 0, true, true),                 //
			d("nod_a", "inb_1", "dev2", "u2", true, tH1-silentHour, false, false),  // before, now by a relay key on this very server
			d("nod_a", "inb_1", "dev2", "u2", false, 0, true, false),               //
			d("nod_a", "inb_1", "dev3", "u3", true, tH1-2*silentHour, false, true), // still here
			d("nod_a", "inb_2", "dev4", "u4", true, 0, true, true),                 // another server of the node serves someone
			d("nod_a", "inb_1", "dev6", "u6", true, tH1-silentHour, false, false),  // served here before; now by one server in h1 and another in h2
			d("nod_b", "inb_9", "dev6", "u6", true, 0, true, false),
			d("nod_a", "inb_2", "dev6", "u6", true, 0, false, true),
		},
		Tries:   []store.SilentTries{{NodeID: "nod_a", InboundID: "inb_1", Tries: 7, HsUnfinished: 4, Foreign: 2, Connects: 3}},
		Samples: []store.SilentSamples{{NodeID: "nod_a", H1: 50, H2: 40}},
		Since:   []store.SilentSince{{NodeID: "nod_a", InboundID: "inb_1", Since: 77}},
	}
	x := newSilentIndex(in, tH1, tH2)
	c := x.caseOf(silentServer{NodeID: "nod_a", InboundID: "inb_1", Protocol: "hysteria2"})
	want := []silentDev{
		{User: "u1", LastBefore: tH1 - silentHour, Hours: 7, Total: 7, ElseH1: true, ElseH2: true},
		{User: "u2", LastBefore: tH1 - silentHour, Hours: 7, Total: 7, ElseH1: true},
		{User: "u3", LastBefore: tH1 - 2*silentHour, Hours: 7, Total: 7, DirectH2: true},
		{User: "u6", LastBefore: tH1 - silentHour, Hours: 7, Total: 7, ElseH1: true, ElseH2: true},
	}
	if !reflect.DeepEqual(c.Devs, want) || !c.OthersServed || c.Tries != 7 || c.Unfinished != 2 || c.SamplesH1 != 50 || c.SamplesH2 != 40 || c.Since != 77 || c.H1 != tH1 || c.H2 != tH2 {
		t.Fatalf("case = %+v", c)
	}
	// the same counters on an AmneziaWG server: its devices' connects are attempts that arrived
	if c := x.caseOf(silentServer{NodeID: "nod_a", InboundID: "inb_1", Protocol: "awg"}); c.Tries != 10 {
		t.Errorf("awg tries = %d, want 10", c.Tries)
	}
	// the server nobody served: no devices, and the other server of the node does not make this one "others served"
	c = x.caseOf(silentServer{NodeID: "nod_b", InboundID: "inb_9"})
	if c.OthersServed || c.Since < tH2 {
		t.Fatalf("case for a server without a since = %+v", c)
	}
	if r := judgeSilent(c); r.State != silentNotJudged {
		t.Fatalf("a server without a since is judged: %+v", r)
	}
}

// A server whose attempts all finish was not cut: on dm, HY2 on 443 took 10 to 25 finished handshakes an hour from the one device
// that stayed while four others had moved, and the alert said "attempts arrive but the handshake does not finish".
func TestJudgeSilentFinishedAttemptsSayNothing(t *testing.T) {
	r := judgeSilent(caseWith(func(c *silentCase) { c.Tries, c.Unfinished = 40, 0 }, devs(6, 0, move)))
	if r.State != silentSilent || r.Variant != "" {
		t.Fatalf("finished attempts: %s variant %q, want silent with no variant", r.State, r.Variant)
	}
}

func TestUnfinishedOfEachEngine(t *testing.T) {
	for _, tc := range []struct {
		name, protocol string
		t              store.SilentTries
		want           int64
	}{
		{"hysteria2: all finished (dm)", "hysteria2", store.SilentTries{Tries: 17}, 0},
		{"hysteria2: timed out after the hello", "hysteria2", store.SilentTries{Tries: 17, HsUnfinished: 5}, 5},
		{"hysteria2: scanners with another name do not count", "hysteria2", store.SilentTries{Tries: 1, HsUnfinished: 4, Foreign: 3}, 1},
		{"hysteria2: more foreign than unfinished floors at 0", "hysteria2", store.SilentTries{HsUnfinished: 2, Foreign: 5}, 0},
		{"vless: what the engine saw cut, less scanners", "vless", store.SilentTries{Tries: 30, HsUnfinished: 4, Foreign: 1}, 3},
		{"awg kernel: stalled rounds", "awg", store.SilentTries{Tries: 6, Stalls: 6}, 6},
		{"awg userspace: unanswered and unconfirmed", "awg", store.SilentTries{Tries: 10, Initiations: 10, Responses: 8, Unmatched: 3}, 5},
		{"awg userspace: all answered and confirmed", "awg", store.SilentTries{Tries: 10, Initiations: 10, Responses: 10}, 0},
		{"another engine counts every attempt", "trusttunnel", store.SilentTries{Tries: 7}, 7},
	} {
		if got := unfinishedOf(tc.protocol, tc.t); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
}

// AmneziaWG on the kernel backend shows a device that got through only as a connect: that is an attempt that arrived.
func TestReachedOfCountsAWGConnects(t *testing.T) {
	if got := reachedOf("awg", store.SilentTries{Connects: 1}); got != 1 {
		t.Errorf("awg kernel connect: reached %d, want 1", got)
	}
	if got := reachedOf("hysteria2", store.SilentTries{Tries: 2, Connects: 5}); got != 2 {
		t.Errorf("hysteria2 connects are already hellos: reached %d, want 2", got)
	}
	r := judgeSilent(caseWith(func(c *silentCase) {
		c.silentServer.Protocol = "awg"
		c.Tries, c.Unfinished = reachedOf("awg", store.SilentTries{Connects: 1}), 0
	}, devs(6, 0, move)))
	if r.Variant != "" {
		t.Errorf("an awg server a device reached: variant %q, want none", r.Variant)
	}
}
