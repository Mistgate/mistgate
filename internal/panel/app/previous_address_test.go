//go:build !js

package app

import (
	"strings"
	"testing"
)

// The subscriptions learn the previous address of the panel with the prefix of the links, and that there is none.
func TestSubscriptionsKnowThePreviousAddress(t *testing.T) {
	b, err := newBase(roleConfig(t, &edgeTickRemote{}))
	if err != nil {
		t.Fatal(err)
	}
	cfg := b.newSubParts(true, func() {}).cfg
	if got := cfg.PreviousBaseURL(); got != "" {
		t.Fatalf("without one: %q", got)
	}
	b.addr.SetPrevious("https://old.example.net")
	prefix := strings.TrimRight(roleSubPrefix, "/")
	if got, now := cfg.PreviousBaseURL(), cfg.BaseURLFunc(); got != "https://old.example.net"+prefix || now != "https://example.com"+prefix {
		t.Fatalf("previous %q, now %q", got, now)
	}
}
