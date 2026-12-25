//go:build !js

package store

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const parkDay = 24 * time.Hour

// parkFixture is a person with the limit of one place and two devices of the same VLESS server: the first is in use, the
// second was last used 31 days ago. The node is heard all the time, and the limit refuses.
type parkFixture struct {
	fleetBatchFixture
	t         *testing.T
	s         *Store
	idle      string
	idleCred  string
	profileID string
}

func newParkFixture(t *testing.T) parkFixture {
	t.Helper()
	s := openTemp(t)
	f := parkFixture{fleetBatchFixture: newFleetBatchFixture(t, s, "park"), t: t, s: s, idle: "dev_idle", idleCred: "crd_idle", profileID: "prf_park"}
	if _, _, err := s.NodeHello(t.Context(), f.nodeID, 1, HelloInfo{Instance: "instance"}, f.now); err != nil {
		t.Fatal(err)
	}
	f.sql(`UPDATE profile SET protocol = 'vless'`)
	f.sql(`UPDATE device_credential SET protocol = 'vless'`)
	f.sql(`UPDATE user SET device_limit = 1`)
	f.sql(`UPDATE inbound SET enabled_at = 0`)
	f.sql(`UPDATE node SET stats_at = ?`, f.ago(0))
	f.sql(`UPDATE device SET created_at = 1, last_connected_at = ?`, f.ago(0))
	f.sql(`INSERT INTO device (id, user_id, hwid_hash, first_seen_at, last_seen_at, created_at, last_connected_at) VALUES (?, ?, x'01', 0, 0, 1, ?)`,
		f.idle, f.userID, f.ago(31*parkDay))
	f.sql(`INSERT INTO device_credential (id, device_id, user_id, protocol, secret_enc, data_json, created_at) VALUES (?, ?, ?, 'vless', x'01', '{}', 1)`,
		f.idleCred, f.idle, f.userID)
	f.set(SettingLinkDeviceLimit, LinkModeEnforce)
	return f
}

func (f parkFixture) ago(d time.Duration) int64 { return f.now.Add(-d).Unix() }

