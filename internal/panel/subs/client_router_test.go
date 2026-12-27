package subs_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/routers"
	"github.com/mistgate/mistgate/internal/panel/securitylimit"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/routerlink"
)

const (
	routerHello = "/client/router/hello"
	routerPoll  = "/client/router/poll"
)

// routerEnv is a panel that talks to routers, and one router of alice's with its own key.
type routerEnv struct {
	*syncEnv
	pub ed25519.PublicKey // the panel's
	key ed25519.PrivateKey
	dev enrolled
	tok string
	now time.Time
}

func newRouterEnv(t *testing.T, more ...func(*subs.Config)) *routerEnv {
	t.Helper()
	seed := bytes.Repeat([]byte{5}, 32)
	e := &routerEnv{key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{6}, 32)), now: time.Now()}
	e.pub = ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	e.syncEnv = newSyncEnvWith(t, func(c *subs.Config, st *store.Store) {
		c.Router = routers.New(st, seed, routers.PaceVPS, func() time.Time { return e.now })
		for _, set := range more {
			set(c)
		}
	})
	_, e.tok = e.person("alice", nil)
	e.dev = e.enrolOK(e.tok, hwidB2)
	return e
}

func (e *routerEnv) send(path, key string, body []byte, hdr ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest("POST", path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Authorization", bearer(key))
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

var testNonce = routerlink.Text(bytes.Repeat([]byte{7}, 16))

func (e *routerEnv) helloBody(by ed25519.PrivateKey, device string) []byte {
	return must(routerlink.Seal(by, routerlink.LabelHello, map[string]any{"v": 1, "device_id": device, "key": routerlink.Text(by.Public().(ed25519.PublicKey)), "n": testNonce}))
}

func (e *routerEnv) pollBody(by ed25519.PrivateKey, last int64, mut func(map[string]any)) []byte {
	m := map[string]any{"v": 1, "device_id": e.dev.DeviceID, "panel_key": routerlink.Text(e.pub), "n": testNonce, "last": last, "level": "full", "remote_login": false}
	if mut != nil {
		mut(m)
	}
	return must(routerlink.Seal(by, routerlink.LabelPoll, m))
}

// opened checks the panel's signature and reads the answer.
func (e *routerEnv) opened(rec *httptest.ResponseRecorder, label string, v any) {
	e.t.Helper()
	body := rec.Body.Bytes()
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/octet-stream" || rec.Header().Get("Cache-Control") != "no-store, no-transform" {
		e.t.Fatalf("answer = %d %v %.200q", rec.Code, rec.Header(), body)
	}
	if !ed25519.Verify(e.pub, append([]byte(label+"\n"), body[64:]...), body[:64]) {
		e.t.Fatalf("the panel did not sign %.200q as %s", body[64:], label)
	}
	if err := json.Unmarshal(body[64:], v); err != nil {
		e.t.Fatal(err)
	}
}

func (e *routerEnv) poll(last int64, results ...routerlink.Result) routerlink.Answer {
	e.t.Helper()
	var a routerlink.Answer
	e.opened(e.send(routerPoll, e.dev.Key, e.pollBody(e.key, last, func(m map[string]any) {
		if len(results) > 0 {
			m["results"] = results
		}
	})), routerlink.LabelAnswer, &a)
	if a.V != 1 || a.N != testNonce || a.To != routerlink.Text(e.key.Public().(ed25519.PublicKey)) {
		e.t.Fatalf("not the answer to this poll: %+v", a)
	}
	return a
}

func (e *routerEnv) bind() {
	e.t.Helper()
	var a routerlink.HelloAnswer
	e.opened(e.send(routerHello, e.dev.Key, e.helloBody(e.key, e.dev.DeviceID)), routerlink.LabelHelloAnswer, &a)
	if a.PanelKey != routerlink.Text(e.pub) || a.N != testNonce || a.To != routerlink.Text(e.key.Public().(ed25519.PublicKey)) || a.EveryS != 5 {
		e.t.Fatalf("hello answer = %+v", a)
	}
}

// queue gives the router the command to take its subscription.
func (e *routerEnv) queue() string {
	e.t.Helper()
	id := store.NewID("rcm_")
	if err := e.st.AddRouterCommand(e.ctx, store.RouterCommand{ID: id, DeviceID: e.dev.DeviceID, Act: routerlink.ActSubsRefresh, Args: "{}", Actor: "adm_1"}, e.now); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *routerEnv) refused(what string, rec *httptest.ResponseRecorder, status int, code string) {
	e.t.Helper()
	var b struct{ Error string }
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || rec.Code != status || b.Error != code {
		e.t.Errorf("%s = %d %.200q, want %d %s", what, rec.Code, rec.Body.String(), status, code)
	}
}

// Only a client that says it is such a router hears of it: the answer of any other, and its ETag, stay as they were.
func TestSyncOffersTheRouterTalk(t *testing.T) {
	e := newRouterEnv(t)
	plain := e.request("GET", "/client/sync", e.dev.Key)
	if plain.Code != 200 || strings.Contains(plain.Body.String(), `"router"`) {
		t.Fatalf("an app was told of routers: %d %s", plain.Code, plain.Body.String())
	}
	if rec := e.request("GET", "/client/sync", e.dev.Key, "If-None-Match", plain.Header().Get("ETag")); rec.Code != 304 {
		t.Errorf("an app's own ETag = %d, want 304", rec.Code)
	}
	// A router that was an older version until now still holds the plain ETag: a 304 would hide the field from it.
	rec := e.request("GET", "/client/sync", e.dev.Key, "X-Mistgate-Caps", syncCaps+"; router=1", "If-None-Match", plain.Header().Get("ETag"))
	if rec.Code != 200 || !strings.HasSuffix(rec.Body.String(), `,"router":{"v":1}}`) {
		t.Errorf("a router was not told: %d %s", rec.Code, rec.Body.String())
	}
	old := newSyncEnv(t, nil) // a panel without it
	_, tok := old.person("alice", nil)
	dev := old.enrolOK(tok, hwidB2)
	if rec := old.request("GET", "/client/sync", dev.Key, "X-Mistgate-Caps", syncCaps+"; router=1"); rec.Code != 200 || strings.Contains(rec.Body.String(), `"router"`) {
		t.Errorf("a panel without it offers it: %s", rec.Body.String())
	}
	e.syncEnv = old
	if rec := e.send(routerPoll, dev.Key, nil); rec.Code == 200 || strings.Contains(rec.Body.String(), "error") {
		t.Errorf("a panel without it answers %d %s, want the decoy", rec.Code, rec.Body.String())
	}
}

func TestRouterTakesACommand(t *testing.T) {
	e := newRouterEnv(t)
	e.refused("a poll before hello", e.send(routerPoll, e.dev.Key, e.pollBody(e.key, 0, nil)), 409, "hello_needed")
	e.bind()
	e.bind() // the answer to the first was lost
	if a := e.poll(0); a.Cmd != nil || a.EveryS != 180 || !a.Watch || a.Ack != 0 {
		t.Fatalf("nothing to do: %+v", a)
	}
	id := e.queue()
	for range 2 { // the answer with the command was lost
		if a := e.poll(0); a.Cmd == nil || a.Cmd.Seq != 1 || a.Cmd.Act != "subs.refresh" || string(a.Cmd.Args) != "{}" || a.EveryS != 5 {
			t.Fatalf("the command: %+v", a)
		}
	}
	if a := e.poll(1, routerlink.Result{Seq: 1, Act: "subs.refresh", State: "started"}); a.Cmd != nil || a.Ack != 0 || a.EveryS != 5 {
		t.Fatalf("started: %+v", a)
	}
	for range 2 { // the answer with the ack was lost
		if a := e.poll(1, routerlink.Result{Seq: 1, Act: "subs.refresh", State: "done"}); a.Cmd != nil || a.Ack != 1 {
			t.Fatalf("done: %+v", a)
		}
	}
	// The router restarted before it wrote that the command ended: the first result stands, the second is only confirmed.
	if a := e.poll(1, routerlink.Result{Seq: 1, Act: "subs.refresh", State: "failed", Code: "interrupted"}); a.Ack != 1 {
		t.Fatalf("a second result: %+v", a)
	}
	list, err := e.st.RouterCommands(e.ctx, e.dev.DeviceID, 10, e.now)
	if err != nil || len(list) != 1 || list[0].ID != id || list[0].State != "done" || list[0].Actor != "adm_1" {
		t.Fatalf("commands = %+v, %v", list, err)
	}
	e.now = e.now.Add(3 * time.Minute)
	if a := e.poll(1, routerlink.Result{Seq: 1, Act: "subs.refresh", State: "waiting"}); a.EveryS != 30 {
		t.Errorf("while a person is asked: %+v", a)
	}
	if err := e.st.WatchRouter(e.ctx, e.dev.DeviceID, e.now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	state := e.send(routerPoll, e.dev.Key, e.pollBody(e.key, 1, func(m map[string]any) {
		m["state"] = map[string]any{"model": "BE3600", "home": "secret"}
	}))
	var a routerlink.Answer
	if e.opened(state, routerlink.LabelAnswer, &a); a.EveryS != 30 || !a.Watch {
		t.Errorf("while the page is open: %+v", a)
	}
	if r := must(e.st.Router(e.ctx, e.dev.DeviceID)); r.State != `{"model":"BE3600"}` {
		t.Errorf("state = %s", r.State)
	}
	e.now = e.now.Add(2 * time.Minute)
	if a := e.poll(1); a.EveryS != 180 || a.Watch {
		t.Errorf("nobody looks: %+v", a)
	}
}

// A router that holds the key of another panel may be the victim of whoever stands between: it gets no command.
func TestRouterThatTrustsAnotherPanelGetsNoCommand(t *testing.T) {
	e := newRouterEnv(t)
	e.bind()
	e.queue()
	var a routerlink.Answer
	e.opened(e.send(routerPoll, e.dev.Key, e.pollBody(e.key, 0, func(m map[string]any) { m["panel_key"] = "other" })), routerlink.LabelAnswer, &a)
	if a.Cmd != nil || a.EveryS != 600 {
		t.Errorf("answer = %+v", a)
	}
	if r := must(e.st.Router(e.ctx, e.dev.DeviceID)); r.Trusted {
		t.Error("the panel does not know it")
	}
	if a := e.poll(0); a.Cmd == nil {
		t.Error("the command is gone")
	}
}

func TestRouterRefusals(t *testing.T) {
	e := newRouterEnv(t)
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, 32))
	forged := must(routerlink.Seal(other, routerlink.LabelHello, map[string]any{"v": 1, "device_id": e.dev.DeviceID, "key": routerlink.Text(e.key.Public().(ed25519.PublicKey)), "n": testNonce}))
	e.refused("a hello signed by another", e.send(routerHello, e.dev.Key, forged), 403, "bad_signature")
	e.refused("a hello for another device", e.send(routerHello, e.dev.Key, e.helloBody(e.key, "dev_other")), 400, "bad_request")
	if n := e.count(`SELECT COUNT(*) FROM router`); n != 0 {
		t.Fatalf("%d routers bound by refused hellos", n)
	}
	e.bind()
	good := e.pollBody(e.key, 0, nil)
	e.refused("another router", e.send(routerHello, e.dev.Key, e.helloBody(other, e.dev.DeviceID)), 409, "key_bound")
	e.refused("a poll of another router", e.send(routerPoll, e.dev.Key, e.pollBody(other, 0, nil)), 403, "bad_signature")
	e.refused("a hello as a poll", e.send(routerPoll, e.dev.Key, e.helloBody(e.key, e.dev.DeviceID)), 403, "bad_signature")
	e.refused("a poll for another device", e.send(routerPoll, e.dev.Key, e.pollBody(e.key, 0, func(m map[string]any) { m["device_id"] = "dev_other" })), 400, "bad_request")
	e.refused("a level nobody knows", e.send(routerPoll, e.dev.Key, e.pollBody(e.key, 0, func(m map[string]any) { m["level"] = "root" })), 400, "bad_request")
	e.refused("a long poll", e.send(routerPoll, e.dev.Key, bytes.Repeat([]byte{1}, routerlink.MaxPoll+1)), 413, "too_large")
	e.refused("a long hello", e.send(routerHello, e.dev.Key, bytes.Repeat([]byte{1}, routerlink.MaxHello+1)), 413, "too_large")
	e.refused("JSON", e.send(routerPoll, e.dev.Key, good, "Content-Type", "application/json"), 415, "unsupported_media_type")
	e.refused("a browser page", e.send(routerPoll, e.dev.Key, good, "Origin", "https://example.net"), 403, "cross_origin")
	for what, rec := range map[string]*httptest.ResponseRecorder{
		"nobody's key": e.send(routerPoll, newKey(), good), "GET": e.request("GET", routerPoll, e.dev.Key)} {
		if rec.Code == 200 || strings.Contains(rec.Body.String(), "error") {
			t.Errorf("%s = %d %s, want the decoy", what, rec.Code, rec.Body.String())
		}
	}

	// Through a mirror the node would read the device key: the decoy, and nothing is written.
	before := must(e.st.Router(e.ctx, e.dev.DeviceID))
	e.now = e.now.Add(time.Minute)
	for _, route := range []string{routerHello, routerPoll} {
		req := httptest.NewRequest("POST", route, bytes.NewReader(good))
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Authorization", bearer(e.dev.Key))
		req = req.WithContext(auth.ContextWithMirrorClient(req.Context(), "nod_1", netip.MustParseAddr(enrolIP)))
		rec := httptest.NewRecorder()
		if e.h.ServeHTTP(rec, req); rec.Code == 200 || strings.Contains(rec.Body.String(), "error") {
			t.Errorf("%s through a mirror = %d %s, want the decoy", route, rec.Code, rec.Body.String())
		}
	}
	if after := must(e.st.Router(e.ctx, e.dev.DeviceID)); !after.SeenAt.Equal(before.SeenAt) {
		t.Error("a poll through a mirror was taken")
	}

	// The device gets a new key: the router has to come again, and then another router may.
	old := e.dev.Key
	e.dev = e.enrolWith(e.tok, hwidB2, newKey(), "Authorization", bearer(old))
	e.refused("a poll with the new device key", e.send(routerPoll, e.dev.Key, good), 409, "hello_needed")
	e.key = other
	e.bind()
	e.poll(0)

	e.exec(`UPDATE device SET revoked_at = 5 WHERE id = ?`, e.dev.DeviceID)
	e.refused("a removed device", e.send(routerPoll, e.dev.Key, good), 401, "device_removed")
}

