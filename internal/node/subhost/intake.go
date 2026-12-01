// Package subhost is the intake of a subscription host (design/adr/0018-panel-behind-nat.md): it takes the connections the
// front of TCP 443 hands it for the subscription names and passes each, untouched, to the panel through the public
// bridge. A connection it cannot pass goes to the node's site (the front's default route), never to a reset, which
// would tell a prober the name is handled apart. Authenticated agents use a separate control bridge.
package subhost

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mistgate/mistgate/internal/node/bridge"
)

// The relay ids of the panel's two targets (its listener takes both; the host counts them apart).
const (
	RelaySub  = "sub"
	RelayLink = "link"
)

// Limits are the intake's bounds for the independent public and control bridges.
type Limits struct {
	Subscriptions int // public subscriptions carried at once
	Links         int // authenticated agent links carried at once
	SubPerSource  int // subscriptions carried at once from one address (an IPv6 one by its /64)
	// SubPerNetwork: subscriptions carried at once from one network, an IPv4 /24 or an IPv6 /48, so that a few dozen
	// addresses of one network cannot fill the subscription class. 0 = no such bound.
	SubPerNetwork int
	// SoftFrom: the per-source and per-network subscription caps apply only once this many subscriptions are carried
	// (about 75% of the class), so that a prober cannot make the host switch a name to the site with a few dozen
	// connections. 0 = they always apply.
	SoftFrom int
	// QueueWait: a connection over a limit waits up to this long for a place before it goes to the site. 0 = it goes at once.
	QueueWait time.Duration
	SubIdle   time.Duration
	LinkIdle  time.Duration // agents ping every 20 s
}

const (
	totalCapacity   = 400
	minControlSlots = 16
	maxControlSlots = 256
)

// ControlCapacity budgets one session per agent plus space for reconnects and enrollment.
func ControlCapacity(nodes int) int { return min(maxControlSlots, 2*nodes+minControlSlots) }

func defaultLimits(control int) Limits {
	control = min(maxControlSlots, max(minControlSlots, control))
	public := totalCapacity - control
	return Limits{Subscriptions: public, Links: control, SubPerSource: 16, SubPerNetwork: 64, SoftFrom: public * 3 / 4,
		QueueWait: 2 * time.Second, SubIdle: time.Minute, LinkIdle: 2 * time.Minute}
}

// Entry is what the intake needs of the host's bridge entry (*bridge.Entry).
type Entry interface {
	Connected(exitID string) bool
	Attach(ctx context.Context, exitID string, c bridge.Client) error
	DialExit(ctx context.Context, exitID, relayID string, idle time.Duration) (net.Conn, error)
}

// Front is what the intake needs of the front (*front.Front).
type Front interface {
	Divert(conn net.Conn) bool
	SetDown(id string, down bool)
}

// Stats are the intake's counters: people carried now, and since the start.
type Stats struct {
	ClientsSub, ClientsLink uint32
	PanelConnected          bool
	Diverted                uint64 // sent to the node's site instead
	RefusedPerSource        uint64 // of those, over a per-source or per-network limit
}

// Intake serves one route of a front. It is safe for concurrent use.
type Intake struct {
	public, control Entry
	front           Front
	routeID         string

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu        sync.Mutex
	limits    Limits
	sub, link int
	perSource map[netip.Addr]int // by source key (sourceKey)
	perNet    map[netip.Addr]int // subscriptions by network key (networkKey)
	freed     chan struct{}      // closed (and replaced) when a place frees: the connections queued over a limit look again
	down      bool               // what the front was last told
	told      bool               // the front was told at all (the first syncDown always tells it)
	closed    bool               // Close ran: nothing new is started (track)

	diverted, refusedPerSource atomic.Uint64
}

// New makes the intake of the front's route routeID; Serve runs it.
func New(public, control Entry, front Front, routeID string) *Intake {
	ctx, cancel := context.WithCancel(context.Background())
	return &Intake{public: public, control: control, front: front, routeID: routeID, ctx: ctx, cancel: cancel,
		limits: defaultLimits(0), perSource: map[netip.Addr]int{}, perNet: map[netip.Addr]int{}, freed: make(chan struct{})}
}

