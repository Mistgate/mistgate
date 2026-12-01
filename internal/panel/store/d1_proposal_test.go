//go:build js && wasm

package store

import "testing"

func TestD1ProposalStore(t *testing.T) { runProposalStoreTests(t, openD1Store) }
