//go:build !js

package nodecheck

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/node/nodecheck"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The addresses of the redaction test: the one the panel lists for the node, and the one the node goes out from (they differ, as
// behind a NAT). Neither may be in any answer, any log line, any audit row or any stored record.
const (
	nodeAddr   = "203.0.113.10"
	egressAddr = "203.0.113.77"
)

// answer is what the fake agent says of one source; a missing source answers ok with the env's country.
type answer struct {
	Country, Value, Reason, Anon, Type string
}

// fakeLink is the agent side: it records every command and answers with what the test says.
type fakeLink struct {
	mu      sync.Mutex
	live    []store.NodeLiveRow
	calls   []*agentv1.NodeCheck
	handler func(nodeID string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error)
}

func (l *fakeLink) Live(context.Context) ([]store.NodeLiveRow, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]store.NodeLiveRow(nil), l.live...), nil
}

func (l *fakeLink) NodeCheck(ctx context.Context, nodeID string, req *agentv1.NodeCheck, wait time.Duration) (*agentv1.CommandResult, error) {
	l.mu.Lock()
	l.calls = append(l.calls, req)
	h := l.handler
	l.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if h == nil {
		return nil, fmt.Errorf("no agent")
	}
	return h(nodeID, req)
}

func (l *fakeLink) asked() []*agentv1.NodeCheck {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]*agentv1.NodeCheck(nil), l.calls...)
}

type env struct {
	t    *testing.T
	ctx  context.Context
	st   *store.Store
	dir  string
	link *fakeLink
	logs *bytes.Buffer
	svc  *Service

	mu  sync.Mutex
	now time.Time

	// what the fake agent answers: the country every source says unless over has its own answer; the egress; per family.
	country   string
	countryV6 string // the country of the sources on IPv6, if not country
	egress    string
	over      map[string]answer
	// the offline data: the ASN table's answer
	asnCountry string

	web *httptest.Server
	// the files the fake web serves
	dbip, tor, drop4, drop6 []byte
	dbipStatus              int
	dbipMissing             string // a month the fake server has no file of ("2026-10")
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	oldMin := dbipMinRows
	dbipMinRows = 1000 // the files of the tests are small
	t.Cleanup(func() { dbipMinRows = oldMin })
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	// the clock starts a minute into the node's slot of the day, so that a test that moves it by hours does not step over the slot by chance
	e := &env{t: t, ctx: ctx, st: st, dir: t.TempDir(), logs: &bytes.Buffer{}, now: time.Unix(slotStart("nod_1", time.Unix(1_791_100_000, 0))+60, 0).UTC(),
		country: "NL", egress: egressAddr, over: map[string]answer{}, asnCountry: "NL", dbipStatus: http.StatusOK}
	e.link = &fakeLink{}
	e.link.handler = e.agent
	e.addNode("nod_1", "ams1", nodeAddr, "NL")
	e.dbip = dbipFileFor(map[string]string{"203.0.113.0": "NL"}, 5)
	e.tor, e.drop4, e.drop6 = []byte("198.51.100.1\n198.51.100.2\n"), []byte(`{"cidr":"192.0.2.0/24","sblid":"SBL1","rir":"x"}`+"\n"+`{"type":"metadata","copyright":"x"}`+"\n"), []byte(`{"cidr":"2001:db8::/32","sblid":"SBL2"}`+"\n")
	e.web = httptest.NewServer(http.HandlerFunc(e.serveWeb))
	t.Cleanup(e.web.Close)
	e.svc = e.newService()
	return e
}

func (e *env) clock() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.now
}

func (e *env) advance(d time.Duration) {
	e.mu.Lock()
	e.now = e.now.Add(d)
	e.mu.Unlock()
}

