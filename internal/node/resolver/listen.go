package resolver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"sync"
	"time"
)

// The limits are those of one tunnel address, shared by its two ports: a client does not get twice as much by asking at
// both. The rate limit of the core is by client address, so it is shared as well.
const (
	listenConns          = 64
	listenConnsPerClient = 8
)

var listenQueries = 2048 // shared by the clients of an address; each may have a burst of 200 waiting for its turn

// listener holds the sockets of one tunnel address: UDP and TCP on the port without blocking and on the one with it.
type listener struct {
	ports [2]uint16
	udp   []*net.UDPConn
	tcp   []net.Listener
}

func (l *listener) close() {
	for _, c := range l.udp {
		_ = c.Close()
	}
	for _, c := range l.tcp {
		_ = c.Close()
	}
}

// conns counts the TCP connections open at one tunnel address.
type conns struct {
	mu      sync.Mutex
	total   int
	clients map[netip.Addr]int
}

// Listen keeps UDP and TCP sockets on exactly the given node addresses, each written with the length of its tunnel's
// client subnet (10.66.4.1/22): only sources of that subnet are answered, so that a node whose nft tables were flushed
// by someone else is not a resolver for its neighbours. ports are the one without blocking and the one with it. It returns
// the addresses that are served.
func (h *Resolver) Listen(tunnels []netip.Prefix, ports [2]uint16) ([]netip.Addr, error) {
	h.lmu.Lock()
	defer h.lmu.Unlock()
	if h.ls == nil {
		h.ls = make(map[netip.Prefix]*listener)
	}
	wanted := make(map[netip.Prefix]bool, len(tunnels))
	for _, p := range tunnels {
		wanted[p] = true
	}
	for a, l := range h.ls {
		if !wanted[a] || l.ports != ports {
			l.close()
			delete(h.ls, a)
		}
	}
	sorted := make([]netip.Prefix, 0, len(wanted))
	for p := range wanted {
		sorted = append(sorted, p)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Addr().Compare(sorted[j].Addr()) < 0 })
	var served []netip.Addr
	var errs []error
	for _, p := range sorted {
		if h.ls[p] == nil {
			if !p.IsValid() || !p.Addr().Is4() {
				errs = append(errs, fmt.Errorf("%s: expected an IPv4 address", p))
				continue
			}
			l, err := h.open(p, ports)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", p.Addr(), err))
				continue
			}
			h.ls[p] = l
		}
		served = append(served, p.Addr())
	}
	return served, errors.Join(errs...)
}

// Restart forgets the core with its cache and closes the sockets of Listen: the next query makes a new core and the next
// Listen opens new sockets. The counters, the block list and the switch stay. A query that runs is finished by the core it
// began with, but its UDP answer into a tunnel has no socket to leave by: the app asks again.
func (h *Resolver) Restart() {
	h.mu.Lock()
	h.fold()
	h.r = nil
	h.mu.Unlock()
	_, _ = h.Listen(nil, [2]uint16{})
}

// open opens all four sockets of a tunnel address or none of them.
func (h *Resolver) open(p netip.Prefix, ports [2]uint16) (*listener, error) {
	cfg := net.ListenConfig{Control: freebind}
	l := &listener{ports: ports}
	for _, port := range ports {
		addr := netip.AddrPortFrom(p.Addr(), port).String()
		pc, err := cfg.ListenPacket(context.Background(), "udp4", addr)
		if err != nil {
			l.close()
			return nil, err
		}
		l.udp = append(l.udp, pc.(*net.UDPConn))
		tcp, err := cfg.Listen(context.Background(), "tcp4", addr)
		if err != nil {
			l.close()
			return nil, err
		}
		l.tcp = append(l.tcp, tcp)
	}
	slots := make(chan struct{}, listenQueries)
	held := &conns{clients: make(map[netip.Addr]int)}
	for i := range l.udp {
		block := i == 1 // the second port
		go h.serveUDP(l.udp[i], p.Masked(), slots, block)
		go h.serveTCP(l.tcp[i], p.Masked(), held, block)
	}
	return l, nil
}

// answers says whether a source is a client of the tunnel or a check of the node itself, which has to send from 127.0.0.1:
// from the tunnel address it would pass the tunnel's masquerade and arrive with some other address of the node. The kernel
// takes a loopback source from no other interface.
func answers(clients netip.Prefix, src netip.Addr) bool {
	return clients.Contains(src) || src.IsLoopback()
}
func (h *Resolver) serveUDP(c *net.UDPConn, clients netip.Prefix, slots chan struct{}, block bool) {
	buf := make([]byte, 4096)
	for {
		n, src, err := c.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond) // a passing error must not leave an open socket nobody reads
			continue
		}
		if !h.serves() || !answers(clients, src.Addr().Unmap()) {
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			continue
		}
		q := append([]byte(nil), buf[:n]...)
		// The queue is per tunnel address; the core also limits each client and total recursion.
		go func() {
			defer func() { <-slots }()
			ans := h.ask(context.Background(), q, src.Addr().Unmap().String(), false, block)
			if len(ans) > 0 {
				_, _ = c.WriteToUDPAddrPort(ans, src)
			}
		}()
	}
}
func (h *Resolver) serveTCP(ln net.Listener, subnet netip.Prefix, held *conns, block bool) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		ip := c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
		if !h.serves() || !answers(subnet, ip) {
			c.Close()
			continue
		}
		held.mu.Lock()
		if held.total >= listenConns || held.clients[ip] >= listenConnsPerClient {
			held.mu.Unlock()
			c.Close()
			continue
		}
		held.total++
		held.clients[ip]++
		held.mu.Unlock()
		// Accepted connections finish on their idle deadline after the listener closes.
		go func() {
			defer func() {
				held.mu.Lock()
				held.total--
				held.clients[ip]--
				if held.clients[ip] == 0 {
					delete(held.clients, ip)
				}
				held.mu.Unlock()
			}()
			h.servePipe(c, ip.String(), block)
		}()
	}
}
