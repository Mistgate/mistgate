package subs

import (
	"strings"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/subclient"
)

// Choose picks what a client gets: the first rule whose ua_contains is a case-insensitive
// substring of the User-Agent, else the user page for a browser-like User-Agent, else the base64 URI list.
// rule is the index into settings.Rules (-1 = fallback); browser tells the fallback took the browser branch.
func Choose(set *adminv1.SubscriptionSettings, ua string) (rule int, format adminv1.SubFormat, browser bool) {
	if i := subclient.Match(set.GetRules(), ua); i >= 0 {
		return i, set.Rules[i].Format, false
	}
	k := subclient.Fallback(ua)
	return -1, adminv1.SubFormat(k), k == subclient.Page
}

// isHapp reports a Happ-like client, the ones that read the `routing` header.
func isHapp(ua string) bool { return strings.Contains(strings.ToLower(ua), "happ") }

// isIncy reports the INCY app: its User-Agent is `INCY/<version>/<platform>`, so the first token names it (a substring would catch
// any other name that ends in the same letters).
func isIncy(ua string) bool {
	name, _, _ := strings.Cut(strings.TrimSpace(ua), "/")
	return strings.EqualFold(name, "incy")
}

// routingApp is the app whose link scheme a User-Agent gets in the `routing` answer: "happ", "incy", or "" for any other client.
func routingApp(ua string) string {
	switch {
	case isHapp(ua):
		return "happ"
	case isIncy(ua):
		return "incy"
	}
	return ""
}
