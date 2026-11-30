// Package relayfwd carries a relay's port to an exit on another address family, which the kernel's DNAT cannot do: a rule
// cannot translate an IPv4 packet into an IPv6 one. The agent listens on the port itself instead, dials the exit for every
// connection (or keeps one session per client address for UDP) and passes the bytes on unchanged — the traffic is encrypted
// end to end, exactly as with the kernel forward.
//
// The package is the plain L4 half of the bridge in internal/node/bridge: no pairing, no authentication. The entry holds no keys
// and decrypts nothing; its own load counts the traffic twice, as it does for any relay. It takes traffic from the internet in a
// process that runs as root, so what one source, one port and the whole node may hold is bounded (Server's limits).
package relayfwd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"os"
	"runtime/debug"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"

	"github.com/mistgate/mistgate/internal/logscrub"
)

const (
	// DialTimeout bounds the connection to the exit's server; the exit is another data centre, not a local peer.
	DialTimeout = 10 * time.Second
	// pairIdle closes a TCP pair that moved no byte either way for this long, and with it one whose other half closed and then
	// went quiet. The engines behind a relay keep an idle tunnel for 300 s (VLESS idleTimeout, TrustTunnel streamIdle) and a
	// client's keepalive comes inside that, so twice as long never cuts a tunnel that is alive; a pair that hangs (a fallback
	// to a real site left open, a zero window) gives its place back within minutes instead of never.
	pairIdle = 10 * time.Minute

	// A UDP session is established once the exit answered and the client sent again after that: the request, reply, request
	// of a QUIC (Hysteria2) and an AmneziaWG handshake. This sets apart single datagrams and a blind stream nobody answers, not
	// a source the exit answers: a forged address that sends a junk QUIC Initial gets a version negotiation from the exit, and
	// any second datagram from that address establishes the session without ever seeing the reply. That is a known limit of
	// a forward that cannot read what it carries; Server.PerSource bounds what one address holds, and the table's size what forged
	// ones do. Until established a session lives idleUnestablished after its client's last datagram and never longer than
	// unestablishedCeiling; an established one lives idleEstablished without a datagram either way.
	// When the table is full, the oldest session that is not established gives its place to a new client; with none, the
	// established session that exchanged nothing for the longest gives way if that was more than establishedYield ago, else
	// the new client's datagram is dropped. The longest keepalive a client of this panel sends is 30 s (AmneziaWG: the panel
	// keeps persistent_keepalive within a NAT's 30 s, internal/panel/protocols/awg/validate.go; Hysteria2's QUIC client sends
	// every 10 s), so a session quiet for twice that has no live client behind it.
	idleUnestablished    = 30 * time.Second
	unestablishedCeiling = 2 * time.Minute
	idleEstablished      = 2 * time.Minute
	establishedYield     = time.Minute
	// yieldLooks is how many established sessions one new client looks at for one that may give way: the oldest ones are
	// looked at first, and the ones still in use go to the back, so a full table costs a datagram O(1), not a walk of it.
	yieldLooks = 8

	// The ceilings of descriptors. The agent runs with LimitNOFILE=65536 (cmd/mistgate-node/unit.go), and its own engines, the
	// bridge and the panel's session share that table: a full forwarder holds 2 descriptors per TCP pair and 1 per UDP session,
	// 8192*2 + 8192 = 24576 of them at most, which leaves more than half for the rest. Memory may set lower node ceilings
	// (ceilings). A person's app without mux opens tens of TCP connections and every device is one UDP session, so 4096 per port
	// keeps room for a few hundred people on one relay while two busy relays cannot take the node's whole budget.
	maxPairsPerNode    = 8192
	maxSessionsPerNode = 8192
	pairsPerPort       = 4096
	sessionsPerPort    = 4096
	// What one source (an IPv4 address, an IPv6 /64) may hold on one port, TCP pairs or UDP sessions: an eighth of the port's
	// smaller ceiling, at most maxPerSource and at least minPerSource. A mobile operator's NAT puts tens of people behind one
	// address and an app without mux opens tens of connections each, so 512 lets a busy NAT address through; below 64 one
	// person's app would not fit, so on a very small node (a port of fewer than 512) one address may take more than an eighth.
	maxPerSource = 512
	minPerSource = 64

	// What the forwarder may take of the agent's memory limit (GOMEMLIMIT): a quarter, half of it for TCP pairs and half for UDP
	// sessions. The engines, the bridge and the Go heap need the rest, and past GOMEMLIMIT the unit's MemoryHigh and MemoryMax
	// stop the whole agent. A pair costs about 64 KiB at worst (two 16 KiB copy buffers, three goroutines, two sockets), a session
	// about 16 KiB (a 4 KiB reply buffer, a goroutine, a socket). Below minPairs and minSessions a relay is of little use, so a
	// small node keeps those.
	pairBytes    = 64 << 10
	sessionBytes = 16 << 10
	minPairs     = 512
	minSessions  = 512

	copyBuffer = 16 << 10
	// listenBuffer holds any UDP datagram (65507 bytes is the most IPv4 carries); one per socket. replyBuffer holds one
	// datagram from the exit: Hysteria2 (quic-go) sends at most 1452 bytes and AmneziaWG a tunnel packet of the path MTU (1500
	// on the internet), neither fragments. A datagram that does not fit is counted (Counters.TooLarge) and dropped whole.
	listenBuffer = 64 << 10
	replyBuffer  = 4 << 10

	// A failed Accept is tried again after a pause that doubles up to a second, as net/http does: a node out of descriptors
	// must not spin. A failed read of a UDP socket waits readRetry.
	acceptRetryMin = 5 * time.Millisecond
	acceptRetryMax = time.Second
	readRetry      = 50 * time.Millisecond
	// udpWriteTimeout bounds the write of one client datagram to the exit: a full send buffer loses the datagram, and a stop
	// does not wait on it.
	udpWriteTimeout = time.Second
	// unreachableWarnEvery is how often at most an exit that stops answering is logged per relay: one that answers every other
	// time would log on every connection.
	unreachableWarnEvery = time.Minute
	// sweepEvery is how often expired UDP sessions are closed.
	sweepEvery = 10 * time.Second
)

