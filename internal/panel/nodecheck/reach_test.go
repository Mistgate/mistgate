//go:build !js

package nodecheck

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/panel/countryreach"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// canary is an address that is put into every field of every source's JSON that could carry one; no answer or log may hold it.
const canary = "203.0.113.77"

var t0 = time.Unix(1_800_000_000, 0)

type env struct {
	t    *testing.T
	st   *store.Store
	svc  *Service
	logs *bytes.Buffer
	now  time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &env{t: t, st: st, logs: &bytes.Buffer{}, now: t0}
	e.svc = New(st, nil, slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})), func() time.Time { return e.now })
	return e
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.st.W.ExecContext(context.Background(), q, args...); err != nil {
		e.t.Fatal(err)
	}
}

// node adds an active node whose address is the canary; online = the panel holds its connection now.
func (e *env) node(name, country string, online bool) string {
	e.t.Helper()
	id := "nod_" + name
	seen := int64(0)
	if online {
		seen = e.now.Unix()
	}
	e.exec(`INSERT INTO node (id, name, address, state, created_at, country_code, location, last_seen_at) VALUES (?, ?, ?, 'active', 1, ?, ?, ?)`,
		id, name, canary, country, "City "+name, seen)
	if online {
		e.exec(`INSERT INTO node_live (node_id, session, sample_at, rx_bps, tx_bps, users, live_json) VALUES (?, 1, ?, 0, 0, '{}', '{}')`, id, e.now.Unix())
	}
	return id
}

