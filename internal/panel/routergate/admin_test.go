package routergate

import (
	"context"
	"errors"
	"testing"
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
	accounts := map[string]string{"dev_1": one, "dev_2": two}
	for name, c := range map[string]struct {
		issue, wild []string
		err         error
		want        string
	}{
		"ours":                   {issue: []string{line(one)}, want: CAAPresent},
		"both routers":           {issue: []string{line(two), line(one)}, want: CAAPresent},
		"wildcards forbidden":    {issue: []string{line(one)}, wild: []string{";"}, want: CAAPresent},
		"the same authority":     {issue: []string{line(one)}, wild: []string{"letsencrypt.org"}, want: CAAPresent},
		"no record":              {want: CAAAbsent},
		"only the other router":  {issue: []string{line(two)}, want: CAAAbsent},
		"another account":        {issue: []string{line(one), line(one + "9")}, want: CAAAbsent},
		"a longer account":       {issue: []string{line(one + "0")}, want: CAAAbsent},
		"an open line":           {issue: []string{line(one), "letsencrypt.org"}, want: CAAAbsent},
		"another authority":      {issue: []string{line(one), "ca.example.net"}, want: CAAAbsent},
		"a foreign wildcard":     {issue: []string{line(one)}, wild: []string{"ca.example.net"}, want: CAAAbsent},
		"any method":             {issue: []string{"letsencrypt.org; accounturi=" + one}, want: CAAAbsent},
		"one more parameter":     {issue: []string{line(one) + "; x=y"}, want: CAAAbsent},
		"the DNS did not answer": {err: errors.New("timeout"), want: CAAUnknown},
	} {
		a := Admin{LookupCAA: func(_ context.Context, name string) ([]string, []string, error) {
			if name != "r.example.com" {
				t.Errorf("asked %s: only the domain itself counts", name)
			}
			return c.issue, c.wild, c.err
		}}
		if got := a.ReadCAA(context.Background(), "r.example.com").State(one, accounts); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// Each secret has its own key.
func TestSecretsDiffer(t *testing.T) {
	k := NewKeys(func(label string) []byte { return []byte(label) })
	if k.ticketOf("lgn_a") == k.tokenOf("lgn_a") || k.ticketOf("lgn_a") == k.ticketOf("lgn_b") || len(k.ticketOf("lgn_a")) != 43 || len(k.tokenOf("lgn_a")) != 43 {
		t.Fatal("ticket and token")
	}
}
