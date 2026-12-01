package agent

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
)

// The old host accepts TCP and reads the TLS ClientHello, but never answers it.
func unresponsiveSubHost(t *testing.T) (address string, heard, closed <-chan struct{}) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	clientHello, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		stop := context.AfterFunc(t.Context(), func() { _ = conn.Close() })
		defer stop()
		var first [1]byte
		if _, err := io.ReadFull(conn, first[:]); err != nil {
			return
		}
		close(clientHello)
		_, _ = io.Copy(io.Discard, conn)
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-finished
	})
	return ln.Addr().String(), clientHello, finished
}

func assertFailedSubHostClosed(t *testing.T, heard, closed <-chan struct{}) {
	t.Helper()
	select {
	case <-heard:
	default:
		t.Fatal("the old host did not receive a TLS ClientHello")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("the failed control connection was not closed")
	}
}

func assertSignedRouteUsable(t *testing.T, stream *websocketAgentTransport, cleanup func()) {
	t.Helper()
	defer cleanup()
	defer stream.Close()
	// The successful attempt's handshake context has already been canceled; the link still carries the session.
	if err := stream.Send(&pb.ConnectRequest{Message: &pb.ConnectRequest_Hello{Hello: &pb.Hello{}}}); err != nil {
		t.Fatalf("Hello on replacement route: %v", err)
	}
	ack, err := stream.Receive()
	if err != nil || ack.GetHelloAck() == nil {
		t.Fatalf("HelloAck on replacement route: %v, %v", ack, err)
	}
}

func TestSignedLinkTriesSuccessorAfterUnresponsiveHost(t *testing.T) {
	h := newHarness(t, harnessOpts{noStart: true})
	a := h.a
	a.settings.Store(&pb.NodeSettings{DialTimeoutS: 1})
	panel := httptest.NewTLSServer(newSessionLinkPanel(h))
	t.Cleanup(panel.Close)
	oldAddress, heard, closed := unresponsiveSubHost(t)
	endpoint, err := parseLinkBase(linkBaseOf(panel, 'a'))
	if err != nil {
		t.Fatal(err)
	}
	endpoint.Path += "link/" + a.meta.NodeID
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := panel.Client()
	stream, cleanup, err := a.dialSubHostLink(ctx, endpoint, client, client.Transport.(*http.Transport), func(yield func(subHostDial) bool) {
		for _, address := range []string{oldAddress, panel.Listener.Addr().String()} {
			if !yield(func(ctx context.Context) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", address)
			}) {
				return
			}
		}
	})
	if err != nil {
		t.Fatalf("successor link after old host stopped answering: %v", err)
	}
	assertSignedRouteUsable(t, stream, cleanup)
	assertFailedSubHostClosed(t, heard, closed)
}

func TestSignedLinkFallsBackPublicAfterUnresponsiveFleetHost(t *testing.T) {
	h, lp, previous, current := prevLinkHarness(t)
	a := h.a
	a.meta.Link, a.cfg.LinkURL, a.meta.PrevLink, a.meta.NextLink = current, current, previous, ""
	a.currentFailed = true
	// The previous endpoint still reports the abandoned destination in its HelloAck.
	lp.settings = &pb.NodeSettings{PanelLinkUrl: current}
	a.settings.Store(&pb.NodeSettings{DialTimeoutS: 1})
	oldAddress, heard, closed := unresponsiveSubHost(t)
	oldHost, oldPort, err := net.SplitHostPort(oldAddress)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(oldPort, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	u, err := parseLinkBase(previous)
	if err != nil {
		t.Fatal(err)
	}
	a.meta.SubHostAccess = &pb.SubHostAccess{Domain: u.Hostname(), Hosts: []*pb.BridgeDial{{
		EntryNodeId: "nod_msk1", Host: oldHost, Port: uint32(port), Sni: "old.example.test", Path: "/private-bridge-path",
	}}}
	if err := saveMeta(h.dir, &a.meta); err != nil {
		t.Fatal(err)
	}
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		a.worker(t.Context())
	}()
	t.Cleanup(func() { <-workerDone })
	end := startLinkTurn(t, h, "")
	if lp.session(t) != linkPrefix('a') {
		t.Fatal("did not reach the previous address over the public lane")
	}
	eventually(t, func() bool {
		a.metaMu.Lock()
		defer a.metaMu.Unlock()
		return a.meta.Link == previous && a.meta.PrevLink == "" && a.meta.NextLink == current
	}, "rollback kept the previous route current without dropping the pending destination")
	ds := fullState(1)
	ds.Settings = lp.settings
	lp.push <- &pb.ConnectResponse{Message: &pb.ConnectResponse_DesiredState{DesiredState: ds}}
	select {
	case r := <-lp.applies:
		if r.Revision != 1 || r.Status != pb.ApplyStatus_APPLY_STATUS_APPLIED {
			t.Fatalf("apply on the recovered session: %v", r)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("stale panel settings ended the recovered session")
	}
	endSession(t, h)
	_ = end()
	saved := readMeta(t, h.dir)
	if saved.Link != previous || saved.NextLink != current || lp.dialsTo('b') != 0 {
		t.Fatal("stale HelloAck or DesiredState prompted an immediate switch")
	}
	assertFailedSubHostClosed(t, heard, closed)
}