// Forward is one port carried in userspace: the exit is always a literal address of the other family.
type Forward struct {
	ID      string
	Network string // "tcp" | "udp"
	Port    uint16
	To      netip.AddrPort
	// Address is a listen address for tests; production listens on every local address of both families, so a client that
	// picks the entry's AAAA record reaches the port too.
	Address string
}

// Counters are the bytes of one relay since its forward was installed. Packets are datagrams for UDP and write calls for TCP:
// the segments of a TCP connection are the kernel's, not the forwarder's to count.
type Counters struct {
	Bytes       uint64 // people to the exit's server
	BytesBack   uint64 // the exit's server to people
	Packets     uint64
	PacketsBack uint64
	TooLarge    uint64 // datagrams dropped because they did not fit a buffer
	DialFailed  uint64 // dials of the exit that failed (TCP connections and UDP sessions)
}

// Server runs the forwards of one node. Sync and Close are called from the agent's worker goroutine; Counters may be read from
// the doctor.
type Server struct {
	// The ceilings (New sets them from the descriptor and memory budgets) and the idle time of a TCP pair; a test lowers them
	// before the first Sync.
	PairsPerNode, SessionsPerNode, PairsPerPort, SessionsPerPort, PerSource int
	PairIdle                                                                time.Duration

	pairs, sessions atomic.Int64 // in use on the node

	life sync.Mutex // one Sync or Close at a time: Close returns only when no forward a Sync started is left running

	mu       sync.Mutex
	forwards map[string]*forward
	closed   bool
	logged   map[string]string // relay id -> the failure last logged for it, so a failure that persists is logged once

	// Test seams: nil = the real dialers; now is the clock of the UDP sessions.
	dial    func(ctx context.Context, network, addr string) (net.Conn, error)
	dialUDP func(to netip.AddrPort) (*net.UDPConn, error)
	now     func() time.Time
	log     atomic.Pointer[slog.Logger]
}

// New returns a server with no forwards, its node ceilings fitted to the agent's memory limit.
func New() *Server { return newServer(debug.SetMemoryLimit(-1)) } // -1 only reads the limit

func newServer(memLimit int64) *Server {
	pairs, sessions := ceilings(memLimit)
	portPairs, portSessions := min(pairsPerPort, pairs), min(sessionsPerPort, sessions)
	return &Server{forwards: map[string]*forward{}, logged: map[string]string{}, now: time.Now,
		PairsPerNode: pairs, SessionsPerNode: sessions, PairsPerPort: portPairs, SessionsPerPort: portSessions,
		PerSource: max(minPerSource, min(maxPerSource, min(portPairs, portSessions)/8)), PairIdle: pairIdle}
}

// ceilings are the node's TCP pairs and UDP sessions for an agent with this memory limit (0 or MaxInt64: none set).
func ceilings(limit int64) (pairs, sessions int) {
	if limit <= 0 || limit == math.MaxInt64 {
		return maxPairsPerNode, maxSessionsPerNode
	}
	share := limit / 4 / 2
	return int(min(maxPairsPerNode, max(minPairs, share/pairBytes))), int(min(maxSessionsPerNode, max(minSessions, share/sessionBytes)))
}

// SetLogger sets the logger of the forwards (nil is quiet) and says the ceilings once. Call it before Sync.
func (s *Server) SetLogger(log *slog.Logger) {
	s.log.Store(log)
	if log != nil {
		log.Info("relay forwarder ceilings", "code", "relay_forward_ceilings", "pairs_per_node", s.PairsPerNode, "sessions_per_node",
			s.SessionsPerNode, "pairs_per_port", s.PairsPerPort, "sessions_per_port", s.SessionsPerPort, "per_source", s.PerSource)
	}
}

