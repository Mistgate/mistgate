//go:build !js

package store

import "testing"

func TestUserIncidentProofOnSQLite(t *testing.T) { userIncidentProof(t, openTemp(t)) }
