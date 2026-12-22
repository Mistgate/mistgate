package fleet

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/coder/websocket"
	"github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/gen/mistgate/agent/v1/agentv1connect"
	"github.com/mistgate/mistgate/internal/agentlink"
	"google.golang.org/protobuf/proto"
)

const (
	defaultLinkHandshakeTimeout = 10 * time.Second
	// defaultLinkWriteTimeout bounds one frame to the agent. The session's loop both writes and watches the silence
	// deadline, so a write to a peer that stopped reading must not wait for TCP to give up. A long frame gets more time, a
	// second for each slowLinkBytes: a full state still reaches a node on a poor line.
	defaultLinkWriteTimeout = time.Minute
	slowLinkBytes           = 16 << 10
)

type agentSessionStream interface {
	Context() context.Context
	Receive() (*agentv1.ConnectRequest, error)
	Send(*agentv1.ConnectResponse) error
}

type connectSessionStream struct {
	ctx    context.Context
	stream *connect.BidiStream[agentv1.ConnectRequest, agentv1.ConnectResponse]
}

func (s connectSessionStream) Context() context.Context                  { return s.ctx }
func (s connectSessionStream) Receive() (*agentv1.ConnectRequest, error) { return s.stream.Receive() }
func (s connectSessionStream) Send(m *agentv1.ConnectResponse) error     { return s.stream.Send(m) }

type websocketSessionStream struct {
	ctx          context.Context
	ioCtx        context.Context
	link         *agentlink.Link
	writeTimeout time.Duration // 0 = defaultLinkWriteTimeout
	log          *slog.Logger  // carries the node id
}

func (s websocketSessionStream) Context() context.Context { return s.ctx }

func (s websocketSessionStream) Receive() (*agentv1.ConnectRequest, error) {
	typ, b, err := s.link.Read(s.ioCtx)
	if err != nil || typ != websocket.MessageBinary {
		if err == nil {
			err = errors.New("non-binary agent link frame")
		}
		return nil, err
	}
	var m agentv1.ConnectRequest
	if err := proto.Unmarshal(b, &m); err != nil {
		return nil, errors.New("invalid ConnectRequest frame")
	}
	return &m, nil
}

func (s websocketSessionStream) Send(m *agentv1.ConnectResponse) error {
	timeout := s.writeTimeout
	if timeout <= 0 {
		timeout = linkWriteTimeout(proto.Size(m))
	}
	ctx, cancel := context.WithTimeout(s.ioCtx, timeout)
	defer cancel()
	err := s.link.Write(ctx, m) // when ctx ends first, the library closes the connection
	if errors.Is(err, agentlink.ErrFrameTooLarge) && m.GetDesiredState() != nil {
		// Ending the session would only bring the same state back on the next one, for ever. The node keeps what it has,
		// and everything else (statistics, commands, renewal) goes on.
		logStateTooLarge(s.log, proto.Size(m))
		return nil
	}
	return err
}

func linkWriteTimeout(size int) time.Duration {
	return defaultLinkWriteTimeout + time.Duration(size/slowLinkBytes)*time.Second
}

// logStateTooLarge names why a node on the link stays behind.
func logStateTooLarge(log *slog.Logger, size int) {
	log.Error("the node's desired state is larger than a link frame and was not sent: the node keeps its last state",
		"code", "link_state_too_large", "bytes", size, "limit", agentlink.MaxFrameSize-agentlink.SealOverhead)
}

