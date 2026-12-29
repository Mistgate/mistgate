//go:build js && wasm

package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The D1Limits tests are about what the D1 of Cloudflare does and SQLite, so the fake D1 too, does not: they mean something
// only over edge/d1driver/testdata/real-d1.cjs, as CI runs them a second time.

// limitNodes makes n nodes and returns their ids.
func limitNodes(t *testing.T, st *Store, n int) []string {
	t.Helper()
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("nod_limit%03d", i)
		if _, err := st.W.ExecContext(context.Background(), `INSERT INTO node (id, name, state, address, created_at) VALUES (?, ?, 'active', '203.0.113.1', 1)`,
			ids[i], fmt.Sprint("n", i)); err != nil {
			t.Fatal(err)
		}
	}
	return ids
}

// A statement binds at most 100 values on D1: every write of a row per node or port takes more rows than that allows.
func TestD1LimitsOfOneStatement(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	now := time.Unix(1_800_000_000, 0)
	const n = 110
	nodes := limitNodes(t, st, n)

	country := make([]CountryCheck, n)
	blocklist := make([]BlocklistCheck, n)
	ext := make([]ExtCheck, n)
	tspu := make([]TSPUCheck, n)
	udp := make([]PortCheck, n)
	tcp := make([]TCPCheck, n)
	losses := make([]UDPPathLoss, 0, n)
	// the details of a round of this size are more than the 2,000,000 bytes D1 takes in one value
	detail := `{"d":"` + strings.Repeat("x", 25_000) + `"}`
	for i, id := range nodes {
		country[i] = CountryCheck{NodeID: id, At: now, Country: "RU", Verdict: "ok", Detail: detail}
		blocklist[i] = BlocklistCheck{NodeID: id, At: now, InRKN: true, ListsAt: now}
		ext[i] = ExtCheck{NodeID: id, Source: "bsbord", At: now, Verdict: "ok"}
		tspu[i] = TSPUCheck{NodeID: id, Vantage: "msk1", At: now, Verdict: "ok", ControlOK: true}
		udp[i] = PortCheck{NodeID: nodes[0], Port: uint16(1000 + i), Address: "203.0.113.1", Sent: 5, Got: 4, Verdict: "ok", CheckedAt: now}
		tcp[i] = TCPCheck{NodeID: nodes[0], Port: uint16(1000 + i), Role: "vless", ALPN: true, Verdict: "ours", CheckedAt: now}
		if i > 1 {
			losses = append(losses, UDPPathLoss{SenderID: id, TargetID: nodes[0], Ports: "443", Sent: 5, Got: 1, OtherSenderID: nodes[1], OtherGot: 5, CheckedAt: now})
		}
	}
	rows := func(query string, args ...any) (count int) {
		t.Helper()
		if err := st.R.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	for _, tc := range []struct {
		table string
		want  int
		write func() error
	}{
		{"country_check", n, func() error { return st.InsertCountryChecks(ctx, country) }},
		{"country_blocklist_check", n, func() error { return st.InsertBlocklistChecks(ctx, blocklist) }},
		{"country_ext_check", n, func() error { return st.InsertExtChecks(ctx, ext) }},
		{"country_tspu_check", n, func() error { return st.InsertTSPUChecks(ctx, tspu) }},
		{"node_port_check", n, func() error { return st.PutPortChecks(ctx, udp) }},
		{"node_port_check", n, func() error { return st.PutPortChecks(ctx, udp) }}, // the conflict clause
		{"node_tcp_check", n, func() error { return st.PutTCPChecks(ctx, nodes[0], tcp) }},
		{"udp_path_loss", len(losses), func() error { return st.UpdateUDPPathLosses(ctx, nodes[0], nodes, losses) }},
	} {
		if err := tc.write(); err != nil {
			t.Errorf("%s: %v", tc.table, err)
		} else if got := rows(`SELECT count(*) FROM ` + tc.table); got != tc.want {
			t.Errorf("%s: %d rows, want %d", tc.table, got, tc.want)
		}
	}
	if got := rows(`SELECT count(*) FROM country_check WHERE detail_json = ?`, detail); got != n {
		t.Errorf("%d rounds kept their detail, want %d", got, n)
	}
	if got := rows(`SELECT count(*) FROM node_port_check WHERE sent = 5 AND got = 4 AND bad_at = 0`); got != n {
		t.Errorf("%d port checks kept their numbers, want %d", got, n)
	}

	// Lists of ids: a node handed out to more groups than a statement binds, and a query by many ids.
	groups := make([]string, 120)
	for i := range groups {
		groups[i] = fmt.Sprintf("grp_limit%03d", i)
		if err := st.Access().CreateGroup(ctx, AccessGroup{ID: groups[i], Name: fmt.Sprint("g", i), CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Access().SetNodeShare(ctx, nodes[0], NodeShareChoice{Mode: ShareListed, GroupIDs: groups[:110]}, now); err != nil {
		t.Errorf("SetNodeShare to 110 groups: %v", err)
	} else if got := rows(`SELECT count(*) FROM user_group_disabled_node WHERE node_id = ?`, nodes[0]); got != 10 {
		t.Errorf("the node is held back from %d groups, want 10", got)
	}
	if _, err := st.ListProposals(ctx, ProposalFilter{IDs: groups}); err != nil {
		t.Errorf("ListProposals of 120 ids: %v", err)
	}
}

// D1 counts the rows a delete took with it (cascades) as changed: what says how many went must not use that number.
func TestD1LimitsDeleteCounts(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	node := limitNodes(t, st, 1)[0]
	for _, q := range []string{
		`INSERT INTO user_group (id, name, created_at) VALUES ('grp_a', 'a', 1)`,
		`INSERT INTO user (id, name, group_id, status, sub_token_hash, sub_token_enc, period_start, created_at) VALUES ('usr_a', 'alice', 'grp_a', 'active', x'01', x'02', 1, 1)`,
		`INSERT INTO device (id, user_id, first_seen_at, last_seen_at, created_at, revoked_at) VALUES ('dev_a', 'usr_a', 1, 1, 1, 5)`,
		`INSERT INTO device_credential (id, device_id, user_id, protocol, secret_enc, data_json, revoked_at, created_at) VALUES ('crd_a', 'dev_a', 'usr_a', 'awg', x'01', '{}', 5, 1)`,
		`INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, done_at, result) VALUES ('ntc_a', 'usr_a', 'quota', 'ntc_a', '{}', 0, 1, 1, 1, 5, 'sent')`,
		`INSERT INTO user_notice_taken (notice_id, device_id) VALUES ('ntc_a', 'dev_a')`,
	} {
		if _, err := st.W.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for h := range 24 {
		if _, err := st.W.ExecContext(ctx, `INSERT INTO traffic_bucket (user_id, node_id, protocol, hour_start) VALUES ('usr_a', ?, 'awg', ?)`, node, h*3600); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := st.PurgeUserNotices(ctx, time.Unix(10, 0)); err != nil || n != 1 {
		t.Errorf("PurgeUserNotices(one notice) = %d, %v", n, err)
	}
	if n, err := st.PruneRevokedDevices(ctx, time.Unix(10, 0), 100); err != nil || n != 1 {
		t.Errorf("PruneRevokedDevices(one device) = %d, %v", n, err)
	}
	if n, err := st.Access().DeleteUsers(ctx, []string{"usr_a"}); err != nil || n != 1 {
		t.Errorf("DeleteUsers(one person with 24 hours of traffic) = %d, %v", n, err)
	}
}

// The queue of a router's commands lives on what one batch sees of the statements before it.
func TestD1LimitsRouter(t *testing.T)     { routerStoreProof(t, openD1Store(t)) }
func TestD1LimitsRouterTurn(t *testing.T) { routerTurnProof(t, openD1Store(t)) }
func TestD1LimitsRouterGate(t *testing.T) { routerGateStoreProof(t, openD1Store(t)) }

// A revision is a random number: D1 hands numbers over as doubles, and one that does not come back exactly never matches again.
func TestD1LimitsAssistantMemory(t *testing.T) { assistantMemoryStoreProof(t, openD1Store(t)) }
