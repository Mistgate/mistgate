package health

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// rpc is the admin HealthService (health.proto).
type rpc struct{ s *Service }

// GetChecks and ListAlerts are the procedures of HealthService for the other modules of the panel.
func (s *Service) GetChecks(ctx context.Context, req *connect.Request[adminv1.GetChecksRequest]) (*connect.Response[adminv1.GetChecksResponse], error) {
	return rpc{s}.GetChecks(ctx, req)
}

func (s *Service) ListAlerts(ctx context.Context, req *connect.Request[adminv1.ListAlertsRequest]) (*connect.Response[adminv1.ListAlertsResponse], error) {
	return rpc{s}.ListAlerts(ctx, req)
}

func badRequest(msg string) error {
	return connect.NewError(connect.CodeInvalidArgument, errors.New(msg))
}

func notFound(what string) error {
	return connect.NewError(connect.CodeNotFound, fmt.Errorf("%s not found", what))
}

func precondition(msg string) error {
	return connect.NewError(connect.CodeFailedPrecondition, errors.New(msg))
}

// ---------------------------------------------------------------------------------------------------
// Alerts

const (
	defaultHistory = 7 * 24 * time.Hour
	maxHistory     = 30 * 24 * time.Hour
	historyLimit   = 200
	maxMute        = 7 * 24 * time.Hour
)

func (s *Service) nodeNames(ctx context.Context) (map[string]string, error) {
	nodes, err := s.st.Nodes(ctx, true)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(nodes))
	for _, n := range nodes {
		out[n.ID] = n.Name
	}
	return out, nil
}

// alertMsg converts a stored alert. fixable(a) tells whether the doctor still offers its fix on a node that can apply it.
func alertMsg(a store.HealthAlert, names map[string]string, fixable func(store.HealthAlert) string) *adminv1.Alert {
	m := &adminv1.Alert{
		Id: a.ID, Severity: adminv1.AlertSeverity(a.Severity), Kind: kindProto[a.Kind], NodeId: a.NodeID, NodeName: names[a.NodeID],
		Subject: a.Subject, TitleKey: a.TitleKey, Params: a.Params, WhyKey: a.WhyKey,
		FirstSeenUnix: a.FirstSeen.Unix(), OpenedUnix: a.OpenedAt.Unix(), LastSeenUnix: a.LastSeen.Unix(), ResolvedAtUnix: fleetUnix(a.ResolvedAt),
		Resolution: a.Resolution, MutedUntilUnix: fleetUnix(a.MutedUntil),
	}
	active := a.ResolvedAt.IsZero()
	if active {
		if fix := fixable(a); fix != "" {
			m.Actions = append(m.Actions, "apply_fix:"+fix)
		}
		m.Actions = append(m.Actions, alertActions(a)...)
	}
	if a.NodeID != "" {
		m.Actions = append(m.Actions, "open_node")
	}
	if (a.Kind == kAccessEnded || a.Kind == kUserConnection || a.Kind == kTorrent || a.Kind == kDeviceLimit) && a.Params["user_id"] != "" {
		m.Actions = append(m.Actions, "open_user")
	}
	if active {
		if a.Kind == kDoctorWarn {
			m.Actions = append(m.Actions, "accept")
		}
		m.Actions = append(m.Actions, "mute")
	}
	return m
}

// alertMsgFor is alertMsg for the caller of ctx: the parameters of an alert can name the node's addresses ("ipv4", "ipv6"), which a
// token the owner has not allowed to see them does not get.
func alertMsgFor(ctx context.Context, a store.HealthAlert, names map[string]string, fixable func(store.HealthAlert) string) *adminv1.Alert {
	m := alertMsg(a, names, fixable)
	if auth.HidesNodeAddresses(ctx) {
		auth.CutMessage(ctx, m)
	}
	return m
}

// alertActions are the buttons that act on what an alert says, by its kind and diagnosis: restart a profile that does
// not answer, go where a port or a certificate is changed, open the WARP card.
func alertActions(a store.HealthAlert) []string {
	if a.NodeID == "" {
		return nil
	}
	variant := a.WhyKey[strings.LastIndex(a.WhyKey, ".")+1:]
	switch a.Kind {
	case kPortLossy:
		return []string{"open_profiles"}
	case kWarpReach: // another exit: restart WARP from its card
		return []string{"open_warp"}
	case kCheckFailed:
		switch variant {
		case "timeout", "auth", "refused":
			return []string{"restart_inbound"}
		case "udp_blocked", "tls":
			return []string{"open_profiles"}
		case "warp_path":
			return []string{"open_warp"}
		}
	case kNoTraffic:
		switch variant {
		case "auth", "refused":
			return []string{"restart_inbounds"}
		case "udp_blocked", "tls":
			return []string{"open_profiles"}
		}
	case kCertExpiry:
		if a.Subject != "cert" { // a profile's certificate, not the agent's own
			return []string{"open_profiles"}
		}
	case kDoctorWarn, kDoctorFail:
		switch a.Params["check"] {
		case "warp_path":
			return []string{"open_warp"}
		case "port_conflicts":
			return []string{"open_profiles"}
		}
	}
	return nil
}

// withOnline adds params.online to an alert that offers a restart: the open sessions that the restart drops now.
func withOnline(m *adminv1.Alert, online map[string]int, inbounds func(nodeID string) []string) {
	var ids []string
	switch {
	case slices.Contains(m.Actions, "restart_inbound"):
		ids = []string{m.Params["inbound"]}
	case slices.Contains(m.Actions, "restart_inbounds"):
		ids = inbounds(m.NodeId)
	default:
		return
	}
	n := 0
	for _, id := range ids {
		n += online[id]
	}
	p := maps.Clone(m.Params)
	if p == nil {
		p = map[string]string{}
	}
	p["online"] = strconv.Itoa(n)
	m.Params = p
}

