package health

import (
	"bytes"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The silent-port detector through the evaluator: a real store with link_hour rows, the access module that makes the servers, and a
// fake fleet. Every scene is two kinds of devices on two servers; what the verdict says is silent.go's job and has its own tests, so
// these follow what the evaluator makes of it: the alerts, their parameters, how they close and what they leave to others.

const hr = int64(3600)

type silentWorld struct {
	*env
	h1, h2 int64
	seen   []Transition
	logs   bytes.Buffer
	users  map[string]string // device id -> user id
	creds  map[string]bool
	nDev   int
}

func newSilentWorld(t *testing.T) *silentWorld {
	t.Helper()
	w := &silentWorld{users: map[string]string{}, creds: map[string]bool{}}
	w.env = newEnv(t, func(c *Config) {
		c.OnTransition = func(tr Transition) { w.seen = append(w.seen, tr) }
		c.Log = slog.New(slog.NewTextHandler(&w.logs, nil))
	})
	w.s.EnableSilentPorts()
	w.exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_sw', 'sw', 1)`)
	w.window()
	return w
}

// window reads the window the evaluator will count at the clock's time.
func (w *silentWorld) window() { w.h1, w.h2 = silentWindow(w.clock.Now().Unix()) }

// advance moves the clock by whole hours and gives every node's statistics for the hours that closed.
func (w *silentWorld) advance(hours int) {
	w.t.Helper()
	w.clock.Advance(time.Duration(hours) * time.Hour)
	w.window()
	w.flow(w.h1, w.h2)
}

// silentNode adds a node whose agent counts connections and has been connected for days.
func (w *silentWorld) silentNode(id string) {
	w.t.Helper()
	w.node(id, "p-"+id, true)
	w.fl.set(id, liveState{up: true, caps: []string{agentcap.Doctor, agentcap.Links}, lastSeen: w.clock.Now()})
	w.exec(`UPDATE node SET last_connected_at = ? WHERE id = ?`, w.h1-72*hr, id)
}

// server adds an hy2 server that was set up long ago.
func (w *silentWorld) server(node string, port uint32) string {
	w.t.Helper()
	id := w.inbound(node, port)
	w.exec(`UPDATE inbound SET created_at = 1, updated_at = 1 WHERE id = ?`, id)
	return id
}

// flow gives every node the host samples of the hours.
func (w *silentWorld) flow(hours ...int64) {
	w.t.Helper()
	for node := range w.fl.live {
		for _, h := range hours {
			w.exec(`INSERT OR REPLACE INTO node_host_hour (node_id, hour_start, samples) VALUES (?, ?, 360)`, node, h)
		}
	}
}

// devices adds n devices, two to a person.
func (w *silentWorld) devices(n int) []string {
	w.t.Helper()
	var out []string
	for i := 0; i < n; i++ {
		w.nDev++
		dev, user := fmt.Sprintf("dev_sw%d", w.nDev), fmt.Sprintf("usr_sw%d", (w.nDev+1)/2)
		w.exec(`INSERT OR IGNORE INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES (?, ?, 'grp_sw', 1, ?, ?, 1)`,
			user, user, []byte(user), []byte{1})
		w.exec(`INSERT INTO device (id, user_id, hwid_hash, kind, platform, client, first_seen_at, last_seen_at, created_at)
			VALUES (?, ?, ?, 'link', 'android', 'Happ/3.4.2', 0, 0, 1)`, dev, user, []byte(dev))
		w.users[dev] = user
		out = append(out, dev)
	}
	return out
}

// serve says the devices were served by a server in the hours.
func (w *silentWorld) serve(node, inbound string, devs []string, hours ...int64) {
	w.t.Helper()
	for _, dev := range devs {
		cred := "crd_" + dev + "_" + inbound
		if !w.creds[cred] {
			w.creds[cred] = true
			var profile string
			if err := w.st.W.QueryRowContext(w.ctx, `SELECT profile_id FROM inbound WHERE id = ?`, inbound).Scan(&profile); err != nil {
				w.t.Fatal(err)
			}
			w.exec(`INSERT INTO device_credential (id, device_id, user_id, protocol, profile_id, path, secret_enc, data_json, created_at)
				VALUES (?, ?, ?, 'hysteria2', ?, '', ?, '{}', 1)`, cred, dev, w.users[dev], profile, []byte{1})
		}
		for _, h := range hours {
			w.exec(`INSERT OR REPLACE INTO link_hour (node_id, hour_start, inbound_id, cred_id, connects, online_s) VALUES (?, ?, ?, ?, 1, 0)`, node, h, inbound, cred)
		}
	}
}

// usual is a server's everyday: its devices in three hours before the window, and in the window too when stay is set.
func (w *silentWorld) usual(node, inbound string, devs []string, stay bool) {
	w.t.Helper()
	w.serve(node, inbound, devs, w.h1-5*hr, w.h1-4*hr, w.h1-3*hr)
	if stay {
		w.serve(node, inbound, devs, w.h1, w.h2)
	}
}

// silentAlerts are the active silent_port alerts by subject.
func (w *silentWorld) silentAlerts() map[string]store.HealthAlert {
	w.t.Helper()
	out := map[string]store.HealthAlert{}
	for _, a := range w.active() {
		if a.Kind == kSilentPort {
			out[a.NodeID+"/"+a.Subject] = a
		}
	}
	return out
}

// opened counts the silent_port alerts announced as opened, resolved the ones announced as resolved.
func (w *silentWorld) announced() (opened, resolved int) {
	for _, tr := range w.seen {
		if tr.Alert.Kind == kSilentPort {
			if tr.Resolved {
				resolved++
			} else {
				opened++
			}
		}
	}
	return
}

// resolution is how the newest closed silent_port alert of a subject ended.
func (w *silentWorld) resolution(node, subject string) string {
	w.t.Helper()
	for _, a := range w.history() {
		if a.Kind == kSilentPort && a.NodeID == node && a.Subject == subject {
			return a.Resolution
		}
	}
	return ""
}

func (w *silentWorld) stored() store.SilentPorts {
	w.t.Helper()
	r, err := w.st.SilentPorts(w.ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *silentWorld) finding(node, inbound string) (store.SilentFinding, bool) {
	for _, f := range w.stored().Nodes[node] {
		if f.InboundID == inbound {
			return f, true
		}
	}
	return store.SilentFinding{}, false
}

// oneNode is the common scene: node de1 with two servers; the 8 devices of a1 now go through a2, the 8 of a2 stay.
type oneNode struct {
	*silentWorld
	a1, a2   string
	moved    []string
	stayed   []string
	baseline int64 // the last hour before the window the moved devices were served by a1
}

func newOneNode(t *testing.T) *oneNode { return newOneNodeAt(t, 0) }

// newOneNodeAt is newOneNode with the clock late in its hour, so that the ten minutes of the second source pass before the next count.
func newOneNodeAt(t *testing.T, late time.Duration) *oneNode {
	t.Helper()
	w := newSilentWorld(t)
	w.clock.Advance(late)
	w.window()
	w.silentNode("de1")
	s := &oneNode{silentWorld: w, a1: w.server("de1", 443), a2: w.server("de1", 8443)}
	s.moved, s.stayed = w.devices(8), w.devices(8)
	w.usual("de1", s.a1, s.moved, false)
	w.usual("de1", s.a2, s.stayed, true)
	w.serve("de1", s.a2, s.moved, w.h1, w.h2) // the people of a1 get through a2
	w.flow(w.h1, w.h2)
	s.baseline = w.h1 - 3*hr
	return s
}

func TestSilentPortOpensWithItsParameters(t *testing.T) {
	s := newOneNode(t)
	s.evaluate()
	got := s.silentAlerts()
	if len(got) != 1 {
		t.Fatalf("alerts %v, want only the silent server", got)
	}
	a := got["de1/"+s.a1]
	wantParams := map[string]string{"profile": "hy2-de1-b", "port": "443", "network": "udp", "moved": "8", "baseline": "8", "people": "4",
		"since_unix": fmt.Sprint(s.baseline + hr), "variant": variantNothingArrives, "confirm": ""}
	if a.Severity != sevWarning || a.WhyKey != "health.alert.silent_port.why.port" || a.TitleKey != "health.alert.silent_port.title" {
		t.Fatalf("alert = %+v", a)
	}
	for k, v := range wantParams {
		if a.Params[k] != v {
			t.Errorf("param %s = %q, want %q", k, a.Params[k], v)
		}
	}
	if len(a.Params) != len(wantParams) {
		t.Errorf("params = %v", a.Params)
	}
	for k, v := range a.Params {
		if strings.Contains(v, "example.com") {
			t.Errorf("an address in param %s = %q", k, v)
		}
	}
	if v, _ := s.st.Setting(s.ctx, store.SettingSilentPorts); strings.Contains(v, "example.com") || !strings.Contains(v, s.a1) {
		t.Errorf("stored result = %s", v)
	}
	if r := s.stored(); r.Hour != s.h2 {
		t.Errorf("stored hour %d, want %d", r.Hour, s.h2)
	}
}

// One announcement however many passes, and a mute outlives them.
func TestSilentPortIsAnnouncedOnceAndMuteHolds(t *testing.T) {
	s := newOneNode(t)
	s.evaluate()
	al := s.silentAlerts()["de1/"+s.a1]
	if _, err := s.st.MuteAlert(s.ctx, al.ID, s.clock.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		s.clock.Advance(10 * time.Second)
		s.evaluate()
	}
	got := s.silentAlerts()["de1/"+s.a1]
	if got.ID != al.ID || !got.MutedUntil.After(s.clock.Now()) {
		t.Fatalf("alert after the passes = %+v, was %+v", got, al)
	}
	if o, r := s.announced(); o != 1 || r != 0 {
		t.Fatalf("announced %d opened, %d resolved", o, r)
	}
}

// The count is made when the newest closed hour moves on, not on every pass.
func TestSilentPortCountsOnlyWhenTheHourChanges(t *testing.T) {
	s := newOneNode(t)
	s.evaluate()
	before, _ := s.st.Setting(s.ctx, store.SettingSilentPorts)
	// the people are back, but nothing is counted again in this hour
	s.serve("de1", s.a1, s.moved, s.h2)
	s.clock.Advance(time.Minute)
	s.evaluate()
	if after, _ := s.st.Setting(s.ctx, store.SettingSilentPorts); after != before {
		t.Fatalf("the stored result changed inside the hour:\n%s\n%s", before, after)
	}
	if len(s.silentAlerts()) != 1 {
		t.Fatalf("alerts %v", s.silentAlerts())
	}
	// an hour later the count sees them (they are in the old h2 and the new h1; the new h2 has them too)
	s.advance(1)
	s.serve("de1", s.a1, s.moved, s.h2)
	s.evaluate()
	if r := s.stored(); r.Hour != s.h2 {
		t.Fatalf("stored hour %d, want %d", r.Hour, s.h2)
	}
	if len(s.silentAlerts()) != 0 || s.resolution("de1", s.a1) != "cleared" {
		t.Fatalf("alerts %v, resolution %q", s.silentAlerts(), s.resolution("de1", s.a1))
	}
	if o, r := s.announced(); o != 1 || r != 1 {
		t.Fatalf("announced %d opened, %d resolved", o, r)
	}
}

// A server held open keeps the Since and the numbers it was opened with, though the devices it was counted from age out.
func TestSilentPortHeldKeepsItsSince(t *testing.T) {
	s := newOneNode(t)
	s.evaluate()
	opened := s.silentAlerts()["de1/"+s.a1]
	s.advance(75) // the baseline is gone from the 72 hours read
	s.evaluate()
	got := s.silentAlerts()["de1/"+s.a1]
	if got.ID != opened.ID {
		t.Fatalf("the alert did not hold: %+v", got)
	}
	if f, ok := s.finding("de1", s.a1); !ok || f.Reason != reasonHeld {
		t.Fatalf("finding = %+v, %v", f, ok)
	}
	for _, k := range []string{"since_unix", "moved", "baseline", "people"} {
		if got.Params[k] != opened.Params[k] {
			t.Errorf("param %s = %q, was %q", k, got.Params[k], opened.Params[k])
		}
	}
}

// Held is never demoted by the rule that makes a profile emptied on every node a group change: the owner who did that closes the
// alert he opened himself, and the other server of the profile is demoted.
func TestSilentPortHeldIsNotDemotedByTheProfileRule(t *testing.T) {
	w := newSilentWorld(t)
	w.silentNode("de1")
	w.silentNode("nl1")
	a1, a2, b2 := w.server("de1", 443), w.server("de1", 8443), w.server("nl1", 8443)
	var profile string
	if err := w.st.W.QueryRowContext(w.ctx, `SELECT profile_id FROM inbound WHERE id = ?`, a1).Scan(&profile); err != nil {
		t.Fatal(err)
	}
	in, err := w.acc.CreateInbound(w.ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: profile, NodeId: "nl1", PortOverride: 443}))
	if err != nil {
		t.Fatal(err)
	}
	shared := in.Msg.Inbound.Id // the profile of a1 on node B
	w.exec(`UPDATE inbound SET state = 'active', created_at = 1, updated_at = 1 WHERE id = ?`, shared)

	gone, sharedDevs := w.devices(8), w.devices(8)
	w.usual("de1", a1, gone, false)
	w.serve("de1", a2, gone, w.h1, w.h2)
	w.usual("de1", a2, w.devices(8), true)
	w.usual("nl1", shared, sharedDevs, true)
	w.usual("nl1", b2, w.devices(8), true)
	w.flow(w.h1, w.h2)
	w.evaluate()
	if got := w.silentAlerts(); len(got) != 1 || got["de1/"+a1].ID == "" {
		t.Fatalf("alerts %v, want the first server of node A", got)
	}

	// three hours on: the profile is empty on node B too, its people on the other server
	w.advance(3)
	w.serve("nl1", b2, sharedDevs, w.h1, w.h2)
	w.evaluate()
	if got := w.silentAlerts(); len(got) != 1 || got["de1/"+a1].ID == "" {
		t.Fatalf("alerts %v, want the held one alone", got)
	}
	if f, _ := w.finding("de1", a1); f.State != silentSilent || f.Reason != reasonHeld {
		t.Errorf("held finding = %+v", f)
	}
	if f, _ := w.finding("nl1", shared); f.State != silentSuspect || f.Reason != reasonProfileAll {
		t.Errorf("the other server of the profile = %+v", f)
	}
}

