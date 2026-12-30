package fleet

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	routergatev1 "github.com/mistgate/mistgate/gen/mistgate/routergate/v1"
	"github.com/mistgate/mistgate/gen/mistgate/routergate/v1/routergatev1connect"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/routergate"
	"github.com/mistgate/mistgate/internal/panel/routergate/routergaterpc"
	"github.com/mistgate/mistgate/internal/panel/routers"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/routerlink"
)

const (
	gateDomain  = "r.example.com"
	gatePin     = "03d66dd08835c1ca3f128cceacd1f31ac94163096b20f445ae84285bc0832d72"
	gateAccount = "https://acme-v02.api.letsencrypt.org/acme/acct/123"
)

// gateRig is a panel with a node on the link (the gate to be), the owner's RouterGateService and one router of alice's.
type gateRig struct {
	*linkRig
	keys      *routergate.Keys
	api       routergatev1connect.RouterGateServiceClient
	routers   *routers.Service
	key       ed25519.PrivateKey // the router's
	panel     ed25519.PublicKey
	dev       store.AccessDevice
	logs      bytes.Buffer
	caa       []string // the issue values the DNS has
	caaErr    error
	lookup    func(host string) ([]netip.Addr, error)
	own       []string // the names the panel's nodes and services have
	noSite    bool     // the node has no site of its own on 443
	changed   int
	turn      string // the number of the panel's last answer
	sent      []byte // its last poll
	old       bool   // the router's version does not know the number
	stepUp    error  // of a session without a fresh step-up
	rev       uint64 // of the last DesiredState
	hash      string
	role      *agentv1.RouterGateRole // of the last DesiredState
	seq       uint64                  // of the stats batches
	last      int64                   // the router's last command
	switchOff bool                    // "remote sign-in" of the router
}

func newGateRig(t *testing.T) *gateRig {
	t.Helper()
	g := &gateRig{linkRig: newLinkRig(t, "gate-node"), key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{6}, 32)),
		dev: store.AccessDevice{ID: "dev_g", KeyHash: bytes.Repeat([]byte{1}, 32)}}
	e := g.e
	log := slog.New(slog.NewTextHandler(&g.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.f.log = log
	g.keys = routergate.NewKeys(e.v.Derive)
	g.lookup = func(string) ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("192.0.2.10")}, nil }
	now := func() time.Time { return g.now }
	e.f.cfg.RouterGateRole = func(ctx context.Context, n store.NodeRow) (*agentv1.RouterGateRole, []string, error) {
		return g.keys.NodeRole(ctx, e.st, n.ID, g.now)
	}
	e.exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_g', 'g', 1)`)
	e.exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_g', 'alice', 'grp_g', 1, x'01', x'02', 1)`)
	e.exec(`INSERT INTO device (id, user_id, kind, hwid_hash, key_hash, enrol_token_hash, first_seen_at, last_seen_at, created_at)
		VALUES ('dev_g', 'usr_g', 'link', ?, ?, ?, 1, 1, 1)`, bytes.Repeat([]byte{7}, 32), g.dev.KeyHash, bytes.Repeat([]byte{8}, 32))

	seed := bytes.Repeat([]byte{5}, 32)
	g.panel = ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	g.routers = routers.New(e.st, seed, routers.PaceVPS, now)
	g.routers.Gate, g.routers.Changed = g.keys, func() { g.changed++ }

	admin := routergate.Admin{Store: e.st, Keys: g.keys, StepUp: func(context.Context) error { return g.stepUp },
		PanelNames: func() []string { return []string{"https://panel.example.org/sub", "agent.example.org:443"} },
		OwnHosts:   func(context.Context) ([]string, error) { return g.own, nil },
		Specs:      e.f.InboundSpecs,
		Live: func(context.Context) ([]store.NodeLiveRow, error) {
			return []store.NodeLiveRow{{NodeID: g.nodeID, Connected: true}}, nil
		},
		// The node's own site on 443: here that of a subscription host.
		HostRole: func(id string) (plugin.SubHostRole, bool) {
			return plugin.SubHostRole{Names: []string{"sub.example.net"}, Path: "/x", SiteName: "site.example.net"}, id == g.nodeID && !g.noSite
		},
		Lookup: func(_ context.Context, host string) ([]netip.Addr, error) { return g.lookup(host) },
		LookupCAA: func(_ context.Context, name string) ([]string, []string, bool, error) {
			if name != gateDomain { // a name under it has no records of its own
				return nil, nil, false, nil
			}
			return g.caa, nil, len(g.caa) > 0, g.caaErr
		},
		Changed: func() { g.changed++ }, Now: now, Log: log}
	mux := http.NewServeMux()
	mux.Handle(routergaterpc.Handler(admin))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	g.api = routergatev1connect.NewRouterGateServiceClient(srv.Client(), srv.URL)
	return g
}

// frames keeps what the node was sent.
func (g *gateRig) frames(out LinkOut) *agentv1.DesiredState {
	g.t.Helper()
	if out.Close != nil {
		g.t.Fatalf("closed: %+v", out.Close)
	}
	var got *agentv1.DesiredState
	for _, f := range linkFrames(g.t, out) {
		if ds := f.GetDesiredState(); ds != nil {
			got, g.rev, g.hash, g.role = ds, ds.Revision, ds.StateHash, ds.GetSettings().GetRouterGate()
		}
	}
	return got
}

