package resolver

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func testQuery(t *testing.T, id uint16) []byte {
	t.Helper()
	q := new(dns.Msg)
	q.SetQuestion("example.test.", dns.TypeA)
	q.Id = id
	b, e := q.Pack()
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func unpack(t *testing.T, b []byte) *dns.Msg {
	t.Helper()
	m := new(dns.Msg)
	if e := m.Unpack(b); e != nil {
		t.Fatal(e)
	}
	return m
}
func answer(q *dns.Msg, ttl uint32) *dns.Msg {
	m := new(dns.Msg)
	m.SetReply(q)
	m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: ttl}, A: net.ParseIP("192.0.2.1")}}
	return m
}
func server(t *testing.T, handler dns.Handler) string {
	t.Helper()
	var l net.Listener
	var p net.PacketConn
	var e error
	// TCP first: Windows reserves TCP port ranges (Hyper-V) that the UDP ephemeral allocator does not avoid.
	for i := 0; i < 64; i++ {
		l, e = net.Listen("tcp", "127.0.0.1:0")
		if e != nil {
			continue
		}
		p, e = net.ListenPacket("udp", l.Addr().String())
		if e == nil {
			break
		}
		l.Close()
	}
	if e != nil {
		t.Fatal(e)
	}
	a := &dns.Server{Listener: l, Handler: handler}
	b := &dns.Server{PacketConn: p, Handler: handler}
	go a.ActivateAndServe()
	go b.ActivateAndServe()
	t.Cleanup(func() { a.Shutdown(); b.Shutdown() })
	return l.Addr().String()
}
func TestCoalesceAndIDAndECS(t *testing.T) {
	var count atomic.Int32
	var observed atomic.Uint32
	var ecs atomic.Bool
	addr := server(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		count.Add(1)
		observed.Store(uint32(q.Id))
		if o := q.IsEdns0(); o != nil {
			for _, v := range o.Option {
				if v.Option() == dns.EDNS0SUBNET {
					ecs.Store(true)
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
		w.WriteMsg(answer(q, 60))
	}))
	r := New(Options{Upstreams: []string{addr}, CacheBytes: 65536})
	q := unpack(t, testQuery(t, 123))
	q.SetEdns0(1232, false)
	q.IsEdns0().Option = append(q.IsEdns0().Option, &dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 24, Address: net.ParseIP("192.0.2.1")})
	b, _ := q.Pack()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m := unpack(t, r.Exchange(context.Background(), b, "client"))
			if m.Id != 123 || len(m.Answer) != 1 {
				t.Errorf("bad answer: %v", m)
			}
		}()
	}
	wg.Wait()
	if count.Load() != 1 || observed.Load() == 123 || ecs.Load() {
		t.Fatalf("count=%d id=%d ecs=%v", count.Load(), observed.Load(), ecs.Load())
	}
}
func TestSuspiciousUDP(t *testing.T) {
	var calls atomic.Int32
	addr := server(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		if _, ok := w.RemoteAddr().(*net.UDPAddr); ok {
			m := new(dns.Msg)
			m.SetRcode(q, dns.RcodeNameError)
			w.WriteMsg(m)
		} else {
			w.WriteMsg(answer(q, 60))
		}
	}))
	dial := func(ctx context.Context, n, a string) (net.Conn, error) {
		if n == "tcp" && calls.Add(1) == 1 {
			return nil, errors.New("first TCP fails")
		}
		return (&net.Dialer{}).DialContext(ctx, n, a)
	}
	r := New(Options{Upstreams: []string{addr}, Dial: dial})
	m := unpack(t, r.Exchange(context.Background(), testQuery(t, 1), "a"))
	if m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1 || calls.Load() != 2 {
		t.Fatalf("forged answer accepted: %v calls %d", m, calls.Load())
	}
}
func TestStaleAndTTL(t *testing.T) {
	var down atomic.Bool
	addr := server(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		if !down.Load() {
			w.WriteMsg(answer(q, 1))
		}
	}))
	r := New(Options{Upstreams: []string{addr}, CacheBytes: 65536})
	q := testQuery(t, 1)
	if m := unpack(t, r.Exchange(context.Background(), q, "a")); len(m.Answer) != 1 {
		t.Fatal(m)
	}
	down.Store(true)
	time.Sleep(1100 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	m := unpack(t, r.Exchange(ctx, q, "a"))
	if len(m.Answer) != 1 || m.Answer[0].Header().Ttl != 30 || r.Stats().StaleServed != 1 {
		t.Fatal(m)
	}
}
func TestCacheTTLAndBounds(t *testing.T) {
	r := New(Options{CacheBytes: 8192})
	q := unpack(t, testQuery(t, 1))
	k := cacheKey(q)
	m := answer(q, 999999)
	r.put(k, m)
	got, state := r.get(k)
	if state != 1 || got.Answer[0].Header().Ttl > 86400 {
		t.Fatal(got, state)
	}
	m.Answer[0].Header().Ttl = 0
	r.put(k, m)
	n := new(dns.Msg)
	n.SetRcode(q, dns.RcodeNameError)
	n.Ns = []dns.RR{&dns.SOA{Hdr: dns.RR_Header{Name: "test.", Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: 100}, Ns: "ns.test.", Mbox: "host.test.", Minttl: 2}}
	r.put(k, n)
	got, state = r.get(k)
	if state != 1 || got.Ns[0].Header().Ttl > 2 {
		t.Fatal(got, state)
	}
	sh := &r.shards[int(k[0])%len(r.shards)]
	sh.Lock()
	stored := sh.items[k].Value.(*entry)
	stored.expires = time.Now().Add(-3 * time.Second)
	sh.Unlock()
	if _, state = r.get(k); state != 2 {
		t.Fatalf("negative entry did not expire: %d", state)
	}
	for i := 0; i < 1000; i++ {
		q.Question[0].Name = string(rune('a'+i%26)) + strings.Repeat("x", i%60) + ".test."
		r.put(cacheKey(q), answer(q, 100))
	}
	total := 0
	for i := range r.shards {
		total += r.shards[i].size
	}
	if total > 8192 {
		t.Fatal(total)
	}
}
func TestPanicAndRate(t *testing.T) {
	r := New(Options{Upstreams: []string{"127.0.0.1:53"}, Dial: func(context.Context, string, string) (net.Conn, error) { panic("test") }})
	q := testQuery(t, 1)
	m := unpack(t, r.Exchange(context.Background(), q, "a"))
	if m.Rcode != dns.RcodeServerFailure || r.Stats().Panics != 1 {
		t.Fatal(m, r.Stats())
	}
	// Empty upstreams now mean recursion; use a dial that fails at once so this
	// stays a test of the token bucket rather than of the network.
	r = New(Options{Upstreams: []string{"127.0.0.1:53"}, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("down")
	}})
	for i := 0; i < 200; i++ {
		m = unpack(t, r.Exchange(context.Background(), q, "a"))
		if m.Rcode == dns.RcodeRefused {
			t.Fatal(i)
		}
	}
	if m = unpack(t, r.Exchange(context.Background(), q, "a")); m.Rcode != dns.RcodeRefused {
		t.Fatal(m)
	}
}
func TestTruncate(t *testing.T) {
	addr := server(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(q)
		for i := 0; i < 20; i++ {
			m.Answer = append(m.Answer, &dns.TXT{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 60}, Txt: []string{strings.Repeat("x", 100)}})
		}
		w.WriteMsg(m)
	}))
	r := New(Options{Upstreams: []string{addr}})
	q := testQuery(t, 1)
	b := r.Exchange(context.Background(), q, "a")
	if len(b) > 512 || !unpack(t, b).Truncated {
		t.Fatal(len(b))
	}
	if unpack(t, r.ExchangeTCP(context.Background(), q, "a")).Truncated {
		t.Fatal("TCP truncated")
	}
}
func cert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IsCA: true, BasicConstraintsValid: true}
	der, e := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	c, e := tls.X509KeyPair(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	if e != nil {
		t.Fatal(e)
	}
	pool := x509.NewCertPool()
	p, _ := x509.ParseCertificate(der)
	pool.AddCert(p)
	return c, pool
}
func TestEncrypted(t *testing.T) {
	c, pool := cert(t)
	h := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) { w.WriteMsg(answer(q, 60)) })
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	s := &dns.Server{Listener: tls.NewListener(l, &tls.Config{Certificates: []tls.Certificate{c}}), Net: "tcp-tls", Handler: h}
	go s.ActivateAndServe()
	defer s.Shutdown()
	dial := func(ctx context.Context, n, a string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, n, l.Addr().String())
	}
	r := New(Options{Upstreams: []string{"127.0.0.1:853"}, Dial: dial, RootCAs: pool})
	if m := unpack(t, r.Exchange(context.Background(), testQuery(t, 1), "a")); len(m.Answer) != 1 {
		t.Fatal(m)
	}
	web := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "POST" || req.Header.Get("Content-Type") != "application/dns-message" {
			t.Error("bad request")
		}
		q := new(dns.Msg)
		buf := make([]byte, 65535)
		n, _ := req.Body.Read(buf)
		if q.Unpack(buf[:n]) != nil {
			t.Error("bad query")
			return
		}
		b, _ := answer(q, 60).Pack()
		w.Write(b)
	}))
	web.TLS = &tls.Config{Certificates: []tls.Certificate{c}}
	web.EnableHTTP2 = true
	web.StartTLS()
	defer web.Close()
	r = New(Options{Upstreams: []string{web.URL + "/dns-query"}, RootCAs: pool})
	if m := unpack(t, r.Exchange(context.Background(), testQuery(t, 1), "a")); len(m.Answer) != 1 {
		t.Fatal(m)
	}
}

