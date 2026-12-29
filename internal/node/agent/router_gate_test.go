package agent

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/certs"
	"github.com/mistgate/mistgate/internal/node/routergate"
	"github.com/mistgate/mistgate/internal/plugin"
)

const (
	gateTestName  = "gate.example.test"
	gateTestR1    = "r1.example.test"
	gateTestToken = "the-token-of-a-login"
)

func gatePB(routers ...string) *pb.RouterGateRole {
	sum := sha256.Sum256([]byte(gateTestToken))
	r := &pb.RouterGateRole{Name: gateTestName, Path: "/secret-gate-path", Routers: routers}
	for _, n := range routers {
		r.Logins = append(r.Logins, &pb.RouterGateLogin{Name: n, TokenSha256: sum[:], ExpiresUnix: time.Now().Add(time.Hour).Unix()})
	}
	return r
}

// gate gives the node the role, or takes it away (nil), as the settings of a desired state do before it is applied.
func (n *mirrorNode) gate(r *pb.RouterGateRole) {
	s := proto.CloneOf(n.a.settings.Load())
	s.RouterGate = r
	n.a.settings.Store(s)
}

func (n *mirrorNode) gateStatus() *pb.RouterGateStatus {
	return n.a.buildBatch(context.Background(), time.Now(), time.Now()).RouterGate
}

// waitRouters waits until want routers are connected: the gate answers one before it counts it.
func (n *mirrorNode) waitRouters(want uint32) {
	n.t.Helper()
	for end := time.Now().Add(10 * time.Second); n.gateStatus().GetRouters() != want; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			n.t.Fatalf("status %+v, want %d routers", n.gateStatus(), want)
		}
	}
}

// knock dials the gate as a router does; it returns the answer, the connection and the pin of the certificate it met.
func (n *mirrorNode) knock(name string) (int, *tls.Conn, string) {
	n.t.Helper()
	c, err := tls.Dial("tcp", n.addr(), &tls.Config{ServerName: gateTestName, InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}})
	if err != nil {
		n.t.Fatal(err)
	}
	n.t.Cleanup(func() { c.Close() })
	fmt.Fprintf(c, "GET /secret-gate-path HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: %s\r\nAuthorization: Bearer %s\r\n%s: %s\r\n\r\n",
		gateTestName, routergate.Protocol, gateTestToken, routergate.RouterHeader, name)
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		n.t.Fatal(err)
	}
	sum := sha256.Sum256(c.ConnectionState().PeerCertificates[0].RawSubjectPublicKeyInfo)
	return resp.StatusCode, c, hex.EncodeToString(sum[:])
}

func wantCut(t *testing.T, what string, c *tls.Conn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.Copy(io.Discard, c); err != nil && strings.Contains(err.Error(), "timeout") {
		t.Fatalf("%s: the router is still connected", what)
	}
}

// Without the role in the settings nothing of the gate is there: no front, no certificate, no status.
func TestNoRouterGateChangesNothing(t *testing.T) {
	n := newMirrorNode(t)
	in := n.tt("inb_a", "tt.example.test")
	n.wantRunning(n.apply(in), "inb_a")
	n.wantNoFront()
	if st := n.gateStatus(); st != nil {
		t.Errorf("status %+v without a role", st)
	}
	if n.a.rg.gate != nil || n.a.rg.site != nil || len(n.certs.names()) != 0 {
		t.Errorf("something of the gate runs: %+v, certificates %v", &n.a.rg, n.certs.names())
	}
	if n.a.ownFront() {
		t.Error("the node holds a port for a role it does not have")
	}
}

func TestRouterGateBesideAnInbound(t *testing.T) {
	n := newMirrorNode(t)
	in := n.tt("inb_a", "tt.example.test")
	n.wantRunning(n.apply(in), "inb_a")

	n.gate(gatePB(gateTestR1))
	n.wantRunning(n.apply(in), "inb_a")
	if sp := n.front(); sp == nil || sp.def != "inb_a" {
		t.Fatalf("front %+v, want the inbound as the default", sp)
	}
	for _, sni := range []string{"tt.example.test", "unknown.example.test", gateTestR1} {
		if got := n.cn(sni); got != "tt.example.test" {
			t.Errorf("%s answered by %q, want the inbound's site", sni, got)
		}
	}
	code, router, pin := n.knock(gateTestR1)
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("the router was answered %d", code)
	}
	if st := n.gateStatus(); st.GetError() != "" || st.GetName() != gateTestName || st.GetPinSha256() != pin {
		t.Fatalf("status %+v, the certificate's key is %s", st, pin)
	}

	n.waitRouters(1)

	// The names change: the router that stays keeps its connection, and so does the front.
	f := n.front().f
	n.gate(gatePB(gateTestR1, "r2.example.test"))
	n.wantRunning(n.apply(in), "inb_a")
	if n.front().f != f || n.gateStatus().GetRouters() != 1 {
		t.Fatalf("a new name disturbed the router: %+v", n.gateStatus())
	}

	n.gate(nil)
	n.wantRunning(n.apply(in), "inb_a")
	wantCut(t, "the role is gone", router)
	n.wantNoFront()
	if st := n.gateStatus(); st != nil {
		t.Errorf("status %+v without a role", st)
	}
	if len(n.certs.names()) != 0 {
		t.Errorf("certificates still held: %v", n.certs.names())
	}
}