// Sync makes the running forwards exactly the wanted list: a forward that is gone or changed (its target, its network, its
// port) is stopped and started again, one that did not change keeps its connections. Per-id errors are returned for the
// forwards that could not be started; the others run.
func (s *Server) Sync(want []Forward) map[string]error {
	s.life.Lock()
	defer s.life.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		errs := make(map[string]error, len(want))
		for _, f := range want {
			errs[f.ID] = errors.New("closed")
		}
		return errs
	}
	desired := make(map[string]Forward, len(want))
	errs := map[string]error{}
	for _, f := range want {
		if f.ID == "" {
			continue
		}
		if f.Network != "tcp" && f.Network != "udp" {
			errs[f.ID] = errors.New("bad_network")
			continue
		}
		if f.Port == 0 || !f.To.IsValid() {
			errs[f.ID] = errors.New("bad_target")
			continue
		}
		if _, dup := desired[f.ID]; dup {
			errs[f.ID] = errors.New("duplicate")
			continue
		}
		desired[f.ID] = f
	}
	for id := range s.logged {
		if _, ok := desired[id]; !ok {
			delete(s.logged, id)
		}
	}
	var stopped []*forward
	for id, old := range s.forwards {
		next, ok := desired[id]
		if ok && next == old.cfg {
			delete(desired, id)
			continue
		}
		delete(s.forwards, id)
		stopped = append(stopped, old)
	}
	s.mu.Unlock()
	for _, old := range stopped {
		old.stop()
	}
	for id, f := range desired {
		fw := newForward(f, s)
		if err := fw.start(); err != nil {
			errs[id] = err
			continue
		}
		s.mu.Lock()
		s.forwards[id] = fw
		delete(s.logged, id)
		s.mu.Unlock()
	}
	return errs
}

// Counters is a snapshot of every running forward, by relay id.
func (s *Server) Counters() map[string]Counters {
	s.mu.Lock()
	list := make([]*forward, 0, len(s.forwards))
	for _, f := range s.forwards {
		list = append(list, f)
	}
	s.mu.Unlock()
	out := make(map[string]Counters, len(list))
	for _, f := range list {
		out[f.cfg.ID] = f.counters()
	}
	return out
}

// Close stops every forward, closes its connections and sessions and refuses new ones; it returns when their goroutines are gone.
func (s *Server) Close() {
	s.life.Lock()
	defer s.life.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	list := make([]*forward, 0, len(s.forwards))
	for _, f := range s.forwards {
		list = append(list, f)
	}
	s.forwards = map[string]*forward{}
	s.mu.Unlock()
	for _, f := range list {
		f.stop()
	}
}

// note logs a failure of a relay when it differs from the last one logged for it, without the addresses it names: a port that
// stays taken would otherwise be logged on every Sync, and the journal never names a node's or a person's address. A dial that
// the forward's own stop cancelled is no failure.
func (s *Server) note(id, network string, port uint16, err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	msg := logscrub.Addrs(err.Error())
	s.mu.Lock()
	changed := s.logged[id] != msg
	s.logged[id] = msg
	s.mu.Unlock()
	if log := s.log.Load(); changed && log != nil {
		log.Warn("relay forward in userspace failed", "code", "relay_forward_failed", "relay", id, "network", network, "port", port, "err", msg)
	}
}

// take counts one more in n when that stays within limit.
func take(n *atomic.Int64, limit int) bool {
	if n.Add(1) > int64(limit) {
		n.Add(-1)
		return false
	}
	return true
}

// sourceOf is what one client counts as for Server.PerSource: its IPv4 address, or its IPv6 /64 (one subscriber's prefix).
func sourceOf(a netip.Addr) netip.Prefix {
	a = a.Unmap()
	if a.Is4() {
		return netip.PrefixFrom(a, 32)
	}
	p, _ := a.WithZone("").Prefix(64)
	return p
}

// forward is one running port.
type forward struct {
	cfg    Forward
	srv    *Server
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	tcp net.Listener
	udp []*udpListener

	mu       sync.Mutex
	stopped  bool
	conns    map[net.Conn]struct{} // both sides of every TCP pair, closed by stop
	pairs    int
	sources  map[netip.Prefix]int // TCP pairs or UDP sessions per source (a forward has one network)
	sessions map[sessionKey]*udpSession
	pending  int // UDP sessions being dialed, counted against the port
	// fresh holds the sessions not established yet and settled the established ones, each in the order it got there; an entry
	// that left the table or moved on is skipped when met and dropped by the sweep. They pick the session that gives way to a new
	// client in O(1) (reserveLocked).
	fresh, settled sessionQueue

	bytesUp, bytesDown     atomic.Uint64
	packetsUp, packetsDown atomic.Uint64
	tooLarge, dialFailed   atomic.Uint64
	unreachable            atomic.Bool  // the last dial of the exit failed
	warnedAt               atomic.Int64 // unix nano of the last warning that the exit does not answer
}