// A router that polls all the time still gets its subscription.
func TestRouterPollsHaveTheirOwnBudget(t *testing.T) {
	e := newRouterEnv(t)
	for i := range 11 {
		rec := e.send(routerHello, e.dev.Key, nil)
		if want := 400; i < 10 && rec.Code != want || i == 10 && rec.Code != 429 {
			t.Fatalf("hello %d = %d", i, rec.Code)
		}
	}
	for i := range 1801 {
		rec := e.send(routerPoll, e.dev.Key, nil)
		if i < 1800 && rec.Code != 409 || i == 1800 && (rec.Code != 429 || rec.Header().Get("Retry-After") == "") {
			t.Fatalf("poll %d = %d", i, rec.Code)
		}
	}
	if rec := e.request("GET", "/client/sync", e.dev.Key); rec.Code != 200 {
		t.Errorf("sync = %d", rec.Code)
	}
}

// What the page of a router shows, from the poll to the admin's answer. The server is the id the router read in sync.
func TestRouterStateReachesTheAdmin(t *testing.T) {
	e := newRouterEnv(t)
	get := func() *adminv1.RouterStatus {
		t.Helper()
		return must(e.svc.GetRouter(e.ctx, connect.NewRequest(&adminv1.GetRouterRequest{DeviceId: e.dev.DeviceID}))).Msg.Router
	}
	if r := get(); r != nil {
		t.Fatalf("a device that never talked this way: %v", r)
	}
	e.now = e.clock
	e.bind()
	if r := get(); r == nil || r.Online || r.SeenUnix != 0 || r.State != nil || r.Level != "unset" || !r.Trusted {
		t.Fatalf("after hello: %v", r)
	}
	var sync struct{ Servers []struct{ ID string } }
	if err := json.Unmarshal(e.request("GET", "/client/sync", e.dev.Key).Body.Bytes(), &sync); err != nil || len(sync.Servers) == 0 {
		t.Fatalf("sync: %+v, %v", sync, err)
	}
	e.send(routerPoll, e.dev.Key, e.pollBody(e.key, 0, func(m map[string]any) {
		m["level"], m["remote_login"] = "consent", true
		m["state"] = map[string]any{"model": "KN-1012", "os": "KeeneticOS 5.1.8", "app": "0.3.1", "up_s": 3600, "cpu": 0, "mem_mb": 512, "mem_free_mb": 230,
			"vpn": "connected", "server_id": sync.Servers[0].ID, "protocol": "awg", "kill_switch": false, "net_closed": false, "via": "vpn", "refreshed_s": 0,
			"check": map[string]any{"ok": false, "code": "no_answer", "ago_s": 60}}
	}))
	at := e.now.Unix()
	r := get()
	want := &adminv1.RouterStatus{SeenUnix: at, Online: true, Trusted: true, Level: "consent", RemoteLogin: true, StateUnix: at,
		State: &adminv1.RouterState{Model: "KN-1012", Os: "KeeneticOS 5.1.8", App: "0.3.1", StartedUnix: at - 3600, Cpu: proto.Int32(0), MemMb: 512, MemFreeMb: 230,
			Vpn: "connected", NodeId: "nod_1", Protocol: "awg", KillSwitch: proto.Bool(false), NetClosed: proto.Bool(false), Via: "vpn", RefreshedUnix: at,
			Check: &adminv1.RouterCheck{Code: "no_answer", AtUnix: at - 60}}}
	if !proto.Equal(r, want) {
		t.Fatalf("router = %v\nwant     %v", r, want)
	}
	if a := e.poll(0); a.EveryS != 30 || !a.Watch {
		t.Errorf("somebody looks at the page: %+v", a)
	}

	// The device gets another key: what the router with the old one said is not its state any more.
	e.exec(`UPDATE device SET key_hash = zeroblob(32) WHERE id = ?`, e.dev.DeviceID)
	if r := get(); r != nil {
		t.Errorf("after a new key: %v", r)
	}
}

