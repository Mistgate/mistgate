package health

import (
	"testing"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The filters of the baseline: a device is the server's own when the server has at least a third of its hours; one the server does
// not serve now is not news when it went back to where it was before, or has been on another server for a day.
func TestJudgeSilentShelterAndGone(t *testing.T) {
	member := func(total int64, mod func(*silentDev)) func(string) silentDev {
		return func(u string) silentDev {
			d := move(u)
			d.Total = total
			if mod != nil {
				mod(&d)
			}
			return d
		}
	}
	home := func(d *silentDev) { d.Home = true }
	gone := func(d *silentDev) { d.Gone = true }
	servedH2 := func(d *silentDev) { d.ElseH1, d.ElseH2, d.DirectH2 = false, false, true }
	servedH1 := func(d *silentDev) { d.ElseH1, d.ElseH2, d.DirectH1 = false, false, true }
	cases := []struct {
		name                         string
		devs                         []silentDev
		state, why                   string
		baseline, moved, stayed, nkn int
	}{
		{"a third of the hours is the server's own", devs(5, 0, member(9, nil)), silentSilent, "", 5, 5, 0, 5},
		{"less than a third is a shelter", append(devs(4, 0, member(9, nil)), member(10, nil)("late")), silentNotJudged, reasonFewDevices, 4, 0, 0, 5},
		{"home without service now is not news", append(devs(5, 0, member(9, nil)), member(9, home)("back")), silentSilent, "", 5, 5, 0, 6},
		{"gone without service now is not news", append(devs(5, 0, member(9, nil)), member(9, gone)("left")), silentSilent, "", 5, 5, 0, 6},
		{"home but served here in h2 stays", append(devs(4, 0, member(9, nil)), member(9, func(d *silentDev) { home(d); servedH2(d) })("here")), silentSilent, "", 5, 4, 1, 5},
		{"gone but served here in h1 stays", append(devs(4, 0, member(9, nil)), member(9, func(d *silentDev) { gone(d); servedH1(d) })("here")), silentSilent, "", 5, 4, 1, 5},
		{"few devices says how many were known", append(devs(4, 0, member(9, nil)), devs(3, 0, member(9, home))...), silentNotJudged, reasonFewDevices, 4, 0, 0, 7},
		{"ok says how many were known", devs(6, 0, idle), silentOK, "", 0, 0, 0, 6},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := judgeSilent(caseWith(nil, tc.devs))
			if r.State != tc.state || r.Reason != tc.why || r.Baseline != tc.baseline || r.Moved != tc.moved || r.Stayed != tc.stayed || r.Known != tc.nkn {
				t.Fatalf("got %s/%q baseline %d moved %d stayed %d known %d, want %s/%q baseline %d moved %d stayed %d known %d",
					r.State, r.Reason, r.Baseline, r.Moved, r.Stayed, r.Known, tc.state, tc.why, tc.baseline, tc.moved, tc.stayed, tc.nkn)
			}
		})
	}
}

// Empty is about the server, not the baseline: at most one device served in each hour, whoever they are, and the verdicts that carry
// no counts (ok, held, few devices) still say it.
func TestJudgeSilentEmpty(t *testing.T) {
	cases := []struct {
		name  string
		c     silentCase
		state string
		empty bool
	}{
		{"ok and empty", caseWith(nil, devs(6, 0, idle)), silentOK, true},
		{"ok with one device in each hour is still empty", caseWith(nil, devs(5, 0, idle), []silentDev{{User: "a", DirectH1: true}, {User: "b", DirectH2: true}}), silentOK, true},
		{"ok with two devices in h1 is not", caseWith(nil, devs(5, 0, idle), []silentDev{{User: "a", DirectH1: true}, {User: "b", DirectH1: true}}), silentOK, false},
		{"ok with two devices in h2 is not", caseWith(nil, devs(5, 0, idle), []silentDev{{User: "a", DirectH2: true}, {User: "b", DirectH2: true}}), silentOK, false},
		{"few devices and empty", caseWith(nil, devs(3, 0, move)), silentNotJudged, true},
		{"few devices and not empty", caseWith(nil, devs(3, 0, move), []silentDev{{User: "a", DirectH1: true}, {User: "b", DirectH1: true}}), silentNotJudged, false},
		{"held and empty", caseWith(func(c *silentCase) { c.Open = true }), silentSilent, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if r := judgeSilent(tc.c); r.State != tc.state || r.Empty != tc.empty {
				t.Fatalf("got %s empty %v, want %s empty %v", r.State, r.Empty, tc.state, tc.empty)
			}
		})
	}
}