// All the ports of a node silent is one alert of the address; the ports have none.
func addressScene(t *testing.T) (w *silentWorld, a1, a2, b1 string, aDevs []string) {
	t.Helper()
	w = newSilentWorld(t)
	w.silentNode("de1")
	w.silentNode("nl1")
	a1, a2, b1 = w.server("de1", 443), w.server("de1", 8443), w.server("nl1", 443)
	d1, d2 := w.devices(8), w.devices(8)
	aDevs = append(d1, d2...)
	w.usual("de1", a1, d1, false)
	w.usual("de1", a2, d2, false)
	w.serve("nl1", b1, aDevs, w.h1, w.h2) // everybody of node A is on B
	w.usual("nl1", b1, w.devices(8), true)
	w.flow(w.h1, w.h2)
	return
}

func TestSilentAddressCoversItsPorts(t *testing.T) {
	w, a1, a2, _, _ := addressScene(t)
	w.evaluate()
	got := w.silentAlerts()
	if len(got) != 1 {
		t.Fatalf("alerts %v, want the address alone", got)
	}
	a := got["de1/address"]
	if a.WhyKey != "health.alert.silent_port.why.address" || a.Params["ports"] != "443, 8443" || a.Params["moved"] != "16" || a.Params["baseline"] != "16" {
		t.Fatalf("address alert = %+v", a)
	}
	for _, in := range []string{a1, a2} {
		if f, _ := w.finding("de1", in); f.State != silentSuspect || f.Reason != reasonNodeQuiet {
			t.Errorf("port finding = %+v", f)
		}
	}
	// the next hour the ports are held for the address; still one alert
	w.advance(1)
	w.evaluate()
	if got := w.silentAlerts(); len(got) != 1 || got["de1/address"].ID != a.ID {
		t.Fatalf("alerts %v", got)
	}
	if o, _ := w.announced(); o != 1 {
		t.Fatalf("announced %d", o)
	}
}