func TestStaleAfterTimeoutRefreshes(t *testing.T) {
	old := staleAfter
	staleAfter = 200 * time.Millisecond
	t.Cleanup(func() { staleAfter = old })
	started := make(chan struct{}, 1)
	addr := server(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		started <- struct{}{}
		time.Sleep(time.Second)
		m := answer(q, 60)
		m.Answer[0].(*dns.A).A = net.ParseIP("192.0.2.2")
		w.WriteMsg(m)
	}))
	r := New(Options{Upstreams: []string{addr}, CacheBytes: 65536})
	q := unpack(t, testQuery(t, 1))
	k := cacheKey(q)
	r.put(k, answer(q, 60))
	s := &r.shards[int(k[0])%len(r.shards)]
	s.Lock()
	s.items[k].Value.(*entry).expires = time.Now().Add(-time.Second)
	s.Unlock()
	start := time.Now()
	m := unpack(t, r.Exchange(context.Background(), pack(q), "client"))
	if elapsed := time.Since(start); elapsed < 150*time.Millisecond || elapsed > time.Second {
		t.Fatalf("stale response took %v", elapsed)
	}
	if len(m.Answer) != 1 || m.Answer[0].Header().Ttl != 30 || !m.Answer[0].(*dns.A).A.Equal(net.ParseIP("192.0.2.1")) {
		t.Fatalf("wrong stale answer: %v", m)
	}
	<-started
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		m, state := r.get(k)
		if state == 1 && m.Answer[0].(*dns.A).A.Equal(net.ParseIP("192.0.2.2")) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("background resolve did not refresh cache")
}

