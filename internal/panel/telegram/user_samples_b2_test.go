package telegram

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// Every language has the same 17 texts in the same order, none empty.
func TestUserNoticeSamplesAllLanguages(t *testing.T) {
	keys := []string{"expiry_soon", "expired", "quota_warn", "quota_over", "restored", "link_rotated", "device_removed", "device_removed_name", "awg_reconfig", "tg_key_changed", "device_limit", "incident_all_down", "incident_template_2", "incident_template_3", "incident_fixed", "incident_key_down", "incident_key_down_no_alt", "incident_key_down_name", "incident_key_down_fixed", "incident_primary_down", "torrent"}
	e := newUserEnv(t)
	ctx := e.ctxAs(e.addAdmin("adm_h", "Helper", store.RoleHelper))
	all, err := e.svc.UserNoticeSamples(ctx, "")
	if err != nil || len(all) != len(keys)*len(userNoticeLangs) {
		t.Fatalf("all: %d, %v", len(all), err)
	}
	for i, got := range all {
		lang, key := userNoticeLangs[i/len(keys)], keys[i%len(keys)]
		if got.Lang != lang || got.Kind != key || got.Text == "" {
			t.Errorf("%d: %+v, want %s %s", i, got, lang, key)
		}
	}
	one, err := e.svc.UserNoticeSamples(ctx, "zh")
	if err != nil || len(one) != len(keys) {
		t.Fatalf("zh: %d, %v", len(one), err)
	}
	for i, got := range one {
		if got.Lang != "zh" || got.Kind != keys[i] || got.Text != all[2*len(keys)+i].Text {
			t.Errorf("zh %d: %+v", i, got)
		}
	}
	if _, err := e.svc.UserNoticeSamples(ctx, "de"); connectCode(err) != connect.CodeInvalidArgument {
		t.Errorf("de: %v", err)
	}
	if _, err := e.svc.UserNoticeSamples(context.Background(), ""); connectCode(err) != connect.CodeUnauthenticated {
		t.Errorf("no admin: %v", err)
	}
}

// The retention is the owner's setting (30 days until set): what finished before it goes, an unfinished Telegram row never.
func TestPurgeUserJournalFollowsTheSetting(t *testing.T) {
	e := newUserEnv(t)
	ctx := context.Background()
	e.addUser("u1")
	now := e.clk.now()
	for id, row := range map[string]struct {
		done     time.Duration
		finished bool
	}{"a-10d": {10 * 24 * time.Hour, true}, "a-40d": {40 * 24 * time.Hour, true}, "unfinished-40d": {40 * 24 * time.Hour, false}} {
		done, result := int64(0), ""
		if row.finished {
			done, result = now.Add(-row.done).Unix(), "sent"
		}
		if _, err := e.st.W.Exec(`INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, done_at, result)
			VALUES (?, 'u1', 'expired', ?, '{}', 0, 1, ?, 1, ?, ?)`, id, id, now.Add(-row.done).Unix(), done, result); err != nil {
			t.Fatal(err)
		}
	}
	left := func() (ids []string) {
		rows, err := e.st.R.Query(`SELECT id FROM user_notice ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		return ids
	}
	if more, err := e.svc.PurgeUserJournal(ctx); err != nil || more {
		t.Fatal(more, err)
	}
	if got := left(); len(got) != 2 || got[0] != "a-10d" || got[1] != "unfinished-40d" {
		t.Fatalf("30 days: %v", got)
	}
	if err := e.st.SetUserNotifySetting(ctx, store.UserJournalSettingKey, `{"days":7}`); err != nil {
		t.Fatal(err)
	}
	if more, err := e.svc.PurgeUserJournal(ctx); err != nil || more {
		t.Fatal(more, err)
	}
	if got := left(); len(got) != 1 || got[0] != "unfinished-40d" {
		t.Fatalf("7 days: %v", got)
	}
}
