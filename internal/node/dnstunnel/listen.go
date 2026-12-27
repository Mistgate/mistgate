package dnstunnel

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mistgate/mistgate/internal/node/hostctl"
	"github.com/mistgate/mistgate/internal/plugin"
)

// The engine listens on UDP and TCP at the inbound's port (53) of each public-looking IPv4 address of the node, and not on
// the wildcard: systemd-resolved keeps a stub on 127.0.0.53, and a socket bound to one address answers from that address,
// which a recursive resolver needs. Addresses that appear or vanish (a floating address, a new interface) are followed once
// a minute. TCP is for the answers that do not fit a UDP message: a resolver repeats such a query over TCP.

// ifaceAddr is one IPv4 address of the node and the interface that holds it.
type ifaceAddr struct {
	iface string
	addr  netip.Addr
}

// hostAddrs lists the IPv4 addresses the node is reached on from outside. Not those of its own tunnel interfaces (AmneziaWG
// "mgawg<port>", WARP "mgwarp": a device's DNS query never arrives there, and an answer sent into the tunnel would go astray) nor
// of a container or VM bridge (docker0, br-*, veth*, virbr*, cni*). Of what is left: the public addresses, when there are any; a
// host that has only private ones (a cloud 1:1 NAT keeps the public address outside the interface) takes those, because the
// queries come to them after the translation.
func hostAddrs() ([]netip.Addr, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var all []ifaceAddr
	for _, ifc := range ifs {
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				all = append(all, ifaceAddr{iface: ifc.Name, addr: p.Addr()})
			}
		}
	}
	return externalAddrs(all), nil
}

// ownedIfacePrefixes name the interfaces that are not the node's way to the outside: its own tunnels (hostctl.TunnelIfacePrefix,
// hostctl.WarpIface, one source of truth with the firewall of the agent) and the bridges of containers and virtual machines.
var ownedIfacePrefixes = []string{hostctl.TunnelIfacePrefix, hostctl.WarpIface, "docker", "br-", "veth", "virbr", "cni", "podman"}

func externalAddrs(all []ifaceAddr) []netip.Addr {
	var candidates []netip.Addr
	for _, ia := range all {
		ip := ia.addr.Unmap()
		if !ip.Is4() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
			continue
		}
		if slices.ContainsFunc(ownedIfacePrefixes, func(prefix string) bool { return strings.HasPrefix(ia.iface, prefix) }) {
			continue
		}
		if !slices.Contains(candidates, ip) {
			candidates = append(candidates, ip)
		}
	}
	if public := slices.DeleteFunc(slices.Clone(candidates), func(a netip.Addr) bool { return !hostctl.PublicIPv4(a) }); len(public) > 0 {
		return public
	}
	return candidates
}

type pair struct {
	udp *net.UDPConn
	tcp *net.TCPListener
}

func (p *pair) close() {
	_ = p.udp.Close()
	_ = p.tcp.Close()
}

type sockets struct {
	in   *inbound
	port uint16

	mu     sync.Mutex
	bound  map[netip.Addr]*pair
	busy   map[netip.Addr]bool // addresses the port is taken on; each is journaled once per spell
	closed bool
}

func newSockets(in *inbound) *sockets {
	return &sockets{in: in, port: in.spec.Listen.Port, bound: map[netip.Addr]*pair{}, busy: map[netip.Addr]bool{}}
}

// errPortBusy is what Apply returns when no address could be bound because another program holds the port.
func errPortBusy(port uint16) error {
	return fmt.Errorf("port %d is busy: another program listens on it", port)
}

