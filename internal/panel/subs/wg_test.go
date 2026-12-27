package subs_test

import (
	"strings"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// wgRig is the rig with a plain WireGuard profile beside the others in the group of its people.
func wgRig(t *testing.T, m *m3rig) (profile string) {
	t.Helper()
	p := must(m.svc.CreateProfile(m.ctx, connect.NewRequest(&adminv1.CreateProfileRequest{Protocol: "awg", Name: "router-wg", SettingsJson: `{"version":"wg"}`}))).Msg.Profile
	must(m.svc.CreateInbound(m.ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: p.Id, NodeId: "nod_1"})))
	m.group2 = must(m.svc.CreateGroup(m.ctx, connect.NewRequest(&adminv1.CreateGroupRequest{Name: "g3", ProfileIds: []string{m.profile, m.awg, p.Id}}))).Msg.Group.Id
	return p.Id
}

func wgKey(m *m3rig, uid, profile string) string {
	return must(m.svc.CreateAwgDevice(m.ctx, connect.NewRequest(&adminv1.CreateAwgDeviceRequest{UserId: uid, ProfileId: profile, Platform: "linux", Label: "owners-router"}))).Msg.Device.Id
}

// wgOf is the list of the person's WireGuard keys in the page data, read past the page's cache; nil when the field is not there.
func wgOf(t *testing.T, m *m3rig, tok string) []any {
	t.Helper()
	h, _ := m.handler(nil)
	list, _ := dataOf(t, fetch(h, "/"+tok, chrome))["wireguard"].([]any)
	return list
}

// Plain WireGuard keys are made by the owner or a helper in the panel. The person sees their own on the page: the files, a new name,
// removal. They cannot make or replace one, and neither the link nor the page's other lists have them.
func TestWireGuardKeysOnThePage(t *testing.T) {
	m := newM3Rig(t)
	p := wgRig(t, m)
	h, _ := m.handler(nil)
	uid, tok := m.newUser("alice", nil)
	_, other := m.newUser("bob", nil)
	c := call{h, t, tok}

	if body := fetch(h, "/"+tok, chrome).Body.String(); strings.Contains(body, `"wireguard"`) || strings.Contains(body, p) || strings.Contains(body, "router-wg") {
		t.Error("the page of a person without a WireGuard key speaks of WireGuard")
	}
	if rec := c.post("/devices", `{"profile_id":"`+p+`","platform":"linux","label":"x"}`); rec.Code != 404 {
		t.Errorf("add on the WireGuard profile: %d %s", rec.Code, rec.Body.String())
	}

	dev := wgKey(m, uid, p)
	list := wgOf(t, m, tok)
	if len(list) != 1 {
		t.Fatalf("keys on the page = %v", list)
	}
	if k := list[0].(map[string]any); k["id"] != dev || k["label"] != "owners-router" || k["stale"] != false || k["online"] != false {
		t.Errorf("key = %v", k)
	}
	h, _ = m.handler(nil)
	c.h = h
	d := dataOf(t, fetch(h, "/"+tok, chrome))
	if len(d["devices"].([]any)) != 0 || len(d["amnezia"].(map[string]any)["devices"].([]any)) != 0 || len(d["amnezia"].(map[string]any)["profiles"].([]any)) != 1 {
		t.Errorf("the other lists have the key: %v, %v", d["devices"], d["amnezia"])
	}
	page := fetch(h, "/"+tok, chrome).Body.String()
	if strings.Contains(page, "PrivateKey") || strings.Contains(page, p) || strings.Contains(page, "router-wg") {
		t.Error("the page itself has the key or the profile")
	}
	// Not in what the apps fetch, and not on another person's page.
	for _, ua := range []string{happUA, mihomoUA} {
		if body := fetch(h, "/"+tok, ua).Body.String(); strings.Contains(body, "router-wg") || strings.Contains(body, "owners-router") || strings.Contains(body, dev) {
			t.Errorf("%s: the answer has the key", ua)
		}
	}
	if l := wgOf(t, m, other); l != nil {
		t.Errorf("the other person's page has %v", l)
	}

	// Another person's link finds nothing; the key cannot be replaced by its own person.
	for _, x := range []struct{ tok, path, body string }{
		{other, "/configs", ""}, {other, "/rotate", ""}, {other, "/revoke", ""}, {other, "/rename", `{"label":"y"}`}, {tok, "/rotate", ""},
	} {
		if rec := (call{h, t, x.tok}).post("/devices/"+dev+x.path, x.body); rec.Code != 404 || strings.Contains(rec.Body.String(), "PrivateKey") {
			t.Errorf("%s (own: %v): %d %s", x.path, x.tok == tok, rec.Code, rec.Body.String())
		}
	}

	rec := c.post("/devices/"+dev+"/configs", "")
	a := decodeAnswer(t, rec)
	if rec.Code != 200 || len(a.Configs) != 1 || !strings.Contains(a.Configs[0]["conf"].(string), "PrivateKey") || a.Configs[0]["vpn_key"] != "" || a.Configs[0]["qr"] == nil || !strings.HasSuffix(a.Configs[0]["filename"].(string), ".conf") {
		t.Fatalf("the file: %d %s", rec.Code, rec.Body.String())
	}
	if rec := c.post("/devices/"+dev+"/rename", `{"label":"home"}`); rec.Code != 200 || wgOf(t, m, tok)[0].(map[string]any)["label"] != "home" {
		t.Errorf("rename: %d %s", rec.Code, rec.Body.String())
	}
	if rec := c.post("/devices/"+dev+"/revoke", ""); rec.Code != 200 || wgOf(t, m, tok) != nil {
		t.Errorf("remove: %d %s", rec.Code, rec.Body.String())
	}
}

