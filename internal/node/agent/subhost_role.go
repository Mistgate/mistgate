package agent

import (
	"slices"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/plugin"
	"google.golang.org/protobuf/proto"
)

// The subscription host role (agent.proto "SUBSCRIPTION HOST"). The panel sends it in NodeSettings.sub_host; the agent keeps
// a copy in agent.json (Meta.SubHost), because the host's own session to the panel runs through the role: after a restart it
// must route the subscription names and accept the panel before it has heard from the panel.

// SubHostMeta is the role as agent.json keeps it. Path is a secret (the file is 0600) and is never logged.
type SubHostMeta struct {
	Names           []string           `json:"names"`
	Path            string             `json:"path"`
	SiteName        string             `json:"site_name,omitempty"`
	ControlCapacity uint32             `json:"control_capacity,omitempty"`
	ControlAgents   []subHostAgentMeta `json:"control_agents,omitempty"`
}

type subHostAgentMeta struct {
	NodeID         string `json:"node_id"`
	Serial         string `json:"serial"`
	ValidUntilUnix int64  `json:"valid_until_unix"`
}

func subHostMetaOf(r *pb.SubHostRole) *SubHostMeta {
	if r == nil || len(r.Names) == 0 || r.Path == "" {
		return nil
	}
	m := &SubHostMeta{Names: slices.Clone(r.Names), Path: r.Path, SiteName: r.SiteName, ControlCapacity: r.ControlCapacity}
	if len(r.ControlAgents) != 0 {
		m.ControlAgents = make([]subHostAgentMeta, 0, len(r.ControlAgents))
		for _, id := range r.ControlAgents {
			if id.GetNodeId() != "" && id.GetSerial() != "" && id.GetValidUntilUnix() > 0 {
				m.ControlAgents = append(m.ControlAgents, subHostAgentMeta{
					NodeID: id.GetNodeId(), Serial: id.GetSerial(), ValidUntilUnix: id.GetValidUntilUnix(),
				})
			}
		}
	}
	return m
}

func sameSubHostFrontRole(a, b *SubHostMeta) bool {
	if a == nil || b == nil {
		return a == b
	}
	return slices.Equal(a.Names, b.Names) && a.Path == b.Path && a.SiteName == b.SiteName && a.ControlCapacity == b.ControlCapacity
}

// role is the plugin's view of m.
func (m *SubHostMeta) role() plugin.SubHostRole {
	return plugin.SubHostRole{Names: slices.Clone(m.Names), Path: m.Path, SiteName: m.SiteName, ControlCapacity: m.ControlCapacity}
}

// hostRole is the node's subscription host role, ok false when it is none.
func (a *Agent) hostRole() (plugin.SubHostRole, bool) {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	if a.meta.SubHost == nil {
		return plugin.SubHostRole{}, false
	}
	return a.meta.SubHost.role(), true
}

// authorizeSubHostAgent uses only the current persisted role and certificate-pair allowlist.
func (a *Agent) authorizeSubHostAgent(nodeID, serial string) bool {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	if a.meta.SubHost == nil || nodeID == "" || serial == "" {
		return false
	}
	now := a.now().Unix()
	for _, id := range a.meta.SubHost.ControlAgents {
		if id.NodeID == nodeID && id.Serial == serial && now < id.ValidUntilUnix {
			return true
		}
	}
	return false
}

// applySubHost saves the role and access together to agent.json before exposing either one. changed means
// the role itself changed and the fronts must be planned again.
func (a *Agent) applySubHost(st *pb.NodeSettings) (changed bool) {
	if st == nil {
		return false
	}
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	return a.applySubHostLocked(st)
}

func (a *Agent) applySubHostLocked(st *pb.NodeSettings) bool {
	a.pendingSubHost = nil
	if st.GetSubHostPending() {
		return false
	}
	next := subHostMetaOf(st.GetSubHost())
	role, access := a.meta.SubHost, a.meta.SubHostAccess
	changed := !sameSubHostFrontRole(role, next)
	roleChanged := changed || (role != nil && !slices.Equal(role.ControlAgents, next.ControlAgents))
	accessChanged := !proto.Equal(access, st.GetSubHostAccess())
	if !roleChanged && !accessChanged {
		return false
	}
	if roleChanged {
		a.meta.SubHost = next
	}
	if accessChanged {
		a.meta.SubHostAccess = proto.CloneOf(st.GetSubHostAccess())
	}
	if err := saveMeta(a.cfg.StateDir, &a.meta); err != nil {
		a.log.Error("subscription host role not saved", "code", "sub_host_role_not_saved", "err", err)
		a.meta.SubHost, a.meta.SubHostAccess = role, access
		a.pendingSubHost = st
		return false
	}
	if !changed {
		return false
	}
	if next == nil {
		a.log.Info("subscription host role removed")
	} else {
		a.log.Info("subscription host role set", "names", next.Names) // never the path
	}
	return true
}

// Retry a failed metadata write even if the panel has no reason to send the settings again.
func (a *Agent) retrySubHost() {
	a.metaMu.Lock()
	changed := a.pendingSubHost != nil && a.applySubHostLocked(a.pendingSubHost)
	a.metaMu.Unlock()
	if changed {
		a.subHostChanged()
	}
}

// subHostChanged asks the worker for a sweep, which plans the fronts again with the new role; a busy worker gets to it on
// its next tick.
func (a *Agent) subHostChanged() {
	if a.jobs == nil {
		return
	}
	select {
	case a.jobs <- job{sweep: true}:
	default:
	}
}

func (a *Agent) subHostAccess() *pb.SubHostAccess {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	return a.meta.SubHostAccess // immutable after publication
}