func (f parkFixture) sql(q string, args ...any) {
	f.t.Helper()
	if _, err := f.s.W.ExecContext(context.Background(), q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f parkFixture) set(k, v string) {
	f.t.Helper()
	f.sql(`INSERT INTO setting (k, v) VALUES (?, ?) ON CONFLICT (k) DO UPDATE SET v = excluded.v`, k, v)
}

// secondNode gives the person another server with the same keys on a node that was never heard.
func (f parkFixture) secondNode() {
	f.t.Helper()
	if _, err := f.s.CreateEnrollment(f.t.Context(), &NodeRow{ID: "nod_two", Name: "two", Address: "two.example.com"}, "", []byte("two-token"), "adm_test", f.now, f.now.Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
	if err := f.s.Access().CreateInbound(f.t.Context(), AccessInbound{ID: "inb_two", ProfileID: f.profileID, NodeID: "nod_two", Enabled: true, CreatedAt: time.Unix(1, 0)}); err != nil {
		f.t.Fatal(err)
	}
	f.sql(`UPDATE node SET state = 'active' WHERE id = 'nod_two'`)
	f.sql(`DELETE FROM user_group_disabled_node`) // a new node is off for the groups that are there
}

// parked runs the rule and says which devices are parked, after it checked that the node gets the keys of all the others.
func (f parkFixture) parked(now time.Time) []string {
	f.t.Helper()
	before := f.parkedRows()
	n, err := f.s.Access().ParkIdleDevices(f.t.Context(), now)
	if err != nil {
		f.t.Fatal(err)
	}
	after := f.parkedRows()
	if want := map[bool]int{true: 0, false: 1}[slices.Equal(before, after)]; n != want {
		f.t.Errorf("%d devices reported as changed, want %d (%v -> %v)", n, want, before, after)
	}
	if again, err := f.s.Access().ParkIdleDevices(f.t.Context(), now); err != nil || again != 0 {
		f.t.Errorf("a repeat changed %d devices (%v)", again, err)
	}
	return after
}

func (f parkFixture) parkedRows() (out []string) {
	f.t.Helper()
	rows, err := f.s.R.QueryContext(f.t.Context(), `SELECT id FROM device WHERE parked_at <> 0 ORDER BY id`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, id)
	}
	return out
}

func (f parkFixture) served() (out []string) {
	f.t.Helper()
	creds, err := f.s.Access().DesiredCreds(f.t.Context(), f.nodeID)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, c := range creds {
		out = append(out, c.DeviceID)
	}
	slices.Sort(out)
	return out
}

// Every condition of the rule by itself: each case changes one thing of a person whose idle device would be parked.
func TestParkIdleDevicesConditions(t *testing.T) {
	awg := []string{`UPDATE profile SET protocol = 'awg'`, `UPDATE device_credential SET protocol = 'awg'`}
	heardAWG := append(slices.Clone(awg), `INSERT INTO inbound_traffic (inbound_id, used_at) VALUES ('inb_park', {now})`)
	for _, tc := range []struct {
		name string
		sql  []string
		two  bool // with a second node, never heard
		park bool
	}{
		{name: "every place is taken", park: true},
		{name: "strict", sql: []string{`UPDATE setting SET v = 'strict' WHERE k = 'link_device_limit'`}, park: true},
		{name: "only counting", sql: []string{`UPDATE setting SET v = 'track' WHERE k = 'link_device_limit'`}},
		{name: "a panel without the setting only counts", sql: []string{`DELETE FROM setting WHERE k = 'link_device_limit'`}},
		{name: "no idle term", sql: []string{`UPDATE setting SET v = '0' WHERE k = 'device_idle_after_days'`}},
		{name: "a longer idle term", sql: []string{`UPDATE setting SET v = '60' WHERE k = 'device_idle_after_days'`}},
		{name: "the devices in the places are idle too", sql: []string{`UPDATE device SET last_connected_at = {now} - 31 * 86400`}},
		{name: "a free place", sql: []string{`UPDATE user SET device_limit = 2`}},
		{name: "used within the term", sql: []string{`UPDATE device SET last_connected_at = {now} - 29 * 86400 WHERE id = 'dev_idle'`}},
		{name: "fetched within the term", sql: []string{`UPDATE device SET last_seen_at = {now} - 29 * 86400 WHERE id = 'dev_idle'`}},
		{name: "a try is not a use", sql: []string{`UPDATE device SET last_try_at = {now} WHERE id = 'dev_idle'`}, park: true},
		{name: "a Telegram key", sql: []string{`UPDATE device_credential SET protocol = 'mtproto' WHERE id = 'crd_idle'`}},
		{name: "a removed device", sql: []string{`UPDATE device SET revoked_at = 1 WHERE id = 'dev_idle'`}},

		{name: "the node is silent now", sql: []string{`UPDATE node SET stats_at = {now} - 601`}},
		{name: "a short pause of the node", sql: []string{`UPDATE node SET stats_at = {now} - 600`}, park: true},
		{name: "a report from before the clock was set back", sql: []string{`UPDATE node SET stats_at = {now} + 86400`}},
		{name: "a gap less than a day ago", sql: []string{`UPDATE node SET stats_gap_at = {now} - 86399`}},
		{name: "a gap a day ago", sql: []string{`UPDATE node SET stats_gap_at = {now} - 86400`}, park: true},
		{name: "a long gap within the term", sql: []string{`UPDATE node SET stats_blind_at = {now} - 30 * 86400 + 1`}},
		{name: "a long gap before the term", sql: []string{`UPDATE node SET stats_blind_at = {now} - 30 * 86400`}, park: true},
		{name: "a server switched on less than a day ago", sql: []string{`UPDATE inbound SET enabled_at = {now} - 86399`}},

		{name: "AmneziaWG nobody was seen on", sql: awg},
		{name: "AmneziaWG with traffic", sql: heardAWG, park: true},
		{name: "AmneziaWG without traffic for three days", sql: append(slices.Clone(heardAWG), `UPDATE inbound_traffic SET used_at = used_at - 3 * 86400 - 1`)},
		{name: "AmneziaWG unseen within the term", sql: append(slices.Clone(heardAWG), `UPDATE inbound_traffic SET blind_at = {now} - 30 * 86400 + 1`)},

		{name: "another node of the person is silent", two: true},
		{name: "that node is retired", two: true, sql: []string{`UPDATE node SET state = 'retired' WHERE id = 'nod_two'`}, park: true},
		{name: "that node never joined", two: true, sql: []string{`UPDATE node SET state = 'pending' WHERE id = 'nod_two'`}, park: true},
		{name: "its server is switched off", two: true, sql: []string{`UPDATE inbound SET enabled = 0 WHERE id = 'inb_two'`}, park: true},
		{name: "the person's group does not get it", two: true, sql: []string{`INSERT INTO user_group_disabled_node (group_id, node_id) VALUES ('grp_park', 'nod_two')`}, park: true},
		{name: "the person is not given it", two: true, sql: []string{`UPDATE user SET all_nodes = 0`, `INSERT INTO user_node (user_id, node_id) VALUES ('usr_park', 'nod_park')`}, park: true},
		{name: "the person is given it by name", two: true, sql: []string{`UPDATE user SET all_nodes = 0`, `INSERT INTO user_node (user_id, node_id) VALUES ('usr_park', 'nod_park'), ('usr_park', 'nod_two')`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newParkFixture(t)
			if tc.two {
				f.secondNode()
			}
			for _, q := range tc.sql {
				f.sql(replaceNow(q, f.now))
			}
			got := f.parked(f.now)
			if want := tc.park; slices.Equal(got, []string{f.idle}) != want || !want && len(got) != 0 {
				t.Fatalf("parked %v, want the idle device parked: %v", got, want)
			}
			if tc.park && !slices.Equal(f.served(), []string{f.deviceID}) {
				t.Errorf("the node gets the keys of %v, want only %s", f.served(), f.deviceID)
			}
		})
	}
}

// replaceNow puts the time of the test into a statement.
func replaceNow(q string, now time.Time) string {
	return strings.ReplaceAll(q, "{now}", strconv.FormatInt(now.Unix(), 10))
}

// A parked device is released as soon as one of the conditions of the person ends, and not by a node that falls silent.
func TestParkedDeviceIsReleased(t *testing.T) {
	for _, tc := range []struct {
		name, sql string
		stays     bool
	}{
		{name: "the limit was raised", sql: `UPDATE user SET device_limit = 2`},
		{name: "the other device was removed", sql: `UPDATE device SET revoked_at = 1 WHERE id = 'dev_park'`},
		{name: "the other device fell silent", sql: `UPDATE device SET last_connected_at = 1 WHERE id = 'dev_park'`},
		{name: "the mode only counts", sql: `UPDATE setting SET v = 'track' WHERE k = 'link_device_limit'`},
		{name: "the idle term is off", sql: `UPDATE setting SET v = '0' WHERE k = 'device_idle_after_days'`},
		{name: "it was used", sql: `UPDATE device SET last_connected_at = {now} WHERE id = 'dev_idle'`},
		{name: "a node fell silent", sql: `UPDATE node SET stats_at = 1`, stays: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newParkFixture(t)
			if got := f.parked(f.now); !slices.Equal(got, []string{f.idle}) {
				t.Fatalf("parked %v", got)
			}
			f.sql(replaceNow(tc.sql, f.now))
			if got := f.parked(f.now); (len(got) == 1) != tc.stays {
				t.Fatalf("parked %v, want it to stay: %v", got, tc.stays)
			}
			if n := queryInt(t, f.s, `SELECT count(*) FROM device_credential WHERE id = ? AND revoked_at IS NULL`, f.idleCred); n != 1 {
				t.Fatal("the key is gone")
			}
			if !tc.stays && !slices.Contains(f.served(), f.idle) {
				t.Errorf("the node gets the keys of %v, want %s too", f.served(), f.idle)
			}
		})
	}
}