// A subscription that is not active keeps the key in the list and gives no file; the key can still be renamed and removed.
func TestWireGuardKeyOfAnInactiveSubscription(t *testing.T) {
	m := newM3Rig(t)
	p := wgRig(t, m)
	uid, tok := m.newUser("alice", nil)
	dev := wgKey(m, uid, p)
	if _, err := m.st.W.ExecContext(m.ctx, `UPDATE user SET disabled = 1 WHERE id = ?`, uid); err != nil {
		t.Fatal(err)
	}
	list := wgOf(t, m, tok)
	if len(list) != 1 || list[0].(map[string]any)["stale"] != false {
		t.Fatalf("keys = %v", list)
	}
	h, _ := m.handler(nil)
	c := call{h, t, tok}
	if rec := c.post("/devices/"+dev+"/configs", ""); rec.Code != 409 || decodeAnswer(t, rec).Error != "user_inactive" || strings.Contains(rec.Body.String(), "PrivateKey") {
		t.Errorf("the file: %d %s", rec.Code, rec.Body.String())
	}
	if rec := c.post("/devices/"+dev+"/rename", `{"label":"home"}`); rec.Code != 200 {
		t.Errorf("rename: %d %s", rec.Code, rec.Body.String())
	}
	if rec := c.post("/devices/"+dev+"/revoke", ""); rec.Code != 200 {
		t.Errorf("remove: %d %s", rec.Code, rec.Body.String())
	}
}

// A page locked by its password says nothing of the key, and no call gives the file.
func TestWireGuardKeyBehindThePagePassword(t *testing.T) {
	g := newGate(t, nil)
	p := wgRig(t, g.m3rig)
	uid, tok := g.newUser("alice", nil)
	dev := wgKey(g.m3rig, uid, p)
	if rec := g.page(tok); dataOf(t, rec)["locked"] != true || strings.Contains(rec.Body.String(), dev) || strings.Contains(rec.Body.String(), "owners-router") {
		t.Error("the locked page names the key")
	}
	c := call{g.h, t, tok}
	for _, x := range []struct{ path, body string }{{"/configs", ""}, {"/revoke", ""}, {"/rename", `{"label":"y"}`}} {
		if rec := c.post("/devices/"+dev+x.path, x.body); rec.Code != 401 || strings.Contains(rec.Body.String(), "PrivateKey") {
			t.Errorf("%s without the password: %d %s", x.path, rec.Code, rec.Body.String())
		}
	}
	cookie := ck(cookieOf(t, g.unlock(t, tok, g.password(uid))))
	if rec := c.post("/devices/"+dev+"/configs", "", "Cookie", cookie); rec.Code != 200 || !strings.Contains(rec.Body.String(), "PrivateKey") {
		t.Errorf("with the password: %d", rec.Code)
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