// fixOffers maps (node, check) to the fix the stored doctor row offers now, for nodes that can apply it.
func (s *Service) fixOffers(ctx context.Context) (func(store.HealthAlert) string, error) {
	rows, err := s.st.DoctorResults(ctx, "")
	if err != nil {
		return nil, err
	}
	liveRows, err := s.fl.Live(ctx)
	if err != nil {
		return nil, err
	}
	live := indexLiveRows(liveRows)
	offers := map[[2]string]string{}
	for _, r := range rows {
		if r.FixID != "" {
			offers[[2]string{r.NodeID, r.CheckID}] = r.FixID
		}
	}
	return func(a store.HealthAlert) string {
		check := a.Params["check"]
		if a.NodeID == "" || check == "" {
			return ""
		}
		fix := offers[[2]string{a.NodeID, check}]
		if fix == "" {
			return ""
		}
		if node := live[a.NodeID]; !node.Connected || !slices.Contains(node.AgentCaps, agentcap.Doctor) {
			return ""
		}
		if fix == "refresh_unit" && !slices.Contains(live[a.NodeID].AgentCaps, agentcap.UnitRefresh) {
			return ""
		}
		return fix
	}, nil
}

func (r rpc) ListAlerts(ctx context.Context, req *connect.Request[adminv1.ListAlertsRequest]) (*connect.Response[adminv1.ListAlertsResponse], error) {
	s := r.s
	now := s.now()
	window := min(time.Duration(req.Msg.HistoryWindowS)*time.Second, maxHistory)
	if window == 0 {
		window = defaultHistory
	}
	active, err := s.st.ActiveAlerts(ctx)
	if err != nil {
		return nil, s.internal("list alerts", err)
	}
	hist, err := s.st.AlertHistory(ctx, now.Add(-window), req.Msg.NodeId, historyLimit)
	if err != nil {
		return nil, s.internal("alert history", err)
	}
	names, err := s.nodeNames(ctx)
	if err != nil {
		return nil, s.internal("node names", err)
	}
	fixable, err := s.fixOffers(ctx)
	if err != nil {
		return nil, s.internal("doctor rows", err)
	}
	sort.SliceStable(active, func(i, j int) bool { // critical first, then newest first_seen (the query is newest first)
		return active[i].Severity == sevCritical && active[j].Severity != sevCritical
	})
	sn, err := s.snapshot(ctx)
	if err != nil {
		return nil, s.internal("inbounds", err)
	}
	online := s.fl.OnlineByInbound(ctx)
	inbounds := func(nodeID string) []string {
		var ids []string
		for _, t := range sn.byNode[nodeID] {
			ids = append(ids, t.in.ID)
		}
		return ids
	}
	resp := &adminv1.ListAlertsResponse{NowUnix: now.Unix()}
	for _, a := range active {
		if req.Msg.NodeId == "" || a.NodeID == req.Msg.NodeId {
			m := alertMsgFor(ctx, a, names, fixable)
			withOnline(m, online, inbounds)
			resp.Active = append(resp.Active, m)
		}
	}
	for _, a := range hist {
		resp.History = append(resp.History, alertMsgFor(ctx, a, names, fixable))
	}
	return connect.NewResponse(resp), nil
}

func (r rpc) MuteAlert(ctx context.Context, req *connect.Request[adminv1.MuteAlertRequest]) (*connect.Response[adminv1.MuteAlertResponse], error) {
	s := r.s
	d := time.Duration(req.Msg.DurationS) * time.Second
	if d > maxMute {
		return nil, badRequest("duration_s must be at most 604800 (7 days)")
	}
	var until time.Time
	if d > 0 {
		until = s.now().Add(d)
	}
	a, err := s.st.MuteAlert(ctx, req.Msg.AlertId, until)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, notFound("alert")
	case errors.Is(err, store.ErrConflict):
		return nil, precondition("the alert is already resolved")
	case err != nil:
		return nil, s.internal("mute alert", err)
	}
	s.audit(ctx, "health.mute_alert", map[string]string{"alert_id": a.ID, "kind": a.Kind, "node_id": a.NodeID, "duration_s": fmt.Sprint(req.Msg.DurationS)})
	names, _ := s.nodeNames(ctx)
	fixable, err := s.fixOffers(ctx)
	if err != nil {
		return nil, s.internal("doctor rows", err)
	}
	return connect.NewResponse(&adminv1.MuteAlertResponse{Alert: alertMsgFor(ctx, a, names, fixable)}), nil
}

// DismissAlert closes an active alert (resolution "dismissed", silent) or, with reopen, undoes the close.
func (r rpc) DismissAlert(ctx context.Context, req *connect.Request[adminv1.DismissAlertRequest]) (*connect.Response[adminv1.DismissAlertResponse], error) {
	s := r.s
	var a store.HealthAlert
	var err error
	if req.Msg.Reopen {
		a, err = s.st.ReopenDismissedAlert(ctx, req.Msg.AlertId, s.now())
	} else {
		a, err = s.st.DismissAlert(ctx, req.Msg.AlertId, s.now())
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, notFound("alert")
	case errors.Is(err, store.ErrConflict) && req.Msg.Reopen:
		return nil, precondition("the alert is not closed or has been opened again")
	case errors.Is(err, store.ErrConflict):
		return nil, precondition("the alert is already resolved")
	case err != nil:
		return nil, s.internal("dismiss alert", err)
	}
	action := "health.dismiss_alert"
	if req.Msg.Reopen {
		action = "health.reopen_alert"
	}
	s.audit(ctx, action, map[string]string{"alert_id": a.ID, "kind": a.Kind, "node_id": a.NodeID})
	if !req.Msg.Reopen {
		s.transition(a, true) // the notifier takes back what it still had to say and forgets the alert, so a later one is news
	}
	names, _ := s.nodeNames(ctx)
	fixable, err := s.fixOffers(ctx)
	if err != nil {
		return nil, s.internal("doctor rows", err)
	}
	return connect.NewResponse(&adminv1.DismissAlertResponse{Alert: alertMsgFor(ctx, a, names, fixable)}), nil
}

