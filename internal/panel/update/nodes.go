package update

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"slices"
	"sort"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/buildinfo"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// refBuilt is the build a node is compared with: the trusted bundle's, else this panel's own, so the page is useful
// before the first bundle exists.
func (s *Service) refBuilt(b *bundleState) int64 {
	if b != nil && b.trusted {
		return b.manifest.Built
	}
	return s.cfg.PanelBuilt
}

// nodeState picks the first state whose condition applies. updating: the node has a SENT or GATING step.
func nodeState(n store.NodeRow, connected, updating bool, ref int64) adminv1.NodeUpdateState {
	return nodeStateForCap(n, connected, updating, ref, agentcap.Update)
}

func nodeStateForCap(n store.NodeRow, connected, updating bool, ref int64, updateCap string) adminv1.NodeUpdateState {
	lu, hasLast := currentLastUpdate(n)
	switch {
	case updating:
		return adminv1.NodeUpdateState_NODE_UPDATE_STATE_UPDATING
	case !connected:
		return adminv1.NodeUpdateState_NODE_UPDATE_STATE_OFFLINE
	case n.AgentBuilt >= ref:
		return adminv1.NodeUpdateState_NODE_UPDATE_STATE_UP_TO_DATE
	case !slices.Contains(n.AgentCaps, updateCap):
		return adminv1.NodeUpdateState_NODE_UPDATE_STATE_UNSUPPORTED
	case hasLast && lu.Outcome == "rolled_back":
		return adminv1.NodeUpdateState_NODE_UPDATE_STATE_ROLLED_BACK
	case hasLast && lu.Outcome == "failed":
		return adminv1.NodeUpdateState_NODE_UPDATE_STATE_FAILED
	}
	return adminv1.NodeUpdateState_NODE_UPDATE_STATE_OUTDATED
}

// currentLastUpdate is the node's last_update while it still describes the node. A rolled_back or failed record left the
// node on FromBuilt; a node that runs another build has been updated (or rolled back) since, and the record is history
// (Hello carries the newer outcome only at the next connect, so right after a good update the old record is stale).
func currentLastUpdate(n store.NodeRow) (store.LastUpdateRow, bool) {
	lu, ok := n.LastUpdate()
	if ok && lu.Outcome != "ok" && lu.FromBuilt != 0 && lu.FromBuilt != n.AgentBuilt {
		return store.LastUpdateRow{}, false
	}
	return lu, ok
}

// nodeView is one node as the page and the rollout see it.
type nodeView struct {
	row       store.NodeRow
	connected bool
	state     adminv1.NodeUpdateState
	inbounds  int    // enabled inbounds
	online    int    // distinct users online now
	arch      string // GOARCH from the node's facts; read only for a node that must be updated by hand
	updateCap string
}

// nodes lists the active nodes with their update state. steps are those of the active rollout (nil = none).
func (s *Service) nodes(ctx context.Context, b *bundleState, steps []store.StepRow) ([]nodeView, error) {
	rows, err := s.st.Nodes(ctx, false)
	if err != nil {
		return nil, err
	}
	liveRows, err := s.fl.Live(ctx)
	if err != nil {
		return nil, err
	}
	liveByID := make(map[string]store.NodeLiveRow, len(liveRows))
	for _, live := range liveRows {
		liveByID[live.NodeID] = live
	}
	ref := s.refBuilt(b)
	updateCap := s.updateCap()
	busy := updatingSet(steps)
	var out []nodeView
	for _, n := range rows {
		if n.State != "active" { // pending: no agent yet
			continue
		}
		live := liveByID[n.ID]
		var users map[string]int64
		if live.Connected && live.UsersJSON != "" {
			_ = json.Unmarshal([]byte(live.UsersJSON), &users)
		}
		in, err := s.st.FleetInbounds(ctx, n.ID, true)
		if err != nil {
			return nil, err
		}
		v := nodeView{row: n, connected: live.Connected, state: nodeStateForCap(n, live.Connected, busy[n.ID], ref, updateCap), inbounds: len(in), online: len(users), updateCap: updateCap}
		if v.state == adminv1.NodeUpdateState_NODE_UPDATE_STATE_UNSUPPORTED { // the page builds its manual commands from it
			f, err := s.st.NodeFacts(ctx, n.ID)
			if err != nil {
				return nil, err
			}
			v.arch = f.Arch
		}
		out = append(out, v)
	}
	return out, nil
}