// A command from the admin's button to the router and back, and every reason to refuse one before it waits.
func TestRouterCommandFromTheAdmin(t *testing.T) {
	e := newRouterEnv(t)
	e.now = e.clock
	send := func(act string) (*adminv1.RouterCommand, error) {
		r, err := e.svc.SendRouterCommand(e.ctx, connect.NewRequest(&adminv1.SendRouterCommandRequest{DeviceId: e.dev.DeviceID, Act: act}))
		if err != nil {
			return nil, err
		}
		return r.Msg.Command, nil
	}
	refused := func(what, code string) {
		t.Helper()
		if _, err := send("subs.refresh"); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.HasSuffix(err.Error(), code) {
			t.Errorf("%s: %v, want %s", what, err, code)
		}
	}
	say := func(mut func(map[string]any)) {
		t.Helper()
		if rec := e.send(routerPoll, e.dev.Key, e.pollBody(e.key, 0, mut)); rec.Code != 200 {
			t.Fatalf("poll = %d %s", rec.Code, rec.Body.String())
		}
	}
	refused("before hello", "router_not_linked")
	e.bind()
	refused("no poll yet", "router_not_linked")
	say(func(m map[string]any) { m["level"] = "unset" })
	refused("nothing chosen on the router", "router_level")
	say(func(m map[string]any) { m["level"] = "subscription" })
	refused("subscription only", "router_level")
	say(func(m map[string]any) { m["panel_key"] = "other" })
	refused("another panel key", "router_untrusted")
	say(func(m map[string]any) { m["state"] = map[string]any{"acts": []string{"login.open"}} })
	refused("an old version", "router_unsupported")
	say(func(m map[string]any) {
		m["level"], m["state"] = "consent", map[string]any{"acts": []string{"login.open", "subs.refresh"}}
	})
	if _, err := send("router.reboot"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a command the panel does not give: %v", err)
	}
	if n := e.count(`SELECT COUNT(*) FROM router_command`); n != 0 {
		t.Fatalf("%d refused commands wait", n)
	}

	sent := time.Now().Unix() // the command is written by the machine's clock, not the test's
	first := must(send("subs.refresh"))
	if first.State != "queued" || first.CreatedUnix < sent || first.CreatedUnix > time.Now().Unix() || first.TakenUnix != 0 || first.ClosedUnix != 0 {
		t.Fatalf("command = %v", first)
	}
	refused("twice", "router_command_open")
	cancel := func(id string) error {
		_, err := e.svc.CancelRouterCommand(e.ctx, connect.NewRequest(&adminv1.CancelRouterCommandRequest{DeviceId: e.dev.DeviceID, CommandId: id}))
		return err
	}
	if err := cancel(first.Id); err != nil {
		t.Fatal(err)
	}
	second := must(send("subs.refresh"))
	if a := e.poll(0); a.Cmd == nil || a.Cmd.Seq != 1 {
		t.Fatalf("the router got %+v", a)
	}
	if err := cancel(second.Id); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.HasSuffix(err.Error(), "router_command_given") {
		t.Errorf("cancelling a given command: %v", err)
	}
	e.poll(1, routerlink.Result{Seq: 1, Act: "subs.refresh", State: "failed", Code: "panel_unreachable"})
	at := e.now.Unix()
	got := must(e.svc.GetRouter(e.ctx, connect.NewRequest(&adminv1.GetRouterRequest{DeviceId: e.dev.DeviceID}))).Msg.Commands
	byID := map[string]*adminv1.RouterCommand{}
	for _, c := range got {
		byID[c.Id] = c
	}
	if want := (&adminv1.RouterCommand{Id: second.Id, Act: "subs.refresh", State: "failed", Code: "panel_unreachable", CreatedUnix: second.CreatedUnix, TakenUnix: at, ClosedUnix: at}); len(got) != 2 ||
		!proto.Equal(byID[second.Id], want) || byID[first.Id].State != "cancelled" {
		t.Errorf("commands = %v", got)
	}
	if n := e.count(`SELECT COUNT(*) FROM audit WHERE action IN ('router_command_sent', 'router_command_cancelled')`); n != 3 {
		t.Errorf("%d audit rows, want 3", n)
	}
}

