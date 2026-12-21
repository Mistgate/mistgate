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
	listenQueries        = 512
	listenConns          = 64
	listenConnsPerClient = 8
)

var listenPort = uint16(dnsdefaults.NodeResolverPort)

type listener struct {
	udp *net.UDPConn
	tcp net.Listener
}

func (l *listener) close() { _ = l.udp.Close(); _ = l.tcp.Close() }

// Listen keeps UDP and TCP sockets on the given IPv4 addresses.
func (h *Resolver) Listen(addrs []netip.Addr) error {
	h.lmu.Lock()
	defer h.lmu.Unlock()
	if h.ls == nil {
		h.ls = make(map[netip.Addr]*listener)
	}
	wanted := make(map[netip.Addr]bool, len(addrs))
	for _, a := range addrs {
		wanted[a] = true
	}
	for a, l := range h.ls {
		if !wanted[a] {
			l.close()
			delete(h.ls, a)
		}
	}
	sorted := make([]netip.Addr, 0, len(wanted))
	for a := range wanted {
		sorted = append(sorted, a)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Compare(sorted[j]) < 0 })
	var errs []error
	for _, a := range sorted {
		if h.ls[a] != nil {
			continue
		}
		if !a.Is4() {
			errs = append(errs, fmt.Errorf("%s: expected IPv4 address", a))
			continue
		}
		l, err := h.open(a)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a, err))
			continue
		}
		h.ls[a] = l
	}
	return errors.Join(errs...)
}
func (h *Resolver) open(a netip.Addr) (*listener, error) {
	cfg := net.ListenConfig{Control: freebind}
	addr := netip.AddrPortFrom(a, listenPort).String()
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
	go h.serveUDP(l.udp)
	go h.serveTCP(l.tcp)
	return l, nil
}
func (h *Resolver) serveUDP(c *net.UDPConn) {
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
		select {
		case slots <- struct{}{}:
		default:
			continue
		}
		q := append([]byte(nil), buf[:n]...)
		// The queue is per address; the core also limits each client and total recursion.
		go func() {
			defer func() { <-slots }()
			ans := h.current().Exchange(context.Background(), q, src.Addr().Unmap().String())
			if len(ans) > 0 {
				_, _ = c.WriteToUDPAddrPort(ans, src)
			}
		}()
	}
}
func (h *Resolver) serveTCP(ln net.Listener) {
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
			h.servePipe(c, ip.String())
		}()
	}
}