// ---------------------------------------------------------------------------------------------------
// Synthetic checks

const buckets = 48 // half-hour buckets = 24 h

// nearestRank is the p-th percentile of an ascending list by nearest rank, the rule the daily rollup uses in SQL.
func nearestRank(sorted []uint32, p int) uint32 {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[(len(sorted)*p+99)/100-1]
}

// stddev is the population standard deviation of l, rounded to a millisecond.
func stddev(l []uint32) uint32 {
	if len(l) == 0 {
		return 0
	}
	var sum, sq float64
	for _, v := range l {
		sum += float64(v)
		sq += float64(v) * float64(v)
	}
	n := float64(len(l))
	return uint32(math.Round(math.Sqrt(math.Max(sq/n-(sum/n)*(sum/n), 0))))
}

// checkStats is the cell's stats_24h from the window's rounds that came up; nil when there are none.
func checkStats(up uint32, conn, resp []uint32) *adminv1.CheckStats {
	if up == 0 {
		return nil
	}
	slices.Sort(conn)
	slices.Sort(resp)
	return &adminv1.CheckStats{Rounds: up, ConnectP50Ms: nearestRank(conn, 50), ConnectP95Ms: nearestRank(conn, 95),
		ResponseP50Ms: nearestRank(resp, 50), ResponseP95Ms: nearestRank(resp, 95), JitterMs: stddev(resp)}
}

func dayMsg(d store.DailyRow) *adminv1.CheckDay {
	return &adminv1.CheckDay{DayUnix: d.Day.Unix(), Ok: uint32(d.OK), Degraded: uint32(d.Degraded), Failed: uint32(d.Failed),
		LatencyP50Ms: d.P50MS, LatencyP95Ms: d.P95MS, ConnectP50Ms: d.ConnectP50MS, ConnectP95Ms: d.ConnectP95MS,
		ResponseP50Ms: d.ResponseP50MS, ResponseP95Ms: d.ResponseP95MS, JitterMs: d.JitterMS}
}

// median is the middle value of l (the upper one for an even count), 0 for none. It sorts l.
func median(l []uint32) uint32 {
	if len(l) == 0 {
		return 0
	}
	slices.Sort(l)
	return l[len(l)/2]
}

// The UDP-loss notice. A UDP round (hysteria2, awg) is slow when its cold time is udpSlowOverTCPMS or more above the median
// cold time of the node's own VLESS rounds: what a lost packet costs (a QUIC or TCP retry timer, a second or more, or 5 s
// for a WireGuard handshake) and what jitter never does. A node without VLESS rounds falls back to an absolute connect_ms of
// udpRetryMS.
const (
	udpSlowOverTCPMS = 600
	udpRetryMS       = 2000
	// A node is flagged when this share (percent) of its UDP rounds over the last hour were slow. Plain jitter and one lost
	// packet in a while stay below it; the hosts that drop bursts of UDP sit at 35-55 %.
	udpLossNodeShare = 20
	// The panel's TCP probes (vless) must be fine: below this share (percent) with connect_ms at or above udpRetryMS. TCP has
	// its own retransmit timers, so a handful of slow rounds is normal, and many mean the panel's own network is the
	// problem, not UDP.
	tcpSlowShareMax = 5
	// A node needs this many UDP rounds in the hour before it can be flagged (one slow round of one is not a trend).
	udpLossMinRounds = 3
	// Nodes without a VLESS round to compare with are trusted only as a pattern on this many nodes at once.
	udpLossNodesWithoutTCP = 2
)

// okRound is one OK round of the last hour: its connect_ms and latency_ms.
type okRound struct{ connect, latency uint32 }

// protoRounds are the last hour's OK rounds of one inbound, with the packets the panel's QUIC client sent and lost in the
// rounds whose tunnel came up, and what the node sent to the check and lost (Hysteria2; 0 otherwise).
type protoRounds struct {
	nodeID, protocol   string
	rounds             []okRound
	udpSent, udpLost   uint64
	nodeSent, nodeLost uint64
}

