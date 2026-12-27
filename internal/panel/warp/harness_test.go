package warp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// fakeCF is a stand-in for the Cloudflare client API: it checks the request the way the real one is picky about
// (path version, user agent, key, terms timestamp) and hands out registrations whose secrets all contain "SECRET",
// so a test can look for them everywhere. The real API is never contacted by any test.
type fakeCF struct {
	t   *testing.T
	srv *httptest.Server

	mu         sync.Mutex
	version    string // the path version it accepts
	regs       map[string]*fakeReg
	calls      []string // "POST /reg", "GET /reg/<id>", "DELETE /reg/<id>"
	posts      []http.Header
	bodies     []map[string]any
	n          int
	rate429    int    // the next registrations answer 429 this many times
	endpoint   string // what peers[0].endpoint.v4 says
	onRegister func() // runs inside a POST, before the answer
	onGet      func() // runs inside a GET of a device, before the answer
	noAnswer   bool   // a GET of a device is held, without an answer, until the panel gives it up
	getStatus  int    // a GET of a device answers this instead; -1 cuts the connection
	foreign    bool   // getStatus comes with a page that is not the API's
	retryAfter string // the Retry-After of a refused registration
	issued     []string
	// WARP+ keys the fake knows: key -> "ok" (Cloudflare takes it), "limit" (it is on all the devices it allows), "429",
	// "down" (the connection is cut); a key that is not listed is invalid. bound records the PUT bodies in order.
	keys  map[string]string
	bound []string
}

type fakeReg struct {
	id, token, license string
	deleted            bool
	boundKey           string // the WARP+ key bound to this device (a "one" key counts the devices)
	endpoint           string
	kind               string // account_type; "" is "free"
}