func newForward(cfg Forward, s *Server) *forward {
	ctx, cancel := context.WithCancel(context.Background())
	return &forward{cfg: cfg, srv: s, ctx: ctx, cancel: cancel, conns: map[net.Conn]struct{}{}, sources: map[netip.Prefix]int{},
		sessions: map[sessionKey]*udpSession{}}
}

func (f *forward) note(err error) { f.srv.note(f.cfg.ID, f.cfg.Network, f.cfg.Port, err) }

func (f *forward) start() error {
	if f.cfg.Network == "udp" {
		return f.startUDP()
	}
	addr := f.cfg.Address
	if addr == "" {
		addr = net.JoinHostPort("", strconv.Itoa(int(f.cfg.Port)))
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		f.note(err)
		return errors.New("listen_failed")
	}
	f.tcp = ln
	f.wg.Add(1)
	go f.acceptLoop(ln)
	return nil
}

// stop closes the port, every pair and every session, and waits for their goroutines.
func (f *forward) stop() {
	f.cancel()
	if f.tcp != nil {
		_ = f.tcp.Close()
	}
	for _, l := range f.udp {
		_ = l.conn.Close()
	}
	f.mu.Lock()
	f.stopped = true
	conns := make([]net.Conn, 0, len(f.conns))
	for c := range f.conns {
		conns = append(conns, c)
	}
	var closing []*udpSession
	for _, s := range f.sessions {
		if f.removeLocked(s) {
			closing = append(closing, s)
		}
	}
	f.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	closeSessions(closing)
	f.wg.Wait()
}

