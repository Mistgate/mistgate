//go:build !js

package store

import "testing"

func TestSilentPortsSQLite(t *testing.T) {
	silentPortStoreProof(t, openTemp(t))
}
