package access

import (
	"encoding/json"
	"strings"
	"testing"

	"connectrpc.com/connect"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/protocols"
)

// The registry lists Mist as experimental, with no link app.
func TestMistExperimentalProfilePreview(t *testing.T) {
	e := newEnv(t)
	e.node("nod_de1", "de1", "de1.example.org", "active")
	for _, p := range must(e.s.ListProtocols(e.ctx, req(&adminv1.ListProtocolsRequest{}))).Msg.Protocols {
		if p.Id != protocols.MistID {
			continue
		}
		if !p.Experimental || len(p.Apps) != 0 {
			t.Fatal("Mist must be experimental and unavailable to link apps")
		}
		r := must(e.s.PreviewProfile(e.ctx, req(&adminv1.PreviewProfileRequest{Protocol: p.Id, NodeId: "nod_de1", SettingsJson: p.DefaultSettingsJson}))).Msg
		var path map[string]any
		if len(r.Errors) != 0 || json.Unmarshal([]byte(r.ClientPreview), &path) != nil || path["credential"] != protocols.MaskedSecret || path["server_name"] != "de1.example.org" {
			t.Fatalf("bad preview, errors %v", r.Errors)
		}
		return
	}
	t.Fatal("missing Mist protocol")
}

// A node whose agent is known not to list mist/1 is refused with agent_too_old (the wizard's check says so before the click); an agent that
// lists it, and one whose capabilities are not known yet, are not.
func TestMistInboundNeedsTheCapability(t *testing.T) {
	e := newEnv(t)
	e.sql(`INSERT INTO node (id, name, address, state, agent_caps, created_at) VALUES ('nod_old', 'old', 'old.example.org', 'active', 'links/3', 1)`)
	e.sql(`INSERT INTO node (id, name, address, state, agent_caps, created_at) VALUES ('nod_new', 'new', 'new.example.org', 'active', 'links/3 mist/1', 1)`)
	e.node("nod_unk", "unk", "unk.example.org", "active")
	defaults := ""
	for _, p := range must(e.s.ListProtocols(e.ctx, req(&adminv1.ListProtocolsRequest{}))).Msg.Protocols {
		if p.Id == protocols.MistID {
			defaults = p.DefaultSettingsJson
		}
	}
	check := func(node string) error {
		_, err := e.s.CreateInbound(e.ctx, req(&adminv1.CreateInboundRequest{Protocol: protocols.MistID, SettingsJson: defaults, NodeId: node, ValidateOnly: true}))
		return err
	}
	err := check("nod_old")
	wantCode(t, err, connect.CodeFailedPrecondition)
	if !strings.Contains(err.Error(), "agent_too_old") {
		t.Fatalf("want agent_too_old, got %v", err)
	}
	for _, id := range []string{"nod_new", "nod_unk"} {
		if err := check(id); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
}

// Only the Mistgate app takes Mist: a profile of it counts the people who have that app on, whatever link apps they have.
func TestMistProfileCountsItsPeople(t *testing.T) {
	e := newEnv(t)
	defaults := ""
	for _, p := range must(e.s.ListProtocols(e.ctx, req(&adminv1.ListProtocolsRequest{}))).Msg.Protocols {
		if p.Id == protocols.MistID {
			defaults = p.DefaultSettingsJson
		}
	}
	p := must(e.s.CreateProfile(e.ctx, req(&adminv1.CreateProfileRequest{Name: "mist", Protocol: protocols.MistID, SettingsJson: defaults}))).Msg.Profile
	g := e.group("mist", p.Id)
	e.user("alice", g, nil)
	e.user("bob", g, func(m *adminv1.CreateUserRequest) { m.Apps = &adminv1.AppToggles{Amnezia: true} })
	e.user("carol", g, func(m *adminv1.CreateUserRequest) { m.Apps = &adminv1.AppToggles{Happ: true, Mistgate: new(false)} })
	e.user("dave", e.group("other"), nil)
	if n := must(e.s.GetProfile(e.ctx, req(&adminv1.GetProfileRequest{ProfileId: p.Id}))).Msg.Profile.UserCount; n != 2 {
		t.Fatalf("%d people on the Mist profile, want alice and bob", n)
	}
	if ps := must(e.s.ListProfiles(e.ctx, req(&adminv1.ListProfilesRequest{}))).Msg.Profiles; len(ps) != 1 || ps[0].UserCount != 2 {
		t.Fatalf("the list says %v", ps)
	}
}
