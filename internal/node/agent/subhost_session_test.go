package agent

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/subhost"
	"github.com/mistgate/mistgate/internal/node/update"
)

func hostMTLSSession(t *testing.T, h *harness, returnDirect bool) (*pb.NodeSettings, <-chan struct{}) {
	t.Helper()
	const domain = "sub.example.test"
	settings := &pb.NodeSettings{
		SubHost:       &pb.SubHostRole{Names: []string{domain}, Path: "/private-host-path"},
		SubHostAccess: &pb.SubHostAccess{Domain: domain, ReturnDirect: returnDirect},
	}
	control := localControlEntry{address: h.panel.addr(), opened: make(chan struct{}, 8)}
	h.a.sh.intake = subhost.New(h.a.hostEntry, control, nil, "")
	t.Cleanup(h.a.closeEngines)
	h.a.applySubHost(settings)
	h.panel.settings.Store(settings)
	return settings, control.opened
}

// Keep the injected intake in place: Run's startup reconciliation would replace it with a listener
// built from real shared-port profiles, which these transport tests don't configure.
func startHostedTestLoop(t *testing.T, h *harness) {
	t.Helper()
	ctx, cancel := context.WithCancelCause(t.Context())
	h.a.runCtx, h.a.cancel = ctx, cancel
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.a.connectLoop(ctx)
	}()
	t.Cleanup(func() {
		cancel(nil)
		<-done
	})
}

func TestSubHostMTLSShortPreferredSessionTriesTheOtherRoute(t *testing.T) {
	for _, name := range []string{"host-first", "direct-first"} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, harnessOpts{noStart: true})
			returnDirect := name == "direct-first"
			_, hostDials := hostMTLSSession(t, h, returnDirect)
			direct := make(chan struct{}, 8)
			h.a.directDialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				direct <- struct{}{}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			}
			waitTurn := startLinkTurn(t, h, "")
			h.waitConnected()
			preferred, alternate := hostDials, (<-chan struct{})(direct)
			if returnDirect {
				preferred, alternate = alternate, preferred
			}
			if len(preferred) != 1 || len(alternate) != 0 {
				t.Fatal("the first session did not use the preferred route")
			}
			eventually(t, func() bool { return h.a.cur.Load() != nil }, "preferred route authenticated")
			h.panel.dropConn() // the authenticated stream drops before it is healthy
			h.waitConnected()  // the alternate must get a turn before any connect-loop retry
			if len(preferred) != 1 || len(alternate) != 1 {
				t.Fatal("early HelloAck did not allow the alternate route")
			}
			h.panel.dropConn()
			_ = waitTurn()
		})
	}
}

func TestSubHostMTLSRollbackUsesHostedRoute(t *testing.T) {
	h := newHarness(t, harnessOpts{noStart: true})
	settings, _ := hostMTLSSession(t, h, false)
	h.a.directDialContext = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("original endpoint unreachable")
	}
	lp := newSessionLinkPanel(h)
	lp.settings = settings
	lp.drop('b')
	server := httptest.NewTLSServer(lp)
	t.Cleanup(server.Close)
	b := linkBaseOf(server, 'b')
	h.a.linkHTTPClient = server.Client()
	if err := SetPanelLink(h.dir, b); err != nil {
		t.Fatal(err)
	}
	h.a.meta = readMeta(t, h.dir)
	startHostedTestLoop(t, h)
	if got := lp.session(t); got != linkPrefix('b') {
		t.Fatalf("new link: %q", got)
	}
	h.waitConnected()
	committedTo(t, h, "", "", false)
	if h.a.linkOnly() {
		t.Fatal("the saved hosted mTLS route did not become current again")
	}
}

