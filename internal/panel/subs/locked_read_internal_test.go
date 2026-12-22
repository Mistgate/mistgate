package subs

import (
	"context"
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
