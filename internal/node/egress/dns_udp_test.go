package egress

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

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

func TestUDPConfirmNXDOMAIN(t *testing.T) {
	for _, tc := range []struct {
		name  string
		code  dnsmessage.RCode
		mode  string
		large bool
		small bool
	}{
		{name: "success"}, {name: "nxdomain", code: dnsmessage.RCodeNameError}, {name: "servfail", code: dnsmessage.RCodeServerFailure}, {name: "refused", mode: "refused"}, {name: "timeout", mode: "timeout"}, {name: "large", large: true}, {name: "small buffer", small: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tcpDNSDown.Clear()
			udp, err := net.ListenPacket("udp4", "127.0.0.1:53")
			if err != nil {
				t.Skipf("loopback port 53 unavailable: %v", err)
			}
			defer udp.Close()
			var ln net.Listener
			if tc.mode != "refused" {
				ln, err = net.Listen("tcp4", "127.0.0.1:53")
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
						<-time.After(2500 * time.Millisecond)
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
			c, err := out.UDP("127.0.0.1:53")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if _, err = c.WriteTo([]byte("query"), "127.0.0.1:53"); err != nil {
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
			if time.Since(start) > 2300*time.Millisecond {
				t.Fatal("check exceeded budget")
			}
			b = b[:n]
			if tc.mode != "" || tc.code != 0 {
				if !bytes.Equal(b, original) {
					t.Fatal("original response changed")
				}
				return
			}
			var m dnsmessage.Message
			if err = m.Unpack(b); err != nil {
				t.Fatal(err)
			}
			if m.ID != 1234 || m.RCode != dnsmessage.RCodeSuccess || m.Truncated != (tc.large || tc.small) {
				t.Fatalf("response: %+v", m.Header)
			}
			q := <-gotQuery
			if q.Response || !q.RecursionDesired || !q.CheckingDisabled || q.ID != 1234 {
				t.Fatalf("query: %+v", q.Header)
			}
		})
	}
}

func TestDNSRetryParsing(t *testing.T) {
	m := testDNSMessage(t, dnsmessage.RCodeNameError)
	opt := dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName("."), Type: dnsmessage.TypeOPT, Class: 1232, TTL: 0x8000}, Body: &dnsmessage.OPTResource{}}
	m.Additionals = []dnsmessage.Resource{opt}
	b := mustDNSPack(t, m)
	q, ok := dnsRetryQuery(b)
	if !ok {
		t.Fatal("valid NXDOMAIN rejected")
	}
	var decoded dnsmessage.Message
	if decoded.Unpack(q) != nil || len(decoded.Additionals) != 1 || decoded.Additionals[0].Header.TTL&0x8000 == 0 {
		t.Fatal("OPT DO lost")
	}
	for _, bad := range [][]byte{nil, []byte("garbage"), mustDNSPack(t, testDNSMessage(t, dnsmessage.RCodeSuccess))} {
		if _, ok := dnsRetryQuery(bad); ok {
			t.Fatal("invalid message accepted")
		}
	}
	m.Questions = append(m.Questions, m.Questions[0])
	if _, ok := dnsRetryQuery(mustDNSPack(t, m)); ok {
		t.Fatal("two questions accepted")
	}
}

func TestUDPNoRetryOtherPort(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	ln, err := net.Listen("tcp4", pc.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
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
	c.WriteTo([]byte("query"), pc.LocalAddr().String())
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
	udp, err := net.ListenPacket("udp4", "127.0.0.1:53")
	if err != nil {
		t.Skip(err)
	}
	defer udp.Close()
	ln, err := net.Listen("tcp4", "127.0.0.1:53")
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
	c, err := out.UDP("127.0.0.1:53")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.WriteTo([]byte("query"), "127.0.0.1:53")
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

func FuzzDNSRetryQuery(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("garbage"))
	m := dnsmessage.Message{Header: dnsmessage.Header{Response: true, RCode: dnsmessage.RCodeNameError}, Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("example.test."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
	b, _ := m.Pack()
	f.Add(b)
	f.Fuzz(func(t *testing.T, b []byte) {
		q, ok := dnsRetryQuery(b)
		if ok {
			var m dnsmessage.Message
			if m.Unpack(q) != nil || m.Response || len(m.Questions) != 1 {
				t.Fatal("invalid reconstructed query")
			}
		}
	})
}
func TestUDPMalformedPassThrough(t *testing.T) {
	m := testDNSMessage(t, dnsmessage.RCodeNameError)
	m.Questions = append(m.Questions, m.Questions[0])
	queryMessage := testDNSMessage(t, dnsmessage.RCodeNameError)
	queryMessage.Response = false
	for name, original := range map[string][]byte{"two questions": mustDNSPack(t, m), "garbage": []byte("garbage"), "query": mustDNSPack(t, queryMessage)} {
		t.Run(name, func(t *testing.T) {
			pc, err := net.ListenPacket("udp4", "127.0.0.1:53")
			if err != nil {
				t.Skip(err)
			}
			defer pc.Close()
			ln, err := net.Listen("tcp4", "127.0.0.1:53")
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
			c, err := out.UDP("127.0.0.1:53")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if _, err = c.WriteTo([]byte("query"), "127.0.0.1:53"); err != nil {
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
	tcpDNSDown.Clear()
	t.Cleanup(tcpDNSDown.Clear)
	tcpDNSDown.Store("127.0.0.1:53", time.Now().Add(time.Minute))
	udp, err := net.ListenPacket("udp4", "127.0.0.1:53")
	if err != nil {
		t.Skipf("loopback port 53 unavailable: %v", err)
	}
	defer udp.Close()
	ln, err := net.Listen("tcp4", "127.0.0.1:53")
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
	c, err := New(nil, AllowPrivate()).UDP("127.0.0.1:53")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.WriteTo([]byte("query"), "127.0.0.1:53"); err != nil {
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
