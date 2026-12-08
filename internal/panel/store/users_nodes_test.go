//go:build !js

package store

import "testing"

func TestUsersNodesSQLite(t *testing.T) { usersNodesStoreProof(t, openTemp) }
