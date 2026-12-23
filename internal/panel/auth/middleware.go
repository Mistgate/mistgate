package auth

import (
	"context"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/reqid"
)

// publicProcedures are the only admin API paths reachable without a session. The list
// is an allow-list on purpose: a service or streaming RPC added later is protected until
// someone decides otherwise here.
var publicProcedures = map[string]bool{
	adminv1connect.AuthServiceGetLoginInfoProcedure:  true,
	adminv1connect.AuthServiceBeginSetupProcedure:    true,
	adminv1connect.AuthServiceFinishSetupProcedure:   true,
	adminv1connect.AuthServiceBeginLoginProcedure:    true,
	adminv1connect.AuthServiceFinishLoginProcedure:   true,
	adminv1connect.AuthServicePasswordLoginProcedure: true,
	adminv1connect.AuthServiceLogoutProcedure:        true, // tolerates a missing/expired session
}

type (
	adminKey    struct{}
	sessionKey  struct{}
	clientIPKey struct{}
	// mirrorNodeKey holds the id of the mirror node that passed the request on.
	mirrorNodeKey struct{}
)

// ClientIPFrom returns the client address RequireSession resolved for the request (the
// TCP peer, or what a trusted proxy reported): the one to put in audit rows. Invalid
// outside RequireSession.
func ClientIPFrom(ctx context.Context) netip.Addr {
	a, _ := ctx.Value(clientIPKey{}).(netip.Addr)
	return a
}

// ClientIP is the client address for a request under the trusted-proxy rules.
func (s *Service) ClientIP(r *http.Request) netip.Addr {
	if len(s.trust.prefixes) == 0 && len(r.Header.Values("X-Forwarded-For")) > 0 {
		if peer := parseNode(r.RemoteAddr); peer.IsValid() && (peer.IsPrivate() || peer.IsLoopback()) {
			if untrustedForwardedWarning.CompareAndSwap(false, true) {
				s.log.Warn("ignoring X-Forwarded-For from a private peer because no trusted proxy is configured", "code", "untrusted_forwarded_header_ignored")
			}
		}
	}
	return s.trust.ClientIP(r.RemoteAddr, r.Header)
}

// WithClientIP returns r with its ClientIP in the context, for ClientIPFrom. RequireSession
// does this for the admin API; the public listener does it for everything it dispatches
// (subscription mounts, the agent endpoint).
func (s *Service) WithClientIP(r *http.Request) *http.Request {
	return r.WithContext(s.ContextWithClientIP(r.Context(), r))
}

// PeerIP is the address of the TCP peer of r, with no proxy trusted: the client address of a server that has no auth
// service. (The edge sets RemoteAddr from CF-Connecting-IP.)
func PeerIP(r *http.Request) netip.Addr { return ProxyTrust{}.ClientIP(r.RemoteAddr, r.Header) }

// ContextWithPeerIP returns ctx carrying PeerIP(r) for ClientIPFrom.
func ContextWithPeerIP(ctx context.Context, r *http.Request) context.Context {
	return context.WithValue(ctx, clientIPKey{}, PeerIP(r))
}

// ContextWithMirrorClient returns ctx of a request that the mirror node passed on: ip is the address of its client, as the
// node tells it, and replaces the node's own for ClientIPFrom. Only a request with the node's pass may get it (ADR 0020).
func ContextWithMirrorClient(ctx context.Context, node string, ip netip.Addr) context.Context {
	return context.WithValue(context.WithValue(ctx, clientIPKey{}, ip), mirrorNodeKey{}, node)
}

// BehindMirror says whether a mirror node passed the request of ctx on.
func BehindMirror(ctx context.Context) bool { return ctx.Value(mirrorNodeKey{}) != nil }

// ClientKey is SourceKey(ip) as the limiter key of the request of ctx. Behind a mirror node it names the node too, so that
// what a mirror says about its clients can only lock out the people behind that mirror.
func ClientKey(ctx context.Context, ip netip.Addr) string {
	if node, ok := ctx.Value(mirrorNodeKey{}).(string); ok {
		return "m:" + node + ":" + SourceKey(ip)
	}
	return SourceKey(ip)
}

// ContextWithClientIP returns ctx carrying r's client address for ClientIPFrom.
func (s *Service) ContextWithClientIP(ctx context.Context, r *http.Request) context.Context {
	return context.WithValue(ctx, clientIPKey{}, s.ClientIP(r))
}

// WithAdmin returns ctx carrying a as RequireSession would put it, for tests of modules that read AdminFrom. A request
// cannot reach it: only the middleware sets the admin of a real call.
func WithAdmin(ctx context.Context, a store.Admin) context.Context {
	return context.WithValue(ctx, adminKey{}, a)
}

// AdminFrom returns the signed-in admin placed in ctx by RequireSession.
func AdminFrom(ctx context.Context) (store.Admin, bool) {
	a, ok := ctx.Value(adminKey{}).(store.Admin)
	return a, ok
}

// ActorID returns the stable identifier to store in an audit row.
func ActorID(ctx context.Context) string {
	a, ok := AdminFrom(ctx)
	if !ok {
		return "anonymous"
	}
	return a.ID
}

// ActorLabel names the caller of an admin RPC for an event the admin reads ("who pressed it"): the admin's display
// name, else the id (an API token is "token:<id>"), "" when the call has no admin.
func ActorLabel(ctx context.Context) string {
	a, ok := AdminFrom(ctx)
	if !ok {
		return ""
	}
	if a.DisplayName != "" {
		return a.DisplayName
	}
	return a.ID
}

// RequireSession wraps the admin API handler. It sees request paths with the "/api"
// prefix already stripped ("/mistgate.admin.v1.XService/Method"). Every request whose
// path is not exactly a public procedure needs a valid session cookie, whatever the
// service, the RPC kind (unary or streaming) or whether the path even exists; the
// signed-in admin is put into the request context for AdminFrom. A request with an
// "Authorization: Bearer" header is an API token call instead (bearer.go): the token is
// checked, the procedure must be on the token allow-list and within the profile's role,
// and AdminFrom then returns a synthetic admin "token:<id>" (PrincipalFrom says so).
func (s *Service) RequireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = s.WithClientIP(r)
		if assistant, ok := assistantIdentityFrom(r.Context()); ok {
			s.serveAssistant(w, r, next, assistant)
			return
		}
		if publicProcedures[r.URL.Path] {
			next.ServeHTTP(w, r)
			return
		}
		if hasBearer(r.Header) { // an API token: the token path only, a bad token never falls back to a cookie
			s.serveToken(w, r, next)
			return
		}
		sess, admin, err := s.resolveSession(r.Context(), s.sessionToken(r.Header))
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, unauthenticatedBody)
			return
		}
		// The role policy: one level per procedure (policy.go), enforced here for every service.
		if !roleAllows(admin.Role, levelOf(r.URL.Path)) {
			writeJSONError(w, http.StatusForbidden, forbiddenBody)
			return
		}
		reqid.MarkAuthed(r.Context())
		ctx := context.WithValue(r.Context(), adminKey{}, admin)
		ctx = context.WithValue(ctx, sessionKey{}, sess)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func writeJSONError(w http.ResponseWriter, status int, body string) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	w.Write([]byte(body))
}

// The Connect-protocol errors for an unauthenticated call and for one the admin's role does not allow.
const (
	unauthenticatedBody = `{"code":"unauthenticated","message":"not signed in"}`
	forbiddenBody       = `{"code":"permission_denied","message":"your role cannot do this"}`
)
