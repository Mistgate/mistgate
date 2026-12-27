package dnstunnel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	mgdns "masterdnsvpn-go"

	"github.com/mistgate/mistgate/internal/dnsdefaults"
	"github.com/mistgate/mistgate/internal/node/egress"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/ratelimit"
	"github.com/mistgate/mistgate/internal/plugin"
)

type inbound struct {
	e        *eng
	spec     plugin.InboundSpec
	specHash string
	cfg      settings
	creds    []plugin.UserCred // guarded by e.mu
	idx      atomic.Pointer[index]

	out    engine.Egress
	srv    *mgdns.Server
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	socks  *sockets

	resolveWarned atomic.Int64 // unix time of the last warning that a resolver did not answer

	mu       sync.Mutex
	state    plugin.RunState
	detail   string
	since    time.Time
	restarts uint32
}

func (in *inbound) setState(state plugin.RunState, detail string) {
	in.mu.Lock()
	in.state, in.detail, in.since = state, detail, time.Now()
	in.mu.Unlock()
}

func (in *inbound) settled() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.state == plugin.RunRunning || (in.state == plugin.RunStopped && !in.spec.Enabled)
}

// swap makes next the credentials of the running inbound. The index goes first, so a session the fork opens under a new
// device finds its state; the fork then closes the sessions of the devices that left or changed their key and leaves the
// others alone.
func (in *inbound) swap(next *index) {
	in.idx.Store(next)
	if in.srv != nil {
		in.srv.SetCredentialIndex(next.fork)
	}
}

// start brings the inbound up: the fork's server and the sockets. An error leaves nothing running (the caller stops the
// inbound).
func (in *inbound) start(ctx context.Context) error {
	e := in.e
	out, err := e.out(in.spec.Egress)
	if err != nil {
		e.log.Error("dnstunnel inbound failed to start", "code", codeStartFailed, "inbound", in.spec.ID, "err", err)
		return err
	}
	if out == nil {
		e.log.Error("dnstunnel inbound failed to start", "code", codeStartFailed, "inbound", in.spec.ID, "err", "egress is unavailable")
		return errors.New("egress is unavailable")
	}
	in.out = out
	private, err := e.key.load()
	if err != nil {
		e.log.Error("the node key of the DNS tunnel is not usable", "code", codeKeyFailed, "err", err)
		return fmt.Errorf("node key: %w", err)
	}
	srv, err := mgdns.NewServer(mgdns.ServerConfig{
		Domains:     []string{in.cfg.zone},
		NSName:      in.cfg.nsName,
		NSAddress:   in.cfg.nsAddr,
		CheckKey:    in.cfg.checkKey,
		PrivateKey:  private,
		MaxSessions: in.cfg.maxSessions,
		Dial:        in.dial,
		ResolveDNS:  in.resolve,
	})
	if err != nil {
		e.log.Error("dnstunnel inbound failed to start", "code", codeStartFailed, "inbound", in.spec.ID, "err", err)
		return err
	}
	srv.SetCredentialIndex(in.idx.Load().fork)
	// The background context is the inbound's own: it ends in stop, not with the Apply call that started it.
	in.ctx, in.cancel = context.WithCancel(context.Background())
	in.srv = srv
	srv.Start(in.ctx)
	in.socks = newSockets(in)
	if err := in.socks.open(); err != nil {
		return err
	}
	in.setState(plugin.RunRunning, in.socks.detail())
	in.wg.Add(1)
	go in.socks.rescanLoop()
	return nil
}

// stop ends everything of the inbound and waits for it. The credential states stay with the index: their tail is collected.
func (in *inbound) stop() {
	if in.cancel != nil {
		in.cancel()
	}
	if in.socks != nil {
		in.socks.closeAll()
	}
	if in.srv != nil {
		// Every session first: its streams close their connections to the internet, so the counters are final below.
		for _, cs := range in.idx.Load().byID {
			in.srv.CloseCredential(cs.kid)
		}
	}
	in.wg.Wait()
	in.setState(plugin.RunStopped, "")
}

// ---- the hooks of the fork ----

var (
	errNoCredential = errors.New("the credential is not valid")
	errNotTCP       = errors.New("only tcp connections are tunneled")
)

// credential is the state of the device the fork names by kid, or an error when it was removed or has expired. It comes
// held (credState.held): the caller releases it once nothing more can be counted for it.
func (in *inbound) credential(kid string) (*credState, error) {
	cs := in.idx.Load().byKID[kid]
	if cs == nil {
		return nil, errNoCredential
	}
	cs.held.Add(1) // before the check: a credential removed after it is retired with the hold already there
	if cs.removed.Load() || cs.expired(in.e.now()) {
		cs.held.Add(-1)
		return nil, errNoCredential
	}
	return cs, nil
}

