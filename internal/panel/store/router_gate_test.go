//go:build !js

package store

import "testing"

func TestRouterGateStore(t *testing.T) { routerGateStoreProof(t, openTemp(t)) }
