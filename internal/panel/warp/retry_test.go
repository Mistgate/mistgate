package warp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// Reads and the deletion of our own device are asked again after a failure that may pass, a few times; a registration and a
// license change never are.
func TestOnlySafeCallsAreRepeated(t *testing.T) {
	const notFound = `{"result":null,"success":false,"errors":[{"code":1006,"message":"Registration not found"}],"messages":[]}`
	var calls int
	var answers []func(http.ResponseWriter)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		answer := answers[min(calls, len(answers)-1)]
		calls++
		answer(w)
	}))
	defer srv.Close()
	status := func(code int, after, body string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			if after != "" {
				w.Header().Set("Retry-After", after)
			}
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		}
	}
	bad, gone := status(502, "", "bad gateway"), status(404, "", notFound)
	get := func(c *Client) error { _, err := c.Get(t.Context(), Defaults(), "d", "t"); return err }
	del := func(c *Client) error { return c.Delete(t.Context(), Defaults(), "d", "t") }
	post := func(c *Client) error {
		_, err := c.Register(t.Context(), Defaults(), testPeerKey, time.Now())
		return err
	}
	put := func(c *Client) error { return c.SetLicense(t.Context(), Defaults(), "d", "t", keyOne) }
	half, second := 500*time.Millisecond, time.Second
	for name, c := range map[string]struct {
		call    func(*Client) error
		answers []func(http.ResponseWriter)
		calls   int
		status  int // of the error, 0: none
		waits   []time.Duration
	}{
		"a read, three times at most":     {get, []func(http.ResponseWriter){bad}, 3, 502, []time.Duration{half, second}},
		"a read, 408":                     {get, []func(http.ResponseWriter){status(408, "", ""), gone}, 2, 404, []time.Duration{half}},
		"a deletion that went through":    {del, []func(http.ResponseWriter){bad, gone}, 2, 0, []time.Duration{half}},
		"a deletion, somebody else's 404": {del, []func(http.ResponseWriter){status(404, "", "Not Found")}, 1, 404, nil},
		"a refusal is final":              {get, []func(http.ResponseWriter){status(403, "", "")}, 1, 403, nil},
		"429 without a time":              {get, []func(http.ResponseWriter){status(429, "", "")}, 1, 429, nil},
		"429 with a short time":           {get, []func(http.ResponseWriter){status(429, "3", ""), gone}, 2, 404, []time.Duration{3 * second}},
		"503 with a time over the budget": {get, []func(http.ResponseWriter){status(503, "60", "")}, 1, 503, nil},
		"a registration":                  {post, []func(http.ResponseWriter){bad}, 1, 502, nil},
		"a registration, 408":             {post, []func(http.ResponseWriter){status(408, "", "")}, 1, 408, nil},
		"a license":                       {put, []func(http.ResponseWriter){bad}, 1, 502, nil},
	} {
		t.Run(name, func(t *testing.T) {
			calls, answers = 0, c.answers
			var waits []time.Duration
			client := NewClientFor(srv.URL, srv.Client())
			client.sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
			err := c.call(client)
			if apiStatus(err) != c.status || (err == nil) != (c.status == 0) {
				t.Errorf("err = %v, want status %d", err, c.status)
			}
			if calls != c.calls || !slices.Equal(waits, c.waits) {
				t.Errorf("%d calls, waits %v; want %d, %v", calls, waits, c.calls, c.waits)
			}
		})
	}
}