// report is a statistics batch at now. heard says that the node reported all the time since the last one.
func (f parkFixture) report(seq uint64, now time.Time, heard, cut bool, traffic []FleetTraffic, creds ...string) FleetStatsOut {
	f.t.Helper()
	if heard {
		f.sql(`UPDATE node SET stats_at = ? WHERE id = ?`, now.Add(-10*time.Second).Unix(), f.nodeID)
	}
	in := FleetStatsIn{NodeID: f.nodeID, Instance: "instance", Session: 1, Seq: seq, Now: now, UsedAt: now, HourStart: now.Unix() / 3600 * 3600,
		Span: 10 * time.Second, Traffic: traffic, SessionsCut: cut}
	for _, id := range creds {
		in.Sessions = append(in.Sessions, FleetSessionRef{CredID: id, InboundID: f.inboundID, ConnectedAt: f.now})
	}
	out, err := f.s.IngestStats(f.t.Context(), in)
	if err != nil || out.Duplicate || out.Skipped+out.OffNode != 0 {
		f.t.Fatalf("report: %+v, %v", out, err)
	}
	return out
}

// How long the silence of a node is not believed after what it missed. The first device stays connected all the time.
func TestSilenceAfterAGapIsNotBelieved(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start string // the state before the report
		jump  time.Duration
		cut   bool
		wait  time.Duration
	}{
		{name: "the first report ever", start: `UPDATE node SET stats_at = 0`, wait: parkDay},
		{name: "away for five minutes", jump: 5 * time.Minute},
		{name: "away for an hour", jump: time.Hour, wait: parkDay},
		{name: "away for two days", jump: 2 * parkDay, wait: 30 * parkDay},
		{name: "away for 40 days, or the panel's clock moved forward", jump: 40 * parkDay, wait: 30 * parkDay},
		{name: "a list of connections that was cut", jump: time.Minute, cut: true, wait: 30 * parkDay},
		{name: "a gap of the time before the clock was set back", start: `UPDATE node SET stats_blind_at = {now} + 90 * 86400`, wait: 30 * parkDay},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newParkFixture(t)
			if tc.start != "" {
				f.sql(replaceNow(tc.start, f.now))
			}
			back := f.now.Add(tc.jump)
			f.report(1, back, false, tc.cut, nil, f.credID)
			if got := f.parked(back); (len(got) == 1) != (tc.wait == 0) {
				t.Fatalf("at once: parked %v", got)
			}
			if tc.wait == 0 {
				return
			}
			f.report(2, back.Add(tc.wait-time.Second), true, false, nil, f.credID)
			if got := f.parked(back.Add(tc.wait - time.Second)); len(got) != 0 {
				t.Fatalf("a second before the wait is over: parked %v", got)
			}
			f.report(3, back.Add(tc.wait), true, false, nil, f.credID)
			if got := f.parked(back.Add(tc.wait)); !slices.Equal(got, []string{f.idle}) {
				t.Fatalf("after the wait: parked %v", got)
			}
		})
	}
}