// Settings that just arrived end a login that is not in them any more, whichever message brings them, before the worker gets to
// them (nothing reads its queue here).
func TestRouterGateCutsBeforeTheWorker(t *testing.T) {
	for what, arrive := range map[string]func(a *Agent, s *pb.NodeSettings){
		"a desired state": func(a *Agent, s *pb.NodeSettings) {
			a.dispatch(&session{a: a, ctx: context.Background()}, &pb.ConnectResponse{Message: &pb.ConnectResponse_DesiredState{DesiredState: &pb.DesiredState{Settings: s}}})
		},
		"the hello": func(a *Agent, s *pb.NodeSettings) { a.onHelloAck(&pb.HelloAck{Settings: s}) },
	} {
		t.Run(what, func(t *testing.T) {
			n := newMirrorNode(t)
			n.gate(gatePB(gateTestR1))
			n.wantRunning(n.apply(n.tt("inb_a", "tt.example.test")), "inb_a")
			_, router, _ := n.knock(gateTestR1)
			n.waitRouters(1)
			s := proto.CloneOf(n.a.settings.Load())
			before := s
			n.a.cutGateLogins(nil) // a desired state without settings says nothing of them
			arrive(n.a, s)
			time.Sleep(50 * time.Millisecond)
			if n.gateStatus().GetRouters() != 1 {
				t.Fatal("a login that stays was cut")
			}
			s = proto.CloneOf(s)
			s.RouterGate.Logins = nil
			arrive(n.a, s)
			wantCut(t, "the login is gone", router)
			// The worker is still at the settings from before.
			n.a.settings.Store(before)
			n.wantRunning(n.apply(n.tt("inb_a", "tt.example.test")), "inb_a")
			if code, _, _ := n.knock(gateTestR1); code == http.StatusSwitchingProtocols {
				t.Errorf("older settings opened the login again: %d", code)
			}
		})
	}
}

// A delta that comes late is thrown away, and what it did not know yet stays open.
func TestRouterGateLateDelta(t *testing.T) {
	n := newMirrorNode(t)
	n.gate(gatePB(gateTestR1))
	in := n.tt("inb_a", "tt.example.test")
	n.wantRunning(n.apply(in), "inb_a")
	old := proto.CloneOf(n.a.settings.Load())
	old.RouterGate.Logins = nil
	ds := &pb.DesiredState{Revision: 1, BaseRevision: 1, Settings: old}
	n.a.dispatch(&session{a: n.a, ctx: context.Background()}, &pb.ConnectResponse{Message: &pb.ConnectResponse_DesiredState{DesiredState: ds}})
	m := *n.a.snapshotModel()
	m.revision = 5
	n.a.setModel(&m)
	if res := n.a.applyDesired(context.Background(), ds); res != nil {
		t.Fatalf("not ignored: %+v", res)
	}
	n.wantRunning(n.apply(in), "inb_a")
	if code, _, _ := n.knock(gateTestR1); code != http.StatusSwitchingProtocols {
		t.Errorf("a late delta closed the login: %d", code)
	}
}