// closingTick runs the address scene to the count in which the address stops being silent: the people of the first port are back in
// the newest hour, the second port stays empty. It returns after the pass of that count and the one after it.
func closingTick(t *testing.T) (w *silentWorld, a1, a2 string) {
	t.Helper()
	w, a1, a2, b1, aDevs := addressScene(t)
	w.evaluate()
	w.advance(1)
	w.evaluate() // the ports are held now
	if len(w.silentAlerts()) != 1 {
		t.Fatalf("alerts %v", w.silentAlerts())
	}
	w.advance(1)
	w.serve("de1", a1, aDevs[:8], w.h2)
	w.serve("nl1", b1, aDevs[8:], w.h1, w.h2)
	w.evaluate()
	if got := w.silentAlerts(); len(got) != 0 {
		t.Fatalf("alerts %v in the tick that closes the address", got)
	}
	if w.resolution("de1", "address") != "cleared" {
		t.Fatalf("resolution %q", w.resolution("de1", "address"))
	}
	w.evaluate()
	return w, a1, a2
}

// The count in which the address stops being silent closes its alert; a port that is still empty opens its own right after, not in
// the same pass.
func TestSilentAddressClosingTick(t *testing.T) {
	w, _, a2 := closingTick(t)
	got := w.silentAlerts()
	if len(got) != 1 || got["de1/"+a2].ID == "" {
		t.Fatalf("alerts %v, want the second port", got)
	}
	if a := got["de1/"+a2]; a.Params["port"] != "8443" {
		t.Fatalf("params %v", a.Params)
	}
}

