package store

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// silentPortStoreProof runs on SQLite and on D1: the input of the silent-port detector reads only what it counts (key rows, no
// server row, no panel probe key, relay keys apart), the attempts, the host samples and the since of enabled servers of active
// nodes come back right, and the result setting round-trips and is cut at its cap.
func silentPortStoreProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	const hour = int64(3600)
	h2 := int64(1_780_000_000) / hour * hour // the newest closed hour
	h1 := h2 - hour
	from := h1 - 72*hour
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}

	exec(`INSERT INTO node (id, name, address, state, created_at, share_changed_at) VALUES ('nod_sp_a', 'a', '192.0.2.10', 'active', 1, ?)`, h1-10*hour)
	exec(`INSERT INTO node (id, name, address, state, created_at, share_changed_at) VALUES ('nod_sp_b', 'b', '192.0.2.11', 'active', 1, 0)`)
	exec(`INSERT INTO node (id, name, address, state, created_at, share_changed_at) VALUES ('nod_sp_gone', 'gone', '192.0.2.12', 'retired', 1, 0)`)
	exec(`INSERT INTO profile (id, protocol, name, settings_json, created_at, updated_at) VALUES ('prf_sp', 'hysteria2', 'sp', '{}', 1, 1)`)
	for _, in := range []struct {
		id, node         string
		enabled          int
		created, updated int64
	}{
		{"inb_sp_a", "nod_sp_a", 1, h1 - 100*hour, h1 - 30*hour}, // newest of its own times: updated_at
		{"inb_sp_off", "nod_sp_a", 0, 1, 1},                      // disabled: not read
		{"inb_sp_b", "nod_sp_b", 1, h1 - 5*hour, h1 - 90*hour},   // created_at is the newest
		{"inb_sp_gone", "nod_sp_gone", 1, 1, 1},                  // retired node: not read
	} {
		prof := "prf_sp"
		if in.id != "inb_sp_a" {
			prof = fmt.Sprintf("prf_sp_%s", in.id)
			exec(`INSERT INTO profile (id, protocol, name, settings_json, created_at, updated_at) VALUES (?, 'hysteria2', ?, '{}', 1, 1)`, prof, prof)
		}
		exec(`INSERT INTO inbound (id, profile_id, node_id, enabled, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			in.id, prof, in.node, in.enabled, in.created, in.updated)
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_sp', 'sp', 1)`)
	for _, u := range []string{"usr_sp1", "usr_sp2"} {
		exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES (?, ?, 'grp_sp', 1, ?, ?, 1)`,
			u, u, []byte(u), []byte{1})
	}
	for _, d := range [][2]string{{"dev_sp1", "usr_sp1"}, {"dev_sp2", "usr_sp1"}, {"dev_sp3", "usr_sp2"}} {
		exec(`INSERT INTO device (id, user_id, hwid_hash, kind, platform, client, first_seen_at, last_seen_at, created_at)
			VALUES (?, ?, ?, 'link', 'android', 'Happ/3.4.2', 0, 0, 1)`, d[0], d[1], []byte(d[0]))
	}
	exec(`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_sp_entry', 'entry', '192.0.2.13', 'active', 1)`)
	for _, c := range [][5]string{
		{"crd_sp1", "dev_sp1", "usr_sp1", "", ""},
		{"crd_sp2", "dev_sp2", "usr_sp1", "", ""},
		{"crd_sp3", "dev_sp3", "usr_sp2", "", ""},
		{"crd_sp3_relay", "dev_sp3", "usr_sp2", "relay:nod_sp_entry", "rel"}, // dev_sp3's key through a relay
		{"crd_sp2_v6", "dev_sp2", "usr_sp1", "ipv6", ""},                     // dev_sp2's key for the IPv6 entry: still this server
	} {
		profile := "prf_sp"
		if c[4] == "rel" {
			profile = "prf_sp_inb_sp_b"
		}
		exec(`INSERT INTO device_credential (id, device_id, user_id, protocol, profile_id, path, secret_enc, data_json, created_at)
			VALUES (?, ?, ?, 'hysteria2', ?, ?, ?, '{}', 1)`, c[0], c[1], c[2], profile, c[3], []byte{1})
	}
	exec(`INSERT INTO health_probe_cred (inbound_id, cred_id, secret_enc, data_json, created_at) VALUES ('inb_sp_a', 'crd_sp_probe', ?, '{}', 1)`, []byte{1})

	// link_hour rows: node, hour, inbound, cred, connects, online_s, hellos, hellos_foreign, probe_handshakes, stalls, initiations
	for _, r := range []struct {
		node, inbound, cred                                         string
		at, connects, online, hellos, foreign, probe, stalls, inits int64
	}{
		// dev_sp1 on inb_sp_a: served long ago, then in h1 by online_s alone, not in h2
		{"nod_sp_a", "inb_sp_a", "crd_sp1", from + hour, 1, 0, 0, 0, 0, 0, 0},
		{"nod_sp_a", "inb_sp_a", "crd_sp1", h1 - 2*hour, 0, 40, 0, 0, 0, 0, 0},
		{"nod_sp_a", "inb_sp_a", "crd_sp1", h1, 0, 30, 0, 0, 0, 2, 1},
		// dev_sp2 on inb_sp_a: before the window only, plus a row with nothing served in h2 (a stall is an attempt, not service)
		{"nod_sp_a", "inb_sp_a", "crd_sp2", h1 - hour, 3, 0, 0, 0, 0, 0, 0},
		{"nod_sp_a", "inb_sp_a", "crd_sp2", h2, 0, 0, 0, 0, 0, 4, 0},
		// dev_sp2 by the IPv6 key in h2: the same server, so direct and merged with its other key
		{"nod_sp_a", "inb_sp_a", "crd_sp2_v6", h2, 1, 0, 0, 0, 0, 0, 0},
		// the same hour by the IPv6 key is not another hour of the device
		{"nod_sp_a", "inb_sp_a", "crd_sp2_v6", h1 - hour, 1, 0, 0, 0, 0, 0, 0},
		// older than the baseline: not read at all
		{"nod_sp_a", "inb_sp_a", "crd_sp2", from - hour, 9, 9, 0, 0, 0, 0, 0},
		// dev_sp3: direct on inb_sp_b in h2, and through the relay key in h1 and h2 on the same server
		{"nod_sp_b", "inb_sp_b", "crd_sp3", h2, 5, 0, 0, 0, 0, 0, 0},
		{"nod_sp_b", "inb_sp_b", "crd_sp3_relay", h1, 1, 0, 0, 0, 0, 0, 0},
		{"nod_sp_b", "inb_sp_b", "crd_sp3_relay", h2, 1, 0, 0, 0, 0, 0, 0},
		// the server row (no key) serves nobody, the panel's probe key is no device
		{"nod_sp_a", "inb_sp_a", "", h1, 7, 7, 10, 2, 3, 0, 0},
		{"nod_sp_a", "inb_sp_a", "crd_sp_probe", h2, 4, 4, 0, 0, 0, 0, 0},
		// a server row whose hellos the foreign and probe counts cover: attempts floor at 0 before stalls are added
		{"nod_sp_b", "inb_sp_b", "", h2, 0, 0, 1, 0, 4, 0, 0},
	} {
		exec(`INSERT INTO link_hour (node_id, hour_start, inbound_id, cred_id, connects, online_s, hellos, hellos_foreign, probe_handshakes, stalls, initiations)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.node, r.at, r.inbound, r.cred, r.connects, r.online, r.hellos, r.foreign, r.probe, r.stalls, r.inits)
	}
	// how the attempts of the inb_sp_a server row in h1 ended, as the engines count it
	exec(`UPDATE link_hour SET hs_unfinished = 3, responses = 1, responses_unmatched = 1 WHERE node_id = 'nod_sp_a' AND hour_start = ? AND cred_id = ''`, h1)
	// the probe key's own AmneziaWG rounds are the panel's, not a device's: none of them counts
	exec(`UPDATE link_hour SET stalls = 5, initiations = 5, responses = 2, responses_unmatched = 2 WHERE cred_id = 'crd_sp_probe'`)
	// samples: nod_sp_a has both hours, nod_sp_b only h2; an hour outside the window is ignored
	exec(`INSERT INTO node_host_hour (node_id, hour_start, samples) VALUES ('nod_sp_a', ?, 358), ('nod_sp_a', ?, 359), ('nod_sp_a', ?, 99), ('nod_sp_b', ?, 12)`,
		h1, h2, h1-hour, h2)

	got, err := st.SilentPortInput(ctx, from, h1, h2)
	if err != nil {
		t.Fatal(err)
	}

	sort.Slice(got.Devices, func(i, j int) bool {
		a, b := got.Devices[i], got.Devices[j]
		return a.NodeID+a.InboundID+a.DeviceID+fmt.Sprint(a.Direct) < b.NodeID+b.InboundID+b.DeviceID+fmt.Sprint(b.Direct)
	})
	wantDevices := []SilentDevice{
		{NodeID: "nod_sp_a", InboundID: "inb_sp_a", DeviceID: "dev_sp1", UserID: "usr_sp1", Direct: true, LastBefore: h1 - 2*hour, FirstBefore: from + hour, Hours: 2, InH1: true},
		{NodeID: "nod_sp_a", InboundID: "inb_sp_a", DeviceID: "dev_sp2", UserID: "usr_sp1", Direct: true, LastBefore: h1 - hour, FirstBefore: h1 - hour, Hours: 1, InH2: true},
		{NodeID: "nod_sp_b", InboundID: "inb_sp_b", DeviceID: "dev_sp3", UserID: "usr_sp2", Direct: false, LastBefore: 0, InH1: true, InH2: true},
		{NodeID: "nod_sp_b", InboundID: "inb_sp_b", DeviceID: "dev_sp3", UserID: "usr_sp2", Direct: true, LastBefore: 0, InH2: true},
	}
	if !reflect.DeepEqual(got.Devices, wantDevices) {
		t.Errorf("devices = %+v\nwant     %+v", got.Devices, wantDevices)
	}

	sort.Slice(got.Tries, func(i, j int) bool { return got.Tries[i].NodeID < got.Tries[j].NodeID })
	// nod_sp_a: hellos 10 - foreign 2 - probe 3 = 5, plus stalls 2 + 4 and initiations 1; the row before h1 is outside the window
	// nod_sp_b: hellos 1 - 0 - 4 floors at 0
	// the finish sums as stored; connects only of device keys (crd_sp2_v6 in h2), not the server row or the probe key
	wantTries := []SilentTries{
		{NodeID: "nod_sp_a", InboundID: "inb_sp_a", Tries: 12, Probe: 3, HsUnfinished: 3, Foreign: 2, Connects: 1, Stalls: 6, Initiations: 1, Responses: 1, Unmatched: 1},
		{NodeID: "nod_sp_b", InboundID: "inb_sp_b", Tries: 0, Probe: 4, Connects: 7},
	}
	if !reflect.DeepEqual(got.Tries, wantTries) {
		t.Errorf("tries = %+v, want %+v", got.Tries, wantTries)
	}

	sort.Slice(got.Samples, func(i, j int) bool { return got.Samples[i].NodeID < got.Samples[j].NodeID })
	wantSamples := []SilentSamples{{NodeID: "nod_sp_a", H1: 358, H2: 359}, {NodeID: "nod_sp_b", H1: 0, H2: 12}}
	if !reflect.DeepEqual(got.Samples, wantSamples) {
		t.Errorf("samples = %+v, want %+v", got.Samples, wantSamples)
	}

	sort.Slice(got.Since, func(i, j int) bool { return got.Since[i].InboundID < got.Since[j].InboundID })
	wantSince := []SilentSince{{NodeID: "nod_sp_a", InboundID: "inb_sp_a", Since: h1 - 10*hour}, {NodeID: "nod_sp_b", InboundID: "inb_sp_b", Since: h1 - 5*hour}}
	if !reflect.DeepEqual(got.Since, wantSince) {
		t.Errorf("since = %+v, want %+v", got.Since, wantSince)
	}

	// the result setting: nothing stored reads as zero; a result round-trips; the same result writes nothing new
	if r, err := st.SilentPorts(ctx); err != nil || r.Hour != 0 || len(r.Nodes) != 0 {
		t.Fatalf("SilentPorts before any write = %+v, %v", r, err)
	}
	res := SilentPorts{Hour: h2, At: h2 + 600, Nodes: map[string][]SilentFinding{
		"nod_sp_a": {{InboundID: "inb_sp_a", Profile: "sp", Protocol: "hysteria2", Network: "udp", Port: 8443, State: "silent", Variant: "nothing_arrives",
			Confirm: "confirmed", Since: h1, Baseline: 19, Moved: 7, MovedPeople: 4, Stayed: 1,
			Evidence: []SilentEvidence{{Source: "tcp_check", Verdict: "closed", By: "b", At: h2, Count: 1}}}},
		"nod_sp_b": {{State: "suspect", Reason: "partial", Ports: []uint16{443, 8443}, IPv6Entry: true, RelayEntries: []string{"entry"}}},
	}}
	if err := st.SetSilentPorts(ctx, res); err != nil {
		t.Fatal(err)
	}
	back, err := st.SilentPorts(ctx)
	if err != nil || !reflect.DeepEqual(back, res) {
		t.Fatalf("SilentPorts round trip = %+v, %v\nwant %+v", back, err, res)
	}
	if v, _ := st.Setting(ctx, SettingSilentPorts); strings.Contains(v, "192.0.2.") {
		t.Fatalf("an address is in the stored result: %s", v)
	}
	res.At += 600
	if err := st.SetSilentPorts(ctx, res); err != nil {
		t.Fatal(err)
	}
	if back, _ = st.SilentPorts(ctx); back.At != res.At {
		t.Fatalf("a changed result was not stored: %+v", back)
	}

	// over the cap the silent findings stay and the rest is cut, quietest first
	big := SilentPorts{Hour: h2, Nodes: map[string][]SilentFinding{}}
	for i := 0; i < SilentMaxFindings; i++ {
		big.Nodes["nod_a"] = append(big.Nodes["nod_a"], SilentFinding{InboundID: fmt.Sprint(i), State: "not_judged", Reason: "few_devices"})
	}
	big.Nodes["nod_z"] = []SilentFinding{{InboundID: "z1", State: "silent"}, {InboundID: "z2", State: "suspect"}}
	if err := st.SetSilentPorts(ctx, big); err != nil {
		t.Fatal(err)
	}
	back, err = st.SilentPorts(ctx)
	total := 0
	for _, fs := range back.Nodes {
		total += len(fs)
	}
	if err != nil || total != SilentMaxFindings || len(back.Nodes["nod_z"]) != 2 || len(back.Nodes["nod_a"]) != SilentMaxFindings-2 {
		t.Fatalf("capped result: %d findings, nod_z %d, nod_a %d, %v", total, len(back.Nodes["nod_z"]), len(back.Nodes["nod_a"]), err)
	}
}