// A sign-in that ended while the node was away ends with the hello, and a restart without the panel does not bring it back.
func TestRouterGateEndedWhileOfflineStaysEnded(t *testing.T) {
	x := newL3Tuned(t, 3, false, func(a *Agent) { a.sweepEvery = time.Hour })
	x.waitConnected()
	ds := fullState(1, awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1")))
	ds.Settings = &pb.NodeSettings{RouterGate: gatePB(gateTestR1), StatsIntervalS: 7}
	mustApply(t, x.panel, ds)
	var s *pb.NodeSettings
	saved := func(logins int) func() bool {
		return func() bool { // a read can meet the agent's own write
			m, err := loadState(x.dir, func(string) bool { return true })
			if err != nil {
				return false
			}
			s = m.settings
			return s.GetRouterGate().GetName() == gateTestName && len(s.GetRouterGate().GetLogins()) == logins
		}
	}
	eventually(t, saved(1), "the sign-in in the saved state")
	x.panel.settings.Store(&pb.NodeSettings{RouterGate: gatePB(), StatsIntervalS: 7})
	x.panel.dropConn()
	x.waitConnected()
	eventually(t, saved(0), "the saved state forgets the ended sign-in")
	if s.GetStatsIntervalS() != 7 {
		t.Errorf("the saved state lost other settings: %+v", s)
	}
}

// A role that comes with the hello is planned at once, not at the next sweep.
func TestRouterGateFromTheHello(t *testing.T) {
	n := newMirrorNode(t)
	s := proto.CloneOf(n.a.settings.Load())
	for len(n.a.jobs) != 0 {
		<-n.a.jobs
	}
	n.a.onHelloAck(&pb.HelloAck{Settings: s})
	if len(n.a.jobs) != 0 {
		t.Fatal("settings without a change ask for a sweep")
	}
	s = proto.CloneOf(s)
	s.RouterGate = gatePB(gateTestR1)
	n.a.onHelloAck(&pb.HelloAck{Settings: s})
	if len(n.a.jobs) != 1 {
		t.Fatalf("%d jobs after a new role, want a sweep", len(n.a.jobs))
	}
}

func TestRouterGateUnfit(t *testing.T) {
	n := newMirrorNode(t)
	in := n.tt("inb_a", "tt.example.test")
	for what, c := range map[string]struct {
		role *pb.RouterGateRole
		in   []*pb.InboundState
		code string
	}{
		"no path":                  {&pb.RouterGateRole{Name: gateTestName}, []*pb.InboundState{in}, "role_invalid"},
		"no name":                  {&pb.RouterGateRole{Path: "/secret-gate-path"}, []*pb.InboundState{in}, plugin.SubHostNamesInvalid},
		"an inbound's name":        {&pb.RouterGateRole{Name: "tt.example.test", Path: "/secret-gate-path"}, []*pb.InboundState{in}, plugin.SubHostNameTaken},
		"nothing else on the port": {gatePB(gateTestR1), nil, plugin.SubHostSiteNameRequired},
	} {
		n.gate(c.role)
		res := n.apply(c.in...)
		if len(c.in) != 0 {
			n.wantRunning(res, "inb_a")
		}
		n.wantNoFront()
		if st := n.gateStatus(); st.GetError() != c.code || st.GetPinSha256() != "" {
			t.Errorf("%s: status %+v, want %s", what, st, c.code)
		}
	}
}

// One router's name that belongs to an inbound costs neither the inbound nor the other routers.
func TestRouterGateTakenRouterName(t *testing.T) {
	n := newMirrorNode(t)
	in := n.tt("inb_a", "tt.example.test")
	n.gate(gatePB("tt.example.test", gateTestR1))
	n.wantRunning(n.apply(in), "inb_a")
	if got := n.cn("tt.example.test"); got != "tt.example.test" {
		t.Errorf("the inbound's name answered by %q", got)
	}
	if code, _, _ := n.knock(gateTestR1); code != http.StatusSwitchingProtocols {
		t.Errorf("the other router was answered %d", code)
	}
}

func TestRouterGateIsListed(t *testing.T) {
	n := newMirrorNode(t)
	if caps := n.a.hello(context.Background()).GetHello().GetCapabilities(); !slices.Contains(caps, "router-gate/1") {
		t.Errorf("router-gate/1 is not among %v", caps)
	}
}

// The router knows the gate by its key alone, so the key outlives new settings, a reconnect to the panel and a restart of the
// node. The login does too: the node keeps its hash and its end with the state, and the router comes back with the same token.
func TestRouterGateKeepsItsKeyAndLogins(t *testing.T) {
	n := newMirrorNode(t)
	dir := t.TempDir()
	n.a.cfg.Certs = certs.New(dir) // the real source: the gate asks it for nothing but a self-signed certificate
	in := n.tt("inb_a", "tt.example.test")
	n.gate(gatePB(gateTestR1))
	n.wantRunning(n.apply(in), "inb_a")
	code, _, pin := n.knock(gateTestR1)
	same := func(what string) {
		t.Helper()
		got, _, p := n.knock(gateTestR1)
		if got != code || p != pin || n.gateStatus().GetPinSha256() != pin {
			t.Fatalf("%s: answered %d, key %s, status %+v; want %d and %s", what, got, p, n.gateStatus(), code, pin)
		}
	}
	n.gate(gatePB(gateTestR1, "r2.example.test"))
	n.wantRunning(n.apply(in), "inb_a")
	same("new settings")
	n.a.onHelloAck(&pb.HelloAck{Settings: proto.CloneOf(n.a.settings.Load())})
	n.wantRunning(n.apply(in), "inb_a")
	same("a reconnect")

	// A restart: the site and the certificate source are made anew, and the settings come from the node's disk.
	kept := proto.CloneOf(n.a.settings.Load())
	raw, err := protojson.Marshal((&model{revision: 1, settings: kept}).snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var ds pb.DesiredState
	if err := protojson.Unmarshal(raw, &ds); err != nil {
		t.Fatal(err)
	}
	n.gate(nil)
	n.wantRunning(n.apply(in), "inb_a")
	n.a.rg.gate = nil
	n.a.cfg.Certs = certs.New(dir)
	n.a.settings.Store(ds.Settings)
	n.wantRunning(n.apply(in), "inb_a")
	same("a restart")
}
