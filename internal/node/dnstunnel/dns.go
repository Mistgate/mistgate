package dnstunnel

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"time"

	"github.com/mistgate/mistgate/internal/node/engine"
	"golang.org/x/net/dns/dnsmessage"
)

const maxDNSServers = 3

// dnsServers are the node's resolvers (Env.DNS: the setting of the node or its default) as "host:port", the first few.
func (e *eng) dnsServers() []string {
	if e.dns == nil {
		return nil
	}
	var out []string
	for _, s := range e.dns() {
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

func exchangeTCP(ctx context.Context, out engine.Egress, server string, query []byte) ([]byte, error) {
	if len(query) > 65535 {
		return nil, errors.New("DNS query too large")
	}
	type result struct {
		answer []byte
		err    error
	}
	done := make(chan result, 1)
	ctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	go func() {
		c, err := out.TCP(server)
		if err != nil {
			done <- result{err: err}
			return
		}
		defer c.Close()
		deadline, _ := ctx.Deadline()
		c.SetDeadline(deadline)
		stop := context.AfterFunc(ctx, func() { c.Close() })
		defer stop()
		wire := make([]byte, 2+len(query))
		binary.BigEndian.PutUint16(wire, uint16(len(query)))
		copy(wire[2:], query)
		if _, err = io.Copy(c, bytes.NewReader(wire)); err != nil {
			done <- result{err: err}
			return
		}
		var size [2]byte
		if _, err = io.ReadFull(c, size[:]); err != nil {
			done <- result{err: err}
			return
		}
		answer := make([]byte, binary.BigEndian.Uint16(size[:]))
		if _, err = io.ReadFull(c, answer); err != nil {
			done <- result{err: err}
			return
		}
		var msg dnsmessage.Message
		if err = msg.Unpack(answer); err != nil || len(answer) < 2 || answer[0] != query[0] || answer[1] != query[1] || !msg.Header.Response {
			done <- result{err: errors.New("invalid DNS response")}
			return
		}
		done <- result{answer: answer}
	}()
	select {
	case r := <-done:
		return r.answer, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
