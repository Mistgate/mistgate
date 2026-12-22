package subs

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/instance"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The reads made under a cache lock end on their own: on a Worker the request's context has no end, and a read that never
// answers would keep the lock that every other request waits for.
func TestReadsUnderACacheLockHaveADeadline(t *testing.T) {
	var brand, announcements bool
	c := &common{cfg: Config{
		Now: time.Now, BrandTTL: time.Second,
		Brand: func(ctx context.Context) (instance.Settings, error) {
			_, brand = ctx.Deadline()
			return instance.Defaults(), nil
		},
		Announcements: func(ctx context.Context) ([]store.Announcement, error) {
			_, announcements = ctx.Deadline()
			return nil, nil
		},
	}}
	c.brand(context.Background())
	c.announcements(context.Background(), "en", time.Now())
	if !brand || !announcements {
		t.Fatalf("deadline on the brand read: %v, on the announcements read: %v", brand, announcements)
	}
}

// A read that failed is not tried again by every request that waited for it: for a moment they go on with what is known.
func TestAFailedReadUnderACacheLockIsNotRepeatedAtOnce(t *testing.T) {
	now := time.Unix(1_790_000_000, 0)
	brands, feeds := 0, 0
	broken := errors.New("no answer")
	c := &common{cfg: Config{
		Title: "Example", Log: slog.New(slog.DiscardHandler), BrandTTL: time.Second,
		Now:           func() time.Time { return now },
		Brand:         func(context.Context) (instance.Settings, error) { brands++; return instance.Settings{}, broken },
		Announcements: func(context.Context) ([]store.Announcement, error) { feeds++; return nil, broken },
	}}
	ask := func() {
		for range 5 {
			if v := c.brand(context.Background()); v.BrandHead != "Example" {
				t.Fatalf("brand while the read fails: %+v", v)
			}
			c.announcements(context.Background(), "en", now)
		}
	}
	ask()
	if brands != 1 || feeds != 1 {
		t.Fatalf("5 requests read the brand %d times and the announcements %d times", brands, feeds)
	}
	now = now.Add(lockedReadRetry)
	ask()
	if brands != 2 || feeds != 2 {
		t.Fatalf("after the pause: %d and %d reads, want one more of each", brands, feeds)
	}
}

// A request whose client left does not fail the read that everyone else waits for.
func TestAReadUnderACacheLockOutlivesItsRequest(t *testing.T) {
	good := instance.Defaults()
	good.BrandHead = "Owner"
	c := &common{cfg: Config{Title: "Example", Log: slog.New(slog.DiscardHandler), Now: time.Now, BrandTTL: time.Second,
		Brand: func(ctx context.Context) (instance.Settings, error) { return good, ctx.Err() },
		Announcements: func(ctx context.Context) ([]store.Announcement, error) {
			return []store.Announcement{{ID: "ann_1", Titles: map[string]string{"en": "News"}, Texts: map[string]string{"en": "text"}}}, ctx.Err()
		}}}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if v := c.brand(gone); v.BrandHead != "Owner" {
		t.Errorf("brand: %+v", v)
	}
	if a := c.announcements(gone, "en", time.Now()); len(a) != 1 {
		t.Errorf("announcements: %+v", a)
	}
}
