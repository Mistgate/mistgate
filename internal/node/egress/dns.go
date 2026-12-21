package egress

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// ExchangeTCP exchanges a length-prefixed DNS message through the supplied egress.
func ExchangeTCP(ctx context.Context, out interface {
	TCP(string) (net.Conn, error)
}, server string, query []byte) ([]byte, error) {
	if len(query) < 2 || len(query) > 65535 {
		return nil, errors.New("DNS query too large")
	}
	type result struct {
		answer []byte
		err    error
	}
	done := make(chan result, 1)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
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
