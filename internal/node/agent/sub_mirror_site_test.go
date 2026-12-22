package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/sitehttp"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/subclient"
	"github.com/mistgate/mistgate/internal/submirror"
)

const mirrorName = "mirror.example.test"

// heldCerts is shareCerts that remembers which claims are held.
type heldCerts struct {
	shareCerts
	mu   sync.Mutex
	held map[string]string // claim id -> server name
}

func (c *heldCerts) Acquire(ctx context.Context, id string, t plugin.TLS) (engine.Cert, error) {
	c.mu.Lock()
	c.held[id] = t.ServerName
	c.mu.Unlock()
	cert, err := c.shareCerts.Acquire(ctx, id, t)
	if t.Mode == plugin.TLSAcmeDomain { // as the real source before the certificate is issued: nothing to report yet
		cert.Info = func() engine.CertInfo { return engine.CertInfo{} }
	}
	return cert, err
}

func (c *heldCerts) LastError(string) string {
	return "403 urn:ietf:params:acme:error:unauthorized: 203.0.113.7: invalid response for mirror.example.test"
}

func (c *heldCerts) Release(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.held, id)
}

func (c *heldCerts) names() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, n := range c.held {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// mirrorNode is a node with the real engines that keeps one snapshot of mirrorTokA, not a mirror site yet.
type mirrorNode struct {
	*shareRig
	a     *Agent
	certs *heldCerts
	pub   ed25519.PublicKey
}

func newMirrorNode(t *testing.T) *mirrorNode {
	t.Helper()
	r := newShareRig(t)
	withSubHostPort(t, r.port)
	n := &mirrorNode{shareRig: r, a: r.h.a, certs: &heldCerts{held: map[string]string{}}}
	n.a.cfg.Certs = n.certs // the engines have theirs already: this one holds the agent's own sites
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	n.pub = pub
	n.a.mirror.set(pub, nil)
	now := time.Now()
	raw, err := submirror.NewSnapshot(priv, mirrorTokA, "", submirror.FormatList, 1, now.Add(-time.Minute), now.Add(time.Hour),
		submirror.Answer{Body: []byte("snapshot")})
	if err != nil {
		t.Fatal(err)
	}
	n.a.mirror.apply(&pb.SubMirrorRecords{Records: [][]byte{raw}, LastSeq: 1})
	return n
}

// The panel of these roles refuses every connection: the site answers from its records (sub_mirror_pass_test.go passes).
func mirrorPB(name string) *pb.SubMirrorRole {
	return &pb.SubMirrorRole{Name: name, BaseUrl: "https://127.0.0.1:1" + mirrorPrefix, PassSecret: "pass-secret-of-the-node"}
}

// role gives the node the role, or takes it away (nil), as the settings of a desired state do before it is applied.
func (n *mirrorNode) role(r *pb.SubMirrorRole) { n.a.mirror.set(n.pub, r) }

func (n *mirrorNode) client(sni string, h2 bool) *http.Client {
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{ServerName: sni, InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, n.addr())
		},
		ForceAttemptHTTP2: h2, DisableKeepAlives: true,
	}
	return &http.Client{Transport: tr, Timeout: 2 * passLong}
}

// ask fetches the link on the mirror's name as Happ: the status and the body.
func (n *mirrorNode) ask(sni, path string, h2 bool) (int, string) {
	n.t.Helper()
	req, err := http.NewRequest("GET", "https://"+sni+path, nil)
	if err != nil {
		n.t.Fatal(err)
	}
	req.Header.Set("User-Agent", mirrorHappUA)
	resp, err := n.client(sni, h2).Do(req)
	if err != nil {
		n.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if want := map[bool]int{true: 2, false: 1}[h2]; resp.ProtoMajor != want {
		n.t.Fatalf("answered over %s, want HTTP/%d", resp.Proto, want)
	}
	return resp.StatusCode, string(body)
}

func (n *mirrorNode) serves(what string) {
	n.t.Helper()
	for _, h2 := range []bool{true, false} {
		if code, body := n.ask(mirrorName, mirrorPrefix+"/"+mirrorTokA, h2); code != 200 || body != "snapshot" {
			n.t.Fatalf("%s (h2 %v): %d %q", what, h2, code, body)
		}
	}
}

// opened says whether the host firewall was last told to let TCP port in.
func (n *mirrorNode) opened() bool {
	calls := n.h.host.tcpPorts()
	return len(calls) > 0 && slices.Contains(calls[len(calls)-1], n.port)
}

func (n *mirrorNode) portFree() bool {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strings.Split(n.addr(), ":")[1]))
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

