//go:build !js

// Package adblock reads ad block lists written in Adblock syntax and builds from them, and from the owner's own rules, the
// one list the nodes use. It only turns bytes into bytes; Service downloads the sources, keeps their copies and hands the
// built list over to be served. A Cloudflare panel has no blocking.
//
// A node blocks a name when the name or one of its parents is blocked and neither the name nor any parent of it is allowed:
// an allow rule wins, however the two are nested. So that the owner's rules come out stronger than the lists, Build drops
// the exceptions of the lists that would win over a name the owner blocks.
package adblock

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

const (
	maxSource   = 20 << 20  // bytes of one source, uncompressed
	minBlocking = 50_000    // blocked names in one source: an error page served as the list does not get through
	maxNames    = 1_000_000 // names in the built list, blocked and allowed
	maxOwner    = 2000      // of them the owner's rules: two lists of dns.MaxResolverNames
	// rules kept from one source: two sources and the owner's rules always fit, and one cannot take the memory
	maxRules    = (maxNames - maxOwner) / 2
	maxAllowed  = 10_000   // allowed names in one source, the real ones have about 200: more would switch the blocking off
	maxPacked   = 16 << 20 // bytes of the built file: what a node accepts, compressed
	maxUnpacked = 64 << 20 // and unpacked
)

// canaries are names that no ad block list may block. A source that blocks one of them is broken or hostile. The domains of
// content delivery networks are here because a node also blocks a name by the target of its CNAME: one rule on them would
// break a great many sites.
var canaries = []string{
	"google.com", "www.google.com", "googleapis.com", "gstatic.com", "youtube.com", "www.youtube.com",
	"apple.com", "icloud.com", "microsoft.com", "cloudflare.com", "github.com", "raw.githubusercontent.com",
	"wikipedia.org", "telegram.org", "web.telegram.org", "t.me", "whatsapp.com", "web.whatsapp.com",
	"gosuslugi.ru", "www.gosuslugi.ru",
	"cloudfront.net", "akamaiedge.net", "fastly.net", "trafficmanager.net",
}

// errCanary marks a list refused over a canary.
var errCanary = errors.New("adblock: the list blocks a name that no list may block")

type rule struct {
	name  string
	allow bool
}

// Rules are the owner's own: names to block besides the lists and names never to block, each with everything under it.
// The strongest comes first: never to block, then block, then the exceptions of the lists, then what the lists block.
type Rules struct{ Block, Allow []string }

// CleanName turns what a person pastes for a rule of their own, a name or the address of a page, into the name the list
// has, by the rules the names of a source follow: false for one label, a whole zone, an IP address and anything that is not
// a host name.
func CleanName(s string) (string, bool) {
	s = strings.TrimSpace(s)
	// Only the host is read: a path or a query may hold anything, another address or a lone "%" too.
	if scheme, rest, ok := strings.Cut(s, "://"); ok && !strings.ContainsAny(scheme, "/?#") {
		s = rest
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	u, err := url.Parse("//" + s)
	// A user before the host is an e-mail address, not a site.
	if err != nil || u.User != nil {
		return "", false
	}
	name, ok := normalize(strings.TrimSuffix(u.Hostname(), "."))
	if !ok || tooWide(name) {
		return "", false
	}
	// The address of a page says "www.", the rule means the whole site. All of them go, so that a name that was cleaned
	// stays as it is when it is cleaned again.
	for rest, ok := strings.CutPrefix(name, "www."); ok && !tooWide(rest); rest, ok = strings.CutPrefix(name, "www.") {
		name = rest
	}
	return name, true
}

// List is one parsed source.
type List struct {
	Source   string // where it came from, written into the header of the built list
	Blocking int    // names it blocks
	Skipped  int    // rules that were not understood or name something that must not be blocked

	rules, bad map[rule]bool // bad is what its $badfilter rules take back, from any source
}

// Parse reads one source. An error refuses the source as a whole.
func Parse(source string, r io.Reader) (*List, error) {
	l, err := read(source, r)
	if err != nil {
		return nil, err
	}
	block, allow := merge(l)
	if len(block) < minBlocking {
		return nil, fmt.Errorf("adblock: %d blocked names, want at least %d", len(block), minBlocking)
	}
	if len(allow) > maxAllowed {
		return nil, fmt.Errorf("adblock: %d allowed names, want at most %d", len(allow), maxAllowed)
	}
	if err := checkCanaries(block, allow); err != nil {
		return nil, err
	}
	l.Blocking = len(block)
	return l, nil
}

// KeepOld says whether a fresh copy of a source has shrunk so much that the stored one stays in use: it lost more than half
// of its blocked names and the stored copy is at most 7 days old.
func KeepOld(oldBlocking, newBlocking int, oldAge time.Duration) bool {
	return 2*newBlocking < oldBlocking && oldAge <= 7*24*time.Hour
}

// read parses the rules of a source without judging the source.
func read(source string, r io.Reader) (*List, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxSource+1))
	if err != nil {
		return nil, fmt.Errorf("adblock: %w", err)
	}
	if len(data) > maxSource {
		return nil, fmt.Errorf("adblock: the source is larger than %d bytes", maxSource)
	}
	l := &List{Source: source, rules: map[rule]bool{}, bad: map[rule]bool{}}
	for line := range strings.SplitSeq(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		line = strings.TrimSpace(line)
		// Comments and the "[Adblock Plus]" header are not rules.
		if line == "" || strings.ContainsRune("!#[", rune(line[0])) {
			continue
		}
		if !l.add(line) {
			l.Skipped++
		}
		if len(l.rules)+len(l.bad) > maxRules {
			return nil, fmt.Errorf("adblock: the source has more than %d different rules", maxRules)
		}
	}
	return l, nil
}