// udpLossNotice says that the panel's server loses UDP on its way to some nodes: their UDP probes keep paying for lost
// packets while the panel's TCP probes to the same nodes are fine. nil when there is nothing to say. Rounds come in node
// order, which the notice keeps.
func udpLossNotice(rounds []protoRounds) *adminv1.UdpLossNotice {
	var tcpTotal, tcpSlow int
	vless := map[string][]uint32{} // latency_ms of each node's VLESS rounds
	for _, r := range rounds {
		if r.protocol != "vless" {
			continue
		}
		for _, x := range r.rounds {
			tcpTotal++
			if x.connect >= udpRetryMS {
				tcpSlow++
			}
			vless[r.nodeID] = append(vless[r.nodeID], x.latency)
		}
	}
	if tcpTotal > 0 && tcpSlow*100 >= tcpSlowShareMax*tcpTotal {
		return nil
	}
	type count struct {
		total, slow        int
		sent, lost         uint64
		nodeSent, nodeLost uint64
		base               bool // judged against the node's VLESS
	}
	perNode := map[string]*count{}
	var order []string
	for _, r := range rounds {
		if !udpProbeProtocol(r.protocol) {
			continue
		}
		c := perNode[r.nodeID]
		if c == nil {
			c = &count{base: len(vless[r.nodeID]) > 0}
			perNode[r.nodeID] = c
			order = append(order, r.nodeID)
		}
		base := median(vless[r.nodeID])
		for _, x := range r.rounds {
			c.total++
			if c.base && x.latency >= base+udpSlowOverTCPMS || !c.base && x.connect >= udpRetryMS {
				c.slow++
			}
		}
		c.sent, c.lost = c.sent+r.udpSent, c.lost+r.udpLost
		c.nodeSent, c.nodeLost = c.nodeSent+r.nodeSent, c.nodeLost+r.nodeLost
	}
	flagged := func(c *count) bool { return c.total >= udpLossMinRounds && c.slow*100 >= udpLossNodeShare*c.total }
	var withoutBase int
	for _, id := range order {
		if c := perNode[id]; !c.base && flagged(c) {
			withoutBase++
		}
	}
	var ids []string
	var total, slow int
	var sent, lost, nodeSent, nodeLost uint64
	for _, id := range order {
		c := perNode[id]
		if !flagged(c) || !c.base && withoutBase < udpLossNodesWithoutTCP {
			continue
		}
		ids = append(ids, id)
		total, slow, sent, lost = total+c.total, slow+c.slow, sent+c.sent, lost+c.lost
		nodeSent, nodeLost = nodeSent+c.nodeSent, nodeLost+c.nodeLost
	}
	if len(ids) == 0 {
		return nil
	}
	n := &adminv1.UdpLossNotice{NodeIds: ids, SharePercent: uint32((slow*100 + total/2) / total)}
	n.LostPermille, n.NodeLostPermille = permille(lost, sent), permille(nodeLost, nodeSent)
	return n
}

// permille is lost per thousand sent, rounded; 0 without anything sent.
func permille(lost, sent uint64) uint32 {
	if sent == 0 {
		return 0
	}
	return uint32(min((lost*1000+sent/2)/sent, 1000))
}

func resultMsg(r Result) *adminv1.CheckResult {
	return &adminv1.CheckResult{Status: r.Status, AtUnix: r.At.Unix(), LatencyMs: r.LatencyMS, ConnectMs: r.ConnectMS, ResponseMs: r.ResponseMS, ExitIp: r.ExitIP, ExitCountry: r.ExitCountry,
		ErrorCode: r.ErrorCode, ErrorDetail: r.ErrorDetail, UdpSent: r.UDPSent, UdpLost: r.UDPLost}
}

