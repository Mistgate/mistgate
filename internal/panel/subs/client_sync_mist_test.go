//go:build mistv1 && !js

package subs_test

import (
	"reflect"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/protocols/builtin"
)

func TestMistSyncOptInAndRelayVisibility(t *testing.T) {
	e := newSyncEnvWithRegistry(t, builtin.Registry(), nil)
	p := must(e.svc.CreateProfile(e.ctx, connect.NewRequest(&adminv1.CreateProfileRequest{
		Protocol: "mist", Name: "Mist", SettingsJson: `{"port":9443,"sni":"exit.example.org"}`,
	}))).Msg.Profile
	in := must(e.svc.CreateInbound(e.ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: p.Id, NodeId: "nod_1"}))).Msg.Inbound
	e.addRelay(in.Id, "FI", "tcp")
	g := must(e.svc.CreateGroup(e.ctx, connect.NewRequest(&adminv1.CreateGroupRequest{
		Name: "with Mist", ProfileIds: []string{e.profile, e.awg, p.Id},
	}))).Msg.Group
	e.group2 = g.Id
	_, token := e.person("alice", nil)
	count := func() int {
		return e.count(`SELECT count(*) FROM device_credential WHERE protocol='mist' AND revoked_at IS NULL`)
	}
	plain := fetch(e.h, "/"+token, happUA, "X-HWID", hwidB)
	if plain.Code != 200 || count() != 0 {
		t.Fatal("ordinary subscription must not provision Mist")
	}
	d := e.enrolDevice(token, hwidA)
	sync := func(caps string) []syncPath { return e.mustSync(d.Key, "X-Mistgate-Caps", caps).paths("mist") }
	if count() != 0 || len(sync("v=1; trusttunnel=1; mist=2")) != 0 || count() != 0 {
		t.Fatal("enrolment or sync without mist=1 provisioned Mist")
	}
	const caps = "v=1; mist=1"
	paths := sync(caps)
	if len(paths) != 2 || count() != 1 {
		t.Fatalf("got %d paths and %d credentials", len(paths), count())
	}
	const direct = "https://de1.example.com:9443/mist/v1"
	const relay = "https://fi1.example.com:8443/mist/v1"
	secret, _ := paths[0].Settings["credential"].(string)
	for _, p := range paths {
		want := []any{direct, relay}
		if p.Via == "relay" {
			want = []any{relay, direct}
		}
		if !reflect.DeepEqual(p.Settings["urls"], want) || p.Settings["server_name"] != "exit.example.org" ||
			len(secret) != 64 || p.Settings["credential"] != secret {
			t.Errorf("%s path has unexpected URLs, TLS name or credential", p.Via)
		}
	}
	must(e.svc.UpdateInbound(e.ctx, connect.NewRequest(&adminv1.UpdateInboundRequest{InboundId: in.Id, DirectInSubscriptions: new(false)})))
	paths = sync(caps)
	if len(paths) != 1 || paths[0].Via != "relay" || !reflect.DeepEqual(paths[0].Settings["urls"], []any{relay}) || count() != 1 {
		t.Fatal("hidden direct entry remains in a relay profile or the credential changed")
	}
	if len(sync("v=1")) != 0 {
		t.Fatal("existing credential bypassed capability gate")
	}
}