// add takes one rule: ||name^, ||name^|, @@||name^ or @@|name^|, with $important and $badfilter only. An exact exception
// (@@|name^|) is widened to the subdomains. ponytail: the node has no exact names, and very few rules are exact.
func (l *List) add(line string) bool {
	pattern, options, hasOptions := strings.Cut(line, "$")
	bad := false
	if hasOptions {
		for o := range strings.SplitSeq(options, ",") {
			switch o {
			case "important": // an ordinary rule to us
			case "badfilter":
				bad = true
			default:
				return false
			}
		}
	}
	pattern, allow := strings.CutPrefix(pattern, "@@")
	var name string
	var ok bool
	if rest, anchored := strings.CutPrefix(pattern, "||"); anchored {
		name, ok = strings.CutSuffix(strings.TrimSuffix(rest, "|"), "^")
	} else if rest, exact := strings.CutPrefix(pattern, "|"); exact && allow {
		name, ok = strings.CutSuffix(rest, "^|")
	}
	if !ok {
		return false
	}
	if name, ok = normalize(name); !ok || tooWide(name) {
		return false
	}
	if bad {
		l.bad[rule{name, allow}] = true
	} else {
		l.rules[rule{name, allow}] = true
	}
	return true
}

// normalize returns the form a host name has in the built list (punycode, lower case), or false when it is not a host name.
// Underscores are kept: real ad hosts have them. IDNA sees only names that need it, because its lookup profile would
// refuse underscores and the "r1---" labels of video hosts.
func normalize(name string) (string, bool) {
	// Before IDNA: it takes hundreds of megabytes for a line of many megabytes.
	if len(name) > 253 {
		return "", false
	}
	if strings.ContainsFunc(name, func(r rune) bool { return r >= utf8.RuneSelf }) {
		ascii, err := idna.Lookup.ToASCII(name)
		if err != nil {
			return "", false
		}
		name = ascii
	}
	name = strings.ToLower(name)
	if len(name) > 253 {
		return "", false
	}
	last := ""
	for label := range strings.SplitSeq(name, ".") {
		if label == "" || len(label) > 63 || strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			return "", false
		}
		last = label
	}
	// A number at the end is an IP address or a piece of one.
	return name, strings.Trim(last, "0123456789") != ""
}

// tooWide says that a name is one label or a zone in which anyone registers domains (com, co.uk, and sch.uk, which the
// public suffix list has only as "*.sch.uk"). Only the ICANN section of that list counts: an entry of the private section
// (github.io, blogspot.com) is one company's domain and a list may mean to block the whole of it. The canaries guard a few
// of those domains that everybody needs, not all of them.
func tooWide(name string) bool {
	if !strings.Contains(name, ".") {
		return true
	}
	suffix, icann := publicsuffix.PublicSuffix(name)
	// "_" is in no suffix rule, so a name under this one is a suffix only by a "*." rule.
	child := "_." + name
	childSuffix, childICANN := publicsuffix.PublicSuffix(child)
	return icann && suffix == name || childICANN && childSuffix == child
}

// merge puts the rules of the lists together and drops what a $badfilter rule of any of them takes back.
func merge(lists ...*List) (block, allow map[string]bool) {
	bad := map[rule]bool{}
	for _, l := range lists {
		maps.Copy(bad, l.bad)
	}
	block, allow = map[string]bool{}, map[string]bool{}
	for _, l := range lists {
		for r := range l.rules {
			switch {
			case bad[r]:
			case r.allow:
				allow[r.name] = true
			default:
				block[r.name] = true
			}
		}
	}
	return block, allow
}