func (r rpc) GetChecks(ctx context.Context, req *connect.Request[adminv1.GetChecksRequest]) (*connect.Response[adminv1.GetChecksResponse], error) {
	s := r.s
	now := s.now()
	hideAddresses := auth.HidesNodeAddresses(ctx)
	sn, err := s.snapshot(ctx)
	if err != nil {
		return nil, s.internal("checks", err)
	}
	if id := req.Msg.NodeId; id != "" && len(sn.byNode[id]) == 0 && !slices.ContainsFunc(sn.nodes, func(n store.NodeRow) bool { return n.ID == id }) {
		return nil, notFound("node")
	}
	var live map[string]store.NodeLiveRow
	if req.Msg.NodeId != "" {
		row, err := s.liveNode(ctx, req.Msg.NodeId)
		if err != nil {
			return nil, s.internal("live node", err)
		}
		live = map[string]store.NodeLiveRow{req.Msg.NodeId: row}
	} else {
		liveRows, err := s.fl.Live(ctx)
		if err != nil {
			return nil, s.internal("live nodes", err)
		}
		live = indexLiveRows(liveRows)
	}
	cur := now.Unix() - now.Unix()%1800
	first := cur - (buckets-1)*1800
	samples, err := s.st.SamplesSince(ctx, time.Unix(first, 0))
	if err != nil {
		return nil, s.internal("check samples", err)
	}
	probePkts, err := s.st.ProbePackets(ctx, now.Add(-time.Hour)) // the way back of the Hysteria2 checks, the nodes' count
	if err != nil {
		return nil, s.internal("check packets", err)
	}
	type acc struct {
		ok, failed int
		lat        []uint32
	}
	hist := map[string][buckets]acc{}
	hourAgo := now.Add(-time.Hour)
	hourLat := map[string][]uint32{}  // latencies of the last hour's non-failed rounds, for the cell median
	hourConn := map[string][]uint32{} // their connect_ms (0 = not measured, left out)
	hourResp := map[string][]uint32{} // their response_ms (0 = not measured, left out)
	dayConn := map[string][]uint32{}  // the connect_ms of the whole window's non-failed rounds, for stats_24h
	dayResp := map[string][]uint32{}  // their response_ms
	dayUp := map[string]uint32{}      // how many non-failed rounds the window holds
	hourOK := map[string][]okRound{}  // the last hour's OK rounds, for the UDP-loss notice
	hourUDP := map[string][2]uint64{} // packets the Hysteria2 client sent and lost in the last hour's rounds
	for _, x := range samples {
		i := int((x.At.Unix() - first) / 1800)
		if i < 0 || i >= buckets {
			continue
		}
		h := hist[x.InboundID]
		if x.Status == int(adminv1.CheckStatus_CHECK_STATUS_FAILED) {
			h[i].failed++
		} else {
			h[i].ok++
			dayUp[x.InboundID]++
			if x.ConnectMS > 0 {
				dayConn[x.InboundID] = append(dayConn[x.InboundID], x.ConnectMS)
			}
			if x.ResponseMS > 0 {
				dayResp[x.InboundID] = append(dayResp[x.InboundID], x.ResponseMS)
			}
			if x.LatencyMS > 0 {
				h[i].lat = append(h[i].lat, x.LatencyMS)
				if !x.At.Before(hourAgo) {
					hourLat[x.InboundID] = append(hourLat[x.InboundID], x.LatencyMS)
				}
			}
			if !x.At.Before(hourAgo) {
				u := hourUDP[x.InboundID]
				hourUDP[x.InboundID] = [2]uint64{u[0] + uint64(x.UDPSent), u[1] + uint64(x.UDPLost)}
				if x.ConnectMS > 0 {
					hourConn[x.InboundID] = append(hourConn[x.InboundID], x.ConnectMS)
					if x.Status == int(adminv1.CheckStatus_CHECK_STATUS_OK) && x.LatencyMS > 0 {
						hourOK[x.InboundID] = append(hourOK[x.InboundID], okRound{connect: x.ConnectMS, latency: x.LatencyMS})
					}
				}
				if x.ResponseMS > 0 {
					hourResp[x.InboundID] = append(hourResp[x.InboundID], x.ResponseMS)
				}
			}
		}
		hist[x.InboundID] = h
	}

	days := map[string][]*adminv1.CheckDay{}
	if n := int64(min(req.Msg.DailyDays, 90)); n > 0 {
		rows, err := s.st.DailyRowsSince(ctx, time.Unix(now.Unix()-now.Unix()%86400-n*86400, 0))
		if err != nil {
			return nil, s.internal("daily checks", err)
		}
		for _, d := range rows {
			days[d.InboundID] = append(days[d.InboundID], dayMsg(d))
		}
	}

	resp := &adminv1.GetChecksResponse{NowUnix: now.Unix(), IntervalS: uint32(s.interval(ctx) / time.Second)}
	colIdx := map[string]int{}
	var cols []*adminv1.CheckColumn
	for _, n := range sn.nodes {
		if req.Msg.NodeId != "" && n.ID != req.Msg.NodeId {
			continue
		}
		for _, t := range sn.byNode[n.ID] {
			if _, ok := colIdx[t.in.ProfileID]; !ok {
				colIdx[t.in.ProfileID] = len(cols)
				cols = append(cols, &adminv1.CheckColumn{ProfileId: t.in.ProfileID, ProfileName: t.in.ProfileName, Protocol: t.in.Protocol,
					AwgVersion: protocols.AWGVersion(t.in.Protocol, []byte(t.in.Settings))})
			}
		}
	}
	sort.SliceStable(cols, func(i, j int) bool {
		return strings.ToLower(cols[i].ProfileName) < strings.ToLower(cols[j].ProfileName)
	})
	for i, c := range cols {
		colIdx[c.ProfileId] = i
	}
	resp.Columns = cols
	var udpRounds []protoRounds
	healthSummaries := s.NodeHealthSummaries(ctx)
	for _, n := range sn.nodes {
		if req.Msg.NodeId != "" && n.ID != req.Msg.NodeId {
			continue
		}
		row := &adminv1.CheckRow{NodeId: n.ID, NodeName: n.Name, CountryCode: n.CountryCode, NodeStatus: s.fl.NodeStatusWithLive(ctx, n, live[n.ID], healthSummaries),
			Cells: make([]*adminv1.CheckCell, len(cols))}
		for i := range row.Cells {
			row.Cells[i] = &adminv1.CheckCell{}
		}
		for _, t := range sn.byNode[n.ID] {
			cell := &adminv1.CheckCell{Deployed: true, InboundId: t.in.ID, History: make([]*adminv1.CheckBucket, buckets)}
			cell.LatencyHourMs = median(hourLat[t.in.ID])
			cell.ConnectHourMs = median(hourConn[t.in.ID])
			cell.ResponseHourMs = median(hourResp[t.in.ID])
			cell.Stats_24H = checkStats(dayUp[t.in.ID], dayConn[t.in.ID], dayResp[t.in.ID])
			cell.Daily = days[t.in.ID]
			u, back := hourUDP[t.in.ID], probePkts[t.in.ID]
			cell.UdpSentHour, cell.UdpLostHour = uint32(min(u[0], math.MaxUint32)), uint32(min(u[1], math.MaxUint32))
			cell.NodeSentHour, cell.NodeLostHour = uint32(min(back[0], math.MaxUint32)), uint32(min(back[1], math.MaxUint32))
			udpRounds = append(udpRounds, protoRounds{nodeID: n.ID, protocol: t.in.Protocol, rounds: hourOK[t.in.ID], udpSent: u[0], udpLost: u[1],
				nodeSent: back[0], nodeLost: back[1]})
			c := s.cellOf(ctx, t.in.ID)
			cell.FailStreak = uint32(c.streak)
			if why := s.skipReason(t, live[t.node.ID]); why != "" {
				cell.Last = &adminv1.CheckResult{Status: adminv1.CheckStatus_CHECK_STATUS_SKIPPED, AtUnix: now.Unix(), ErrorCode: why}
			} else if c.last != nil {
				cell.Last = resultMsg(*c.last)
				if hideAddresses {
					auth.HideCheckResult(ctx, cell.Last)
				}
			}
			h := hist[t.in.ID]
			for i := range buckets {
				b := &adminv1.CheckBucket{StartUnix: first + int64(i)*1800, Ok: uint32(h[i].ok), Failed: uint32(h[i].failed)}
				if l := h[i].lat; len(l) > 0 {
					slices.Sort(l)
					b.LatencyMs = l[len(l)/2]
				}
				cell.History[i] = b
			}
			row.Cells[colIdx[t.in.ProfileID]] = cell
		}
		resp.Rows = append(resp.Rows, row)
	}
	resp.UdpLoss = udpLossNotice(udpRounds)
	if resp.CountryChecks, err = s.countryChecks(ctx, req.Msg.NodeId); err != nil {
		return nil, s.internal("country checks", err)
	}
	resp.TspuRun = s.tspuState(ctx).Run
	resp.CountryNow = s.countryNowViews(ctx, req.Msg.NodeId)
	return connect.NewResponse(resp), nil
}

