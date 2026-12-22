package egress

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/apernet/hysteria/extras/v2/outbounds"
	"golang.org/x/net/dns/dnsmessage"
)

func testDNSMessage(t *testing.T, code dnsmessage.RCode) dnsmessage.Message {
	t.Helper()
	name, err := dnsmessage.NewName("example.test.")
	if err != nil {
		t.Fatal(err)
	}
	return dnsmessage.Message{Header: dnsmessage.Header{ID: 1234, Response: true, RCode: code, RecursionDesired: true, CheckingDisabled: true}, Questions: []dnsmessage.Question{{Name: name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
}
func mustDNSPack(t *testing.T, m dnsmessage.Message) []byte {
	t.Helper()
	b, e := m.Pack()
	if e != nil {
		t.Fatal(e)
	}
	return b
}

func clearDNSDown() {
	tcpDNSDown.Lock()
	clear(tcpDNSDown.entries)
	tcpDNSDown.Unlock()
}
func testDNSQuery(t *testing.T) []byte {
	m := testDNSMessage(t, 0)
	m.Response = false
	return mustDNSPack(t, m)
}

func TestUDPConfirmNXDOMAIN(t *testing.T) {
	for _, tc := range []struct {
		name     string
		code     dnsmessage.RCode
		mode     string
		large    bool
		small    bool
		opt      bool
		optSmall bool
		wrong    bool
	}{
		{name: "success"}, {name: "nxdomain", code: dnsmessage.RCodeNameError}, {name: "servfail", code: dnsmessage.RCodeServerFailure}, {name: "refused", mode: "refused"}, {name: "timeout", mode: "timeout"}, {name: "large", large: true}, {name: "small buffer", small: true}, {name: "EDNS large", large: true, opt: true}, {name: "EDNS truncated", large: true, opt: true, optSmall: true}, {name: "wrong TCP question", wrong: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearDNSDown()
			udp, err := net.ListenPacket("udp4", dnsTestAddr())
			if err != nil {
				t.Skipf("loopback port 53 unavailable: %v", err)
			}
			defer udp.Close()
			var ln net.Listener
			if tc.mode != "refused" {
				ln, err = net.Listen("tcp4", dnsTestAddr())
				if err != nil {
					t.Skipf("loopback TCP port 53 unavailable: %v", err)
				}
				defer ln.Close()
			}
			original := mustDNSPack(t, testDNSMessage(t, dnsmessage.RCodeNameError))
			go func() {
				b := make([]byte, 2048)
				_, a, e := udp.ReadFrom(b)
				if e == nil {
					udp.WriteTo(original, a)
				}
			}()
			gotQuery := make(chan dnsmessage.Message, 1)
			if ln != nil {
				go func() {
					conn, e := ln.Accept()
					if e != nil {
						return
					}
					defer conn.Close()
					if tc.mode == "timeout" {
						<-time.After(1500 * time.Millisecond)
						return
					}
					var size [2]byte
					if _, e = io.ReadFull(conn, size[:]); e != nil {
						return
					}
					q := make([]byte, binary.BigEndian.Uint16(size[:]))
					if _, e = io.ReadFull(conn, q); e != nil {
						return
					}
					var m dnsmessage.Message
					if m.Unpack(q) != nil {
						return
					}
					gotQuery <- m
					m.Response = true
					m.RCode = tc.code
					if tc.wrong {
						m.Questions[0].Name = dnsmessage.MustNewName("other.test.")
					}
					if tc.small {
						m.Answers = append(m.Answers, dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}, Body: &dnsmessage.AResource{A: [4]byte{1, 2, 3, 4}}})
					}
					if tc.large {
						for i := 0; i < 100; i++ {
							m.Answers = append(m.Answers, dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}, Body: &dnsmessage.AResource{A: [4]byte{1, 2, 3, 4}}})
						}
					}
					ans, e := m.Pack()
					if e != nil {
						return
					}
					binary.BigEndian.PutUint16(size[:], uint16(len(ans)))
					conn.Write(append(size[:], ans...))
				}()
			}
			out := New(nil, AllowPrivate())
			other := New(nil, AllowPrivate())
			markTCPDNSDown(tcpDNSKey{other.ad.PluggableOutbound.(*stage), dnsTestAddr()})
			c, err := out.UDP(dnsTestAddr())
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			query := testDNSQuery(t)
			if tc.opt {
				var m dnsmessage.Message
				_ = m.Unpack(query)
				m.Additionals = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName("."), Type: dnsmessage.TypeOPT, Class: 4096, TTL: 0x8000}, Body: &dnsmessage.OPTResource{}}}
				if tc.optSmall {
					m.Additionals[0].Header.Class = 512
				}
				query = mustDNSPack(t, m)
			}
			if _, err = c.WriteTo(query, dnsTestAddr()); err != nil {
				t.Fatal(err)
			}
			size := 4096
			if tc.small {
				size = len(original)
			}
			b := make([]byte, size)
			start := time.Now()
			n, _, err := c.ReadFrom(b)
			if err != nil {
				t.Fatal(err)
			}
			if time.Since(start) > 1400*time.Millisecond {
				t.Fatal("check exceeded budget")
			}
			b = b[:n]
			if tc.mode != "" || tc.code != 0 || tc.wrong {
				if tc.mode != "" { // the mark follows the probe, in the background
					key := tcpDNSKey{out.ad.PluggableOutbound.(*stage), dnsTestAddr()}
					for deadline := time.Now().Add(3 * time.Second); !tcpDNSIsDown(key); time.Sleep(20 * time.Millisecond) {
						if time.Now().After(deadline) {
							t.Fatal("failure not cached")
						}
					}
				}
				if !bytes.Equal(b, original) {
					t.Fatal("original response changed")
				}
				return
			}
			var m dnsmessage.Message
			if err = m.Unpack(b); err != nil {
				t.Fatal(err)
			}
			if m.ID != 1234 || m.RCode != dnsmessage.RCodeSuccess || m.Truncated != ((tc.large && (!tc.opt || tc.optSmall)) || tc.small) {
				t.Fatalf("response: %+v", m.Header)
			}
			q := <-gotQuery
			if tc.opt && (len(q.Additionals) != 1 || q.Additionals[0].Header.TTL&0x8000 == 0 || (!tc.optSmall && (len(m.Answers) != 100 || len(b) <= 1232)) || (tc.optSmall && (len(m.Additionals) != 1 || m.Additionals[0].Header.Type != dnsmessage.TypeOPT))) {
				t.Fatal("EDNS query or full answer lost")
			}
			if q.Response || !q.RecursionDesired || !q.CheckingDisabled || q.ID != 1234 {
				t.Fatalf("query: %+v", q.Header)
			}
		})
	}
}

