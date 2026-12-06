package dnstunnel

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"testing"
)

const (
	testZone = "k3x9ab.t.example.com"
	testNS   = "ns-k3x9ab.t.example.com"
)

var testNode = netip.MustParseAddr("203.0.113.10")

// fakeDNS is a Resolver that never touches the network: names map to what a lookup returns or the error it fails with.
type fakeDNS struct {
	ns    map[string][]string
	ips   map[string][]string
	txt   map[string][]string
	fails map[string]error // by name, for any type
	asked []string
}

func (f *fakeDNS) fail(name string) error {
	f.asked = append(f.asked, name)
	return f.fails[name]
}

func notFound(name string) error {
	return &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func (f *fakeDNS) LookupNS(_ context.Context, name string) ([]*net.NS, error) {
	if err := f.fail(name); err != nil {
		return nil, err
	}
	hosts, ok := f.ns[name]
	if !ok {
		return nil, notFound(name)
	}
	var out []*net.NS
	for _, h := range hosts {
		out = append(out, &net.NS{Host: h + "."})
	}
	return out, nil
}

func (f *fakeDNS) LookupIPAddr(_ context.Context, name string) ([]net.IPAddr, error) {
	if err := f.fail(name); err != nil {
		return nil, err
	}
	ips, ok := f.ips[name]
	if !ok {
		return nil, notFound(name)
	}
	var out []net.IPAddr
	for _, ip := range ips {
		out = append(out, net.IPAddr{IP: net.ParseIP(ip)})
	}
	return out, nil
}

func (f *fakeDNS) LookupTXT(_ context.Context, name string) ([]string, error) {
	if err := f.fail(name); err != nil {
		return nil, err
	}
	txt, ok := f.txt[name]
	if !ok {
		return nil, notFound(name)
	}
	return txt, nil
}

func goodDNS() *fakeDNS {
	return &fakeDNS{
		ns:  map[string][]string{testZone: {testNS}},
		ips: map[string][]string{testNS: {"203.0.113.10"}},
	}
}

func input() CheckInput { return CheckInput{Zone: testZone, NSName: testNS, NodeIPv4: testNode} }

func states(r Result) [2]string { return [2]string{r.Records[0].State, r.Records[1].State} }

func TestExpected(t *testing.T) {
	got := Expected(testZone, testNS, testNode)
	want := []Record{{Type: "NS", Name: testZone, Value: testNS, State: StateUnchecked}, {Type: "A", Name: testNS, Value: "203.0.113.10", State: StateUnchecked}}
	if len(got) != 2 || got[0].Type != want[0].Type || got[0].Name != want[0].Name || got[0].Value != want[0].Value ||
		got[1].Type != want[1].Type || got[1].Name != want[1].Name || got[1].Value != want[1].Value {
		t.Fatalf("Expected = %+v", got)
	}
	if v := Expected(testZone, testNS, netip.Addr{})[1].Value; v != "" {
		t.Errorf("a node without an IPv4 address has no A value, got %q", v)
	}
	if Zone("T.Example.com", "k3x9ab") != testZone || NSName("T.Example.com", "k3x9ab") != testNS {
		t.Error("zone and name server are lower case, the name server beside the zone")
	}
}

func TestCheckStates(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		dns      func(*fakeDNS)
		in       func(*CheckInput)
		states   [2]string
		verdict  string
		takenBy  string
		seenNS   string
		seenA    string
		reachedQ bool // a delegation check name must not be asked when the records are not right
	}{
		{name: "found", states: [2]string{StateFound, StateFound}, verdict: VerdictOK},
		{name: "no records", dns: func(f *fakeDNS) { f.ns, f.ips = nil, nil },
			states: [2]string{StateMissing, StateMissing}, verdict: VerdictNoNS},
		{name: "no A", dns: func(f *fakeDNS) { f.ips = nil },
			states: [2]string{StateFound, StateMissing}, verdict: VerdictNoA},
		{name: "ns elsewhere", dns: func(f *fakeDNS) { f.ns[testZone] = []string{"ns1.registrar.example"} },
			states: [2]string{StateOtherValue, StateFound}, verdict: VerdictWrongNS, seenNS: "ns1.registrar.example"},
		{name: "ns among others is enough", dns: func(f *fakeDNS) { f.ns[testZone] = []string{"ns1.registrar.example", testNS} },
			states: [2]string{StateFound, StateFound}, verdict: VerdictOK},
		{name: "A of another host", dns: func(f *fakeDNS) { f.ips[testNS] = []string{"198.51.100.9"} },
			states: [2]string{StateFound, StateOtherValue}, verdict: VerdictWrongA, seenA: "198.51.100.9"},
		{name: "A among others is enough", dns: func(f *fakeDNS) { f.ips[testNS] = []string{"198.51.100.9", "203.0.113.10"} },
			states: [2]string{StateFound, StateFound}, verdict: VerdictOK},
		{name: "an AAAA record", dns: func(f *fakeDNS) { f.ips[testNS] = []string{"203.0.113.10", "2001:db8::10"} },
			states: [2]string{StateFound, StateFound}, verdict: VerdictHasAAAA},
		{name: "name server lookup fails", dns: func(f *fakeDNS) { f.fails = map[string]error{testZone: errors.New("i/o timeout")} },
			states: [2]string{StateLookupFailed, StateFound}, verdict: VerdictLookupFailed},
		{name: "address lookup fails", dns: func(f *fakeDNS) { f.fails = map[string]error{testNS: errors.New("i/o timeout")} },
			states: [2]string{StateFound, StateLookupFailed}, verdict: VerdictLookupFailed},
		{name: "node without an IPv4 address", in: func(c *CheckInput) { c.NodeIPv4 = netip.Addr{} },
			states: [2]string{StateFound, StateUnchecked}, verdict: VerdictOK},
		{name: "zone of another server", in: func(c *CheckInput) {
			c.Others = []Other{{Zone: testZone, NSName: "ns-zzzzzz.t.example.com", Node: "nl1"}}
		},
			states: [2]string{StateTaken, StateFound}, verdict: VerdictTaken, takenBy: "nl1"},
		{name: "delegated to the name server of another server", dns: func(f *fakeDNS) { f.ns[testZone] = []string{"ns-zzzzzz.t.example.com"} },
			in: func(c *CheckInput) {
				c.Others = []Other{{Zone: "zzzzzz.t.example.com", NSName: "ns-zzzzzz.t.example.com", Node: "fi1"}}
			},
			states: [2]string{StateTaken, StateFound}, verdict: VerdictTaken, takenBy: "fi1"},
		{name: "another server with its own zone is no obstacle", in: func(c *CheckInput) {
			c.Others = []Other{{Zone: "zzzzzz.t.example.com", NSName: "ns-zzzzzz.t.example.com", Node: "fi1"}}
		},
			states: [2]string{StateFound, StateFound}, verdict: VerdictOK},
	}
	for _, c := range cases {
		dns := goodDNS()
		if c.dns != nil {
			c.dns(dns)
		}
		in := input()
		if c.in != nil {
			c.in(&in)
		}
		res := Check(ctx, dns, in)
		if got := states(res); got != c.states || res.Verdict != c.verdict {
			t.Errorf("%s: states %v verdict %s, want %v %s (%+v)", c.name, got, res.Verdict, c.states, c.verdict, res.Records)
		}
		if res.Records[0].TakenBy != c.takenBy {
			t.Errorf("%s: taken by %q, want %q", c.name, res.Records[0].TakenBy, c.takenBy)
		}
		if c.seenNS != "" && (len(res.Records[0].Seen) != 1 || res.Records[0].Seen[0] != c.seenNS) {
			t.Errorf("%s: NS seen %v", c.name, res.Records[0].Seen)
		}
		if c.seenA != "" && (len(res.Records[1].Seen) != 1 || res.Records[1].Seen[0] != c.seenA) {
			t.Errorf("%s: A seen %v", c.name, res.Records[1].Seen)
		}
		if res.Reached != ReachedUnchecked {
			t.Errorf("%s: no check key, but reached = %s", c.name, res.Reached)
		}
	}
}

