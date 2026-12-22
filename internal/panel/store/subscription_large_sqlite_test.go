//go:build !js

package store

import "testing"

func TestSubscriptionLargeSQLite(t *testing.T) { subscriptionLargeProof(t, openTemp(t)) }
