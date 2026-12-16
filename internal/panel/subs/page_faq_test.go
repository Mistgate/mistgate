package subs

import (
	"regexp"
	"strings"
	"testing"
)

var faqLangs = []string{"en", "ru", "zh", "fa", "tr"}
var condTag = regexp.MustCompile(`(?m)^\{([a-z]+)\}`)

// Every text is in all five languages, and every condition in a text is one the server knows (an unknown one would hide its line from
// everybody).
func TestFAQTextsAreCompleteAndConditionsKnown(t *testing.T) {
	known := map[string]bool{"support": true, "nosupport": true, "awg": true, "noawg": true, "relay": true, "norelay": true, "warp": true, "checks": true, "qr": true, "noqr": true, "dns": true}
	check := func(what string, text faqLang) {
		for _, l := range faqLangs {
			if strings.TrimSpace(text[l]) == "" {
				t.Errorf("%s: no %s text", what, l)
			}
			for _, m := range condTag.FindAllStringSubmatch(text[l], -1) {
				if !known[m[1]] {
					t.Errorf("%s (%s): unknown condition {%s}", what, l, m[1])
				}
			}
			if rest := condTag.ReplaceAllString(text[l], ""); strings.ContainsAny(rest, "{}") {
				t.Errorf("%s (%s): a brace is left in the text", what, l)
			}
		}
	}
	for _, g := range faqGroups {
		check("group "+g.id, g.title)
		for _, it := range g.items {
			check(it.id+" question", it.q)
			check(it.id+" answer", it.a)
		}
	}
}

func faqText1(g []pageFAQGroup) string {
	var b strings.Builder
	for _, grp := range g {
		b.WriteString(grp.ID + "\n")
		for _, it := range grp.Items {
			b.WriteString(it.ID + "\n" + it.Q + "\n" + it.A + "\n")
		}
	}
	return b.String()
}

// The page is cut to the real settings: no keys, no AmneziaVPN, no support, no relay or WARP unless they are there.
func TestFAQFollowsTheSettings(t *testing.T) {
	plain := faqText1(pageFAQOf("en", faqCond{}))
	for _, no := range []string{"AmneziaVPN", "support", "Support", "via", "WARP", "Tap a server in the table"} {
		if strings.Contains(plain, no) {
			t.Errorf("a plain panel's questions mention %q:\n%s", no, plain)
		}
	}
	for _, g := range pageFAQOf("en", faqCond{}) {
		if g.ID == "keys" {
			t.Error("a person without keys has the group of keys")
		}
	}
	for _, id := range []string{"labels", "app_vs_key", "dns", "key_version"} {
		if strings.Contains(plain, "\n"+id+"\n") {
			t.Errorf("question %s is shown to a panel it does not apply to", id)
		}
	}
	if !strings.Contains(plain, "Ask the person who gave you this link") || !strings.Contains(plain, "tell the person who gave it to you") {
		t.Errorf("without support the renewal and the replaced link point to the person who gave the link:\n%s", plain)
	}

	all := faqText1(pageFAQOf("en", faqCond{Support: true, AWG: true, Relay: true, WARP: true, Checks: true, QR: true, DNS: true}))
	for _, yes := range []string{"AmneziaVPN key", "write to support", "a country code follows", "WARP", "Tap a server in the table", "Tap the QR code", "\ndns\n", "\nkey_broken\n", "it will be replaced"} {
		if !strings.Contains(all, yes) {
			t.Errorf("with everything on the questions lack %q:\n%s", yes, all)
		}
	}
	if strings.Contains(all, "Ask the person who gave you this link") {
		t.Error("with support on, renewal still sends the person elsewhere")
	}

	// only the DNS choice: the question about DNS shows, with no sentence about keys
	dnsOnly := faqText1(pageFAQOf("en", faqCond{DNS: true}))
	if !strings.Contains(dnsOnly, "\ndns\n") || strings.Contains(dnsOnly, "AmneziaVPN") {
		t.Errorf("DNS choice without keys:\n%s", dnsOnly)
	}
	// WARP only: the labels question has no line about a relay
	warp := faqText1(pageFAQOf("en", faqCond{WARP: true}))
	if !strings.Contains(warp, "WARP") || strings.Contains(warp, "a country code follows") {
		t.Errorf("WARP only:\n%s", warp)
	}
}

// A line with an unknown condition is dropped, never shown.
func TestFAQUnknownConditionHidesTheLine(t *testing.T) {
	if got := faqLines("Always\n{nonsense}Never\n{support}Maybe", faqCond{}); got != "Always" {
		t.Errorf("got %q", got)
	}
}

func TestCleanNoteLine(t *testing.T) {
	for in, want := range map[string]string{
		"Added **speed check**":                      "Added speed check",
		"See [docs](https://example.com/a) for more": "See docs for more",
		"Fix at 203.0.113.9":                         "",
		"Fix `de1.example.com` crash":                "",
		"Fix the `warp` crash (#12) by @bob":         "Fix the warp crash",
		"Mail me at a@example.com":                   "",
		"Edit /etc/foo/bar.conf":                     "",
		"ok":                                         "",
		"The IPv6 address 2001:db8::1 is shown":      "",
	} {
		if got := cleanNoteLine(in, 160); got != want {
			t.Errorf("cleanNoteLine(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("word ", 60)
	if got := cleanNoteLine(long, 40); len([]rune(got)) > 41 || !strings.HasSuffix(got, "…") {
		t.Errorf("a long line is cut to the limit and says so: %q", got)
	}
}
