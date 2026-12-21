package resolver

import (
	"net/netip"
	"strings"

	"github.com/miekg/dns"
)

// maxMinimiseSteps bounds the minimised queries of one client lookup. After
// that the full name is asked (RFC 9156 section 2.3).
const maxMinimiseSteps = 10

// lookup asks zone's servers for name, first trying QNAME minimisation: the
// name one label longer than the zone, with qtype A, growing a label at a time
// until a referral or the full name. RFC 9156 relaxed mode: a response that is
// not a referral and not NOERROR/NODATA (NXDOMAIN, REFUSED, FORMERR, SERVFAIL
// or a positive answer) stops minimisation for this zone, and the full name is
// asked instead.
func (w *walker) lookup(zone string, servers []netip.AddrPort, name string, qtype, qclass uint16) (*dns.Msg, error) {
	zl, nl := dns.CountLabel(zone), dns.CountLabel(name)
	for n := zl + 1; n < nl; n++ { // the full name itself is never minimised
		if w.qmin >= maxMinimiseSteps {
			break
		}
		min := lastLabels(name, n)
		w.qmin++
		resp, err := w.ask(zone, servers, min, dns.TypeA, qclass)
		if err != nil {
			// A server that answered the minimised question with SERVFAIL,
			// REFUSED or FORMERR may still answer the full name; only a
			// timeout, the budget or the context ends the lookup here.
			if asServerRcode(err) {
				break
			}
			return nil, err // the zone's servers did not answer: re-asking the full name would only wait again
		}
		if ns, _ := referral(resp, zone, name); len(ns) > 0 {
			return resp, nil
		}
		if resp.Rcode == dns.RcodeSuccess && len(resp.Answer) == 0 {
			continue // NOERROR/NODATA: the label exists, ask for one more
		}
		break // the minimised name is not a plain delegation point
	}
	return w.ask(zone, servers, name, qtype, qclass)
}

// lastLabels returns the last n labels of name as an absolute name.
func lastLabels(name string, n int) string {
	labels := dns.SplitDomainName(name)
	if n > len(labels) {
		n = len(labels)
	}
	return dns.Fqdn(strings.Join(labels[len(labels)-n:], "."))
}