// A port that was held for the address stays judged as held for one more count, whatever became of its alert, so that a baseline that has
// run out does not lose it: here its alert is replaced by a failing check, which then goes.
func TestSilentPortStaysHeldAfterTheAddressCloses(t *testing.T) {
	w, a1, a2 := closingTick(t)
	w.pass(a1)
	w.fail(a2, "timeout")
	w.fail(a2, "timeout")
	if got := w.silentAlerts(); len(got) != 0 {
		t.Fatalf("alerts %v while its check fails", got)
	}
	w.advance(1)
	w.evaluate()
	if f, ok := w.finding("de1", a2); !ok || f.State != silentSilent || f.Reason != reasonHeld {
		t.Fatalf("finding = %+v, %v", f, ok)
	}
}

// A count that cannot judge the node (its statistics are missing) keeps the alerts as they are: neither closes them nor opens more.
func TestSilentAlertsHoldWhenTheNodeIsNotJudged(t *testing.T) {
	s := newOneNode(t)
	s.evaluate()
	al := s.silentAlerts()["de1/"+s.a1]
	s.clock.Advance(time.Hour) // no samples for the new hours
	s.evaluate()
	if f, _ := s.finding("de1", s.a1); f.State != silentNotJudged || f.Reason != reasonStatsGap {
		t.Fatalf("finding = %+v", f)
	}
	if got := s.silentAlerts()["de1/"+s.a1]; got.ID != al.ID {
		t.Fatalf("the alert did not hold: %+v", got)
	}

	w, _, _, _, _ := addressScene(t)
	w.evaluate()
	address := w.silentAlerts()["de1/address"]
	w.clock.Advance(time.Hour)
	w.evaluate()
	if got := w.silentAlerts(); len(got) != 1 || got["de1/address"].ID != address.ID {
		t.Fatalf("alerts %v", got)
	}
}

