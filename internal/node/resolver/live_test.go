package resolver

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// TestLiveRecursion resolves real names from the real roots. It needs an uncensored network with no DNS
// interception, so it runs only when RESOLVER_LIVE is set.
func TestLiveRecursion(t *testing.T) {
	if os.Getenv("RESOLVER_LIVE") == "" {
		t.Skip("set RESOLVER_LIVE=1 on a clean network")
	}
	r := New(Options{CacheBytes: 4 << 20})
	cases := []struct {
		name  string
		qtype uint16
		rcode int
	}{
		{"www.youtube.com", dns.TypeA, dns.RcodeSuccess},
		{"web.whatsapp.com", dns.TypeA, dns.RcodeSuccess},
		{"www.gosuslugi.ru", dns.TypeA, dns.RcodeSuccess},
		{"github.com", dns.TypeA, dns.RcodeSuccess},
		{"www.google.com", dns.TypeAAAA, dns.RcodeSuccess},
		{"www.bbc.co.uk", dns.TypeA, dns.RcodeSuccess},
		{"www.amazon.co.jp", dns.TypeA, dns.RcodeSuccess},
		{"cloudflare.com", dns.TypeMX, dns.RcodeSuccess},
		{"www.wikipedia.org", dns.TypeA, dns.RcodeSuccess},
		{"yandex.ru", dns.TypeA, dns.RcodeSuccess},
		{"this-name-does-not-exist-zz9.example.com", dns.TypeA, dns.RcodeNameError},
	}
	for _, c := range cases {
		q := new(dns.Msg)
		q.SetQuestion(dns.Fqdn(c.name), c.qtype)
		b, _ := q.Pack()
		start := time.Now()
		var m dns.Msg
		if err := m.Unpack(r.ExchangeTCP(context.Background(), b, "live")); err != nil {
			t.Fatal(err)
		}
		cold := time.Since(start)
		start = time.Now()
		r.ExchangeTCP(context.Background(), b, "live")
		t.Logf("%-42s %-5s rcode=%-8s answers=%d cold=%v warm=%v", c.name, dns.TypeToString[c.qtype], dns.RcodeToString[m.Rcode], len(m.Answer), cold.Round(time.Millisecond), time.Since(start).Round(time.Microsecond))
		if m.Rcode != c.rcode || (c.rcode == dns.RcodeSuccess && len(m.Answer) == 0) {
			t.Errorf("%s: rcode %s, %d answers", c.name, dns.RcodeToString[m.Rcode], len(m.Answer))
		}
	}
	t.Logf("%+v", r.Stats())
}
