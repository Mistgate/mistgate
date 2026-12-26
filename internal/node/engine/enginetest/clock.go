// Package enginetest has the checks every engine passes the same way.
package enginetest

import (
	"context"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/node/engine"
)

// PanelClock is an engine.Env.Now that is not the host's clock.
func PanelClock() time.Time { return time.Now().Add(3 * time.Minute) }

// HostClock fails the test unless the inbounds of the engine and its open sessions, at least one of each, say on the host's
// clock since when they run. The engine's Env.Now is PanelClock, and nothing in the test is older than a minute.
func HostClock(t testing.TB, e engine.Engine) {
	t.Helper()
	c, err := e.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	health := e.Health()
	if len(c.Sessions) == 0 || len(health) == 0 {
		t.Fatalf("sessions %+v, health %+v: want one of each", c.Sessions, health)
	}
	check := func(what string, since time.Time) {
		if age := time.Since(since); age < 0 || age > time.Minute {
			t.Errorf("%s since %v, %v ago: not on the host's clock", what, since, age)
		}
	}
	for _, s := range c.Sessions {
		check("session of "+s.CredID, s.Since)
	}
	for _, h := range health {
		check("inbound "+h.InboundID, h.Since)
	}
}
