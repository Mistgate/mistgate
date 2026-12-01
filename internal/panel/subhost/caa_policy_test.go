//go:build !js

package subhost

import (
	"context"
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