// newService is a service on the env's store: a second call is the panel after a restart.
func (e *env) newService() *Service {
	log := slog.New(slog.NewTextHandler(&lockedWriter{w: e.logs}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := New(e.st, nil, log, e.clock)
	s.link = e.link
	s.resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "node.example.com" {
			return []netip.Addr{netip.MustParseAddr(egressAddr)}, nil
		}
		return nil, fmt.Errorf("no such host")
	}
	s.SetIPRegion(IPRegionConfig{
		DataDir: e.dir,
		HTTP:    e.web.Client(),
		ASN: func(a netip.Addr) (uint32, string, string) {
			if a == netip.MustParseAddr(egressAddr) {
				return 64500, e.asnCountry, "Example Hosting\x00 Ltd"
			}
			return 0, "", ""
		},
		urls: geoURLs{DBIP: e.web.URL + "/dbip-%s.csv.gz", TorExits: e.web.URL + "/tor", DROP4: e.web.URL + "/drop4", DROP6: e.web.URL + "/drop6"},
	})
	s.geo.refresh(e.ctx) // the panel's own data: DB-IP's file and the lists
	return s
}

type lockedWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func (e *env) serveWeb(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/dbip-"):
		if e.dbipStatus != http.StatusOK || (e.dbipMissing != "" && strings.Contains(r.URL.Path, e.dbipMissing)) {
			if e.dbipStatus == http.StatusOK {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(e.dbipStatus)
			return
		}
		w.Write(e.dbip)
	case r.URL.Path == "/tor":
		w.Write(e.tor)
	case r.URL.Path == "/drop4":
		w.Write(e.drop4)
	case r.URL.Path == "/drop6":
		w.Write(e.drop6)
	default:
		http.NotFound(w, r)
	}
}

func (e *env) addNode(id, name, addr, cc string) {
	e.t.Helper()
	if _, err := e.st.W.ExecContext(e.ctx, `INSERT INTO node (id, name, address, country_code, state, agent_caps, created_at) VALUES (?, ?, ?, ?, 'active', ?, 1)`, id, name, addr, cc, agentcap.IPRegion); err != nil {
		e.t.Fatal(err)
	}
	e.link.mu.Lock()
	e.link.live = append(e.link.live, store.NodeLiveRow{NodeID: id, State: "active", Connected: true, Exists: true, AgentCaps: []string{agentcap.IPRegion}})
	e.link.mu.Unlock()
}

func (e *env) setLive(id string, connected bool, caps ...string) {
	e.link.mu.Lock()
	defer e.link.mu.Unlock()
	for i := range e.link.live {
		if e.link.live[i].NodeID == id {
			e.link.live[i].Connected, e.link.live[i].AgentCaps = connected, caps
		}
	}
}

func (e *env) setAddress(id, addr string) {
	e.t.Helper()
	if _, err := e.st.W.ExecContext(e.ctx, `UPDATE node SET address = ? WHERE id = ?`, addr, id); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) setCountry(id, cc string) {
	e.t.Helper()
	if _, err := e.st.W.ExecContext(e.ctx, `UPDATE node SET country_code = ? WHERE id = ?`, cc, id); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) node(id string) store.NodeRow {
	e.t.Helper()
	n, err := e.st.Node(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

// agent is the fake agent's answer to a command: every source asked answers (ok, the env's country) unless over says otherwise. A
// family 6 command is answered for the sources it asks about only.
func (e *env) agent(_ string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
	var out struct {
		Egress  string           `json:"egress"`
		Sources []map[string]any `json:"sources"`
	}
	out.Egress = e.egress
	if req.Family == 6 {
		out.Egress = "2001:db8::77"
	}
	for _, id := range req.Sources {
		a, ok := e.over[id]
		if !ok {
			a = answer{Reason: "ok", Country: e.country}
			if req.Family == 6 && e.countryV6 != "" {
				a.Country = e.countryV6
			}
		}
		if a.Reason == "" {
			a.Reason = "ok"
		}
		m := map[string]any{"id": id, "reason": a.Reason, "ms": 120}
		if info, known := knownSources()[id]; known && info.Group == nodecheck.Flags {
			v := a.Value
			if v == "" && a.Reason == "ok" {
				v = "yes"
				if id == "search_captcha" {
					v = "no"
				}
			}
			m["value"] = v
		} else if a.Reason == "ok" {
			m["country"] = a.Country
		}
		if a.Anon != "" {
			m["anon"] = a.Anon
		}
		if a.Type != "" {
			m["type"] = a.Type
		}
		out.Sources = append(out.Sources, m)
	}
	b, _ := json.Marshal(out)
	return &agentv1.CommandResult{Ok: true, Params: map[string]string{"result": string(b)}}, nil
}

// runBoth runs the check on a node as the scheduler does, in this goroutine.
func (e *env) runBoth(id, trigger string) {
	e.t.Helper()
	e.svc.runNode(e.ctx, kinds[kindIPRegion], kindIPRegion, e.node(id), trigger)
}

func (e *env) row(id string, family int64) store.NodeCheckRow {
	e.t.Helper()
	rows, err := e.st.NodeChecks(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, r := range rows {
		if r.Kind == kindIPRegion && r.Family == family {
			return r
		}
	}
	e.t.Fatalf("no ip_region row of family %d for %s", family, id)
	return store.NodeCheckRow{}
}

func (e *env) rec(id string, family int64) record {
	r := e.row(id, family)
	return decodeRecord(&r)
}

// dbipFileFor makes a DB-IP Lite CSV.gz: the given start addresses (each a range of 256 addresses with the country), padded with
// filler rows up to n thousand rows... the padding is in the 10.x space, which no test looks up.
func dbipFileFor(ranges map[string]string, padK int) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	for start, cc := range ranges {
		a := netip.MustParseAddr(start).As4()
		end := a
		end[3] = 255
		fmt.Fprintf(zw, "%s,%s,%s\n", start, netip.AddrFrom4(end), cc)
	}
	for i := 0; i < padK*1000; i++ {
		fmt.Fprintf(zw, "10.%d.%d.0,10.%d.%d.255,DE\n", i/256/256%256, i/256%256, i/256/256%256, i/256%256)
	}
	zw.Close()
	return buf.Bytes()
}

// get reads the RPC answer of a node.
func (e *env) get(id string) *nodecheckv1.GetIpRegionResponse {
	e.t.Helper()
	r, err := e.svc.GetIpRegion(e.ctx, connect.NewRequest(&nodecheckv1.GetIpRegionRequest{NodeId: id}))
	if err != nil {
		e.t.Fatal(err)
	}
	return r.Msg
}