// LinkHandler serves the public, signed WebSocket transport. Mount it only beneath the stored secret path prefix.
// With Config.Remote set (the edge edition) it answers with the LinkMarker instead: the node's Durable Object holds the
// socket there, so both editions share this one mount.
func (f *Fleet) LinkHandler() http.Handler {
	// Link-only agents enrol here: the same Enroll as the mTLS endpoint (limiter, one-time token, CSR). Renew is not
	// routed (it needs a node identity); a renewing link agent sends ConnectRequest.renew on its session.
	enroll := connect.NewUnaryHandler(agentv1connect.EnrollmentServiceEnrollProcedure, enrollmentService{f}.Enroll,
		connect.WithReadMaxBytes(16<<10))
	// The Worker delegates WebSockets to a Durable Object. A compile-time condition keeps the
	// native socket and its VPS-only session hooks out of the wasm binary.
	var sessions http.Handler
	if runtime.GOOS == "js" || f.cfg.Remote != nil {
		sessions = LinkMarker()
	} else {
		sessions = f.linkSocketHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == agentv1connect.EnrollmentServiceEnrollProcedure {
			r.Body = http.MaxBytesReader(w, r.Body, 32<<10) // WithReadMaxBytes rejects, but Connect then drains the rest
			enroll.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/update/") {
			f.linkUpdateDownload(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/fetch/") {
			if runtime.GOOS == "js" {
				http.NotFound(w, r)
			} else {
				f.linkFetch(w, r)
			}
			return
		}
		sessions.ServeHTTP(w, r)
	})
}

func (f *Fleet) linkUpdateDownload(w http.ResponseWriter, r *http.Request) {
	if f.cfg.Remote == nil || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/update/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		http.NotFound(w, r)
		return
	}
	credentials := strings.Fields(r.Header.Get("Authorization"))
	token := ""
	if len(credentials) == 2 && strings.EqualFold(credentials[0], "Bearer") {
		token = credentials[1]
	}
	updates := f.updates()
	if updates == nil {
		http.Error(w, "update unavailable", http.StatusServiceUnavailable)
		return
	}
	asset, err := updates.LinkDownload(r.Context(), parts[0], parts[1], token)
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "update unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set(AssetMarkerHeader, asset)
	w.WriteHeader(http.StatusNoContent)
}

func (f *Fleet) linkSocketHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nodeID, ok := linkNodePath(r.URL.Path)
		if !ok || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{})
		if err != nil {
			return
		}
		ws.SetReadLimit(-1) // ReadFrame applies the shared 4 MiB cap and lets the handler choose the close status.
		closeStatus := websocket.StatusNormalClosure
		defer func() {
			_ = ws.Close(closeStatus, "")
		}()

		handshakeTimeout := f.linkHandshakeTimeout
		if handshakeTimeout <= 0 {
			handshakeTimeout = defaultLinkHandshakeTimeout
		}
		hsctx, cancelHandshake := context.WithCancel(r.Context())
		defer cancelHandshake()
		handshakeTimer := time.AfterFunc(handshakeTimeout, func() {
			_ = ws.Close(websocket.StatusPolicyViolation, "")
			cancelHandshake()
		})
		defer handshakeTimer.Stop()
		audience := r.Host
		panelNonce, challenge, err := LinkChallenge(audience)
		if err != nil || ws.Write(hsctx, websocket.MessageBinary, challenge) != nil {
			_ = ws.Close(websocket.StatusPolicyViolation, "")
			return
		}
		typ, frame, err := agentlink.ReadFrame(hsctx, ws)
		if err != nil || typ != websocket.MessageBinary {
			_ = ws.Close(websocket.StatusPolicyViolation, "")
			return
		}
		pc, acceptFrame, keys, ok := f.linkAccept(hsctx, nodeID, audience, panelNonce, frame)
		if !ok {
			_ = ws.Close(websocket.StatusPolicyViolation, "")
			return
		}

		// Claim ownership as soon as the proof is accepted, before Hello arrives.
		owner, ownerCtx := f.claimOwner(nodeID, r.Context())
		stopOwnerClose := context.AfterFunc(ownerCtx, func() {
			if isSuperseded(context.Cause(ownerCtx)) {
				_ = ws.Close(websocket.StatusCode(4000), "")
			}
		})
		defer stopOwnerClose()
		if ws.Write(hsctx, websocket.MessageBinary, acceptFrame) != nil {
			return
		}
		handshakeTimer.Stop()
		cancelHandshake()

		ownerCtx = context.WithValue(ownerCtx, sessionAudienceKey{}, audience)
		stream := &fetchSessionStream{agentSessionStream: websocketSessionStream{ctx: ownerCtx, ioCtx: r.Context(), link: agentlink.NewLink(ws, keys, false),
			writeTimeout: f.linkWriteTimeout, log: f.log.With("node", nodeID)}, f: f, nodeID: nodeID, now: f.now}
		defer stream.done()
		if err := (agentService{f}).runSession(ownerCtx, nodeID, pc, owner, stream); err != nil {
			if isSuperseded(err) {
				closeStatus = websocket.StatusCode(4000)
			} else {
				closeStatus = websocket.StatusPolicyViolation
			}
		}
	})
}

