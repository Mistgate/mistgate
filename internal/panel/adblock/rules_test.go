//go:build !js

package adblock

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	core "github.com/mistgate/mistgate-dns/resolver"

	paneldns "github.com/mistgate/mistgate/internal/panel/dns"
)

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"example.com":                      "example.com",
		"  Example.COM. ":                  "example.com",
		"https://site.example/путь?q=1#x":  "site.example",
		"site.example/path":                "site.example",
		"http://site.example:8443/a":       "site.example",
		"реклама.рф":                       "xn--80aanufhx.xn--p1ai",
		"https://Реклама.РФ/страница":      "xn--80aanufhx.xn--p1ai",
		"ads_1.example.com":                "ads_1.example.com",
		"github.io":                        "github.io", // one company's domain, unlike a zone
		"xn--80aanufhx.example":            "xn--80aanufhx.example",
		"r1---sn-abc.video.example.co.uk.": "r1---sn-abc.video.example.co.uk",
		// A path or a query is not read, whatever is in it.
		"site.example/login?next=https://other.example/a": "site.example",
		"site.example?next=https://other.example":         "site.example",
		"https://site.example/100%/x":                     "site.example",
		"site.example/100%":                               "site.example",
		"site.example#a://b@c":                            "site.example",
		// "www." is the way an address is written, not a part of the site.
		"https://www.facebook.com": "facebook.com",
		"WWW.Example.COM":          "example.com",
		"www.www.example.com":      "example.com",
		"www.com":                  "www.com",
		"www.co.uk":                "www.co.uk",
		"wwwx.example.com":         "wwwx.example.com",
		"ads.www.example.com":      "ads.www.example.com",
	} {
		if got, ok := CleanName(in); !ok || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{
		"", "   ", "localhost", "com", "co.uk", "CO.UK.", "sch.uk", "рф",
		"192.0.2.1", "https://192.0.2.1/x", "2001:db8::1", "https://[2001:db8::1]/",
		"a b.example", "*.example.com", "user@example.com", "||example.com^", "http://", "example..com", "example.com..",
	} {
		if got, ok := CleanName(in); ok {
			t.Errorf("%q is taken as %q", in, got)
		}
	}
}

