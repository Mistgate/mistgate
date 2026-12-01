package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentlink"
	"google.golang.org/protobuf/proto"
)

const linkHandshakeTimeout = 10 * time.Second

type websocketAgentTransport struct {
	ctx         context.Context
	conn        *websocket.Conn
	link        *agentlink.Link
	closeOnce   sync.Once
	established bool
	// onEstablished runs once the HelloAck arrived over this link (a new link address is then committed: panellink.go).
	onEstablished func() error
}

func (s *websocketAgentTransport) Context() context.Context { return s.ctx }

func (s *websocketAgentTransport) Send(m *pb.ConnectRequest) error {
	return s.link.Write(s.ctx, m)
}

func (s *websocketAgentTransport) Receive() (*pb.ConnectResponse, error) {
	typ, frame, err := s.link.Read(s.ctx)
	if err != nil {
		return nil, err
	}
	if typ != websocket.MessageBinary {
		return nil, errors.New("panel sent a non-binary link frame")
	}
	var m pb.ConnectResponse
	if err := proto.Unmarshal(frame, &m); err != nil {
		return nil, errors.New("panel sent an invalid ConnectResponse frame")
	}
	return &m, nil
}

func (s *websocketAgentTransport) CloseSend() error { return s.Close() }

func (s *websocketAgentTransport) Close() error {
	var err error
	s.closeOnce.Do(func() { err = s.conn.Close(websocket.StatusNormalClosure, "") })
	return err
}

func parseLinkBase(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "wss" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("link URL must be wss://host/<secret-prefix>")
	}
	if u.Path == "" || len(strings.Trim(u.Path, "/")) < 16 {
		return nil, errors.New("link URL must include a secret path prefix of at least 16 characters")
	}
	return u, nil
}

func (a *Agent) dialLink(ctx context.Context) (*websocketAgentTransport, func(), error) {
	return a.dialLinkVia(ctx, "")
}

// dialLinkVia dials the panel's link at its current address, through the panel bridge of entry node viaNodeID when set.
func (a *Agent) dialLinkVia(ctx context.Context, viaNodeID string) (*websocketAgentTransport, func(), error) {
	return a.dialLinkBase(ctx, a.linkURL(), viaNodeID)
}

// dialLinkBase dials the link of the panel at the link base address raw (wss://host/<secret-prefix>/), through the panel
// bridge of entry node viaNodeID when set.
func (a *Agent) dialLinkBase(ctx context.Context, raw, viaNodeID string) (*websocketAgentTransport, func(), error) {
	base, err := parseLinkBase(raw)
	if err != nil {
		return nil, nil, err
	}
	endpoint := *base
	endpoint.Path = strings.TrimRight(base.Path, "/") + "/link/" + url.PathEscape(a.meta.NodeID)
	endpoint.RawPath = ""
	endpoint.RawQuery = ""
	endpoint.Fragment = ""
	endpoint.Scheme = "wss"

	var client *http.Client
	var cleanup func()
	if viaNodeID == "" {
		client, cleanup = a.newLinkHTTPClient()
		if access := a.subHostAccess(); access != nil && strings.EqualFold(strings.TrimSuffix(base.Hostname(), "."), access.Domain) && a.linkHTTPClient == nil {
			transport := client.Transport.(*http.Transport)
			direct := transport.DialContext
			transport.DialContext = func(dctx context.Context, network, addr string) (net.Conn, error) {
				if conn, err := a.dialSubHostAccess(dctx, ctx, access); err == nil {
					return conn, nil
				}
				// An enrollment or a move can still reach the signed link on the public lane, without using its reserve.
				return direct(dctx, network, addr)
			}
		}
	} else {
		client, cleanup, err = a.newLinkHTTPClientVia(viaNodeID)
		if err != nil {
			return nil, nil, err
		}
	}

	hctx, cancel := context.WithTimeout(ctx, linkHandshakeTimeout)
	defer cancel()
	ws, _, err := websocket.Dial(hctx, endpoint.String(), &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		if cleanup != nil {
			cleanup()
		}
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, nil, fmt.Errorf("link TLS or WebSocket dial failed: %w", err)
	}
	ws.SetReadLimit(agentlink.MaxFrameSize)
	refuse := func(reason error) (*websocketAgentTransport, func(), error) {
		_ = ws.Close(websocket.StatusPolicyViolation, "")
		if cleanup != nil {
			cleanup()
		}
		return nil, nil, reason
	}

	typ, frame, err := agentlink.ReadFrame(hctx, ws)
	if err != nil || typ != websocket.MessageBinary {
		return refuse(errors.New("panel link challenge rejected"))
	}
	var challenge pb.LinkChallenge
	if proto.Unmarshal(frame, &challenge) != nil || len(challenge.Nonce) != 32 || challenge.Audience != base.Host {
		return refuse(errors.New("panel link challenge rejected"))
	}
	id := a.id.Load()
	key, ok := id.cert.PrivateKey.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return refuse(errors.New("node link key is invalid"))
	}
	// The agent asks the panel to seal the session (the marker in its nonce) and signs that nonce too (v2). Only after a
	// handshake that failed once the proof was sent does the next dial sign as an agent of the older panels did (v1, still
	// asking to seal): a panel that cannot read v2 hangs up, and the old proof is the one it knows. A v2 dial takes a sealed
	// answer only.
	legacy := a.linkLegacy.Swap(false) && !a.linkPlain
	nodeNonce, err := agentlink.SealNonce()
	if a.linkPlain {
		_, err = rand.Read(nodeNonce)
	}
	if err != nil {
		return refuse(errors.New("node link nonce generation failed"))
	}
	digest := agentlink.AgentDigestV2(a.meta.NodeID, challenge.Audience, challenge.Nonce, nodeNonce)
	if legacy || a.linkPlain {
		digest = agentlink.AgentDigest(a.meta.NodeID, challenge.Audience, challenge.Nonce)
	}
	signature, err := agentlink.Sign(key, digest)
	if err != nil {
		return refuse(errors.New("node link signature failed"))
	}
	if err := agentlink.WriteFrame(hctx, ws, &pb.LinkAuth{NodeId: a.meta.NodeID, Nonce: nodeNonce, Signature: signature}); err != nil {
		return refuse(errors.New("panel link authentication failed"))
	}
	refuse = func(reason error) (*websocketAgentTransport, func(), error) {
		if !legacy && !a.linkPlain {
			a.linkLegacy.Store(true)
		}
		_ = ws.Close(websocket.StatusPolicyViolation, "")
		if cleanup != nil {
			cleanup()
		}
		return nil, nil, reason
	}
	typ, frame, err = agentlink.ReadFrame(hctx, ws)
	if err != nil || typ != websocket.MessageBinary {
		return refuse(errors.New("panel link authentication failed"))
	}
	var accepted pb.LinkAccept
	if proto.Unmarshal(frame, &accepted) != nil {
		return refuse(errors.New("panel link authentication failed"))
	}
	if id.caCert == nil {
		return refuse(errors.New("panel link authentication failed"))
	}
	caKey, ok := id.caCert.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		return refuse(errors.New("panel link authentication failed"))
	}
	var keys []byte // nil: an older panel, which signs the plain digest and does not seal (never after a v2 proof)
	switch {
	case agentlink.Verify(caKey, agentlink.SealedPanelDigest(a.meta.NodeID, challenge.Audience, challenge.Nonce, nodeNonce), accepted.Signature):
		if keys, err = agentlink.SealKeys(key, caKey, a.meta.NodeID, challenge.Audience, challenge.Nonce, nodeNonce); err != nil {
			return refuse(errors.New("panel link authentication failed"))
		}
	case (legacy || a.linkPlain) && agentlink.Verify(caKey, agentlink.PanelDigest(a.meta.NodeID, challenge.Audience, challenge.Nonce, nodeNonce), accepted.Signature):
	default:
		return refuse(errors.New("panel link authentication failed"))
	}
	return &websocketAgentTransport{ctx: ctx, conn: ws, link: agentlink.NewLink(ws, keys, true)}, cleanup, nil
}