func newFakeCF(t *testing.T) *fakeCF {
	f := &fakeCF{t: t, version: "v0a5641", regs: map[string]*fakeReg{}, endpoint: "162.159.192.1:0", keys: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeCF) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/"+f.version)
	if !strings.HasPrefix(r.URL.Path, "/"+f.version+"/") {
		http.Error(w, `{"success":false,"errors":[{"code":1006,"message":"Registration not found"}]}`, http.StatusNotFound)
		return
	}
	f.calls = append(f.calls, r.Method+" "+path)
	switch {
	case r.Method == http.MethodPost && path == "/reg":
		f.posts = append(f.posts, r.Header.Clone())
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.bodies = append(f.bodies, body)
		if f.rate429 > 0 {
			f.rate429--
			if f.retryAfter != "" {
				w.Header().Set("Retry-After", f.retryAfter)
			}
			http.Error(w, `{"success":false,"errors":[{"code":10000,"message":"Too many requests"}]}`, http.StatusTooManyRequests)
			return
		}
		if f.onRegister != nil {
			f.mu.Unlock()
			f.onRegister()
			f.mu.Lock()
		}
		f.n++
		reg := &fakeReg{id: fmt.Sprintf("dev-SECRET-%d", f.n), token: fmt.Sprintf("tok-SECRET-%d", f.n), license: fmt.Sprintf("LIC-SECRET-%d", f.n), endpoint: f.endpoint}
		f.regs[reg.id] = reg
		f.issued = append(f.issued, reg.id, reg.token, reg.license)
		f.answer(w, reg, true)
	case r.Method == http.MethodPut && strings.HasPrefix(path, "/reg/") && strings.HasSuffix(path, "/account"):
		reg := f.regs[strings.TrimSuffix(strings.TrimPrefix(path, "/reg/"), "/account")]
		if reg == nil || reg.deleted {
			http.Error(w, `{"success":false,"errors":[{"code":1006,"message":"Registration not found"}]}`, http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+reg.token {
			http.Error(w, `{"success":false,"errors":[{"code":1001,"message":"Unauthorized"}]}`, http.StatusUnauthorized)
			return
		}
		var body struct {
			License string `json:"license"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.bound = append(f.bound, body.License)
		switch f.keys[body.License] {
		case "ok":
			reg.kind = "unlimited"
			_, _ = fmt.Fprintf(w, `{"id":"acc","account_type":"unlimited","license":%q}`, body.License)
		case "one": // a key that allows one device: a live device holding it refuses the next one
			for _, other := range f.regs {
				if other != reg && !other.deleted && other.boundKey == body.License {
					http.Error(w, `{"success":false,"errors":[{"code":2002,"message":"Maximum number of devices reached for `+body.License+`"}]}`, http.StatusBadRequest)
					return
				}
			}
			reg.kind, reg.boundKey = "unlimited", body.License
			_, _ = fmt.Fprintf(w, `{"id":"acc","account_type":"unlimited","license":%q}`, body.License)
		case "limit":
			http.Error(w, `{"success":false,"errors":[{"code":2002,"message":"Maximum number of devices reached for `+body.License+`"}]}`, http.StatusBadRequest)
		case "429":
			http.Error(w, `{"success":false,"errors":[{"code":10000,"message":"Too many requests"}]}`, http.StatusTooManyRequests)
		case "down":
			panic(http.ErrAbortHandler) // the connection is cut: the panel sees no answer
		default:
			http.Error(w, `{"success":false,"errors":[{"code":2001,"message":"Invalid license key `+body.License+`"}]}`, http.StatusBadRequest)
		}
	case strings.HasPrefix(path, "/reg/"):
		id := strings.TrimPrefix(path, "/reg/")
		if r.Method == http.MethodGet {
			if f.onGet != nil {
				f.onGet()
			}
			if f.noAnswer {
				<-r.Context().Done()
				return
			}
			switch {
			case f.getStatus < 0:
				panic(http.ErrAbortHandler)
			case f.getStatus > 0:
				body := `{"result":null,"success":false,"errors":[{"code":1006,"message":"Registration not found"}],"messages":[]}`
				if f.foreign {
					body = "Not Found"
				}
				http.Error(w, body, f.getStatus)
				return
			}
		}
		reg := f.regs[id]
		if reg == nil || reg.deleted {
			http.Error(w, `{"success":false,"errors":[{"code":1006,"message":"Registration not found"}]}`, http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+reg.token {
			http.Error(w, `{"success":false,"errors":[{"code":1001,"message":"Unauthorized"}]}`, http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodDelete {
			reg.deleted = true
			w.WriteHeader(http.StatusNoContent)
			return
		}
		f.answer(w, reg, false)
	default:
		http.NotFound(w, r)
	}
}

// answer is the device JSON. Like the real API, only the registration answer carries "token" (checked live,
// 2026-10-01: GET /reg/{id} has none), so a refresh must not need it.
func (f *fakeCF) answer(w http.ResponseWriter, reg *fakeReg, withToken bool) {
	w.Header().Set("Content-Type", "application/json")
	token := ""
	if withToken {
		token = fmt.Sprintf(`"token":%q,`, reg.token)
	}
	kind := reg.kind
	if kind == "" {
		kind = "free"
	}
	_, _ = fmt.Fprintf(w, `{"id":%q,%s"account":{"id":"acc","account_type":%q,"license":%q},
	"config":{"client_id":"AbCd","interface":{"addresses":{"v4":"172.16.0.2","v6":"2001:db8:110::2"}},
	"peers":[{"public_key":"bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo=","endpoint":{"host":"engage.cloudflareclient.com:2408","v4":%q,"v6":"[2606:4700:d0::a29f:c001]:0","ports":[2408,500,1701,4500]}}]}}`,
		reg.id, token, kind, reg.license, reg.endpoint)
}

func (f *fakeCF) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeCF) count(prefix string) int {
	n := 0
	for _, c := range f.callLog() {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// revoke makes Cloudflare forget the i-th device.
func (f *fakeCF) revoke(i int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.regs[fmt.Sprintf("dev-SECRET-%d", i)].deleted = true
}

func (f *fakeCF) reg(i int) *fakeReg {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.regs[fmt.Sprintf("dev-SECRET-%d", i)]
}

// env is a Service on a real store with a fake Cloudflare, a fake clock and a captured log.
type env struct {
	t      *testing.T
	ctx    context.Context
	st     *store.Store
	cf     *fakeCF
	s      *Service
	log    *bytes.Buffer
	now    time.Time
	sleeps []time.Duration
	stepUp func(context.Context) error
	steps  int
	kicks  int
	onKick func() // runs at every StateChanged (a test plays the node applying the new state)
	online map[string]int
	live   map[string]bool
	dns    map[string][]netip.Addr
	secret []string // secrets the test knows besides what the fake issued (private keys)
	paused bool     // the node confirmed a state with WARP paused (WarpPauseApplied); under mu
	mu     sync.Mutex

	// WarpReach: what the fake node answers (nil = an error) and the lists it was asked about, in order; under mu.
	reach      reachFn
	reachAsked [][]string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	key := make([]byte, vault.KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	v, err := vault.New(key)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, ctx: ctx, st: st, cf: newFakeCF(t), log: &bytes.Buffer{}, now: time.Unix(1_791_100_000, 0),
		live: map[string]bool{}, dns: map[string][]netip.Addr{}}
	e.stepUp = func(context.Context) error { e.steps++; return nil }
	e.s, err = New(st, v, (*envFleet)(e), Config{
		StepUp: func(ctx context.Context) error { return e.stepUp(ctx) },
		Actor:  func(context.Context) string { return "adm_test" },
		NewClient: func(Params) (*Client, error) {
			c := NewClientFor(e.cf.srv.URL, e.cf.srv.Client())
			c.sleep = func(context.Context, time.Duration) error { return nil }
			return c, nil
		},
		Resolver: func(_ context.Context, host string) ([]netip.Addr, error) {
			if a, ok := e.dns[host]; ok {
				return a, nil
			}
			return nil, fmt.Errorf("no such host")
		},
		Backoff: []time.Duration{time.Second, 4 * time.Second},
		Pause:   func() time.Duration { return 3 * time.Second },
		Sleep: func(_ context.Context, d time.Duration) error {
			e.mu.Lock()
			e.sleeps = append(e.sleeps, d)
			e.mu.Unlock()
			return nil
		},
		Now: func() time.Time { return e.now },
		Log: slog.New(slog.NewTextHandler(e.log, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// envFleet is the fake fleet: live nodes and a count of StateChanged calls.
type envFleet env

func (f *envFleet) Live(context.Context) ([]store.NodeLiveRow, error) {
	rows := make([]store.NodeLiveRow, 0, len(f.live))
	for id, connected := range f.live {
		rows = append(rows, store.NodeLiveRow{NodeID: id, State: "active", Exists: connected, Connected: connected})
	}
	return rows, nil
}
func (f *envFleet) NodeLive(_ context.Context, nodeID string) (store.NodeLiveRow, error) {
	return store.NodeLiveRow{NodeID: nodeID, State: "active", Exists: f.live[nodeID], Connected: f.live[nodeID]}, nil
}
func (f *envFleet) OnlineByInbound(context.Context) map[string]int { return f.online }
func (f *envFleet) WarpPauseApplied(context.Context, string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.paused
}
func (f *envFleet) StateChanged() {
	f.kicks++
	if f.onKick != nil {
		f.onKick()
	}
}

// addNode inserts an active node whose last Hello listed caps (default warp/1).
func (e *env) addNode(name string, caps ...string) string {
	e.t.Helper()
	if caps == nil {
		caps = []string{"doctor/1", agentcap.Warp}
	}
	id := "nod_" + name
	if _, err := e.st.W.ExecContext(e.ctx, `INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, ?, 'active', 1)`, id, name, name+".example.com"); err != nil {
		e.t.Fatal(err)
	}
	if _, _, err := e.st.NodeHello(e.ctx, id, 1, store.HelloInfo{AgentVersion: "0.3.0", Instance: "i-1", Caps: caps}, e.now); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// code is the Connect code of err, and its message.
func code(err error) (connect.Code, string) {
	if err == nil {
		return 0, ""
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce.Code(), ce.Message()
	}
	return connect.CodeUnknown, err.Error()
}

func (e *env) wantErr(err error, c connect.Code, msg string) {
	e.t.Helper()
	gotC, gotM := code(err)
	if err == nil || gotC != c || gotM != msg {
		e.t.Fatalf("error = %v (%v %q), want %v %q", err, gotC, gotM, c, msg)
	}
}

func (e *env) audits() []store.AuditRow {
	e.t.Helper()
	rows, err := e.st.ListAudit(e.ctx, "", 0, 100)
	if err != nil {
		e.t.Fatal(err)
	}
	return rows
}

func (e *env) auditActions() []string {
	var out []string
	for _, r := range e.audits() {
		out = append(out, r.Action)
	}
	return out
}

// noSecrets fails when a secret the fake issued, or a private key the test recorded, shows up in the captured log,
// in an audit row, or in any of the given proto messages (JSON and wire form).
func (e *env) noSecrets(msgs ...proto.Message) {
	e.t.Helper()
	e.cf.mu.Lock()
	secrets := append(append([]string(nil), e.cf.issued...), e.secret...)
	e.cf.mu.Unlock()
	if len(secrets) == 0 {
		e.t.Fatal("test bug: no secrets to look for")
	}
	var hay []string
	hay = append(hay, e.log.String())
	for _, r := range e.audits() {
		hay = append(hay, r.Params, r.Action, r.Result)
	}
	for _, m := range msgs {
		j, _ := protojson.Marshal(m)
		w, _ := proto.Marshal(m)
		hay = append(hay, string(j), string(w))
	}
	for _, sec := range secrets {
		for _, h := range hay {
			if strings.Contains(h, sec) {
				e.t.Fatalf("secret %q leaked into %q", sec[:8]+"...", truncate(h))
			}
		}
	}
}

func truncate(s string) string {
	if len(s) > 120 {
		return s[:120] + "..."
	}
	return s
}

func (e *env) rpc() rpc { return rpc{e.s} }

// autoReregister turns the owner's switch on.
func (e *env) autoReregister() {
	e.t.Helper()
	if _, err := e.rpc().UpdateWarpRegistrationParams(e.ctx, connect.NewRequest(&adminv1.UpdateWarpRegistrationParamsRequest{
		Params: &adminv1.WarpRegistrationParams{AutoReregister: true}})); err != nil {
		e.t.Fatal(err)
	}
}