func (n *mirrorNode) status() *pb.SubMirrorStatus {
	return n.a.buildBatch(context.Background(), time.Now(), time.Now()).SubMirror
}

// Enabling the role on a node with one inbound on 443 moves the inbound behind a front, beside the mirror's site; strangers
// keep getting the inbound's site with its certificate; taking the role away brings the inbound back to the port.
func TestSubMirrorSiteBesideAnInbound(t *testing.T) {
	n := newMirrorNode(t)
	in := n.tt("inb_a", "tt.example.test")
	n.wantRunning(n.apply(in), "inb_a")
	n.wantNoFront()
	strangers := func(what string) {
		t.Helper()
		for _, sni := range []string{"tt.example.test", "unknown.example.test"} {
			if got := n.cn(sni); got != "tt.example.test" {
				t.Fatalf("%s: %s answered by %q", what, sni, got)
			}
		}
	}
	strangers("before the role")
	before := n.a.hello(context.Background()).GetHello()
	if st := n.status(); st != nil {
		t.Fatalf("status %+v without a role", st)
	}

	n.role(mirrorPB(mirrorName))
	n.wantRunning(n.apply(in), "inb_a")
	if sp := n.front(); sp == nil || sp.def != "inb_a" {
		t.Fatalf("front %+v, want the inbound as the default", sp)
	}
	strangers("with the role")
	if got := n.cn(mirrorName); got != mirrorName {
		t.Fatalf("the mirror name answered by %q", got)
	}
	conn := n.open("tt.example.test")
	conn.get()
	n.serves("beside an inbound")
	if code, _ := n.ask(mirrorName, "/nothing", true); code != 404 {
		t.Fatalf("another path: %d", code)
	}
	if code, _ := n.ask(mirrorName, mirrorPrefix+"/"+mirrorTokB, true); code != 404 {
		t.Fatalf("an unknown link: %d", code)
	}
	// The name may arrive through this route only: TLS-ALPN-01 has to be negotiated there.
	alpn, err := tls.Dial("tcp", n.addr(), &tls.Config{ServerName: mirrorName, NextProtos: []string{"acme-tls/1"}, InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("TLS-ALPN-01: %v", err)
	}
	if got := alpn.ConnectionState().NegotiatedProtocol; got != "acme-tls/1" {
		t.Fatalf("TLS-ALPN-01 negotiated %q", got)
	}
	_ = alpn.Close()

	st := n.status()
	if st == nil || st.Name != mirrorName || st.Error != "" || st.CertPublic || st.HaveSeq != 1 || st.Snapshots != 1 || st.Bytes != subMirrorBlock ||
		st.Served != 2 || st.RefusedDevices != 0 || st.PassFailed == 0 || st.LastPassUnix != 0 || st.LastSyncUnix == 0 || st.CertError != "unauthorized" {
		t.Fatalf("status %+v", st)
	}
	req, _ := http.NewRequest("GET", "https://"+mirrorName+mirrorPrefix+"/"+mirrorTokA, nil)
	req.Header.Set("User-Agent", mirrorHappUA)
	req.Header.Set("X-HWID", mirrorHWID) // the node has no snapshot of this device
	resp, err := n.client(mirrorName, true).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := n.status().RefusedDevices; resp.StatusCode != 503 || got != 1 {
		t.Fatalf("a new device: %d, refused %d", resp.StatusCode, got)
	}
	// The role changes neither the Hello's state nor what the panel compares.
	if after := n.a.hello(context.Background()).GetHello(); after.AppliedStateHash != before.AppliedStateHash || !slices.Equal(after.Capabilities, before.Capabilities) {
		t.Fatalf("Hello changed with the role: %v", after)
	}

	n.role(nil)
	n.wantRunning(n.apply(in), "inb_a")
	n.wantNoFront()
	strangers("after the role")
	if st := n.status(); st != nil {
		t.Fatalf("status %+v after the role", st)
	}
	if got := n.certs.names(); len(got) != 0 || n.a.sm.site.server != nil {
		t.Fatalf("left behind: certificates %v", got)
	}
}

// Alone on 443 the mirror makes a front of its one route and the host firewall lets the port in. A change of the rules or
// of the prefix swaps what answers and nothing else; another name replaces the site; without the key nothing is left.
func TestSubMirrorSiteAloneAndChanges(t *testing.T) {
	n := newMirrorNode(t)
	n.apply()
	n.wantNoFront()
	n.role(mirrorPB(mirrorName))
	n.apply()
	if sp := n.front(); sp == nil || sp.def != plugin.SubMirrorRouteID {
		t.Fatalf("front %+v", sp)
	}
	if !n.opened() {
		t.Fatalf("the port is not let in: %v", n.h.host.tcpPorts())
	}
	n.serves("alone")
	n.status()
	if got := n.cn("unknown.example.test"); got != mirrorName {
		t.Fatalf("a stranger answered by %q", got)
	}
	// While apply writes, under its lock, neither a reconcile nor the stats wait.
	n.a.mirror.mu.Lock()
	done := make(chan *pb.SubMirrorStatus)
	go func() {
		n.a.retryRoles()
		n.a.reconcile(context.Background(), n.a.snapshotModel(), nil)
		done <- n.a.subMirrorStatus()
	}()
	select {
	case st := <-done:
		if st.GetSnapshots() != 1 {
			t.Errorf("status while apply writes: %+v", st)
		}
	case <-time.After(10 * time.Second):
		t.Error("the agent waits for apply")
	}
	n.a.mirror.mu.Unlock()

	site, first, role := n.a.sm.site.server, n.a.sm.handler.Load(), n.a.mirror.servingRole()
	n.role(mirrorPB(mirrorName))
	n.apply()
	if n.a.mirror.servingRole() != role || n.a.sm.handler.Load() != first {
		t.Fatal("the same role again was taken for a new one")
	}

	changed := mirrorPB(mirrorName)
	changed.Rules = []*pb.SubMirrorRule{{UaContains: "happ", Format: uint32(subclient.Decoy)}}
	n.role(changed)
	n.apply()
	if code, _ := n.ask(mirrorName, mirrorPrefix+"/"+mirrorTokA, true); code != 404 || n.a.sm.site.server != site {
		t.Fatalf("new rules: %d, the site replaced: %v", code, n.a.sm.site.server != site)
	}
	if h := n.a.sm.handler.Load(); h.pass != first.pass {
		t.Fatal("new rules forgot what was known of the panel")
	}
	// What the node knows of the panel stays with the way there: new rules keep it, a new secret does not.
	pass := n.a.sm.handler.Load().pass
	if pass != first.pass || pass.dialAt == nil || n.a.sm.handler.Load().name != mirrorName {
		t.Fatalf("the pass after new rules: the same %v", pass == first.pass)
	}
	changed.PassSecret = "rotated"
	n.role(changed)
	n.apply()
	if got := n.a.sm.handler.Load().pass; got == pass || got.auth == pass.auth {
		t.Fatal("a new secret kept the old pass")
	}
	changed = mirrorPB(mirrorName)
	changed.BaseUrl, changed.PassSecret = "https://127.0.0.1:1/other", "another"
	n.role(changed)
	n.apply()
	if code, body := n.ask(mirrorName, "/other/"+mirrorTokA, true); code != 200 || body != "snapshot" || n.a.sm.site.server != site {
		t.Fatalf("new prefix: %d %q", code, body)
	}
	if h := n.a.sm.handler.Load(); h.pass == first.pass || h.pass.auth == first.pass.auth || h.pass.base.Path != "/other" {
		t.Fatal("another address and secret kept the old way to the panel")
	}
	if h := n.a.sm.handler.Load(); h.limit != first.limit || h.open != first.open || h.bodies != first.bodies || h.sending != first.sending ||
		h.netLimit != first.netLimit {
		t.Fatal("a new role gave every source a new budget")
	}

	const next = "next.example.test"
	n.role(mirrorPB(next))
	n.apply()
	if got := n.cn(next); got != next || n.a.sm.site.server == site {
		t.Fatalf("the new name answered by %q", got)
	}
	if got := n.certs.names(); !slices.Equal(got, []string{next, next}) {
		t.Fatalf("certificates held for %v", got)
	}

	n.a.mirror.set(nil, mirrorPB(next)) // no key, no role
	n.apply()
	n.wantNoFront()
	if got := n.certs.names(); len(got) != 0 || n.opened() || !n.portFree() || n.status() != nil {
		t.Fatalf("left behind: certificates %v, port open %v", got, n.opened())
	}
}

// Another program on 443: the status says so and nothing else changes; once it is free the site comes up.
func TestSubMirrorSitePortTaken(t *testing.T) {
	n := newMirrorNode(t)
	other, err := net.Listen("tcp", n.addr())
	if err != nil {
		t.Fatal(err)
	}
	n.role(mirrorPB(mirrorName))
	n.apply()
	if st := n.status(); st == nil || st.Error != hostFrontDown || n.a.sm.site.server != nil || n.opened() {
		t.Fatalf("status %+v, port let in %v", st, n.opened())
	}
	_ = other.Close()
	n.sweep()
	if st := n.status(); st.Error != "" || !n.opened() {
		t.Fatalf("status %+v after the port is free", st)
	}
	n.serves("after the port is free")
}

// After a restart without the panel the mirror serves again, with a desired state or with its role alone. Retiring the node
// leaves nothing.
func TestSubMirrorSiteAfterRestartAndRetire(t *testing.T) {
	n := newMirrorNode(t)
	n.role(mirrorPB(mirrorName))
	n.apply()
	for _, stateless := range []bool{false, true} {
		n.a.closeEngines()
		if !n.portFree() {
			t.Fatal("the port is held after the agent stopped")
		}
		if stateless {
			if err := os.Remove(filepath.Join(n.h.dir, fileState)); err != nil {
				t.Fatal(err)
			}
		}
		n.a = n.h.newAgent()
		n.h.a = n.a
		n.a.cfg.Certs = n.certs
		t.Cleanup(n.a.closeEngines)
		n.a.restore(context.Background())
		n.serves("after a restart")
	}

	// A sweep at revision 0 keeps it, and closes it when the role goes.
	n.a.handle(context.Background(), job{sweep: true})
	n.serves("after a sweep")
	n.role(nil)
	n.a.handle(context.Background(), job{sweep: true})
	n.wantNoFront()

	n.role(mirrorPB(mirrorName))
	n.apply()
	n.a.cancel = func(error) {}
	n.a.retire(context.Background(), job{retire: &pb.Retire{RequestId: "r"}})
	if got := n.certs.names(); len(got) != 0 || !n.portFree() || n.a.sm.site.server != nil {
		t.Fatalf("after retire: certificates %v", got)
	}
	if _, err := os.Stat(filepath.Join(n.h.dir, subMirrorDir)); !os.IsNotExist(err) {
		t.Fatalf("records after retire: %v", err)
	}
}

// The mirror beside the subscription host: the host's site stays what strangers get, and a relay gets neither one's port.
func TestSubMirrorSiteBesideTheHost(t *testing.T) {
	n := newMirrorNode(t)
	const site = "site.example.test"
	n.a.applySubHost(&pb.NodeSettings{SubHost: &pb.SubHostRole{Names: []string{"sub.example.test"}, Path: "/sub-host-bridge-path", SiteName: site}})
	n.role(mirrorPB(mirrorName))
	n.apply()
	for sni, want := range map[string]string{mirrorName: mirrorName, site: site, "sub.example.test": site, "unknown.example.test": site} {
		if got := n.cn(sni); got != want {
			t.Errorf("%s answered by %q, want %q", sni, got, want)
		}
	}
	n.serves("beside the host")

	// A name the host has is not the mirror's to take.
	n.role(mirrorPB(site))
	n.apply()
	if st := n.status(); st.Error != plugin.SubHostNameTaken || n.a.sm.site.server != nil {
		t.Fatalf("status %+v", st)
	}
	if got := n.cn(site); got != site || n.a.subHostStatus().Error != "" {
		t.Fatalf("the host after an unfit mirror: %q", got)
	}
}

func TestSubMirrorKeepsTCPPortFromRelays(t *testing.T) {
	n := newMirrorNode(t)
	host := &relayHost{fakeHost: n.h.host}
	n.a.host = host
	n.role(mirrorPB(mirrorName))
	dnat := relay("rly_v4", "tcp", uint32(n.port), "203.0.113.7", 443)
	res := results(n.a.applyDesired(context.Background(), withRelays(fullState(1), relays(dnat))))
	if got := res[dnat.RelayId]; got == nil || got.Ok || !strings.Contains(got.Error, "subscription host or mirror") {
		t.Fatalf("relay on the mirror's port: %+v", got)
	}
	n.serves("with a relay asking for the port")
}

// A role that cannot be saved is not served, and is saved again without the panel saying it once more. A reset and another
// key drop the records and keep the role; a role that is none says so.
func TestSubMirrorRoleIsSaved(t *testing.T) {
	n := newMirrorNode(t)
	state := filepath.Join(n.a.mirror.dir, subMirrorStateFile)
	saved, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state, "x"), 0o700); err != nil { // nothing is renamed over a directory
		t.Fatal(err)
	}
	n.role(mirrorPB(mirrorName))
	n.apply()
	n.wantNoFront()
	if st := n.status(); st == nil || st.Name != mirrorName || st.Error != "role_not_saved" || n.a.mirror.retry() {
		t.Fatalf("status %+v", st)
	}
	if err := os.RemoveAll(state); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	for len(n.a.jobs) > 0 {
		<-n.a.jobs
	}
	n.a.retryRoles()
	if n.a.mirror.servingRole() == nil || len(n.a.jobs) != 1 || !(<-n.a.jobs).sweep {
		t.Fatal("the role was not saved again, or nobody was told")
	}
	n.sweep()
	n.serves("once saved")

	// Another name that cannot be saved: it serves by the old one, and says so under the new one, which is the one asked about.
	if saved, err = os.ReadFile(state); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	n.role(mirrorPB("other.example.test"))
	if st := n.a.mirror.status(); st == nil || st.Name != "other.example.test" || st.Error != "role_not_saved" || n.a.mirror.servingRole().Name != mirrorName {
		t.Fatalf("status %+v", st)
	}
	if err := os.RemoveAll(state); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	n.role(mirrorPB(mirrorName))

	restarted := func() *subMirror { return openSubMirror(n.h.dir, n.a.log, n.a.now) }
	if m := restarted(); m.servingRole() == nil || m.servingRole().Name != mirrorName || m.status().Name != mirrorName {
		t.Fatalf("role after a restart: %+v, %+v", m.servingRole(), m.status())
	}
	n.a.mirror.apply(&pb.SubMirrorRecords{AfterSeq: 1, LastSeq: 2})
	if m := restarted(); m.seq != 2 || m.servingRole() == nil {
		t.Fatalf("a new cursor was saved without the role: %d, %+v", m.seq, m.servingRole())
	}
	n.a.mirror.apply(&pb.SubMirrorRecords{AfterSeq: 2, Reset_: true})
	other, _, _ := ed25519.GenerateKey(nil)
	for _, what := range []string{"a reset", "another key"} {
		if what == "another key" {
			n.a.mirror.set(other, mirrorPB(mirrorName))
		}
		seq, on := n.a.mirror.cursor()
		if m := restarted(); !on || seq != 0 || m.servingRole() == nil || m.count != 0 {
			t.Fatalf("%s: mirror %v, cursor %d, role %+v", what, on, seq, m.servingRole())
		}
	}

	// A reset keeps the role of the settings, also when it is only waiting to be saved: one taken away does not come back.
	n.a.mirror.set(other, mirrorPB(mirrorName))
	n.a.mirror.pending = &mirrorPending{other, nil}
	n.a.mirror.apply(&pb.SubMirrorRecords{AfterSeq: n.a.mirror.seq, Reset_: true})
	if m := restarted(); n.a.mirror.servingRole() != nil || m.servingRole() != nil {
		t.Fatal("a reset brought back a role that was taken away")
	}

	// The same when a new key cannot take the place of the old one.
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	n.role(mirrorPB(mirrorName))
	if st := n.a.mirror.status(); st == nil || st.Error != "role_not_saved" {
		t.Fatalf("a key that was not saved: %+v", st)
	}
	if err := os.RemoveAll(state); err != nil {
		t.Fatal(err)
	}
	if !n.a.mirror.retry() || n.a.mirror.servingRole() == nil {
		t.Fatal("the key was not saved again")
	}
	n.a.mirror.set(other, mirrorPB(mirrorName))

	for _, bad := range []*pb.SubMirrorRole{
		{Name: "Mirror.example.test", BaseUrl: "https://sub.example.com/p"},
		{Name: "mirror", BaseUrl: "https://sub.example.com/p"},
		{Name: mirrorName, BaseUrl: "http://sub.example.com/p"},
		{Name: mirrorName, BaseUrl: "https://sub.example.com/"},
		{Name: mirrorName, BaseUrl: "https://sub.example.com/p?x=1"},
	} {
		n.role(mirrorPB(mirrorName))
		n.a.mirror.set(other, bad)
		n.apply()
		if st := n.status(); st == nil || st.Name != bad.Name || st.Error != "role_invalid" || n.a.mirror.servingRole() != nil {
			t.Fatalf("%s %s: %+v", bad.Name, bad.BaseUrl, st)
		}
	}
}

