//go:build !js

package subhost

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
)

const (
	caaTTL              = time.Minute
	caaIssuer           = "letsencrypt.org"
	caaValidationMethod = "tls-alpn-01"
)

type caaEntry struct {
	account, record, status string
	at                      time.Time
}

// caa is the CAA record that limits certificates for the domain to this panel's Let's Encrypt account, and whether DNS has it:
// account_pending (no account yet: the record has no accounturi), present, absent or unknown (the lookup failed).
func (s *Service) caa(ctx context.Context, domain string) (record, status string) {
	now := s.cfg.Now()
	s.caaMu.Lock()
	if e, ok := s.caaCache[domain]; ok && e.account == s.account && now.Sub(e.at) < caaTTL {
		s.caaMu.Unlock()
		return e.record, e.status
	}
	s.caaMu.Unlock()

	uri := s.accountURI(ctx)
	value := caaIssuer + "; validationmethods=" + caaValidationMethod
	if uri != "" {
		value = caaIssuer + "; accounturi=" + uri + "; validationmethods=" + caaValidationMethod
	}
	record = domain + `. CAA 0 issue "` + value + `"`
	status = "account_pending"
	if uri != "" {
		switch issue, found, err := s.nearestCAA(ctx, domain); {
		case err != nil:
			status = "unknown"
		case found && len(issue) == 1 && matchesCAA(issue[0], uri):
			status = "present"
		default:
			status = "absent"
		}
	}
	s.caaMu.Lock()
	s.caaCache[domain] = caaEntry{account: uri, record: record, status: status, at: now}
	s.caaMu.Unlock()
	return record, status
}

func matchesCAA(value, accountURI string) bool {
	issuer, params, _ := strings.Cut(value, ";")
	issuer = strings.Trim(issuer, " \t")
	if len(issuer) != len(caaIssuer) || !strings.EqualFold(issuer, caaIssuer) {
		return false
	}
	var account, validation bool
	for param := range strings.SplitSeq(params, ";") {
		name, value, ok := strings.Cut(param, "=")
		if !ok {
			return false
		}
		// RFC 8659 allows WSP around separators. Parameter names and values are exact.
		value = strings.Trim(value, " \t")
		switch strings.Trim(name, " \t") {
		case "accounturi":
			if account || value != accountURI {
				return false
			}
			account = true
		case "validationmethods":
			if validation || value != caaValidationMethod {
				return false
			}
			validation = true
		default:
			return false
		}
	}
	return account && validation
}

// nearestCAA walks from the domain up to the nearest name that has CAA records (what a CA checks).
func (s *Service) nearestCAA(ctx context.Context, domain string) ([]string, bool, error) {
	for name := domain; name != ""; {
		issue, found, err := s.cfg.CAA(ctx, name)
		if err != nil || found {
			return issue, found, err
		}
		_, name, _ = strings.Cut(name, ".")
	}
	return nil, false, nil
}

