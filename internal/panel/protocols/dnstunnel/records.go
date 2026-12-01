package dnstunnel

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"
)

// The two records the owner adds at the registrar so that the zone of an inbound is answered by its node:
//
//	<zone>    NS  <ns name>
//	<ns name> A   <the node's IPv4 address>
//
// The name server sits beside the zone (ns-<label>.<base domain> next to <label>.<base domain>), so no glue is needed. No DS
// record is added: a parent that is signed with DNSSEC then delegates to an unsigned zone, which is what a tunnel wants. No AAAA
// record is added either, the node does not listen on IPv6.

// Record states, per record. "taken" is the zone's NS record only.
const (
	StateUnchecked    = "unchecked"
	StateFound        = "found"
	StateMissing      = "missing"
	StateOtherValue   = "other_value"
	StateTaken        = "taken"
	StateLookupFailed = "lookup_failed"
)

// Verdicts of a check, the first that applies.
const (
	VerdictOK           = "ok"
	VerdictTaken        = "taken"         // the zone or its name server belongs to another server of this panel
	VerdictLookupFailed = "lookup_failed" // a lookup could not be made: nothing is known
	VerdictNoNS         = "no_ns"         // the zone has no NS record
	VerdictWrongNS      = "wrong_ns"      // the zone is delegated to another name
	VerdictNoA          = "no_a"          // the name server has no address
	VerdictWrongA       = "wrong_a"       // the name server's address is not the node's
	VerdictHasAAAA      = "has_aaaa"      // the name server has an IPv6 address, which the node does not serve
	VerdictNotReached   = "not_reached"   // the records are right, but a query for the zone did not come to this node
)

// Reached says whether a query for the zone, made through the public resolvers, was answered by this node.
const (
	ReachedYes       = "yes"
	ReachedNo        = "no"
	ReachedUnchecked = "unchecked"
)

// Record is one record the owner adds, and what a lookup found.
type Record struct {
	Type  string // "NS" | "A"
	Name  string // the owner of the record, without a trailing dot
	Value string // the value, without a trailing dot; empty for an A record when the node's address is not known
	State string
	// Seen is what the lookup returned when it is not the expected value (State other_value).
	Seen []string
	// TakenBy is the node that holds the zone, when State is taken.
	TakenBy string
}

// Result is a check of one inbound's records.
type Result struct {
	Records []Record
	// Reached is the answer of the zone's delegation check name (see CheckInput.CheckKey).
	Reached string
	Verdict string
}