func (r rpc) RunChecksNow(ctx context.Context, req *connect.Request[adminv1.RunChecksNowRequest]) (*connect.Response[adminv1.RunChecksNowResponse], error) {
	s := r.s
	if id := req.Msg.NodeId; id != "" {
		if _, err := s.st.Node(ctx, id); errors.Is(err, store.ErrNotFound) {
			return nil, notFound("node")
		} else if err != nil {
			return nil, s.internal("run checks", err)
		}
	}
	scheduled, skipped, retry, err := s.RunChecksNow(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, s.internal("run checks", err)
	}
	// the country check has its own limit (10 minutes a node): the round asked for it does not wait for the profiles' 30 s
	var country *adminv1.CountryNow
	if req.Msg.NodeId != "" {
		country = s.RunCountryNow(ctx, req.Msg.NodeId)
	}
	if scheduled == 0 && retry > 0 && !country.GetRunning() {
		return nil, connect.NewError(connect.CodeResourceExhausted, fmt.Errorf("checks ran a moment ago: try again in %d s", int(retry.Seconds())))
	}
	return connect.NewResponse(&adminv1.RunChecksNowResponse{Scheduled: uint32(scheduled), Skipped: uint32(skipped), CountryNow: country}), nil
}

// ---------------------------------------------------------------------------------------------------
// Doctor

// hideDoctorAddresses cuts the node's addresses from the doctor lines an API token the owner has not allowed to see them reads
// (the ipv6 check reports the node's addresses in its parameters). doctorViews itself stays whole: fixes read it in the panel.
func hideDoctorAddresses(ctx context.Context, nodes []*adminv1.NodeDoctor) {
	if !auth.HidesNodeAddresses(ctx) {
		return
	}
	for _, n := range nodes {
		for _, it := range n.Items {
			auth.HideDoctorItem(ctx, it)
		}
	}
}

func (r rpc) GetDoctor(ctx context.Context, req *connect.Request[adminv1.GetDoctorRequest]) (*connect.Response[adminv1.GetDoctorResponse], error) {
	s := r.s
	nodes, err := s.doctorViews(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, s.internal("get doctor", err)
	}
	if req.Msg.NodeId != "" && len(nodes) == 0 {
		return nil, notFound("node")
	}
	hideDoctorAddresses(ctx, nodes)
	return connect.NewResponse(&adminv1.GetDoctorResponse{NowUnix: s.now().Unix(), Nodes: nodes}), nil
}

const runDoctorWait = 30 * time.Second

func (r rpc) RunDoctor(ctx context.Context, req *connect.Request[adminv1.RunDoctorRequest]) (*connect.Response[adminv1.RunDoctorResponse], error) {
	s := r.s
	if id := req.Msg.NodeId; id != "" {
		n, err := s.st.Node(ctx, id)
		if errors.Is(err, store.ErrNotFound) || (err == nil && n.State == "retired") {
			return nil, notFound("node")
		} else if err != nil {
			return nil, s.internal("run doctor", err)
		}
		rep, err := s.fl.RunDoctor(ctx, id, nil, runDoctorWait)
		if err != nil {
			return nil, err
		}
		if rep.Error != "" {
			return nil, precondition("the node cannot run the doctor now: " + store.CleanClip(rep.Error, 64))
		}
	} else {
		nodes, err := s.st.Nodes(ctx, false)
		if err != nil {
			return nil, s.internal("run doctor", err)
		}
		liveRows, err := s.fl.Live(ctx)
		if err != nil {
			return nil, s.internal("live nodes", err)
		}
		live := indexLiveRows(liveRows)
		var wg sync.WaitGroup
		for _, n := range nodes {
			if node := live[n.ID]; !node.Connected || !slices.Contains(node.AgentCaps, agentcap.Doctor) {
				continue // offline and old nodes keep their last report; that is not an error
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := s.fl.RunDoctor(ctx, n.ID, nil, runDoctorWait); err != nil {
					s.log.Info("health: run doctor", "node", n.ID, "err", err)
				}
			}()
		}
		wg.Wait()
	}
	views, err := s.doctorViews(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, s.internal("run doctor", err)
	}
	hideDoctorAddresses(ctx, views)
	return connect.NewResponse(&adminv1.RunDoctorResponse{NowUnix: s.now().Unix(), Nodes: views}), nil
}

// ---------------------------------------------------------------------------------------------------
// ApplyFix: plan, then confirm

const (
	planTTL   = 10 * time.Minute
	recheckBy = 10 * time.Second
)

// fixPlan is what the admin was shown in step 1; a plan id is valid for exactly this.
type fixPlan struct {
	node, fix string
	params    map[string]string
	expires   time.Time
}