// dial connects a stream of a session through the inbound's egress, which resolves the name with the node's resolvers and
// refuses private addresses, the node's own addresses and everything else that is not public (egress.ErrBlocked).
func (in *inbound) dial(_ context.Context, kid, network, address string) (net.Conn, error) {
	cs, err := in.credential(kid)
	if err != nil {
		return nil, err
	}
	if network != "tcp" {
		cs.held.Add(-1)
		return nil, errNotTCP
	}
	conn, err := engine.ForUser(in.out, cs.userID()).TCP(address)
	if err != nil {
		cs.held.Add(-1)
		return nil, err
	}
	return &meteredConn{Conn: conn, in: in, cs: cs}, nil
}

// meteredConn counts what a device moves and holds it to the device's and the person's limits. Up is what the device sends
// to the internet (the writes here), Down what it gets back (the reads).
type meteredConn struct {
	net.Conn
	in   *inbound
	cs   *credState
	once sync.Once
}

// Read and Write hold the credential themselves: Close may come while they still wait for a limit, and what they moved is
// counted after it.
func (c *meteredConn) Read(p []byte) (int, error) {
	c.cs.held.Add(1)
	defer c.cs.held.Add(-1)
	n, err := c.Conn.Read(p)
	if n > 0 {
		if c.cs.expired(c.in.e.now()) || !ratelimit.WaitDown(c.in.ctx, c.cs.limit.Load(), c.cs.person.Load(), uint64(n)) {
			_ = c.Close()
			return 0, errNoCredential
		}
		c.cs.down.Add(uint64(n))
	}
	return n, err
}

func (c *meteredConn) Write(p []byte) (int, error) {
	c.cs.held.Add(1)
	defer c.cs.held.Add(-1)
	if c.cs.expired(c.in.e.now()) || !ratelimit.WaitUp(c.in.ctx, c.cs.limit.Load(), c.cs.person.Load(), uint64(len(p))) {
		_ = c.Close()
		return 0, errNoCredential
	}
	n, err := c.Conn.Write(p)
	c.cs.up.Add(uint64(n))
	return n, err
}

func (c *meteredConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { c.cs.held.Add(-1) })
	return err
}

const dnsTimeout = 3 * time.Second

// resolve answers a DNS query that a session tunneled: from the node's own resolver while it is on, else, or when that fails,
// with the node's resolvers (Env.DNS) through the inbound's egress, so that a warp inbound resolves through warp too. The
// query and the answer count as the device's traffic.
func (in *inbound) resolve(ctx context.Context, kid string, query []byte) ([]byte, error) {
	cs, err := in.credential(kid)
	if err != nil {
		return nil, err
	}
	defer cs.held.Add(-1)
	if len(query) < 12 {
		return nil, errors.New("not a DNS query")
	}
	if !ratelimit.WaitUp(ctx, cs.limit.Load(), cs.person.Load(), uint64(len(query))) {
		return nil, ctx.Err()
	}
	give := func(answer []byte) ([]byte, error) {
		cs.up.Add(uint64(len(query)))
		if !ratelimit.WaitDown(ctx, cs.limit.Load(), cs.person.Load(), uint64(len(answer))) {
			return nil, ctx.Err()
		}
		cs.down.Add(uint64(len(answer)))
		return answer, nil
	}
	out := engine.ForUser(in.out, cs.userID())
	if on := in.e.env.NodeResolver; on != nil && on() {
		// SERVFAIL and REFUSED are its failures; every other answer is about the name. The tunnel gives a query 4 s in all.
		own, cancel := context.WithTimeout(ctx, 2*time.Second)
		answer, err := exchange(own, out, net.JoinHostPort(dnsdefaults.NodeResolver, "53"), query)
		cancel()
		if err == nil && answer[3]&0x0f != 2 && answer[3]&0x0f != 5 {
			return give(answer)
		}
	}
	servers := in.e.dnsServers()
	if len(servers) == 0 {
		out, servers = in.e.hostOut, in.e.hostServers()
	}
	var lastErr error = errors.New("the node has no resolvers")
	var notFound []byte
	for _, server := range servers {
		answer, err := exchange(ctx, out, server, query)
		if err != nil {
			lastErr = err
			continue
		}
		// Some networks redirect UDP/53 to a resolver that forges NXDOMAIN; TCP is not redirected, so an NXDOMAIN is
		// asked again over TCP and the TCP answer, whatever it says, is the one given.
		if len(answer) >= 4 && answer[3]&0x0f == 3 {
			confirmed, confirmErr := egress.ExchangeTCP(ctx, out, server, query)
			if confirmErr == nil && confirmed[3]&0x0f != 0 && confirmed[3]&0x0f != 3 { // SERVFAIL, REFUSED: ask the next server (Unpack checked the 12-byte header)
				confirmErr = errors.New("the resolver failed over TCP")
			}
			if confirmErr != nil {
				notFound = answer
				lastErr = confirmErr
				continue
			}
			answer = confirmed
		}
		return give(answer)
	}
	if notFound != nil {
		return give(notFound)
	}
	if now := in.e.now().Unix(); now-in.resolveWarned.Load() >= 60 && in.resolveWarned.Swap(now) != now { // once a minute, not once a query
		in.e.log.Warn("a tunneled DNS query was not answered", "code", codeResolveFail, "inbound", in.spec.ID)
	}
	return nil, lastErr
}
