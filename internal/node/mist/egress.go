package mist

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/mistgate/mist/session"

	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/ratelimit"
)

var errRefused = errors.New("mist: egress refused")

// Connections to sites that are still being set up. A dead site holds its place until the dial gives up, so each person
// has a share: a full session may dial all of its streams at once, and it takes several such people to fill the node.
const (
	pendingPerPerson = session.MaxStreamLimit
	pendingPerNode   = 4 * pendingPerPerson
)

type pendingDials struct {
	mu     sync.Mutex
	total  int
	people map[string]int
}

func (p *pendingDials) take(person string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.total >= pendingPerNode || p.people[person] >= pendingPerPerson {
		return false
	}
	p.total++
	p.people[person]++
	return true
}

func (p *pendingDials) give(person string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.total--
	if p.people[person]--; p.people[person] == 0 {
		delete(p.people, person)
	}
}

func (in *inbound) dial(ctx context.Context, principal, network, address string) (net.Conn, error) {
	if ctx.Err() != nil || !in.allow(principal) {
		return nil, errRefused
	}
	person := in.person(principal)
	if !in.e.pending.take(person) {
		return nil, errRefused
	}
	// Egress predates DialContext. Close late results and hold the slot until
	// the actual call returns, even if the stream times out or is revoked.
	ready := make(chan net.Conn)
	go func() {
		defer in.e.pending.give(person)
		c, err := in.open(principal, network, address)
		if err != nil {
			if c != nil {
				_ = c.Close()
			}
			c = nil
		}
		select {
		case ready <- c:
		case <-ctx.Done():
			if c != nil {
				_ = c.Close()
			}
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case c := <-ready:
		if c == nil {
			return nil, errRefused
		}
		if ctx.Err() != nil || !in.allow(principal) {
			_ = c.Close()
			return nil, errRefused
		}
		// The session cancels the dial context immediately on success.
		life, cancel := context.WithCancel(context.Background())
		return &limitedConn{Conn: c, in: in, principal: principal, ctx: life, cancel: cancel}, nil
	}
}

func (in *inbound) open(principal, network, address string) (net.Conn, error) {
	out := in.out
	if cred := in.idx.Load().byPrincipal[principal]; cred != nil {
		out = engine.ForUser(out, cred.c.UserID)
	}
	switch network {
	case "tcp":
		return out.TCP(address)
	case "udp":
		// EgressUDP exposes an unconnected packet socket. A domain can
		// resolve to different addresses between sends; insist on a fixed
		// IP peer and discard replies from any other address or port.
		peer, err := netip.ParseAddrPort(address)
		if err != nil || peer.Port() == 0 || peer.Addr().Zone() != "" || out.CheckUDP(address) != nil {
			return nil, errRefused
		}
		conn, err := out.UDP(address)
		if err != nil || conn == nil {
			return nil, errRefused
		}
		return &datagrams{EgressUDP: conn, peer: peer}, nil
	default:
		return nil, errRefused
	}
}

type limitedConn struct {
	net.Conn
	in        *inbound
	principal string
	ctx       context.Context
	cancel    context.CancelFunc
	once      sync.Once
}

func (c *limitedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	cred := c.in.idx.Load().byPrincipal[c.principal]
	if !validAt(cred, c.in.e.env.Now()) || !ratelimit.WaitDown(c.ctx, cred.device, cred.person, uint64(n)) || !c.in.allow(c.principal) {
		return 0, net.ErrClosed
	}
	return n, err
}

func (c *limitedConn) Write(p []byte) (int, error) {
	cred := c.in.idx.Load().byPrincipal[c.principal]
	if !validAt(cred, c.in.e.env.Now()) || !ratelimit.WaitUp(c.ctx, cred.device, cred.person, uint64(len(p))) || !c.in.allow(c.principal) {
		return 0, net.ErrClosed
	}
	return c.Conn.Write(p)
}

func (c *limitedConn) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return errors.ErrUnsupported
}

func (c *limitedConn) Close() (err error) {
	c.once.Do(func() { c.cancel(); err = c.Conn.Close() })
	return err
}

type datagrams struct {
	engine.EgressUDP
	peer netip.AddrPort
}

func (d *datagrams) Read(p []byte) (int, error) {
	for {
		n, from, err := d.ReadFrom(p)
		if err != nil {
			return 0, err
		}
		src, err := netip.ParseAddrPort(from)
		if err == nil && src.Port() == d.peer.Port() && src.Addr().Unmap() == d.peer.Addr().Unmap() {
			return n, nil
		}
	}
}
func (d *datagrams) Write(p []byte) (int, error)      { return d.WriteTo(p, d.peer.String()) }
func (d *datagrams) LocalAddr() net.Addr              { return &net.UDPAddr{} }
func (d *datagrams) RemoteAddr() net.Addr             { return net.UDPAddrFromAddrPort(d.peer) }
func (d *datagrams) SetDeadline(time.Time) error      { return errors.ErrUnsupported }
func (d *datagrams) SetReadDeadline(time.Time) error  { return errors.ErrUnsupported }
func (d *datagrams) SetWriteDeadline(time.Time) error { return errors.ErrUnsupported }