// Resolver is what a check needs of a DNS client; *net.Resolver is one.
type Resolver interface {
	LookupNS(ctx context.Context, name string) ([]*net.NS, error)
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// Other is another DNS tunnel server of this panel: its zone and name server are not to be taken.
type Other struct {
	Zone, NSName string
	Node         string
}

// Expected is the records to add for a zone. The A record's value is empty when the node's address is not known.
func Expected(zone, nsName string, nodeIPv4 netip.Addr) []Record {
	a := Record{Type: "A", Name: nsName, State: StateUnchecked}
	if nodeIPv4.IsValid() {
		a.Value = nodeIPv4.String()
	}
	return []Record{{Type: "NS", Name: zone, Value: nsName, State: StateUnchecked}, a}
}

// NodeIPv4 is the node's IPv4 address as the panel has it: the address itself, or the first IPv4 address of the name (the zero
// value when there is none or the lookup failed).
func NodeIPv4(ctx context.Context, r Resolver, address string) netip.Addr {
	address = strings.Trim(strings.TrimSpace(address), "[]")
	if a, err := netip.ParseAddr(address); err == nil {
		if a = a.Unmap(); a.Is4() {
			return a
		}
		return netip.Addr{}
	}
	if r == nil || address == "" {
		return netip.Addr{}
	}
	ips, err := r.LookupIPAddr(ctx, address)
	if err != nil {
		return netip.Addr{}
	}
	for _, ip := range ips {
		if a, ok := netip.AddrFromSlice(ip.IP); ok && a.Unmap().Is4() {
			return a.Unmap()
		}
	}
	return netip.Addr{}
}

// CheckInput is what a check compares the DNS with.
type CheckInput struct {
	Zone, NSName string
	NodeIPv4     netip.Addr
	// CheckKey is the inbound's delegation check key (the node answers _mgchk-<nonce>.<zone> with hex HMAC-SHA256 of the nonce):
	// a right answer proves that a query for the zone, through the public resolvers, reached this very node. Empty: not asked.
	CheckKey []byte
	// Nonce is the 8 to 32 characters [a-z0-9] of the check name; empty makes a random one.
	Nonce  string
	Others []Other
}

// Check looks the records up and says what is wrong. It makes at most five lookups, each bounded by ctx.
func Check(ctx context.Context, r Resolver, in CheckInput) Result {
	res := Result{Records: Expected(in.Zone, in.NSName, in.NodeIPv4), Reached: ReachedUnchecked}
	ns, a := &res.Records[0], &res.Records[1]

	// The zone itself: another server of this panel with the same zone holds it already.
	for _, o := range in.Others {
		if o.Zone == in.Zone {
			ns.State, ns.TakenBy = StateTaken, o.Node
		}
	}
	if ns.State != StateTaken {
		nsHosts, err := r.LookupNS(ctx, in.Zone)
		switch {
		case isNotFound(err):
			ns.State = StateMissing
		case err != nil:
			ns.State = StateLookupFailed
		default:
			ns.State = judgeNS(ns, nsHosts, in.Others)
		}
	}

	// One lookup of the name server's addresses answers both the A record and the question whether an AAAA record is there.
	hasAAAA := false
	ips, err := r.LookupIPAddr(ctx, in.NSName)
	switch {
	case isNotFound(err):
		a.State = StateMissing
	case err != nil:
		a.State = StateLookupFailed
	default:
		for _, ip := range ips {
			if x, ok := netip.AddrFromSlice(ip.IP); ok && !x.Unmap().Is4() {
				hasAAAA = true
			}
		}
		if in.NodeIPv4.IsValid() {
			a.State = judgeA(a, ips, in.NodeIPv4)
		}
		// else: nothing to compare with (the node is reached by a name that has no IPv4 address); the record stays unchecked
	}

	if len(in.CheckKey) > 0 && ns.State == StateFound && a.State == StateFound {
		res.Reached = reached(ctx, r, in)
	}
	res.Verdict = verdict(res, hasAAAA)
	return res
}

func judgeNS(rec *Record, hosts []*net.NS, others []Other) string {
	var seen []string
	for _, h := range hosts {
		seen = append(seen, name(h.Host))
	}
	for _, s := range seen {
		if s == rec.Value {
			return StateFound
		}
	}
	for _, o := range others {
		for _, s := range seen {
			if s == o.NSName {
				rec.TakenBy = o.Node
				return StateTaken
			}
		}
	}
	if len(seen) == 0 {
		return StateMissing
	}
	rec.Seen = seen
	return StateOtherValue
}

func judgeA(rec *Record, ips []net.IPAddr, want netip.Addr) string {
	var seen []string
	for _, ip := range ips {
		x, ok := netip.AddrFromSlice(ip.IP)
		if !ok || !x.Unmap().Is4() {
			continue
		}
		if x.Unmap() == want {
			return StateFound
		}
		seen = append(seen, x.Unmap().String())
	}
	if len(seen) == 0 {
		return StateMissing
	}
	rec.Seen = seen
	return StateOtherValue
}

func reached(ctx context.Context, r Resolver, in CheckInput) string {
	nonce := in.Nonce
	if nonce == "" {
		nonce = randomNonce()
	}
	txt, err := r.LookupTXT(ctx, "_mgchk-"+nonce+"."+in.Zone)
	if err != nil {
		return ReachedNo
	}
	mac := hmac.New(sha256.New, in.CheckKey)
	mac.Write([]byte(nonce))
	want := hex.EncodeToString(mac.Sum(nil))
	for _, t := range txt {
		if hmac.Equal([]byte(strings.ToLower(strings.TrimSpace(t))), []byte(want)) {
			return ReachedYes
		}
	}
	return ReachedNo
}

func verdict(res Result, hasAAAA bool) string {
	ns, a := res.Records[0], res.Records[1]
	switch {
	case ns.State == StateTaken:
		return VerdictTaken
	case ns.State == StateLookupFailed || a.State == StateLookupFailed:
		return VerdictLookupFailed
	case ns.State == StateMissing:
		return VerdictNoNS
	case ns.State == StateOtherValue:
		return VerdictWrongNS
	case a.State == StateMissing:
		return VerdictNoA
	case a.State == StateOtherValue:
		return VerdictWrongA
	case hasAAAA:
		return VerdictHasAAAA
	case res.Reached == ReachedNo:
		return VerdictNotReached
	}
	return VerdictOK
}

func isNotFound(err error) bool {
	var d *net.DNSError
	return errors.As(err, &d) && d.IsNotFound
}

func name(host string) string { return strings.ToLower(strings.TrimSuffix(host, ".")) }

func randomNonce() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b) // 16 characters of [0-9a-f]
}

// PublicResolver asks 1.1.1.1 and 8.8.8.8 over UDP, in turn, instead of the host's own resolver: that one may cache an answer
// for the previous state of the owner's records, or sit behind a split-horizon of the panel's network.
func PublicResolver() Resolver {
	servers := [...]string{"1.1.1.1:53", "8.8.8.8:53"}
	var next atomic.Uint32
	d := &net.Dialer{Timeout: 3 * time.Second}
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return d.DialContext(ctx, network, servers[next.Add(1)%uint32(len(servers))])
	}}
}
