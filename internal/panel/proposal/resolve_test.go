package proposal

import (
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

func row(kind, scope, id, mode string) store.AutomationMode {
	return store.AutomationMode{Kind: kind, Scope: scope, ScopeID: id, Mode: mode, SetBy: "adm_a", SetAt: tNow}
}

func TestResolve(t *testing.T) {
	const k = KindPortMove
	panel := func(m string) store.AutomationMode { return row(k, "panel", "", m) }
	node := func(m string) store.AutomationMode { return row(k, "node", "nod_a", m) }
	profile := func(m string) store.AutomationMode { return row(k, "profile", "prf_a", m) }
	server := func(m string) store.AutomationMode { return row(k, "server", "inb_a", m) }

	for _, tc := range []struct {
		name       string
		rows       []store.AutomationMode
		wantMode   Mode
		wantSource string
	}{
		{"no rows: suggest by default", nil, ModeSuggest, "default"},
		{"the panel's line", []store.AutomationMode{panel("auto")}, ModeAuto, "panel"},
		{"the panel's line, off", []store.AutomationMode{panel("off")}, ModeOff, "panel"},
		{"the panel's line, suggest", []store.AutomationMode{panel("suggest")}, ModeSuggest, "panel"},
		{"a node line alone is explicit, even auto", []store.AutomationMode{node("auto")}, ModeAuto, "node"},
		{"a profile line alone", []store.AutomationMode{profile("off")}, ModeOff, "profile"},
		{"a server line alone", []store.AutomationMode{server("auto")}, ModeAuto, "server"},
		{"an explicit level beats the panel, whatever it says", []store.AutomationMode{panel("off"), server("auto")}, ModeAuto, "server"},
		{"an explicit level beats the panel (node)", []store.AutomationMode{panel("auto"), node("suggest")}, ModeSuggest, "node"},
		{"the most careful of the levels: suggest over auto", []store.AutomationMode{server("auto"), node("suggest"), profile("auto")}, ModeSuggest, "node"},
		{"the most careful: off over suggest and auto", []store.AutomationMode{server("suggest"), node("auto"), profile("off")}, ModeOff, "profile"},
		{"the most careful: off at the server", []store.AutomationMode{server("off"), node("auto"), profile("suggest")}, ModeOff, "server"},
		{"the most careful: auto at node and profile, suggest at the server", []store.AutomationMode{node("auto"), profile("auto"), server("suggest")}, ModeSuggest, "server"},
		{"all three auto", []store.AutomationMode{profile("auto"), node("auto"), server("auto")}, ModeAuto, "server"},
		{"a tie names the server first", []store.AutomationMode{profile("off"), node("off"), server("off")}, ModeOff, "server"},
		{"a tie of node and profile names the node", []store.AutomationMode{profile("suggest"), node("suggest")}, ModeSuggest, "node"},
		{"a tie of server and profile names the server", []store.AutomationMode{profile("auto"), server("auto")}, ModeAuto, "server"},
		{"a tie of server and node, rows in the other order", []store.AutomationMode{node("auto"), server("auto")}, ModeAuto, "server"},
		{"another kind is ignored", []store.AutomationMode{row(KindRelayLeg, "server", "inb_a", "off"), row(KindRelayLeg, "panel", "", "auto")}, ModeSuggest, "default"},
		{"another object is ignored", []store.AutomationMode{row(k, "server", "inb_b", "off"), row(k, "node", "nod_b", "off"), row(k, "profile", "prf_b", "off")}, ModeSuggest, "default"},
		{"an unknown mode is ignored", []store.AutomationMode{row(k, "server", "inb_a", "turbo"), panel("auto")}, ModeAuto, "panel"},
		{"an unknown mode at the panel is ignored", []store.AutomationMode{panel("turbo")}, ModeSuggest, "default"},
		{"a panel line with an id is not the panel's", []store.AutomationMode{row(k, "panel", "x", "auto")}, ModeSuggest, "default"},
		{"a level is not another level (a node id as a server)", []store.AutomationMode{row(k, "server", "nod_a", "off")}, ModeSuggest, "default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, source := Resolve(tc.rows, k, "nod_a", "prf_a", "inb_a")
			if mode != tc.wantMode || source != tc.wantSource {
				t.Fatalf("Resolve = %s, %s; want %s, %s", mode, source, tc.wantMode, tc.wantSource)
			}
		})
	}

	t.Run("an empty id names no level", func(t *testing.T) {
		rows := []store.AutomationMode{row(k, "node", "", "off"), row(k, "profile", "", "off"), row(k, "server", "", "off")}
		if mode, source := Resolve(rows, k, "", "", ""); mode != ModeSuggest || source != "default" {
			t.Fatalf("Resolve = %s, %s", mode, source)
		}
	})
	t.Run("a profile-less server", func(t *testing.T) {
		rows := []store.AutomationMode{profile("off"), node("auto")}
		if mode, source := Resolve(rows, k, "nod_a", "", "inb_a"); mode != ModeAuto || source != "node" {
			t.Fatalf("Resolve = %s, %s", mode, source)
		}
	})
}

// The default and what an update leaves behind: nothing in the mode table, suggest everywhere, auto nowhere.
func TestDefaultModeIsSuggest(t *testing.T) {
	if string(DefaultMode) != "suggest" {
		t.Fatalf("DefaultMode = %q, want suggest", DefaultMode)
	}
	for kind := range Kinds {
		if mode, source := Resolve(nil, kind, "nod_a", "prf_a", "inb_a"); mode != ModeSuggest || source != SourceDefault {
			t.Errorf("%s: Resolve over no rows = %s, %s", kind, mode, source)
		}
	}
}

func TestKinds(t *testing.T) {
	for _, kind := range []string{KindPortMove, KindRealityTarget, KindRelayLeg} {
		if _, ok := Kinds[kind]; !ok {
			t.Errorf("no line for %s", kind)
		}
	}
	if len(Kinds) != 3 {
		t.Errorf("%d kinds, want 3", len(Kinds))
	}
	pm := Kinds[KindPortMove]
	want := map[string]string{"awg": "amnezia_keys", "mtproto": "telegram_proxy", "trusttunnel": "trusttunnel"}
	if len(pm.AutoClosed) != len(want) {
		t.Errorf("port_move closes auto for %v", pm.AutoClosed)
	}
	for protocol, reason := range want {
		if pm.AutoClosed[protocol] != reason {
			t.Errorf("port_move closes %s for %q, want %q", protocol, pm.AutoClosed[protocol], reason)
		}
	}
	if _, closed := pm.AutoClosed["vless"]; closed {
		t.Error("port_move closes auto for vless")
	}
	if pm.Limits != (Limits{Pause: 6 * time.Hour, Window: 48 * time.Hour, Max: 3}) {
		t.Errorf("port_move limits = %+v", pm.Limits)
	}
	if !pm.PublicValues || !pm.Revertible {
		t.Errorf("port_move: public values %v, revertible %v; want both", pm.PublicValues, pm.Revertible)
	}
	if Kinds[KindRealityTarget].PublicValues {
		t.Error("the names of REALITY targets would go to events and Telegram")
	}
}