// pause waits d; false when the forward stops meanwhile.
func (f *forward) pause(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-f.ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// acceptLoop takes people's connections and pairs each with a connection to the exit.
func (f *forward) acceptLoop(ln net.Listener) {
	defer f.wg.Done()
	var delay time.Duration
	for {
		conn, err := ln.Accept()
		if err != nil {
			if f.ctx.Err() != nil {
				return
			}
			f.note(err)
			delay = min(max(2*delay, acceptRetryMin), acceptRetryMax)
			if !f.pause(delay) {
				return
			}
			continue
		}
		delay = 0
		src, ok := f.takePair(conn)
		if !ok {
			_ = conn.Close()
			continue
		}
		f.wg.Add(1)
		go f.serveConn(conn, src)
	}
}

// takePair holds a place for one more TCP pair of this source, on this port and on the node.
func (f *forward) takePair(client net.Conn) (netip.Prefix, bool) {
	var src netip.Prefix
	if a, ok := client.RemoteAddr().(*net.TCPAddr); ok {
		src = sourceOf(a.AddrPort().Addr())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped || f.pairs >= f.srv.PairsPerPort || f.sources[src] >= f.srv.PerSource || !take(&f.srv.pairs, f.srv.PairsPerNode) {
		return src, false
	}
	f.pairs++
	f.sources[src]++
	f.conns[client] = struct{}{}
	return src, true
}

// dropSourceLocked gives back one place of src; the caller holds f.mu.
func (f *forward) dropSourceLocked(src netip.Prefix) {
	if f.sources[src] <= 1 {
		delete(f.sources, src)
		return
	}
	f.sources[src]--
}

// hold adds the exit's side of a pair to the connections stop closes; false when the forward stopped meanwhile.
func (f *forward) hold(c net.Conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped {
		return false
	}
	f.conns[c] = struct{}{}
	return true
}

// serveConn opens the exit's server over its own family and passes the bytes on in both directions until both ended. A
// direction that ends cleanly half-closes the other side and the other direction goes on to its own end (a client that closed
// its writing still reads the whole answer); one that fails, or a pair idle for PairIdle, ends both.
func (f *forward) serveConn(client net.Conn, src netip.Prefix) {
	defer f.wg.Done()
	var up net.Conn
	defer func() {
		f.mu.Lock()
		delete(f.conns, client)
		if up != nil {
			delete(f.conns, up)
		}
		f.pairs--
		f.dropSourceLocked(src)
		f.mu.Unlock()
		f.srv.pairs.Add(-1)
		_ = client.Close()
		if up != nil {
			_ = up.Close()
		}
	}()
	dialCtx, cancel := context.WithTimeout(f.ctx, DialTimeout)
	c, err := f.dial(dialCtx, "tcp", f.cfg.To.String())
	cancel()
	f.dialed(err)
	if err != nil {
		return
	}
	if !f.hold(c) {
		_ = c.Close()
		return
	}
	up = c

	p := &pair{idle: f.srv.PairIdle}
	p.touch()
	errc := make(chan error, 2)
	go func() { errc <- p.pipe(up, client, &f.bytesUp, &f.packetsUp) }()
	go func() { errc <- p.pipe(client, up, &f.bytesDown, &f.packetsDown) }()
	if err := <-errc; err != nil {
		_ = client.Close() // ends the other direction's read
		_ = up.Close()
	}
	<-errc
}

// dialed records the outcome of one dial of the exit, for a TCP connection or a UDP session. A dial runs per connection, so
// its failures are counted (Counters.DialFailed) and logged once when the exit stops answering, not once per connection or per
// change of the error's text, and at most once per unreachableWarnEvery: an unreachable exit, or one that answers every other
// time, must not flood the journal. A dial that the forward's stop cancelled is no failure.
func (f *forward) dialed(err error) {
	switch {
	case err == nil:
		f.unreachable.Store(false)
	case errors.Is(err, context.Canceled):
	default:
		f.dialFailed.Add(1)
		if !f.unreachable.CompareAndSwap(false, true) {
			return
		}
		now, last := f.srv.now().UnixNano(), f.warnedAt.Load()
		if last != 0 && now-last < int64(unreachableWarnEvery) || !f.warnedAt.CompareAndSwap(last, now) {
			return
		}
		if log := f.srv.log.Load(); log != nil {
			log.Warn("relay forward in userspace cannot reach its exit", "code", "relay_forward_exit_unreachable", "relay", f.cfg.ID,
				"network", f.cfg.Network, "port", f.cfg.Port, "err", logscrub.Addrs(err.Error()))
		}
	}
}

// dial is the exit's dialer; a test replaces it.
func (f *forward) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if f.srv.dial != nil {
		return f.srv.dial(ctx, network, addr)
	}
	return (&net.Dialer{Timeout: DialTimeout, KeepAlive: 30 * time.Second}).DialContext(ctx, network, addr)
}

func (f *forward) counters() Counters {
	return Counters{Bytes: f.bytesUp.Load(), BytesBack: f.bytesDown.Load(), Packets: f.packetsUp.Load(), PacketsBack: f.packetsDown.Load(),
		TooLarge: f.tooLarge.Load(), DialFailed: f.dialFailed.Load()}
}

var copyBuffers = sync.Pool{New: func() any { b := make([]byte, copyBuffer); return &b }}

// pair is the activity of one TCP pair: the time of its last byte either way.
type pair struct {
	idle time.Duration
	last atomic.Int64 // unix nano
}

func (p *pair) touch()                    { p.last.Store(time.Now().UnixNano()) }
func (p *pair) deadline() time.Time       { return time.Unix(0, p.last.Load()).Add(p.idle) }
func (p *pair) idleAt(now time.Time) bool { return !now.Before(p.deadline()) }

// pipe copies src to dst and counts it as it flows (the row of a relay must move while people use it). A clean end of src
// half-closes dst and returns nil; a read that times out while the other direction is still moving goes on.
func (p *pair) pipe(dst, src net.Conn, bytes, packets *atomic.Uint64) error {
	bp := copyBuffers.Get().(*[]byte)
	defer copyBuffers.Put(bp)
	buf := *bp
	for {
		_ = src.SetReadDeadline(p.deadline())
		n, err := src.Read(buf)
		if n > 0 {
			p.touch()
			if werr := p.write(dst, buf[:n]); werr != nil {
				return werr
			}
			bytes.Add(uint64(n))
			packets.Add(1)
		}
		switch {
		case err == nil:
		case errors.Is(err, io.EOF):
			closeWrite(dst)
			return nil
		case errors.Is(err, os.ErrDeadlineExceeded) && !p.idleAt(time.Now()):
		default:
			return err
		}
	}
}

// write writes all of b to dst. Activity is a byte that moved either way: a write that waited a whole PairIdle is tried
// again while the other direction moved meanwhile (a receiver that does not read for a while as it sends is still a live
// peer), and ends the pair when nothing moved either way for that long (a receiver that stopped reading and has nothing to
// say). Every byte the write gets through counts as activity.
func (p *pair) write(dst net.Conn, b []byte) error {
	for len(b) > 0 {
		_ = dst.SetWriteDeadline(time.Now().Add(p.idle))
		n, err := dst.Write(b)
		if n > 0 {
			p.touch()
			b = b[n:]
		}
		switch {
		case err == nil:
		case errors.Is(err, os.ErrDeadlineExceeded) && !p.idleAt(time.Now()):
		default:
			return err
		}
	}
	return nil
}

// closeWrite ends one direction without cutting the other.
func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// udpListener is one UDP socket of the port. It learns the destination of every datagram it takes (IP_PKTINFO,
// IPV6_RECVPKTINFO) and answers from that address: an entry may hold several addresses of a family, and a client drops a reply
// that comes from another one than it sent to. A kernel forward does the same by its connection tracking.
type udpListener struct {
	conn    *net.UDPConn
	v6      bool
	pktinfo bool // the kernel reports destinations (Linux); without them the kernel picks the source of a reply
}

func listenUDP(network, addr string) (*udpListener, error) {
	ua, err := net.ResolveUDPAddr(network, addr)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP(network, ua)
	if err != nil {
		return nil, err
	}
	l := &udpListener{conn: conn, v6: network == "udp6"}
	if l.v6 {
		l.pktinfo = ipv6.NewPacketConn(conn).SetControlMessage(ipv6.FlagDst, true) == nil
	} else {
		l.pktinfo = ipv4.NewPacketConn(conn).SetControlMessage(ipv4.FlagDst, true) == nil
	}
	return l, nil
}

// read takes one datagram: its size, whether it was cut, its sender and the local address it was sent to (invalid when the
// kernel does not say).
func (l *udpListener) read(b, oob []byte) (int, bool, netip.AddrPort, netip.Addr, error) {
	n, oobn, flags, from, err := l.conn.ReadMsgUDPAddrPort(b, oob)
	if err != nil {
		return 0, false, from, netip.Addr{}, err
	}
	var dst net.IP
	if l.v6 {
		var cm ipv6.ControlMessage
		if cm.Parse(oob[:oobn]) == nil {
			dst = cm.Dst
		}
	} else {
		var cm ipv4.ControlMessage
		if cm.Parse(oob[:oobn]) == nil {
			dst = cm.Dst
		}
	}
	local, _ := netip.AddrFromSlice(dst)
	return n, flags&msgTrunc != 0, from, local.Unmap(), nil
}

// write sends one datagram to a client from the local address it reached (any address when it is not known).
func (l *udpListener) write(b []byte, to netip.AddrPort, local netip.Addr) error {
	var oob []byte
	if l.pktinfo && local.IsValid() {
		if l.v6 {
			oob = (&ipv6.ControlMessage{Src: local.AsSlice()}).Marshal()
		} else {
			oob = (&ipv4.ControlMessage{Src: local.AsSlice()}).Marshal()
		}
	}
	_, _, err := l.conn.WriteMsgUDPAddrPort(b, oob, to)
	return err
}

// oobSize is the room for the control message of a received datagram.
func (l *udpListener) oobSize() int {
	if l.v6 {
		return len(ipv6.NewControlMessage(ipv6.FlagDst))
	}
	return len(ipv4.NewControlMessage(ipv4.FlagDst))
}

// fatal says a UDP read or write failed because its socket is gone. Anything else (ENOBUFS, EAGAIN, an ICMP error such as
// ECONNREFUSED that a connected socket reports on its next call) is about one datagram: the session goes on, or the exit would
// see the client come back from a new port, which a QUIC server may not follow.
func fatal(err error) bool { return errors.Is(err, net.ErrClosed) }

// sessionKey is a client as the forward sees it: its address and the entry's address it sent to. A client that reaches two
// addresses of the entry is two sessions, each answered from its own address.
type sessionKey struct {
	client netip.AddrPort
	local  netip.Addr
}

// udpSession is one client talking to the exit through the forward.
type udpSession struct {
	key         sessionKey
	conn        *net.UDPConn // connected to the exit
	in          *udpListener // the socket the client's datagrams came in by, which answers them
	made        int64        // unix nano
	clientLast  atomic.Int64 // unix nano of the client's last datagram; written under forward.mu
	exitLast    atomic.Int64 // unix nano of the exit's last datagram
	answered    atomic.Bool  // the exit has sent something back
	established atomic.Bool  // and the client sent again after that
	// pins counts the client datagrams being written to conn right now, removed says the session left the table; both under
	// forward.mu. A session that leaves the table while pinned (pushed out for a new client, swept, stopped) keeps its socket
	// until the last write is done: the datagram it carries is never lost to a close in between.
	pins    int
	removed bool
}

// closeSessions closes the sockets of sessions that left the table; it runs without forward.mu, which guards only the table.
func closeSessions(ss []*udpSession) {
	for _, s := range ss {
		_ = s.conn.Close()
	}
}

// clientSeenLocked records a datagram of the client of s; the caller holds f.mu, which the sweep holds too, so a session that
// was just used is never taken for an expired one.
func (f *forward) clientSeenLocked(s *udpSession, now int64) {
	s.clientLast.Store(now)
	if s.answered.Load() && !s.established.Load() {
		s.established.Store(true)
		f.settled.push(s)
	}
}

// sessionQueue is a queue of sessions in the order they were put in. The forward's mutex guards it.
type sessionQueue struct {
	items []*udpSession
	head  int
}

func (q *sessionQueue) push(s *udpSession) { q.items = append(q.items, s) }

func (q *sessionQueue) pop() *udpSession {
	if q.head == len(q.items) {
		return nil
	}
	s := q.items[q.head]
	q.items[q.head] = nil
	q.head++
	if q.head == len(q.items) {
		q.items, q.head = q.items[:0], 0
	}
	return s
}

// filter keeps the entries keep says yes to, in their order.
func (q *sessionQueue) filter(keep func(*udpSession) bool) {
	out := q.items[:0]
	for _, s := range q.items[q.head:] {
		if keep(s) {
			out = append(out, s)
		}
	}
	clear(q.items[len(out):])
	q.items, q.head = out, 0
}

// expired says the session's time is up by now (see idleUnestablished).
func (s *udpSession) expired(now int64) bool {
	if s.established.Load() {
		return now-max(s.clientLast.Load(), s.exitLast.Load()) > int64(idleEstablished)
	}
	return now-s.clientLast.Load() > int64(idleUnestablished) || now-s.made > int64(unestablishedCeiling)
}

func (f *forward) startUDP() error {
	var nets [][2]string
	switch {
	case f.cfg.Address != "":
		network := "udp6"
		if host, _, err := net.SplitHostPort(f.cfg.Address); err == nil {
			if a, err := netip.ParseAddr(host); err == nil && a.Is4() {
				network = "udp4"
			}
		}
		nets = [][2]string{{network, f.cfg.Address}}
	default:
		port := strconv.Itoa(int(f.cfg.Port))
		nets = [][2]string{{"udp4", net.JoinHostPort("0.0.0.0", port)}, {"udp6", net.JoinHostPort("::", port)}}
	}
	for i, n := range nets {
		l, err := listenUDP(n[0], n[1])
		if err != nil {
			f.note(err)
			if i == 0 {
				return errors.New("listen_failed")
			}
			continue // a node without IPv6 serves the port over IPv4 alone
		}
		f.udp = append(f.udp, l)
	}
	f.wg.Add(1 + len(f.udp))
	for _, l := range f.udp {
		go f.udpLoop(l)
	}
	go f.sweepLoop()
	return nil
}

// udpLoop moves people's datagrams to their session's socket. The reply path is one goroutine per session.
func (f *forward) udpLoop(l *udpListener) {
	defer f.wg.Done()
	buf, oob := make([]byte, listenBuffer), make([]byte, l.oobSize())
	for {
		n, cut, client, local, err := l.read(buf, oob)
		if err != nil {
			if !f.pause(readRetry) {
				return
			}
			continue
		}
		if cut {
			f.tooLarge.Add(1)
			continue
		}
		s := f.sessionFor(l, sessionKey{client: client, local: local}, f.srv.now().UnixNano())
		if s == nil {
			continue
		}
		_ = s.conn.SetWriteDeadline(time.Now().Add(udpWriteTimeout)) // a full send buffer loses this datagram, not the session
		_, err = s.conn.Write(buf[:n])
		if err == nil {
			f.bytesUp.Add(uint64(n))
			f.packetsUp.Add(1)
		}
		f.unpin(s, fatal(err))
	}
}

// unpin ends the write of one client datagram to s (sessionFor pinned it); drop takes s out of the table (its socket failed).
// A session that left the table meanwhile is closed now, by its last writer.
func (f *forward) unpin(s *udpSession, drop bool) {
	f.mu.Lock()
	s.pins--
	if drop && f.sessions[s.key] == s {
		f.removeLocked(s)
	}
	closeNow := s.removed && s.pins == 0
	f.mu.Unlock()
	if closeNow {
		_ = s.conn.Close()
	}
}

// sessionFor is the session of a client's datagram, made on its first one, pinned for the write of that datagram (the caller
// unpins it); nil when there is no room (see reserveLocked) or the exit cannot be dialed: the datagram is dropped.
func (f *forward) sessionFor(l *udpListener, key sessionKey, now int64) *udpSession {
	src := sourceOf(key.client.Addr())
	f.mu.Lock()
	if s := f.sessions[key]; s != nil {
		f.clientSeenLocked(s, now)
		s.pins++
		f.mu.Unlock()
		return s
	}
	ok, pushedOut := f.reserveLocked(src, now)
	f.mu.Unlock()
	closeSessions(pushedOut)
	if !ok {
		return nil
	}
	dialUDP := f.srv.dialUDP
	if dialUDP == nil {
		dialUDP = func(to netip.AddrPort) (*net.UDPConn, error) {
			return net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(to))
		}
	}
	conn, err := dialUDP(f.cfg.To)
	f.dialed(err)
	release := func() { // the caller holds f.mu
		f.pending--
		f.dropSourceLocked(src)
		f.srv.sessions.Add(-1)
	}
	if err != nil {
		f.mu.Lock()
		release()
		f.mu.Unlock()
		return nil
	}
	f.mu.Lock()
	// A key has one listener, so no other loop makes its session meanwhile; should one be there all the same, this socket
	// gives way and the place it held goes back.
	if s := f.sessions[key]; f.stopped || s != nil {
		release()
		if s != nil {
			f.clientSeenLocked(s, now)
			s.pins++
		}
		f.mu.Unlock()
		_ = conn.Close()
		return s
	}
	f.pending--
	s := &udpSession{key: key, conn: conn, in: l, made: now, pins: 1}
	s.clientLast.Store(now)
	f.sessions[key] = s
	f.fresh.push(s)
	f.wg.Add(1)
	f.mu.Unlock()
	go f.replyLoop(s)
	return s
}

