package access

import (
	"fmt"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// A server that stopped while it ran is broken on the profile's page and in the list, as on the node's page, though its last apply
// went well; not before a minute, not once it runs again, and not from a node that is away.
func TestProfileShowsAServerThatStopped(t *testing.T) {
	e := newEnv(t)
	p := e.profile("hy", "")
	now := e.clock.Unix()
	ids := map[string]string{}
	for _, n := range []struct {
		name      string
		seen      int64
		since, up int64
	}{{"de1", now, now - 60, 0}, {"nl1", now, now - 59, 0}, {"fi1", now, now - 600, now - 5}, {"est1", now - 3600, now - 600, 0}, {"sg1", now, now - 600, 0}} {
		id := "nod_" + n.name
		e.node(id, n.name, n.name+".example.com", "active")
		in := e.inbound(p.Id, id).Id
		ids[n.name] = in
		e.sql(`UPDATE node SET last_seen_at = ? WHERE id = ?`, n.seen, id)
		e.sql(`INSERT INTO node_live (node_id, session, sample_at, live_json) VALUES (?, 1, ?, ?)`, id, now,
			fmt.Sprintf(`{"failing":[{"id":%q,"since":%d,"up":%d,"detail":"it stopped"}]}`, in, n.since, n.up))
	}
	e.sql(`UPDATE inbound SET state = 'active', updated_at = ?`, now-30)
	e.sql(`UPDATE inbound SET enabled = 0, state = 'disabled' WHERE id = ?`, ids["sg1"])

	page := e.getProfile(p.Id)
	if len(page.Inbounds) != 5 {
		t.Fatalf("%d servers", len(page.Inbounds))
	}
	for _, in := range page.Inbounds {
		want, why := adminv1.InboundState_INBOUND_STATE_ACTIVE, ""
		switch in.NodeName {
		case "de1":
			want, why = adminv1.InboundState_INBOUND_STATE_FAILED, "it stopped"
		case "sg1":
			want = adminv1.InboundState_INBOUND_STATE_DISABLED
		}
		if in.State != want || in.LastError != why {
			t.Errorf("%s: %v %q, want %v %q", in.NodeName, in.State, in.LastError, want, why)
		}
	}
	for where, s := range map[string]*adminv1.ProfileSummary{"page": page.Profile, "list": must(e.s.ListProfiles(e.ctx, req(&adminv1.ListProfilesRequest{}))).Msg.Profiles[0]} {
		if len(s.Warnings) != 1 || s.Warnings[0].Params["node"] != "de1" || s.Warnings[0].Params["error"] != "it stopped" {
			t.Errorf("%s: warnings %v", where, s.Warnings)
		}
	}

	de1 := func() *adminv1.Inbound {
		for _, in := range e.getProfile(p.Id).Inbounds {
			if in.NodeName == "de1" {
				return in
			}
		}
		return nil
	}
	// After an edit the old failure says nothing: not while the node applies it, though its statistics still come, nor once it has
	// applied it and they have not come yet. After that they count again.
	port := uint32(8443)
	must(e.s.UpdateInbound(e.ctx, req(&adminv1.UpdateInboundRequest{InboundId: ids["de1"], PortOverride: &port})))
	e.sql(`UPDATE node_live SET sample_at = ? WHERE node_id = 'nod_de1'`, now+5)
	if in := de1(); in.State != adminv1.InboundState_INBOUND_STATE_PENDING || in.LastError != "" {
		t.Errorf("being applied: %v %q", in.State, in.LastError)
	}
	e.sql(`UPDATE inbound SET state = 'active', updated_at = ? WHERE id = ?`, now+5, ids["de1"])
	if in := de1(); in.State != adminv1.InboundState_INBOUND_STATE_ACTIVE || in.LastError != "" {
		t.Errorf("just applied: %v %q", in.State, in.LastError)
	}
	e.sql(`UPDATE node_live SET sample_at = ? WHERE node_id = 'nod_de1'`, now+6)
	if in := de1(); in.State != adminv1.InboundState_INBOUND_STATE_FAILED || in.LastError != "it stopped" {
		t.Errorf("still down after the apply: %v %q", in.State, in.LastError)
	}

	// Asked for again with nothing changed, it answers with the failure: the wizard restarts the server by it. One that runs is active.
	for name, want := range map[string]adminv1.InboundState{"de1": adminv1.InboundState_INBOUND_STATE_FAILED, "fi1": adminv1.InboundState_INBOUND_STATE_ACTIVE} {
		on := true
		got := must(e.s.UpdateInbound(e.ctx, req(&adminv1.UpdateInboundRequest{InboundId: ids[name], Enabled: &on}))).Msg.Inbound
		if got.State != want {
			t.Errorf("%s, asked for again: %v, want %v", name, got.State, want)
		}
	}

	// What the node refused stays the reason.
	e.sql(`UPDATE inbound SET state = 'failed', last_error = 'refused' WHERE id = ?`, ids["de1"])
	if in := de1(); in.LastError != "refused" {
		t.Errorf("de1: %q", in.LastError)
	}
}
