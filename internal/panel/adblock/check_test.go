//go:build !js

package adblock

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

const (
	free      = adminv1.AdblockVerdict_ADBLOCK_VERDICT_NOT_BLOCKED
	byList    = adminv1.AdblockVerdict_ADBLOCK_VERDICT_BLOCKED_BY_LIST
	byRule    = adminv1.AdblockVerdict_ADBLOCK_VERDICT_BLOCKED_BY_OWN_RULE
	listFree  = adminv1.AdblockVerdict_ADBLOCK_VERDICT_ALLOWED_BY_LIST
	ruleFree  = adminv1.AdblockVerdict_ADBLOCK_VERDICT_ALLOWED_BY_OWN_RULE
	protected = adminv1.AdblockVerdict_ADBLOCK_VERDICT_PROTECTED
	hagezi    = "hagezi_normal"
	adguard   = "adguard_dns"
)

// On one set of rules, Check must say of every name what a node that holds the built file does with it.
func TestCheckAgreesWithTheBuiltList(t *testing.T) {
	f := newFixture(t)
	f.web.set(0, blockList("a", minBlocking, strings.Join([]string{
		"||ads.example^", "@@||ok.ads.example^",
		"||tree.example^", "||sub.tree.example^",
		"||both.example^$important", "||dup.example^",
		"||free.example^", "@@||free.example^",
		"||gone.example^",
		"||exact.example^|", "||exceptexact.example^", "@@|only.exceptexact.example^|",
		"||реклама.example^",
		"@@||lonely.example^",
		"||overruled.example^", "@@||overruled.example^",
		"||dc.example^", "@@||www3.dc.example^",
		"||mine.example^", "||x.never.example^",
		"||www.only-www.example^",
		"||panel.example.net^", "||kept.example.org^", "||tracker.node.example.org^",
		"||ads.own3.example^",
		"||co.uk^", "||popup.example^$popup",
	}, "\n")+"\n"))
	f.web.set(1, blockList("b", minBlocking, strings.Join([]string{
		"||gone.example^$badfilter",
		"||second.example^", "||dup.example^",
		"||free2.example^", "@@||free2.example^",
	}, "\n")+"\n"))
	f.own = []string{"panel.example.net", "Node.Example.org.", "own3.example", "192.0.2.1"}
	f.rules = Rules{
		Block: []string{"youtube.com", "sub.ads.example", "a.overruled.example", "x.www3.dc.example", "tie.example",
			"panel.example.net", "example.net", "x.own3.example", "myblock.example"},
		Allow: []string{"mine.example", "never.example", "tie.example", "own3.example"},
	}
	f.check()
	blocked := f.node()

	for _, c := range []struct {
		domain     string
		verdict    adminv1.AdblockVerdict
		list, rule string
		name       string // the checked name, "" = domain as it is
	}{
		{domain: "a7.example", verdict: byList, list: hagezi, rule: "||a7.example^"},
		{domain: "deep.a7.example", verdict: byList, list: hagezi, rule: "||a7.example^"},
		{domain: "b3.example", verdict: byList, list: adguard, rule: "||b3.example^"},
		{domain: "nothing.example", verdict: free},
		{domain: "ads.example", verdict: byList, list: hagezi, rule: "||ads.example^"},
		{domain: "ok.ads.example", verdict: listFree, list: hagezi, rule: "@@||ok.ads.example^"},
		{domain: "deep.ok.ads.example", verdict: listFree, list: hagezi, rule: "@@||ok.ads.example^"},
		{domain: "other.ads.example", verdict: byList, list: hagezi, rule: "||ads.example^"},
		{domain: "sub.ads.example", verdict: byRule, rule: "sub.ads.example"},
		{domain: "https://Sub.Ads.Example/path?q=1", verdict: byRule, rule: "sub.ads.example", name: "sub.ads.example"},
		{domain: "x.sub.tree.example", verdict: byList, list: hagezi, rule: "||sub.tree.example^"},
		{domain: "both.example", verdict: byList, list: hagezi, rule: "||both.example^$important"},
		{domain: "dup.example", verdict: byList, list: hagezi, rule: "||dup.example^"},
		{domain: "second.example", verdict: byList, list: adguard, rule: "||second.example^"},
		{domain: "free.example", verdict: listFree, list: hagezi, rule: "@@||free.example^"},
		{domain: "a.free.example", verdict: listFree, list: hagezi, rule: "@@||free.example^"},
		{domain: "free2.example", verdict: listFree, list: adguard, rule: "@@||free2.example^"},
		{domain: "gone.example", verdict: free}, // taken back by the other source
		{domain: "exact.example", verdict: byList, list: hagezi, rule: "||exact.example^|"},
		{domain: "exceptexact.example", verdict: byList, list: hagezi, rule: "||exceptexact.example^"},
		{domain: "deep.only.exceptexact.example", verdict: listFree, list: hagezi, rule: "@@|only.exceptexact.example^|"},
		{domain: "Реклама.Example.", verdict: byList, list: hagezi, rule: "||реклама.example^", name: "xn--80aanufhx.example"},
		{domain: "lonely.example", verdict: listFree, list: hagezi, rule: "@@||lonely.example^"},
		// The owner's block under an exception: the exception goes, and the blocks on its name with it.
		{domain: "overruled.example", verdict: listFree, list: hagezi, rule: "@@||overruled.example^"},
		{domain: "b.overruled.example", verdict: listFree, list: hagezi, rule: "@@||overruled.example^"},
		{domain: "a.overruled.example", verdict: byRule, rule: "a.overruled.example"},
		{domain: "deep.a.overruled.example", verdict: byRule, rule: "a.overruled.example"},
		// A block of a list above the dropped exception blocks everything under it again.
		{domain: "www3.dc.example", verdict: byList, list: hagezi, rule: "||dc.example^"},
		{domain: "y.www3.dc.example", verdict: byList, list: hagezi, rule: "||dc.example^"},
		{domain: "x.www3.dc.example", verdict: byRule, rule: "x.www3.dc.example"},
		{domain: "myblock.example", verdict: byRule, rule: "myblock.example"},
		{domain: "youtube.com", verdict: byRule, rule: "youtube.com"},
		{domain: "www.youtube.com", verdict: byRule, rule: "youtube.com"},
		{domain: "mine.example", verdict: ruleFree, rule: "mine.example"},
		{domain: "a.mine.example", verdict: ruleFree, rule: "mine.example"},
		{domain: "x.never.example", verdict: ruleFree, rule: "never.example"},
		{domain: "tie.example", verdict: ruleFree, rule: "tie.example"},
		{domain: "www.only-www.example", verdict: byList, list: hagezi, rule: "||www.only-www.example^"},
		{domain: "only-www.example", verdict: free}, // "www." stays in a checked name
		{domain: "popup.example", verdict: free},
		{domain: "shop.co.uk", verdict: free}, // a rule on a whole zone is not taken
		// The panel's own names and their parents are never blocked, whatever a rule says.
		{domain: "panel.example.net", verdict: protected},
		{domain: "ads.panel.example.net", verdict: protected},
		{domain: "example.net", verdict: protected},
		{domain: "other.example.net", verdict: protected},
		{domain: "node.example.org", verdict: protected},
		{domain: "example.org", verdict: free},
		{domain: "kept.example.org", verdict: byList, list: hagezi, rule: "||kept.example.org^"},
		{domain: "tracker.node.example.org", verdict: byList, list: hagezi, rule: "||tracker.node.example.org^"},
		// An own name the owner never blocks: the blocks under it are lifted too, though no exception is written.
		{domain: "own3.example", verdict: protected},
		{domain: "ads.own3.example", verdict: ruleFree, rule: "own3.example"},
		{domain: "x.own3.example", verdict: ruleFree, rule: "own3.example"},
	} {
		got, err := f.svc.Check(context.Background(), c.domain)
		if err != nil {
			t.Errorf("%s: %v", c.domain, err)
			continue
		}
		name := c.name
		if name == "" {
			name = c.domain
		}
		if got.Domain != name || got.Verdict != c.verdict || got.ListId != c.list || got.Rule != c.rule {
			t.Errorf("%s: got %s %v %q %q, want %s %v %q %q", c.domain, got.Domain, got.Verdict, got.ListId, got.Rule, name, c.verdict, c.list, c.rule)
		}
		if node, said := blocked(got.Domain+"."), got.Verdict == byList || got.Verdict == byRule; node != said {
			t.Errorf("%s: the node blocks it: %v, Check says %v", c.domain, node, got.Verdict)
		}
	}
	for _, line := range []string{"own3.example", "@own3.example", "@panel.example.net"} {
		if f.has(line) {
			t.Errorf("the list holds %q", line)
		}
	}
}

