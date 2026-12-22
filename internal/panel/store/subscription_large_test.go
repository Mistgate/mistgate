package store

import (
	"context"
	"testing"
	"time"
)

// One subscription_large event per person and UTC day, in the person's history, whoever asks for it and how often.
func subscriptionLargeProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	day := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		user string
		at   time.Time
	}{
		{"usr_a", day}, {"usr_a", day.Add(24*time.Hour - time.Second)}, {"usr_b", day.Add(time.Hour)}, {"usr_a", day.Add(24 * time.Hour)},
	} {
		if err := st.RecordSubscriptionLarge(ctx, c.user, "mihomo", 20000, true, c.at); err != nil {
			t.Fatal(err)
		}
	}
	for user, want := range map[string]int{"usr_a": 2, "usr_b": 1} {
		got, _, err := st.Events(ctx, EventFilter{UserID: user, Limit: 10})
		if err != nil || len(got) != want {
			t.Fatalf("%s: %d events, %v; want %d", user, len(got), err, want)
		}
		if e := got[0]; e.Code != "subscription_large" || e.Severity != 2 || e.Source != "panel" || e.Params["format"] != "mihomo" || e.Params["bytes"] != "20000" || e.Params["gzip"] != "true" {
			t.Fatalf("event = %+v", e)
		}
	}
}
