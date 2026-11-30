// Package relayfwd carries a relay's port to an exit on another address family, which the kernel's DNAT cannot do: a rule
// cannot translate an IPv4 packet into an IPv6 one. The agent listens on the port itself instead, dials the exit for every
// connection (or keeps one session per client address for UDP) and passes the bytes on unchanged — the traffic is encrypted
// end to end, exactly as with the kernel forward.
//
// The package is the plain L4 half of the bridge in internal/node/bridge: no pairing, no authentication. The entry holds no keys
// and decrypts nothing; its own load counts the traffic twice, as it does for any relay. It takes traffic from the internet in a
// process that runs as root, so what one port and the whole node may hold is bounded (Server's limits).
package relayfwd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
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
	// idleUnanswered is how long a UDP session lives when the exit never answered it, idleAnswered how long one that was
	// answered lives without a datagram either way. A source address that sends once and is never answered (a forged one, or a
	// scan) gives its place back soon; QUIC and AmneziaWG keepalives are well inside the longer limit, and a client that comes
	// back from a network change starts a session of its own.
	idleUnanswered = 30 * time.Second
	idleAnswered   = 2 * time.Minute

	// The ceilings of one node and of one port. The agent runs with LimitNOFILE=65536 (cmd/mistgate-node/unit.go), and its
	// own engines, the bridge and the panel's session share that table: a full forwarder may hold 2 descriptors per TCP pair
	// and 1 per UDP session, 8192*2 + 8192 = 24576 of them, which leaves more than half for the rest. A person's app without mux
	// opens tens of TCP connections, and every device is one UDP session, so 4096 per port keeps room for a few hundred people
	// on one relay while two busy relays cannot take the node's whole budget. Past a ceiling a new connection is closed at once
	// and a datagram from a new address is dropped; nothing that already runs is pushed out.
	pairsPerNode    = 8192
	sessionsPerNode = 8192
	pairsPerPort    = 4096
	sessionsPerPort = 4096

	// udpBuffer holds one datagram. Hysteria2 (quic-go) sends at most 1452 bytes and AmneziaWG a tunnel packet of the path MTU
	// (1500 on the internet, its junk packets are shorter), neither fragments; 4 KiB is well above both. A datagram that fills
	// the buffer is dropped rather than forwarded truncated.
	udpBuffer = 4 << 10
	// acceptRetry is how soon a failed Accept or read is tried again.
	acceptRetry = 50 * time.Millisecond
	// closeGrace is how long one direction of a TCP pair may go on after the other ended.
	closeGrace = 5 * time.Second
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
}

// Server runs the forwards of one node. Sync is called from the agent's worker goroutine; Counters may be read from the doctor.
type Server struct {
	// The ceilings (pairsPerNode and the others by default); a test lowers them before the first Sync.
	PairsPerNode, SessionsPerNode, PairsPerPort, SessionsPerPort int

	pairs, sessions atomic.Int64 // in use on the node

	mu       sync.Mutex
	forwards map[string]*forward
	closed   bool
	dial     func(ctx context.Context, network, addr string) (net.Conn, error) // nil = the real dialer, a test seam
	now      func() time.Time                                                  // the clock of the UDP sessions, a test seam
	log      atomic.Pointer[slog.Logger]
}

// New returns a server with no forwards.
func New() *Server {
	return &Server{forwards: map[string]*forward{}, now: time.Now,
		PairsPerNode: pairsPerNode, SessionsPerNode: sessionsPerNode, PairsPerPort: pairsPerPort, SessionsPerPort: sessionsPerPort}
}

// SetLogger sets the logger of the forwards; nil is quiet. Call it before Sync.
func (s *Server) SetLogger(log *slog.Logger) { s.log.Store(log) }

// Sync makes the running forwards exactly the wanted list: a forward that is gone or changed (its target, its network, its
// port) is stopped and started again, one that did not change keeps its connections. Per-id errors are returned for the
// forwards that could not be started; the others run.
func (s *Server) Sync(want []Forward) map[string]error {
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
		if s.closed {
			s.mu.Unlock()
			fw.stop()
			errs[id] = errors.New("closed")
			continue
		}
		s.forwards[id] = fw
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

// take counts one more in n when that stays within limit.
func take(n *atomic.Int64, limit int) bool {
	if n.Add(1) > int64(limit) {
		n.Add(-1)
		return false
	}
	return true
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
	sessions map[sessionKey]*udpSession
	lastErr  string

	bytesUp, bytesDown     atomic.Uint64
	packetsUp, packetsDown atomic.Uint64
}

func newForward(cfg Forward, s *Server) *forward {
	ctx, cancel := context.WithCancel(context.Background())
	return &forward{cfg: cfg, srv: s, ctx: ctx, cancel: cancel, conns: map[net.Conn]struct{}{}, sessions: map[sessionKey]*udpSession{}}
}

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
		f.noteErr(err)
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
	for c := range f.conns {
		_ = c.Close()
	}
	for _, s := range f.sessions {
		f.removeLocked(s)
	}
	f.mu.Unlock()
	f.wg.Wait()
}

