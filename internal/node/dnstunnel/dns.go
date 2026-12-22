package dnstunnel

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/mistgate/mistgate/internal/node/engine"
)

const maxDNSServers = 3

// dnsServers are the node's resolvers (Env.DNS, the setting of the node) as "host:port", the first few; none means the
// server's own resolver (hostServers).
func (e *eng) dnsServers() []string {
	if e.dns == nil {
		return nil
	}
	return withPorts(e.dns())
}

// hostServers is the server's own resolver, as Go's resolver reads it for the other engines: 127.0.0.1 when
// resolv.conf names none.
func (e *eng) hostServers() []string {
	if s := withPorts(e.hostDNS()); len(s) > 0 {
		return s
	}
	return []string{"127.0.0.1:53"}
}

func withPorts(servers []string) []string {
	var out []string
	for _, s := range servers {
		if s == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(s); err != nil {
			s = net.JoinHostPort(s, "53")
		}
		out = append(out, s)
		if len(out) == maxDNSServers {
			break
		}
	}
	return out
}

// exchange sends one DNS query to server through the egress and returns the answer that carries the query's id and comes from
// that server. It gives up after dnsTimeout.
func exchange(ctx context.Context, out engine.Egress, server string, query []byte) ([]byte, error) {
	c, err := out.UDP(server)
	if err != nil {
		return nil, err
	}
	defer c.Close() // also ends the reader below
	want, _ := netip.ParseAddrPort(server)
	type result struct {
		answer []byte
		err    error
	}
	done := make(chan result, 1)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := c.ReadFrom(buf)
			if err != nil {
				done <- result{err: err}
				return
			}
			if n < 12 || buf[0] != query[0] || buf[1] != query[1] {
				continue
			}
			if got, err := netip.ParseAddrPort(from); err == nil && want.IsValid() && got != want {
				continue // an answer from somewhere else
			}
			done <- result{answer: append([]byte(nil), buf[:n]...)}
			return
		}
	}()
	if _, err := c.WriteTo(query, server); err != nil {
		return nil, err
	}
	timer := time.NewTimer(dnsTimeout)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.answer, r.err
	case <-timer.C:
		return nil, errors.New("the resolver did not answer")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
