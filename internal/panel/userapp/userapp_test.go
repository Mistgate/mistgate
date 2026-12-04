package userapp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/store/storetest"
)

var now = time.Unix(1_800_000_000, 0)

func open(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(context.Background(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('g', 'g', 1)`)
	exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_a', 'a', 'g', 1, x'01', x'02', 1)`)
	exec(`INSERT INTO device (id, user_id, hwid_hash, first_seen_at, last_seen_at, created_at) VALUES ('dev_a', 'usr_a', x'01', 1, 1, 1)`)
	return st
}

func taken(t *testing.T, st *store.Store, id string) (n int) {
	t.Helper()
	if err := st.R.QueryRowContext(context.Background(), `SELECT app_taken_count FROM user_notice WHERE id = ?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The texts of the events (the owner's own words, the incident's template and its soft form), the 1000-character cap, the language,
// and that a status notice, or one with no text, is not an event.
func TestSyncRendersTheEvents(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	long := strings.Repeat("я", maxRunes+50)
	for _, n := range []store.UserNotice{
		{ID: "b", Kind: "broadcast", ApprovalText: long, Approval: store.UserNoticeApprovalApproved, Loud: true},
		{ID: "i", Kind: "incident_all_down"},
		{ID: "s", Kind: "incident_all_down", ParamsJSON: `{"soft":1}`, Loud: true},
		{ID: "t", Kind: "torrent"}, // no producer yet, no text: nothing to show
		{ID: "x", Kind: "expired"},
	} {
		n.UserID, n.Dedupe, n.Channels, n.CreatedAt, n.DueAt = "usr_a", "d-"+n.ID, store.UserNoticeApp, now, now
		if n.ParamsJSON == "" {
			n.ParamsJSON = "{}"
		}
		if ok, err := st.EnqueueUserNotice(ctx, n); err != nil || !ok {
			t.Fatal(n.ID, ok, err)
		}
	}
	dev := store.AccessDevice{ID: "dev_a", UserID: "usr_a"}
	got, err := Sync(ctx, st, now, dev, access.ClientNotify{Events: true, Lang: "RU-ru", PanelLang: "en"})
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]access.ClientEvent{}
	for _, ev := range got {
		by[ev.ID] = ev
	}
	if len(got) != 3 || by["b"].ID == "" || by["i"].ID == "" || by["s"].ID == "" {
		t.Fatalf("events = %+v, want the broadcast and the two incidents", got)
	}
	if r := []rune(by["b"].Text); len(r) != maxRunes || !by["b"].Loud {
		t.Errorf("broadcast: %d characters, loud %v", len(r), by["b"].Loud)
	}
	if by["i"].Text != IncidentTemplates[0][0] {
		t.Errorf("incident: %q", by["i"].Text)
	}
	if by["s"].Text != IncidentSoft[0] || by["s"].Loud {
		t.Errorf("soft incident: %+v (the soft one is silent and has its own words)", by["s"])
	}
	// The owner's own words reach the people hit, not the soft ones; the panel's language answers a client with none.
	if _, err := st.W.ExecContext(ctx, `INSERT INTO user_notify_setting (key, value_json) VALUES (?, ?)`, store.UserIncidentsSettingKey, `{"own":"We are on it","template":2}`); err != nil {
		t.Fatal(err)
	}
	got, err = Sync(ctx, st, now, dev, access.ClientNotify{Events: true, PanelLang: "tr"})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range got {
		switch ev.ID {
		case "i":
			if ev.Text != "We are on it" {
				t.Errorf("own words: %q", ev.Text)
			}
		case "s":
			if ev.Text != IncidentSoft[3] {
				t.Errorf("panel language: %q", ev.Text)
			}
		}
	}
	// Taken once each, however often they are pulled; the status notice and the textless one are not taken.
	for id, want := range map[string]int{"b": 1, "i": 1, "s": 1, "t": 0, "x": 0} {
		if n := taken(t, st, id); n != want {
			t.Errorf("%s taken %d times, want %d", id, n, want)
		}
	}
}

func TestLangAndIncidentAlert(t *testing.T) {
	for _, c := range []struct{ code, fallback, want string }{
		{"ru", "", "ru"}, {"pt-BR", "tr", "tr"}, {"zh_Hans", "en", "zh"}, {"FA", "en", "fa"}, {"xx", "xx", "en"}, {"", "ru", "ru"}, {"e", "", "en"},
	} {
		if got := Lang(c.code, c.fallback); got != c.want {
			t.Errorf("Lang(%q, %q) = %q, want %q", c.code, c.fallback, got, c.want)
		}
	}
	if IncidentAlert("en", false, "", 9) != IncidentTemplates[0][1] || IncidentAlert("xx", false, "", 3) != IncidentTemplates[2][1] {
		t.Error("a template out of range reads as 1, a language that is none of the five as English")
	}
}
