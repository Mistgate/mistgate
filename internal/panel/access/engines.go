package access

import (
	"slices"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/enginever"
	"github.com/mistgate/mistgate/internal/panel/protocols/awg"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// nodeEngines is what each node last said of its engines, by node id (store.NodeEngines).
type nodeEngines map[string][]store.EngineRow

func (e nodeEngines) version(nodeID, protocol string) enginever.Version {
	for _, row := range e[nodeID] {
		if row.Protocol == protocol {
			return enginever.Parse(protocol, row.Version)
		}
	}
	return enginever.Version{}
}

// ofProfile groups the nodes of a profile by the version they run it with, the newest first. Two builds of one version are one
// group. AmneziaWG has none: people know it by 3.1 or 2.0, a setting of the profile, and a kernel module next to amneziawg-go
// is not a difference of versions.
func (e nodeEngines) ofProfile(protocol string, inbounds []store.AccessInbound) []*adminv1.ProfileEngine {
	if protocol == awg.ID {
		return nil
	}
	var out []*adminv1.ProfileEngine
	for _, in := range inbounds {
		v := e.version(in.NodeID, protocol).Version
		if v == "" {
			continue
		}
		at := slices.IndexFunc(out, func(g *adminv1.ProfileEngine) bool { return g.Version == v })
		if at < 0 {
			at = len(out)
			out = append(out, &adminv1.ProfileEngine{Version: v})
		}
		out[at].NodeIds = append(out[at].NodeIds, in.NodeID)
	}
	slices.SortStableFunc(out, func(a, b *adminv1.ProfileEngine) int { return enginever.Compare(b.Version, a.Version) })
	return out
}

// ofInbound is what the node runs this server with. AmneziaWG chooses between the kernel module and amneziawg-go when the
// server starts, so there the server's own report is asked, not the node's.
func (e nodeEngines) ofInbound(in *adminv1.Inbound) *adminv1.EngineVersion {
	v := e.version(in.NodeId, in.Protocol)
	if in.Protocol == awg.ID {
		v = enginever.Parse(awg.ID, in.GetAwg().GetBackendVersion())
	}
	return engineMsg(in.Protocol, v)
}

func engineMsg(protocol string, v enginever.Version) *adminv1.EngineVersion {
	return &adminv1.EngineVersion{Protocol: protocol, Version: v.Version, Build: v.Build, Kernel: v.Kernel}
}
