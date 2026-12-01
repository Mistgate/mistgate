package store

import (
	"context"
	"testing"
	"time"
)

const keyTestKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"

// inboundKeyProof runs on SQLite and on D1: the public key a node reports for a DNS tunnel inbound lands in the inbound's public
// document next to its label, and nowhere else: not on an inbound of another protocol, not on another node's inbound, not on a
// switched-off one. A repeated report changes nothing.
func inboundKeyProof(t *testing.T, st *Store) {
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0).UTC()
	for _, p := range []AccessProfile{{ID: "prf_dns", Protocol: "dnstunnel", Name: "dns", SettingsJSON: "{}", CreatedAt: now},
		{ID: "prf_awg", Protocol: "awg", Name: "awg", SettingsJSON: "{}", CreatedAt: now}} {
		if err := st.Access().CreateProfile(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	nodes := map[string]string{}
	for _, name := range []string{"key-a", "key-b"} {
		node, err := st.CreateEnrollment(ctx, &NodeRow{ID: "nod_" + name, Name: name, Address: "example.com"}, "", []byte(name+"-token"), "adm_test", now, now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		nodes[name] = node.ID
		if _, _, err := st.NodeHello(ctx, node.ID, 1, HelloInfo{AgentVersion: "test", Instance: "key-instance"}, now); err != nil {
			t.Fatal(err)
		}
	}
	for _, in := range []AccessInbound{
		{ID: "inb_dns_a", ProfileID: "prf_dns", NodeID: nodes["key-a"], Enabled: true, PluginPublicJSON: `{"label":"k3x9ab"}`, CreatedAt: now},
		{ID: "inb_dns_b", ProfileID: "prf_dns", NodeID: nodes["key-b"], Enabled: true, PluginPublicJSON: `{"label":"q7w2cd"}`, CreatedAt: now},
		{ID: "inb_awg_a", ProfileID: "prf_awg", NodeID: nodes["key-a"], Enabled: true, PluginPublicJSON: `{"public_key":"x"}`, CreatedAt: now},
	} {
		if err := st.Access().CreateInbound(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	seq := uint64(0)
	report := func(node string, keys ...FleetInboundKey) {
		t.Helper()
		seq++
		if _, err := st.IngestStats(ctx, FleetStatsIn{NodeID: nodes[node], Instance: "key-instance", Seq: seq, Now: now, HourStart: now.Unix() / 3600 * 3600, Keys: keys}); err != nil {
			t.Fatalf("IngestStats: %v", err)
		}
	}
	public := func(id string) string {
		t.Helper()
		var j string
		if err := st.R.QueryRowContext(ctx, `SELECT plugin_public_json FROM inbound WHERE id = ?`, id).Scan(&j); err != nil {
			t.Fatal(err)
		}
		return j
	}

	report("key-a", FleetInboundKey{InboundID: "inb_dns_a", Key: keyTestKey})
	if got, want := public("inb_dns_a"), `{"label":"k3x9ab","server_public_key":"`+keyTestKey+`"}`; got != want {
		t.Fatalf("public document = %s, want %s", got, want)
	}
	report("key-a", FleetInboundKey{InboundID: "inb_dns_a", Key: keyTestKey}) // the same again: nothing to change
	if got := public("inb_dns_a"); got != `{"label":"k3x9ab","server_public_key":"`+keyTestKey+`"}` {
		t.Fatalf("public document after a repeat = %s", got)
	}

	// Not another protocol's inbound, even of the reporting node; not another node's inbound.
	report("key-a", FleetInboundKey{InboundID: "inb_awg_a", Key: keyTestKey}, FleetInboundKey{InboundID: "inb_dns_b", Key: keyTestKey})
	if got := public("inb_awg_a"); got != `{"public_key":"x"}` {
		t.Errorf("an AmneziaWG inbound's public document = %s", got)
	}
	if got := public("inb_dns_b"); got != `{"label":"q7w2cd"}` {
		t.Errorf("another node's inbound's public document = %s", got)
	}

	// A node that makes a new key (its state directory was lost) is believed again: the document follows.
	other := "AQECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	report("key-a", FleetInboundKey{InboundID: "inb_dns_a", Key: other})
	if got, want := public("inb_dns_a"), `{"label":"k3x9ab","server_public_key":"`+other+`"}`; got != want {
		t.Fatalf("public document after a new key = %s, want %s", got, want)
	}

	// A switched-off inbound keeps what it has.
	if _, err := st.W.ExecContext(ctx, `UPDATE inbound SET enabled = 0 WHERE id = 'inb_dns_b'`); err != nil {
		t.Fatal(err)
	}
	report("key-b", FleetInboundKey{InboundID: "inb_dns_b", Key: keyTestKey})
	if got := public("inb_dns_b"); got != `{"label":"q7w2cd"}` {
		t.Errorf("a switched-off inbound's public document = %s", got)
	}
}