func TestCancelledLeaderDoesNotCancelWaiter(t *testing.T) {
	started := make(chan struct{}, 1)
	addr := server(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		started <- struct{}{}
		time.Sleep(500 * time.Millisecond)
		w.WriteMsg(answer(q, 60))
	}))
	r := New(Options{Upstreams: []string{addr}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.Exchange(ctx, testQuery(t, 1), "a") }()
	<-started
	time.AfterFunc(50*time.Millisecond, cancel)
	m := unpack(t, r.Exchange(context.Background(), testQuery(t, 2), "b"))
	<-done
	if m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1 {
		t.Fatalf("waiter failed: %v", m)
	}
}

func TestUDPInvalidIDSkipped(t *testing.T) {
	p, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	go func() {
		buf := make([]byte, 65535)
		n, peer, err := p.ReadFrom(buf)
		if err != nil {
			return
		}
		q := new(dns.Msg)
		if q.Unpack(buf[:n]) != nil {
			return
		}
		m := answer(q, 60)
		m.Id++
		p.WriteTo(pack(m), peer)
		m.Id = q.Id
		m.Answer[0].(*dns.A).A = net.ParseIP("192.0.2.2")
		p.WriteTo(pack(m), peer)
	}()
	r := New(Options{Upstreams: []string{p.LocalAddr().String()}, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		if network == "tcp" {
			return nil, errors.New("TCP refused")
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}})
	m := unpack(t, r.Exchange(context.Background(), testQuery(t, 1), "client"))
	if m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1 || !m.Answer[0].(*dns.A).A.Equal(net.ParseIP("192.0.2.2")) {
		t.Fatalf("wrong UDP answer: %v", m)
	}
}

func TestClientOPT(t *testing.T) {
	addr := server(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := answer(q, 60)
		m.SetEdns0(4096, false)
		m.IsEdns0().Option = append(m.IsEdns0().Option, &dns.EDNS0_NSID{Code: dns.EDNS0NSID, Nsid: "abcd"})
		w.WriteMsg(m)
	}))
	r := New(Options{Upstreams: []string{addr}})
	for _, edns := range []bool{false, true} {
		q := unpack(t, testQuery(t, 1))
		if edns {
			q.SetEdns0(4096, true)
		}
		m := unpack(t, r.ExchangeTCP(context.Background(), pack(q), "client"))
		if m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1 {
			t.Fatalf("bad answer: %v", m)
		}
		count := 0
		for _, rr := range m.Extra {
			if o, ok := rr.(*dns.OPT); ok {
				count++
				if !edns || o.UDPSize() != 1232 || !o.Do() || len(o.Option) != 0 {
					t.Fatalf("bad OPT: %v", o)
				}
			}
		}
		if (edns && count != 1) || (!edns && count != 0) {
			t.Fatalf("edns=%v OPT count=%d", edns, count)
		}
	}
}

