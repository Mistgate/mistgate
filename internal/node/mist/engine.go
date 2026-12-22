package mist

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mistgate/mist/pipe"
	"github.com/mistgate/mist/session"
	"golang.org/x/crypto/acme"

	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/ratelimit"
	"github.com/mistgate/mistgate/internal/node/sitehttp"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/statehash"
)

var Factory engine.Factory = New

type connKey struct{} // the connection a request came on

type eng struct {
	env      engine.Env
	bindHost string // empty on the node; loopback in tests
	mu       sync.Mutex
	done     chan struct{}
	inbounds map[string]*inbound
	deltas   sync.Map // trafficKey -> delta, including late traffic after removal
	pending  pendingDials
}

func New(env engine.Env) (engine.Engine, error) {
	if env.Now == nil {
		env.Now = time.Now
	}
	if env.UserLimits == nil {
		env.UserLimits = ratelimit.NewRegistry()
	}
	return &eng{env: env, inbounds: make(map[string]*inbound), pending: pendingDials{people: make(map[string]int)}}, nil
}

func (*eng) Protocol() string { return Protocol }
func (*eng) Version() string  { return "Mist v1 (experimental)" }
func (*eng) Capabilities() engine.Capabilities {
	return engine.Capabilities{RateLimitPerCred: true, RateLimitPerUser: true, HardExpiry: true}
}

type inbound struct {
	e          *eng
	spec       plugin.InboundSpec
	hash       string
	since      time.Time
	restarts   uint32
	cert       engine.Cert
	claimed    bool
	out        engine.Egress
	ln         net.Listener
	http       *http.Server
	sessions   *session.Server
	done       chan struct{}
	idx        atomic.Pointer[index]
	generation uint64
	firstSeen  map[string]time.Time
}

var dnsLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func domain(name string) bool {
	if len(name) > 253 || net.ParseIP(name) != nil {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func validate(s plugin.InboundSpec) error {
	if s.ID == "" || s.Protocol != Protocol || !s.Tunnel.IsZero() || !bytes.Equal(s.Settings, []byte("{}")) {
		return errors.New("mist: invalid inbound settings")
	}
	if s.Listen.Network != "tcp" || s.Listen.Port == 0 || s.Listen.HopFrom != 0 || s.Listen.HopTo != 0 {
		return errors.New("mist: dedicated TCP port required")
	}
	if s.TLS.Mode != plugin.TLSAcmeDomain || !domain(s.TLS.ServerName) {
		return errors.New("mist: ACME domain required")
	}
	if s.Egress != "direct" {
		return errors.New("mist: only the node's direct egress is supported")
	}
	return nil
}

func (e *eng) Apply(ctx context.Context, s plugin.InboundSpec, creds []plugin.UserCred) (engine.ApplyReport, error) {
	if err := validate(s); err != nil {
		return engine.ApplyReport{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.done != nil {
		return engine.ApplyReport{}, net.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return engine.ApplyReport{}, err
	}
	hash := statehash.Spec(s)
	in := e.inbounds[s.ID]
	restart := in == nil || in.hash != hash || in.failed()
	report := engine.ApplyReport{SpecHash: hash}
	if restart {
		var count uint32
		if in != nil {
			count = in.restarts
			if in.spec.Enabled {
				report.Restarted = true
				count++
			}
			in.stop()
		}
		s.Settings = bytes.Clone(s.Settings)
		in = &inbound{e: e, spec: s, hash: hash, since: e.env.Now(), restarts: count}
		e.inbounds[s.ID] = in
	}
	report.Warnings = in.update(creds)
	report.CredCount = len(in.idx.Load().creds)
	if restart && s.Enabled {
		if err := in.start(ctx); err != nil {
			in.stop()
			return report, err
		}
	}
	report.Cert = in.certificate()
	return report, nil
}

func (in *inbound) certificate() engine.CertInfo {
	if in.claimed && in.cert.Info != nil {
		return in.cert.Info()
	}
	return engine.CertInfo{}
}

func (in *inbound) failed() bool {
	if !in.spec.Enabled {
		return false
	}
	if in.done == nil {
		return true
	}
	select {
	case <-in.done:
		return true
	default:
		return false
	}
}

// extraStreams is how many streams above 64 per session an inbound carries for all people together, from the agent's
// soft memory limit. They get a sixth of it, at 128 KiB each: about 800 on a node with 1 GiB, four full homes. An
// ordinary client never uses one. When they run out, a session opens no more than 64; open streams go on. The first 64
// streams of each session are not counted here: the number of sessions bounds them.
func extraStreams(memLimit int64) int {
	const all = 64 * (session.MaxStreamLimit - session.DefaultMaxStreams) // no more fit in 64 sessions
	return int(max(1, min(memLimit/6/(128<<10), all)))
}

func (in *inbound) start(ctx context.Context) error {
	env := in.e.env
	if env.Egress == nil || env.Certs == nil {
		return errors.New("mist: missing egress or certificate source")
	}
	var err error
	in.out, err = env.Egress(in.spec.Egress)
	if err != nil || in.out == nil {
		return errors.New("mist: egress unavailable")
	}
	in.cert, err = env.Certs.Acquire(ctx, in.spec.ID, in.spec.TLS)
	if err != nil {
		return errors.New("mist: certificate acquisition failed")
	}
	in.claimed = true
	if in.cert.GetCertificate == nil {
		return errors.New("mist: certificate source unavailable")
	}
	addr := net.JoinHostPort(in.e.bindHost, strconv.Itoa(int(in.spec.Listen.Port)))
	in.ln, err = (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return errors.New("mist: could not bind TCP listener")
	}
	in.sessions = session.NewServer(session.ServerConfig{
		Dial: in.dial, Traffic: in.traffic, Allow: in.allow,
		// Only a client that asks gets more than 64 streams: a router carries a whole home in one session. The rates of
		// new streams and control frames, which are per device, grow with this figure for every client.
		MaxStreams: session.MaxStreamLimit,
		// A device may have eight sessions. All devices of one person together leave half of the 64 sessions of the
		// inbound, and hold no more streams than four full sessions. Sixteen of their sessions, half of what the inbound
		// keeps, wait for a return when a home loses its line; the library's default of eight is meant for one device.
		Limits: session.Limits{
			Group: in.person, PerGroup: 32, DetachedPerGroup: 16, StreamsPerGroup: 4 * session.MaxStreamLimit,
			ExtraStreams: extraStreams(debug.SetMemoryLimit(-1)), // -1 only reads it
		},
	})
	protocols := new(http.Protocols)
	protocols.SetHTTP2(true)
	// Connections that have not logged in are bounded: the oldest one of the busiest address makes room. A logged-in one
	// is not counted; the sessions have limits of their own.
	limiter := sitehttp.NewTunnelLimiter()
	mux := func(ctx context.Context, principal string, stream io.ReadWriteCloser) {
		limiter.MarkAuthenticated(ctx.Value(connKey{}))
		in.sessions.Serve(ctx, principal, stream)
	}
	handler := pipe.Handler(in.authorize, mux)
	in.http = &http.Server{
		Protocols: protocols, HTTP2: &http.HTTP2Config{MaxConcurrentStreams: 32},
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{"h2", acme.ALPNProto}, GetCertificate: in.cert.GetCertificate},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.RequestURI != "/mist/v1" {
				http.NotFound(w, r)
				return
			}
			handler.ServeHTTP(w, r)
		}),
		// The handshake and the first request. A phone on a poor line needs the time: a lost packet comes again after 1, 2
		// and 4 s.
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			return context.WithValue(ctx, connKey{}, conn)
		},
		ConnState: func(conn net.Conn, state http.ConnState) {
			switch state {
			case http.StateNew:
				limiter.Add(conn, conn.RemoteAddr(), func() {
					if tc, ok := conn.(*tls.Conn); ok {
						conn = tc.NetConn() // no close_notify: its write could hold up the accept loop
					}
					_ = conn.Close()
				})
			case http.StateClosed, http.StateHijacked:
				limiter.Remove(conn)
			}
		},
		ErrorLog: log.New(io.Discard, "", 0),
	}
	in.done = make(chan struct{})
	go func() {
		defer close(in.done)
		_ = in.http.ServeTLS(in.ln, "", "")
		_ = in.http.Close()
		_ = in.sessions.Close()
	}()
	go in.enforceExpiry()
	return nil
}

