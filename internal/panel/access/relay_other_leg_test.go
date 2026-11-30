package access

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// What the panel shows of the probe of the leg over the family not in use (relay.proto Relay.other_leg, RelayCandidate.leg_v4/6):
// only while it is the answer for the target that family has now, and never an address.

const otherLegAddr = "2001:db8::5"

func TestRequestedRelayStagesNamesTheOtherLeg(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    *adminv1.CheckRelayRequest
		want []string
	}{
		{"nothing asked", &adminv1.CheckRelayRequest{}, nil},
		{"the other leg", &adminv1.CheckRelayRequest{OtherLeg: true}, []string{"leg", "path", "other_leg"}},
		{"reverse reach", &adminv1.CheckRelayRequest{ReverseReach: true}, []string{"leg", "path", "reverse_reach"}},
		{"everything", &adminv1.CheckRelayRequest{ReverseSpeed: true, OtherLeg: true}, []string{"leg", "path", "reverse_reach", "reverse_speed", "other_leg"}},
	} {
		if got := requestedRelayStages(tc.m); !slices.Equal(got, tc.want) {
			t.Errorf("%s: stages = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// storeOtherLeg writes a probe of IPv6 made for the exit's IPv6 entry and the server's port, the way the fleet does.
func storeOtherLeg(f *relayFix, r *adminv1.Relay, leg store.RelayStage) store.RelayOtherLeg {
	f.t.Helper()
	o := store.RelayOtherLeg{Family: "6", To: "[" + otherLegAddr + "]:443", Network: r.Network, Leg: leg, FailStreak: 3}
	if err := f.st.SetRelayOtherLeg(f.ctx, r.Id, o); err != nil {
		f.t.Fatal(err)
	}
	return o
}

func TestRelayMsgShowsTheOtherLegWhileItIsFreshAndNeverItsAddress(t *testing.T) {
	f, c, r := newCheckedFix(t)
	f.sql(`UPDATE node SET ipv6_entry = ? WHERE id = 'nod_de1'`, otherLegAddr)
	list := func() *adminv1.Relay {
		return must(f.s.ListRelays(f.ctx, req(&adminv1.ListRelaysRequest{}))).Msg.Relays[0]
	}
	if got := list(); got.OtherLeg != nil || got.OtherReverseReach != nil {
		t.Fatalf("a relay never probed shows %+v", got.OtherLeg)
	}

	storeOtherLeg(f, r, store.RelayStage{Status: "ok", Sender: "nod_fi1", Verdict: "ok", Sent: 150, Got: 150, At: f.clock.Unix(), Family: "6"})
	got := list()
	if got.OtherLeg == nil || got.OtherLeg.Status != "ok" || got.OtherLeg.Family != "6" || got.OtherLeg.SenderName != "fi1" || got.OtherLeg.Got != 150 || got.OtherReverseReach != nil {
		t.Fatalf("other leg = %+v", got.OtherLeg)
	}
	text := prototext.Format(got)
	if strings.Contains(text, "2001:db8") || strings.Contains(text, `to: "[`) {
		t.Errorf("the relay carries an address: %s", text)
	}
	// a check of the family in use, a monitor round and the gate leave the probe where it is
	must(f.s.CheckRelay(f.ctx, req(&adminv1.CheckRelayRequest{Id: r.Id})))
	if list().OtherLeg == nil {
		t.Error("a check of the family in use took the probe away")
	}
	if len(c.calls) == 0 || slices.Contains(c.calls[len(c.calls)-1], "other_leg") {
		t.Errorf("a plain check asked for the other leg: %v", c.calls)
	}

	// the exit's IPv6 address changed: the probe was made for another target and is gone
	f.sql(`UPDATE node SET ipv6_entry = '2001:db8::6' WHERE id = 'nod_de1'`)
	if got := list(); got.OtherLeg != nil {
		t.Errorf("a probe of an address the exit no longer has is shown: %+v", got.OtherLeg)
	}
	f.sql(`UPDATE node SET ipv6_entry = ? WHERE id = 'nod_de1'`, otherLegAddr)
	if list().OtherLeg == nil {
		t.Error("the probe did not come back with its target")
	}
	// the server's port moved: stale too
	f.sql(`UPDATE inbound SET public_port = 8443 WHERE id = ?`, f.server.Id)
	if got := list(); got.OtherLeg != nil {
		t.Errorf("a probe of another port is shown: %+v", got.OtherLeg)
	}
}

func TestCheckRelayRPCAsksForTheOtherLegStage(t *testing.T) {
	f, c, r := newCheckedFix(t)
	must(f.s.CheckRelay(f.ctx, req(&adminv1.CheckRelayRequest{Id: r.Id, OtherLeg: true})))
	if last := c.calls[len(c.calls)-1]; !slices.Equal(last, []string{"leg", "path", "other_leg"}) {
		t.Fatalf("stages asked for: %v", last)
	}
	rows := f.audited("relay.check")
	if len(rows) == 0 || !strings.Contains(rows[0].Params, `"other_leg":true`) {
		t.Fatalf("audit: %+v", rows)
	}
}

func TestListRelayCandidatesHintsTheLegOfEachFamily(t *testing.T) {
	f, c, r := newCheckedFix(t)
	other := f.inbound(f.vlessProfile("reality").Id, "nod_de1") // a second server of the same exit, no relay
	hints := func() map[string]*adminv1.RelayCandidate {
		out := map[string]*adminv1.RelayCandidate{}
		for _, cand := range must(f.s.ListRelayCandidates(f.ctx, req(&adminv1.ListRelayCandidatesRequest{ViaNodeId: "nod_fi1"}))).Msg.Candidates {
			out[cand.InboundId] = cand
		}
		return out
	}

	// the exit has no IPv6 address: IPv6 says so without any probe, IPv4 knows nothing yet
	got := hints()[f.server.Id]
	if got.LegV4 != nil || got.LegV6 == nil || got.LegV6.Verdict != "no_address" {
		t.Fatalf("before any check: v4 %+v v6 %+v", got.LegV4, got.LegV6)
	}

	// IPv4 (in use) is dead, IPv6 passes
	f.sql(`UPDATE node SET ipv6_entry = ? WHERE id = 'nod_de1'`, otherLegAddr)
	c.leg = store.RelayStage{Status: "fail", Code: "timeout", Sender: "nod_fi1", Verdict: "timeout"}
	must(f.s.CheckRelay(f.ctx, req(&adminv1.CheckRelayRequest{Id: r.Id})))
	storeOtherLeg(f, r, store.RelayStage{Status: "ok", Sender: "nod_fi1", Verdict: "ok", At: f.clock.Unix(), Family: "6"})
	got = hints()[f.server.Id]
	if got.LegV4 == nil || got.LegV4.Verdict != "blocked" || got.LegV4.Source != "relay_check" || got.LegV4.AtUnix != f.clock.Unix() ||
		got.LegV6 == nil || got.LegV6.Verdict != "reach" || got.LegV6.Source != "relay_check" {
		t.Fatalf("v4 %+v v6 %+v", got.LegV4, got.LegV6)
	}
	if text := prototext.Format(got); strings.Contains(text, "2001:db8") {
		t.Errorf("the candidate carries an address: %s", text)
	}
	// a server this entry does not relay has no leg to speak of
	if o := hints()[other.Id]; o.LegV4 != nil || o.LegV6 != nil {
		t.Errorf("a server with no relay shows v4 %+v v6 %+v", o.LegV4, o.LegV6)
	}

	// lossy is partial; a finding that is not about the leg (a busy node) is not shown
	storeOtherLeg(f, r, store.RelayStage{Status: "fail", Code: "lossy", Sender: "nod_fi1", At: f.clock.Unix(), Family: "6"})
	if v6 := hints()[f.server.Id].LegV6; v6 == nil || v6.Verdict != "partial" {
		t.Errorf("a lossy IPv6 leg: %+v", v6)
	}
	storeOtherLeg(f, r, store.RelayStage{Status: "fail", Code: "busy", At: f.clock.Unix(), Family: "6"})
	if v6 := hints()[f.server.Id].LegV6; v6 != nil {
		t.Errorf("a busy node says something about the IPv6 leg: %+v", v6)
	}
}
