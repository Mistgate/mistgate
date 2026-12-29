//go:build !js

package subhost

import (
	"context"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestCAAParameterPolicy(t *testing.T) {
	for _, tt := range []struct {
		name, value, want string
	}{
		{"reordered and spaced", "letsencrypt.org\t; validationmethods\t= tls-alpn-01; accounturi = " + testAccount, "present"},
		{"account case differs", "letsencrypt.org; validationmethods=tls-alpn-01; accounturi=https://acme.test/acme/ACCT/1", "absent"},
		{"missing account", "letsencrypt.org; validationmethods=tls-alpn-01", "absent"},
		{"missing validation method", "letsencrypt.org; accounturi=" + testAccount, "absent"},
		{"extra validation method", reviewCAAValue + ",dns-01", "absent"},
		{"validation method case differs", "letsencrypt.org; accounturi=" + testAccount + "; validationmethods=TLS-ALPN-01", "absent"},
		{"duplicate account", reviewCAAValue + "; accounturi=" + testAccount, "absent"},
		{"duplicate validation methods", reviewCAAValue + "; validationmethods=tls-alpn-01", "absent"},
		{"unknown parameter", reviewCAAValue + "; extra=yes", "absent"},
		{"malformed trailing separator", reviewCAAValue + ";", "absent"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &Service{account: testAccount, caaCache: make(map[string]caaEntry), cfg: Config{
				Now: time.Now,
				CAA: func(context.Context, string) ([]string, bool, error) {
					return []string{tt.value}, true, nil
				},
			}}
			if _, got := s.caa(context.Background(), "sub.example.com"); got != tt.want {
				t.Fatalf("CAA status = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCAAResolvedPolicy(t *testing.T) {
	const domain, parent = "sub.example.com", "example.com."
	const fqdn, alias, target = domain + ".", "alias.example.net.", "target.example.net."
	caa := func(owner, tag, value string, flag uint8) *dns.CAA {
		return &dns.CAA{Hdr: dns.RR_Header{Name: owner, Rrtype: dns.TypeCAA, Class: dns.ClassINET}, Flag: flag, Tag: tag, Value: value}
	}
	cname := func(owner, to string) *dns.CNAME {
		return &dns.CNAME{Hdr: dns.RR_Header{Name: owner, Rrtype: dns.TypeCNAME, Class: dns.ClassINET}, Target: to}
	}
	parentPolicy := &dns.Msg{Answer: []dns.RR{caa(parent, "issue", reviewCAAValue, 0)}}
	policy := caa(fqdn, "issue", reviewCAAValue, 0)
	targetPolicy := caa(target, "ISSUE", reviewCAAValue, 128)
	for _, tt := range []struct {
		name    string
		answers map[string]*dns.Msg
		want    string
	}{
		{"complete CNAME chain", map[string]*dns.Msg{
			fqdn: {Answer: []dns.RR{targetPolicy, cname(alias, target), cname(fqdn, "Alias.EXAMPLE.NET."), caa(parent, "issue", "pki.goog", 0)}},
		}, "present"},
		{"alias-only reply", map[string]*dns.Msg{
			fqdn:   {Answer: []dns.RR{cname(fqdn, target), caa(parent, "issue", reviewCAAValue, 0)}},
			target: {Answer: []dns.RR{caa(target, "issue", "pki.goog", 0)}},
		}, "absent"},
		{"negative alias target inherits original parent", map[string]*dns.Msg{
			fqdn: {
				Answer: []dns.RR{cname(fqdn, target)},
				Ns:     []dns.RR{&dns.SOA{Hdr: dns.RR_Header{Name: "example.net.", Rrtype: dns.TypeSOA, Class: dns.ClassINET}}},
			},
			parent: parentPolicy,
		}, "present"},
		{"CNAME loop", map[string]*dns.Msg{fqdn: {Answer: []dns.RR{cname(fqdn, alias), cname(alias, fqdn)}}}, "unknown"},
		{"unknown critical tag stops inheritance", map[string]*dns.Msg{
			fqdn:   {Answer: []dns.RR{policy, caa(fqdn, "unknown", "value", 128)}},
			parent: parentPolicy,
		}, "absent"},
		{"legacy critical flag", map[string]*dns.Msg{
			fqdn: {Answer: []dns.RR{policy, caa(fqdn, "unknown", "value", 1)}},
		}, "absent"},
		{"reserved flag ignored", map[string]*dns.Msg{
			fqdn: {Answer: []dns.RR{policy, caa(fqdn, "unknown", "value", 2)}},
		}, "present"},
		{"issuewild does not grant exact-name issuance", map[string]*dns.Msg{
			fqdn: {Answer: []dns.RR{policy, caa(fqdn, "ISSUEWILD", "pki.goog", 128)}},
		}, "present"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &Service{account: testAccount, caaCache: make(map[string]caaEntry), cfg: Config{
				Now: time.Now,
				CAA: func(_ context.Context, name string) ([]string, bool, error) {
					return resolveCAA(name, func(owner string) (*dns.Msg, error) {
						r := tt.answers[owner]
						if r == nil {
							t.Fatalf("unexpected CAA query for %s", owner)
						}
						return r, nil
					})
				},
			}}
			if _, got := s.caa(context.Background(), domain); got != tt.want {
				t.Fatalf("CAA status = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLookupCAATransport(t *testing.T) {
	for _, tt := range []struct {
		name                          string
		wrongUDP, truncated, wrongTCP bool
		wantErr                       bool
	}{
		{name: "valid UDP answer", wrongTCP: true},
		{name: "UDP replies to an A question", wrongUDP: true},
		{name: "truncated UDP answer", truncated: true},
		{name: "both transports reply to an A question", wrongUDP: true, wrongTCP: true, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tcp, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tcp.Close() })
			udp, err := net.ListenPacket("udp4", tcp.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = udp.Close() })

			handler := dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
				reply := new(dns.Msg).SetReply(req)
				q := &reply.Question[0]
				_, overUDP := w.RemoteAddr().(*net.UDPAddr)
				switch {
				case overUDP && tt.truncated:
					reply.Truncated = true
				case (overUDP && tt.wrongUDP) || (!overUDP && tt.wrongTCP):
					q.Qtype = dns.TypeA
					reply.Answer = []dns.RR{&dns.A{
						Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: q.Qclass},
						A:   net.IPv4(192, 0, 2, 1),
					}}
				default:
					reply.Answer = []dns.RR{&dns.CAA{
						Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeCAA, Class: q.Qclass},
						Tag: "issue", Value: reviewCAAValue,
					}}
				}
				if err := w.WriteMsg(reply); err != nil {
					t.Error(err)
				}
			})
			for _, server := range []*dns.Server{{Listener: tcp}, {PacketConn: udp}} {
				started := make(chan struct{})
				stopped := make(chan error, 1)
				server.Handler = handler
				server.NotifyStartedFunc = func() { close(started) }
				go func() { stopped <- server.ActivateAndServe() }()
				select {
				case <-started:
				case err := <-stopped:
					t.Fatalf("starting local DNS server: %v", err)
				}
				t.Cleanup(func() {
					if err := server.Shutdown(); err != nil {
						t.Error(err)
					}
					if err := <-stopped; err != nil {
						t.Error(err)
					}
				})
			}

			got, found, err := lookupCAAAt(t.Context(), "sub.example.com", tcp.Addr().String())
			if tt.wantErr {
				if err == nil || found || len(got) != 0 {
					t.Fatalf("malformed response accepted: issue=%q, found=%v, err=%v", got, found, err)
				}
			} else if err != nil || !found || !slices.Equal(got, []string{reviewCAAValue}) {
				t.Fatalf("lookupCAAAt: issue=%q, found=%v, err=%v", got, found, err)
			}
		})
	}
}

// What the routers' gate asks: a name whose records say nothing of issuing is not a name without records.
func TestCAARecords(t *testing.T) {
	for _, tt := range []struct {
		tag   string // "" = no record
		found bool
	}{{"issue", true}, {"issuewild", true}, {"iodef", true}, {"", false}} {
		issue, wild, found, err := caaRecords("a.example.com", func(owner string) (*dns.Msg, error) {
			m := new(dns.Msg)
			m.SetQuestion(owner, dns.TypeCAA)
			if tt.tag != "" {
				m.Answer = []dns.RR{&dns.CAA{Hdr: dns.RR_Header{Name: owner, Rrtype: dns.TypeCAA, Class: dns.ClassINET}, Tag: tt.tag, Value: "v"}}
			}
			return m, nil
		})
		if err != nil || found != tt.found || (len(issue) == 1) != (tt.tag == "issue") || (len(wild) == 1) != (tt.tag == "issuewild") {
			t.Errorf("%q: %q %q %v %v", tt.tag, issue, wild, found, err)
		}
	}
}