// The panel before this version kept the start of a connection as the last use of a device: a router that was connected for 40 days
// and was switched off ten days before the update looks unused for 40 days, and link_hour has forgotten it. Nobody is parked
// before a whole idle term of this version's own reports.
func TestUpdateBelievesNoSilenceFromBefore(t *testing.T) {
	f := newParkFixture(t)
	p := providerOf(t, f.s)
	if _, err := p.DownTo(t.Context(), 186); err != nil {
		t.Fatal(err)
	}
	start := time.Now().Truncate(time.Second)
	f.sql(`UPDATE device SET last_connected_at = ? WHERE id = ?`, start.Add(-40*parkDay).Unix(), f.idle)
	if _, err := p.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		after time.Duration
		park  bool
	}{{after: time.Minute}, {after: parkDay + time.Hour}, {after: 30*parkDay - time.Hour}, {after: 30*parkDay + time.Hour, park: true}} {
		at := start.Add(tc.after)
		f.report(uint64(i+1), at, i > 0, false, nil, f.credID)
		if got := f.parked(at); (len(got) == 1) != tc.park {
			t.Fatalf("%v after the update: parked %v, want %v", tc.after, got, tc.park)
		}
	}
}

// The panel's clock set back by 40 days: the times of use are ahead, so nobody is idle, and the node is not believed.
func TestClockSetBackParksNobody(t *testing.T) {
	f := newParkFixture(t)
	back := f.now.Add(-40 * parkDay)
	f.report(1, back, false, false, nil, f.credID)
	f.sql(`UPDATE device SET last_connected_at = 1 WHERE id = ?`, f.idle) // idle by any clock
	if got := f.parked(back); len(got) != 0 {
		t.Fatalf("parked %v", got)
	}
}

// AmneziaWG: a node that cannot read its interface reports no traffic and no connection, as if nobody used it.
func TestUnreadAmneziaWGParksNobody(t *testing.T) {
	f := newParkFixture(t)
	f.sql(`UPDATE profile SET protocol = 'awg'`)
	f.sql(`UPDATE device_credential SET protocol = 'awg'`)
	up := []FleetTraffic{{CredID: f.credID, InboundID: f.inboundID, Up: 1}}
	var seq uint64
	at := func(d time.Duration, traffic []FleetTraffic, want bool, name string) {
		t.Helper()
		seq++
		now := f.now.Add(d)
		f.sql(`UPDATE device SET last_seen_at = ? WHERE id = ?`, now.Unix(), f.deviceID) // it fetches, so the place stays taken
		f.report(seq, now, true, false, traffic)
		if got := f.parked(now); (len(got) == 1) != want {
			t.Fatalf("%s: parked %v, want %v", name, got, want)
		}
	}
	at(0, up, false, "the first traffic after the update")
	for day := 3; day < 30; day += 3 {
		at(time.Duration(day)*parkDay, up, false, "read all the time, within the term")
	}
	at(30*parkDay, up, true, "read for the whole term")
	f.sql(`UPDATE device SET parked_at = 0`)
	at(34*parkDay, nil, false, "not read for four days")
	at(35*parkDay, up, false, "read again")
	at(35*parkDay+time.Minute, []FleetTraffic{{CredID: f.credID, InboundID: f.inboundID, Down: 1}}, false, "bytes to the device prove nothing")
}

