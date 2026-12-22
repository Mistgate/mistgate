// Package subclient reads from a subscription request who asks and for what. The panel answers by it, and so does a
// subscription mirror on a node when the panel cannot be asked (design/adr/0020-subscription-mirrors.md), so the two
// choose alike. The standard library only: the node agent imports it.
package subclient

import (
	"net/http"
	"path"
	"strings"
)

// The headers between a subscription mirror and the panel. The mirror passes a request on with its pass ("<node id> <secret>")
// and the address of its client; the panel marks its answer to a pass it trusts, so that the mirror can tell the panel's answer
// from a foreign page.
const (
	MirrorHeader       = "X-Mistgate-Mirror"
	MirrorClientHeader = "X-Mistgate-Mirror-Client"

	MirrorPassed = "pass"  // MirrorHeader of an answer
	MirrorDecoy  = "decoy" // the panel would have shown its decoy: the answer is an empty 404 and the mirror shows its own
)

// Kind is what a request gets. The numbers are those of the admin API's SubFormat (a panel test pins them), so a rule
// travels between the two as it is.
type Kind int32

const (
	List  Kind = iota + 1 // the base64 list of share links
	Page                  // the user page
	Decoy                 // as if the link did not exist
	Mihomo
	XrayJSON
	SingBox
)

// Match is the first rule whose ua_contains is a case-insensitive substring of the User-Agent, -1 when none is. It is
// generic so that neither the panel nor a node converts its rules for every request.
func Match[R interface{ GetUaContains() string }](rules []R, ua string) int {
	l := strings.ToLower(ua)
	for i, r := range rules {
		if u := strings.ToLower(r.GetUaContains()); u != "" && strings.Contains(l, u) {
			return i
		}
	}
	return -1
}

// Fallback is what a User-Agent no rule matches gets: the user page for a browser, else the list.
func Fallback(ua string) Kind {
	if IsBrowser(ua) {
		return Page
	}
	return List
}

// nonBrowser lists client names that put a browser-shaped prefix in their User-Agent but are VPN apps.
var nonBrowser = []string{"happ", "v2ray", "clash", "mihomo", "hiddify", "sing-box", "streisand", "shadowrocket", "karing", "flclash", "nekobox", "okhttp", "cfnetwork"}

// IsBrowser reports a browser-like User-Agent: "Mozilla/" plus a rendering engine token, and none of the
// well-known VPN clients. Heuristic; an unusual client is steered with a rule in the settings.
func IsBrowser(ua string) bool {
	if !strings.HasPrefix(ua, "Mozilla/") {
		return false
	}
	l := strings.ToLower(ua)
	for _, n := range nonBrowser {
		if strings.Contains(l, n) {
			return false
		}
	}
	return strings.Contains(ua, "AppleWebKit") || strings.Contains(ua, "Gecko/") || strings.Contains(ua, "Firefox/") || strings.Contains(ua, "Trident/")
}

// previewBots are the fetchers of messengers and social sites that open a pasted link to draw its preview (Telegram's is
// "TelegramBot (like TwitterBot)"), and the big search crawlers. Lower case, matched as substrings.
var previewBots = []string{"telegrambot", "twitterbot", "whatsapp", "facebookexternalhit", "facebot", "meta-externalagent",
	"slackbot", "slack-imgproxy", "discordbot", "vkshare", "skypeuripreview", "linkedinbot", "viber", "redditbot", "iframely",
	"embedly", "mattermost", "googlebot", "bingbot", "yandexbot", "applebot"}

// IsLinkPreview reports a link-preview bot or a crawler: it is not an app, gets nothing of the subscription and takes no
// device of the person.
func IsLinkPreview(ua string) bool {
	l := strings.ToLower(ua)
	for _, b := range previewBots {
		if strings.Contains(l, b) {
			return true
		}
	}
	return false
}