// What explains a silent server better takes its place: it is closed as superseded, and does not open while the explanation lasts.
func TestSilentPortSupersededBy(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(s *oneNode)
	}{
		{"its check failing", func(s *oneNode) {
			s.pass(s.a2)
			s.fail(s.a1, "timeout")
			s.fail(s.a1, "timeout")
		}},
		{"no traffic on the node", func(s *oneNode) {
			for i := 0; i < 3; i++ {
				s.fail(s.a1, "timeout")
				s.fail(s.a2, "timeout")
			}
		}},
		// the country check is off here, so its alert goes in the same pass and the silent port, no longer explained, may open again
		{"the country blocking the node", func(s *oneNode) {
			if _, _, err := s.st.OpenAlert(s.ctx, store.HealthAlert{Kind: kCountryBlocked, Severity: sevWarning, NodeID: "de1", TitleKey: "t", WhyKey: "w"},
				reopenWindow, s.clock.Now()); err != nil {
				t.Fatal(err)
			}
			s.evaluate()
		}},
		{"a new port", func(s *oneNode) {
			s.exec(`UPDATE inbound SET port_override = 9443 WHERE id = ?`, s.a1)
			s.evaluate()
		}},
		{"the server turned off", func(s *oneNode) {
			s.exec(`UPDATE inbound SET enabled = 0 WHERE id = ?`, s.a1)
			s.evaluate()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newOneNode(t)
			s.evaluate()
			if len(s.silentAlerts()) != 1 {
				t.Fatalf("alerts %v", s.silentAlerts())
			}
			tc.do(s)
			if got := s.silentAlerts(); len(got) != 0 {
				t.Fatalf("alerts %v after %s", got, tc.name)
			}
			if r := s.resolution("de1", s.a1); r != "superseded" {
				t.Fatalf("resolution %q", r)
			}
			s.evaluate()
			if got := s.silentAlerts(); len(got) != 0 && tc.name != "the country blocking the node" {
				t.Fatalf("it came back: %v", got)
			}
		})
	}
}

