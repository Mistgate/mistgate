package health

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The silent port on the node's history (port_silent when the alert opens, port_resumed when people came back) and the facts that
// the alert of a whole silent address carries about the node's IPv6 entry and relays.

func (w *silentWorld) silentEvents(node string) []store.EventRow {
	w.t.Helper()
	rows, _, err := w.st.Events(w.ctx, store.EventFilter{NodeID: node, Limit: 50})
	if err != nil {
		w.t.Fatal(err)
	}
	var out []store.EventRow
	for _, e := range slices.Backward(rows) { // oldest first
		if e.Code == "port_silent" || e.Code == "port_resumed" {
			out = append(out, e)
		}
	}
	return out
}

func TestSilentPortEventsOpenAndResume(t *testing.T) {
	s := newOneNode(t)
	s.evaluate()
	ev := s.silentEvents("de1")
	if len(ev) != 1 || ev[0].Code != "port_silent" || ev[0].Severity != 2 || ev[0].InboundID != s.a1 || ev[0].Source != "panel" {
		t.Fatalf("events after the open = %+v", ev)
	}
	if want := map[string]string{"profile": "hy2-de1-b", "port": "443", "scope": "port"}; fmt.Sprint(ev[0].Params) != fmt.Sprint(want) {
		t.Fatalf("port_silent params = %v, want %v", ev[0].Params, want)
	}
	s.evaluate() // another pass in the hour tells nothing more
	if got := len(s.silentEvents("de1")); got != 1 {
		t.Fatalf("%d events after another pass", got)
	}

	s.advance(1)
	s.serve("de1", s.a1, s.moved, s.h2)
	s.evaluate()
	ev = s.silentEvents("de1")
	if len(ev) != 2 || ev[1].Code != "port_resumed" || ev[1].Severity != 1 || ev[1].InboundID != s.a1 {
		t.Fatalf("events after the people came back = %+v", ev)
	}
	if p := ev[1].Params; p["profile"] != "hy2-de1-b" || p["port"] != "443" || p["minutes"] != "60" || len(p) != 3 {
		t.Fatalf("port_resumed params = %v", p)
	}
}

// An alert that something else replaced ended nothing for the people: no port_resumed.
func TestSilentPortSupersededTellsNoResume(t *testing.T) {
	s := newOneNode(t)
	s.evaluate()
	s.exec(`UPDATE inbound SET enabled = 0 WHERE id = ?`, s.a1)
	s.clock.Advance(time.Minute)
	s.evaluate()
	if s.resolution("de1", s.a1) != "superseded" {
		t.Fatalf("resolution %q", s.resolution("de1", s.a1))
	}
	if ev := s.silentEvents("de1"); len(ev) != 1 || ev[0].Code != "port_silent" {
		t.Fatalf("events = %+v", ev)
	}
}

func TestSilentAddressEventsAndHints(t *testing.T) {
	w, _, _, _, _ := addressScene(t)
	// the node has an IPv6 entry, and a relay of nl1 leads to it; the addresses are the owner's secret
	w.exec(`UPDATE node SET ipv6_entry = '2001:db8::5' WHERE id = 'de1'`)
	var exit string
	if err := w.st.W.QueryRowContext(w.ctx, `SELECT id FROM inbound WHERE node_id = 'de1' ORDER BY id LIMIT 1`).Scan(&exit); err != nil {
		t.Fatal(err)
	}
	now := w.clock.Now()
	if err := w.st.CreateRelay(w.ctx, store.Relay{ID: "rly_sw", InboundID: exit, ViaNodeID: "nl1", Network: "udp", Port: 9443}, now); err != nil {
		t.Fatal(err)
	}
	on := true
	if err := w.st.UpdateRelay(w.ctx, "rly_sw", store.RelayPatch{Enabled: &on}, now); err != nil {
		t.Fatal(err)
	}
	w.exec(`UPDATE relay SET state = 'active' WHERE id = 'rly_sw'`)
	// and a port check of it from a node of the people's country, which stores the address it checked
	w.exec(`UPDATE node SET country_code = 'RU' WHERE id = 'nl1'`)
	if err := w.st.PutPortChecks(w.ctx, []store.PortCheck{{NodeID: "de1", Port: 443, Address: "de1.example.com", Sent: 300, Verdict: "broken",
		Sender: "nl1", SenderVerdict: "broken", CheckedAt: now}}); err != nil {
		t.Fatal(err)
	}
	w.evaluate()

	f, ok := w.finding("de1", "")
	if !ok || !f.IPv6Entry || f.IPv6Verdict != "" || !slices.Equal(f.RelayEntries, []string{"nl1"}) {
		t.Fatalf("address finding = %+v, %v", f, ok)
	}
	a := w.silentAlerts()["de1/address"]
	if a.Params["ipv6_entry"] != "1" || a.Params["relays"] != "1" || a.Params["ports"] != "443, 8443" || a.Params["confirm"] != "confirmed" {
		t.Fatalf("address params = %v", a.Params)
	}
	ev := w.silentEvents("de1")
	if len(ev) != 1 || ev[0].Code != "port_silent" || ev[0].InboundID != "" || ev[0].Params["scope"] != "address" ||
		ev[0].Params["port"] != "443, 8443" || ev[0].Params["profile"] != "" {
		t.Fatalf("events = %+v", ev)
	}
	// nothing the owner keeps secret is stored or told
	stored, _ := w.st.Setting(w.ctx, store.SettingSilentPorts)
	for _, secret := range []string{"2001:db8", "example.com"} {
		if strings.Contains(stored, secret) || strings.Contains(fmt.Sprint(a.Params, ev), secret) {
			t.Errorf("%q leaks into the result, the alert or the events", secret)
		}
	}

	// the verdict of the newest IPv6 check from the people's country is a fact the finding keeps; another country's is not
	w.exec(`INSERT INTO country_check (node_id, at, country, family, verdict, detail_json) VALUES ('de1', ?, 'RU', 6, 'blocked', '{}'), ('de1', ?, 'DE', 6, 'ok', '{}')`,
		now.Unix(), now.Unix()+1)
	w.advance(1)
	w.evaluate()
	if f, _ := w.finding("de1", ""); f.IPv6Verdict != "blocked" {
		t.Fatalf("IPv6 verdict = %q, want the Russian check's", f.IPv6Verdict)
	}
}
