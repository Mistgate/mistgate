package subs_test

import (
	"strings"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// Plain WireGuard keys are given by the owner or a helper in the panel: the page, its calls, the link and the Mistgate app neither show nor
// issue them.
func TestWireGuardIsNotOnThePage(t *testing.T) {
	m := newM3Rig(t)
	p := must(m.svc.CreateProfile(m.ctx, connect.NewRequest(&adminv1.CreateProfileRequest{Protocol: "awg", Name: "router-wg", SettingsJson: `{"version":"wg"}`}))).Msg.Profile
	must(m.svc.CreateInbound(m.ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: p.Id, NodeId: "nod_1"})))
	g := must(m.svc.CreateGroup(m.ctx, connect.NewRequest(&adminv1.CreateGroupRequest{Name: "g3", ProfileIds: []string{m.profile, m.awg, p.Id}}))).Msg.Group.Id
	m.group2 = g
	h, _ := m.handler(nil)
	uid, tok := m.newUser("alice", nil)
	c := call{h, t, tok}

	a := amneziaOf(t, h, tok)
	if len(a["profiles"].([]any)) != 1 || a["profiles"].([]any)[0].(map[string]any)["id"] != m.awg {
		t.Errorf("profiles on the page = %v", a["profiles"])
	}
	if rec := c.post("/devices", `{"profile_id":"`+p.Id+`","platform":"linux","label":"x"}`); rec.Code != 404 {
		t.Errorf("add on the WireGuard profile: %d %s", rec.Code, rec.Body.String())
	}

	// A key from the panel: neither listed nor reachable under the person's link.
	dev := must(m.svc.CreateAwgDevice(m.ctx, connect.NewRequest(&adminv1.CreateAwgDeviceRequest{UserId: uid, ProfileId: p.Id, Platform: "linux", Label: "owners-router"}))).Msg.Device
	h, _ = m.handler(nil) // the first one keeps the page it answered with for some seconds
	c.h = h
	if a := amneziaOf(t, h, tok); len(a["devices"].([]any)) != 0 {
		t.Errorf("devices on the page = %v", a["devices"])
	}
	for _, x := range []struct{ path, body string }{
		{"/configs", ""}, {"/rotate", ""}, {"/revoke", ""}, {"/rename", `{"label":"y"}`},
	} {
		if rec := c.post("/devices/"+dev.Id+x.path, x.body); rec.Code != 404 || strings.Contains(rec.Body.String(), "PrivateKey") {
			t.Errorf("%s of the WireGuard key: %d %s", x.path, rec.Code, rec.Body.String())
		}
	}
	for _, ua := range []string{chrome, happUA, mihomoUA} {
		body := fetch(h, "/"+tok, ua).Body.String()
		for _, secret := range []string{"router-wg", "owners-router", p.Id, dev.Id} {
			if strings.Contains(body, secret) {
				t.Errorf("%s: the answer names %q", ua, secret)
			}
		}
	}
}

// A full limit does not tell the person the name of the key the panel gave them.
func TestWireGuardKeyNameStaysOffTheLimitMessage(t *testing.T) {
	m := newM3Rig(t)
	p := must(m.svc.CreateProfile(m.ctx, connect.NewRequest(&adminv1.CreateProfileRequest{Protocol: "awg", Name: "router-wg", SettingsJson: `{"version":"wg"}`}))).Msg.Profile
	must(m.svc.CreateInbound(m.ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: p.Id, NodeId: "nod_1"})))
	m.group2 = must(m.svc.CreateGroup(m.ctx, connect.NewRequest(&adminv1.CreateGroupRequest{Name: "g3", ProfileIds: []string{m.profile, m.awg, p.Id}}))).Msg.Group.Id
	h, _ := m.handler(nil)
	uid, tok := m.newUser("alice", func(c *adminv1.CreateUserRequest) { c.DeviceLimit = 1 })
	must(m.svc.CreateAwgDevice(m.ctx, connect.NewRequest(&adminv1.CreateAwgDeviceRequest{UserId: uid, ProfileId: p.Id, Platform: "linux", Label: "owners-router"})))
	rec := call{h, t, tok}.post("/devices", m.addBody("third"))
	if rec.Code != 409 || decodeAnswer(t, rec).Error != "device_limit" || strings.Contains(rec.Body.String(), "owners-router") {
		t.Errorf("add over the limit: %d %s", rec.Code, rec.Body.String())
	}
}

// The Mistgate app gets no key of a WireGuard profile, even when it claims to speak it.
func TestSyncIssuesNoWireGuardKey(t *testing.T) {
	e := newSyncEnv(t, nil)
	p := must(e.svc.CreateProfile(e.ctx, connect.NewRequest(&adminv1.CreateProfileRequest{Protocol: "awg", Name: "router-wg", SettingsJson: `{"version":"wg"}`}))).Msg.Profile
	must(e.svc.CreateInbound(e.ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: p.Id, NodeId: "nod_1"})))
	e.group2 = must(e.svc.CreateGroup(e.ctx, connect.NewRequest(&adminv1.CreateGroupRequest{Name: "g3", ProfileIds: []string{e.profile, e.awg, p.Id}}))).Msg.Group.Id
	_, token := e.person("alice", nil)
	device := e.enrolDevice(token, hwidA)
	body := e.mustSync(device.Key, "X-Mistgate-Caps", strings.Replace(syncCaps, "awg=2.0,3.1", "awg=2.0,3.1,wg", 1))
	if paths := body.paths("awg"); len(paths) != 1 || paths[0].Settings["version"] != "3.1" {
		t.Errorf("AWG paths = %+v, want the 3.1 one alone", paths)
	}
	var n int
	if err := e.st.R.QueryRow(`SELECT count(*) FROM device_credential WHERE profile_id = ?`, p.Id).Scan(&n); err != nil || n != 0 {
		t.Errorf("keys of the WireGuard profile = %d, %v", n, err)
	}
}