// SetControlCapacity updates admission for new streams. Established streams are not evicted.
func (in *Intake) SetControlCapacity(control int) {
	limits := defaultLimits(control)
	in.mu.Lock()
	if in.limits != limits {
		grew := limits.Subscriptions > in.limits.Subscriptions
		in.limits = limits
		if grew {
			in.wake()
		}
	}
	in.mu.Unlock()
}

// SetLimits replaces the limits (tests).
func (in *Intake) SetLimits(l Limits) {
	in.mu.Lock()
	in.limits = l
	in.mu.Unlock()
}

// Serve accepts from ln until it is closed or the intake is. While the panel holds no connection the route is down: the
// front sends the subscription names to the site at once, without waiting for a pair.
func (in *Intake) Serve(ln net.Listener) {
	defer func() { _ = ln.Close() }()
	if !in.track() { // closed already
		return
	}
	defer in.wg.Done()
	if !in.track() {
		return
	}
	go in.watch()
	stop := context.AfterFunc(in.ctx, func() { _ = ln.Close() })
	defer stop()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || in.ctx.Err() != nil {
				return
			}
			continue
		}
		if !in.track() {
			_ = conn.Close()
			return
		}
		go func() {
			defer in.wg.Done()
			in.handle(conn)
		}()
	}
}

