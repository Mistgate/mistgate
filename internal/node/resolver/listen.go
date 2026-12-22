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

	"github.com/mistgate/mistgate/internal/dnsdefaults"
)

const (
	listenQueries        = 2048 // shared by the clients of an address; each may have a burst of 200 waiting for its turn
	listenConns          = 64
	listenConnsPerClient = 8
)

var listenPort = uint16(dnsdefaults.NodeResolverPort)

type listener struct {
	udp *net.UDPConn
	tcp net.Listener
}

func (l *listener) close() { _ = l.udp.Close(); _ = l.tcp.Close() }

// Listen keeps UDP and TCP sockets on exactly the given node addresses, each written with the length of its tunnel's
// client subnet (10.66.4.1/22): only sources of that subnet are answered, so that a node whose nft tables were flushed
// by someone else is not a resolver for its neighbours. It returns the addresses that are served.
func (h *Resolver) Listen(tunnels []netip.Prefix) ([]netip.Addr, error) {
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
		if !wanted[a] {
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
			l, err := h.open(p)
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
func (h *Resolver) open(p netip.Prefix) (*listener, error) {
	cfg := net.ListenConfig{Control: freebind}
	addr := netip.AddrPortFrom(p.Addr(), listenPort).String()
	pc, err := cfg.ListenPacket(context.Background(), "udp4", addr)
	if err != nil {
		return nil, err
	}
	tcp, err := cfg.Listen(context.Background(), "tcp4", addr)
	if err != nil {
		pc.Close()
		return nil, err
	}
	l := &listener{udp: pc.(*net.UDPConn), tcp: tcp}
	go h.serveUDP(l.udp, p.Masked())
	go h.serveTCP(l.tcp, p.Masked())
	return l, nil
}

// answers says whether a source is a client of the tunnel or a check of the node itself, which has to send from 127.0.0.1:
// from the tunnel address it would pass the tunnel's masquerade and arrive with some other address of the node. The kernel
// takes a loopback source from no other interface.
func answers(clients netip.Prefix, src netip.Addr) bool {
	return clients.Contains(src) || src.IsLoopback()
}
func (h *Resolver) serveUDP(c *net.UDPConn, clients netip.Prefix) {
	buf := make([]byte, 4096)
	slots := make(chan struct{}, listenQueries)
	for {
		n, src, err := c.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond) // a passing error must not leave an open socket nobody reads
			continue
		}
		if !h.enabled() || !answers(clients, src.Addr().Unmap()) {
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			continue
		}
		q := append([]byte(nil), buf[:n]...)
		// The queue is per address; the core also limits each client and total recursion.
		go func() {
			defer func() { <-slots }()
			ans := h.ask(context.Background(), q, src.Addr().Unmap().String(), false, false)
			if len(ans) > 0 {
				_, _ = c.WriteToUDPAddrPort(ans, src)
			}
		}()
	}
}
func (h *Resolver) serveTCP(ln net.Listener, subnet netip.Prefix) {
	var mu sync.Mutex
	clients := make(map[netip.Addr]int)
	total := 0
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
		if !h.enabled() || !answers(subnet, ip) {
			c.Close()
			continue
		}
		mu.Lock()
		if total >= listenConns || clients[ip] >= listenConnsPerClient {
			mu.Unlock()
			c.Close()
			continue
		}
		total++
		clients[ip]++
		mu.Unlock()
		// Accepted connections finish on their idle deadline after the listener closes.
		go func() {
			defer func() {
				mu.Lock()
				total--
				clients[ip]--
				if clients[ip] == 0 {
					delete(clients, ip)
				}
				mu.Unlock()
			}()
			h.servePipe(c, ip.String(), false)
		}()
	}
}
