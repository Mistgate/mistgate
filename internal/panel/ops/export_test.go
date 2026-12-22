//go:build !js

package ops

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// An event that arrived late, with an old time, does not end the export of the events before it.
func TestExportGoesPastALateEvent(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC().Truncate(time.Second)
	for i := range 10 {
		if err := st.InsertEvent(ctx, store.EventRow{Time: now.Add(-time.Duration(20-i) * time.Hour / 2), Severity: 2, Code: "fresh", Source: "panel"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.InsertEvent(ctx, store.EventRow{Time: now.Add(-48 * time.Hour), Severity: 1, Code: "late", Source: "agent"}); err != nil {
		t.Fatal(err)
	}
	w := &exportWriter{ctx: ctx, scrub: NewScrubber(nil)}
	s := &Service{cfg: Config{Store: st}}
	if err := s.exportEvents(ctx, w, now.Add(-24*time.Hour), now); err != nil {
		t.Fatal(err)
	}
	if w.rows != 10 {
		t.Fatalf("the last 24 hours have 10 events, the export has %d", w.rows)
	}
}