// watch tells the front whether the route can take connections.
func (in *Intake) watch() {
	defer in.wg.Done()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		in.syncDown()
		select {
		case <-in.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (in *Intake) syncDown() {
	down := !in.public.Connected(bridge.PanelPeerID)
	in.mu.Lock()
	changed := down != in.down || !in.told
	in.down, in.told = down, true
	in.mu.Unlock()
	if changed {
		in.front.SetDown(in.routeID, down)
	}
}

// Close ends the intake: the streams it carries are cut (their people reconnect, to the site or to a new host) and it
// waits for them.
func (in *Intake) Close() {
	in.mu.Lock()
	in.closed = true
	in.mu.Unlock()
	in.cancel()
	in.wg.Wait()
}

// track counts one more goroutine Close must wait for; false once Close ran (the WaitGroup is never added to while Close
// waits on it).
func (in *Intake) track() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.closed {
		return false
	}
	in.wg.Add(1)
	return true
}

// Stats returns the counters.
func (in *Intake) Stats() Stats {
	in.mu.Lock()
	defer in.mu.Unlock()
	return Stats{ClientsSub: uint32(in.sub), ClientsLink: uint32(in.link), PanelConnected: !in.down,
		Diverted: in.diverted.Load(), RefusedPerSource: in.refusedPerSource.Load()}
}

func (in *Intake) handle(conn net.Conn) {
	addr := remoteAddrPort(conn)
	release, perSource := in.admitWait(addr)
	if release == nil {
		if perSource {
			in.refusedPerSource.Add(1)
		}
		in.divert(conn)
		return
	}
	defer release()
	if !in.public.Connected(bridge.PanelPeerID) {
		in.divert(conn)
		return
	}
	in.mu.Lock()
	idle := in.limits.SubIdle
	in.mu.Unlock()
	err := in.public.Attach(in.ctx, bridge.PanelPeerID, bridge.Client{Conn: conn, RelayID: RelaySub, Idle: idle, Addr: addr})
	if err != nil {
		in.divert(conn)
	}
}

// divert sends conn to the node's site; with no site to send it to it is closed.
func (in *Intake) divert(conn net.Conn) {
	in.diverted.Add(1)
	if in.ctx.Err() != nil || !in.front.Divert(conn) {
		_ = conn.Close()
	}
}

// admitWait is admit, waiting up to QueueWait for a place when a limit is reached: a short burst over a limit is carried, not
// sent to the site, so the switch of a name to the site cannot be had for a few connections more.
func (in *Intake) admitWait(addr netip.AddrPort) (release func(), perSource bool) {
	var deadline <-chan time.Time
	for {
		var freed chan struct{}
		var wait time.Duration
		release, perSource, freed, wait = in.admit(addr)
		if release != nil || wait <= 0 {
			return release, perSource
		}
		if deadline == nil {
			t := time.NewTimer(wait)
			defer t.Stop()
			deadline = t.C
		}
		select {
		case <-freed:
		case <-deadline:
			return nil, perSource
		case <-in.ctx.Done():
			return nil, perSource
		}
	}
}

// admit counts a subscription in by source and network; release is nil when a limit is reached (perSource:
// the source's or network's), with the channel that says a place freed and how long to wait for one.
func (in *Intake) admit(addr netip.AddrPort) (release func(), perSource bool, freed chan struct{}, wait time.Duration) {
	in.mu.Lock()
	defer in.mu.Unlock()
	key, network := sourceKey(addr.Addr()), networkKey(addr.Addr())
	l := in.limits
	// the subscriptions' per-source and per-network caps only once the class is mostly taken (SoftFrom)
	soft := in.sub >= l.SoftFrom
	switch {
	case in.sub >= l.Subscriptions:
		return nil, false, in.freed, l.QueueWait
	case soft && in.perSource[key] >= l.SubPerSource,
		soft && l.SubPerNetwork > 0 && in.perNet[network] >= l.SubPerNetwork:
		return nil, true, in.freed, l.QueueWait
	}
	in.perSource[key]++
	in.sub++
	in.perNet[network]++
	return func() { in.leave(key, network) }, false, nil, 0
}

// wake tells the queued connections a place freed. in.mu is held.
func (in *Intake) wake() {
	close(in.freed)
	in.freed = make(chan struct{})
}

func (in *Intake) leave(key, network netip.Addr) {
	in.mu.Lock()
	defer in.mu.Unlock()
	defer in.wake()
	if in.perSource[key]--; in.perSource[key] <= 0 {
		delete(in.perSource, key)
	}
	in.sub--
	if in.perNet[network]--; in.perNet[network] <= 0 {
		delete(in.perNet, network)
	}
}

// DialLink opens an authenticated agent's link to the panel through the dedicated control bridge.
// Only the host's own agent and peers whose TLS proof was verified can use it.
func (in *Intake) DialLink(ctx context.Context) (net.Conn, error) {
	in.mu.Lock()
	if in.closed {
		in.mu.Unlock()
		return nil, net.ErrClosed
	}
	if in.link >= in.limits.Links {
		in.mu.Unlock()
		return nil, bridge.ErrEntryBusy
	}
	in.link++
	in.wg.Add(1)
	idle := in.limits.LinkIdle
	in.mu.Unlock()
	dialCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(in.ctx, cancel)
	conn, err := in.control.DialExit(dialCtx, bridge.PanelPeerID, RelayLink, idle)
	stop()
	cancel()
	if err != nil {
		in.releaseLink()
		return nil, err
	}
	c := &countedConn{Conn: conn, intake: in}
	c.stop = context.AfterFunc(in.ctx, func() { _ = c.finish() })
	return c, nil
}

func (in *Intake) releaseLink() {
	in.mu.Lock()
	in.link--
	in.mu.Unlock()
	in.wg.Done()
}

type countedConn struct {
	net.Conn
	intake *Intake
	once   sync.Once
	stop   func() bool
	err    error
}

func (c *countedConn) Close() error {
	c.stop()
	return c.finish()
}

func (c *countedConn) finish() error {
	c.once.Do(func() {
		c.err = c.Conn.Close()
		c.intake.releaseLink()
	})
	return c.err
}

// sourceKey is what the per-source limit counts by: an IPv4 address, or the /64 of an IPv6 one.
func sourceKey(a netip.Addr) netip.Addr {
	a = a.Unmap()
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.Addr()
	}
	return a
}

// networkKey is what the per-network limit counts by: the /24 of an IPv4 address, the /48 of an IPv6 one.
func networkKey(a netip.Addr) netip.Addr {
	a = a.Unmap()
	bits := 24
	if a.Is6() {
		bits = 48
	}
	p, _ := a.Prefix(bits)
	return p.Addr()
}

func remoteAddrPort(conn net.Conn) netip.AddrPort {
	if tcp, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		ap := tcp.AddrPort()
		return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	}
	return netip.AddrPort{}
}