// open binds every address now. It fails when none could be bound; some bound and some busy is a running inbound that says
// so (detail) and tries the busy ones again at the next scan.
func (s *sockets) open() error {
	addrs, err := Addrs()
	if err != nil {
		return fmt.Errorf("listing the node's addresses: %w", err)
	}
	if len(addrs) == 0 {
		s.in.e.log.Error("dnstunnel inbound failed to start", "code", codeStartFailed, "inbound", s.in.spec.ID, "err", "the node has no public IPv4 address")
		return errors.New("the node has no public IPv4 address to listen on")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var lastErr error
	for _, addr := range addrs {
		if err := s.bind(addr); err != nil {
			lastErr = err
		}
	}
	if len(s.bound) > 0 {
		return nil
	}
	if len(s.busy) > 0 {
		return errPortBusy(s.port)
	}
	s.in.e.log.Error("dnstunnel inbound failed to start", "code", codeStartFailed, "inbound", s.in.spec.ID, "err", lastErr)
	return lastErr
}

// bind opens UDP and TCP on addr and starts their loops; s.mu is held. A busy port is remembered and journaled once.
func (s *sockets) bind(addr netip.Addr) error {
	ap := netip.AddrPortFrom(addr, s.port)
	udp, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(ap))
	if err != nil {
		return s.bindFailed(addr, err)
	}
	tcp, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(ap))
	if err != nil {
		_ = udp.Close()
		return s.bindFailed(addr, err)
	}
	delete(s.busy, addr)
	s.bound[addr] = &pair{udp: udp, tcp: tcp}
	in := s.in
	for range min(4, max(1, runtime.GOMAXPROCS(0))) {
		in.wg.Add(1)
		go in.serveUDP(udp)
	}
	in.wg.Add(1)
	go in.serveTCP(tcp)
	return nil
}

func (s *sockets) bindFailed(addr netip.Addr, err error) error {
	if addrInUse(err) && !s.busy[addr] {
		s.busy[addr] = true
		s.in.e.log.Warn("the DNS port is taken by another program", "code", codePortBusy, "inbound", s.in.spec.ID, "port", s.port, "address", addr.String())
	}
	return err
}

// detail is the note on a running inbound that could not take every address.
func (s *sockets) detail() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.busy) == 0 {
		return ""
	}
	return fmt.Sprintf("port %d is busy on %d of %d addresses", s.port, len(s.busy), len(s.busy)+len(s.bound))
}

func (s *sockets) closeAll() {
	s.mu.Lock()
	s.closed = true
	for addr, p := range s.bound {
		p.close()
		delete(s.bound, addr)
	}
	s.mu.Unlock()
}

// rescanLoop follows the node's addresses until the inbound stops.
func (s *sockets) rescanLoop() {
	defer s.in.wg.Done()
	ticker := time.NewTicker(s.in.e.timing.rescan)
	defer ticker.Stop()
	for {
		select {
		case <-s.in.ctx.Done():
			return
		case <-ticker.C:
			s.rescan()
		}
	}
}

func (s *sockets) rescan() {
	addrs, err := Addrs()
	if err != nil {
		return
	}
	have := make(map[netip.Addr]bool, len(addrs))
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	for _, addr := range addrs {
		have[addr] = true
		if s.bound[addr] == nil {
			_ = s.bind(addr)
		}
	}
	for addr, p := range s.bound {
		if !have[addr] {
			p.close()
			delete(s.bound, addr)
		}
	}
	for addr := range s.busy {
		if !have[addr] {
			delete(s.busy, addr)
		}
	}
	s.mu.Unlock()
	// The note follows what is bound now, on an inbound that runs. Its start time stays: a later one tells the panel that the
	// inbound was started again, and the panel then forgets a change the node refused.
	detail := s.detail()
	s.in.mu.Lock()
	if s.in.state == plugin.RunRunning {
		s.in.detail = detail
	}
	s.in.mu.Unlock()
}

// serveUDP answers the datagrams of one socket until it is closed. The fork's server decides everything (the zone, the
// tunnel, what to refuse and what to stay silent about); the answer, if any, goes back to the sender from the same address.
func (in *inbound) serveUDP(pc *net.UDPConn) {
	defer in.wg.Done()
	buf := make([]byte, 4096) // the fork's own read size; a longer query is cut and not understood
	for {
		n, src, err := pc.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) || in.ctx.Err() != nil {
				return
			}
			time.Sleep(10 * time.Millisecond) // a transient error (Windows reports an ICMP error of an earlier send here)
			continue
		}
		src = netip.AddrPortFrom(src.Addr().Unmap(), src.Port())
		query := make([]byte, n)
		copy(query, buf[:n])
		if answer := in.srv.HandleQuery(src, query, 0, false); len(answer) > 0 {
			_, _ = pc.WriteToUDPAddrPort(answer, src)
		}
	}
}

// serveTCP accepts the connections of one listener; the fork frames the messages and limits connections per source.
func (in *inbound) serveTCP(ln *net.TCPListener) {
	defer in.wg.Done()
	for {
		conn, err := ln.AcceptTCP()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || in.ctx.Err() != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		in.wg.Add(1)
		go func() {
			defer in.wg.Done()
			in.srv.ServeTCPConn(in.ctx, conn)
		}()
	}
}