func (e *env) set(kv map[string]string) {
	e.t.Helper()
	if err := e.st.SetSettings(context.Background(), kv); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) globalping(nodeID string, family int, at time.Time, probes ...map[string]any) {
	e.t.Helper()
	d, _ := json.Marshal(map[string]any{"eyeball": true, "ports": []int{443}, "probes": probes, "target": canary})
	if err := e.st.InsertCountryChecks(context.Background(), []store.CountryCheck{{NodeID: nodeID, Country: "RU", Family: family, Verdict: "partial", Detail: string(d), At: at}}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) ext(nodeID, source string, at time.Time, vs ...countryreach.Vantage) {
	e.t.Helper()
	d, _ := json.Marshal(countryreach.ExtDetail{Vantages: vs})
	if err := e.st.InsertExtChecks(context.Background(), []store.ExtCheck{{NodeID: nodeID, Source: source, Verdict: "partial", DetailJSON: string(d), At: at}}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) tspu(target, vantage, detail string, hop int, control bool, at time.Time) {
	e.t.Helper()
	if err := e.st.InsertTSPUChecks(context.Background(), []store.TSPUCheck{{NodeID: target, Vantage: vantage, Verdict: "blocked", DetailJSON: detail, DPIHop: hop, ControlOK: control, At: at}}); err != nil {
		e.t.Fatal(err)
	}
}

func gpProbeJSON(network, city string, eyeball, valid bool, tcpOK bool, ms int) map[string]any {
	return map[string]any{"network": network, "asn": 12389, "city": city, "eyeball": eyeball, "valid": valid, "icmp_ok": true, "icmp_ms": ms,
		"tcp": []map[string]any{{"port": 443, "ok": tcpOK, "ms": ms}}, "ip": canary}
}

func (e *env) matrix(id string, family uint32) (*nodecheckv1.GetTspuMatrixResponse, error) {
	r, err := e.svc.GetTspuMatrix(context.Background(), connect.NewRequest(&nodecheckv1.GetTspuMatrixRequest{NodeId: id, Family: family}))
	if err != nil {
		return nil, err
	}
	return r.Msg, nil
}

func (e *env) latency(id string, hours uint32) (*nodecheckv1.GetLatencyMapResponse, error) {
	r, err := e.svc.GetLatencyMap(context.Background(), connect.NewRequest(&nodecheckv1.GetLatencyMapRequest{NodeId: id, Hours: hours}))
	if err != nil {
		return nil, err
	}
	return r.Msg, nil
}

// noAddress fails when the answer or the log holds the address of a node or of a probe.
func (e *env) noAddress(what string, m proto.Message) {
	e.t.Helper()
	for name, s := range map[string]string{what: protojson.Format(m), "log": e.logs.String()} {
		if strings.Contains(s, "203.0.113.") {
			e.t.Errorf("%s holds an address: %s", name, s)
		}
	}
}

func site(m *nodecheckv1.GetTspuMatrixResponse, source, kind string) []*nodecheckv1.Vantage {
	var out []*nodecheckv1.Vantage
	for _, v := range m.Sites {
		if v.Source == source && (kind == "" || v.Kind == kind) {
			out = append(out, v)
		}
	}
	return out
}

func portState(v *nodecheckv1.Vantage, port uint32) string {
	for _, p := range v.Ports {
		if p.Port == port && p.Proto == "tcp" {
			return p.State
		}
	}
	return ""
}

func TestTspuMatrixEverySourceAndNoAddress(t *testing.T) {
	e := newEnv(t)
	de := e.node("de1", "DE", true)
	e.node("msk1", "RU", true)
	e.set(map[string]string{"globalping.enabled": "1", "probes.enabled": "1", "tspu.enabled": "1"})
	if err := e.st.PutTCPChecks(context.Background(), de, []store.TCPCheck{{NodeID: de, Role: "vless", Port: 443, CheckedAt: e.now}}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.PutPortChecks(context.Background(), []store.PortCheck{{NodeID: de, Address: canary, Port: 8443, Sent: 3, Got: 3, CheckedAt: e.now}}); err != nil {
		t.Fatal(err)
	}
	at := e.now.Add(-5 * time.Minute)
	e.globalping(de, 4, at,
		gpProbeJSON("Rostelecom "+canary, "Moscow "+canary, true, true, true, 40),
		gpProbeJSON("MTS", "Kazan", true, true, false, 0),
		gpProbeJSON("Hetzner", "Falkenstein", false, true, true, 60),
		gpProbeJSON("Broken", "Nowhere", true, false, false, 0))
	probe := func(state, why string, tcp bool, port uint16, ms uint32, kind string) countryreach.Vantage {
		return countryreach.Vantage{Key: "probe:" + why, Network: "Net " + canary, Region: "R", ASN: "AS12389", Kind: kind, State: state, At: at.Unix(), Why: why, TCPOK: tcp,
			Port: port, MS: ms, ProbeName: "probe " + canary}
	}
	e.ext(de, countryreach.SourceProbes, at,
		probe("reach", "", true, 443, 31, "home"),
		probe("dark", "tls_reset", true, 0, 0, "mobile"),
		probe("dark", "timeout", false, 443, 0, "dc"),
		probe("whitelist", "", false, 0, 0, "mobile"),
		probe("uncertain", "tcp_reset", false, 443, 0, "home"),
		probe("uncertain", "no_control", false, 443, 0, "home"))
	e.tspu(de, "nod_msk1", `[{"port":443,"verdict":"blocked"}]`, 7, true, at)
	// A row of a source that is off must not count.
	e.ext(de, countryreach.SourceBsbord, at, probe("dark", "x", false, 443, 0, "home"))

	m, err := e.matrix(de, 0)
	if err != nil {
		t.Fatal(err)
	}
	e.noAddress("matrix", m)

	gp := site(m, "globalping", "")
	if len(gp) != 4 {
		t.Fatalf("globalping sites = %d, want 4", len(gp))
	}
	states := map[string]string{}
	for _, v := range gp {
		states[v.Org] = portState(v, 443)
	}
	if states["MTS"] != "timeout" || states["Hetzner"] != "open" || states["Broken"] != "probe_unusable" {
		t.Errorf("globalping states = %v", states)
	}
	if v := site(m, "globalping", "home"); len(v) != 3 || v[0].ControlOk != true {
		t.Errorf("eyeball probes are shown as home: %v", v)
	}
	own := map[string]string{}
	for _, v := range site(m, "ownprobe", "") {
		own[v.Kind+"/"+v.Ports[0].Detail+"/"+fmt.Sprint(v.ControlOk)] = v.Ports[0].State
	}
	for key, want := range map[string]string{
		"home//true":            "open",
		"mobile/tls_reset/true": "dpi_cut",
		"dc/timeout/true":       "timeout",
		"mobile/whitelist/true": "timeout",
		"home/tcp_reset/true":   "refused",
		"home/no_control/false": "probe_unusable",
	} {
		if own[key] != want {
			t.Errorf("ownprobe %s = %q, want %q (all: %v)", key, own[key], want, own)
		}
	}
	tp := site(m, "tspuprobe", "")
	if len(tp) != 1 || tp[0].Ports[0].State != "dpi_cut" || tp[0].Ports[0].Detail != "syn_dropped_hop_7" || tp[0].Org != "msk1" {
		t.Errorf("tspu probe site = %v", tp)
	}
	for _, v := range own {
		_ = v
	}
	for _, v := range site(m, "ownprobe", "") {
		if v.Ports[0].Port != 443 {
			t.Errorf("an own probe point without a port is placed on the main port: %v", v.Ports)
		}
		if v.Ports[0].State == "open" && v.Ports[0].RttMs != 31 {
			t.Errorf("own probe rtt = %d, want 31", v.Ports[0].RttMs)
		}
	}

	var s443, s8443 *nodecheckv1.PortSummary
	for _, p := range m.Summary {
		switch {
		case p.Port == 443 && p.Proto == "tcp":
			s443 = p
		case p.Port == 8443 && p.Proto == "udp":
			s8443 = p
		}
	}
	// open: Rostelecom, Hetzner, own reach; cut: own mobile, tspu; refused: 1; timeout: MTS, own dc, own whitelist. Unusable ones do not count.
	if s443 == nil || s443.Open != 3 || s443.DpiCut != 2 || s443.Refused != 1 || s443.Timeout != 3 || s443.Answered != 9 || s443.Total != 11 || s443.Pct != 33 || s443.Verdict != "bad" || s443.Role != "vless" {
		t.Errorf("summary 443 = %v", s443)
	}
	if s8443 == nil || s8443.Verdict != "unknown" || s8443.Confidence != "uncertain" || s8443.Note == "" || s8443.Answered != 0 {
		t.Errorf("udp summary = %v", s8443)
	}
	src := map[string]*nodecheckv1.SourceInfo{}
	for _, s := range m.Sources {
		src[s.Id] = s
	}
	if len(src) != 5 || src["globalping"].State != "done" || !src["globalping"].AddressShared || src["tspuprobe"].State != "done" || src["ownprobe"].State != "done" ||
		src["cheburcheck"].State != "disabled" || src["bsbord"].State != "disabled" || src["tspuprobe"].AddressShared {
		t.Errorf("sources = %v", m.Sources)
	}
	if m.Head.State != "done" || m.Head.Check != "tspu_reach" || m.UpdatedUnix != at.Unix() {
		t.Errorf("head = %v updated=%d", m.Head, m.UpdatedUnix)
	}
	if m.Outbound != nil {
		t.Errorf("a node outside the country has no outbound view")
	}
}

func TestTspuMatrixThresholdsAndDCOnly(t *testing.T) {
	cases := []struct {
		open, total uint32
		verdict     string
	}{{4, 5, "ok"}, {3, 5, "partial"}, {5, 10, "partial"}, {2, 5, "bad"}}
	for _, c := range cases {
		var sites []*nodecheckv1.Vantage
		for i := uint32(0); i < c.total; i++ {
			state := "timeout"
			if i < c.open {
				state = "open"
			}
			sites = append(sites, &nodecheckv1.Vantage{Kind: "home", ControlOk: true, Ports: []*nodecheckv1.VantagePort{{Port: 443, Proto: "tcp", State: state}}})
		}
		sum := portSummaries(sites, nodePortSet{tcp: map[uint16]string{}}, "eyeball")
		if len(sum) != 1 || sum[0].Verdict != c.verdict || sum[0].Confidence != "eyeball" {
			t.Errorf("%d of %d: %v, want %s", c.open, c.total, sum, c.verdict)
		}
	}
	dc := []*nodecheckv1.Vantage{{Kind: "dc", ControlOk: true, Ports: []*nodecheckv1.VantagePort{{Port: 443, Proto: "tcp", State: "open"}}}}
	if s := portSummaries(dc, nodePortSet{tcp: map[uint16]string{}}, "eyeball"); s[0].Confidence != "dc_only" {
		t.Errorf("data centres only: %v", s)
	}
	unusable := []*nodecheckv1.Vantage{{Kind: "home", ControlOk: false, Ports: []*nodecheckv1.VantagePort{{Port: 443, Proto: "tcp", State: "open"}}}}
	if s := portSummaries(unusable, nodePortSet{tcp: map[uint16]string{}}, "eyeball"); s[0].Verdict != "unknown" || s[0].Answered != 0 || s[0].Total != 1 {
		t.Errorf("a failed control counts for nothing: %v", s)
	}
}

func TestTspuMatrixEmptyOfflineStaleAndIPv6(t *testing.T) {
	e := newEnv(t)
	nl := e.node("nl1", "NL", true)
	off := e.node("off1", "DE", false)
	e.set(map[string]string{"globalping.enabled": "1"})

	m, err := e.matrix(nl, 4)
	if err != nil || m.Head.State != "never_run" || len(m.Sites) != 0 || len(m.Summary) != 0 || len(m.Sources) != 5 {
		t.Fatalf("empty: %v %v", m, err)
	}
	if m, err = e.matrix(nl, 6); err != nil || m.Head.State != "no_ipv6" || m.Head.Family != 6 {
		t.Fatalf("empty v6: %v %v", m.GetHead(), err)
	}
	for _, id := range []string{nl, off} { // no sources at all are on for a node of an empty panel: still an answer
		if _, err := e.matrix(id, 0); err != nil {
			t.Fatal(err)
		}
	}

	// A round older than three intervals is stale; and shown, with its age.
	e.globalping(nl, 4, e.now.Add(-2*time.Hour), gpProbeJSON("MTS", "Kazan", true, true, true, 20))
	if m, err = e.matrix(nl, 4); err != nil || m.Head.State != "stale" || len(m.Sites) != 1 || m.Sources[0].State != "stale" {
		t.Fatalf("stale: %v %v", m.GetHead(), err)
	}
	// IPv6 has its own round; ownprobe and the others have none for it.
	e.globalping(nl, 6, e.now.Add(-time.Minute), gpProbeJSON("MTS", "Kazan", true, true, true, 20))
	e.ext(nl, countryreach.SourceProbes, e.now, countryreach.Vantage{State: "reach", TCPOK: true, Kind: "home"})
	e.set(map[string]string{"probes.enabled": "1"})
	if m, err = e.matrix(nl, 6); err != nil || m.Head.State != "done" || len(m.Sites) != 1 || m.Sources[2].State != "unsupported" {
		t.Fatalf("v6: %v %v", m.GetHead(), err)
	}

	// An offline node still shows its last result.
	e.globalping(off, 4, e.now.Add(-time.Minute), gpProbeJSON("MTS", "Kazan", true, true, true, 20))
	if m, err = e.matrix(off, 4); err != nil || m.Head.State != "node_offline" || len(m.Sites) != 1 {
		t.Fatalf("offline: %v %v", m.GetHead(), err)
	}

	// Every control failed: error, not "bad".
	e.set(map[string]string{"probes.enabled": "0"})
	e.globalping(nl, 4, e.now.Add(-time.Second), gpProbeJSON("MTS", "Kazan", true, false, false, 0))
	if m, err = e.matrix(nl, 4); err != nil || m.Head.State != "error" || m.Head.Error != "control_failed" {
		t.Fatalf("control failed: %v %v", m.GetHead(), err)
	}
}

func TestTspuMatrixPartialWhenASourceIsLate(t *testing.T) {
	e := newEnv(t)
	de := e.node("de1", "DE", true)
	e.set(map[string]string{"globalping.enabled": "1", "tspu.enabled": "1"})
	e.globalping(de, 4, e.now.Add(-time.Minute), gpProbeJSON("MTS", "Kazan", true, true, true, 20))
	e.tspu(de, "nod_de1", `[{"port":443,"verdict":"open"}]`, 0, true, e.now.Add(-24*time.Hour))
	m, err := e.matrix(de, 4)
	if err != nil || m.Head.State != "partial" {
		t.Fatalf("partial: %v %v", m.GetHead(), err)
	}
	if len(site(m, "tspuprobe", "")) != 0 {
		t.Errorf("the late source's sites are left out while others are fresh")
	}
}

// The UDP ports are named by what the node serves there: plain WireGuard is not AmneziaWG, and two of them have no name.
func TestTspuMatrixNamesTheUDPProtocol(t *testing.T) {
	const awg, wg = `{"version":"3.1"}`, `{"version":"wg"}`
	for _, tc := range []struct {
		name, want string
		settings   []string
	}{{"WireGuard", "wg", []string{wg}}, {"AmneziaWG", "awg", []string{awg}}, {"two of WireGuard", "wg", []string{wg, wg}},
		{"WireGuard and AmneziaWG", "", []string{wg, awg}}, {"AmneziaWG and WireGuard", "", []string{awg, wg}}} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			de := e.node("de1", "DE", true)
			for i, s := range tc.settings {
				p := fmt.Sprintf("prf_%d", i)
				e.exec(`INSERT INTO profile (id, name, protocol, settings_json, version, created_at, updated_at) VALUES (?, ?, 'awg', ?, 1, 1, 1)`, p, p, s)
				e.exec(`INSERT INTO inbound (id, node_id, profile_id, spec_version, created_at, updated_at) VALUES (?, ?, ?, 1, 1, 1)`, fmt.Sprintf("inb_%d", i), de, p)
			}
			if err := e.st.PutPortChecks(context.Background(), []store.PortCheck{{NodeID: de, Address: canary, Port: 51820, Sent: 3, Got: 3, CheckedAt: e.now}}); err != nil {
				t.Fatal(err)
			}
			m, err := e.matrix(de, 4)
			if err != nil || len(m.Summary) != 1 || m.Summary[0].Proto != "udp" || m.Summary[0].Role != tc.want {
				t.Fatalf("summary = %v, %v, want the role %q", m.GetSummary(), err, tc.want)
			}
		})
	}
}

