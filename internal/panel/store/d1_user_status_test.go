//go:build js && wasm

package store

import "testing"

func TestD1UserStatus(t *testing.T) { userStatusProof(t, openD1Store(t)) }