func TestInternalLookupsNotRateLimited(t *testing.T) {
	addr := server(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) { w.WriteMsg(answer(q, 60)) }))
	r := New(Options{Upstreams: []string{addr}, CacheBytes: 65536})
	for i := 0; i < 300; i++ {
		ips, err := r.LookupIP(context.Background(), "example.test")
		if err != nil || len(ips) == 0 {
			t.Fatalf("lookup %d: %v %v", i, ips, err)
		}
	}
}

func TestNotifyNotImplemented(t *testing.T) {
	q := unpack(t, testQuery(t, 1))
	q.Opcode = dns.OpcodeNotify
	m := unpack(t, New(Options{}).Exchange(context.Background(), pack(q), "client"))
	if m.Rcode != dns.RcodeNotImplemented {
		t.Fatalf("NOTIFY: %v", m)
	}
}

func TestAttemptTimeout(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, e := l.Accept()
		if e == nil {
			defer c.Close()
			b := make([]byte, 1024)
			for {
				if _, e = c.Read(b); e != nil {
					return
				}
			}
		}
	}()
	good := server(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) { w.WriteMsg(answer(q, 60)) }))
	r := New(Options{Upstreams: []string{l.Addr().String(), good}})
	start := time.Now()
	m := unpack(t, r.Exchange(context.Background(), testQuery(t, 1), ""))
	if len(m.Answer) != 1 || time.Since(start) > 4*time.Second {
		t.Fatalf("answer=%v elapsed=%v", m, time.Since(start))
	}
}

func TestUpstreamQueryShape(t *testing.T) {
	addr := server(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		if !q.RecursionDesired || q.IsEdns0() == nil || q.IsEdns0().UDPSize() != 1232 || !q.IsEdns0().Do() {
			t.Error("wrong upstream query", q)
		}
		w.WriteMsg(answer(q, 60))
	}))
	q := unpack(t, testQuery(t, 1))
	q.RecursionDesired = false
	q.SetEdns0(4096, true)
	m := unpack(t, New(Options{Upstreams: []string{addr}}).ExchangeTCP(context.Background(), pack(q), ""))
	if len(m.Answer) != 1 {
		t.Fatal(m)
	}
}

func TestLargeUDPAnswer(t *testing.T) {
	p, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &dns.Server{PacketConn: p, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(q)
		for i := 0; i < 4; i++ {
			m.Answer = append(m.Answer, &dns.TXT{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 60}, Txt: []string{strings.Repeat("x", 210)}})
		}
		w.WriteMsg(m)
	})}
	go s.ActivateAndServe()
	defer s.Shutdown()
	q := unpack(t, testQuery(t, 1))
	q.SetEdns0(4096, false)
	m := unpack(t, New(Options{Upstreams: []string{p.LocalAddr().String()}}).ExchangeTCP(context.Background(), pack(q), ""))
	if len(m.Answer) != 4 || m.Truncated {
		t.Fatal(m)
	}
}

func TestDoHRedirect(t *testing.T) {
	c, pool := cert(t)
	var followed atomic.Bool
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/redirect" {
			http.Redirect(w, req, "/target", http.StatusTemporaryRedirect)
			return
		}
		followed.Store(true)
		q := new(dns.Msg)
		b := make([]byte, 65535)
		n, _ := req.Body.Read(b)
		if q.Unpack(b[:n]) == nil {
			w.Write(pack(answer(q, 60)))
		}
	}))
	s.TLS = &tls.Config{Certificates: []tls.Certificate{c}}
	s.StartTLS()
	defer s.Close()
	m := unpack(t, New(Options{Upstreams: []string{s.URL + "/redirect"}, RootCAs: pool}).Exchange(context.Background(), testQuery(t, 1), ""))
	if m.Rcode != dns.RcodeServerFailure || followed.Load() {
		t.Fatal(m, followed.Load())
	}
}

