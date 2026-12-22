//go:build !js

package store

import "testing"

func TestSubMirrorStoreSQLite(t *testing.T) {
	subMirrorStoreProof(t, openTemp(t))
}
