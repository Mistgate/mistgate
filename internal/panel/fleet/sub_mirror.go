package fleet

import (
	"context"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The subscription mirrors on the fleet's side (ADR 0020): the role of a chosen node and what it reports. The records
// themselves are SessionCore.subMirrorSync.

// settingsFor is nodeSettings with the roles that are read from the database: the mirror's and the routers' gate's. An error
// must fail the step: settings without a role would switch it off. waiting are the router sign-ins in the gate's role that the
// node has still to confirm.
func (f *Fleet) settingsFor(ctx context.Context, n store.NodeRow, caps []string) (s *agentv1.NodeSettings, waiting []string, err error) {
	s = f.nodeSettings(n, caps)
	if f.cfg.SubMirrorRole != nil && len(s.SubMirrorKey) != 0 && n.SubMirrorName != "" &&
		store.CapabilityPresent(caps, agentcap.SubMirrorServe) {
		if s.SubMirror, err = f.cfg.SubMirrorRole(ctx, n); err != nil {
			return s, nil, err
		}
	}
	waiting, err = f.routerGateSettings(ctx, s, n, caps)
	return s, waiting, err
}

// subMirrorStale: a batch the agent queued longer ago says nothing of the mirror now.
const subMirrorStale = 5 * time.Minute

// subMirrorStats keeps what a mirror reports of itself: a change within half a minute, the rest every two minutes
// (l3HealthMemo.due). A failed write is tried again with the next batch.
func (c *SessionCore) subMirrorStats(ctx context.Context, state *SessionState, st *agentv1.StatsBatch, now time.Time) {
	if st.SubMirror == nil || !store.CapabilityPresent(state.AgentCaps, agentcap.SubMirrorServe) ||
		now.Sub(time.Unix(st.IntervalEndUnix, 0)) > subMirrorStale {
		return
	}
	s := proto.Clone(st.SubMirror).(*agentv1.SubMirrorStatus)
	s.Error, s.CertError = clipText(s.Error, 64), clipText(s.CertError, 64)
	s.LastSyncUnix = min(max(s.LastSyncUnix, 0), now.Unix())
	s.LastPassUnix = min(max(s.LastPassUnix, 0), now.Unix())
	memo := state.L3.SubMirror
	changes := &agentv1.SubMirrorStatus{Name: s.Name, Error: s.Error, CertPublic: s.CertPublic, CertError: s.CertError}
	if !memo.due(l3ReportHash(changes), now, false) {
		return
	}
	b, err := protojson.Marshal(s)
	if err == nil {
		err = c.f.st.SetSubMirrorStatus(ctx, state.NodeID, s.Name, string(b), now)
	}
	if err != nil {
		c.f.log.Warn("store mirror status", "code", "store_failed", "node", state.NodeID, "err", err)
		return
	}
	state.L3.SubMirror = memo
}
