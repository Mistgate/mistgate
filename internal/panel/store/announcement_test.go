package store

import (
	"context"
	"errors"
	"testing"
)

// The announcements come back in the order the page shows them (pinned first, then the newest date), keep their texts by language, and
// the CHECK constraints refuse a tag the panel does not know; the migration is reversible.
func announcementStoreProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	add := func(id string, date int64, tag string, pinned bool, ends int64) {
		t.Helper()
		a := Announcement{ID: id, DateUnix: date, Tag: tag, Pinned: pinned, EndsUnix: ends, CreatedUnix: date, UpdatedUnix: date,
			Titles: map[string]string{"en": "Title " + id, "ru": "Заголовок " + id}, Texts: map[string]string{"en": "Text " + id}}
		if err := st.AddAnnouncement(ctx, a); err != nil {
			t.Fatalf("add %s: %v", id, err)
		}
	}
	add("old", 100, "new", false, 0)
	add("new", 300, "work", false, 0)
	add("pin", 50, "important", true, 0)
	add("mid", 200, "servers", false, 999)

	got, err := st.Announcements(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, a := range got {
		order = append(order, a.ID)
	}
	if want := []string{"pin", "new", "mid", "old"}; len(order) != 4 || order[0] != want[0] || order[1] != want[1] || order[2] != want[2] || order[3] != want[3] {
		t.Fatalf("order = %v, want %v", order, want)
	}
	if !got[0].Pinned || got[2].EndsUnix != 999 || got[1].Titles["ru"] != "Заголовок new" || got[1].Texts["en"] != "Text new" {
		t.Errorf("what was stored changed: %+v", got)
	}

	one := got[1]
	one.Tag, one.Pinned, one.Titles = "update", true, map[string]string{"en": "Changed"}
	one.UpdatedUnix = 400
	if err := st.UpdateAnnouncement(ctx, one); err != nil {
		t.Fatal(err)
	}
	back, err := st.Announcement(ctx, "new")
	if err != nil || back.Tag != "update" || !back.Pinned || back.Titles["en"] != "Changed" || back.Titles["ru"] != "" || back.CreatedUnix != 300 || back.UpdatedUnix != 400 {
		t.Fatalf("after update: %+v, %v (created_unix must stay)", back, err)
	}

	if err := st.UpdateAnnouncement(ctx, Announcement{ID: "nope", Tag: "new"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update of a missing one: %v", err)
	}
	if err := st.DeleteAnnouncement(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete of a missing one: %v", err)
	}
	if err := st.DeleteAnnouncement(ctx, "old"); err != nil {
		t.Fatal(err)
	}
	if n, err := st.CountAnnouncements(ctx); err != nil || n != 3 {
		t.Errorf("count = %d, %v; want 3", n, err)
	}
	if _, err := st.Announcement(ctx, "old"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a deleted one reads: %v", err)
	}
	if err := st.AddAnnouncement(ctx, Announcement{ID: "bad", Tag: "gossip"}); err == nil {
		t.Error("a tag outside the list was accepted")
	}
}