// LinkChallenge is the panel's first handshake frame: a fresh nonce bound to the host the agent dialled. The VPS
// handler and the edge Durable Object both run it.
func LinkChallenge(audience string) (nonce, frame []byte, err error) {
	if audience == "" {
		return nil, nil, errors.New("link challenge needs an audience")
	}
	nonce = make([]byte, 32)
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	frame, err = proto.Marshal(&agentv1.LinkChallenge{Nonce: nonce, Audience: audience})
	return nonce, frame, err
}

// linkAccept checks the agent's LinkAuth frame against the challenge nonce and, when the node proves its certificate,
// returns the LinkAccept frame signed with the panel CA, and the session's seal keys when the agent asked for sealing
// (agentlink.WantsSeal; nil = a plain session with an older agent). One database read (the node's certificates and its
// seal mark); the first sealed session of a node adds one write.
//
// The signature is v2 (AgentDigestV2, covers the agent's nonce, so the request to seal cannot be changed on the way) or
// v1 (AgentDigest, does not). A v2 proof must ask for sealing. A v1 proof that asks for it opens a sealed session, which
// nobody in the middle can use; one that does not is a plain session, and only a node that never sealed gets one: a v1
// proof can be forwarded with the marker taken out, so once a node has sealed, an unsealed session as that node is refused.
func (f *Fleet) linkAccept(ctx context.Context, nodeID, audience string, nonce, authFrame []byte) (peerCert, []byte, []byte, bool) {
	var auth agentv1.LinkAuth
	if !validLinkNodeID(nodeID) || proto.Unmarshal(authFrame, &auth) != nil || auth.NodeId != nodeID || len(auth.Nonce) != 32 {
		return peerCert{}, nil, nil, false
	}
	pc, pub, v2, sealed, ok := f.verifyLinkAuth(ctx, nodeID, agentlink.AgentDigestV2(nodeID, audience, nonce, auth.Nonce), agentlink.AgentDigest(nodeID, audience, nonce), auth.Signature)
	if !ok {
		return peerCert{}, nil, nil, false
	}
	seal := agentlink.WantsSeal(auth.Nonce)
	if v2 && !seal {
		return peerCert{}, nil, nil, false
	}
	if !seal && sealed {
		f.log.Warn("link session without sealing refused: the node sealed before", "code", "link_downgrade_refused", "node", nodeID)
		f.event(ctx, 2, "link_downgrade_refused", nodeID, nil)
		return peerCert{}, nil, nil, false
	}
	digest, keys := agentlink.PanelDigest(nodeID, audience, nonce, auth.Nonce), []byte(nil)
	if seal {
		var err error
		if keys, err = agentlink.SealKeys(f.ca.key, pub, nodeID, audience, nonce, auth.Nonce); err != nil {
			return peerCert{}, nil, nil, false
		}
		digest = agentlink.SealedPanelDigest(nodeID, audience, nonce, auth.Nonce)
	}
	sig, err := agentlink.Sign(f.ca.key, digest)
	if err != nil {
		return peerCert{}, nil, nil, false
	}
	frame, err := proto.Marshal(&agentv1.LinkAccept{Signature: sig})
	if err != nil {
		return peerCert{}, nil, nil, false
	}
	if seal && !sealed {
		if err := f.st.MarkNodeLinkSealed(ctx, nodeID); err != nil {
			// No session without the mark: the node would stay open to a later unsealed one. The agent dials again.
			f.log.Warn("link session refused: the seal mark was not saved", "code", "link_seal_mark_failed", "node", nodeID, "err", err)
			return peerCert{}, nil, nil, false
		}
	}
	return pc, frame, keys, true
}