// Cloudflare's text goes to the log without our token and key, whole or in part, wherever they stand in it.
func TestRefusalKeepsSecretsOutOfTheLog(t *testing.T) {
	const token = "tok-SECRET-1"
	var cut bool
	var secrets string // where the text is cut short
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		body := `{"success":false,"errors":[{"code":1001,"message":"` + strings.Repeat("x", 195) + secrets + `"}]}`
		if cut {
			w.Header().Set("Content-Length", "9999") // the connection ends before that
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := NewClientFor(srv.URL, srv.Client())
	for i := range 4 {
		cut, secrets = i%2 == 1, token+keyOne
		if i > 1 {
			secrets = keyOne + token
		}
		err := c.SetLicense(t.Context(), Defaults(), "d", token, keyOne)
		if apiStatus(err) != http.StatusUnauthorized || strings.Contains(err.Error(), "tok-") || strings.Contains(err.Error(), keyOne[:4]) || len(err.Error()) > 250 {
			t.Errorf("cut off %v: %v", cut, err)
		}
		if revoked(err) == cut {
			t.Errorf("cut off %v: revoked = %v", cut, !cut)
		}
	}
}

type tripper func(*http.Request) (*http.Response, error)

func (f tripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type timeoutError struct{ error }

func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// A call that hangs is cut off early enough for another try, all within the limit of the account's check.
func TestTimeoutIsRepeatedWithinTheLimit(t *testing.T) {
	for name, want := range map[string]int{http.MethodGet: 3, http.MethodPost: 1} {
		calls := 0
		c := NewClientFor("http://api.example.com", &http.Client{Transport: tripper(func(r *http.Request) (*http.Response, error) {
			calls++
			end, ok := r.Context().Deadline()
			if left := time.Until(end); r.Method == http.MethodGet && (!ok || left > tryTimeout) {
				t.Errorf("a try may take %v", left)
			}
			return nil, timeoutError{errors.New("i/o timeout")}
		})})
		c.sleep = func(ctx context.Context, _ time.Duration) error {
			if end, ok := ctx.Deadline(); !ok || time.Until(end) > retryBudget {
				t.Error("the tries have no common limit")
			}
			return nil
		}
		var err error
		if name == http.MethodGet {
			_, err = c.Get(t.Context(), Defaults(), "d", "t")
		} else {
			_, err = c.Register(t.Context(), Defaults(), testPeerKey, time.Now())
		}
		if !errors.Is(err, errTimedOut) || calls != want {
			t.Errorf("%s: %d calls, %v; want %d", name, calls, err, want)
		}
	}
	if retryBudget >= accountCheckTimeout {
		t.Error("the check of an account ends before its last try")
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{"": 0, "5": 5 * time.Second, " 5 ": 5 * time.Second, "-5": 0, "soon": 0, "99999999999999": 0,
		"Sun, 27 Dec 2026 12:01:00 GMT": time.Minute, "Sun, 27 Dec 2026 11:59:00 GMT": 0} {
		if got := retryAfter(v, now); got != want {
			t.Errorf("%q = %v, want %v", v, got, want)
		}
	}
}

// A 401, 404 or 410 that is not the API's own answer says nothing about the account: it is not marked and not replaced.
func TestSomebodyElsesPageDoesNotRevoke(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusGone} {
		e := newEnv(t)
		node := e.addNode("de1")
		if _, err := e.register(node); err != nil {
			t.Fatal(err)
		}
		e.autoReregister()
		e.cf.getStatus, e.cf.foreign = status, true
		_, err := e.rpc().RefreshWarp(e.ctx, connect.NewRequest(&adminv1.RefreshWarpRequest{NodeId: node}))
		if c, msg := code(err); c != connect.CodeUnavailable || msg == "account_revoked" {
			t.Errorf("%d: refresh = %v %q", status, c, msg)
		}
		if row, _ := e.st.WarpAccount(e.ctx, node); row.Attention != "" {
			t.Errorf("%d: attention after a refresh = %q", status, row.Attention)
		}
		if err := e.s.NeedsAttention(e.ctx, node, "down_after_ladder"); err != nil {
			t.Fatal(err)
		}
		if ok, err := e.s.AutoReregister(e.ctx, node); ok || err != nil {
			t.Errorf("%d: replaced = %v, %v", status, ok, err)
		}
		if row, _ := e.st.WarpAccount(e.ctx, node); row.Attention != attentionUnanswered || e.cf.count("POST") != 1 {
			t.Errorf("%d: attention %q, %d registrations", status, row.Attention, e.cf.count("POST"))
		}
		for _, page := range []string{"", "<html>blocked</html>", `{"errors":[{"code":1,"message":"no route"}]}`, `{"success":true,"errors":[{"code":1}]}`, `{"success":false,"errors":[]}`} {
			if revoked(apiError(status, []byte(page))) {
				t.Errorf("%d: %q revokes the account", status, page)
			}
		}
		if why := licenseFailure(apiError(status, []byte("Not Found"))); why != "license_rejected" {
			t.Errorf("%d: a license refusal reads %q", status, why)
		}
	}
}