func TestOwnersRulesInTheList(t *testing.T) {
	// Two sources and the owner's two lists fit what a node takes.
	if n := 2*maxRules + 2*paneldns.MaxResolverNames; n > maxNames {
		t.Errorf("%d names can be built, a node takes %d", n, maxNames)
	}
	lines := func(source string, rules Rules, own ...string) []string {
		t.Helper()
		b, err := Build([]*List{mustRead(t, "a", source)}, rules, own)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for line := range strings.SplitSeq(strings.TrimSuffix(unpack(t, b), "\n"), "\n") {
			if !strings.HasPrefix(line, "#") {
				got = append(got, line)
			}
		}
		return got
	}
	want := func(what string, got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", what, got, want)
		}
	}
	// youtube.com is a canary: no list may block it, the owner may. The panel's names are lifted whatever the owner says.
	want("own names", lines("||blocked.example^", Rules{
		Block: []string{"youtube.com", "panel.example.net", "example.net", "sub.blocked.example"},
		Allow: []string{"node.example.org", "ok.example"},
	}, "panel.example.net", "node.example.org"), "blocked.example", "youtube.com", "@ok.example")
	// An own name the owner never blocks is not written either, and the blocks of the lists under it are lifted.
	want("under an own name", lines("||ads.panel.example.net^\n||z.example^",
		Rules{Block: []string{"x.panel.example.net"}, Allow: []string{"panel.example.net"}}, "panel.example.net"), "z.example")

	// An exception of a list gives way to a name the owner blocks: on it, under it, above it. Other exceptions stay.
	const source = "||x.example^\n||other.x.example^\n@@||x.example^\n@@||keep.example^\n||z.example^"
	want("on the exception", lines(source, Rules{Block: []string{"x.example"}}), "x.example", "z.example", "@keep.example")
	// What the exception above let through stays free: only the owner's name is blocked.
	want("under the exception", lines(source, Rules{Block: []string{"ads.x.example"}}), "ads.x.example", "z.example", "@keep.example")
	want("above the exception", lines("@@||y.q.example^\n||z.example^", Rules{Block: []string{"q.example"}}), "q.example", "z.example")
	// Never to block stays the strongest.
	want("both of the owner's", lines(source, Rules{Block: []string{"x.example"}, Allow: []string{"x.example"}}),
		"x.example", "z.example", "@keep.example", "@x.example")

	// A node refuses a whole list over one line: what is no name, however it got into the setting, is left out.
	b, err := Build([]*List{mustRead(t, "a", "||z.example^")}, Rules{
		Block: []string{"a b.example", "bad\nline.example", "co.uk", "", "good.example"},
		Allow: []string{"@x.example", "192.0.2.1", "localhost"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.ReadBlocklist(z); err != nil {
		t.Errorf("a node cannot read the list: %v", err)
	}
	if got := unpack(t, b); !strings.HasSuffix(got, "\ngood.example\nz.example\n") {
		t.Errorf("got %q", got)
	}
}

// node answers like a node that holds the published list: whether it answers this name with nowhere. The upstream gives
// shop.example and news.example a CNAME to track.ad.example.
func (f *fixture) node() (blocked func(string) bool) {
	t := f.t
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &dns.Server{PacketConn: pc, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg).SetReply(q)
		name := q.Question[0].Name
		if name == "shop.example." || name == "news.example." {
			m.Answer = append(m.Answer, &dns.CNAME{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeCNAME, Class: dns.ClassINET, Ttl: 60}, Target: "track.ad.example."})
			name = "track.ad.example."
		}
		m.Answer = append(m.Answer, &dns.A{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.IPv4(192, 0, 2, 1)})
		_ = w.WriteMsg(m)
	})}
	go func() { _ = srv.ActivateAndServe() }()
	t.Cleanup(func() { _ = srv.Shutdown() })
	r := core.New(core.Options{Upstreams: []string{pc.LocalAddr().String()}})

	z, err := gzip.NewReader(bytes.NewReader(f.published[len(f.published)-1]))
	if err != nil {
		t.Fatal(err)
	}
	list, err := core.ReadBlocklist(z)
	if err != nil {
		t.Fatal(err)
	}
	return func(name string) bool {
		t.Helper()
		wire, err := new(dns.Msg).SetQuestion(name, dns.TypeA).Pack()
		if err != nil {
			t.Fatal(err)
		}
		var answer dns.Msg
		if err := answer.Unpack(r.ExchangeBlocking(context.Background(), wire, "", false, list)); err != nil {
			t.Fatal(err)
		}
		if len(answer.Answer) == 0 {
			t.Fatalf("%s: no answer: %v", name, &answer)
		}
		a, ok := answer.Answer[len(answer.Answer)-1].(*dns.A)
		return ok && a.A.IsUnspecified()
	}
}

func (f *fixture) answers(want map[string]bool) {
	f.t.Helper()
	blocked := f.node()
	for name, w := range want {
		if got := blocked(name); got != w {
			f.t.Errorf("%s: blocked %v, want %v", name, got, w)
		}
	}
}

// The owner saves rules and takes them back: the list is built again at once, from the stored copies, and the node answers
// by it. A restart of the panel gives the same list.
func TestServiceOwnersRules(t *testing.T) {
	f := newFixture(t)
	f.web.set(0, blockList("a", minBlocking, "||parent.example^\n||child.allowed.example^\n||ad.example^\n"))
	f.check()
	without := map[string]bool{
		"other.parent.example.": true, "ok.parent.example.": true, "deep.ok.parent.example.": true, "child.allowed.example.": true,
		"shop.example.": true, "news.example.": true, "youtube.com.": false, "both.example.": false,
	}
	f.answers(without)

	f.rules = Rules{
		Block: []string{"both.example", "youtube.com"},
		Allow: []string{"allowed.example", "both.example", "ok.parent.example", "shop.example"},
	}
	f.asked(f.check())
	if len(f.published) != 2 {
		t.Fatalf("published %d lists", len(f.published))
	}
	f.answers(map[string]bool{
		"other.parent.example.": true,
		"ok.parent.example.":    false, "deep.ok.parent.example.": false, // an exception inside a blocked name
		"child.allowed.example.": false, // an exception above a blocked name
		"shop.example.":          false, // an exception with a CNAME to an ad
		"news.example.":          true,  // the same CNAME without one
		"youtube.com.":           true,  // the owner's own block, of a name no list may block
		"both.example.":          false, // never to block is the stronger
	})
	f.asked(f.later(10 * time.Minute))
	if len(f.published) != 2 {
		t.Fatal("the same rules were built again into another list")
	}

	f.restart()
	f.asked(f.check())
	if len(f.published) != 3 || !bytes.Equal(f.published[2], f.published[1]) {
		t.Fatalf("after a restart: %d lists, the same bytes are wanted", len(f.published))
	}

	// Rules that cannot be read change nothing.
	f.rules, f.rulesErr = Rules{}, errors.New("database is closed")
	f.asked(f.later(48 * time.Hour))
	if len(f.published) != 3 || f.warnings("adblock_rules_read_failed", "rules") != 1 {
		t.Fatalf("published %d lists, log %s", len(f.published), f.logs.String())
	}
	f.rulesErr = nil
	f.check()
	f.answers(without)
}

