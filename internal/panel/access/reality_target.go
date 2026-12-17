package access

import (
	"slices"

	"connectrpc.com/connect"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/protocols"
)

// realityTargetAgentRefusal refuses a target set on a node whose agent is known not to take it (agent_too_old); an agent whose
// capabilities are not known yet (it never connected) is not refused, the inbound waits for it.
func realityTargetAgentRefusal(agentCaps []string, target string) error {
	if target == "" || len(agentCaps) == 0 || slices.Contains(agentCaps, agentcap.VLESSTarget) {
		return nil
	}
	return coded(connect.CodeFailedPrecondition, "agent_too_old")
}

// mistAgentRefusal refuses a Mist profile on a node whose agent is known not to list mist/1 (agent_too_old), so that the
// wizard's check says so before the click instead of the inbound failing after it; an agent whose capabilities are not known yet
// (it never connected) is not refused, the inbound waits for it.
func mistAgentRefusal(agentCaps []string, protocol string) error {
	if protocol != protocols.MistID || len(agentCaps) == 0 || slices.Contains(agentCaps, agentcap.Mist) {
		return nil
	}
	return coded(connect.CodeFailedPrecondition, "agent_too_old")
}