// LinkAccept is linkAccept for the edge Durable Object (the VPS runs it inside LinkHandler): it reports the certificate
// the agent proved and the seal keys, which the object hands back on the open step (LinkIn.Seal).
func (f *Fleet) LinkAccept(ctx context.Context, nodeID, audience string, nonce, authFrame []byte) (serial string, notAfter time.Time, frame, seal []byte, ok bool) {
	pc, frame, seal, ok := f.linkAccept(ctx, nodeID, audience, nonce, authFrame)
	return pc.serial, pc.notAfter, frame, seal, ok
}

// LinkMarker is what LinkHandler answers with on the edge (Config.Remote set): a Worker cannot keep a WebSocket in
// the panel's wasm, so a GET with an upgrade is answered 204 with the node's id, and the Worker hands the original
// request to that node's Durable Object.
func LinkMarker() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nodeID, ok := linkNodePath(r.URL.Path)
		if !ok || r.Method != http.MethodGet || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set(LinkMarkerHeader, nodeID)
		w.WriteHeader(http.StatusNoContent)
	})
}

// LinkMarkerHeader carries the node id of a LinkMarker answer; the Worker strips it.
const LinkMarkerHeader = "X-Mistgate-Link"

// AssetMarkerHeader carries the release asset URL of a download answer; the Worker streams that URL and strips the header.
const AssetMarkerHeader = "X-Mistgate-Asset"

func linkNodePath(path string) (string, bool) {
	if !strings.HasPrefix(path, "/link/") {
		return "", false
	}
	id := strings.TrimPrefix(path, "/link/")
	return id, validLinkNodeID(id)
}

func validLinkNodeID(id string) bool {
	if len(id) != len("nod_")+26 || !strings.HasPrefix(id, "nod_") {
		return false
	}
	for _, ch := range id[len("nod_"):] {
		if !('a' <= ch && ch <= 'z') && !('2' <= ch && ch <= '7') {
			return false
		}
	}
	return true
}

// verifyLinkAuth returns the certificate that signed digestV2 (v2 = true) or digestV1, its key and the node's seal mark.
func (f *Fleet) verifyLinkAuth(ctx context.Context, nodeID string, digestV2, digestV1, signature []byte) (peerCert, *ecdsa.PublicKey, bool, bool, bool) {
	now := f.now().UTC()
	certs, sealed, err := f.st.LinkCertificates(ctx, nodeID, now)
	if err != nil {
		return peerCert{}, nil, false, false, false
	}
	for _, row := range certs {
		block, _ := pem.Decode([]byte(row.PEM))
		if block == nil || block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || cert.SerialNumber.Text(16) != row.Serial || !linkCertNamesNode(cert, nodeID) {
			continue
		}
		if _, err := cert.Verify(x509.VerifyOptions{Roots: f.ca.pool, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
			continue
		}
		pub, isKey := cert.PublicKey.(*ecdsa.PublicKey)
		if !isKey || pub.Curve != elliptic.P256() {
			continue
		}
		if agentlink.Verify(pub, digestV2, signature) {
			return peerCert{serial: row.Serial, notAfter: cert.NotAfter}, pub, true, sealed, true
		}
		if agentlink.Verify(pub, digestV1, signature) {
			return peerCert{serial: row.Serial, notAfter: cert.NotAfter}, pub, false, sealed, true
		}
	}
	return peerCert{}, nil, false, false, false
}

func linkCertNamesNode(cert *x509.Certificate, nodeID string) bool {
	if len(cert.URIs) != 1 {
		return false
	}
	u := cert.URIs[0]
	id := strings.TrimPrefix(u.Path, "/")
	legacy := u.Scheme == "mistgate" && u.Host == "node"
	if legacy {
		return id == nodeID
	}
	return u.Scheme == nodeURIScheme && u.Host == nodeURIHost && id == nodeID && !strings.Contains(id, "/")
}

func isSuperseded(err error) bool {
	var ce *connect.Error
	return errors.As(err, &ce) && ce.Code() == connect.CodeAborted
}
