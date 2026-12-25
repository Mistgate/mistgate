//go:build !js

package store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"
)

func TestIdleDeviceCountsUseLastSeenOrConnectionThenCreationAndCanBeDisabled(t *testing.T) {
	ctx := context.Background()
	s := linkFixture(t, "usr_l")
	for n := 1; n <= 4; n++ {
		if _, err := ensureHWID(ctx, s, "usr_l", n, 0); err != nil {
			t.Fatal(err)
		}
	}
	deviceID := func(n int) string {
		t.Helper()
		var id string
		if err := s.R.QueryRowContext(ctx, `SELECT id FROM device WHERE user_id = ? AND hwid_hash = ?`, "usr_l", hwidOf("usr_l", n)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ids := []string{deviceID(1), deviceID(2), deviceID(3), deviceID(4)}
	if _, err := s.W.ExecContext(ctx, `UPDATE device SET last_seen_at = ? WHERE id = ?`, unix(linkNow.Add(-29*24*time.Hour)), ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.W.ExecContext(ctx, `UPDATE device SET last_seen_at = ? WHERE id = ?`, unix(linkNow.Add(-31*24*time.Hour)), ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.W.ExecContext(ctx, `UPDATE device SET last_seen_at = 0, created_at = ? WHERE id = ?`, unix(linkNow.Add(-31*24*time.Hour)), ids[2]); err != nil {
		t.Fatal(err)
	}
	// A link device that tunnels but never refetches: its last fetch is old, its last node session is not.
	if _, err := s.W.ExecContext(ctx, `UPDATE device SET last_seen_at = ?, last_connected_at = ? WHERE id = ?`,
		unix(linkNow.Add(-40*24*time.Hour)), unix(linkNow.Add(-2*time.Hour)), ids[3]); err != nil {
		t.Fatal(err)
	}
	var configured string
	if err := s.R.QueryRowContext(ctx, `SELECT v FROM setting WHERE k = ?`, SettingDeviceIdleAfterDays).Scan(&configured); err != nil || configured != "30" {
		t.Fatalf("migrated idle setting = %q, %v; want 30 days", configured, err)
	}
	counts, err := s.Access().DeviceCounts(ctx, []string{"usr_l"}, linkNow)
	if err != nil || counts["usr_l"] != (AccessDeviceCounts{Used: 2, Idle: 2}) {
		t.Fatalf("29/31 day, never-connected and tunnel-only counts = %+v, %v", counts["usr_l"], err)
	}
	devices, err := s.Access().Devices(ctx, "usr_l", linkNow)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]AccessDevice{}
	for _, d := range devices {
		byID[d.ID] = d
	}
	if byID[ids[0]].Idle || !byID[ids[1]].Idle || !byID[ids[2]].Idle || byID[ids[3]].Idle {
		t.Fatalf("idle flags: 29d=%v 31d=%v never=%v tunnel-only=%v", byID[ids[0]].Idle, byID[ids[1]].Idle, byID[ids[2]].Idle, byID[ids[3]].Idle)
	}
	wantIdleSince := linkNow.Add(-24 * time.Hour)
	if !byID[ids[1]].IdleSinceAt.Equal(wantIdleSince) || !byID[ids[2]].IdleSinceAt.Equal(wantIdleSince) {
		t.Fatalf("idle since: 31d=%v never=%v, want %v", byID[ids[1]].IdleSinceAt, byID[ids[2]].IdleSinceAt, wantIdleSince)
	}
	if err := s.SetSettings(ctx, map[string]string{SettingDeviceIdleAfterDays: "0"}); err != nil {
		t.Fatal(err)
	}
	counts, err = s.Access().DeviceCounts(ctx, []string{"usr_l"}, linkNow)
	if err != nil || counts["usr_l"] != (AccessDeviceCounts{Used: 4, Idle: 0}) {
		t.Fatalf("disabled idle counts = %+v, %v", counts["usr_l"], err)
	}
}

func TestIdleEdge(t *testing.T) {
	s := openTemp(t)
	checkIdleEdge(t, s, func(tag string, now time.Time) error {
		return s.Access().AddTrustTunnelKey(context.Background(), ttKeyAdd("usr_bob", tag, 1), now)
	})
}

// An idle device comes back between the count and the write that rests on it: the count is repeated in the write.
func TestIdleDeviceUsedAgainBeforeAKeyIsWritten(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		add  func(s *Store, profile string) error
	}{
		{"AmneziaWG", func(s *Store, profile string) error {
			_, err := s.Access().AddAWGDevice(ctx, AWGDeviceAdd{Device: AccessDevice{ID: "dev_new", UserID: "usr_l"}, ProfileID: profile, MaxIdx: 8, Limit: 1}, linkNow, awgIssueFor("new"))
			return err
		}},
		{"TrustTunnel", func(s *Store, _ string) error {
			return s.Access().AddTrustTunnelKey(ctx, ttKeyAdd("usr_l", "new", 1), linkNow)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := linkFixture(t, "usr_l")
			profile, _ := awgNet(t, s, "back")
			if _, err := ensureHWID(ctx, s, "usr_l", 1, 1); err != nil {
				t.Fatal(err)
			}
			silence(t, s, "dev_h01", idleSeenAt)
			tx, err := s.W.BeginTx(ctx, nil) // holds the only write connection
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.ExecContext(ctx, `UPDATE device SET last_seen_at = ? WHERE id = 'dev_h01'`, linkNow.Unix()); err != nil {
				t.Fatal(err)
			}
			waits, done := s.W.Stats().WaitCount, make(chan error, 1)
			go func() { done <- tc.add(s, profile) }()
			for s.W.Stats().WaitCount == waits { // until it has counted and wants to write
				select {
				case err := <-done:
					t.Fatalf("the key did not wait to be written: %v", err)
				case <-time.After(time.Millisecond):
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			var limit *AccessLimitError
			if err := <-done; !errors.As(err, &limit) || limit.Used != 1 {
				t.Fatalf("a key for the place that was taken again: %v, want a limit error with 1 used", err)
			}
		})
	}
}

// A device that is idle gets no place back while others hold them all; one second earlier it still has its own.
func TestIdleLinkDeviceReturnsToATakenPlace(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		hash []byte // of the device that was silent; nil is the shared one, which the first app with a HWID takes over
	}{{"its own device", hwidOf("usr_l", 1)}, {"the shared device", nil}} {
		t.Run(tc.name, func(t *testing.T) {
			s := linkFixture(t, "usr_l")
			if _, err := s.Access().EnsureLinkDevice(ctx, linkDevice("usr_l", "old", tc.hash), 1, linkNow, linkCreds("old", "usr_l")); err != nil {
				t.Fatal(err)
			}
			edge := linkNow.Add(DefaultDeviceIdleAfterDays * 24 * time.Hour)
			if err := s.Access().AddTrustTunnelKey(ctx, ttKeyAdd("usr_l", "key", 2), edge.Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			back := func(now time.Time) (LinkDeviceResult, error) {
				return s.Access().EnsureLinkDevice(ctx, linkDevice("usr_l", "new", hwidOf("usr_l", 1)), 1, now, linkCreds("new", "usr_l"))
			}
			var limit *AccessLimitError
			if _, err := back(edge); !errors.As(err, &limit) || !limit.WasIdle || limit.Used != 1 {
				t.Fatalf("the idle device came back: %v, want a limit error that says it was idle", err)
			}
			if got, err := back(edge.Add(-time.Second)); err != nil || got.Born || len(got.Added) != 0 {
				t.Fatalf("a second before it is idle: %+v, %v", got, err)
			}
		})
	}
}

// The time is a parameter, never a part of a text: a text per second would fill the caches of prepared statements, which
// evict nothing, and the statements that come after it would be parsed on every call.
func TestStatementTextsDoNotChangeWithTheClock(t *testing.T) {
	ctx := context.Background()
	f := newParkFixture(t)
	a := f.s.Access()
	const limit = 50
	var seq uint64
	for _, c := range []struct {
		name string
		do   func(n int, now time.Time) error
	}{
		{"a report of a node", func(n int, now time.Time) error {
			seq++
			out, err := f.s.IngestStats(ctx, FleetStatsIn{NodeID: f.nodeID, Instance: "instance", Session: 1, Seq: seq, Now: now, HourStart: now.Unix() / 3600 * 3600,
				Traffic: []FleetTraffic{{CredID: f.idleCred, InboundID: f.inboundID, Down: 1}}})
			if err == nil && len(out.Refs) != 1 {
				err = fmt.Errorf("the report met %d keys, want 1", len(out.Refs))
			}
			return err
		}},
		{"a read of the subscription", func(n int, now time.Time) error {
			_, err := a.SubscriptionData(ctx, f.userID, f.now, true, now, []byte{1})
			return err
		}},
		{"the pass that parks", func(n int, now time.Time) error {
			_, err := a.ParkIdleDevices(ctx, now)
			return err
		}},
		{"a new device", func(n int, now time.Time) error {
			tag := fmt.Sprintf("new%d", n)
			got, err := a.EnsureLinkDevice(ctx, linkDevice(f.userID, tag, hwidOf(f.userID, n)), limit, now, linkCreds(tag, f.userID))
			if err == nil && !got.Born {
				err = fmt.Errorf("no device was born: %+v", got)
			}
			return err
		}},
		{"a new device of the client API", func(n int, now time.Time) error {
			tag := fmt.Sprintf("enrol%d", n)
			dev := linkDevice(f.userID, tag, hwidOf(f.userID, 10+n))
			dev.KeyHash, dev.EnrolTokenHash = HWIDHash("key", tag), HWIDHash("token", tag)
			_, err := a.EnrolLinkDevice(ctx, dev, limit, now, linkCreds(tag, f.userID))
			return err
		}},
		{"a new AmneziaWG key", func(n int, now time.Time) error {
			tag := fmt.Sprintf("awg%d", n)
			_, err := a.AddAWGDevice(ctx, AWGDeviceAdd{Device: AccessDevice{ID: "dev_" + tag, UserID: f.userID}, ProfileID: f.profileID, MaxIdx: 8, Limit: limit}, now, awgIssueFor(tag))
			return err
		}},
		{"a new AmneziaWG peer of a link device", func(n int, now time.Time) error {
			tag := fmt.Sprintf("peer%d", n)
			got, err := a.EnsureLinkAWGCreds(ctx, linkDevice(f.userID, tag, hwidOf(f.userID, 20+n)), limit, now, []AWGImplicitWant{{ProfileID: f.profileID, MaxIdx: 8, Issue: awgIssueFor(tag)}})
			if err == nil && len(got.Added) != 1 {
				err = fmt.Errorf("%d peers were added, want 1", len(got.Added))
			}
			return err
		}},
		{"a new TrustTunnel key", func(n int, now time.Time) error {
			if err := a.AddTrustTunnelKey(ctx, ttKeyAdd(f.userID, fmt.Sprintf("tt%d", n), limit), now); err != nil {
				return err
			}
			_, err := a.RevokeTrustTunnelKey(ctx, f.userID, now)
			return err
		}},
	} {
		cached := map[string]bool{}
		for n := range 2 {
			if err := c.do(n, f.now.Add(time.Duration(n)*time.Minute)); err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			for _, text := range f.s.cachedTexts() {
				if n == 1 && !cached[text] {
					t.Errorf("%s a minute later is a new text: %.200s", c.name, text)
				}
				cached[text] = true
			}
		}
		if len(cached) == 0 {
			t.Fatalf("%s: nothing is cached", c.name)
		}
	}
}

// cachedTexts lists the texts of every prepared statement the store keeps.
func (s *Store) cachedTexts() []string {
	out := slices.Collect(maps.Keys(s.writeStmtCache.statements))
	for _, rd := range s.readers {
		out = slices.AppendSeq(out, maps.Keys(rd.stmts))
	}
	return out
}
