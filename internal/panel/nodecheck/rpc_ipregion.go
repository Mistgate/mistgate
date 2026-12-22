//go:build !js

package nodecheck

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/node/nodecheck"
	"github.com/mistgate/mistgate/internal/panel/store"
)

var (
	errNodeRequired = errors.New("node_id is required")
	errNoSuchNode   = errors.New("no such node")
	errReadFailed   = errors.New("reading the check failed")
)

func isNotFound(err error) bool { return errors.Is(err, store.ErrNotFound) }

// GetIpRegion reads what the IP region check stored for a node: the result of each family with its state, and the changes of the
// country of the last 30 days. The answer holds no address: the stored record has none.
func (s *Service) GetIpRegion(ctx context.Context, req *connect.Request[nodecheckv1.GetIpRegionRequest]) (*connect.Response[nodecheckv1.GetIpRegionResponse], error) {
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
	off := offSet(kindIPRegion, kv)
	now := s.now()
	out := &nodecheckv1.GetIpRegionResponse{NodeId: node.ID, NodeName: node.Name, DeclaredCountry: strings.ToUpper(node.CountryCode)}
	ruListed := s.inRuBlocklists(ctx, node.ID)
	recs := map[int]record{}
	for _, fam := range []int{4, 6} {
		var row *store.NodeCheckRow
		for i := range rows {
			if rows[i].Kind == kindIPRegion && rows[i].Family == int64(fam) {
				row = &rows[i]
			}
		}
		res, rec := s.ipRegionView(node, row, fam, live, now, off)
		if fam == 4 {
			res.Reputation.InRuBlocklists = ruListed
		}
		out.Results = append(out.Results, res)
		recs[fam] = rec
	}
	out.V4V6Split = familySplit(out.Results[0], out.Results[1], recs[4], recs[6])
	since := now.Add(-changesWindow).Unix()
	changes, err := s.st.NodeCheckChanges(ctx, node.ID, since)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errReadFailed)
	}
	for _, c := range changes {
		if c.Kind == kindIPRegion {
			out.Changes = append(out.Changes, &nodecheckv1.CountryChange{Family: uint32(c.Family), AtUnix: c.AtUnix, OldCountry: c.OldValue, NewCountry: c.NewValue})
		}
	}
	return connect.NewResponse(out), nil
}

// inRuBlocklists is "yes", "no" or "" (no check yet) from the panel's block list comparison of the node's address.
func (s *Service) inRuBlocklists(ctx context.Context, nodeID string) string {
	rows, err := s.st.RecentBlocklistChecks(ctx, nodeID)
	if err != nil || len(rows) == 0 {
		return ""
	}
	if rows[0].InRKN {
		return "yes"
	}
	return "no"
}

// headState is the state a reader sees: the stored one, and what is true now. The order is node_offline, unsupported, running,
// queued, sources_off (the owner switched the check off: the sources it needs), never_run, error, stale, partial, done
// (backend-checks-plan, section 0).
func (s *Service) headState(node store.NodeRow, kind string, spec *kindSpec, row *store.NodeCheckRow, fam int, live store.NodeLiveRow, now time.Time, sourcesOff bool) (state string, a activeRun) {
	s.mu.Lock()
	if r := s.active[node.ID]; r != nil && r.kind == kind {
		a = *r
		a.family = r.family
	}
	s.mu.Unlock()
	switch {
	case !live.Connected:
		return "node_offline", a
	case !slices.Contains(live.AgentCaps, spec.cap):
		return "unsupported", a
	case a.kind != "" && a.running && a.family == fam:
		return "running", a
	case a.kind != "":
		return "queued", a
	case sourcesOff:
		return errSourcesOff, a
	case row == nil:
		return "never_run", a
	case row.State == "error":
		return "error", a
	case isStale(row.AtUnix, now, spec.stale) && row.State != "no_ipv6":
		return "stale", a
	}
	return row.State, a
}

// familySplit is 0 when the geo_db consensus of the two families is the same country (or one family has none), otherwise the number of
// sources of the geo_db and services groups that answered on both families and name another country on IPv6 (at least 1).
func familySplit(r4, r6 *nodecheckv1.IpRegionResult, rec4, rec6 record) uint32 {
	c4, c6 := r4.GetGeoDb().GetConsensus(), r6.GetGeoDb().GetConsensus()
	if c4 == "" || c6 == "" || c4 == c6 || r4.GetHead().GetState() == "stale" || r6.GetHead().GetState() == "stale" {
		return 0
	}
	v4 := map[string]string{}
	for _, s := range rec4.Sources {
		if s.Reason == nodecheck.ReasonOK {
			v4[s.ID] = s.Country
		}
	}
	var n uint32
	for _, s := range rec6.Sources {
		if c, ok := v4[s.ID]; ok && s.Reason == nodecheck.ReasonOK && s.Country != c {
			n++
		}
	}
	return max(n, 1)
}