// The router forgets every result up to ack: a later command that ended first must not make it forget an earlier one.
func TestRouterAckStaysBelowAnOpenCommand(t *testing.T) {
	e := newRouterEnv(t)
	e.bind()
	done := routerlink.Result{Seq: 9, Act: "subs.refresh", State: "done"}
	if a := e.poll(9, routerlink.Result{Seq: 8, Act: "subs.refresh", State: "started"}, done); a.Ack != 0 {
		t.Errorf("8 is going on, ack = %d", a.Ack)
	}
	if a := e.poll(9, routerlink.Result{Seq: 8, Act: "subs.refresh", State: "done"}, done); a.Ack != 9 {
		t.Errorf("both ended, ack = %d", a.Ack)
	}
}

type deadLimiter struct{ securitylimit.Limiter }

func (l deadLimiter) Record(ctx context.Context, w securitylimit.Window, key string) (securitylimit.Decision, error) {
	if strings.HasPrefix(w.Name, "subscription-router-") {
		return securitylimit.Decision{}, errors.New("limiter is down")
	}
	return l.Limiter.Record(ctx, w, key)
}

// A limiter that does not answer costs a router a minute, not the hour an app waits.
func TestRouterComesBackSoonAfterABrokenLimiter(t *testing.T) {
	e := newRouterEnv(t, func(c *subs.Config) { c.Limiter = deadLimiter{securitylimit.NewMemory(time.Now, 100)} })
	for _, path := range []string{routerHello, routerPoll} {
		if rec := e.send(path, e.dev.Key, nil); rec.Code != 429 || rec.Header().Get("Retry-After") != "60" {
			t.Errorf("%s = %d, Retry-After %q", path, rec.Code, rec.Header().Get("Retry-After"))
		}
	}
}
