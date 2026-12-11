package store

import (
	"reflect"
	"testing"
)

func TestDecideKeyDown(t *testing.T) {
	const now int64 = 1000000
	baseSettings := KeyDownSettings{QuietMin: 15, UsualHours: 12, CooldownMin: 360, CauseBeforeMin: 180, CauseAfterMin: 60, QuietMaxHours: 24, RequireCause: true}
	baseDevice := KeyDownDevice{ID: "device", User: "user", Name: "phone", LastSeenAt: now - 1800, ServedHours: 12, HomeNodes: []string{"home"}, ProfileNodes: []string{"home"}, ReachableSince: now - 2000, UserHasWorkingNode: true}
	baseCause := KeyDownCause{Node: "home", Kind: "country_blocked", OpenedAt: now - 1800, NodeSeenAt: now}
	tests := []struct {
		name      string
		change    func(*KeyDownSettings, *KeyDownDevice, map[string][]KeyDownCause)
		want      bool
		alt       bool
		nameShown bool
	}{
		{name: "country blocked", want: true},
		{name: "partial verdict too late", change: func(_ *KeyDownSettings, _ *KeyDownDevice, c map[string][]KeyDownCause) {
			c["home"][0].OpenedAt = now + 20000
		}, want: false},
		{name: "host blip", change: func(_ *KeyDownSettings, _ *KeyDownDevice, c map[string][]KeyDownCause) {
			c["home"][0].Kind = "host_blip"
		}},
		{name: "tcp blocked", change: func(_ *KeyDownSettings, _ *KeyDownDevice, c map[string][]KeyDownCause) {
			c["home"][0].Verdict = "tcp_blocked"
		}},
		{name: "stale node", change: func(_ *KeyDownSettings, _ *KeyDownDevice, c map[string][]KeyDownCause) {
			c["home"][0].NodeSeenAt = now - 301
		}},
		{name: "node down stale", change: func(_ *KeyDownSettings, _ *KeyDownDevice, c map[string][]KeyDownCause) {
			c["home"][0].Kind = "node_down"
			c["home"][0].NodeSeenAt = 0
		}, want: true},
		{name: "unusual", change: func(_ *KeyDownSettings, d *KeyDownDevice, _ map[string][]KeyDownCause) { d.ServedHours-- }},
		{name: "too fresh", change: func(_ *KeyDownSettings, d *KeyDownDevice, _ map[string][]KeyDownCause) { d.LastSeenAt = now - 899 }},
		{name: "too old", change: func(_ *KeyDownSettings, d *KeyDownDevice, _ map[string][]KeyDownCause) { d.LastSeenAt = now - 86401 }},
		{name: "never reachable", change: func(_ *KeyDownSettings, d *KeyDownDevice, _ map[string][]KeyDownCause) { d.ReachableSince = 0 }},
		{name: "silent before reachable", change: func(_ *KeyDownSettings, d *KeyDownDevice, _ map[string][]KeyDownCause) {
			d.ReachableSince = d.LastSeenAt + 1
		}},
		{name: "cooldown inside", change: func(_ *KeyDownSettings, d *KeyDownDevice, _ map[string][]KeyDownCause) {
			d.LastNoticeAt = now - 360*60 + 1
		}},
		{name: "cooldown boundary", change: func(_ *KeyDownSettings, d *KeyDownDevice, _ map[string][]KeyDownCause) { d.LastNoticeAt = now - 360*60 }, want: true},
		{name: "open incident", change: func(_ *KeyDownSettings, d *KeyDownDevice, _ map[string][]KeyDownCause) { d.UserHasOpenIncident = true }},
		{name: "no working node", change: func(_ *KeyDownSettings, d *KeyDownDevice, _ map[string][]KeyDownCause) { d.UserHasWorkingNode = false }},
		{name: "no home", change: func(_ *KeyDownSettings, d *KeyDownDevice, _ map[string][]KeyDownCause) { d.HomeNodes = nil }},
		{name: "missing one cause", change: func(_ *KeyDownSettings, d *KeyDownDevice, _ map[string][]KeyDownCause) {
			d.HomeNodes = append(d.HomeNodes, "second")
		}},
		{name: "cause optional", change: func(s *KeyDownSettings, _ *KeyDownDevice, c map[string][]KeyDownCause) {
			s.RequireCause = false
			delete(c, "home")
		}, want: true},
		{name: "alternative", change: func(_ *KeyDownSettings, d *KeyDownDevice, _ map[string][]KeyDownCause) {
			d.ProfileNodes = append(d.ProfileNodes, "other")
		}, want: true, alt: true},
		{name: "alternative blocked even when old", change: func(_ *KeyDownSettings, d *KeyDownDevice, c map[string][]KeyDownCause) {
			d.ProfileNodes = append(d.ProfileNodes, "other")
			c["other"] = []KeyDownCause{{Kind: "no_traffic", OpenedAt: 1}}
		}, want: true},
		{name: "alternative tcp blocked is allowed", change: func(_ *KeyDownSettings, d *KeyDownDevice, c map[string][]KeyDownCause) {
			d.ProfileNodes = append(d.ProfileNodes, "other")
			c["other"] = []KeyDownCause{{Kind: "country_blocked", Verdict: "tcp_blocked"}}
		}, want: true, alt: true},
		{name: "name enabled", change: func(s *KeyDownSettings, _ *KeyDownDevice, _ map[string][]KeyDownCause) { s.DeviceName = true }, want: true, nameShown: true},
		{name: "freshness boundary", change: func(_ *KeyDownSettings, _ *KeyDownDevice, c map[string][]KeyDownCause) {
			c["home"][0].NodeSeenAt = now - 300
		}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, d := baseSettings, baseDevice
			c := map[string][]KeyDownCause{"home": {baseCause}}
			if tt.change != nil {
				tt.change(&s, &d, c)
			}
			got := DecideKeyDown(now, s, c, []KeyDownDevice{d})
			if !tt.want {
				if len(got) != 0 {
					t.Fatalf("got unexpected notices: %+v", got)
				}
				return
			}
			name := ""
			if tt.nameShown {
				name = d.Name
			}
			want := []KeyDownNotice{{Device: d.ID, User: d.User, Dedupe: "incident_key_down:device:998200", Since: d.LastSeenAt, Nodes: d.HomeNodes, Alt: tt.alt, Name: name}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestKeyDownSettingsAndOrder(t *testing.T) {
	v := UserNoticeKindSettings{QuietMin: 1, UsualHours: 2, CooldownMin: 3, CauseBeforeMin: 4, CauseAfterMin: 5, QuietMaxHours: 6, RequireCause: true, DeviceName: true}
	if got, want := keyDownSettings(v), (KeyDownSettings{1, 2, 3, 4, 5, 6, true, true}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	s := KeyDownSettings{QuietMin: 1, QuietMaxHours: 1}
	devs := []KeyDownDevice{{ID: "first", LastSeenAt: 900, ReachableSince: 1, HomeNodes: []string{"a"}, UserHasWorkingNode: true}, {ID: "second", LastSeenAt: 900, ReachableSince: 1, HomeNodes: []string{"b"}, UserHasWorkingNode: true}}
	got := DecideKeyDown(1000, s, nil, devs)
	if len(got) != 2 || got[0].Device != "first" || got[1].Device != "second" {
		t.Fatalf("unexpected order: %+v", got)
	}
}