// ipRegionView is the result of one family and its stored record (empty when there is none).
// The switches as they are now (off) are laid over the record: a source that was switched off since the run reads "disabled" at once,
// without its country, in the consensus and in k of n, and the record that comes back (for familySplit) is that one.
func (s *Service) ipRegionView(node store.NodeRow, row *store.NodeCheckRow, fam int, live store.NodeLiveRow, now time.Time, off map[string]bool) (*nodecheckv1.IpRegionResult, record) {
	spec := kinds[kindIPRegion]
	state, a := s.headState(node, kindIPRegion, spec, row, fam, live, now, checkOff(kindIPRegion, off))
	head := &nodecheckv1.CheckState{Check: kindIPRegion, Family: uint32(fam), State: state, AgentCap: spec.cap}
	res := &nodecheckv1.IpRegionResult{Head: head, GeoDb: &nodecheckv1.VoteGroup{}, Services: &nodecheckv1.VoteGroup{}, Reputation: &nodecheckv1.Reputation{}}
	if state == "running" || state == "queued" {
		head.ProgressTotal = a.total
		if state == "running" {
			head.StartedUnix = a.started.Unix()
		}
	}
	if row == nil {
		return res, record{}
	}
	rec := decodeRecord(row).overlay(off)
	if state != "running" && state != "queued" {
		head.StartedUnix = row.StartedUnix
	}
	head.FinishedUnix, head.Trigger = row.AtUnix, row.Trigger
	head.DurationMs = uint32(max(0, row.AtUnix-row.StartedUnix) * 1000)
	if state == "error" {
		head.Error = rec.Error
	}
	if state == "no_ipv6" || state == "never_run" || state == errSourcesOff {
		return res, record{}
	}
	if wait := s.pause(spec, node.ID, kindIPRegion, []store.NodeCheckRow{*row}, now); wait > 0 {
		head.RetryAfterS = uint32((wait + time.Second - 1) / time.Second)
	}
	res.EgressIsNodeAddress = rec.NodeEgress
	if rec.ASN != 0 || rec.Org != "" || rec.IPType != "" {
		t := rec.IPType
		if t == "" {
			t = "unknown"
		}
		res.Asn = &nodecheckv1.AsnInfo{Number: rec.ASN, Org: rec.Org, IpType: t}
	}
	geo := voteGroup(rec.Sources, nodecheck.GeoDB)
	geo.MismatchStreak, geo.AlertOpen = uint32(max(rec.Mismatch, 0)), rec.Open
	res.GeoDb = geo
	switch declared := strings.ToUpper(node.CountryCode); {
	case geo.Consensus == "" || declared == "":
		geo.MatchDeclared = "unknown"
	case geo.Consensus == declared:
		geo.MatchDeclared = "match"
	default:
		geo.MatchDeclared = "mismatch"
	}
	if geo.MatchDeclared != "mismatch" {
		geo.MismatchStreak = 0 // the declared country may have been changed since the run
	}
	// the same word as the alert itself (Conditions): a mismatch the owner's switches have closed is not open here either
	geo.AlertOpen = geo.AlertOpen && !switchesCloseMismatch(rec, strings.ToUpper(node.CountryCode))
	res.Services = voteGroup(rec.Sources, nodecheck.Services)
	for _, f := range rec.Flags {
		res.Flags = append(res.Flags, &nodecheckv1.RegionFlag{Id: f.ID, Value: f.Value, Good: flagGood(f.ID, f.Value), Reason: f.Reason})
	}
	res.Reputation = &nodecheckv1.Reputation{Anonymizer: rec.Anon, ListsMatched: uint32(len(rec.Lists)), ListNames: slices.Clone(rec.Lists), ListsUnknown: !rec.ListsKnown}
	return res, rec
}

func voteGroup(srcs []srcRec, group string) *nodecheckv1.VoteGroup {
	t := tally(srcs, group)
	g := &nodecheckv1.VoteGroup{Consensus: t.consensus, Votes: t.votes, Answered: t.answered, Total: t.total, Dissent: t.dissent}
	for _, e := range srcs {
		if e.Group == group {
			g.Sources = append(g.Sources, &nodecheckv1.RegionSource{Id: e.ID, Kind: e.Kind, Country: e.Country, Reason: e.Reason, LatencyMs: e.MS})
		}
	}
	return g
}