func TestCheckZoneOfAnotherServerAsksNothingAboutIt(t *testing.T) {
	dns := goodDNS()
	in := input()
	in.Others = []Other{{Zone: testZone, Node: "nl1"}}
	Check(context.Background(), dns, in)
	for _, name := range dns.asked {
		if name == testZone {
			t.Errorf("the zone of another server was looked up: %v", dns.asked)
		}
	}
}

func TestCheckReached(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("nonce12345"))
	right := hex.EncodeToString(mac.Sum(nil))
	name := "_mgchk-nonce12345." + testZone
	run := func(mutate func(*fakeDNS)) Result {
		dns := goodDNS()
		if mutate != nil {
			mutate(dns)
		}
		in := input()
		in.CheckKey, in.Nonce = key, "nonce12345"
		return Check(context.Background(), dns, in)
	}

	if r := run(func(f *fakeDNS) { f.txt = map[string][]string{name: {right}} }); r.Reached != ReachedYes || r.Verdict != VerdictOK {
		t.Errorf("the node answered: %+v", r)
	}
	if r := run(func(f *fakeDNS) { f.txt = map[string][]string{name: {"junk", " " + right + " "}} }); r.Reached != ReachedYes {
		t.Errorf("one of two texts: %+v", r)
	}
	// another node, or a resolver that made something up, does not know the key
	if r := run(func(f *fakeDNS) { f.txt = map[string][]string{name: {hex.EncodeToString(make([]byte, 32))}} }); r.Reached != ReachedNo || r.Verdict != VerdictNotReached {
		t.Errorf("a wrong answer: %+v", r)
	}
	if r := run(nil); r.Reached != ReachedNo || r.Verdict != VerdictNotReached {
		t.Errorf("no answer: %+v", r)
	}
	// with a record that is wrong the check name is not asked at all
	dns := goodDNS()
	dns.ips[testNS] = []string{"198.51.100.9"}
	in := input()
	in.CheckKey, in.Nonce = key, "nonce12345"
	r := Check(context.Background(), dns, in)
	if r.Reached != ReachedUnchecked || r.Verdict != VerdictWrongA {
		t.Errorf("wrong A: %+v", r)
	}
	for _, asked := range dns.asked {
		if asked == name {
			t.Error("the delegation check was asked with a wrong record")
		}
	}
	// a random nonce is made when none is given
	dns = goodDNS()
	in = input()
	in.CheckKey = key
	Check(context.Background(), dns, in)
	last := dns.asked[len(dns.asked)-1]
	if len(last) < len("_mgchk-")+8 || last[:7] != "_mgchk-" {
		t.Errorf("check name %q", last)
	}
}

func TestNodeIPv4(t *testing.T) {
	ctx := context.Background()
	dns := &fakeDNS{ips: map[string][]string{"de1.example.com": {"2001:db8::1", "203.0.113.10"}, "v6only.example.com": {"2001:db8::1"}}}
	for in, want := range map[string]string{
		"203.0.113.10":       "203.0.113.10",
		"[203.0.113.10]":     "203.0.113.10",
		"de1.example.com":    "203.0.113.10",
		"2001:db8::1":        "",
		"[2001:db8::1]":      "",
		"v6only.example.com": "",
		"gone.example.com":   "",
		"":                   "",
	} {
		got := NodeIPv4(ctx, dns, in)
		if (want == "") != !got.IsValid() || (want != "" && got.String() != want) {
			t.Errorf("NodeIPv4(%q) = %v, want %q", in, got, want)
		}
	}
	if NodeIPv4(ctx, nil, "de1.example.com").IsValid() {
		t.Error("no resolver, no address")
	}
}

// The check never goes to the network in these tests: a real resolver is built but not used.
func TestPublicResolverIsAResolver(t *testing.T) {
	if PublicResolver() == nil {
		t.Fatal("no resolver")
	}
}