// Total, Home and Gone come from the other rows of a device: a relay key of this very server is not another server, a server that
// does not serve the device now says nothing, and the borders are strict where they are.
func TestSilentIndexHomeGone(t *testing.T) {
	const last, first = tH1 - 10*3600, tH1 - 50*3600
	row := func(node, inbound string, direct bool, lastB, firstB, hours int64, served bool) store.SilentDevice {
		return store.SilentDevice{NodeID: node, InboundID: inbound, DeviceID: "dev", UserID: "u", Direct: direct, LastBefore: lastB, FirstBefore: firstB, Hours: hours, InH1: served}
	}
	here := row("nod_a", "inb_1", true, last, first, 7, false)
	cases := []struct {
		name       string
		other      []store.SilentDevice
		total      int64
		home, gone bool
	}{
		{"nothing else", nil, 7, false, false},
		{"served now by a server it used before this one", []store.SilentDevice{row("nod_b", "inb_9", true, last, first-3600, 5, true)}, 12, true, false},
		{"first used at the same hour is not home", []store.SilentDevice{row("nod_b", "inb_9", true, last, first, 5, true)}, 12, false, false},
		{"never used before is not home", []store.SilentDevice{row("nod_b", "inb_9", true, 0, 0, 0, true)}, 7, false, false},
		{"served now in h2 only counts too", []store.SilentDevice{{NodeID: "nod_b", InboundID: "inb_9", DeviceID: "dev", UserID: "u", Direct: true, LastBefore: last, FirstBefore: first - 3600, Hours: 5, InH2: true}}, 12, true, false},
		{"a server that does not serve it now says nothing", []store.SilentDevice{row("nod_b", "inb_9", true, last+86400, first-3600, 5, false)}, 12, false, false},
		{"the relay key of this server is not another server", []store.SilentDevice{row("nod_a", "inb_1", false, last, first-3600, 4, true)}, 11, false, false},
		{"another server of the same node counts", []store.SilentDevice{row("nod_a", "inb_2", true, last, first-3600, 5, true)}, 12, true, false},
		{"lives on another server a day longer: gone", []store.SilentDevice{row("nod_b", "inb_9", true, last+86400, first+3600, 5, true)}, 12, false, true},
		{"a second short of a day is not gone", []store.SilentDevice{row("nod_b", "inb_9", true, last+86399, first+3600, 5, true)}, 12, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := newSilentIndex(store.SilentInput{Devices: append([]store.SilentDevice{here}, tc.other...)}, tH1, tH2)
			c := x.caseOf(silentServer{NodeID: "nod_a", InboundID: "inb_1"})
			if len(c.Devs) != 1 || c.Devs[0].Total != tc.total || c.Devs[0].Home != tc.home || c.Devs[0].Gone != tc.gone {
				t.Fatalf("device = %+v, want total %d home %v gone %v", c.Devs, tc.total, tc.home, tc.gone)
			}
		})
	}
}

// The profile rule counts the servers a profile has judged, or had known enough devices on, and asks that every one of them is hit:
// quiet, empty or held.
func TestApplyProfileRuleHit(t *testing.T) {
	mk := func(node, state, reason string, mod func(*silentResult)) silentResult {
		r := silentResult{silentServer: silentServer{NodeID: node, ProfileID: "p", InboundID: node + "p"}, State: state, Reason: reason}
		if mod != nil {
			mod(&r)
		}
		return r
	}
	empty := func(r *silentResult) { r.Empty = true }
	known := func(n int, emptied bool) func(*silentResult) {
		return func(r *silentResult) { r.Known, r.Empty = n, emptied }
	}
	demoted := "suspect/profile_everywhere"
	cases := []struct {
		name       string
		rs         []silentResult
		first, two string // the states of the first two results
	}{
		{"a neighbour that is ok and empty", []silentResult{mk("n1", silentSilent, "", nil), mk("n2", silentSilent, "", nil), mk("n3", silentOK, "", empty)}, demoted, demoted},
		{"a neighbour that is ok and has people", []silentResult{mk("n1", silentSilent, "", nil), mk("n2", silentSilent, "", nil), mk("n3", silentOK, "", nil)}, "silent/", "silent/"},
		{"too few known devices on the neighbour: left out", []silentResult{mk("n1", silentSilent, "", nil), mk("n2", silentSilent, "", nil), mk("n3", silentNotJudged, reasonFewDevices, known(4, false))}, demoted, demoted},
		{"enough known devices on the neighbour: counted", []silentResult{mk("n1", silentSilent, "", nil), mk("n2", silentSilent, "", nil), mk("n3", silentNotJudged, reasonFewDevices, known(5, false))}, "silent/", "silent/"},
		{"enough known devices and empty", []silentResult{mk("n1", silentSilent, "", nil), mk("n2", silentSilent, "", nil), mk("n3", silentNotJudged, reasonFewDevices, known(5, true))}, demoted, demoted},
		{"a guard that failed is left out whatever it knew", []silentResult{mk("n1", silentSilent, "", nil), mk("n2", silentSilent, "", nil), mk("n3", silentNotJudged, reasonReconnect, known(9, false))}, demoted, demoted},
		{"a held finding is not demoted but is hit", []silentResult{mk("n1", silentSilent, reasonHeld, nil), mk("n2", silentSilent, "", nil)}, "silent/held", demoted},
		{"a held finding next to a server with people", []silentResult{mk("n1", silentSilent, reasonHeld, nil), mk("n2", silentSilent, "", nil), mk("n3", silentOK, "", nil)}, "silent/held", "silent/"},
		{"two servers of one node are one node", []silentResult{mk("n1", silentSilent, "", nil), {silentServer: silentServer{NodeID: "n1", ProfileID: "p", InboundID: "n1q"}, State: silentSilent}}, "silent/", "silent/"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			applyProfileRule(tc.rs)
			if got1, got2 := tc.rs[0].State+"/"+tc.rs[0].Reason, tc.rs[1].State+"/"+tc.rs[1].Reason; got1 != tc.first || got2 != tc.two {
				t.Fatalf("got %q %q, want %q %q", got1, got2, tc.first, tc.two)
			}
		})
	}
}
