//go:build !js

package subhost

import (
	"context"
	"testing"
	"time"
)

// Health is what the status of the integrations reads of the host: what the last readiness pass saw, nothing looked up.
func TestHealthFollowsTheReadinessPass(t *testing.T) {
	e := newEnv(t)
	if h := e.svc.Health(); h != (Health{}) {
		t.Fatalf("before the first pass: %+v", h)
	}
	node := e.node("a", "203.0.113.1", allCaps, true)
	const domain = "sub.example.com"
	up := true
	e.svc.upSeam = func(string) bool { return up }
	e.seePanelCert(domain)
	e.svc.account = testAccount
	var values []string
	e.svc.cfg.CAA = func(_ context.Context, name string) ([]string, bool, error) {
		if name == domain {
			return values, len(values) > 0, nil
		}
		return nil, false, nil
	}
	pass := func() Health {
		t.Helper()
		e.clock.Add(int64(caaTTL / time.Second))
		e.svc.checkReady(e.ctx)
		return e.svc.Health()
	}

	if err := e.set(node, domain, true); err != nil {
		t.Fatal(err)
	}
	if h := pass(); h.State == "" || h.State == "off" || h.Ready {
		t.Errorf("a host that is set but not ready: %+v", h)
	}
	e.ready()
	values = []string{reviewCAAValue}
	if h := pass(); !h.Ready || h.CAALost || h.CertMissing || !h.BridgeDownSince.IsZero() {
		t.Errorf("a healthy ready host: %+v", h)
	}

	values = nil // the CAA record is gone
	if h := pass(); !h.CAALost {
		t.Errorf("a lost CAA record: %+v", h)
	}
	values = []string{reviewCAAValue}
	if h := pass(); h.CAALost {
		t.Errorf("the CAA record is back: %+v", h)
	}

	up = false
	first := pass()
	if first.BridgeDownSince.IsZero() {
		t.Fatalf("the bridge is down and the pass did not see it: %+v", first)
	}
	if again := pass(); !again.BridgeDownSince.Equal(first.BridgeDownSince) {
		t.Errorf("the time the bridge went down moved: %v then %v", first.BridgeDownSince, again.BridgeDownSince)
	}
	up = true
	if h := pass(); !h.BridgeDownSince.IsZero() {
		t.Errorf("the bridge is back: %+v", h)
	}

	e.svc.tun.seen(domain, nil) // the panel holds no usable certificate for the subdomain
	if h := pass(); !h.CertMissing {
		t.Errorf("no certificate: %+v", h)
	}
}
