package resolver

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"
	core "github.com/mistgate/mistgate-dns/resolver"

	"github.com/mistgate/mistgate/internal/node/engine"
)

type userEgress struct {
	fakeEgress
	user string
}

func (e *userEgress) ForUser(id string) engine.Egress { e.user = id; return e }

func TestNamesOffStandbyAndNoData(t *testing.T) {
	h := testResolver()
	h.on = func() bool { return false }
	if ips, known, on := h.Names("example.test", "alice"); on || known || ips != nil {
		t.Fatal(ips, known, on)
	}
	h.standby = func() bool { return true }
	if ips, known, on := h.Names("example.test", "alice"); on || known || ips != nil {
		t.Fatal(ips, known, on)
	}
	h.on = func() bool { return true }
	if ips, known, on := h.Names("example.test", "alice"); !on || !known || len(ips) != 0 {
		t.Fatal(ips, known, on)
	}
}

func TestWrapForUserPassesPerson(t *testing.T) {
	h := testResolver()
	for _, on := range []bool{true, false} { // off: it may be switched on during the session
		h.on = func() bool { return on }
		inner := new(userEgress)
		engine.ForUser(h.Wrap(inner), "alice")
		if inner.user != "alice" {
			t.Fatalf("on %v: the egress was told %q", on, inner.user)
		}
	}
}

func TestNamesAnswers(t *testing.T) {
	for _, tc := range []struct {
		name          string
		v4, v6        int // the answer codes
		addresses, ok bool
		want          string
	}{
		{"addresses", dns.RcodeSuccess, dns.RcodeSuccess, true, true, "[192.0.2.1 2001:db8::1]"},
		{"nxdomain", dns.RcodeNameError, dns.RcodeNameError, false, true, "[]"},
		{"nodata", dns.RcodeSuccess, dns.RcodeSuccess, false, true, "[]"},
		{"servfail", dns.RcodeServerFailure, dns.RcodeServerFailure, false, false, "[]"},
		{"IPv4 only failed", dns.RcodeServerFailure, dns.RcodeSuccess, true, false, "[2001:db8::1]"},
		{"IPv6 only failed", dns.RcodeSuccess, dns.RcodeServerFailure, true, true, "[192.0.2.1]"},
		{"IPv6 failed, no IPv4", dns.RcodeSuccess, dns.RcodeServerFailure, false, false, "[]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := testResolver()
			h.r = core.New(core.Options{Upstreams: []string{"192.0.2.1"}, Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
				a, b := net.Pipe()
				go func() {
					defer b.Close()
					var hdr [2]byte
					if _, err := io.ReadFull(b, hdr[:]); err != nil {
						return
					}
					q := make([]byte, binary.BigEndian.Uint16(hdr[:]))
					if _, err := io.ReadFull(b, q); err != nil {
						return
					}
					var req dns.Msg
					if req.Unpack(q) != nil {
						return
					}
					var reply dns.Msg
					reply.SetReply(&req)
					reply.Rcode = tc.v4
					if req.Question[0].Qtype == dns.TypeAAAA {
						reply.Rcode = tc.v6
					}
					if tc.addresses && reply.Rcode == dns.RcodeSuccess {
						if req.Question[0].Qtype == dns.TypeA {
							reply.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: req.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.ParseIP("192.0.2.1").To4()}}
						} else {
							reply.Answer = []dns.RR{&dns.AAAA{Hdr: dns.RR_Header{Name: req.Question[0].Name, Rrtype: dns.TypeAAAA, Class: dns.ClassINET, Ttl: 60}, AAAA: net.ParseIP("2001:db8::1")}}
						}
					}
					out, _ := reply.Pack()
					binary.BigEndian.PutUint16(hdr[:], uint16(len(out)))
					b.Write(append(hdr[:], out...))
				}()
				return a, nil
			}})
			h.counted = time.Now()
			h.SetBlocklist(blocklist(t, "example.test")) // for .54 only
			ips, ok, on := h.Names("example.test", "alice")
			if !on || ok != tc.ok || fmt.Sprint(ips) != tc.want {
				t.Fatalf("addresses %v, ok %v", ips, ok)
			}
		})
	}
}

// A person's names and DNS queries run dry together, and nobody else's do.
func TestNamesShareThePersonsLimit(t *testing.T) {
	h := testResolver()
	for range 150 { // two questions each, a bucket holds 200
		h.Names("example.com", "anna")
	}
	ask := flowTCP(t, engine.ForUser(h.Wrap(new(fakeEgress)), "anna"), magicAddr)
	refused := 0
	for range 50 {
		if rcodeOf(t, ask) == dns.RcodeRefused {
			refused++
		}
	}
	if refused == 0 {
		t.Error("the names of a person did not count in the limit")
	}
	if _, known, _ := h.Names("example.com", "boris"); !known {
		t.Error("another person was refused")
	}
}