func TestUDPNoRetryOtherPort(t *testing.T) {
	var pc net.PacketConn
	var ln net.Listener
	for try := 0; ln == nil; try++ { // a port that is free for UDP can be taken for TCP
		var err error
		if pc, err = net.ListenPacket("udp4", "127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		if ln, err = net.Listen("tcp4", pc.LocalAddr().String()); err != nil {
			pc.Close()
			if try == 20 {
				t.Fatal(err)
			}
		}
	}
	defer pc.Close()
	defer ln.Close()
	accepted := make(chan struct{}, 1)
	go func() {
		conn, e := ln.Accept()
		if e == nil {
			accepted <- struct{}{}
			conn.Close()
		}
	}()
	original := mustDNSPack(t, testDNSMessage(t, dnsmessage.RCodeNameError))
	go func() {
		b := make([]byte, 128)
		_, a, e := pc.ReadFrom(b)
		if e == nil {
			pc.WriteTo(original, a)
		}
	}()
	out := New(nil, AllowPrivate())
	c, err := out.UDP(pc.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.WriteTo(testDNSQuery(t), pc.LocalAddr().String())
	b := make([]byte, 512)
	n, _, err := c.ReadFrom(b)
	if err != nil || !bytes.Equal(b[:n], original) {
		t.Fatalf("response %v", err)
	}
	select {
	case <-accepted:
		t.Fatal("unexpected TCP connection")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestUDPNoRetryNormal(t *testing.T) {
	udp, err := net.ListenPacket("udp4", dnsTestAddr())
	if err != nil {
		t.Skip(err)
	}
	defer udp.Close()
	ln, err := net.Listen("tcp4", dnsTestAddr())
	if err != nil {
		t.Skip(err)
	}
	defer ln.Close()

	original := mustDNSPack(t, testDNSMessage(t, dnsmessage.RCodeSuccess))
	go func() {
		b := make([]byte, 128)
		_, a, e := udp.ReadFrom(b)
		if e == nil {
			udp.WriteTo(original, a)
		}
	}()
	out := New(nil, AllowPrivate())
	c, err := out.UDP(dnsTestAddr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.WriteTo(testDNSQuery(t), dnsTestAddr())
	b := make([]byte, 512)
	n, _, err := c.ReadFrom(b)
	if err != nil || !bytes.Equal(b[:n], original) {
		t.Fatal("unexpected retry or response")
	}
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
	if conn, e := ln.Accept(); e == nil {
		conn.Close()
		t.Fatal("unexpected TCP connection")
	}
}

func TestUDPMalformedPassThrough(t *testing.T) {
	m := testDNSMessage(t, dnsmessage.RCodeNameError)
	m.Questions = append(m.Questions, m.Questions[0])
	queryMessage := testDNSMessage(t, dnsmessage.RCodeNameError)
	queryMessage.Response = false
	for name, original := range map[string][]byte{"two questions": mustDNSPack(t, m), "garbage": []byte("garbage"), "query": mustDNSPack(t, queryMessage)} {
		t.Run(name, func(t *testing.T) {
			pc, err := net.ListenPacket("udp4", dnsTestAddr())
			if err != nil {
				t.Skip(err)
			}
			defer pc.Close()
			ln, err := net.Listen("tcp4", dnsTestAddr())
			if err != nil {
				t.Skip(err)
			}
			defer ln.Close()
			go func() {
				b := make([]byte, 128)
				_, a, e := pc.ReadFrom(b)
				if e == nil {
					pc.WriteTo(original, a)
				}
			}()
			out := New(nil, AllowPrivate())
			c, err := out.UDP(dnsTestAddr())
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if _, err = c.WriteTo(testDNSQuery(t), dnsTestAddr()); err != nil {
				t.Fatal(err)
			}
			b := make([]byte, 512)
			n, _, err := c.ReadFrom(b)
			if err != nil || !bytes.Equal(b[:n], original) {
				t.Fatalf("response changed: %v", err)
			}
			ln.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
			if conn, e := ln.Accept(); e == nil {
				conn.Close()
				t.Fatal("unexpected TCP connection")
			}
		})
	}
}

// A resolver that failed over TCP is not asked over TCP again for a while: the forged-looking answer passes as it is,
// at once, even though TCP now answers.
func TestUDPSkipsTCPAfterFailure(t *testing.T) {
	clearDNSDown()
	t.Cleanup(clearDNSDown)

	udp, err := net.ListenPacket("udp4", dnsTestAddr())
	if err != nil {
		t.Skipf("loopback port 53 unavailable: %v", err)
	}
	defer udp.Close()
	ln, err := net.Listen("tcp4", dnsTestAddr())
	if err != nil {
		t.Skipf("loopback TCP port 53 unavailable: %v", err)
	}
	defer ln.Close()
	accepted := make(chan struct{}, 1)
	go func() {
		if c, e := ln.Accept(); e == nil {
			accepted <- struct{}{}
			c.Close()
		}
	}()
	original := mustDNSPack(t, testDNSMessage(t, dnsmessage.RCodeNameError))
	go func() {
		b := make([]byte, 2048)
		if _, a, e := udp.ReadFrom(b); e == nil {
			udp.WriteTo(original, a)
		}
	}()
	out := New(nil, AllowPrivate())
	markTCPDNSDown(tcpDNSKey{out.ad.PluggableOutbound.(*stage), dnsTestAddr()})
	c, err := out.UDP(dnsTestAddr())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.WriteTo(testDNSQuery(t), dnsTestAddr()); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 4096)
	n, _, err := c.ReadFrom(b)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b[:n], original) {
		t.Fatal("answer changed, want the original")
	}
	select {
	case <-accepted:
		t.Fatal("asked over TCP while the server is marked down")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestUDPUnmatchedQuery(t *testing.T) {
	for _, kind := range []string{"id", "question"} {
		t.Run(kind, func(t *testing.T) {
			udp, err := net.ListenPacket("udp4", dnsTestAddr())
			if err != nil {
				t.Skip(err)
			}
			defer udp.Close()
			ln, err := net.Listen("tcp4", dnsTestAddr())
			if err != nil {
				t.Skip(err)
			}
			defer ln.Close()
			response := testDNSMessage(t, dnsmessage.RCodeNameError)
			if kind == "id" {
				response.ID++
			}
			if kind == "question" {
				response.Questions[0].Name = dnsmessage.MustNewName("other.test.")
			}
			original := mustDNSPack(t, response)
			go func() {
				b := make([]byte, 512)
				_, a, e := udp.ReadFrom(b)
				if e == nil {
					udp.WriteTo(original, a)
				}
			}()
			out := New(nil, AllowPrivate())
			c, err := out.UDP(dnsTestAddr())
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if _, err = c.WriteTo(testDNSQuery(t), dnsTestAddr()); err != nil {
				t.Fatal(err)
			}
			b := make([]byte, 512)
			n, _, err := c.ReadFrom(b)
			if err != nil || !bytes.Equal(b[:n], original) {
				t.Fatal("response changed", err)
			}
			ln.(*net.TCPListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
			if conn, e := ln.Accept(); e == nil {
				conn.Close()
				t.Fatal("unexpected TCP connection")
			}
		})
	}
}

func TestTCPDNSCacheStageAndBounds(t *testing.T) {
	clearDNSDown()
	t.Cleanup(clearDNSDown)
	a, b := New(nil, AllowPrivate()).ad.PluggableOutbound.(*stage), New(nil, AllowPrivate()).ad.PluggableOutbound.(*stage)
	key := tcpDNSKey{a, dnsTestAddr()}
	markTCPDNSDown(key)
	if !tcpDNSIsDown(key) || tcpDNSIsDown(tcpDNSKey{b, key.server}) {
		t.Fatal("cache is not stage scoped")
	}
	tcpDNSDown.Lock()
	for i := 0; i < 1024; i++ {
		tcpDNSDown.entries[tcpDNSKey{a, fmt.Sprint(i)}] = time.Now().Add(-time.Second)
	}
	tcpDNSDown.Unlock()
	markTCPDNSDown(key)
	tcpDNSDown.Lock()
	n := len(tcpDNSDown.entries)
	tcpDNSDown.Unlock()
	if n != 1 {
		t.Fatalf("expired entries not removed: %d", n)
	}
	tcpDNSDown.Lock()
	for i := 0; i < 1024; i++ {
		tcpDNSDown.entries[tcpDNSKey{a, fmt.Sprint(i)}] = time.Now().Add(time.Hour)
	}
	tcpDNSDown.Unlock()
	markTCPDNSDown(key)
	tcpDNSDown.Lock()
	n = len(tcpDNSDown.entries)
	tcpDNSDown.Unlock()
	if n != 1 {
		t.Fatalf("full cache not reset: %d", n)
	}
}

// dnsTestAddr points the check at an unprivileged loopback port free for UDP and TCP, so the tests run without root
// (port 53 would make them skip on CI).
var dnsTestAddr = sync.OnceValue(func() string {
	for range 20 {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			continue
		}
		port := ln.Addr().(*net.TCPAddr).Port
		ln.Close()
		if pc, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
			pc.Close()
			dnsPort = uint16(port)
			return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		}
	}
	panic("no free loopback port for the DNS tests")
})

// Answered queries leave the table: after many ordinary answers on one session it is empty, so a later forged
// NXDOMAIN still finds its query and is checked.
func TestUDPAnsweredQueriesLeaveTheTable(t *testing.T) {
	addr := dnsTestAddr()
	udp, err := net.ListenPacket("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	go func() {
		b := make([]byte, 2048)
		for {
			n, a, e := udp.ReadFrom(b)
			if e != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(b[:n]) != nil {
				continue
			}
			m.Response = true
			if ans, e := m.Pack(); e == nil {
				udp.WriteTo(ans, a)
			}
		}
	}()
	st := New(nil, AllowPrivate()).ad.PluggableOutbound.(*stage)
	dst := func() *outbounds.AddrEx { return &outbounds.AddrEx{Host: "127.0.0.1", Port: dnsPort} }
	c, err := st.UDP(dst())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	uc, ok := c.(*udpConn)
	if !ok {
		t.Fatalf("stage.UDP returns %T, not *udpConn", c)
	}
	b := make([]byte, 4096)
	for i := range 2 * maxDNSQueries {
		m := testDNSMessage(t, dnsmessage.RCodeSuccess)
		m.Response, m.ID = false, uint16(i)
		if _, err = c.WriteTo(mustDNSPack(t, m), dst()); err != nil {
			t.Fatal(err)
		}
		if _, _, err = c.ReadFrom(b); err != nil {
			t.Fatal(err)
		}
	}
	uc.dnsMu.Lock()
	left := len(uc.dnsQueries)
	uc.dnsMu.Unlock()
	if left != 0 {
		t.Fatalf("%d answered queries still in the table", left)
	}
}

// Only what can be a DNS query is remembered: a longer datagram goes out but takes no room in the table, and the table
// of one session stays small.
func TestUDPQueryTableIsBounded(t *testing.T) {
	addr := dnsTestAddr()
	sink, err := net.ListenPacket("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	st := New(nil, AllowPrivate()).ad.PluggableOutbound.(*stage)
	dst := func() *outbounds.AddrEx { return &outbounds.AddrEx{Host: "127.0.0.1", Port: dnsPort} }
	c, err := st.UDP(dst())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	uc := c.(*udpConn)
	held := func() (n, bytes int) {
		uc.dnsMu.Lock()
		defer uc.dnsMu.Unlock()
		for _, q := range uc.dnsQueries {
			n, bytes = n+1, bytes+len(q.wire)
		}
		return
	}
	long := append(testDNSQuery(t), make([]byte, maxDNSQueryBytes)...)
	if _, err := c.WriteTo(long, dst()); err != nil {
		t.Fatal(err)
	}
	if n, _ := held(); n != 0 {
		t.Fatalf("a datagram of %d bytes is remembered", len(long))
	}
	full := append(testDNSQuery(t), make([]byte, maxDNSQueryBytes-len(testDNSQuery(t)))...)
	for i := range 4 * maxDNSQueries {
		full[0], full[1] = byte(i>>8), byte(i)
		if _, err := c.WriteTo(full, dst()); err != nil {
			t.Fatal(err)
		}
	}
	if n, bytes := held(); n == 0 || n > maxDNSQueries || bytes > 64<<10 {
		t.Fatalf("%d queries, %d bytes held for one session", n, bytes)
	}
}

// A name whose TCP answer never comes does not turn the check off: the resolver still answers the node's own question
// over TCP, so the next NXDOMAIN, of anyone, is checked.
func TestUDPSilentNameKeepsTCPCheckOn(t *testing.T) {
	clearDNSDown()
	t.Cleanup(clearDNSDown)
	addr := dnsTestAddr()
	udp, err := net.ListenPacket("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { // NXDOMAIN over UDP, for every name
		b := make([]byte, 2048)
		for {
			n, a, e := udp.ReadFrom(b)
			if e != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(b[:n]) != nil {
				continue
			}
			m.Response, m.RCode = true, dnsmessage.RCodeNameError
			if ans, e := m.Pack(); e == nil {
				udp.WriteTo(ans, a)
			}
		}
	}()
	probed := make(chan struct{}, 8)
	go func() { // over TCP: silence for silent.test., an answer for any other name
		for {
			conn, e := ln.Accept()
			if e != nil {
				return
			}
			go func() {
				defer conn.Close()
				var size [2]byte
				if _, e := io.ReadFull(conn, size[:]); e != nil {
					return
				}
				q := make([]byte, binary.BigEndian.Uint16(size[:]))
				if _, e := io.ReadFull(conn, q); e != nil {
					return
				}
				var m dnsmessage.Message
				if m.Unpack(q) != nil || len(m.Questions) != 1 {
					return
				}
				if m.Questions[0].Name.String() == "silent.test." {
					time.Sleep(2 * time.Second)
					return
				}
				m.Response = true
				ans, e := m.Pack()
				if e != nil {
					return
				}
				binary.BigEndian.PutUint16(size[:], uint16(len(ans)))
				conn.Write(append(size[:], ans...))
				if m.Questions[0].Name.String() == "." {
					probed <- struct{}{}
				}
			}()
		}
	}()
	out := New(nil, AllowPrivate())
	ask := func(name string) dnsmessage.RCode {
		t.Helper()
		c, err := out.UDP(addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		q := testDNSMessage(t, 0)
		q.Response = false
		q.Questions[0].Name = dnsmessage.MustNewName(name)
		if _, err = c.WriteTo(mustDNSPack(t, q), addr); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 4096)
		n, _, err := c.ReadFrom(b)
		var m dnsmessage.Message
		if err != nil || m.Unpack(b[:n]) != nil {
			t.Fatal("no answer", err)
		}
		return m.RCode
	}
	if code := ask("silent.test."); code != dnsmessage.RCodeNameError {
		t.Fatalf("silent name: %v", code)
	}
	select {
	case <-probed:
	case <-time.After(3 * time.Second):
		t.Log("no question of the node's own")
	}
	time.Sleep(100 * time.Millisecond)
	if code := ask("example.test."); code != dnsmessage.RCodeSuccess {
		t.Fatalf("the check is off after one silent name: %v", code)
	}
}
