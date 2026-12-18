//go:build !js

package nodecheck

import (
	"context"
	"strings"
	"time"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/node/nodecheck"
	"github.com/mistgate/mistgate/internal/panel/pagereach"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The checks of a node as the user page may tell them (internal/panel/pagereach): a state per service, the country the sites see, "from
// Russia" and the speed to Moscow. It reads what the checks stored and starts nothing. A result that is old, failed or not made counts for
// nothing: a person is told "not checked", never an old "it opens". No address and no node name leave this file; the answer is by node id.

// The age after which the TSPU matrix of a node is no longer told to a person, for a node whose agent is not connected now (a connected
// node's matrix says "stale" by itself, by the intervals of its sources).
const pageReachMatrixAge = 3 * 24 * time.Hour

// The site of each service (sites.go) and the flag of the IP region check that has a say in it.
var pageReachSites = map[string]string{
	pagereach.YouTube: "youtube", pagereach.Discord: "discord", pagereach.Telegram: "telegram_web", pagereach.ChatGPT: "chatgpt",
	pagereach.Netflix: "netflix", pagereach.Instagram: "instagram", pagereach.Spotify: "spotify",
}

// PageReach is pagereach.Source: the checks of the nodes with the given ids. A node that cannot be read is left out of the answer.
func (s *Service) PageReach(ctx context.Context, ids []string) (map[string]pagereach.Node, error) {
	out := make(map[string]pagereach.Node, len(ids))
	now := s.now()
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := s.pageReachNode(ctx, id, now)
		if err != nil {
			s.log.Warn("nodecheck: read the checks for the user page", "code", "nodecheck_page_read_failed", "err", err)
			continue
		}
		out[id] = n
	}
	return out, nil
}

func (s *Service) pageReachNode(ctx context.Context, id string, now time.Time) (pagereach.Node, error) {
	n := pagereach.Node{Services: map[string]pagereach.Service{}, Ru: pagereach.RuUnknown}
	for _, svc := range pagereach.Services {
		n.Services[svc] = pagereach.Service{State: pagereach.Unknown}
	}
	rows, err := s.st.NodeChecks(ctx, id)
	if err != nil {
		return n, err
	}
	fresh := func(kind string) *store.NodeCheckRow {
		for i := range rows {
			r := &rows[i]
			if r.Kind == kind && r.Family == 4 && (r.State == "done" || r.State == "partial") && !isStale(r.AtUnix, now, kinds[kind].stale) {
				return r
			}
		}
		return nil
	}

	// The owner's switches as they are now: a check that is off says nothing (its old rows are not told), and a source or site that is off is
	// not counted, as in the admin's view.
	// A read that fails does not drop the node from the page: what the switches decide (the country, the services) says nothing then,
	// as what is not known to be on is not told; the speed and "from Russia" do not depend on them.
	kv, err := s.switchValues(ctx)
	switchesKnown := err == nil
	if err != nil {
		if ctx.Err() != nil {
			return n, ctx.Err()
		}
		s.log.Warn("nodecheck: read the switches for the user page", "code", "nodecheck_page_switches_failed", "err", err)
	}
	ipOff, siteOff := offSet(kindIPRegion, kv), offSet(kindSiteReach, kv)

	var flags map[string]string
	if row := fresh(kindIPRegion); row != nil && switchesKnown && !checkOff(kindIPRegion, ipOff) {
		rec := decodeRecord(row).overlay(ipOff)
		n.SeenCountry = tally(rec.Sources, nodecheck.GeoDB).consensus
		flags = make(map[string]string, len(rec.Flags))
		for _, f := range rec.Flags {
			if f.Reason == nodecheck.ReasonOK { // a flag the source could not read says nothing
				flags[f.ID] = f.Value
			}
		}
	}
	verdicts := map[string]string{}
	if row := fresh(kindSiteReach); row != nil && switchesKnown && !checkOff(kindSiteReach, siteOff) {
		if rec := decodeSiteRecord(row).overlay(siteOff); rec.ControlOK { // a run whose control sites failed says nothing of the others
			for _, site := range rec.Sites {
				verdicts[site.ID] = site.Verdict
			}
			n.SitesAtUnix = row.AtUnix
		}
	}
	for svc, site := range pageReachSites {
		n.Services[svc] = judgeService(verdicts[site], flags[svc])
	}
	// Google is the flag alone: the search asks for a captcha, or it does not.
	switch flags["search_captcha"] {
	case nodecheck.No:
		n.Services[pagereach.Google] = pagereach.Service{State: pagereach.Open}
	case nodecheck.Yes:
		n.Services[pagereach.Google] = pagereach.Service{State: pagereach.Closed, Detail: pagereach.DetailCaptcha}
	}

	if m, err := s.GetTspuMatrix(ctx, connect.NewRequest(&nodecheckv1.GetTspuMatrixRequest{NodeId: id, Family: 4})); err == nil {
		head := m.Msg.GetHead()
		usable := head.GetState() == "done" || head.GetState() == "partial" ||
			head.GetState() == "node_offline" && m.Msg.GetUpdatedUnix() > 0 && now.Sub(time.Unix(m.Msg.GetUpdatedUnix(), 0)) <= pageReachMatrixAge
		if main := mainPort(m.Msg.GetSummary()); usable && main != nil {
			switch main.GetVerdict() {
			case "ok":
				n.Ru = pagereach.RuOK
			case "partial":
				n.Ru = pagereach.RuPart
			case "bad":
				n.Ru = pagereach.RuBad
			}
		}
	} else if ctx.Err() != nil {
		return n, ctx.Err()
	}

	switch speed, err := s.st.LatestNodeSpeedDone(ctx, id); {
	case err != nil:
		return n, err
	case speed != nil && !isStale(speed.AtUnix, now, speedStale):
		n.SpeedMbit, n.SpeedAtUnix = int((speed.DownKbit+500)/1000), speed.AtUnix
	}
	return n, nil
}

// judgeService is the state of a service from the verdict of its site and the value of its flag. A "no" from either settles it; a
// service that opens only in part says so; "yes" needs one of them and no "no"; a challenge page or an unread page says nothing.
func judgeService(verdict, flag string) pagereach.Service {
	state := pagereach.Unknown
	switch verdict {
	case verdictAvailable:
		state = pagereach.Open
	case verdictGeoBlocked, verdictBlockedNetwork:
		state = pagereach.Closed
	}
	detail := ""
	switch strings.TrimSpace(flag) {
	case nodecheck.No:
		state = pagereach.Closed
	case nodecheck.Yes:
		if state == pagereach.Unknown {
			state = pagereach.Open
		}
	case nodecheck.OriginalsOnly:
		if state != pagereach.Closed {
			state, detail = pagereach.Partial, pagereach.DetailOriginalsOnly
		}
	}
	return pagereach.Service{State: state, Detail: detail}
}