func TestCheckRefusals(t *testing.T) {
	f := newFixture(t)
	refused := func(domain string, code connect.Code, message string) {
		t.Helper()
		_, err := f.svc.Check(context.Background(), domain)
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Code() != code || ce.Message() != message {
			t.Errorf("%q: got %v, want %v %q", domain, err, code, message)
		}
	}
	for _, domain := range []string{"", "   ", "com", "co.uk", "localhost", "192.0.2.1", "a b.example", "user@secret.example", strings.Repeat("a.", 200) + "example"} {
		refused(domain, connect.CodeInvalidArgument, "adblock_domain_invalid")
	}
	refused("secret.example", connect.CodeFailedPrecondition, "adblock_list_not_ready") // nothing is downloaded yet
	f.check()
	f.svc.checking.Lock()
	refused("secret.example", connect.CodeAborted, "adblock_check_busy")
	f.svc.checking.Unlock()
	if _, err := f.svc.Check(context.Background(), "secret.example"); err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.svc.Check(gone, "secret.example"); connect.CodeOf(err) != connect.CodeCanceled {
		t.Errorf("a caller that went away: %v", err)
	}
	rules := f.svc.cfg.Rules
	f.svc.cfg.Rules = func(ctx context.Context) (Rules, error) { return Rules{}, ctx.Err() }
	if _, err := f.svc.Check(gone, "secret.example"); connect.CodeOf(err) != connect.CodeCanceled {
		t.Errorf("a caller that went away while the rules were read: %v", err)
	}
	f.svc.cfg.Rules = rules
	if strings.Contains(f.logs.String(), "secret") {
		t.Errorf("the checked name is in the log: %s", f.logs.String())
	}
	// A copy that no list is built with is not one to answer from.
	f.spoil(0)
	f.spoil(1)
	refused("secret.example", connect.CodeFailedPrecondition, "adblock_list_not_ready")
}

// The calls of the other goroutines while Run downloads, builds and stores: the race detector watches them. In this
// package it sees only the tests whose names end in WhileRunning (the job race in ci.yml).
func TestServiceCallsWhileRunning(t *testing.T) {
	f := newFixture(t)
	published := make(chan []byte, 4)
	f.svc.cfg.Publish = func(list []byte) { published <- list }
	ctx, cancel := context.WithCancel(context.Background())
	var run sync.WaitGroup
	run.Go(func() { f.svc.Run(ctx) })
	defer run.Wait()
	defer cancel()
	hang := time.After(5 * time.Minute) // only against a hang
	for built := false; !built; {
		select {
		case <-hang:
			t.Fatal("nothing was built")
		case <-published:
			built = true
		default:
		}
		f.svc.Retry()
		if l := f.svc.Lists(); len(l.Lists) != len(sources) {
			t.Fatalf("lists: %v", l)
		}
		r, err := f.svc.Check(ctx, "a1.example")
		if connect.CodeOf(err) == connect.CodeFailedPrecondition && !built {
			continue // nothing is stored yet
		}
		if err != nil {
			t.Fatal(err)
		}
		if built && r.Verdict != byList {
			t.Errorf("after the build: %v", r)
		}
	}
}