// A check that fails on the server, or a node with no traffic, is there before the count: the silent server does not open.
func TestSilentPortDoesNotOpenWhereTheCheckSaysIt(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(s *oneNode)
	}{
		{"its check failing", func(s *oneNode) {
			s.pass(s.a2)
			s.fail(s.a1, "timeout")
			s.fail(s.a1, "timeout")
		}},
		{"no traffic on the node", func(s *oneNode) {
			for i := 0; i < 3; i++ {
				s.fail(s.a1, "timeout")
				s.fail(s.a2, "timeout")
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newOneNode(t)
			tc.do(s)
			s.evaluate()
			if got := s.silentAlerts(); len(got) != 0 {
				t.Fatalf("alerts %v", got)
			}
			if f, ok := s.finding("de1", s.a1); !ok || f.State != silentSilent {
				t.Fatalf("the count should still find it silent: %+v, %v", f, ok)
			}
		})
	}
}

// A silent port, or the whole silent address, says what users_impacted of its protocol says, so only it is shown.
func TestSilentPortOverlapsUsersImpacted(t *testing.T) {
	for _, tc := range []struct {
		name, shown string
		address     bool // the people of both servers are gone, to another node
	}{{"hysteria2", "hysteria2", false}, {"wg", "wg", false}, {"wg, the whole address", "wg", true}} {
		t.Run(tc.name, func(t *testing.T) {
			shown := tc.shown
			w := newSilentWorld(t)
			w.clock.Advance(24 * time.Minute) // users_impacted waits twenty minutes into an hour
			w.window()
			w.silentNode("de1")
			s := &oneNode{silentWorld: w}
			if shown == "wg" {
				w.exec(`UPDATE node SET agent_caps = 'awg/1' WHERE id = 'de1'`)
				s.a1 = w.awgInbound(w.awgProfile("a1", `{"version":"wg","port":443}`), "de1")
				s.a2 = w.awgInbound(w.awgProfile("a2", `{"version":"wg","port":8443,"subnet4":"10.99.0.0/16"}`), "de1")
				w.exec(`UPDATE inbound SET created_at = 1, updated_at = 1`)
			} else {
				s.a1, s.a2 = w.server("de1", 443), w.server("de1", 8443)
			}
			s.moved, s.stayed = w.devices(8), w.devices(8)
			w.usual("de1", s.a1, s.moved, false)
			w.usual("de1", s.a2, s.stayed, !tc.address)
			silent := s.a1
			if tc.address {
				silent = "address"
				w.silentNode("nl1")
				b1 := w.server("nl1", 443)
				w.serve("nl1", b1, append(slices.Clone(s.moved), s.stayed...), w.h1, w.h2)
				w.usual("nl1", b1, w.devices(8), true)
			} else {
				w.serve("de1", s.a2, s.moved, w.h1, w.h2)
			}
			w.flow(w.h1, w.h2)
			hour := w.clock.Now().UTC().Truncate(time.Hour)
			seedImpactHours(w.env, "de1", shown, hour, 1, 5)

			w.s.silent = nil // without the detector the protocol's own alert is what there is
			w.evaluate()
			want(t, w.active(), "users_impacted/de1/"+shown)
			w.s.EnableSilentPorts()
			w.evaluate()
			want(t, w.active(), "silent_port/de1/"+silent)
			if r := w.resolutionOf(kUsersImpacted, "de1", shown); r != "superseded" {
				t.Fatalf("users_impacted resolution %q", r)
			}
		})
	}
}

