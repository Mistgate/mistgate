//go:build !js

package store

import (
	"context"
	"testing"
	"time"
)

// The idle rule reads last_connected_at, so it has to follow the use of a device: an open session however old, and what the
// device sends. Bytes sent only to the device are not its use, and a wrong clock never moves the time back.
func TestStatsFollowTheUseOfADevice(t *testing.T) {
	s := openTemp(t)
	f := newFleetBatchFixture(t, s, "device_use")
	ctx := context.Background()
	if _, _, err := s.NodeHello(ctx, f.nodeID, 1, HelloInfo{Instance: "instance"}, f.now); err != nil {
		t.Fatal(err)
	}
	// Another protocol than AmneziaWG: a session of it moves nothing else.
	for _, q := range []string{
		`UPDATE profile SET protocol = 'vless' WHERE id = (SELECT profile_id FROM inbound WHERE id = '` + f.inboundID + `')`,
		`UPDATE device_credential SET protocol = 'vless' WHERE id = '` + f.credID + `'`,
		`UPDATE device SET last_seen_at = 0, last_connected_at = 0, created_at = 1 WHERE id = '` + f.deviceID + `'`,
	} {
		if _, err := s.W.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	started := f.now
	open := []FleetSessionRef{{CredID: f.credID, InboundID: f.inboundID, ConnectedAt: started}}
	up := []FleetTraffic{{CredID: f.credID, InboundID: f.inboundID, Up: 1}}
	down := []FleetTraffic{{CredID: f.credID, InboundID: f.inboundID, Down: 1000}}
	const day = 24 * time.Hour
	at := func(d time.Duration) time.Time { return started.Add(d) }
	var seq uint64
	for _, step := range []struct {
		name      string
		now, used time.Time
		sessions  []FleetSessionRef
		traffic   []FleetTraffic
		want      time.Time
	}{
		{"a new session", at(0), at(0), open, nil, at(0)},
		{"the same one within the hour is not written again", at(time.Hour), at(time.Hour), open, nil, at(0)},
		{"nor by bytes sent to the device", at(time.Hour), at(time.Hour), nil, down, at(0)},
		{"it is after the hour", at(time.Hour + time.Second), at(time.Hour + time.Second), open, nil, at(time.Hour + time.Second)},
		{"open for 40 days", at(40 * day), at(40 * day), open, nil, at(40 * day)},
		{"traffic is written at once", at(40*day + time.Minute), at(40*day + time.Minute), nil, up, at(40*day + time.Minute)},
		{"with an open session too", at(40*day + 2*time.Minute), at(40*day + 2*time.Minute), open, up, at(40*day + 2*time.Minute)},
		{"a batch from the future", at(41 * day), at(90 * day), open, nil, at(41 * day)},
		{"a batch without a time", at(42 * day), time.Time{}, open, up, at(42 * day)},
		{"the panel's clock set back", at(10 * day), at(10 * day), open, up, at(42 * day)},
		{"and forward by 40 days", at(82 * day), at(82 * day), open, nil, at(82 * day)},
	} {
		seq++
		out, err := s.IngestStats(ctx, FleetStatsIn{NodeID: f.nodeID, Instance: "instance", Session: 1, Seq: seq, Now: step.now, UsedAt: step.used,
			HourStart: step.now.Unix() / 3600 * 3600, Span: 10 * time.Second, Sessions: step.sessions, Traffic: step.traffic})
		if err != nil || out.Duplicate || out.Skipped+out.OffNode != 0 {
			t.Fatalf("%s: %+v, %v", step.name, out, err)
		}
		if got := queryInt(t, s, `SELECT last_connected_at FROM device WHERE id = ?`, f.deviceID); got != step.want.Unix() {
			t.Errorf("%s: last_connected_at = %d, want %d", step.name, got, step.want.Unix())
		}
		if got := queryInt(t, s, `SELECT last_seen_at FROM device WHERE id = ?`, f.deviceID); got != 0 {
			t.Fatalf("%s: moved last_seen_at to %d", step.name, got)
		}
		counts, err := s.Access().DeviceCounts(ctx, []string{f.userID}, step.now)
		if err != nil || counts[f.userID].Idle != 0 {
			t.Errorf("%s: a device in use is idle (%+v, %v)", step.name, counts[f.userID], err)
		}
	}
}
