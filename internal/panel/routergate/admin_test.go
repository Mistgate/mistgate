package routergate

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// A record lets the router through only when it is there and no record lets anybody else.
func TestCAAState(t *testing.T) {
	const one, two = "https://acme-v02.api.letsencrypt.org/acme/acct/1", "https://acme-v02.api.letsencrypt.org/acme/acct/2"
	line := func(account string) string {
		return "letsencrypt.org; validationmethods=tls-alpn-01; accounturi=" + account
	}
	if got, want := CAARecord("r.example.com", one), `r.example.com. CAA 0 issue "`+line(one)+`"`; got != want {
		t.Fatalf("record = %s", got)
	}
	accounts := []store.RouterAccount{{DeviceID: "dev_1", Account: one}, {DeviceID: "dev_2", Account: two}}
	for name, c := range map[string]struct {
		issue, wild []string
		err         error
		under       *[]string // the issue values at the names under the domain, nil = no record there
		underErr    error
		want        string
		extra       []string
	}{
		"ours":                   {issue: []string{line(one)}, want: CAAPresent},
		"both routers":           {issue: []string{line(two), line(one)}, want: CAAPresent},
		"wildcards forbidden":    {issue: []string{line(one)}, wild: []string{";"}, want: CAAPresent},
		"the same authority":     {issue: []string{line(one)}, wild: []string{"letsencrypt.org"}, want: CAAPresent},
		"no record":              {want: CAAAbsent},
		"only the other router":  {issue: []string{line(two)}, want: CAAAbsent},
		"another account":        {issue: []string{line(one), line(one + "9")}, want: CAAPresent, extra: []string{`issue "` + line(one+"9") + `"`}},
		"a longer account":       {issue: []string{line(one + "0")}, want: CAAAbsent, extra: []string{`issue "` + line(one+"0") + `"`}},
		"an open line":           {issue: []string{line(one), "letsencrypt.org"}, want: CAAPresent, extra: []string{`issue "letsencrypt.org"`}},
		"another authority":      {issue: []string{line(one), "ca.example.net"}, want: CAAPresent, extra: []string{`issue "ca.example.net"`}},
		"a foreign wildcard":     {issue: []string{line(one)}, wild: []string{"ca.example.net"}, want: CAAPresent, extra: []string{`issuewild "ca.example.net"`}},
		"any method":             {issue: []string{"letsencrypt.org; accounturi=" + one}, want: CAAAbsent, extra: []string{`issue "letsencrypt.org; accounturi=` + one + `"`}},
		"one more parameter":     {issue: []string{line(one) + "; x=y"}, want: CAAAbsent, extra: []string{`issue "` + line(one) + `; x=y"`}},
		"the DNS did not answer": {err: errors.New("timeout"), want: CAAUnknown},
		"nor for the names":      {issue: []string{line(one)}, underErr: errors.New("timeout"), want: CAAUnknown},
		// What an authority finds at the router's name counts, and the domain's records do not.
		"a wildcard of its own":      {issue: []string{line(one)}, under: &[]string{"ca.example.net"}, want: CAAAbsent, extra: []string{`issue "ca.example.net"`}},
		"a wildcard open to anybody": {issue: []string{line(one)}, under: &[]string{}, want: CAAAbsent},
		"ours on the wildcard":       {under: &[]string{line(one)}, want: CAAPresent},
	} {
		a := Admin{LookupCAA: func(_ context.Context, name string) ([]string, []string, bool, error) {
			if name == "r.example.com" {
				return c.issue, c.wild, len(c.issue)+len(c.wild) > 0, c.err
			}
			if label, ok := strings.CutSuffix(name, ".r.example.com"); !ok || strings.Contains(label, ".") {
				t.Errorf("asked %s: only the domain and a name under it count", name)
			}
			if c.under == nil {
				return nil, nil, false, c.underErr
			}
			return *c.under, nil, true, nil
		}}
		if got := a.ReadCAA(context.Background(), "r.example.com").State(one); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
		if got := a.ReadCAA(context.Background(), "r.example.com").Extra(accounts); !slices.Equal(got, c.extra) {
			t.Errorf("%s: extra %q, want %q", name, got, c.extra)
		}
	}
}

// What the DNS holds is anybody's text: only so much of it is shown.
func TestCAAExtraIsBounded(t *testing.T) {
	c := CAA{}
	for range maxExtra + 5 {
		c.issue = append(c.issue, strings.Repeat("я", maxExtraLen))
	}
	got := c.Extra(nil)
	if len(got) != maxExtra || len(got[0]) > maxExtraLen+20 || !utf8.ValidString(got[0]) {
		t.Fatalf("%d lines of %d bytes", len(got), len(got[0]))
	}
}

// Each secret has its own key.
func TestSecretsDiffer(t *testing.T) {
	k := NewKeys(func(label string) []byte { return []byte(label) })
	if k.ticketOf("lgn_a") == k.tokenOf("lgn_a") || k.ticketOf("lgn_a") == k.ticketOf("lgn_b") || len(k.ticketOf("lgn_a")) != 43 || len(k.tokenOf("lgn_a")) != 43 {
		t.Fatal("ticket and token")
	}
}