// CanonHWID is the identity of a device in an X-HWID header: [A-Za-z0-9=-]{10,64} after trimming (the rule of Remnawave, so
// the same apps work), lower-cased and without dashes, so the alternative HWID of Happ on a desktop and the upper-case UUID
// of INCY name the same device. "" for anything else, and for a value that is nothing but dashes. A byte loop, no regexp:
// it runs on every request.
func CanonHWID(s string) string {
	s = strings.TrimSpace(s)
	if len(s) < 10 || len(s) > 64 {
		return ""
	}
	var buf [64]byte
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '-':
			continue
		case c >= 'A' && c <= 'Z':
			c += 'a' - 'A'
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '=':
		default:
			return ""
		}
		buf[n] = c
		n++
	}
	if n < 10 { // dashes are formatting; what is left is the identity, and 9 characters are no identity
		return ""
	}
	return string(buf[:n])
}

// Param is the hidden ?format= of the link (xray-json, sing-box): it picks the JSON format for this request whatever the
// User-Agent rules say, so that a format can be tried in an app that no rule names, before a rule is written for it. It grants
// nothing beyond what a rule can: a decoy stays the decoy, an unknown value is ignored, and it is read only after the token was
// found (an unknown token gets the decoy whatever the query says). The user page never shows a link with it.
func Param(r *http.Request, k Kind) Kind {
	if r.URL.RawQuery == "" || k == Decoy {
		return k
	}
	switch r.URL.Query().Get("format") {
	case "xray-json":
		return XrayJSON
	case "sing-box":
		return SingBox
	}
	return k
}

// The issued tokens are 43 characters; anything outside these is not ours.
const tokenMin, tokenMax = 20, 64

// RouteOf splits a request under the prefix into the token and what follows it: GET/HEAD <prefix>/<token> is the
// subscription itself (sub ""), POST <prefix>/<token>/devices[/<id>/<action>] a self-service call (sub "devices..."), POST <prefix>/<token>/dns the pick of a DNS (sub "dns"), POST <prefix>/<token>/telegram[/...] the notifications block (sub "telegram..."), POST <prefix>/<token>/unlock the page password,
// POST <prefix>/<token>/probe a report of the kl!ck probe.
// Anything else is not ours (ok false).
func RouteOf(r *http.Request, prefix string) (token, sub string, ok bool) {
	p := r.URL.Path
	if prefix != "" {
		p = strings.TrimPrefix(p, prefix)
	}
	p, found := strings.CutPrefix(p, "/")
	if !found {
		return "", "", false
	}
	token, sub, _ = strings.Cut(p, "/")
	if len(token) < tokenMin || len(token) > tokenMax {
		return "", "", false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return "", "", false
		}
	}
	switch {
	case sub == "" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		return token, "", true
	case r.Method == http.MethodPost && (sub == "unlock" || sub == "dns" || sub == "probe" || sub == "client/enrol" || sub == "devices" || sub == "telegram" || strings.HasPrefix(sub, "telegram/") || strings.HasPrefix(sub, "devices/")):
		return token, sub, true
	}
	return "", "", false
}

// AcceptsGzip reports whether the request lists gzip (q=0 means "not acceptable").
func AcceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		tok, q, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(tok), "gzip") {
			continue
		}
		q = strings.ReplaceAll(strings.ToLower(q), " ", "")
		return q != "q=0" && q != "q=0.0" && q != "q=0.00" && q != "q=0.000"
	}
	return false
}

// CanonicalPath reports whether the request path is in canonical form, the only form the panel routes (and so the only one a
// subscription mirror passes on). Anything else is answered with the decoy 404 before any routing: a path whose
// percent-encoding differs from Go's default encoding of the decoded path (%2e, %2f, %5c, %00, and also needless escapes such
// as %34 for the digit 4), double slashes, dot segments, backslashes, semicolons and control bytes. That closes the class of
// bypass where "/API/x" or "/%2e%2e/x" slips past a path-based check.
func CanonicalPath(r *http.Request) bool {
	p := r.URL.Path
	// RawPath is only set when the request's encoding differs from the default one.
	if p == "" || p[0] != '/' || r.URL.RawPath != "" {
		return false
	}
	for i := 0; i < len(p); i++ {
		if c := p[i]; c < 0x20 || c == 0x7f || c == '\\' || c == ';' {
			return false
		}
	}
	if strings.Contains(p, "//") {
		return false
	}
	clean := path.Clean(p)
	if strings.HasSuffix(p, "/") && clean != "/" {
		clean += "/"
	}
	return clean == p
}