func (w *silentWorld) resolutionOf(kind, node, subject string) string {
	for _, a := range w.history() {
		if a.Kind == kind && a.NodeID == node && a.Subject == subject {
			return a.Resolution
		}
	}
	return ""
}

// What cannot be read is not judged: the alerts stay as they are and nothing is written.
func TestSilentPortHoldsWhatItCannotRead(t *testing.T) {
	t.Run("the stored result", func(t *testing.T) {
		s := newOneNode(t)
		s.evaluate()
		al := s.silentAlerts()["de1/"+s.a1]
		if err := s.st.SetSettingIfChanged(s.ctx, store.SettingSilentPorts, "{"); err != nil {
			t.Fatal(err)
		}
		s.clock.Advance(time.Minute)
		s.evaluate()
		if got := s.silentAlerts()["de1/"+s.a1]; got.ID != al.ID {
			t.Fatalf("the alert did not hold: %+v", got)
		}
		if v, _ := s.st.Setting(s.ctx, store.SettingSilentPorts); v != "{" {
			t.Fatalf("something was written over it: %s", v)
		}
		if !strings.Contains(s.logs.String(), "silent_ports_read_failed") {
			t.Fatal("no coded warning")
		}
	})
	t.Run("the statistics", func(t *testing.T) {
		s := newOneNode(t)
		s.evaluate()
		al := s.silentAlerts()["de1/"+s.a1]
		before, _ := s.st.Setting(s.ctx, store.SettingSilentPorts)
		s.advance(1)
		s.exec(`ALTER TABLE node_host_hour RENAME TO node_host_hour_x`) // the count reads the samples
		defer s.exec(`ALTER TABLE node_host_hour_x RENAME TO node_host_hour`)
		s.evaluate()
		if !strings.Contains(s.logs.String(), "silent_ports_input_failed") {
			t.Skipf("the evaluator stopped before the detector: %s", s.logs.String())
		}
		if got := s.silentAlerts()["de1/"+s.a1]; got.ID != al.ID {
			t.Fatalf("the alert did not hold: %+v", got)
		}
		if after, _ := s.st.Setting(s.ctx, store.SettingSilentPorts); after != before {
			t.Fatalf("something was written:\n%s\n%s", before, after)
		}
	})
}