// OutdatedAgents is the version of the release the nodes are compared with (the trusted bundle's, else this panel's own) and
// the names of the connected nodes that run an older build and could be updated. The Telegram alerts tell it once per version.
func (s *Service) OutdatedAgents(ctx context.Context) (version string, names []string) {
	b := s.bundleFor(ctx)
	version = s.cfg.PanelVersion
	if b != nil && b.trusted && b.manifest != nil {
		version = b.manifest.Version
	}
	views, err := s.nodes(ctx, b, nil)
	if err != nil {
		return "", nil
	}
	for _, v := range views {
		if v.state == adminv1.NodeUpdateState_NODE_UPDATE_STATE_OUTDATED {
			names = append(names, v.row.Name)
		}
	}
	sort.Strings(names)
	return version, names
}

// protoFor is proto for the caller of ctx: a token the owner has not allowed to see node addresses gets none.
func (v nodeView) protoFor(ctx context.Context) *adminv1.NodeUpdate {
	m := v.proto()
	if auth.HidesNodeAddresses(ctx) {
		m.Address, m.AddressHidden = "", true
		auth.CutMessage(ctx, m)
	}
	return m
}

// view is the admin message of a node.
func (v nodeView) proto() *adminv1.NodeUpdate {
	updateCap := v.updateCap
	if updateCap == "" {
		updateCap = agentcap.Update
	}
	m := &adminv1.NodeUpdate{
		NodeId: v.row.ID, Name: v.row.Name, Version: v.row.AgentVersion, Built: v.row.AgentBuilt,
		SupportsUpdate: slices.Contains(v.row.AgentCaps, updateCap), CrashGuard: slices.Contains(v.row.AgentCaps, agentcap.UpdateGuard),
		State: v.state, Inbounds: uint32(v.inbounds), OnlineUsers: uint32(v.online), Address: v.row.Address, Arch: v.arch,
	}
	if lu, ok := currentLastUpdate(v.row); ok {
		m.LastUpdate = &adminv1.LastUpdate{Outcome: lu.Outcome, FromVersion: lu.FromVersion, FromBuilt: lu.FromBuilt,
			ToVersion: lu.ToVersion, ToBuilt: lu.ToBuilt, Reason: lu.Reason, AtUnix: lu.AtUnix}
	}
	return m
}

// problemRank orders the page: problems first (FAILED, ROLLED_BACK, UPDATING, OUTDATED), then the rest by name.
func problemRank(s adminv1.NodeUpdateState) int {
	switch s {
	case adminv1.NodeUpdateState_NODE_UPDATE_STATE_FAILED:
		return 0
	case adminv1.NodeUpdateState_NODE_UPDATE_STATE_ROLLED_BACK:
		return 1
	case adminv1.NodeUpdateState_NODE_UPDATE_STATE_UPDATING:
		return 2
	case adminv1.NodeUpdateState_NODE_UPDATE_STATE_OUTDATED:
		return 3
	}
	return 4
}

func sortNodeViews(v []nodeView) {
	sort.SliceStable(v, func(i, j int) bool {
		ri, rj := problemRank(v[i].state), problemRank(v[j].state)
		if ri != rj {
			return ri < rj
		}
		return lowerLess(v[i].row.Name, v[j].row.Name)
	})
}

// fingerprint is buildinfo.KeyFingerprint: what the owner compares with the one `mistgate release keygen` printed.
func fingerprint(k ed25519.PublicKey) string { return buildinfo.KeyFingerprint(k) }
