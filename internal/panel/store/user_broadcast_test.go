//go:build !js

package store

import "testing"

func TestUserBroadcastProofOnSQLite(t *testing.T) { userBroadcastProof(t, openTemp(t)) }
