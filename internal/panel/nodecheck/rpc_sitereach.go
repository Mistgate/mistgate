//go:build !js

package nodecheck

import (
	"context"
	"time"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// siteGroupIDs are the groups in the order they are shown.
var siteGroupIDs = []string{siteGroupGeo, siteGroupRU}

// GetSiteAccess reads what the site access check stored for a node: the result of each family with its state. The answer holds no
// address: the stored record has none, and the sites are the panel's own list.
func (s *Service) GetSiteAccess(ctx context.Context, req *connect.Request[nodecheckv1.GetSiteAccessRequest]) (*connect.Response[nodecheckv1.GetSiteAccessResponse], error) {
	node, err := s.node(ctx, req.Msg.GetNodeId())
	if err != nil {
		return nil, err
	}
	rows, err := s.st.NodeChecks(ctx, node.ID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errReadFailed)
	}
	live, err := s.liveOf(ctx, node.ID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errReadFailed)
	}
	kv, err := s.switchValues(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errReadFailed)
	}
	off := offSet(kindSiteReach, kv)
	now := s.now()
	out := &nodecheckv1.GetSiteAccessResponse{NodeId: node.ID, NodeName: node.Name}
	for _, fam := range []int{4, 6} {
		var row *store.NodeCheckRow
		for i := range rows {
			if rows[i].Kind == kindSiteReach && rows[i].Family == int64(fam) {
				row = &rows[i]
			}
		}
		out.Results = append(out.Results, s.siteReachView(node, row, fam, live, now, off))
	}
	return connect.NewResponse(out), nil
}

// siteReachView is the result of one family, with the switches as they are now laid over the record (a site that is off reads
// "disabled" at once, and is out of the counts).
func (s *Service) siteReachView(node store.NodeRow, row *store.NodeCheckRow, fam int, live store.NodeLiveRow, now time.Time, off map[string]bool) *nodecheckv1.SiteReachResult {
	spec := kinds[kindSiteReach]
	state, a := s.headState(node, kindSiteReach, spec, row, fam, live, now, checkOff(kindSiteReach, off))
	head := &nodecheckv1.CheckState{Check: kindSiteReach, Family: uint32(fam), State: state, AgentCap: spec.cap}
	res := &nodecheckv1.SiteReachResult{Head: head}
	if state == "running" || state == "queued" {
		head.ProgressTotal = a.total
		if state == "running" {
			head.StartedUnix = a.started.Unix()
		}
	}
	if row == nil {
		return res
	}
	rec := decodeSiteRecord(row).overlay(off)
	if state != "running" && state != "queued" {
		head.StartedUnix = row.StartedUnix
	}
	head.FinishedUnix, head.Trigger = row.AtUnix, row.Trigger
	head.DurationMs = uint32(max(0, row.AtUnix-row.StartedUnix) * 1000)
	if state == "error" {
		head.Error = rec.Error
	}
	if state == "no_ipv6" || state == "never_run" || state == errSourcesOff {
		return res
	}
	if wait := s.pause(spec, node.ID, kindSiteReach, []store.NodeCheckRow{*row}, now); wait > 0 {
		head.RetryAfterS = uint32((wait + time.Second - 1) / time.Second)
	}
	res.ControlOk = rec.ControlOK
	res.Groups = siteGroups(rec.Sites)
	return res
}

// siteGroups counts the sites by group. answered is the sites that gave a verdict about the address: available, geo_blocked or
// blocked_network. A site that is "unknown" is not an answer, and a challenge is not one either (it asks for a person and says nothing
// of the address, so it does not count in "N of M"); both are in total. A site the owner switched off is listed with the verdict
// "disabled" and is in no count.
func siteGroups(sites []siteRec) []*nodecheckv1.SiteGroup {
	var out []*nodecheckv1.SiteGroup
	for _, id := range siteGroupIDs {
		g := &nodecheckv1.SiteGroup{Id: id}
		for _, r := range sites {
			if r.Group != id {
				continue
			}
			if r.Verdict != verdictDisabled {
				g.Total++
			}
			switch r.Verdict {
			case verdictAvailable:
				g.Available++
				g.Answered++
			case verdictGeoBlocked:
				g.GeoBlocked++
				g.Answered++
			case verdictBlockedNetwork:
				g.BlockedNetwork++
				g.Answered++
			}
			g.Sites = append(g.Sites, &nodecheckv1.SiteResult{Id: r.ID, Verdict: r.Verdict, Layer: r.Layer, Http: r.HTTP, Ms: r.MS})
		}
		if len(g.Sites) > 0 {
			out = append(out, g)
		}
	}
	return out
}
