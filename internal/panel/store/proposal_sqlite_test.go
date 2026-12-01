//go:build !js

package store

import "testing"

func TestProposalStore(t *testing.T) { runProposalStoreTests(t, openTemp) }