func TestSubHostMTLSUpdateResumesAfterSessionLoss(t *testing.T) {
	fix := newUpdFix(t)
	h := newHarness(t, harnessOpts{noStart: true, cfg: fix.cfg(oldBuilt, "0.1.0-old", func(cfg *update.Config) {
		cfg.IdleTimeout = 2 * time.Second
	})})
	fix.panel = h.panel
	_, hostDials := hostMTLSSession(t, h, false)
	h.a.directDialContext = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("direct endpoint unreachable")
	}
	h.a.backoffMin, h.a.backoffMax = 100*time.Millisecond, 100*time.Millisecond
	const partial = 123
	h.panel.mu.Lock()
	h.panel.bundle = map[string][]byte{binName: newBin}
	h.panel.fetchStallAfter = partial
	h.panel.mu.Unlock()
	startHostedTestLoop(t, h)
	h.waitConnected()
	man, sig := fix.manifest(newBin, newBuilt)
	sendUpdate(h.panel, man, sig)
	eventually(t, func() bool {
		info, err := os.Stat(fix.exe + ".new")
		return err == nil && info.Size() == partial
	}, "the first session supplied a partial update")
	h.panel.mu.Lock()
	h.panel.fetchStallAfter = 0
	h.panel.mu.Unlock()
	h.panel.dropConn()
	h.waitConnected()
	res := h.panel.nextCmd()
	if !res.Ok || res.RequestId != "upd-1" {
		t.Fatalf("replacement session returned %v", res)
	}
	if got := fix.waitExec(); got != fix.exe || fix.sent.Load() != 1 {
		t.Fatalf("exec %q occurred without exactly one result on the wire", got)
	}
	if got, err := os.ReadFile(fix.exe); err != nil || !bytes.Equal(got, newBin) {
		t.Fatalf("resumed update did not install the verified binary: %v", err)
	}
	h.panel.mu.Lock()
	defer h.panel.mu.Unlock()
	if len(h.panel.fetches) != 2 || h.panel.fetches[0] != 0 || h.panel.fetches[1] != partial || len(hostDials) != 2 {
		t.Fatalf("download did not resume on the new control transport: offsets %v, host dials %d", h.panel.fetches, len(hostDials))
	}
}

func TestSubHostMTLSReturnDrainsAfterWork(t *testing.T) {
	h := newHarness(t, harnessOpts{noStart: true})
	settings, _ := hostMTLSSession(t, h, false)
	startHostedTestLoop(t, h)
	h.waitConnected()
	eventually(t, func() bool {
		return h.a.cur.Load().subHostHTTPClient() != nil
	}, "the initial session is hosted")
	done := make(chan struct{})
	defer func() {
		if done != nil {
			close(done)
		}
	}()
	work := done
	h.a.goBusy(func() { <-work })
	returning := &pb.NodeSettings{SubHost: settings.SubHost, SubHostAccess: &pb.SubHostAccess{Domain: settings.SubHostAccess.Domain, ReturnDirect: true}}
	h.panel.settings.Store(returning)
	h.a.applySubHost(returning)
	select {
	case <-h.panel.connects:
		t.Fatal("the hosted session was replaced while work was in flight")
	case <-time.After(1100 * time.Millisecond):
	}
	close(done)
	done = nil
	h.waitConnected()
	eventually(t, func() bool {
		s := h.a.cur.Load()
		return s != nil && s.subHostHTTPClient() == nil
	}, "session moved to the direct endpoint after finishing work")
}

func TestSubHostLinkReturnDrainsAfterApplying(t *testing.T) {
	h, lp, old, next := prevLinkHarness(t)
	h.a.meta.NextLink = ""
	h.start()
	if got := lp.session(t); got != linkPrefix('a') {
		t.Fatalf("initial link: %q", got)
	}
	ds := fullState(1)
	ds.Settings = &pb.NodeSettings{PanelLinkUrl: next, SubHostAccess: &pb.SubHostAccess{ReturnDirect: true}}
	lp.push <- &pb.ConnectResponse{Message: &pb.ConnectResponse_DesiredState{DesiredState: ds}}
	select {
	case r := <-lp.applies:
		if r.GetRevision() != 1 || r.GetStatus() != pb.ApplyStatus_APPLY_STATUS_APPLIED {
			t.Fatalf("the old session did not finish applying the return settings: %v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the old link closed before sending its apply result")
	}
	if got := lp.session(t); got != linkPrefix('b') {
		t.Fatalf("return link: %q", got)
	}
	committedTo(t, h, next, old, false)
}

func TestSubHostMTLSHealthyPreferredSessionDoesNotTryAlternate(t *testing.T) {
	h := newHarness(t, harnessOpts{noStart: true})
	hostMTLSSession(t, h, false)
	h.a.resetAfter = time.Nanosecond
	direct := make(chan struct{}, 1)
	h.a.directDialContext = func(context.Context, string, string) (net.Conn, error) {
		direct <- struct{}{}
		return nil, errors.New("direct endpoint unreachable")
	}
	waitTurn := startLinkTurn(t, h, "")
	h.waitConnected()
	eventually(t, func() bool { return h.a.cur.Load() != nil }, "preferred route authenticated")
	h.panel.dropConn()
	_ = waitTurn()
	if len(direct) != 0 {
		t.Fatal("a preferred route that had proved healthy should be retried with normal backoff")
	}
}