// acceptLoop takes people's connections and pairs each with a connection to the exit.
func (f *forward) acceptLoop(ln net.Listener) {
	defer f.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if !f.pause() {
				return
			}
			continue
		}
		if !f.takePair(conn) {
			_ = conn.Close()
			continue
		}
		f.wg.Add(1)
		go f.serveConn(conn)
	}
}

// pause waits a moment after a failed Accept or read; false when the forward stops.
func (f *forward) pause() bool {
	t := time.NewTimer(acceptRetry)
	defer t.Stop()
	select {
	case <-f.ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// takePair holds a place for one more TCP pair on this port and on the node.
func (f *forward) takePair(client net.Conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped || f.pairs >= f.srv.PairsPerPort || !take(&f.srv.pairs, f.srv.PairsPerNode) {
		return false
	}
	f.pairs++
	f.conns[client] = struct{}{}
	return true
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

// serveConn opens the exit's server over its own family and passes the bytes on in both directions until both sides end.
func (f *forward) serveConn(client net.Conn) {
	defer f.wg.Done()
	var up net.Conn
	defer func() {
		f.mu.Lock()
		delete(f.conns, client)
		if up != nil {
			delete(f.conns, up)
		}
		f.pairs--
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
	if err != nil {
		f.noteErr(err)
		return
	}
	if !f.hold(c) {
		_ = c.Close()
		return
	}
	up = c

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(&countingWriter{w: up, bytes: &f.bytesUp, packets: &f.packetsUp}, client)
		closeWrite(up)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(&countingWriter{w: client, bytes: &f.bytesDown, packets: &f.packetsDown}, up)
		closeWrite(client)
		done <- struct{}{}
	}()
	<-done
	// One direction ended: the other gets a short grace for what is in flight, then both close, which ends its copy.
	grace := time.NewTimer(closeGrace)
	defer grace.Stop()
	select {
	case <-done:
		return
	case <-grace.C:
	case <-f.ctx.Done():
	}
	_ = client.Close()
	_ = up.Close()
	<-done // the pair is given back only when its copies are gone
}

// dial is the exit's dialer; a test replaces it.
func (f *forward) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if f.srv.dial != nil {
		return f.srv.dial(ctx, network, addr)
	}
	return (&net.Dialer{Timeout: DialTimeout, KeepAlive: 30 * time.Second}).DialContext(ctx, network, addr)
}

func (f *forward) counters() Counters {
	return Counters{Bytes: f.bytesUp.Load(), BytesBack: f.bytesDown.Load(), Packets: f.packetsUp.Load(), PacketsBack: f.packetsDown.Load()}
}

// noteErr logs a failure once, without the addresses it names: a dead exit would fill the journal, and the journal never names
// a node's or a person's address.
func (f *forward) noteErr(err error) {
	if err == nil {
		return
	}
	msg := logscrub.Addrs(err.Error())
	f.mu.Lock()
	changed := f.lastErr != msg
	f.lastErr = msg
	f.mu.Unlock()
	if log := f.srv.log.Load(); changed && log != nil {
		log.Warn("relay forward in userspace failed", "code", "relay_forward_failed", "relay", f.cfg.ID, "network", f.cfg.Network,
			"port", f.cfg.Port, "err", msg)
	}
}

// closeWrite ends one direction without cutting the other; a connection that cannot is left to the grace of serveConn.
func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// countingWriter counts a direction as it flows, not when the copy ends: the row of a relay must move while people use it. The
// wrapper also keeps io.Copy from splicing the two connections into the kernel, where neither the bytes nor the write calls
// would be ours to count.
type countingWriter struct {
	w       io.Writer
	bytes   *atomic.Uint64
	packets *atomic.Uint64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if n > 0 {
		c.bytes.Add(uint64(n))
		c.packets.Add(1)
	}
	return n, err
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

// read takes one datagram: its sender and the local address it was sent to (invalid when the kernel does not say).
func (l *udpListener) read(b, oob []byte) (int, netip.AddrPort, netip.Addr, error) {
	n, oobn, _, from, err := l.conn.ReadMsgUDPAddrPort(b, oob)
	if err != nil {
		return 0, from, netip.Addr{}, err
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
	return n, from, local.Unmap(), nil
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

// sessionKey is a client as the forward sees it: its address and the entry's address it sent to. A client that reaches two
// addresses of the entry is two sessions, each answered from its own address.
type sessionKey struct {
	client netip.AddrPort
	local  netip.Addr
}

// udpSession is one client talking to the exit through the forward.
type udpSession struct {
	key      sessionKey
	conn     *net.UDPConn // connected to the exit
	in       *udpListener // the socket the client's datagrams came in by, which answers them
	made     int64        // unix nano
	last     atomic.Int64 // unix nano of the last datagram either way
	answered atomic.Bool  // the exit has sent something back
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
			f.noteErr(err)
			if i == 0 {
				for _, open := range f.udp {
					_ = open.conn.Close()
				}
				f.udp = nil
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
	buf, oob := make([]byte, udpBuffer), make([]byte, l.oobSize())
	for {
		n, client, local, err := l.read(buf, oob)
		if err != nil {
			if !f.pause() {
				return
			}
			continue
		}
		if n == len(buf) {
			continue // possibly truncated: a corrupted datagram is worse than a lost one
		}
		s := f.session(l, sessionKey{client: client, local: local})
		if s == nil {
			continue
		}
		s.last.Store(f.srv.now().UnixNano())
		if _, err := s.conn.Write(buf[:n]); err != nil {
			f.dropSession(s)
			continue
		}
		f.bytesUp.Add(uint64(n))
		f.packetsUp.Add(1)
	}
}

// session is the exit socket of one client, made on its first datagram while the port and the node have room; nil when they
// have none (the datagram is dropped, no session is pushed out) or the exit cannot be dialed.
func (f *forward) session(l *udpListener, key sessionKey) *udpSession {
	f.mu.Lock()
	if s := f.sessions[key]; s != nil {
		f.mu.Unlock()
		return s
	}
	full := f.stopped || len(f.sessions) >= f.srv.SessionsPerPort || !take(&f.srv.sessions, f.srv.SessionsPerNode)
	f.mu.Unlock()
	if full {
		return nil
	}
	conn, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(f.cfg.To))
	if err != nil {
		f.srv.sessions.Add(-1)
		f.noteErr(err)
		return nil
	}
	now := f.srv.now().UnixNano()
	s := &udpSession{key: key, conn: conn, in: l, made: now}
	s.last.Store(now)
	f.mu.Lock()
	if f.stopped || len(f.sessions) >= f.srv.SessionsPerPort { // the other family's socket may have filled the port meanwhile
		f.mu.Unlock()
		f.srv.sessions.Add(-1)
		_ = conn.Close()
		return nil
	}
	f.sessions[key] = s
	f.wg.Add(1)
	f.mu.Unlock()
	go f.replyLoop(s)
	return s
}

// replyLoop returns the exit's datagrams to the client of its session.
func (f *forward) replyLoop(s *udpSession) {
	defer f.wg.Done()
	buf := make([]byte, udpBuffer)
	for {
		n, err := s.conn.Read(buf)
		if err != nil {
			f.dropSession(s)
			return
		}
		if n == len(buf) {
			continue // possibly truncated: drop it
		}
		s.answered.Store(true)
		s.last.Store(f.srv.now().UnixNano())
		if err := s.in.write(buf[:n], s.key.client, s.key.local); err != nil {
			f.dropSession(s)
			return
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
	f.mu.Unlock()
	_ = s.conn.Close() // ends replyLoop; closing twice is harmless
}

// removeLocked takes s out of the table and closes it; the caller holds f.mu and knows s is in the table.
func (f *forward) removeLocked(s *udpSession) {
	delete(f.sessions, s.key)
	f.srv.sessions.Add(-1)
	_ = s.conn.Close()
}

// sweep closes the sessions that expired by now: the unanswered ones idleUnanswered after they were made, the answered ones
// idleAnswered after their last datagram.
func (f *forward) sweep(now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sessions {
		if s.answered.Load() && now.Sub(time.Unix(0, s.last.Load())) > idleAnswered ||
			!s.answered.Load() && now.Sub(time.Unix(0, s.made)) > idleUnanswered {
			f.removeLocked(s)
		}
	}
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
