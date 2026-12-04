//go:build js && wasm

package store

import "testing"

func TestD1UserStatus(t *testing.T) { userStatusProof(t, openD1Store(t)) }

func TestD1UserOwner(t *testing.T) { userOwnerProof(t, openD1Store(t)) }

func TestD1UserDraft(t *testing.T) { userDraftProof(t, openD1Store(t)) }

func TestD1UserIncident(t *testing.T) { userIncidentProof(t, openD1Store(t)) }
