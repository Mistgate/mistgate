//go:build js && wasm

package store

import "testing"

func TestD1ApplyUserNoticeChanges(t *testing.T) { userNoticeApplyProof(t, openD1Store(t)) }
func TestD1UserJournalPurge(t *testing.T)       { userJournalPurgeProof(t, openD1Store(t)) }
func TestD1UserJournalEdit(t *testing.T)        { userJournalEditProof(t, openD1Store(t)) }
func TestD1UserNoticeHistory(t *testing.T)      { userNoticeHistoryProof(t, openD1Store(t)) }
func TestD1UserApp(t *testing.T)                { userAppProof(t, openD1Store(t)) }
func TestD1UserBroadcast(t *testing.T)          { userBroadcastProof(t, openD1Store(t)) }