func (in *inbound) stop() {
	if in.http != nil {
		_ = in.http.Close()
		_ = in.ln.Close()
		<-in.done
	}
	if in.claimed {
		in.e.env.Certs.Release(in.spec.ID)
		in.claimed = false
	}
	in.e.env.UserLimits.Sync(in.spec.ID, nil)
}

func (e *eng) Remove(_ context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if in := e.inbounds[id]; in != nil {
		in.stop()
		delete(e.inbounds, id)
	}
	return nil
}

func (e *eng) Close(ctx context.Context) error {
	e.mu.Lock()
	if e.done == nil {
		e.done = make(chan struct{})
		retired := e.inbounds
		e.inbounds = nil
		go func() {
			defer close(e.done)
			for _, in := range retired {
				in.stop()
			}
		}()
	}
	done := e.done
	e.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *eng) Observed() []statehash.Inbound {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []statehash.Inbound
	for _, id := range slices.Sorted(maps.Keys(e.inbounds)) {
		in := e.inbounds[id]
		s := in.spec
		s.Settings = bytes.Clone(s.Settings)
		creds := slices.Clone(in.idx.Load().creds)
		for i := range creds {
			creds[i].Data = bytes.Clone(creds[i].Data)
		}
		out = append(out, statehash.Inbound{Spec: s, Creds: creds})
	}
	return out
}

func (e *eng) Health() []plugin.EngineHealth {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []plugin.EngineHealth
	for _, id := range slices.Sorted(maps.Keys(e.inbounds)) {
		in := e.inbounds[id]
		cert := in.certificate()
		h := plugin.EngineHealth{InboundID: id, State: plugin.RunRunning, Restarts: in.restarts, Since: in.since, CertPinSHA256: cert.PinSHA256, CertNotAfter: cert.NotAfter}
		if !in.spec.Enabled {
			h.State, h.Detail = plugin.RunStopped, "disabled"
		} else if in.failed() {
			h.State, h.Detail = plugin.RunFailed, "mist_listener_failed"
		}
		out = append(out, h)
	}
	return out
}