func (r rpc) ApplyFix(ctx context.Context, req *connect.Request[adminv1.ApplyFixRequest]) (*connect.Response[adminv1.ApplyFixResponse], error) {
	s := r.s
	m := req.Msg
	fix := knownFix(m.FixId)
	if fix == "" {
		return nil, badRequest("unknown fix")
	}
	n, err := s.st.Node(ctx, m.NodeId)
	if errors.Is(err, store.ErrNotFound) || (err == nil && n.State == "retired") {
		return nil, notFound("node")
	} else if err != nil {
		return nil, s.internal("apply fix", err)
	}
	params, err := s.fixParams(ctx, n, fix, m.Params)
	if err != nil {
		return nil, err
	}
	if m.DryRun {
		return r.plan(ctx, n, fix, params)
	}
	return r.apply(ctx, n, fix, params, m.PlanId)
}

// fixParams checks the arguments of a fix: only restart_inbound takes one, inbound_id, and it must be an inbound of this node.
func (s *Service) fixParams(ctx context.Context, n store.NodeRow, fix string, in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range in {
		if fix != "restart_inbound" || k != "inbound_id" {
			return nil, badRequest("unexpected parameter " + store.Clip(k, 32))
		}
		if v != "" {
			out[k] = v
		}
	}
	if id := out["inbound_id"]; id != "" {
		rows, err := s.st.FleetInbounds(ctx, n.ID, false)
		if err != nil {
			return nil, s.internal("apply fix", err)
		}
		if !slices.ContainsFunc(rows, func(r store.FleetInboundRow) bool { return r.ID == id }) {
			return nil, badRequest("inbound_id is not an inbound of this node")
		}
	}
	return out, nil
}

// plan is step 1: the node says what would happen, nothing changes.
func (r rpc) plan(ctx context.Context, n store.NodeRow, fix string, params map[string]string) (*connect.Response[adminv1.ApplyFixResponse], error) {
	s := r.s
	cr, err := s.fl.ApplyFix(ctx, n.ID, fix, true, params)
	if err != nil {
		return nil, err
	}
	if !cr.Ok {
		return nil, precondition("the node cannot do this fix: " + store.CleanClip(cr.Error, 120))
	}
	if cr.Params["noop"] == "1" {
		// Nothing to fix any more: the warning came from an older report. The node re-checks only after a real fix, so
		// ask it for a fresh report now and let the alert follow the node instead of waiting for the next periodic run.
		go func() {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), runDoctorWait+5*time.Second)
			defer cancel()
			if _, err := s.fl.RunDoctor(rctx, n.ID, nil, runDoctorWait); err != nil {
				s.log.Debug("health: doctor re-run after a no-op plan", "node", n.ID, "err", err)
			}
		}()
	}
	now := s.now()
	id := store.NewID("pln_")
	s.fixMu.Lock()
	for k, p := range s.plans {
		if !now.Before(p.expires) {
			delete(s.plans, k)
		}
	}
	s.plans[id] = fixPlan{node: n.ID, fix: fix, params: params, expires: now.Add(planTTL)}
	s.fixMu.Unlock()
	detail := store.CleanClip(cr.Detail, 256)
	audit := map[string]string{"node_id": n.ID, "fix_id": fix, "detail": detail}
	maps.Copy(audit, params)
	s.audit(ctx, "health.fix_plan", audit)
	planParams := cr.Params
	if fix == "restart_inbound" {
		planParams = s.restartFacts(ctx, n.ID, params["inbound_id"], cr.Params)
	}
	return connect.NewResponse(&adminv1.ApplyFixResponse{
		Plan:   &adminv1.FixPlan{FixId: fix, TitleKey: "health.fix." + fix + ".plan", Params: planParams, Detail: detail, Disruptive: fix == "restart_inbound" || fix == "reconnect_warp" || fix == "refresh_unit" || fix == "awg_module_repair"},
		PlanId: id, PlanExpiresUnix: now.Add(planTTL).Unix(),
	}), nil
}

// restartFacts are the node's plan params of a restart with what the dialog says by name: "profiles", the names of
// the inbounds the node will restart (its "inbounds", else the one asked for), and "online", their open sessions now.
func (s *Service) restartFacts(ctx context.Context, nodeID, asked string, from map[string]string) map[string]string {
	out := maps.Clone(from)
	if out == nil {
		out = map[string]string{}
	}
	ids := strings.Split(from["inbounds"], ",")
	if from["inbounds"] == "" {
		ids = []string{asked}
	}
	sn, err := s.snapshot(ctx)
	if err != nil {
		return out
	}
	online := s.fl.OnlineByInbound(ctx)
	var names []string
	n := 0
	for _, id := range ids {
		if t := sn.targets[strings.TrimSpace(id)]; t != nil && t.node.ID == nodeID {
			names = append(names, t.in.ProfileName)
			n += online[t.in.ID]
		}
	}
	if len(names) > 0 {
		out["profiles"] = strings.Join(names, ", ")
		out["online"] = strconv.Itoa(n)
	}
	return out
}

// ---------------------------------------------------------------------------------------------------
// "This is normal for this node"

// doctorRow loads a node that is not retired and the stored result of one of its checks.
func (s *Service) doctorRow(ctx context.Context, nodeID, checkID string) (store.NodeRow, store.DoctorRow, error) {
	n, err := s.st.Node(ctx, nodeID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && n.State == "retired") {
		return n, store.DoctorRow{}, notFound("node")
	} else if err != nil {
		return n, store.DoctorRow{}, s.internal("doctor item", err)
	}
	rows, err := s.st.DoctorResults(ctx, n.ID)
	if err != nil {
		return n, store.DoctorRow{}, s.internal("doctor item", err)
	}
	for _, r := range rows {
		if r.CheckID == checkID {
			return n, r, nil
		}
	}
	return n, store.DoctorRow{}, notFound("doctor item")
}