// With the shortest term: a device used every day, on a server whose interface cannot be read for six and a half days, and after.
func TestUnreadAmneziaWGWithTheShortestTerm(t *testing.T) {
	f := newParkFixture(t)
	f.set(SettingDeviceIdleAfterDays, "7")
	f.sql(`UPDATE profile SET protocol = 'awg'`)
	f.sql(`UPDATE device_credential SET protocol = 'awg'`)
	f.sql(`INSERT INTO inbound_traffic (inbound_id, used_at) VALUES (?, ?)`, f.inboundID, f.ago(0))
	f.sql(`UPDATE device SET last_connected_at = ? WHERE id = ?`, f.ago(20*time.Hour), f.idle)
	for i, d := range []time.Duration{6*parkDay + 12*time.Hour, 6*parkDay + 13*time.Hour} {
		now := f.now.Add(d)
		f.sql(`UPDATE device SET last_seen_at = ? WHERE id = ?`, now.Unix(), f.deviceID)
		var traffic []FleetTraffic
		if i == 1 { // the interface is read again
			traffic = []FleetTraffic{{CredID: f.credID, InboundID: f.inboundID, Up: 1}}
		}
		f.report(uint64(i+1), now, true, false, traffic)
		if got := f.parked(now); len(got) != 0 {
			t.Fatalf("after %v: parked %v", d, got)
		}
	}
}

func TestTryIsWrittenOnceAnHour(t *testing.T) {
	f := newParkFixture(t)
	for _, tc := range []struct{ at, want time.Duration }{{0, 0}, {59 * time.Minute, 0}, {time.Hour, time.Hour}} {
		if err := f.s.Access().TryDevice(t.Context(), f.idle, f.now.Add(tc.at)); err != nil {
			t.Fatal(err)
		}
		if got := queryInt(t, f.s, `SELECT last_try_at FROM device WHERE id = ?`, f.idle); int64(got) != f.now.Add(tc.want).Unix() {
			t.Errorf("a try after %v: written %d, want %d", tc.at, got, f.now.Add(tc.want).Unix())
		}
	}
}

// Two idle devices and one free place: both have their keys, and the first to connect takes the place from the other.
func TestReturningDeviceTakesThePlace(t *testing.T) {
	f := newParkFixture(t)
	f.sql(`UPDATE device SET last_connected_at = 1 WHERE id = ?`, f.deviceID)
	if got := f.parked(f.now); len(got) != 0 {
		t.Fatalf("a free place: parked %v", got)
	}
	up := []FleetTraffic{{CredID: f.credID, InboundID: f.inboundID, Up: 1}}
	f.set(SettingLinkDeviceLimit, LinkModeTrack)
	if out := f.report(1, f.now, true, false, []FleetTraffic{{CredID: f.credID, InboundID: f.inboundID, Down: 9}}); out.Returned {
		t.Error("only counting: told to park")
	}
	f.set(SettingLinkDeviceLimit, LinkModeEnforce)
	if out := f.report(2, f.now, true, false, []FleetTraffic{{CredID: f.credID, InboundID: f.inboundID, Down: 9}}); out.Returned {
		t.Error("bytes sent to a device are not its return")
	}
	if out := f.report(3, f.now, true, false, up); !out.Returned {
		t.Error("the return of a device by its traffic was not reported")
	}
	if out := f.report(4, f.now, true, false, up, f.credID); out.Returned {
		t.Error("a device in use returned again")
	}
	if got := f.parked(f.now); !slices.Equal(got, []string{f.idle}) {
		t.Fatalf("parked %v", got)
	}
	f.sql(`UPDATE device SET last_connected_at = 1, parked_at = 0`)
	if out := f.report(5, f.now, true, false, nil, f.idleCred); !out.Returned {
		t.Error("the return of a device by its connection was not reported")
	}
}

// A server that is switched on again is waited for like a node that came back; any other change of it is not.
func TestSwitchingAServerOnIsWaitedFor(t *testing.T) {
	f := newParkFixture(t)
	a := f.s.Access()
	was, err := a.Inbound(t.Context(), f.inboundID)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		enabled bool
		at      time.Time
		want    int64
	}{{true, f.now, 0}, {false, f.now, 0}, {true, f.now.Add(time.Hour), f.now.Add(time.Hour).Unix()}} {
		next := was
		next.Enabled = step.enabled
		next.SpecVersion++
		if err := a.UpdateInbound(t.Context(), next, was, true, step.at); err != nil {
			t.Fatal(err)
		}
		if got := queryInt(t, f.s, `SELECT enabled_at FROM inbound WHERE id = ?`, f.inboundID); got != step.want {
			t.Fatalf("enabled_at = %d, want %d", got, step.want)
		}
		was = next
	}
}
