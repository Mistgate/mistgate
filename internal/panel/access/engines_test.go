package access

import (
	"slices"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

func (e *env) nodeSays(id, engines string) {
	e.t.Helper()
	e.sql(`INSERT INTO node_facts (node_id, hostname, os, kernel, arch, cpu_count, ram_total_bytes, disk_total_bytes, virt, has_ipv6, engines_json, updated_at)
		VALUES (?, '', '', '', '', 0, 0, 0, '', 0, ?, 1)`, id, engines)
}

func (e *env) getProfile(id string) *adminv1.GetProfileResponse {
	e.t.Helper()
	return must(e.s.GetProfile(e.ctx, req(&adminv1.GetProfileRequest{ProfileId: id}))).Msg
}

// While nodes are being updated a profile runs on two versions: the list and the page say which nodes are on which, the newest
// first, and a node that has said nothing is not counted in either.
func TestProfileSaysWhichVersionsItsNodesRun(t *testing.T) {
	e := newEnv(t)
	p := e.profile("hy", "")
	for _, n := range []struct{ id, engines string }{
		{"nod_fi1", `[{"protocol":"vless","version":"xray-core v26.11.9"},{"protocol":"hysteria2","version":"hysteria core v2.9.0"}]`},
		{"nod_de1", `[{"protocol":"hysteria2","version":"hysteria core v2.14.1"}]`},
		{"nod_nl1", `[{"protocol":"hysteria2","version":"hysteria core v2.14.1"}]`},
		{"nod_sg1", ""},
	} {
		e.node(n.id, n.id[4:], n.id[4:]+".example.com", "active")
		if n.engines != "" {
			e.nodeSays(n.id, n.engines)
		}
		e.inbound(p.Id, n.id)
	}

	check := func(where string, got []*adminv1.ProfileEngine) {
		t.Helper()
		if len(got) != 2 || got[0].Version != "2.14.1" || got[1].Version != "2.9.0" {
			t.Fatalf("%s: versions = %v", where, got)
		}
		newest := slices.Sorted(slices.Values(got[0].NodeIds))
		if !slices.Equal(newest, []string{"nod_de1", "nod_nl1"}) || !slices.Equal(got[1].NodeIds, []string{"nod_fi1"}) {
			t.Errorf("%s: nodes = %v", where, got)
		}
	}
	check("list", must(e.s.ListProfiles(e.ctx, req(&adminv1.ListProfilesRequest{}))).Msg.Profiles[0].Engines)
	page := e.getProfile(p.Id)
	check("page", page.Profile.Engines)
	want := map[string]string{"nod_fi1": "2.9.0", "nod_de1": "2.14.1", "nod_nl1": "2.14.1", "nod_sg1": ""}
	for _, in := range page.Inbounds {
		if in.Engine.GetVersion() != want[in.NodeId] {
			t.Errorf("%s runs %q, want %q", in.NodeName, in.Engine.GetVersion(), want[in.NodeId])
		}
		delete(want, in.NodeId)
	}
	if len(want) != 0 {
		t.Errorf("no server on %v", want)
	}
}

// AmneziaWG runs in the kernel on one node and in the agent on another. That is said of each server, from its own report, and is
// not a difference of versions of the profile.
func TestAWGServerSaysWhatItRunsOn(t *testing.T) {
	f := newAWGFixture(t)
	e := f.e
	e.node("nod_nl1", "nl1", "nl1.example.com", "active")
	kernel := e.inbound(f.profile, "nod_nl1").Id
	for id, health := range map[string]string{
		f.inbound: `{"backend":"userspace","backendVersion":"amneziawg-go v3.1.20261116","ifaceUp":true}`,
		kernel:    `{"backend":"kernel","backendVersion":"amneziawg kernel module, genl v3, maxattr 34","ifaceUp":true}`,
	} {
		e.sql(`UPDATE inbound SET awg_health_json = ?, awg_health_at = ? WHERE id = ?`, health, e.clock.Unix(), id)
	}
	// what the Hello said before the first server started is not an answer
	e.nodeSays("nod_nl1", `[{"protocol":"awg","version":"amneziawg-go v3.1.20260101"}]`)

	page := e.getProfile(f.profile)
	if len(page.Profile.Engines) != 0 {
		t.Errorf("the profile lists engine versions: %v", page.Profile.Engines)
	}
	for _, in := range page.Inbounds {
		if in.Id == kernel && (!in.Engine.GetKernel() || in.Engine.GetVersion() != "") {
			t.Errorf("the kernel server says %v", in.Engine)
		}
		if in.Id == f.inbound && (in.Engine.GetKernel() || in.Engine.GetVersion() != "3.1.20261116") {
			t.Errorf("the amneziawg-go server says %v", in.Engine)
		}
	}
}

// The wizard shows the version a new node gets, and shows none where there is no number to show.
func TestProtocolsSayWhatTheReleaseShips(t *testing.T) {
	e := newEnv(t)
	for _, p := range must(e.s.ListProtocols(e.ctx, req(&adminv1.ListProtocolsRequest{}))).Msg.Protocols {
		has := p.Engine.GetVersion() != ""
		if want := slices.Contains([]string{"hysteria2", "vless", "mist"}, p.Id); has != want {
			t.Errorf("%s: engine = %v", p.Id, p.Engine)
		}
	}
}
