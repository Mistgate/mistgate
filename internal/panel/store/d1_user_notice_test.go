//go:build js && wasm

package store

import "testing"

func TestD1ApplyUserNoticeChanges(t *testing.T) { userNoticeApplyProof(t, openD1Store(t)) }