// reserveLocked holds a place for a new session of src: within its source's share, on the port and on the node. When the
// port or the node is full, a session of this port gives its place (yieldLocked; pushedOut: the caller closes it after f.mu)
// and the new one takes over both its places at once, so no other port can take the node's in between; with none to give
// way, nothing is touched and there is no room. The caller holds f.mu.
func (f *forward) reserveLocked(src netip.Prefix, now int64) (ok bool, pushedOut []*udpSession) {
	if f.stopped || f.sources[src] >= f.srv.PerSource {
		return false, nil
	}
	if len(f.sessions)+f.pending >= f.srv.SessionsPerPort || !take(&f.srv.sessions, f.srv.SessionsPerNode) {
		victim := f.yieldLocked(now)
		if victim == nil {
			return false, nil
		}
		if f.unlinkLocked(victim) {
			pushedOut = append(pushedOut, victim)
		}
	}
	f.pending++
	f.sources[src]++
	return true, pushedOut
}

// yieldLocked is the session that gives its place to a new client: the oldest that is not established, else an established
// one quiet for more than establishedYield (looking at no more than yieldLooks of them), else none. The caller holds f.mu.
func (f *forward) yieldLocked(now int64) *udpSession {
	for s := f.fresh.pop(); s != nil; s = f.fresh.pop() {
		if !s.removed && !s.established.Load() {
			return s
		}
	}
	for range yieldLooks {
		s := f.settled.pop()
		if s == nil {
			return nil
		}
		if s.removed {
			continue
		}
		if now-max(s.clientLast.Load(), s.exitLast.Load()) > int64(establishedYield) {
			return s
		}
		f.settled.push(s) // in use: it goes to the back
	}
	return nil
}