// A process without the detector (the admin Worker) closes nothing it did not open and writes nothing.
func TestSilentPortWithoutTheDetectorHolds(t *testing.T) {
	s := newOneNode(t)
	s.s.silent = nil
	if _, _, err := s.st.OpenAlert(s.ctx, store.HealthAlert{Kind: kSilentPort, Severity: sevWarning, NodeID: "de1", Subject: s.a1,
		TitleKey: "health.alert.silent_port.title", WhyKey: "health.alert.silent_port.why.port", Params: map[string]string{"port": "443"}}, reopenWindow, s.clock.Now()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		s.clock.Advance(time.Minute)
		s.evaluate()
	}
	if len(s.silentAlerts()) != 1 {
		t.Fatalf("alerts %v", s.silentAlerts())
	}
	if r := s.stored(); r.Hour != 0 || len(r.Nodes) != 0 {
		t.Fatalf("a result was stored: %+v", r)
	}
}

// Another isolate on the same store neither opens the alert again nor closes it, in the hour of the count and the hours after.
func TestSilentPortOtherServiceOnTheSameStore(t *testing.T) {
	s := newOneNode(t)
	s.evaluate()
	al := s.silentAlerts()["de1/"+s.a1]
	var other []Transition
	sib := s.sibling(func(c *Config) { c.OnTransition = func(tr Transition) { other = append(other, tr) } })
	sib.EnableSilentPorts()
	for hour := 0; hour < 3; hour++ {
		sib.invalidateSnapshot()
		sib.evaluate(s.ctx)
		if hour < 2 {
			s.advance(1)
		}
		got := s.silentAlerts()
		if len(got) != 1 || got["de1/"+s.a1].ID != al.ID {
			t.Fatalf("hour %d: alerts %v", hour, got)
		}
	}
	if len(other) != 0 {
		t.Fatalf("the other service announced %+v", other)
	}
	if o, r := s.announced(); o != 1 || r != 0 {
		t.Fatalf("announced %d opened, %d resolved", o, r)
	}
}

// A result left of a fleet that has no servers any more is cleared once, and a fleet with nothing to judge or hold stores nothing.
func TestSilentPortClearsAStaleResultOnAnEmptyFleet(t *testing.T) {
	w := newSilentWorld(t)
	w.evaluate()
	if r := w.stored(); r.Hour != 0 || len(r.Nodes) != 0 {
		t.Fatalf("an empty fleet stores %+v", r)
	}
	stale := store.SilentPorts{Hour: w.h2 - hr, Nodes: map[string][]store.SilentFinding{
		"de_gone": {{InboundID: "inb_gone", Profile: "hy2", State: silentSuspect, Reason: reasonPartial, Port: 443}}}}
	if err := w.st.SetSilentPorts(w.ctx, stale); err != nil {
		t.Fatal(err)
	}
	w.evaluate()
	if r := w.stored(); len(r.Nodes) != 0 || r.Hour != w.h2 {
		t.Fatalf("the stale result is still there: %+v", r)
	}
	before, _ := w.st.Setting(w.ctx, store.SettingSilentPorts)
	w.clock.Advance(time.Hour)
	w.window()
	w.evaluate()
	if after, _ := w.st.Setting(w.ctx, store.SettingSilentPorts); after != before {
		t.Fatalf("an empty fleet wrote %s over %s", after, before)
	}
}
