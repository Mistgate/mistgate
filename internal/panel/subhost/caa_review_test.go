//go:build !js

package subhost

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	subhostv1 "github.com/mistgate/mistgate/gen/mistgate/subhost/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

const reviewCAAValue = "letsencrypt.org; accounturi=" + testAccount + "; validationmethods=tls-alpn-01"

func TestCAAUsesOnlyTheNearestRRset(t *testing.T) {
	const domain, parent = "sub.example.com", "example.com"
	type answer struct {
		issue []string
		found bool
		err   error
	}
	restricted := answer{issue: []string{reviewCAAValue}, found: true}
	multiple := answer{issue: []string{reviewCAAValue, "pki.goog"}, found: true}
	for _, tt := range []struct {
		name string
		dns  map[string]answer
		want string
	}{
		{"inherit restriction", map[string]answer{parent: restricted}, "present"},
		{"ignore parent", map[string]answer{domain: restricted, parent: multiple}, "present"},
		{"extra issuer", map[string]answer{domain: multiple, parent: restricted}, "absent"},
		{"extra inherited issuer", map[string]answer{parent: multiple}, "absent"},
		{"duplicate issue value", map[string]answer{domain: {issue: []string{reviewCAAValue, reviewCAAValue}, found: true}}, "absent"},
		{"nearer non-issue CAA", map[string]answer{domain: {found: true}, parent: restricted}, "absent"},
		{"nearer lookup failure", map[string]answer{domain: {err: errors.New("DNS lookup failed")}, parent: restricted}, "unknown"},
		{"issuer case and spacing", map[string]answer{domain: {issue: []string{"LETsEncrypt.org; accounturi=" + testAccount + ";validationmethods=tls-alpn-01"}, found: true}}, "present"},
		{"account URI path case", map[string]answer{domain: {issue: []string{"letsencrypt.org; accounturi=https://acme.test/acme/ACCT/1; validationmethods=tls-alpn-01"}, found: true}}, "absent"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &Service{account: testAccount, caaCache: make(map[string]caaEntry), cfg: Config{
				Now: time.Now,
				CAA: func(_ context.Context, name string) ([]string, bool, error) {
					a := tt.dns[name]
					return a.issue, a.found, a.err
				},
			}}
			if _, got := s.caa(context.Background(), domain); got != tt.want {
				t.Fatalf("CAA status = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestReadyHostCAAWarnsOncePerConfirmedLoss(t *testing.T) {
	e := newEnv(t)
	node := e.node("a", "203.0.113.1", allCaps, true)
	const domain = "sub.example.com"
	e.svc.upSeam = func(string) bool { return true }
	e.seePanelCert(domain)
	e.svc.account = testAccount
	var values []string
	var lookupErr error
	e.svc.cfg.CAA = func(_ context.Context, name string) ([]string, bool, error) {
		if name == domain {
			return values, len(values) > 0, lookupErr
		}
		return nil, false, nil
	}
	if err := e.set(node, domain, true); err != nil {
		t.Fatal(err)
	}
	e.svc.checkReady(e.ctx) // absence before readiness is not a loss warning
	if rows := e.wantCAALossWarnings(domain); len(rows) != 0 {
		t.Fatalf("warned before readiness: %+v", rows)
	}
	e.ready()
	readyAt, link := e.state().ReadyAt, e.fl.link
	poll := func(issue []string, err error, count int) {
		t.Helper()
		values, lookupErr = issue, err
		e.clock.Add(int64(caaTTL / time.Second))
		e.svc.checkReady(e.ctx)
		rows := e.wantCAALossWarnings(domain)
		if len(rows) != count {
			t.Fatalf("got %d CAA warnings, want %d (issue %v, error %v)", len(rows), count, issue, err)
		}
		for _, row := range rows {
			if row.NodeID != node {
				t.Fatalf("warning for %q, want %q", row.NodeID, node)
			}
		}
		if s := e.state(); s.ReadyAt != readyAt || s.PublicURL != "https://"+domain || e.addr.PublicURL() != s.PublicURL || e.fl.link != link {
			t.Fatalf("CAA warning changed active routing: ready at %q, stored URL %q, live URL %q, link changed %t", s.ReadyAt, s.PublicURL, e.addr.PublicURL(), e.fl.link != link)
		}
	}
	timeout := errors.New("DNS lookup failed")
	poll(nil, timeout, 0)
	poll(nil, nil, 1)
	poll([]string{reviewCAAValue, "pki.goog"}, nil, 1)
	poll(nil, timeout, 1)
	poll(nil, nil, 1)
	poll([]string{reviewCAAValue}, nil, 1)
	poll([]string{reviewCAAValue, "pki.goog"}, nil, 2)
}

func TestReadyHostCAALossRespectsWaiver(t *testing.T) {
	e := newEnv(t)
	node := e.node("a", "203.0.113.1", allCaps, true)
	const domain = "sub.example.com"
	e.svc.upSeam = func(string) bool { return true }
	publishCAA(e.svc, domain)
	if err := e.set(node, domain, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.rpc.WaiveSubscriptionHostCAA(e.ctx, connect.NewRequest(&subhostv1.WaiveSubscriptionHostCAARequest{})); err != nil {
		t.Fatal(err)
	}
	e.ready()
	e.svc.checkReady(e.ctx)
	e.svc.cfg.CAA = func(context.Context, string) ([]string, bool, error) { return nil, false, nil }
	e.clock.Add(int64(caaTTL / time.Second))
	e.svc.checkReady(e.ctx)
	if rows := e.wantCAALossWarnings(domain); len(rows) != 0 {
		t.Fatalf("warned despite a valid waiver: %+v", rows)
	}
	e.svc.caaMu.Lock()
	e.svc.account = "https://acme.test/acme/acct/2"
	e.svc.caaMu.Unlock()
	e.svc.checkReady(e.ctx)
	if rows := e.wantCAALossWarnings(domain); len(rows) != 1 || rows[0].NodeID != node {
		t.Fatalf("want one warning after the account changed: %+v", rows)
	}
}

func TestCAALossWarningFollowsCurrentRole(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", "203.0.113.1", allCaps, true)
	b := e.node("b", "203.0.113.2", allCaps, true)
	const domain = "sub.example.com"
	e.svc.upSeam = func(string) bool { return true }
	e.svc.account = testAccount
	setReady := func(node, name string) {
		t.Helper()
		if err := e.set(node, name, true); err != nil {
			t.Fatal(err)
		}
		e.ready()
	}
	finish := func() {
		t.Helper()
		if _, err := e.rpc.FinishSubscriptionHostChange(e.ctx, connect.NewRequest(&subhostv1.FinishSubscriptionHostChangeRequest{Force: true})); err != nil {
			t.Fatal(err)
		}
	}
	wantWarnings := func(node, name string, count int) {
		t.Helper()
		e.svc.checkReady(e.ctx)
		rows := e.wantCAALossWarnings("")
		if len(rows) != count || rows[0].NodeID != node || rows[0].Params["domain"] != name {
			t.Fatalf("want %d warnings, latest for node %q domain %q; got %+v", count, node, name, rows)
		}
	}
	setReady(a, domain)
	wantWarnings(a, domain, 1)
	e.svc.refresh(e.ctx)
	wantWarnings(a, domain, 1)
	if _, err := e.rpc.StartSubscriptionHostMove(e.ctx, connect.NewRequest(&subhostv1.StartSubscriptionHostMoveRequest{NodeId: b})); err != nil {
		t.Fatal(err)
	}
	wantWarnings(a, domain, 1) // still the same current role
	finish()
	wantWarnings(b, domain, 2)
	for i, name := range []string{domain, "other.example.com"} {
		if _, err := e.rpc.DisableSubscriptionHost(e.ctx, connect.NewRequest(&subhostv1.DisableSubscriptionHostRequest{Force: true})); err != nil {
			t.Fatal(err)
		}
		finish()
		// No readiness tick between removing the old role and setting up the new one.
		setReady(b, name)
		wantWarnings(b, name, 3+i)
	}
}

func (e *env) wantCAALossWarnings(domain string) []store.EventRow {
	e.t.Helper()
	rows, _, err := e.st.Events(e.ctx, store.EventFilter{Limit: 10, Match: &store.CodeMatch{Codes: []string{"sub_host_caa_lost"}}})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, row := range rows {
		if row.Severity != 2 || row.Source != "panel" || domain != "" && row.Params["domain"] != domain {
			e.t.Fatalf("invalid CAA warning: %+v", row)
		}
	}
	return rows
}