// overrule drops the exceptions of the lists that stand in the way of the names the owner blocks: on one of them, under one
// or above one. What an exception above one let through stays free, so the blocks of the lists it covered go with it: the
// owner's rule blocks its own name and no other.
func overrule(block, allow, mine map[string]bool) {
	above := map[string]bool{}
	for name := range mine {
		for s := range suffixes(name) {
			if s != name {
				above[s] = true
			}
		}
	}
	freed := map[string]bool{}
	for name := range allow {
		under := false
		for s := range suffixes(name) {
			under = under || mine[s]
		}
		if above[name] {
			freed[name] = true
		}
		if under || above[name] {
			delete(allow, name)
		}
	}
	if len(freed) == 0 {
		return
	}
	for name := range block {
		for s := range suffixes(name) {
			if freed[s] {
				delete(block, name)
				break
			}
		}
	}
}

// suffixes yields what a node looks up for a name: the name and each of its parents that has two labels or more.
func suffixes(name string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for strings.Contains(name, ".") && yield(name) {
			_, name, _ = strings.Cut(name, ".")
		}
	}
}

// checkCanaries looks every canary up the way a node does.
func checkCanaries(block, allow map[string]bool) error {
	for _, c := range canaries {
		blocked, allowed := false, false
		for s := range suffixes(c) {
			blocked = blocked || block[s]
			allowed = allowed || allow[s]
		}
		if blocked && !allowed {
			return fmt.Errorf("%w: it blocks %s", errCanary, c)
		}
	}
	return nil
}

// Build makes the gzip file the nodes download: a "# mistgate blocklist 1" line, comments, the blocked names in order and
// then the allowed names, each after "@". The same rules give the same bytes.
//
// The owner's rules go on top of the lists. own are the host names of the panel, the
// subscriptions and the nodes. Their blocking is lifted, on them and on their parents, also when the owner blocks one, and
// the names are not written at all: an allow rule would tell every node the addresses of the others.
func Build(lists []*List, rules Rules, own []string) ([]byte, error) {
	block, allow := merge(lists...)
	// Again: a $badfilter of one source can take back the exception that let another source pass. Only the sources are
	// judged: what the owner blocks is their own call, youtube.com too.
	if err := checkCanaries(block, allow); err != nil {
		return nil, err
	}
	add := func(to map[string]bool, names []string) {
		for _, name := range names {
			// A node refuses the whole list over one line that is not a name.
			if name, ok := normalize(name); ok && !tooWide(name) {
				to[name] = true
			}
		}
	}
	mine := map[string]bool{}
	add(mine, rules.Block)
	overrule(block, allow, mine)
	maps.Copy(block, mine)
	add(allow, rules.Allow)
	for _, name := range own {
		name, ok := normalize(strings.TrimSuffix(name, "."))
		if !ok {
			continue
		}
		for s := range suffixes(name) {
			delete(block, s)
		}
		delete(allow, name)
	}
	// A node does not take an empty list, and it would replace a working one.
	if len(block) == 0 {
		return nil, errors.New("adblock: no blocked names")
	}
	// A blocked parent makes its blocked children redundant, also with an allowed name between them: whatever is under that
	// name is allowed with or without the child.
	for name := range block {
		for s := range suffixes(name) {
			if s != name && block[s] {
				delete(block, name)
				break
			}
		}
	}
	if n := len(block) + len(allow); n > maxNames {
		return nil, fmt.Errorf("adblock: %d names, at most %d fit", n, maxNames)
	}

	var out bytes.Buffer
	z := gzip.NewWriter(&out) // no time and no file name in the header
	unpacked := 0
	line := func(parts ...string) {
		for _, p := range parts {
			n, _ := io.WriteString(z, p) // the error stays in z and Close returns it
			unpacked += n
		}
		n, _ := io.WriteString(z, "\n")
		unpacked += n
	}
	line("# mistgate blocklist 1")
	line("# Built from these lists, each licensed under GPL-3.0:")
	sources := make([]string, len(lists))
	for i, l := range lists {
		sources[i] = l.Source
	}
	slices.Sort(sources)
	for _, s := range sources {
		line("# ", s)
	}
	for _, name := range slices.Sorted(maps.Keys(block)) {
		line(name)
	}
	for _, name := range slices.Sorted(maps.Keys(allow)) {
		line("@", name)
	}
	if err := z.Close(); err != nil {
		return nil, fmt.Errorf("adblock: %w", err)
	}
	if unpacked > maxUnpacked {
		return nil, fmt.Errorf("adblock: the list is %d bytes unpacked, a node takes %d", unpacked, maxUnpacked)
	}
	if out.Len() > maxPacked {
		return nil, fmt.Errorf("adblock: the list is %d bytes compressed, a node takes %d", out.Len(), maxPacked)
	}
	return out.Bytes(), nil
}