// poke is what StateChanged does to a node on the link.
func (g *gateRig) poke() *agentv1.DesiredState {
	g.t.Helper()
	g.now = g.now.Add(time.Second)
	return g.frames(g.call(LinkIn{Kind: LinkDesired}))
}

func (g *gateRig) hello(generation uint64, instance string, rev uint64, hash string) *agentv1.DesiredState {
	g.t.Helper()
	g.now = g.now.Add(time.Second)
	g.open(generation)
	m := hello(instance, rev, hash)
	m.GetHello().Capabilities = []string{agentcap.RouterGate}
	return g.frames(g.frame(m))
}

func (g *gateRig) applied(revision uint64) {
	g.t.Helper()
	g.now = g.now.Add(time.Second)
	g.frames(g.frame(&agentv1.ConnectRequest{Message: &agentv1.ConnectRequest_ApplyResult{ApplyResult: &agentv1.ApplyResult{
		Revision: revision, StateHash: g.hash, Status: agentv1.ApplyStatus_APPLY_STATUS_APPLIED}}}))
}

func (g *gateRig) report(s *agentv1.RouterGateStatus) {
	g.t.Helper()
	g.now = g.now.Add(time.Second)
	g.seq++
	m := statsBatch(g.now.Unix()-1, g.now.Unix(), nil, nil)
	m.Seq, m.GetStats().RouterGate = g.seq, s
	g.frames(g.frame(m))
}

// ready sets the gate up, has the node report it running and the router make itself known, with its CAA record in the DNS.
func (g *gateRig) ready() {
	g.t.Helper()
	g.hello(1, "instance-gate", 0, "")
	if _, err := g.api.SetRouterGate(g.e.ctx, connect.NewRequest(&routergatev1.SetRouterGateRequest{NodeId: g.nodeID, Domain: gateDomain})); err != nil {
		g.t.Fatal(err)
	}
	if ds := g.poke(); ds == nil || g.role.GetName() != "gate."+gateDomain || len(g.role.GetLogins()) != 0 {
		g.t.Fatalf("the role of a gate without sign-ins = %v", ds)
	}
	g.applied(g.rev)
	g.report(&agentv1.RouterGateStatus{Name: "gate." + gateDomain, PinSha256: gatePin})
	g.hi()
	g.poll(nil)
	g.caa = []string{"letsencrypt.org; validationmethods=tls-alpn-01; accounturi=" + gateAccount}
}

// hi is the hello of the router.
func (g *gateRig) hi() {
	g.t.Helper()
	seal, err := routerlink.Seal(g.key, routerlink.LabelHello, map[string]any{"v": 1, "device_id": g.dev.ID,
		"key": routerlink.Text(g.key.Public().(ed25519.PublicKey)), "n": routerlink.Text(bytes.Repeat([]byte{7}, 16))})
	if err != nil {
		g.t.Fatal(err)
	}
	if _, err := g.routers.Hello(g.e.ctx, g.dev, seal); err != nil {
		g.t.Fatal(err)
	}
}

// poll is one request of the router; login is the field of that name, nil = none.
func (g *gateRig) poll(login map[string]string, results ...routerlink.Result) routerlink.Answer {
	g.t.Helper()
	g.now = g.now.Add(time.Second)
	m := map[string]any{"v": 1, "device_id": g.dev.ID, "panel_key": routerlink.Text(g.panel), "n": routerlink.Text(bytes.Repeat([]byte{7}, 16)),
		"last": g.last, "level": "full", "remote_login": !g.switchOff, "acme_account": gateAccount}
	if !g.old {
		m["turn"] = g.turn
	}
	if login != nil {
		m["login"] = login
	}
	if len(results) > 0 {
		m["results"] = results
	}
	body, err := routerlink.Seal(g.key, routerlink.LabelPoll, m)
	if err != nil {
		g.t.Fatal(err)
	}
	answer, err := g.routers.Poll(g.e.ctx, g.dev, body)
	if err != nil {
		g.t.Fatal(err)
	}
	var a routerlink.Answer
	if !ed25519.Verify(g.panel, append([]byte(routerlink.LabelAnswer+"\n"), answer[64:]...), answer[:64]) || json.Unmarshal(answer[64:], &a) != nil {
		g.t.Fatal("not the panel's answer")
	}
	g.turn, g.sent = a.Turn, body
	if a.Stale && !g.old {
		return g.poll(login, results...)
	}
	return a
}

func (g *gateRig) get() *routergatev1.GetRouterLoginResponse {
	g.t.Helper()
	res, err := g.api.GetRouterLogin(g.e.ctx, connect.NewRequest(&routergatev1.GetRouterLoginRequest{DeviceId: g.dev.ID}))
	if err != nil {
		g.t.Fatal(err)
	}
	return res.Msg
}