// replyLoop returns the exit's datagrams to the client of its session.
func (f *forward) replyLoop(s *udpSession) {
	defer f.wg.Done()
	buf := make([]byte, replyBuffer)
	var retries replyRetries
	for {
		n, _, flags, _, err := s.conn.ReadMsgUDPAddrPort(buf, nil)
		if err != nil {
			wait, again := retries.failed(err)
			if !again || !f.pause(wait) {
				f.dropSession(s)
				return
			}
			continue
		}
		retries = replyRetries{}
		if flags&msgTrunc != 0 {
			f.tooLarge.Add(1)
			continue
		}
		s.exitLast.Store(f.srv.now().UnixNano())
		s.answered.Store(true)
		if err := s.in.write(buf[:n], s.key.client, s.key.local); err != nil {
			if fatal(err) {
				f.dropSession(s)
				return
			}
			continue
		}
		f.bytesDown.Add(uint64(n))
		f.packetsDown.Add(1)
	}
}

// dropSession closes s and gives its place back, when s is still the session of its client: a session that expired or was
// closed by stop must not take a newer session of the same client with it.
func (f *forward) dropSession(s *udpSession) {
	f.mu.Lock()
	if f.sessions[s.key] == s {
		f.removeLocked(s)
	}
	s.removed = true
	closeNow := s.pins == 0 // else its writer closes it
	f.mu.Unlock()
	if closeNow {
		_ = s.conn.Close() // ends replyLoop; closing twice is harmless
	}
}

