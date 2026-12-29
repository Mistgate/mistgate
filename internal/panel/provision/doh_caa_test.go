package provision

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// Both wordings of a CAA record are read; a record that cannot be read, or a resolver that did not answer, is an error.
func TestDoHCAA(t *testing.T) {
	const line = "letsencrypt.org; validationmethods=tls-alpn-01; accounturi=https://acme-v02.api.letsencrypt.org/acme/acct/1"
	// flags 0, the tag's length, "issue", the value
	generic := fmt.Sprintf(`\\# %d 00 05 %x %x`, 7+len(line), "issue", line)
	for name, c := range map[string]struct {
		body        string
		status      int
		issue, wild []string
		found, bad  bool
	}{
		"text":        {body: `{"Status":0,"Answer":[{"type":5,"data":"other.example.com."},{"type":257,"data":"0 issue \"` + line + `\""},{"type":257,"data":"0 issuewild \";\""}]}`, issue: []string{line}, wild: []string{";"}, found: true},
		"generic":     {body: `{"Status":0,"Answer":[{"type":257,"data":"` + generic + `"}]}`, issue: []string{line}, found: true},
		"none":        {body: `{"Status":0}`},
		"no name":     {body: `{"Status":3}`},
		"unknown tag": {body: `{"Status":0,"Answer":[{"type":257,"data":"0 issue \"` + line + `\""},{"type":257,"data":"128 newthing \"x\""}]}`, found: true},
		"contact":     {body: `{"Status":0,"Answer":[{"type":257,"data":"0 iodef \"mailto:a@example.com\""}]}`, found: true},
		"servfail":    {body: `{"Status":2}`, bad: true},
		"garbage":     {body: `{"Status":0,"Answer":[{"type":257,"data":"\\# 3 00 09 61"}]}`, bad: true},
		"http":        {status: http.StatusBadGateway, bad: true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("name") != "r.example.com" || r.URL.Query().Get("type") != "CAA" {
				t.Errorf("query %s", r.URL.RawQuery)
			}
			if c.status != 0 {
				w.WriteHeader(c.status)
			}
			_, _ = w.Write([]byte(c.body))
		}))
		issue, wild, found, err := dohCAA(context.Background(), nil, srv.URL, "r.example.com")
		srv.Close()
		if (err != nil) != c.bad || found != c.found || !slices.Equal(issue, c.issue) || !slices.Equal(wild, c.wild) {
			t.Errorf("%s: %q %q %v %v", name, issue, wild, found, err)
		}
	}
}
