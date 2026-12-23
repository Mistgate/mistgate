package subs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/httpserver"
	"github.com/mistgate/mistgate/internal/subclient"
)

// twoMirrors trusts the passes "nod_a" and "nod_b".
type twoMirrors struct{}

func (twoMirrors) Node(_ context.Context, header string) (string, bool) { return header, true }

// Guesses made through a mirror count against that mirror's client: they block neither the same address coming directly nor
// anyone behind another mirror, and another client of the same mirror keeps its own count. The answers are marked.
func TestMirrorClientsHaveTheirOwnLimits(t *testing.T) {
	r := newRig(t, func(c *Config) { c.ClientIP, c.MissLimit, c.BlockFor = nil, 2, 15*time.Minute })
	misses := &countingMissLimiter{Limiter: r.h.(*handler).cfg.Limiter}
	r.h.(*handler).cfg.Limiter = misses
	off := httpserver.Rate{PerSecond: -1}
	srv, err := httpserver.NewPublic(httpserver.Config{
		PublicMounts: map[string]http.Handler{"/s3cr3t/": r.h}, Mirrors: twoMirrors{}, MirrorPrefix: "/s3cr3t/",
		Limits: httpserver.Limits{Public: off, Mirror: off},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	guesses := 0
	get := func(node, ip, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/s3cr3t/"+token, nil)
		req.RemoteAddr = ip + ":1234"
		if node != "" {
			req.RemoteAddr = "192.0.2.1:1234"
			req.Header.Set(subclient.MirrorHeader, node)
			req.Header.Set(subclient.MirrorClientHeader, ip)
		}
		rec := httptest.NewRecorder()
		srv.Public().ServeHTTP(rec, req)
		return rec
	}
	// counted reports whether a guess is still counted, that is, whether its sender is not blocked yet.
	counted := func(node, ip string) bool {
		guesses++
		before := misses.byName["subscription-miss"]
		get(node, ip, unknownToken(guesses))
		return misses.byName["subscription-miss"] != before
	}
	const ip = "198.51.100.7"
	rec := get("nod_a", ip, unknownToken(0))
	if rec.Code != 404 || rec.Body.Len() != 0 || rec.Header().Get(subclient.MirrorHeader) != "decoy" {
		t.Fatalf("decoy: %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	if !counted("nod_a", ip) || counted("nod_a", ip) {
		t.Fatal("two guesses did not block the mirror's client")
	}
	for name, who := range map[string][2]string{
		"the address itself":        {"", ip},
		"another client":            {"nod_a", "198.51.100.8"},
		"the address, other mirror": {"nod_b", ip},
	} {
		if !counted(who[0], who[1]) {
			t.Errorf("%s is blocked too", name)
		}
	}
	rec = get("nod_a", ip, tokA)
	if rec.Code != 200 || rec.Header().Get(subclient.MirrorHeader) != "pass" || rec.Body.Len() == 0 {
		t.Fatalf("an active link: %d %v", rec.Code, rec.Header())
	}
}
