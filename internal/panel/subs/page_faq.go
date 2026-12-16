package subs

import (
	"strings"

	"github.com/mistgate/mistgate/internal/panel/access"
)

// "Questions and answers" of the user page. The text is the panel's own, in the five languages of the page (page_faq_texts.go); the
// owner does not edit it (hiding a question or adding one is a later step). What the page shows is cut to the panel's real settings on the
// server: a question about AmneziaVPN keys is there only for a person who can have such keys, a mention of support only when support is
// on, a line about a relay or WARP only when one of the person's servers is reached that way. The page gets finished text and no
// conditions, so it cannot show a promise the panel does not keep.
//
// An answer is plain text: lines are separated by "\n", a line that starts with "- " is a bullet. A line may begin with a condition in
// braces, which the server removes (the line stays when the condition holds, and goes when it does not): {support} {nosupport} {awg}
// {noawg} {relay} {norelay} {warp} {checks} {qr} {noqr} {dns}.

// pageFAQGroup is one group of questions; Items is never empty.
type pageFAQGroup struct {
	ID    string        `json:"id"`
	Title string        `json:"title"`
	Items []pageFAQItem `json:"items"`
}

type pageFAQItem struct {
	ID string `json:"id"`
	Q  string `json:"q"`
	A  string `json:"a"`
}

// faqCond is what the panel's settings and the person's servers say, for the conditions of the texts.
type faqCond struct {
	Support bool // the support button is on and has an address
	AWG     bool // the person may have AmneziaVPN keys
	Relay   bool // one of the person's servers is reached through a relay
	WARP    bool // one of the person's servers exits through WARP
	Checks  bool // the page shows what opens on a server
	QR      bool // the page shows the QR code of the link
	DNS     bool // the person may pick a DNS
}

func (c faqCond) holds(tag string) bool {
	switch tag {
	case "support":
		return c.Support
	case "nosupport":
		return !c.Support
	case "awg":
		return c.AWG
	case "noawg":
		return !c.AWG
	case "relay":
		return c.Relay
	case "norelay":
		return !c.Relay
	case "warp":
		return c.WARP
	case "checks":
		return c.Checks
	case "qr":
		return c.QR
	case "noqr":
		return !c.QR
	case "dns":
		return c.DNS
	}
	return false // an unknown condition never shows its line (a typo in a text must not reach a person)
}

// faqCondOf reads the conditions from what the page is built from.
func faqCondOf(v access.SubView, supportOn, qr, dnsOn, checks bool, servers []pageNode) faqCond {
	c := faqCond{Support: supportOn, AWG: v.AccessAmnezia, Checks: checks, QR: qr, DNS: dnsOn}
	for _, s := range servers {
		for _, k := range s.Connections {
			c.Relay = c.Relay || k.Relay
			c.WARP = c.WARP || k.Exit == "warp"
		}
	}
	return c
}

// faqLines keeps the lines of an answer that hold under c and drops the condition from each.
func faqLines(text string, c faqCond) string {
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if strings.HasPrefix(line, "{") {
			tag, rest, ok := strings.Cut(line[1:], "}")
			if !ok {
				continue
			}
			if !c.holds(tag) {
				continue
			}
			line = rest
		}
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// pageFAQOf builds the questions of the page for the language and the conditions: groups in order, a group with no question left is dropped.
func pageFAQOf(lang string, c faqCond) []pageFAQGroup {
	out := []pageFAQGroup{}
	for _, g := range faqGroups {
		var items []pageFAQItem
		for _, it := range g.items {
			if it.show != nil && !it.show(c) {
				continue
			}
			a := faqLines(faqText(it.a, lang), c)
			if a == "" {
				continue
			}
			items = append(items, pageFAQItem{ID: it.id, Q: faqText(it.q, lang), A: a})
		}
		if len(items) > 0 {
			out = append(out, pageFAQGroup{ID: g.id, Title: faqText(g.title, lang), Items: items})
		}
	}
	return out
}

// faqText is a text in the language, else in English.
func faqText(t map[string]string, lang string) string {
	if s := t[lang]; s != "" {
		return s
	}
	return t["en"]
}

type faqLang = map[string]string

type faqGroup struct {
	id    string
	title faqLang
	items []faqEntry
}

type faqEntry struct {
	id   string
	show func(faqCond) bool // nil = always
	q, a faqLang
}