// removeLocked takes s out of the table and gives its place back; the caller holds f.mu, knows s is in the table, and closes
// its socket after f.mu when this says so (a pinned session is closed by its writer, unpin).
func (f *forward) removeLocked(s *udpSession) (closeNow bool) {
	f.srv.sessions.Add(-1)
	return f.unlinkLocked(s)
}

// unlinkLocked is removeLocked that keeps the session's place on the node for the caller (reserveLocked).
func (f *forward) unlinkLocked(s *udpSession) (closeNow bool) {
	delete(f.sessions, s.key)
	f.dropSourceLocked(sourceOf(s.key.client.Addr()))
	s.removed = true
	return s.pins == 0
}

// sweep closes the sessions whose time is up by now, and drops from the queues what left the table or moved on.
func (f *forward) sweep(now time.Time) {
	f.mu.Lock()
	var closing []*udpSession
	for _, s := range f.sessions {
		if s.expired(now.UnixNano()) && f.removeLocked(s) {
			closing = append(closing, s)
		}
	}
	f.fresh.filter(func(s *udpSession) bool { return !s.removed && !s.established.Load() })
	f.settled.filter(func(s *udpSession) bool { return !s.removed })
	f.mu.Unlock()
	closeSessions(closing)
}

// replyRetries is how a reply loop meets a failed read. A closed socket ends the session. Anything else (an ICMP error the
// socket reports for an earlier datagram, a lack of buffers) is about one datagram, so the loop reads on, after a pause that
// doubles from acceptRetryMin to acceptRetryMax: a read that fails on and on must not spin a core. After maxReplyFailures
// failures with no datagram between them the session ends too.
type replyRetries struct {
	fails int
	wait  time.Duration
}

const maxReplyFailures = 10

func (r *replyRetries) failed(err error) (time.Duration, bool) {
	r.fails++
	if fatal(err) || r.fails >= maxReplyFailures {
		return 0, false
	}
	r.wait = min(max(2*r.wait, acceptRetryMin), acceptRetryMax)
	return r.wait, true
}

func (f *forward) sweepLoop() {
	defer f.wg.Done()
	t := time.NewTicker(sweepEvery)
	defer t.Stop()
	for {
		select {
		case <-f.ctx.Done():
			return
		case <-t.C:
			f.sweep(f.srv.now())
		}
	}
}