func TestTspuMatrixOutboundOnlyForANodeInTheCountry(t *testing.T) {
	e := newEnv(t)
	de := e.node("de1", "DE", true)
	nl := e.node("nl1", "NL", true)
	msk := e.node("msk1", "RU", true)
	if err := e.st.PutPortChecks(context.Background(), []store.PortCheck{{NodeID: de, Address: canary, Port: 8443, Sent: 3, Got: 3, CheckedAt: e.now}}); err != nil {
		t.Fatal(err)
	}
	at := e.now.Add(-10 * time.Minute)
	e.tspu(de, msk, `[{"port":443,"verdict":"blocked"},{"port":2053,"verdict":"open"}]`, 7, true, at)
	e.tspu(nl, msk, `[{"port":443,"verdict":"open"}]`, 0, true, at)
	e.set(map[string]string{"tspu.last_run": fmt.Sprintf(`{"status":"ok","at":%d,"node":%q}`, at.Unix(), msk)})

	m, err := e.matrix(msk, 4)
	if err != nil || m.Outbound == nil {
		t.Fatalf("outbound: %v %v", m, err)
	}
	e.noAddress("outbound", m)
	o := m.Outbound
	if o.Head.State != "done" || o.ReferenceOpen != "ok" || o.ReferenceBlocked != "ok" {
		t.Errorf("outbound head = %v open=%s blocked=%s", o.Head, o.ReferenceOpen, o.ReferenceBlocked)
	}
	got := map[string]*nodecheckv1.DpiTarget{}
	for _, tg := range o.Targets {
		got[fmt.Sprintf("%s/%s/%d", tg.NodeName, tg.Proto, tg.Port)] = tg
	}
	if tg := got["de1/tcp/443"]; tg == nil || tg.Verdict != "blocked" || tg.DpiHop != 7 {
		t.Errorf("de1 443 = %v", tg)
	}
	if tg := got["de1/tcp/2053"]; tg == nil || tg.Verdict != "open" || tg.DpiHop != 0 {
		t.Errorf("de1 2053 = %v", tg)
	}
	if tg := got["de1/udp/8443"]; tg == nil || tg.Verdict != "unknown" || tg.Note == "" {
		t.Errorf("udp target = %v", tg)
	}
	if tg := got["nl1/tcp/443"]; tg == nil || tg.Verdict != "open" {
		t.Errorf("nl1 = %v", tg)
	}

	// A run whose blocked reference passed is partial; a failed control is an error; an old one is stale.
	e.set(map[string]string{"tspu.last_run": fmt.Sprintf(`{"status":"no_dpi_hop","node":%q,"reason":"refs_pass"}`, msk)})
	if m, _ = e.matrix(msk, 4); m.Outbound.Head.State != "partial" || m.Outbound.ReferenceBlocked != "refs_pass" {
		t.Errorf("refs_pass: %v %s", m.Outbound.Head, m.Outbound.ReferenceBlocked)
	}
	e.now = e.now.Add(24 * time.Hour)
	e.exec(`UPDATE node SET last_seen_at = ?`, e.now.Unix())
	if m, _ = e.matrix(msk, 4); m.Outbound.Head.State != "stale" {
		t.Errorf("stale outbound: %v", m.Outbound.Head)
	}
	e.tspu(de, msk, `[{"port":443,"verdict":"open"}]`, 0, false, e.now)
	if m, _ = e.matrix(msk, 4); m.Outbound.Head.State != "error" || m.Outbound.ReferenceOpen != "failed" {
		t.Errorf("control failed: %v %s", m.Outbound.Head, m.Outbound.ReferenceOpen)
	}

	// A node in the country that never probed has an empty view, never "open".
	ru2 := e.node("msk2", "RU", true)
	if m, _ = e.matrix(ru2, 4); m.Outbound == nil || m.Outbound.Head.State != "never_run" || len(m.Outbound.Targets) != 0 {
		t.Errorf("never run: %v", m.Outbound)
	}
}