// newLinkHTTPClient shares the link transport's TLS settings and test seam with link downloads.
// A test-injected client is owned by the test; production clients are per operation and cleaned up by the caller.
func (a *Agent) newLinkHTTPClient() (*http.Client, func()) {
	if a.linkHTTPClient != nil {
		return a.linkHTTPClient, nil
	}
	st := a.settings.Load()
	if st == nil {
		st = &pb.NodeSettings{}
	}
	timeout := dialTimeout(st)
	dialContext := (&net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}).DialContext
	if a.directDialContext != nil {
		dialContext = a.directDialContext
	}
	direct := dialContext
	// A subscription host reaches the panel at its own subscription name through its bridge (subhost.go), never through its
	// own public address: that fails behind 1:1 NAT, and would count against its own limits.
	dialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if viaHost, ok := a.dialHostLink(addr); ok {
			return viaHost(ctx, network, addr)
		}
		return direct(ctx, network, addr)
	}
	transport := &http.Transport{
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}},
		DialContext:         dialContext,
		TLSHandshakeTimeout: timeout,
		IdleConnTimeout:     30 * time.Second,
		MaxIdleConns:        1,
	}
	client := &http.Client{Transport: transport}
	return client, client.CloseIdleConnections
}

func (a *Agent) newLinkHTTPClientVia(entryNodeID string) (*http.Client, func(), error) {
	base, _ := a.newLinkHTTPClient()
	var transport *http.Transport
	switch current := base.Transport.(type) {
	case nil:
		transport = http.DefaultTransport.(*http.Transport).Clone()
	case *http.Transport:
		transport = current.Clone()
	default:
		return nil, nil, errors.New("link transport cannot use the bridge")
	}
	transport.DialContext = a.panelBridgeDial(entryNodeID)
	client := *base
	client.Transport = transport
	return &client, transport.CloseIdleConnections, nil
}

var _ agentTransport = (*websocketAgentTransport)(nil)

// keepalive pings the panel over the link every `every` and waits `timeout` for the pong. A link that went half-open
// (the panel host froze, nothing answers, no RST ever comes) has no other way to be noticed. A failed ping sends the
// error on dead and cancels the session, so connectLoop redials with its normal backoff. It needs a concurrent
// reader to see the pong: the session's Receive loop is one from the first frame on.
func (s *websocketAgentTransport) keepalive(every, timeout time.Duration, cancel context.CancelFunc, dead chan<- error) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		pctx, stop := context.WithTimeout(s.ctx, timeout)
		err := s.conn.Ping(pctx)
		stop()
		if err != nil {
			if s.ctx.Err() == nil {
				dead <- fmt.Errorf("no pong from the panel within %s: %w", timeout, err)
				cancel()
			}
			return
		}
	}
}