func TestPrefetchOnce(t *testing.T) {
	var count atomic.Int32
	addr := server(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) { count.Add(1); w.WriteMsg(response(q, dns.RcodeServerFailure)) }))
	r := New(Options{Upstreams: []string{addr}, CacheBytes: 65536})
	q := unpack(t, testQuery(t, 1))
	k := cacheKey(q)
	r.put(k, answer(q, 1))
	sh := &r.shards[int(k[0])%len(r.shards)]
	sh.Lock()
	sh.items[k].Value.(*entry).expires = time.Now().Add(800 * time.Millisecond)
	sh.Unlock()
	for i := 0; i < 100; i++ {
		r.Exchange(context.Background(), pack(q), "")
		time.Sleep(2 * time.Millisecond)
	}
	if count.Load() != 1 {
		t.Fatal(count.Load())
	}
}

func TestLeaderRechecksCache(t *testing.T) {
	r := New(Options{CacheBytes: 65536})
	q := unpack(t, testQuery(t, 1))
	k := cacheKey(q)
	r.put(k, answer(q, 60))
	b, err := r.resolve(context.Background(), k, q, false)
	if err != nil || len(unpack(t, b).Answer) != 1 {
		t.Fatal(err)
	}
}

func TestQuestionCaseFold(t *testing.T) {
	addr := server(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := answer(q, 60)
		m.Question[0].Name = strings.ToLower(m.Question[0].Name)
		w.WriteMsg(m)
	}))
	q := unpack(t, testQuery(t, 1))
	q.Question[0].Name = "ExAmPlE.test."
	m := unpack(t, New(Options{Upstreams: []string{addr}}).Exchange(context.Background(), pack(q), ""))
	if len(m.Answer) != 1 {
		t.Fatal(m)
	}
}

func TestClientFlags(t *testing.T) {
	addr := server(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := answer(q, 60)
		m.Authoritative = true
		m.RecursionAvailable = false
		m.AuthenticatedData = true
		w.WriteMsg(m)
	}))
	for _, mode := range []string{"none", "do", "ad"} {
		q := unpack(t, testQuery(t, 1))
		if mode == "do" {
			q.SetEdns0(1232, true)
		}
		q.AuthenticatedData = mode == "ad"
		m := unpack(t, New(Options{Upstreams: []string{addr}}).Exchange(context.Background(), pack(q), ""))
		if m.Authoritative || !m.RecursionAvailable || m.AuthenticatedData != (mode != "none") {
			t.Fatal(mode, m)
		}
	}
}

func TestErrorRepliesOPT(t *testing.T) {
	r := New(Options{})
	q := unpack(t, testQuery(t, 1))
	q.SetEdns0(4096, true)
	q.Opcode = dns.OpcodeNotify
	m := unpack(t, r.Exchange(context.Background(), pack(q), ""))
	if m.Rcode != dns.RcodeNotImplemented || m.IsEdns0() == nil || m.IsEdns0().UDPSize() != 1232 || !m.IsEdns0().Do() {
		t.Fatal(m)
	}
	for i := 0; i < 200; i++ {
		r.allow("client")
	}
	q.Opcode = dns.OpcodeQuery
	m = unpack(t, r.Exchange(context.Background(), pack(q), "client"))
	if m.Rcode != dns.RcodeRefused || m.IsEdns0() == nil || m.IsEdns0().UDPSize() != 1232 || !m.IsEdns0().Do() {
		t.Fatal(m)
	}
}

func TestNegativeCNAMETTL(t *testing.T) {
	r := New(Options{CacheBytes: 65536})
	q := unpack(t, testQuery(t, 1))
	m := new(dns.Msg)
	m.SetReply(q)
	m.Answer = []dns.RR{&dns.CNAME{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeCNAME, Class: dns.ClassINET, Ttl: 86400}, Target: "other.test."}}
	m.Ns = []dns.RR{&dns.SOA{Hdr: dns.RR_Header{Name: "test.", Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: 120}, Ns: "ns.test.", Mbox: "host.test.", Minttl: 60}}
	k := cacheKey(q)
	r.put(k, m)
	sh := &r.shards[int(k[0])%len(r.shards)]
	sh.Lock()
	defer sh.Unlock()
	e := sh.items[k]
	if e == nil || e.Value.(*entry).ttl != 60*time.Second {
		t.Fatal(e)
	}
}

func TestMalformedConsumesRateLimit(t *testing.T) {
	r := New(Options{})
	for i := 0; i < 300; i++ {
		r.Exchange(context.Background(), []byte{1, 2, 3}, "client")
	}
	m := unpack(t, r.Exchange(context.Background(), testQuery(t, 1), "client"))
	if m.Rcode != dns.RcodeRefused {
		t.Fatal(m)
	}
}