// Why there is no certificate travels as a code: the library's text holds names and addresses.
func TestSubMirrorCertErrorCode(t *testing.T) {
	for in, want := range map[string]string{
		"": "",
		"429 urn:ietf:params:acme:error:rateLimited: too many for mirror.example.test":                                             "rateLimited",
		`acme/autocert: unable to satisfy "https://acme/order/1" for domain "mirror.example.test": no viable challenge type found`: "validation_failed",
		"dial tcp 203.0.113.7:443: connect: connection refused":                                                                    "failed",
	} {
		if got := certErrorCode(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestSubMirrorRateLimit(t *testing.T) {
	s := newMirrorSite(t)
	s.apply(1, s.record(mirrorTokA, "", submirror.FormatList, 1, submirror.Answer{Body: []byte("list")}))
	now := mirrorNow
	s.h.limit.Now = func() time.Time { return now }
	s.h.netLimit.Now = s.h.limit.Now
	ask := func(from, path string) int {
		req := mirrorRequest("GET", path, "User-Agent", mirrorHappUA)
		req.RemoteAddr = from
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, req)
		return rec.Code
	}
	link, unknown := mirrorPrefix+"/"+mirrorTokA, mirrorPrefix+"/"+mirrorTokB
	for range 100 { // what is not a request of the subscription does not count
		ask("192.0.2.1:1000", "/favicon.ico")
	}
	for i := range mirrorBurst {
		if code := ask("[2001:db8::1]:1000", link); code != 200 {
			t.Fatalf("request %d of the burst: %d", i, code)
		}
	}
	// Over it a link the node knows is told to come later: the one who asks may share the address with the one who asked too
	// much. Anyone else gets the decoy.
	for from, want := range map[string]int{"[2001:db8::2]:2000": 503, "[2001:db8:0:1::1]:1000": 200, "192.0.2.1:1000": 200} {
		if code := ask(from, link); code != want {
			t.Errorf("%s: %d, want %d", from, code, want)
		}
	}
	if code := ask("[2001:db8::2]:2000", unknown); code != 404 {
		t.Errorf("an unknown link over the limit: %d", code)
	}
	sync := mirrorRequest("GET", mirrorPrefix+"/client/sync", "Authorization", mirrorKey)
	sync.RemoteAddr = "[2001:db8::2]:2000"
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, sync)
	wantAnswer(t, "a sync over the limit", rec, "json")
	now = now.Add(time.Second)
	for i := range mirrorRate + 1 {
		if code := ask("[2001:db8::1]:1000", link); (code == 200) != (i < mirrorRate) {
			t.Errorf("request %d after a second: %d", i, code)
		}
	}

	// A /48 has a budget of its own, however many of its networks ask.
	served := 0
	for i := range mirrorNetBurst + 50 {
		if ask("[2001:db8:7:"+strconv.FormatInt(int64(i), 16)+"::1]:1000", link) == 200 {
			served++
		}
	}
	if served != mirrorNetBurst {
		t.Errorf("a /48 got %d answers at once, want %d", served, mirrorNetBurst)
	}
}

// A reader that takes nothing does not keep one of the handler's places: the sending is bounded, on HTTP/1.1 and HTTP/2.
func TestSubMirrorSendIsBounded(t *testing.T) {
	old := mirrorSendLimit
	mirrorSendLimit = 2 * time.Second // of the TLS handshake too
	t.Cleanup(func() { mirrorSendLimit = old })
	n := newMirrorNode(t)
	now := time.Now()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	n.pub = pub
	n.role(mirrorPB(mirrorName))
	big := bytes.Repeat([]byte{'a'}, 7<<20) // small as a record, big on the wire to a client that takes no gzip
	raw, err := submirror.NewSnapshot(priv, mirrorTokA, "", submirror.FormatList, 1, now.Add(-time.Minute), now.Add(time.Hour), submirror.Answer{Body: big})
	if err != nil {
		t.Fatal(err)
	}
	n.a.mirror.apply(&pb.SubMirrorRecords{Records: [][]byte{raw}, LastSeq: 1})
	n.apply()

	for _, proto := range []string{"http/1.1", "h2"} {
		tcp, err := net.Dial("tcp", n.addr())
		if err != nil {
			t.Fatal(err)
		}
		defer tcp.Close()
		_ = tcp.(*net.TCPConn).SetReadBuffer(4 << 10)
		conn := tls.Client(tcp, &tls.Config{ServerName: mirrorName, NextProtos: []string{proto}, InsecureSkipVerify: true})
		path := mirrorPrefix + "/" + mirrorTokA
		if proto == "h2" {
			if _, err := io.WriteString(conn, http2.ClientPreface); err != nil {
				t.Fatal(err)
			}
			fr := http2.NewFramer(conn, bufio.NewReader(conn))
			var head bytes.Buffer
			enc := hpack.NewEncoder(&head)
			for _, f := range [][2]string{{":method", "GET"}, {":scheme", "https"}, {":authority", mirrorName}, {":path", path}, {"user-agent", mirrorHappUA}} {
				_ = enc.WriteField(hpack.HeaderField{Name: f[0], Value: f[1]})
			}
			// windows that never close: only the bytes on the wire can stop the server
			if err := fr.WriteSettings(http2.Setting{ID: http2.SettingInitialWindowSize, Val: 1<<31 - 1}); err != nil {
				t.Fatal(err)
			}
			_ = fr.WriteWindowUpdate(0, 1<<30)
			err = fr.WriteHeaders(http2.HeadersFrameParam{StreamID: 1, BlockFragment: head.Bytes(), EndStream: true, EndHeaders: true})
		} else {
			_, err = io.WriteString(conn, "GET "+path+" HTTP/1.1\r\nHost: "+mirrorName+"\r\nUser-Agent: "+mirrorHappUA+"\r\n\r\n")
		}
		if err != nil {
			t.Fatal(err)
		}
		held := func() int { return n.a.sm.handler.Load().open.inUse() }
		eventually(t, func() bool { return held() == 1 }, proto+": the answer is being written")
		eventually(t, func() bool { return held() == 0 }, proto+": the place is given back")
	}
}

// The role that comes with HelloAck starts the site at once, not at the next change of the desired state. A retired node
// serves nothing, whatever it still remembers.
func TestSubMirrorRoleOfHelloAck(t *testing.T) {
	n := newMirrorNode(t)
	for len(n.a.jobs) > 0 {
		<-n.a.jobs
	}
	n.a.onHelloAck(&pb.HelloAck{Settings: &pb.NodeSettings{SubMirrorKey: n.pub, SubMirror: mirrorPB(mirrorName)}})
	if len(n.a.jobs) != 1 || !(<-n.a.jobs).sweep {
		t.Fatal("nobody was told of the role")
	}
	if n.a.mirror.servingRole() == nil {
		t.Fatal("no role")
	}
	n.a.mirror.close()
	if n.a.mirror.servingRole() != nil {
		t.Fatal("a retired node has a role to serve")
	}
}

// The certificate of a TLS-ALPN-01 challenge is not the site's: the panel verifies a subscription host by the pin of the
// site, and a check of the CA must not change it.
func TestOwnSitePinIgnoresAChallenge(t *testing.T) {
	leaf := func(name string) *tls.Certificate {
		c, err := shareCerts{}.Acquire(context.Background(), name, plugin.TLS{ServerName: name})
		if err != nil {
			t.Fatal(err)
		}
		cert, _ := c.GetCertificate(nil)
		return cert
	}
	site, challenge := leaf("site.example.test"), leaf("challenge.example.test")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := newHostSite(ln, func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if slices.Equal(h.SupportedProtos, []string{"acme-tls/1"}) {
			return challenge, nil
		}
		return site, nil
	}, http.NotFoundHandler(), sitehttp.ConfigureSiteHTTP2)
	defer s.close()
	dial := func(protos ...string) {
		t.Helper()
		c, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{ServerName: "site.example.test", NextProtos: protos, InsecureSkipVerify: true})
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
	}
	dial("h2")
	pin := s.pin()
	dial("acme-tls/1")
	if pin == "" || s.pin() != pin {
		t.Fatalf("pin %q became %q", pin, s.pin())
	}
}
