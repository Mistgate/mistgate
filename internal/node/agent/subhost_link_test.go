package agent

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/subhost"
)

// A host's own link to its subscription name goes through its bridge entry, never out to the network; any other address is
// dialled as before.
func TestHostLinkDialsThroughTheBridge(t *testing.T) {
	r := newShareRig(t)
	withSubHostPort(t, r.port)
	a := r.h.a
	a.applySubHost(&pb.NodeSettings{SubHost: &pb.SubHostRole{Names: []string{"sub.example.test"}, Path: "/sub-host-bridge-path", SiteName: "site.example.test"}})
	r.apply()
	var direct []string
	a.directDialContext = func(_ context.Context, _, addr string) (net.Conn, error) {
		direct = append(direct, addr)
		return nil, errors.New("no network in this test")
	}
	client, _ := a.newLinkHTTPClient()
	dial := client.Transport.(*http.Transport).DialContext
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := dial(ctx, "tcp", "SUB.example.test:443"); err == nil {
		t.Fatal("no panel holds the bridge: the dial must fail")
	}
	if len(direct) != 0 {
		t.Fatalf("the host's own link went out to %v", direct)
	}
	if _, err := dial(context.Background(), "tcp", "other.example.test:443"); err == nil || len(direct) != 1 {
		t.Fatalf("another address must be dialled as before: %v %v", err, direct)
	}
}

type localControlEntry struct {
	subhost.Entry
	address string
	opened  chan struct{}
}

func (e localControlEntry) DialExit(ctx context.Context, _, _ string, _ time.Duration) (net.Conn, error) {
	e.opened <- struct{}{}
	return (&net.Dialer{}).DialContext(ctx, "tcp", e.address)
}

func TestSubHostKeepsMTLSAndReturnsToTheOriginalEndpoint(t *testing.T) {
	h := newHarness(t, harnessOpts{noStart: true})
	a := h.a
	const domain = "sub.example.test"
	role := &pb.SubHostRole{Names: []string{domain}, Path: "/private-host-path"}
	control := localControlEntry{address: h.panel.addr(), opened: make(chan struct{}, 2)}
	a.sh.intake = subhost.New(a.hostEntry, control, nil, "")
	t.Cleanup(a.closeEngines)
	direct := make(chan struct{}, 2)
	a.directDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		direct <- struct{}{}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	for _, leaving := range []bool{false, true} {
		a.applySubHost(&pb.NodeSettings{SubHost: role, SubHostAccess: &pb.SubHostAccess{Domain: domain, ReturnDirect: leaving}})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); _ = a.session(ctx) }()
		t.Cleanup(func() { cancel(); <-done })
		h.waitConnected() // the fake panel accepts the original agent certificate over mTLS
		cancel()
		<-done
		want, other := control.opened, direct
		if leaving {
			want, other = direct, control.opened
		}
		if len(want) != 1 || len(other) != 0 || a.linkOnly() {
			t.Fatalf("leaving=%v: did not connect over mTLS on the preferred route", leaving)
		}
		<-want
	}
}

func TestSubHostMTLSRenewsAndFetchesWithoutDirectPanel(t *testing.T) {
	h := newHarness(t, harnessOpts{noStart: true})
	a := h.a
	const domain = "sub.example.test"
	a.meta.Panel = "127.0.0.1:0" // only the tunnel can reach the fake panel
	control := localControlEntry{address: h.panel.addr(), opened: make(chan struct{}, 4)}
	a.sh.intake = subhost.New(a.hostEntry, control, nil, "")
	t.Cleanup(a.closeEngines)
	raw := testNetworkTableBytes(t, 64500)
	settings := networkSettings(raw)
	settings.SubHost = &pb.SubHostRole{Names: []string{domain}, Path: "/private-host-path"}
	settings.SubHostAccess = &pb.SubHostAccess{Domain: domain}
	a.applySubHost(settings)
	h.panel.settings.Store(settings)
	setNetworkBundle(h.panel, raw)
	h.panel.bundle[binName] = newBin

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.renew(ctx); !errors.Is(err, errNoSession) {
		t.Fatalf("renewal without the hosted session: %v", err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = a.session(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	h.waitConnected()
	eventually(t, func() bool { return a.cur.Load() != nil }, "the authenticated session is usable")
	serial := a.id.Load().cert.Leaf.SerialNumber
	if err := a.renew(ctx); err != nil {
		t.Fatalf("renewal through the host: %v", err)
	}
	saved, err := loadIdentity(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	if saved.cert.Leaf.SerialNumber.Cmp(serial) == 0 || saved.cert.Leaf.SerialNumber.Cmp(a.id.Load().cert.Leaf.SerialNumber) != 0 {
		t.Fatal("the renewed credential was not installed and persisted")
	}
	const offset = 10
	var body bytes.Buffer
	total, err := (updSource{a: a}).Fetch(ctx, binName, offset, &body)
	if err != nil || total != uint64(len(newBin)) || !bytes.Equal(body.Bytes(), newBin[offset:]) {
		t.Fatalf("resumed update through the host: total %d, bytes %d, error %v", total, body.Len(), err)
	}
	if a.networkTarget.Load() == nil {
		t.Fatal("the network table advertised in HelloAck was not configured")
	}
	if err := a.fetchNetworkTable(ctx, a.networkTarget.Load()); err != nil || a.nets.LoadedSHA() != fileSHA(raw) {
		t.Fatalf("network table through the host: %v", err)
	}
	if len(control.opened) != 1 || h.panel.connCount() != 1 || a.linkOnly() {
		t.Fatal("renewal or downloads left the existing mTLS control connection")
	}
}