// Without a single source nothing is published: the rules alone would replace the full list a node holds. They take effect
// with the first source.
func TestServiceOwnersRulesWaitForASource(t *testing.T) {
	f := newFixture(t)
	f.web.set(0, "")
	f.web.set(1, "")
	f.rules = Rules{Block: []string{"youtube.com"}, Allow: []string{"ok.example"}}
	f.check()
	f.rules = Rules{Block: []string{"youtube.com"}}
	f.check()
	if len(f.published) != 0 || strings.Contains(f.logs.String(), "adblock_list_build_failed") {
		t.Fatalf("published %d lists, log %s", len(f.published), f.logs.String())
	}
	f.web.set(1, blockList("b", minBlocking, ""))
	f.later(2 * time.Hour)
	f.answers(map[string]bool{"youtube.com.": true, "b1.example.": true, "other.example.": false})
}

// Rules saved while no node can use a list are in the first one built afterwards.
func TestServiceOwnersRulesSavedBeforeTheResolver(t *testing.T) {
	f := newFixture(t)
	f.needed = false
	f.rules = Rules{Block: []string{"youtube.com"}}
	f.asked(f.check())
	if len(f.published) != 0 {
		t.Fatalf("published %d lists", len(f.published))
	}
	f.needed = true
	f.check()
	if len(f.published) != 1 || !f.has("youtube.com") {
		t.Fatalf("published %d lists", len(f.published))
	}
}

// Reload makes a running service build soon, without waiting for its next turn and without a request, and once for the
// saves that follow each other.
func TestServiceReloadWhileRunning(t *testing.T) {
	f := newFixture(t)
	f.check()
	var rules atomic.Pointer[Rules]
	rules.Store(&Rules{})
	published := make(chan []byte, 4)
	cfg := f.svc.cfg
	cfg.Publish = func(list []byte) { published <- list }
	cfg.Rules = func(context.Context) (Rules, error) { return *rules.Load(), nil }
	svc := New(cfg)
	paused, release := make(chan struct{}), make(chan struct{})
	svc.settle = func(ctx context.Context) {
		select {
		case paused <- struct{}{}:
		case <-ctx.Done():
			return
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); svc.Run(ctx) }()
	defer func() { cancel(); <-done }()
	hang := time.After(time.Minute) // only against a hang: the next turn of Run is ten minutes away
	next := func() string {
		t.Helper()
		select {
		case list := <-published:
			return unpack(t, list)
		case <-hang:
			t.Fatal("nothing was built")
			return ""
		}
	}
	next() // at the start
	f.web.mu.Lock()
	f.web.requests = nil
	f.web.mu.Unlock()

	rules.Store(&Rules{Allow: []string{"a1.example"}})
	svc.Reload()
	select {
	case <-paused:
	case <-hang:
		t.Fatal("the reload was not taken")
	}
	// Two more saves while the service is at work: neither caller waits.
	rules.Store(&Rules{Allow: []string{"a1.example", "a2.example"}})
	svc.Reload()
	svc.Reload()
	release <- struct{}{}
	if list := next(); !strings.Contains(list, "\n@a1.example\n@a2.example\n") {
		t.Error("the list does not hold both saves")
	}
	// The saves of the pause went into that list: nothing more is owed.
	if len(svc.reload) != 0 {
		t.Error("another build is owed for the saves of the pause")
	}
	f.web.mu.Lock()
	defer f.web.mu.Unlock()
	if len(f.web.requests) != 0 {
		t.Errorf("asked %q for a change of the rules", f.web.requests)
	}
}
