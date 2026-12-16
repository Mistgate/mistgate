// Package blockpage tells a block page from an ordinary answer. It is shared by the WARP reach check (internal/node/warp) and the
// site access check (internal/node/nodecheck): both ask a site from a node and must agree on what a refusal looks like.
package blockpage

import (
	"net/http"
	"regexp"
	"strings"
)

// The verdicts of Classify.
const (
	OK        = "ok"        // the answer is not a block page
	Blocked   = "blocked"   // the answer is a block page: a 451, or a 403 that a rule knows
	Error     = "error"     // an answer that is neither: a server error, a rate limit, a 403 that no rule knows
	Challenge = "challenge" // a 403 that asks for a person (Cloudflare's CF-Mitigated: challenge): it does not refuse one
)

// rules are the block pages seen in the wild. A page is told by its words, and only on a 403: a 451 is blocked by its status alone,
// and any other status is judged by the status. Every rule needs ALL of its patterns, so a page that merely talks about a block (a
// news article about error 1020) is not one, and a 403 that no rule knows is "error": the table names the pages seen in the wild,
// and a bare 403 is as likely to be a site's own bot filter as a refusal of the address. Add a row when a new page turns up.
var rules = []struct {
	name string
	all  []*regexp.Regexp
}{
	// Cloudflare's own error pages: 1006-1008 (IP banned), 1009 (country or region), 1010 (browser signature), 1012, 1020 (a
	// firewall rule), and the "Sorry, you have been blocked" page of a managed rule.
	{"cloudflare_error", []*regexp.Regexp{
		regexp.MustCompile(`(?i)cloudflare`),
		regexp.MustCompile(`(?i)(error( code)?[^a-z0-9]{0,8}|cf-error-code[^0-9]{0,8}|<span>)10(06|07|08|09|10|12|20)\b`),
	}},
	{"cloudflare_blocked", []*regexp.Regexp{
		regexp.MustCompile(`(?i)cloudflare`),
		regexp.MustCompile(`(?i)(sorry, you have been blocked|you are unable to access|used cloudflare to restrict access|has banned (your|the country))`),
	}},
	// Akamai's edge: "Access Denied ... You don't have permission to access ... Reference #18.xxxx".
	{"akamai", []*regexp.Regexp{
		regexp.MustCompile(`(?i)access denied`),
		regexp.MustCompile(`(?i)you don't have permission to access`),
		regexp.MustCompile(`(?i)reference(&#32;|\s)(#|&#35;)\d`),
	}},
	// CloudFront's geographic restriction.
	{"cloudfront_geo", []*regexp.Regexp{
		regexp.MustCompile(`(?i)configured to block access from your (country|location)`),
	}},
	// A site's own words about the place the visitor is in.
	{"region_text", []*regexp.Regexp{
		regexp.MustCompile(`(?i)(not available|unavailable|blocked|restricted) (in|from) your (country|region|location)`),
	}},
}

// KnownRule says name is the name of a rule of the table.
func KnownRule(name string) bool {
	for _, r := range rules {
		if r.name == name {
			return true
		}
	}
	return false
}

// Classify is the verdict for an answer and, for a blocked 403, the name of the rule that matched. body is the start of the page
// (the callers read at most 64 KB).
func Classify(status int, h http.Header, body []byte) (verdict, rule string) {
	switch {
	case status == http.StatusUnavailableForLegalReasons:
		return Blocked, ""
	case status == http.StatusForbidden:
		if strings.EqualFold(h.Get("CF-Mitigated"), "challenge") {
			return Challenge, "" // a challenge asks for a person, it does not refuse one
		}
		for _, r := range rules {
			if matchesAll(r.all, body) {
				return Blocked, r.name
			}
		}
		return Error, ""
	case status == http.StatusTooManyRequests || status >= 500 || status < 100:
		return Error, ""
	}
	return OK, ""
}

func matchesAll(res []*regexp.Regexp, body []byte) bool {
	for _, re := range res {
		if !re.Match(body) {
			return false
		}
	}
	return true
}