func TestReachRequestsAreChecked(t *testing.T) {
	e := newEnv(t)
	de := e.node("de1", "DE", true)
	e.exec(`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_gone', 'gone', ?, 'retired', 1)`, canary)
	ctx := context.Background()
	for name, call := range map[string]func(id string) error{
		"matrix":  func(id string) error { _, err := e.matrix(id, 0); return err },
		"latency": func(id string) error { _, err := e.latency(id, 0); return err },
	} {
		if connect.CodeOf(call("")) != connect.CodeInvalidArgument || connect.CodeOf(call(strings.Repeat("x", 81))) != connect.CodeInvalidArgument {
			t.Errorf("%s: an empty or long id", name)
		}
		if connect.CodeOf(call("nod_nope")) != connect.CodeNotFound || connect.CodeOf(call("nod_gone")) != connect.CodeNotFound {
			t.Errorf("%s: a missing or retired node", name)
		}
		if err := call(de); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := e.matrix(de, 5); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("family 5: %v", err)
	}
	if _, err := e.svc.GetLatencyMap(ctx, connect.NewRequest(&nodecheckv1.GetLatencyMapRequest{NodeId: de, Family: 5})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("latency family 5: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := e.svc.GetTspuMatrix(cancelled, connect.NewRequest(&nodecheckv1.GetTspuMatrixRequest{NodeId: de})); connect.CodeOf(err) != connect.CodeCanceled {
		t.Errorf("a cancelled request: %v", err)
	}
	// A broken store answers with the plain word; the text of the failure goes to the log only.
	e.st.Close()
	_, err := e.matrix(de, 0)
	if connect.CodeOf(err) != connect.CodeInternal || err.Error() != "internal: internal error" {
		t.Errorf("store failure: %v", err)
	}
	if !strings.Contains(e.logs.String(), "nodecheck:") {
		t.Errorf("the failure is not logged")
	}
}

func TestLatencyMapGroupsWindowAndNoAddress(t *testing.T) {
	e := newEnv(t)
	de := e.node("de1", "DE", true)
	nl := e.node("nl1", "NL", true)
	msk := e.node("msk1", "RU", true)
	e.set(map[string]string{"globalping.enabled": "1"})
	e.globalping(de, 4, e.now.Add(-30*time.Minute),
		gpProbeJSON("Rostelecom "+canary, "Moscow", true, true, true, 40),
		gpProbeJSON("MTS", "Kazan", true, true, false, 0),
		gpProbeJSON("Broken", "Nowhere", true, false, false, 0))
	tcp := func(ms uint32, verdict string) string {
		return fmt.Sprintf(`{"family":"","ports":[{"port":443,"verdict":%q,"ms":%d}],"addr":%q}`, verdict, ms, canary)
	}
	ctx := context.Background()
	for _, p := range []struct {
		from string
		at   time.Time
		res  string
	}{{nl, e.now.Add(-20 * time.Minute), tcp(25, "ours")}, {nl, e.now.Add(-10 * time.Minute), tcp(0, "timeout")}, {msk, e.now.Add(-3 * time.Hour), tcp(15, "ours")}} {
		if err := e.st.AddPathProbe(ctx, p.from, de, "tcp", p.at, p.res); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.st.AddPathProbe(ctx, nl, de, "udp", e.now, tcp(1, "ours")); err != nil { // UDP probes are not round trips
		t.Fatal(err)
	}
	if err := e.st.AddPathProbe(ctx, nl, de, "tcp", e.now, `{"family":"6","ports":[{"port":443,"verdict":"ours","ms":9}]}`); err != nil { // IPv6 is another map
		t.Fatal(err)
	}
	if err := e.st.UpdateUDPPathLosses(ctx, de, []string{nl}, []store.UDPPathLoss{{SenderID: nl, TargetID: de, Ports: "8443", Sent: 10, Got: 5, OtherSenderID: msk, OtherGot: 10, CheckedAt: e.now}}); err != nil {
		t.Fatal(err)
	}

	m, err := e.latency(de, 0)
	if err != nil {
		t.Fatal(err)
	}
	e.noAddress("latency", m)
	if m.WindowHours != 24 || m.Head.State != "partial" || m.Head.Check != "ping_map" {
		t.Errorf("window=%d head=%v", m.WindowHours, m.Head)
	}
	g := map[string]*nodecheckv1.LatencyGroup{}
	for _, x := range m.Groups {
		g[x.Id] = x
	}
	if len(m.Groups) != 4 || m.Groups[0].Id != "ru" || m.Groups[3].Id != "world" {
		t.Fatalf("groups = %v", m.Groups)
	}
	// ru: Rostelecom (40 ms, 0 %), MTS (all lost), msk1 (15 ms). The invalid probe is not a point.
	if ru := g["ru"]; ru.Points != 3 || ru.RttMinMs != 15 || ru.RttMaxMs != 40 || ru.LossyPoints != 1 || ru.Worst.Name != "MTS · Kazan" || ru.Worst.LossPct != 100 || ru.LossPct != 100.0/3 {
		t.Errorf("ru = %v", ru)
	}
	// europe: nl1's TCP path (one of two timed out, 25 ms) and the UDP loss (5 of 10).
	if eu := g["europe"]; eu.Points != 2 || eu.NoPoints || eu.LossyPoints != 2 {
		t.Errorf("europe = %v", eu)
	}
	if !g["neighbors"].NoPoints || !g["world"].NoPoints || g["world"].Points != 0 || len(g["world"].Items) != 0 {
		t.Errorf("empty groups = %v %v", g["neighbors"], g["world"])
	}

	// A shorter window drops the old point; a longer one is capped.
	if m, _ = e.latency(de, 1); m.WindowHours != 1 || g["ru"] == nil || m.Groups[0].Points != 2 {
		t.Errorf("1 h: %v", m.Groups[0])
	}
	if m, _ = e.latency(de, 5000); m.WindowHours != 720 {
		t.Errorf("window = %d", m.WindowHours)
	}

	// IPv6 has the path probe of its own family only.
	if m6, err := e.svc.GetLatencyMap(ctx, connect.NewRequest(&nodecheckv1.GetLatencyMapRequest{NodeId: de, Family: 6})); err != nil || m6.Msg.Groups[2].Points != 1 || m6.Msg.Groups[2].RttAvgMs != 9 {
		t.Errorf("v6: %v %v", m6, err)
	}
}

func TestLatencyMapEmptyOfflineStale(t *testing.T) {
	e := newEnv(t)
	nl := e.node("nl1", "NL", true)
	off := e.node("off1", "DE", false)
	e.set(map[string]string{"globalping.enabled": "1"})
	if m, err := e.latency(nl, 24); err != nil || m.Head.State != "never_run" || len(m.Groups) != 4 || !m.Groups[0].NoPoints || m.Groups[1].Points != 0 {
		t.Fatalf("empty: %v %v", m, err)
	}
	e.globalping(off, 4, e.now.Add(-time.Hour), gpProbeJSON("MTS", "Kazan", true, true, true, 20))
	if m, err := e.latency(off, 24); err != nil || m.Head.State != "node_offline" || m.Groups[0].Points != 1 {
		t.Fatalf("offline: %v %v", m.GetHead(), err)
	}
	e.globalping(nl, 4, e.now.Add(-30*time.Hour), gpProbeJSON("MTS", "Kazan", true, true, true, 20))
	if m, err := e.latency(nl, 72); err != nil || m.Head.State != "stale" {
		t.Fatalf("stale: %v %v", m.GetHead(), err)
	}
}

func TestOwnProbePointsAreRoundTripsAndLoss(t *testing.T) {
	d, _ := json.Marshal(countryreach.ExtDetail{Vantages: []countryreach.Vantage{
		{State: "reach", Kind: "home", MS: 30, Network: "A", At: t0.Unix()},
		{State: "dark", Kind: "dc", Network: "B", At: t0.Unix()},
		{State: "uncertain", Kind: "home", Network: "C"},
		{State: "reach", Kind: "home", Network: "Old", At: t0.Add(-48 * time.Hour).Unix()},
	}})
	pts := ownProbePoints(string(d), t0, t0.Add(-time.Hour), "RU")
	if len(pts) != 2 || pts[0].RttMs != 30 || pts[0].Kind != "ownprobe-home" || pts[1].LossPct != 100 || pts[0].group != "ru" {
		t.Errorf("points = %+v", pts)
	}
}

// Rows written before the field existed read as 0 ms.
func TestOldOwnProbeJSONHasNoRTT(t *testing.T) {
	var d countryreach.ExtDetail
	if err := json.Unmarshal([]byte(`{"vantages":[{"key":"probe:1","state":"reach","tcp_ok":true,"port":443}]}`), &d); err != nil || d.Vantages[0].MS != 0 {
		t.Fatalf("%v %+v", err, d)
	}
	if v := probeVantages(`{"vantages":[{"key":"probe:1","state":"reach","tcp_ok":true,"port":443}]}`, t0); len(v) != 1 || v[0].Ports[0].State != "open" || v[0].Ports[0].RttMs != 0 {
		t.Errorf("old row: %v", v)
	}
	if probeVantages(`not json`, t0) != nil || probeVantages(``, t0) != nil {
		t.Errorf("a broken document gives no sites")
	}
}

func TestCountryGroups(t *testing.T) {
	for code, want := range map[string]string{"RU": "ru", "ru": "ru", "BY": "neighbors", "KZ": "neighbors", "DE": "europe", "nl": "europe", "US": "world", "JP": "world", "": "", "R": "", "RUS": ""} {
		if got := countryGroup(code); got != want {
			t.Errorf("countryGroup(%q) = %q, want %q", code, got, want)
		}
	}
}

func TestReachTextRemovesAddressesAndControls(t *testing.T) {
	for in, want := range map[string]string{
		"MTS " + canary:         "MTS <ip>",
		"a\x00b‮\n c":           "a b c",
		"2001:db8::1 at home":   "<ip> at home",
		strings.Repeat("я", 10): "яяяя…",
	} {
		max := 200
		if len([]rune(in)) == 10 {
			max = 4
		}
		if got := reachText(in, max); got != want {
			t.Errorf("reachText(%q) = %q, want %q", in, got, want)
		}
	}
}

// Rows that cannot be read hold their alerts instead of clearing them.
func TestConditionsHoldWhenTheStoreCannotBeRead(t *testing.T) {
	e := newEnv(t)
	e.st.R.Close()
	got := e.svc.Conditions(context.Background())
	if len(got) != 2 || !got[0].Hold || got[0].Kind != alertCountryMismatch || !got[1].Hold || got[1].Kind != alertFlagLost {
		t.Fatalf("conditions %+v", got)
	}
}