// accountURI is the URI of the autocert account, "" while there is none (no certificate was ever asked for).
func (s *Service) accountURI(ctx context.Context) string {
	s.caaMu.Lock()
	uri := s.account
	s.caaMu.Unlock()
	if uri != "" || s.cfg.ACMEDir == "" {
		return uri
	}
	data, err := autocert.DirCache(s.cfg.ACMEDir).Get(ctx, "acme_account+key")
	if err != nil {
		return ""
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return ""
	}
	key, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil {
		return ""
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	acct, err := (&acme.Client{Key: key, DirectoryURL: acme.LetsEncryptURL}).GetReg(cctx, "")
	if err != nil || acct.URI == "" {
		return ""
	}
	s.caaMu.Lock()
	s.account = acct.URI
	s.caaMu.Unlock()
	return acct.URI
}

// lookupCAA asks the system's resolver for the applicable issue values at one name.
// found is true for any CAA RRset, even one that prevents issuance.
func lookupCAA(ctx context.Context, name string) ([]string, bool, error) {
	conf, err := dns.ClientConfigFromFile("/etc/resolv.conf")
	if err != nil {
		return nil, false, err
	}
	if len(conf.Servers) == 0 {
		return nil, false, errors.New("no DNS server")
	}
	return lookupCAAAt(ctx, name, net.JoinHostPort(conf.Servers[0], conf.Port))
}

func lookupCAAAt(ctx context.Context, name, server string) ([]string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	return resolveCAA(name, caaQuery(ctx, server))
}

// LookupCAARecords returns the issue and issuewild values of the CAA records at exactly name (aliases followed, parents not),
// from the system's resolver: what the routers' gate asks. found = there is a record of any kind.
func LookupCAARecords(ctx context.Context, name string) (issue, issuewild []string, found bool, err error) {
	conf, err := dns.ClientConfigFromFile("/etc/resolv.conf")
	if err != nil {
		return nil, nil, false, err
	}
	if len(conf.Servers) == 0 {
		return nil, nil, false, errors.New("no DNS server")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	return caaRecords(name, caaQuery(ctx, net.JoinHostPort(conf.Servers[0], conf.Port)))
}

func caaRecords(name string, query func(string) (*dns.Msg, error)) (issue, issuewild []string, found bool, err error) {
	var last *dns.Msg // the answer that held the records
	issue, found, err = resolveCAA(name, func(owner string) (*dns.Msg, error) {
		r, err := query(owner)
		last = r
		return r, err
	})
	if err != nil {
		return nil, nil, false, err
	}
	for _, rr := range last.Answer {
		if c, ok := rr.(*dns.CAA); ok && strings.EqualFold(c.Tag, "issuewild") {
			issuewild = append(issuewild, c.Value)
		}
	}
	return issue, issuewild, found, nil
}

func caaQuery(ctx context.Context, server string) func(string) (*dns.Msg, error) {
	udp := dns.Client{Timeout: 3 * time.Second}
	tcp := dns.Client{Net: "tcp", Timeout: udp.Timeout}
	return func(owner string) (*dns.Msg, error) {
		m := new(dns.Msg)
		m.SetQuestion(owner, dns.TypeCAA)
		r, _, err := udp.ExchangeContext(ctx, m, server)
		if err == nil && matchingCAAReply(m, r) && !r.Truncated {
			return r, nil
		}
		// Some DNS forwarders send an unrelated answer over UDP, without setting TC.
		r, _, err = tcp.ExchangeContext(ctx, m, server)
		if err == nil && !matchingCAAReply(m, r) {
			err = errors.New("mismatched CAA response")
		}
		return r, err
	}
}

func matchingCAAReply(query, reply *dns.Msg) bool {
	if !reply.Response || reply.Opcode != query.Opcode || len(reply.Question) != 1 {
		return false
	}
	got, want := reply.Question[0], query.Question[0]
	return got.Qtype == want.Qtype && got.Qclass == want.Qclass && strings.EqualFold(got.Name, want.Name)
}

// resolveCAA follows aliases for this query, not their parents (RFC 8659 §3).
// nearestCAA resumes at the original name's parent if this query finds no RRset.
func resolveCAA(name string, query func(string) (*dns.Msg, error)) ([]string, bool, error) {
	const maxAliases = 16
	owner := dns.CanonicalName(name)
	for hops := 0; ; {
		queried := owner
		r, err := query(owner)
		if err != nil {
			return nil, false, err
		}
		if r.Truncated {
			return nil, false, errors.New("truncated CAA response")
		}
		switch r.Rcode {
		case dns.RcodeNameError:
			return nil, false, nil
		case dns.RcodeSuccess:
		default:
			return nil, false, errors.New(dns.RcodeToString[r.Rcode])
		}
		for {
			var issue []string
			found := false
			var alias string
			for _, rr := range r.Answer {
				if h := rr.Header(); h.Class != dns.ClassINET || dns.CanonicalName(h.Name) != owner {
					continue
				}
				switch c := rr.(type) {
				case *dns.CNAME:
					alias = dns.CanonicalName(c.Target)
				case *dns.CAA:
					found = true
					switch strings.ToLower(c.Tag) {
					case "issue":
						issue = append(issue, c.Value)
					case "issuewild", "iodef", "issuemail", "issuevmc":
						// Recognized by Let's Encrypt, but not used for exact TLS names.
					default:
						// Let's Encrypt treats bit 1 as an alias for the RFC's bit 128.
						if c.Flag&(128|1) != 0 {
							return nil, true, nil
						}
					}
				}
			}
			if found {
				return issue, true, nil
			}
			if alias == "" {
				break
			}
			if hops == maxAliases {
				return nil, false, errors.New("CAA CNAME chain too long")
			}
			hops++
			owner = alias
		}
		if owner == queried {
			return nil, false, nil
		}
		// An SOA covering the final owner indicates a complete NODATA answer.
		// An alias-only reply without one may need a separate query for its target.
		for _, rr := range r.Ns {
			if soa, ok := rr.(*dns.SOA); ok && soa.Hdr.Class == dns.ClassINET && dns.IsSubDomain(soa.Hdr.Name, owner) {
				return nil, false, nil
			}
		}
	}
}
