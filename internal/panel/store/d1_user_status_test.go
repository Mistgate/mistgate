//go:build js && wasm

package store

import "testing"

func TestD1UserStatus(t *testing.T) { userStatusProof(t, openD1Store(t)) }

func TestD1KeyDownWireGuard(t *testing.T) { keyDownWireGuardProof(t, openD1Store(t)) }

func TestD1UserOwner(t *testing.T) { userOwnerProof(t, openD1Store(t)) }

func TestD1UserDraft(t *testing.T) { userDraftProof(t, openD1Store(t)) }

func TestD1UserIncident(t *testing.T) { userIncidentProof(t, openD1Store(t)) }

func TestD1UserIncidentScope(t *testing.T) { userIncidentScopeProof(t, openD1Store(t)) }

func TestD1UserIncidentScopeFleet(t *testing.T) { userIncidentScopeFleetProof(t, openD1Store(t)) }

func TestD1UserIncidentScopePage(t *testing.T) { userIncidentScopePageProof(t, openD1Store(t)) }
