package store

import (
	"context"
	"errors"
)

// SettingAssistantNodeAddresses is the panel-wide owner setting: "1" lets the built-in assistant (a turn and its
// follow-ups, never a scheduled task) see node addresses and certificate pins. Missing is off.
const SettingAssistantNodeAddresses = "assistant.node_addresses"

// AssistantNodeAddresses reports whether the owner allows the built-in assistant to see node addresses. A missing
// setting is off; a read error is returned for the caller to treat as off.
func (s *Store) AssistantNodeAddresses(ctx context.Context) (bool, error) {
	v, err := s.Setting(ctx, SettingAssistantNodeAddresses)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return v == "1", nil
}