func (g *gateRig) openLogin() (*routergatev1.RouterLogin, error) {
	res, err := g.api.OpenRouterLogin(g.e.ctx, connect.NewRequest(&routergatev1.OpenRouterLoginRequest{DeviceId: g.dev.ID}))
	if err != nil {
		return nil, err
	}
	return res.Msg.Login, nil
}

// everything is every value of every table, the logs and the session's state.
func (g *gateRig) everything() string {
	g.t.Helper()
	var out strings.Builder
	out.WriteString(g.logs.String())
	out.WriteString(g.state)
	rows, err := g.e.st.R.QueryContext(g.e.ctx, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		g.t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			g.t.Fatal(err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	for _, table := range tables {
		rows, err := g.e.st.R.QueryContext(g.e.ctx, `SELECT * FROM "`+table+`"`)
		if err != nil {
			g.t.Fatal(table, err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			values := make([]any, len(cols))
			for i := range values {
				values[i] = new(any)
			}
			if err := rows.Scan(values...); err != nil {
				g.t.Fatal(table, err)
			}
			for _, v := range values {
				fmt.Fprintf(&out, "%s|", *v.(*any))
			}
		}
		rows.Close()
	}
	return out.String()
}

type loginOpenArgs struct {
	ID   string
	Name string
	Gate struct {
		Addrs            []string
		Port             int
		SNI              string
		Path, Pin, Token string
	}
	TicketSHA256 string `json:"ticket_sha256"`
	TicketS      int    `json:"ticket_s"`
	IdleS        int    `json:"idle_s"`
	MaxS         int    `json:"max_s"`
}

// The whole way: set the gate, open, the node confirms, the router takes login.open, is ready, the owner gets the link and ends
// it. Nothing that signs in is written anywhere on the way.
func TestRouterLoginFromOpenToClose(t *testing.T) {
	g := newGateRig(t)
	if res, err := g.api.GetRouterGate(g.e.ctx, connect.NewRequest(&routergatev1.GetRouterGateRequest{})); err != nil || !res.Msg.Gate.CaaRequired || res.Msg.Gate.Domain != "" {
		t.Fatalf("no gate yet = %v, %v", res, err)
	}
	if got := g.get().Blocked; !slices.Equal(got, []string{"not_set_up", "not_linked"}) {
		t.Fatalf("blocked = %v", got)
	}
	g.ready()
	g.caa = nil
	record := gateDomain + `. CAA 0 issue "letsencrypt.org; validationmethods=tls-alpn-01; accounturi=` + gateAccount + `"`
	if got := g.get(); !slices.Equal(got.Blocked, []string{"needs_caa"}) || got.CaaRecord != record || got.Login != nil {
		t.Fatalf("without the record = %v", got)
	}
	if _, err := g.openLogin(); err == nil || connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.HasSuffix(err.Error(), "router_login_needs_caa") {
		t.Fatalf("open without the record: %v", err)
	}
	g.caaErr = context.DeadlineExceeded
	if got := g.get(); !slices.Equal(got.Blocked, []string{"caa_unknown"}) {
		t.Fatalf("the DNS did not answer: %v", got.Blocked)
	}
	g.caaErr, g.caa = nil, []string{"letsencrypt.org; validationmethods=tls-alpn-01; accounturi=" + gateAccount}

	l, err := g.openLogin()
	if err != nil || l.State != "preparing" || l.Url != "" || !l.CaaPresent || !strings.HasPrefix(l.Id, "lgn_") {
		t.Fatalf("open = %v, %v", l, err)
	}
	if _, err := g.openLogin(); err == nil || !strings.HasSuffix(err.Error(), "router_login_open") {
		t.Fatalf("a second open: %v", err)
	}
	if a := g.poll(nil); a.Cmd != nil || a.EveryS != 5 {
		t.Fatalf("before the node has it: %+v", a)
	}
	if ds := g.poke(); ds == nil || len(g.role.Logins) != 1 || len(g.role.Routers) != 1 || g.role.Logins[0].Name != g.role.Routers[0] {
		t.Fatalf("the role with the sign-in = %v", g.role)
	}
	role, sent := g.role, g.rev
	g.applied(sent - 1) // the settings before: they did not hold it
	if a := g.poll(nil); a.Cmd != nil || g.get().Login.State != "preparing" {
		t.Fatalf("another revision confirmed the sign-in: %+v", a.Cmd)
	}
	g.applied(sent)
	a := g.poll(nil)
	if a.Cmd == nil || a.Cmd.Act != "login.open" || g.get().Login.State != "asking" {
		t.Fatalf("after the confirmation: %+v", a)
	}
	var args loginOpenArgs
	if err := json.Unmarshal(a.Cmd.Args, &args); err != nil {
		t.Fatal(err)
	}
	token := sha256.Sum256([]byte(args.Gate.Token))
	if args.ID != l.Id || args.Name != role.Routers[0] || len(args.Name) != 16+1+len(gateDomain) || !strings.HasSuffix(args.Name, "."+gateDomain) ||
		!slices.Equal(args.Gate.Addrs, []string{"192.0.2.10"}) || args.Gate.Port != 443 || args.Gate.SNI != role.Name || args.Gate.Path != role.Path ||
		args.Gate.Pin != gatePin || len(args.Gate.Token) != 43 || !bytes.Equal(token[:], role.Logins[0].TokenSha256) ||
		len(args.TicketSHA256) != 64 || args.TicketS != 300 || args.IdleS != 900 || args.MaxS != 14400 {
		t.Fatalf("args = %s", a.Cmd.Args)
	}
	if again := g.poll(nil); again.Cmd == nil || !bytes.Equal(again.Cmd.Args, a.Cmd.Args) || again.Cmd.Seq != a.Cmd.Seq {
		t.Fatalf("the answer was lost: %+v", again)
	}

	g.last = a.Cmd.Seq
	done := routerlink.Result{Seq: a.Cmd.Seq, Act: "login.open", State: "done"}
	if a := g.poll(map[string]string{"id": l.Id, "state": "waiting_consent"}, done); a.EveryS != 5 || a.Cmd != nil {
		// two minutes after a command the pace is that of one on its way
		t.Fatalf("waiting at home: %+v", a)
	}
	g.now = g.now.Add(3 * time.Minute)
	if a := g.poll(map[string]string{"id": l.Id, "state": "waiting_consent"}); a.EveryS != 15 {
		t.Fatalf("waiting at home: every %d", a.EveryS)
	}
	g.poll(map[string]string{"id": l.Id, "state": "ready"})
	g.stepUp = errors.New("no fresh step-up") // only the opening asks for one, not the link that is ready
	got := g.get().Login
	g.stepUp = nil
	ticket, ok := strings.CutPrefix(got.Url, "https://"+args.Name+"/e/")
	sum := sha256.Sum256([]byte(ticket))
	if got.State != "ready" || got.ReadyUnix == 0 || !ok || len(ticket) != 43 || hex.EncodeToString(sum[:]) != args.TicketSHA256 {
		t.Fatalf("ready = %v", got)
	}
	g.now = g.now.Add(5 * time.Minute)
	if got := g.get().Login; got.State != "ready" || got.Url != "" {
		t.Fatalf("five minutes on the link is still given: %v", got.State)
	}
	if a := g.poll(map[string]string{"id": l.Id, "state": "active"}); a.EveryS != 30 {
		t.Fatalf("in use: every %d", a.EveryS)
	}

	changed := g.changed
	for range 2 { // ending twice breaks nothing
		if _, err := g.api.CloseRouterLogin(g.e.ctx, connect.NewRequest(&routergatev1.CloseRouterLoginRequest{DeviceId: g.dev.ID, LoginId: l.Id})); err != nil {
			t.Fatal(err)
		}
	}
	if g.changed != changed+1 {
		t.Fatalf("the nodes were told %d times", g.changed-changed)
	}
	// The node cuts it at once, whether the router hears of it or not.
	if ds := g.poke(); ds == nil || len(g.role.Logins) != 0 || len(g.role.Routers) != 0 {
		t.Fatalf("the role after the end = %v", g.role)
	}
	a = g.poll(map[string]string{"id": l.Id, "state": "active"})
	if a.Cmd == nil || a.Cmd.Act != "login.close" || string(a.Cmd.Args) != `{"id":"`+l.Id+`"}` {
		t.Fatalf("after the end the router got %+v", a.Cmd)
	}
	if got := g.get().Login; got.State != "closed" || got.Code != "ended_panel" || got.Url != "" || got.ClosedUnix == 0 {
		t.Fatalf("a late poll: %v", got)
	}

	all := g.everything()
	for what, secret := range map[string]string{"ticket": ticket, "token": args.Gate.Token, "path": strings.TrimPrefix(args.Gate.Path, "/"),
		"router name": args.Name[:16]} {
		if len(secret) < 16 || strings.Contains(all, secret) || strings.Contains(all, hex.EncodeToString([]byte(secret))) {
			t.Errorf("the %s is written down", what)
		}
	}
	for _, action := range []string{"router_gate_set", "router_login_opened", "router_login_closed"} {
		if !strings.Contains(all, action) {
			t.Errorf("no %s in the journal", action)
		}
	}

	// A new binding is a new name.
	g.e.exec(`UPDATE device SET key_hash = ? WHERE id = 'dev_g'`, bytes.Repeat([]byte{2}, 32))
	gate, err := g.e.st.RouterGate(g.e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	old := g.keys.RouterName(g.dev.ID, g.key.Public().(ed25519.PublicKey), gate)
	if old != args.Name || old == g.keys.RouterName(g.dev.ID, bytes.Repeat([]byte{9}, 32), gate) {
		t.Fatal("the name does not follow the router's key")
	}
	g.poke()
	if len(g.role.Routers) != 0 {
		t.Fatalf("the name of a binding that is over stays: %v", g.role)
	}
}

// A node that knows a router's name while no CAA record stands in its way can get a certificate for it. So it learns the name with
// a sign-in only, and names it learned while the owner asked for no record are not used once they ask for it.
func TestRouterNameIsToldWithASignInOnly(t *testing.T) {
	g := newGateRig(t)
	g.ready()
	g.poke()
	if len(g.role.Routers) != 0 {
		t.Fatalf("told without a sign-in: %v", g.role.Routers)
	}
	set := func(caa bool) {
		t.Helper()
		g.now = g.now.Add(time.Second)
		if _, err := g.api.SetRouterGate(g.e.ctx, connect.NewRequest(&routergatev1.SetRouterGateRequest{NodeId: g.nodeID, Domain: gateDomain, CaaRequired: &caa})); err != nil {
			t.Fatal(err)
		}
	}
	name := func() string {
		t.Helper()
		if _, err := g.openLogin(); err != nil {
			t.Fatal(err)
		}
		if g.poke(); len(g.role.Routers) != 1 {
			t.Fatalf("the role with a sign-in = %v", g.role)
		}
		return g.role.Routers[0]
	}
	set(false)
	first := name()
	set(false)
	if l := g.get().Login; l.State == "closed" {
		t.Fatal("saving the same again ended the sign-in")
	}
	set(true)
	if l := g.get().Login; l.State != "closed" || l.Code != "ended_panel" {
		t.Fatalf("the sign-in opened without the record goes on: %v", l)
	}
	if g.poke(); len(g.role.Routers) != 0 {
		t.Fatalf("the role after the end = %v", g.role)
	}
	if second := name(); second == first {
		t.Fatal("the name the node learned without the record is used again")
	}
}

// Whoever holds a subscription can say hello and poll: neither makes the panel look at every node while no sign-in is touched.
func TestRouterTalkDoesNotWakeTheNodes(t *testing.T) {
	g := newGateRig(t)
	g.ready()
	before := g.changed
	g.hi()
	g.poll(nil)
	g.switchOff = true
	g.poll(nil)
	g.switchOff = false
	g.poll(nil)
	if g.changed != before {
		t.Fatalf("the nodes were looked at %d times", g.changed-before)
	}
	if _, err := g.openLogin(); err != nil {
		t.Fatal(err)
	}
	before, g.switchOff = g.changed, true
	if g.poll(nil); g.changed != before+1 {
		t.Fatalf("a sign-in ended, the nodes were looked at %d times", g.changed-before)
	}
}

// The node reconnects, or the panel restarts, between the settings and their confirmation: the sign-in is neither lost nor handed
// out on the word of an old session.
func TestRouterLoginConfirmedAfterReconnect(t *testing.T) {
	g := newGateRig(t)
	g.ready()
	l, err := g.openLogin()
	if err != nil {
		t.Fatal(err)
	}
	if g.poke() == nil {
		t.Fatal("the sign-in was not sent")
	}
	sent, hash := g.rev, g.hash
	if g.poke() != nil {
		t.Fatal("the same settings were sent twice")
	}
	// The database did not take the node's word: the settings go out again by themselves, and the next word counts.
	g.e.exec(`CREATE TRIGGER no_asking BEFORE UPDATE ON router_login WHEN NEW.state = 'asking' BEGIN SELECT RAISE(ABORT, 'full'); END`)
	g.applied(sent)
	g.e.exec(`DROP TRIGGER no_asking`)
	g.now = g.now.Add(prepareRetryDelay)
	if ds := g.frames(g.call(LinkIn{Kind: LinkAlarm})); ds == nil || ds.Revision <= sent || !strings.Contains(g.logs.String(), "confirm router sign-ins") {
		t.Fatalf("after a failed write = %v", ds)
	}
	sent, hash = g.rev, g.hash
	// The node applied them, and the ApplyResult was lost with the link. Its HelloAck carries the sign-in and is not confirmed.
	resent := g.hello(2, "instance-gate", sent, hash)
	if resent == nil {
		resent = g.poke()
	}
	if resent == nil || resent.Revision <= sent || len(g.role.Logins) != 1 {
		t.Fatalf("after the reconnect = %v", resent)
	}
	g.applied(sent) // a word on the settings of the session before
	if a := g.poll(nil); a.Cmd != nil || g.get().Login.State != "preparing" {
		t.Fatalf("an old revision confirmed: %+v", a.Cmd)
	}
	g.applied(resent.Revision)
	if a := g.poll(nil); a.Cmd == nil || a.Cmd.Act != "login.open" || g.get().Login.Id != l.Id {
		t.Fatalf("after the confirmation: %+v", a)
	}
}

// The role goes only to an agent with router-gate/1; a node's report is kept cut, not too often, and only of this gate.
func TestRouterGateRoleAndStatus(t *testing.T) {
	g := newGateRig(t)
	g.ready()
	stored := func() (string, string) {
		t.Helper()
		gate, err := g.e.st.RouterGate(g.e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return gate.Error, gate.Pin
	}
	status := func() *routergatev1.RouterGateState {
		t.Helper()
		res, err := g.api.GetRouterGate(g.e.ctx, connect.NewRequest(&routergatev1.GetRouterGateRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.Gate.Status
	}
	if s := status(); s == nil || s.Error != "" {
		t.Fatalf("status = %v", s)
	}
	name := "gate." + gateDomain
	g.report(&agentv1.RouterGateStatus{Name: name, Error: "front_down"})
	if code, pin := stored(); code != "" || pin != gatePin {
		t.Fatalf("written again within half a minute: %q %q", code, pin)
	}
	g.now = g.now.Add(time.Minute)
	g.report(&agentv1.RouterGateStatus{Name: "gate.other.example.com", Error: "front_down"})
	if code, _ := stored(); code != "" {
		t.Fatal("a report of another name was kept")
	}
	g.now = g.now.Add(time.Minute)
	g.report(&agentv1.RouterGateStatus{Name: name, Error: strings.Repeat("x", 500), PinSha256: "not a pin"})
	if code, pin := stored(); len(code) > 64 || pin != "" {
		t.Fatalf("kept %d bytes and pin %q", len(code), pin)
	}
	if s := status(); s.Error != "unknown" {
		t.Fatalf("an unfamiliar code is shown as %q", s.Error)
	}
	if got := g.get().Blocked; !slices.Equal(got, []string{"gate_down"}) {
		t.Fatalf("blocked = %v", got)
	}
	g.now = g.now.Add(store.RouterGateStatusTTL)
	if s := status(); s != nil {
		t.Fatalf("an old report is shown: %v", s)
	}

	plain, with := settingsSig(&agentv1.NodeSettings{}), settingsSig(&agentv1.NodeSettings{RouterGate: g.role})
	if plain == with || strings.Contains(with, strings.TrimPrefix(g.role.Path, "/")) {
		t.Fatal("the role is not in the settings signature as a hash")
	}
	node, err := g.e.st.Node(g.e.ctx, g.nodeID)
	if err != nil {
		t.Fatal(err)
	}
	for caps, want := range map[string]bool{agentcap.RouterGate: true, "": false} {
		s, _, err := g.e.f.settingsFor(g.e.ctx, node, strings.Fields(caps))
		if err != nil || (s.RouterGate != nil) != want {
			t.Fatalf("caps %q: role %v, %v", caps, s.RouterGate, err)
		}
	}
}

// The gate's domain is its own: no name of the panel, of a subscription or of a mirror is it, is under it or holds it, label by
// label. The DNS has to lead to the node unless the owner says to save anyway; a node that cannot be a gate is refused.
func TestRouterGateRefusals(t *testing.T) {
	g := newGateRig(t)
	g.ready()
	g.e.exec(`INSERT INTO sub_mirror (node_id, name, created_at) VALUES (?, 'm1.mirror.example', 1)`, g.nodeID)
	set := func(domain string, skip bool) error {
		_, err := g.api.SetRouterGate(g.e.ctx, connect.NewRequest(&routergatev1.SetRouterGateRequest{NodeId: g.nodeID, Domain: domain, SkipDns: skip}))
		return err
	}
	refused := func(domain string, want string) {
		t.Helper()
		err := set(domain, false)
		if err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("%s: %v, want %s", domain, err, want)
		}
		_, check := g.api.CheckRouterGate(g.e.ctx, connect.NewRequest(&routergatev1.CheckRouterGateRequest{NodeId: g.nodeID, Domain: domain}))
		if strings.HasPrefix(want, "router_gate_domain") && (check == nil || !strings.HasSuffix(check.Error(), want)) {
			t.Errorf("check %s: %v, want %s", domain, check, want)
		}
	}
	taken := func(domain, by string) { t.Helper(); refused(domain, "router_gate_domain_taken: name="+by) }
	taken("panel.example.org", "panel.example.org")
	taken("R.Panel.example.org.", "panel.example.org")
	taken("example.org", "panel.example.org")
	taken("agent.example.org", "agent.example.org")
	taken("sub.example.net", "sub.example.net")
	taken("a.site.example.net", "site.example.net")
	taken("mirror.example", "m1.mirror.example")
	refused("nodot", "router_gate_domain_invalid")
	refused("r.example.1", "router_gate_domain_invalid")
	for _, fine := range []string{"xpanel.example.org", "xm1.mirror.example", gateDomain} {
		if err := set(fine, false); err != nil {
			t.Errorf("%s: %v", fine, err)
		}
	}

	// A node or a service under the domain would lose its DNS name and its certificates; the domain may be under theirs, and the
	// gate's own name is no obstacle to saving it again.
	g.own = []string{"de9.nodes.example", "gate." + gateDomain}
	taken("nodes.example", "de9.nodes.example")
	taken("de9.nodes.example", "de9.nodes.example")
	for _, fine := range []string{gateDomain, "xde9.nodes.example"} {
		if err := set(fine, false); err != nil {
			t.Errorf("%s: %v", fine, err)
		}
	}
	g.own = []string{"de9.nodes.example", "gate.r.de9.nodes.example"}
	taken("r.de9.nodes.example", "gate.r.de9.nodes.example") // somebody else's: the gate is not there yet
	g.own = nil
	if err := set("r.de9.nodes.example", false); err != nil {
		t.Error(err)
	}
	if err := set(gateDomain, false); err != nil {
		t.Fatal(err)
	}
	for address, want := range map[string]string{"de2." + gateDomain: "router_gate_address_taken", gateDomain: "router_gate_address_taken", "x" + gateDomain: ""} {
		if err := g.e.f.gateDomainRefusal(g.e.ctx, address); (err == nil) != (want == "") || err != nil && !strings.HasSuffix(err.Error(), want) {
			t.Errorf("the address %s: %v, want %q", address, err, want)
		}
	}

	// The gate can move to the domain above its own.
	g.own = []string{"gate." + gateDomain}
	if err := set(strings.SplitN(gateDomain, ".", 2)[1], false); err != nil {
		t.Errorf("the domain above: %v", err)
	}
	g.own = nil
	if err := set(gateDomain, false); err != nil {
		t.Fatal(err)
	}

	check, err := g.api.CheckRouterGate(g.e.ctx, connect.NewRequest(&routergatev1.CheckRouterGateRequest{NodeId: g.nodeID, Domain: gateDomain}))
	if err != nil || check.Msg.Unfit != "" || !check.Msg.DnsMatches || !slices.Equal(check.Msg.Found, []string{"192.0.2.10"}) {
		t.Fatalf("check = %v, %v", check, err)
	}
	g.lookup = func(host string) ([]netip.Addr, error) {
		if host == "gate.s.example.com" { // the gate's name leads to the node, the wildcard does not
			return []netip.Addr{netip.MustParseAddr("192.0.2.10")}, nil
		}
		if host == "de1.example.com" {
			return []netip.Addr{netip.MustParseAddr("192.0.2.10")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("198.51.100.1")}, nil
	}
	refused("s.example.com", "router_gate_dns_mismatch: expected=192.0.2.10&found=192.0.2.10%2C198.51.100.1")
	if err := set("s.example.com", true); err != nil {
		t.Fatal(err)
	}

	g.hello(2, "instance-old", 0, "")
	g.e.exec(`UPDATE node SET agent_caps = '' WHERE id = ?`, g.nodeID)
	refused(gateDomain, "router_gate_node_unfit: reason=agent_too_old")
	g.e.exec(`UPDATE node SET agent_caps = ? WHERE id = ?`, agentcap.RouterGate, g.nodeID)
	g.e.exec(`DELETE FROM sub_mirror`)
	g.noSite = true
	refused(gateDomain, "router_gate_node_unfit: reason=site_name_required")

	// Setting up, removing and opening need a step-up.
	g.stepUp = connect.NewError(connect.CodePermissionDenied, errors.New("step_up_required"))
	_, removed := g.api.RemoveRouterGate(g.e.ctx, connect.NewRequest(&routergatev1.RemoveRouterGateRequest{}))
	_, opened := g.openLogin()
	for what, err := range map[string]error{"set": set(gateDomain, true), "remove": removed, "open": opened} {
		if err == nil || !strings.Contains(err.Error(), "step_up_required") {
			t.Errorf("%s without a step-up: %v", what, err)
		}
	}
	g.stepUp = nil

	// Removing it ends the sign-ins and takes the role away.
	if _, err := g.api.RemoveRouterGate(g.e.ctx, connect.NewRequest(&routergatev1.RemoveRouterGateRequest{})); err != nil {
		t.Fatal(err)
	}
	if ds := g.poke(); ds == nil || g.role != nil {
		t.Fatalf("the role stayed: %v", g.role)
	}
}

// The CAA line of another router: while that one is linked, parked too, it stands in nobody's way. Once it is removed, blocked
// or linked anew with another account, its old line lets a stranger get a certificate, and the panel names the line to remove.
func TestRouterGateCAAOfAnotherRouter(t *testing.T) {
	const account = "https://acme-v02.api.letsencrypt.org/acme/acct/456"
	line := func(account string) string {
		return "letsencrypt.org; validationmethods=tls-alpn-01; accounturi=" + account
	}
	g := newGateRig(t)
	g.ready()
	e := g.e
	hash := bytes.Repeat([]byte{2}, 32)
	e.exec(`INSERT INTO device (id, user_id, kind, model, hwid_hash, key_hash, enrol_token_hash, first_seen_at, last_seen_at, created_at)
		VALUES ('dev_2', 'usr_g', 'link', 'Keenetic Giga', ?, ?, ?, 1, 1, 1)`, bytes.Repeat([]byte{17}, 32), hash, bytes.Repeat([]byte{18}, 32))
	e.exec(`INSERT INTO router (device_id, device_key_hash, public_key, bound_at, acme_account) VALUES ('dev_2', ?, ?, 1, ?)`, hash, hash, account)
	g.caa = []string{line(gateAccount), line(account)}

	gate := func() *routergatev1.RouterGate {
		t.Helper()
		res, err := g.api.GetRouterGate(e.ctx, connect.NewRequest(&routergatev1.GetRouterGateRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.Gate
	}
	free := func(when string) {
		t.Helper()
		if got := g.get(); len(got.Blocked) != 0 || len(got.CaaExtra) != 0 || len(gate().CaaExtra) != 0 {
			t.Fatalf("%s: blocked = %v, extra = %q, %q", when, got.Blocked, got.CaaExtra, gate().CaaExtra)
		}
	}
	extra := func(when string, blocked []string, want ...string) {
		t.Helper()
		got := g.get()
		if !slices.Equal(got.Blocked, blocked) || !slices.Equal(got.CaaExtra, want) || !slices.Equal(gate().CaaExtra, want) {
			t.Fatalf("%s: blocked = %v, extra = %q, %q", when, got.Blocked, got.CaaExtra, gate().CaaExtra)
		}
		if _, err := g.openLogin(); err == nil || !strings.HasSuffix(err.Error(), "router_login_"+blocked[0]) {
			t.Fatalf("%s: open = %v", when, err)
		}
	}
	only := []string{"caa_extra"}
	old := `issue "` + line(account) + `"`

	free("both linked")
	if caa := gate().Caa; len(caa) != 2 || caa[0].DeviceId != "dev_2" || caa[0].UserName != "alice" || caa[0].Model != "Keenetic Giga" || caa[1].Model != "" {
		t.Fatalf("whose records = %v", caa)
	}
	e.exec(`UPDATE device SET parked_at = 1 WHERE id = 'dev_2'`)
	free("the other one parked")

	e.exec(`UPDATE router SET acme_account = ? WHERE device_id = 'dev_2'`, account+"7")
	extra("the other one linked anew", only, old)
	if got := g.get(); got.CaaRecord != "" {
		t.Fatalf("asks to add %q, which is there", got.CaaRecord)
	}
	e.exec(`UPDATE router SET acme_account = ? WHERE device_id = 'dev_2'`, account)

	// Blocking revokes the device, as removing does.
	if _, err := e.st.Access().BlockDevice(e.ctx, "dev_2", g.now); err != nil {
		t.Fatal(err)
	}
	extra("the other one blocked", only, old)
	e.exec(`UPDATE device SET blocked_at = NULL WHERE id = 'dev_2'`)
	extra("the other one removed", only, old)
	g.caa = []string{line(account)}
	extra("the own line missing too", []string{"needs_caa", "caa_extra"}, old)
	g.caa = []string{line(gateAccount), "ca.example.net"}
	extra("another authority", only, `issue "ca.example.net"`)

	// The owner removes the line, and the sign-in opens. Without the requirement an extra line is only told about.
	g.caa = []string{line(gateAccount)}
	free("the line removed")
	g.caa = append(g.caa, line(account))
	if _, err := g.api.SetRouterGate(e.ctx, connect.NewRequest(&routergatev1.SetRouterGateRequest{NodeId: g.nodeID, Domain: gateDomain, CaaRequired: new(bool)})); err != nil {
		t.Fatal(err)
	}
	if got := g.get(); len(got.Blocked) != 0 {
		t.Fatalf("not required: %v", got.Blocked)
	}
	if l, err := g.openLogin(); err != nil || l.CaaPresent {
		t.Fatalf("not required: open = %v, %v", l, err)
	}
}

// Somebody who kept the polls of a router sends them again: a sign-in is neither ended nor opened by them, and its command is not
// handed out.
func TestOldPollDoesNotTouchTheSignIn(t *testing.T) {
	g := newGateRig(t)
	g.ready()
	g.switchOff = true
	g.poll(nil)
	off := g.sent
	g.switchOff = false
	g.poll(nil)
	idle := g.sent
	l, err := g.openLogin()
	if err != nil {
		t.Fatal(err)
	}
	again := func(when string, body []byte) {
		t.Helper()
		before, changed := g.get().Login, g.changed
		answer, err := g.routers.Poll(g.e.ctx, g.dev, body)
		if err != nil {
			t.Fatal(err)
		}
		var a routerlink.Answer
		if err := json.Unmarshal(answer[64:], &a); err != nil || !a.Stale || a.Cmd != nil {
			t.Fatalf("%s: %+v, %v", when, a, err)
		}
		if after := g.get().Login; after.State != before.State || after.Code != before.Code || g.changed != changed {
			t.Fatalf("%s: the sign-in is %v, was %v", when, after, before)
		}
	}
	again("preparing, the switch was off", off)
	g.poke()
	g.applied(g.rev)
	again("asking, a poll without a command", idle)
	a := g.poll(nil)
	if a.Cmd == nil || a.Cmd.Act != routerlink.ActLoginOpen {
		t.Fatalf("the router's own poll got %+v", a)
	}
	g.last = a.Cmd.Seq
	done := routerlink.Result{Seq: g.last, Act: routerlink.ActLoginOpen, State: "done"}
	g.poll(map[string]string{"id": l.Id, "state": "connecting"}, done)
	connecting := g.sent
	g.poll(map[string]string{"id": l.Id, "state": "ready"})
	again("ready, the switch was off", off)
	again("ready, a poll of an earlier state", connecting)
	g.poll(map[string]string{"id": l.Id, "state": "closed", "code": "ended_home"})
	again("closed, a poll of an earlier state", connecting)
}

// A version whose polls anybody could send again gets no sign-in.
func TestOldRouterVersionGetsNoSignIn(t *testing.T) {
	g := newGateRig(t)
	g.old = true
	g.ready()
	if got := g.get().Blocked; !slices.Equal(got, []string{"unsupported"}) {
		t.Fatalf("blocked = %v", got)
	}
	if _, err := g.openLogin(); err == nil || !strings.HasSuffix(err.Error(), "router_login_unsupported") {
		t.Fatalf("opened: %v", err)
	}
}