// nodeView is the doctor state of one node after a change. The edge evaluator runs in the jobs isolate, so doctor actions
// refresh this view without opening alerts in the admin isolate; the next tick reconciles them.
func (s *Service) nodeView(ctx context.Context, nodeID string) (*adminv1.NodeDoctor, error) {
	if !s.cfg.Edge {
		s.evaluate(ctx)
	}
	views, err := s.doctorViews(ctx, nodeID)
	if err != nil || len(views) != 1 {
		return nil, s.internal("doctor view", err)
	}
	return views[0], nil
}

func (r rpc) AcceptDoctorItem(ctx context.Context, req *connect.Request[adminv1.AcceptDoctorItemRequest]) (*connect.Response[adminv1.AcceptDoctorItemResponse], error) {
	s := r.s
	n, row, err := s.doctorRow(ctx, req.Msg.NodeId, req.Msg.CheckId)
	if err != nil {
		return nil, err
	}
	// a certificate running out is never normal; a FAIL is not accepted either
	if row.Status != int(agentv1.DoctorStatus_DOCTOR_STATUS_WARN) || row.CheckID == "cert_expiry" {
		return nil, precondition("only a warning can be accepted")
	}
	// what is accepted is the fact the code names; without one (an older agent) it would cover any later warning
	if row.DetailCode == "" {
		return nil, precondition("this warning has no detail code (an older agent): update the agent to accept it")
	}
	switch ok, err := s.st.AcceptDoctor(ctx, store.DoctorAccept{NodeID: n.ID, CheckID: row.CheckID, DetailCode: row.DetailCode, By: s.cfg.Actor(ctx), At: s.now()}); {
	case err != nil:
		return nil, s.internal("accept doctor item", err)
	case !ok: // a newer report changed the result since it was read here
		return nil, precondition("the check's result changed; look again")
	}
	s.audit(ctx, "health.accept_doctor", map[string]string{"node_id": n.ID, "node": n.Name, "check": row.CheckID, "detail_code": row.DetailCode})
	v, err := s.nodeView(ctx, n.ID)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.AcceptDoctorItemResponse{Doctor: v}), nil
}

func (r rpc) UnacceptDoctorItem(ctx context.Context, req *connect.Request[adminv1.UnacceptDoctorItemRequest]) (*connect.Response[adminv1.UnacceptDoctorItemResponse], error) {
	s := r.s
	n, err := s.st.Node(ctx, req.Msg.NodeId)
	if errors.Is(err, store.ErrNotFound) || (err == nil && n.State == "retired") {
		return nil, notFound("node")
	} else if err != nil {
		return nil, s.internal("unaccept doctor item", err)
	}
	removed, err := s.st.UnacceptDoctor(ctx, n.ID, req.Msg.CheckId)
	if err != nil {
		return nil, s.internal("unaccept doctor item", err)
	}
	if removed {
		s.audit(ctx, "health.unaccept_doctor", map[string]string{"node_id": n.ID, "node": n.Name, "check": req.Msg.CheckId})
	}
	v, err := s.nodeView(ctx, n.ID)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.UnacceptDoctorItemResponse{Doctor: v}), nil
}

// apply is step 2: it needs the plan id of step 1 for this node, fix and arguments, once and within ten minutes.
func (r rpc) apply(ctx context.Context, n store.NodeRow, fix string, params map[string]string, planID string) (*connect.Response[adminv1.ApplyFixResponse], error) {
	s := r.s
	now := s.now()
	s.fixMu.Lock()
	p, ok := s.plans[planID]
	if ok && !now.Before(p.expires) {
		delete(s.plans, planID)
		ok = false
	}
	if !ok || p.node != n.ID || p.fix != fix || !maps.Equal(p.params, params) {
		s.fixMu.Unlock()
		return nil, precondition("no fresh plan")
	}
	if s.fixBusy[n.ID] {
		s.fixMu.Unlock()
		return nil, precondition("another fix is running on this node")
	}
	delete(s.plans, planID) // single use
	s.fixBusy[n.ID] = true
	s.fixMu.Unlock()
	defer func() {
		s.fixMu.Lock()
		delete(s.fixBusy, n.ID)
		s.fixMu.Unlock()
	}()

	report := s.nextReport(n.ID) // the agent re-checks after a fix: subscribe before it can happen
	cr, err := s.fl.ApplyFix(ctx, n.ID, fix, false, params)
	if err != nil {
		return nil, err
	}
	audit := map[string]string{"node_id": n.ID, "fix_id": fix, "ok": fmt.Sprint(cr.Ok), "error": store.CleanClip(cr.Error, 120), "affected": fmt.Sprint(cr.Affected)}
	maps.Copy(audit, params)
	s.audit(ctx, "health.apply_fix", audit)

	resp := &adminv1.ApplyFixResponse{Applied: cr.Ok, Error: store.CleanClip(cr.Error, 120), Affected: cr.Affected, ResultParams: cr.Params}
	if cr.Ok {
		s.fixMu.Lock()
		s.recentFix[n.ID+"/"+fix] = s.now()
		s.fixMu.Unlock()
		select { // the re-check report, if it comes soon; else the old state is returned
		case <-report:
		case <-time.After(recheckBy):
		case <-ctx.Done():
		}
		if !s.cfg.Edge {
			s.evaluate(ctx) // alerts that the fix cleared resolve now, as "fix_applied"
		}
		views, err := s.doctorViews(ctx, n.ID)
		if err != nil {
			return nil, s.internal("apply fix", err)
		}
		if len(views) == 1 {
			resp.Doctor = views[0]
		}
	}
	return connect.NewResponse(resp), nil
}
