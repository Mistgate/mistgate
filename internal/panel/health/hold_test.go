package health

import (
	"context"
	"testing"
)

// A source that cannot read holds its open alerts: a failed read is not the problem going away.
func TestReadErrorHoldsTheAlerts(t *testing.T) {
	var told []Transition
	country := CountryConfig{Unknown: true}
	var external []ExternalState
	held := true
	e := newEnv(t, func(c *Config) {
		c.Country = func(context.Context) (CountryConfig, CountrySource) { return country, nil }
		c.External = func(context.Context) []ExternalState { return external }
		c.OnTransition = func(tr Transition) { told = append(told, tr) }
	})
	e.node("de1", "hetzner", true)
	n := e.clock.Now().Unix()
	for _, a := range [][2]string{{"alt_1", kCountryBlocked}, {"alt_2", kWarpReach}} {
		e.exec(`INSERT INTO health_alert (id, kind, severity, node_id, title_key, why_key, first_seen, last_seen, created_at, opened_at)
			VALUES (?, ?, 3, 'de1', 't', 'w', ?, ?, ?, ?)`, a[0], a[1], n-3600, n, n, n-3600)
	}
	e.s.AddConditionSource(func(context.Context) []ExtCond {
		if held {
			return []ExtCond{{Kind: kWarpReach, Hold: true}}
		}
		return nil
	})
	e.evaluate()
	country, external = CountryConfig{}, []ExternalState{{Unknown: true}}
	e.evaluate()
	if len(told) > 0 || len(e.active()) != 2 {
		t.Fatalf("after failed reads: told %v, open %v", told, e.active())
	}
	external, held = nil, false // the reads work and say the check is off and the site answers
	e.evaluate()
	if len(e.active()) != 0 {
		t.Fatalf("open %v", e.active())
	}
}
