//go:build !js

package store

import "testing"

func TestRouterStore(t *testing.T) { routerStoreProof(t, openTemp(t)) }
