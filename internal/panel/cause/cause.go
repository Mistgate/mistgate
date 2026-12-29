// Package cause says why a person cannot connect. It holds the one set of rules for it: the MCP tool user_diagnose and the
// admin's card read the same result. It has no database, no network and no texts of its own: Read asks the admin services it is
// given, Diagnose is a pure function of their answers, and the readers put codes into words.
package cause

import (
	"cmp"
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/connectiondiag"
)

const (
	lossHighPermille = 50 // 5% of packets declared lost
	lossMinPackets   = 200
	rttHighMs        = 400
	rttMinSamples    = 3
)

// Sources are the admin procedures a diagnosis reads beside the person: a client's methods or a service's own handlers.
type Sources struct {
	Connection func(context.Context, *connect.Request[adminv1.GetUserConnectionRequest]) (*connect.Response[adminv1.GetUserConnectionResponse], error)
	Overview   func(context.Context, *connect.Request[adminv1.OverviewRequest]) (*connect.Response[adminv1.OverviewResponse], error)
	Checks     func(context.Context, *connect.Request[adminv1.GetChecksRequest]) (*connect.Response[adminv1.GetChecksResponse], error)
	Alerts     func(context.Context, *connect.Request[adminv1.ListAlertsRequest]) (*connect.Response[adminv1.ListAlertsResponse], error)
}

// Input is everything a diagnosis rests on. A nil answer is a source that could not be read; it is never taken for "all is well".
type Input struct {
	User       *adminv1.GetUserResponse
	Now        int64
	Hours      int
	Connection *adminv1.GetUserConnectionResponse
	Overview   *adminv1.OverviewResponse
	Checks     *adminv1.GetChecksResponse
	Alerts     *adminv1.ListAlertsResponse
	// Events are the person's events of the window, newest first (optional: only a refused device is read from them).
	Events       []*adminv1.Event
	EventsFailed bool
}

// Read asks every source once. What fails stays nil.
func Read(ctx context.Context, src Sources, user *adminv1.GetUserResponse, hours int, now int64) Input {
	in := Input{User: user, Now: now, Hours: hours}
	in.Connection = ask(ctx, src.Connection, &adminv1.GetUserConnectionRequest{UserId: user.GetUser().GetId(), Hours: uint32(hours)})
	in.Overview = ask(ctx, src.Overview, &adminv1.OverviewRequest{Range: adminv1.OverviewRange_OVERVIEW_RANGE_24H, EventLimit: 1})
	in.Checks = ask(ctx, src.Checks, &adminv1.GetChecksRequest{})
	in.Alerts = ask(ctx, src.Alerts, &adminv1.ListAlertsRequest{HistoryWindowS: uint32(hours) * 3600})
	return in
}

// ask is nil when the source is not there or fails.
func ask[Q, A any](ctx context.Context, source func(context.Context, *connect.Request[Q]) (*connect.Response[A], error), q *Q) *A {
	if source == nil {
		return nil
	}
	r, err := source(ctx, connect.NewRequest(q))
	if err != nil {
		return nil
	}
	return r.Msg
}

// Unavailable names the sources that could not be read.
func (in Input) Unavailable() []string {
	var out []string
	for _, s := range []struct {
		name   string
		failed bool
	}{{"connection_counters", in.Connection == nil}, {"node_status", in.Overview == nil}, {"checks", in.Checks == nil}, {"alerts", in.Alerts == nil}, {"events", in.EventsFailed}} {
		if s.failed {
			out = append(out, s.name)
		}
	}
	return out
}

// Node is one of the nodes the person's subscription gives.
type Node struct {
	ID, Name  string
	Protocols []string // what the person gets there; empty = nothing of theirs runs on it
	Status    string   // the NodeStatus in lower case; "unknown" when it could not be read
	Reason    string
	SinceUnix int64 // when the open node_down alert says it went silent; 0 = not known
	// The country check: the probes' country, the verdict and where it comes from.
	Country, Verdict, Confidence string
	CheckFail                    bool
	Streak                       uint32
	NoCounters                   bool
	checks                       checkState
	checksUnknown                []string // why some of them are not known, sorted
	countryStale                 bool     // the country check had a verdict, too old to be told now
	profiles                     []string // the profiles they get there; empty beside Protocols = the answer does not say
	relayed                      bool     // a relay leads there too, or nobody says that none does: the panel checks the direct way only
}

// Conn is what the nodes counted of one device on one node over the window.
type Conn struct {
	DeviceID, Platform, Client, NodeID, NodeName string
	Protocols                                    []string
	Verdict                                      string
	Signals                                      []string
	Connects, Rejects, Drops, Stalls, Freezes    uint32
	Quiet, ClientCloses                          uint32
	RttMs, LossPermille                          *uint32
	OnlineS                                      uint64
	LastHour                                     int64
	TCPStalls, TCPStalls16K                      uint32
	Initiations, Responses, ResponsesUnmatched   uint32
	// NotKnown are the counters of its protocols that this node cannot tell: their zero means nothing.
	NotKnown []string

	rttSum, rttN, lossSum, packets uint64
}

// Finding is one sign. Evidence points at what it rests on (user:..., conn:<device>:<node>, node:<id>, check:<node>, ...).
type Finding struct {
	Code, Severity string
	Evidence       []string
	Detail         map[string]string
	NodeID         string
	conn           *Conn
}

// Blind says that the node of a "stalls" cannot tell a request without an answer from an answer that got lost.
func (f Finding) Blind() bool {
	return f.conn != nil && slices.Contains(f.conn.NotKnown, "responses_unmatched")
}

// Result is a finished diagnosis. Findings are in the order of Order; Verdict is the first of them, when it is more than a note.
type Result struct {
	Verdict     string
	Findings    []Finding
	Nodes       []Node
	Connections []Conn
	Why         Why
}

// Order ranks findings of equal severity; the first of them is the verdict. It ranks and nothing more: it does not say that one
// finding causes another, and none is dropped.
var Order = []string{
	// The person cannot connect at all, on any node, whatever the nodes and the paths do.
	"disabled", "expired", "over_quota", "no_profiles", "no_node_access",
	// What the counters of the person's own devices say.
	"rejects_auth", "handshake_unanswered", "handshake_answers_lost", "stalls", "tcp_freeze_16k", "freezes", "high_loss", "high_rtt",
	// One of the person's nodes, maybe not the one they use.
	"node_down", "node_problem", "node_blocked_in_country",
	// Some devices, or no sign at all.
	"device_blocked", "device_limit_reached", "never_connected", "no_attempts_in_window", "no_counters",
}

func rank(severity string) int { return slices.Index([]string{"info", "warning", "error"}, severity) }

func u32(n uint32) string { return strconv.FormatUint(uint64(n), 10) }

func enumName(prefix, s string) string { return strings.ToLower(strings.TrimPrefix(s, prefix)) }

// KeyFields are the links/3 counters a key of this protocol can carry at all (DeviceConnection).
func KeyFields(proto string) []string {
	switch strings.ToLower(strings.TrimSpace(proto)) {
	case "awg", "wg", "amneziawg":
		return []string{"initiations", "responses", "responses_unmatched"}
	case "vless":
		return []string{"tcp_stalls", "tcp_stalls_16k"}
	}
	return nil
}

// Diagnose reads the signs off the answers and says what they amount to.
func Diagnose(in Input) Result {
	u := in.User.GetUser()
	r := Result{Findings: []Finding{}, Connections: connections(in.Connection), Nodes: nodes(in)}
	add := func(code, severity string, detail map[string]string, evidence ...string) *Finding {
		r.Findings = append(r.Findings, Finding{Code: code, Severity: severity, Detail: detail, Evidence: evidence})
		return &r.Findings[len(r.Findings)-1]
	}
	for i := range r.Connections {
		connFindings(&r.Connections[i], add)
	}
	for _, n := range r.Nodes {
		switch {
		case n.Status == "down":
			add("node_down", "error", map[string]string{"node": n.Name, "reason": n.Reason}, "node:"+n.ID).NodeID = n.ID
		case n.Status != "online" && n.Status != "unknown":
			add("node_problem", "warning", map[string]string{"node": n.Name, "status": n.Status, "reason": n.Reason}, "node:"+n.ID).NodeID = n.ID
		}
		switch n.Verdict {
		case "blocked", "tcp_blocked", "partial":
			severity := "error"
			if n.Verdict == "partial" {
				severity = "warning"
			}
			add("node_blocked_in_country", severity, map[string]string{"node": n.Name, "verdict": n.Verdict, "confidence": n.Confidence}, "check:"+n.ID).NodeID = n.ID
		}
	}
	for _, b := range in.User.GetBlockedDevices() {
		add("device_blocked", "info", map[string]string{"platform": b.GetPlatform(), "model": b.GetModel()}, "blocked:"+b.GetId())
	}

	// the account itself
	switch {
	case u.GetStatus() == adminv1.UserStatus_USER_STATUS_DISABLED:
		add("disabled", "error", nil, "user:status")
	case Expired(u, in.Now):
		add("expired", "error", map[string]string{"expires_unix": strconv.FormatInt(u.GetExpiresUnix(), 10)}, "user:expires")
	}
	if u.GetStatus() == adminv1.UserStatus_USER_STATUS_LIMITED || u.GetQuotaBytes() > 0 && u.GetUsedBytes() >= u.GetQuotaBytes() {
		add("over_quota", "error", map[string]string{"used_bytes": strconv.FormatUint(u.GetUsedBytes(), 10), "quota_bytes": strconv.FormatUint(u.GetQuotaBytes(), 10)}, "user:quota")
	}
	refused := refusedDevice(in)
	if u.GetDeviceLimit() > 0 && u.GetDevicesUsed() >= u.GetDeviceLimit() || refused != "" {
		evidence := []string{"user:devices"}
		if refused != "" {
			evidence = append(evidence, refused)
		}
		add("device_limit_reached", "warning", map[string]string{"devices": u32(u.GetDevicesUsed()), "limit": u32(u.GetDeviceLimit())}, evidence...)
	}
	if len(in.User.GetProfiles()) == 0 {
		add("no_profiles", "error", nil, "user:profiles")
	}
	if len(r.Nodes) == 0 {
		add("no_node_access", "error", nil, "user:nodes")
	}
	attempts, without := uint32(0), len(in.Connection.GetNodesWithoutCounters())
	for _, c := range r.Connections {
		attempts += c.Connects + c.Rejects + c.Stalls + c.Drops + c.Initiations
	}
	switch {
	case u.GetLastSeenUnix() == 0 && len(in.User.GetDevices()) == 0 && attempts == 0:
		add("never_connected", "warning", nil, "user:last_seen")
	case in.Connection != nil && attempts == 0 && without < len(r.Nodes):
		add("no_attempts_in_window", "info", map[string]string{"hours": strconv.Itoa(in.Hours)}, "user:last_seen")
	}
	if len(r.Nodes) > 0 && without >= len(r.Nodes) {
		add("no_counters", "info", nil, "user:nodes")
	}

	// sort.SliceStable here and below: slices.SortFunc is compiled anew for every type, about 25 KiB of a Worker each
	sort.SliceStable(r.Findings, func(i, j int) bool {
		a, b := r.Findings[i], r.Findings[j]
		return cmp.Or(rank(b.Severity)-rank(a.Severity), slices.Index(Order, a.Code)-slices.Index(Order, b.Code)) < 0
	})
	r.Verdict = "no_issue_found"
	if len(r.Findings) > 0 && rank(r.Findings[0].Severity) >= 1 {
		r.Verdict = r.Findings[0].Code
	}
	r.Why = explain(in, r)
	return r
}

// Expired says whether the person's term is over, also between its end and the round that writes the status.
func Expired(u *adminv1.User, now int64) bool {
	return u.GetStatus() == adminv1.UserStatus_USER_STATUS_EXPIRED || u.GetExpiresUnix() > 0 && u.GetExpiresUnix() <= now
}

// refusedDevice is the open alert, else the newest event, about a device that found no free place.
func refusedDevice(in Input) string {
	ref := ""
	for _, a := range slices.Concat(in.Alerts.GetActive(), in.Alerts.GetHistory()) {
		if a.GetSubject() == in.User.GetUser().GetId() && a.GetKind() == adminv1.AlertKind_ALERT_KIND_DEVICE_LIMIT && a.GetResolvedAtUnix() == 0 {
			ref = "alert:" + a.GetId()
		}
	}
	for _, e := range in.Events {
		if e.GetCode() == "device_limit" && ref == "" {
			ref = "event:" + strconv.FormatInt(e.GetId(), 10)
		}
	}
	return ref
}

// connections adds the rows of one device on one node up, by device and node.
func connections(resp *adminv1.GetUserConnectionResponse) []Conn {
	out := []Conn{}
	at := map[[2]string]int{}
	for _, r := range resp.GetRows() {
		k := [2]string{r.GetDeviceId(), r.GetNodeId()}
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			out = append(out, Conn{DeviceID: r.GetDeviceId(), Platform: r.GetPlatform(), Client: r.GetClient(), NodeID: r.GetNodeId(), NodeName: r.GetNodeName()})
		}
		c := &out[i]
		if p := r.GetProtocol(); p != "" && !slices.Contains(c.Protocols, p) {
			c.Protocols = append(c.Protocols, p)
		}
		c.Connects += r.GetConnects()
		c.Rejects += r.GetRejects()
		c.Drops += r.GetDrops()
		c.Stalls += r.GetStalls()
		c.Freezes += r.GetFreezes()
		c.Quiet += r.GetQuiet()
		c.ClientCloses += r.GetClientCloses()
		c.OnlineS += r.GetOnlineS()
		c.TCPStalls += r.GetTcpStalls()
		c.TCPStalls16K += r.GetTcpStalls_16K()
		c.Initiations += r.GetInitiations()
		c.Responses += r.GetResponses()
		c.ResponsesUnmatched += r.GetResponsesUnmatched()
		for _, f := range KeyFields(r.GetProtocol()) {
			if slices.Contains(r.GetUnsupported(), f) && !slices.Contains(c.NotKnown, f) {
				c.NotKnown = append(c.NotKnown, f)
			}
		}
		c.LastHour = max(c.LastHour, r.GetLastHourUnix())
		c.rttSum += uint64(r.GetRttMs()) * uint64(r.GetRttSamples())
		c.rttN += uint64(r.GetRttSamples())
		c.lossSum += uint64(r.GetLossPermille()) * r.GetPktsSent()
		c.packets += r.GetPktsSent()
	}
	for i := range out {
		c := &out[i]
		if c.rttN > 0 {
			x := uint32(c.rttSum / c.rttN)
			c.RttMs = &x
		}
		if c.packets > 0 {
			x := uint32(c.lossSum / c.packets)
			c.LossPermille = &x
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].DeviceID+"/"+out[i].NodeID < out[j].DeviceID+"/"+out[j].NodeID })
	return out
}

// connFindings reads one connection's counters: its signals, its verdict and a finding for each signal.
func connFindings(c *Conn, add func(code, severity string, detail map[string]string, evidence ...string) *Finding) {
	sign := func(signal, code, severity string, detail map[string]string) {
		c.Signals = append(c.Signals, signal)
		detail["node"] = c.NodeName
		f := add(code, severity, detail, "conn:"+c.DeviceID+":"+c.NodeID)
		f.NodeID, f.conn = c.NodeID, c
	}
	if c.Rejects > 0 {
		sign("rejects", "rejects_auth", "error", map[string]string{"rejects": u32(c.Rejects)})
	}
	awgKnown := !slices.Contains(c.NotKnown, "responses_unmatched") && slices.Contains(c.Protocols, "awg")
	if awgKnown && c.Initiations >= connectiondiag.MinReasonCount && c.Responses*5 < c.Initiations {
		// the node does not answer: our side, whatever the path does
		sign("unanswered", "handshake_unanswered", "error", map[string]string{"initiations": u32(c.Initiations), "responses": u32(c.Responses)})
	}
	if awgKnown && c.Responses >= connectiondiag.MinReasonCount && c.ResponsesUnmatched*100 >= c.Responses*connectiondiag.AnswerLostPct {
		sign("answers_lost", "handshake_answers_lost", "warning", map[string]string{"responses": u32(c.Responses), "responses_unmatched": u32(c.ResponsesUnmatched)})
	}
	if c.Stalls > 0 && (c.Connects == 0 || c.Stalls >= 3) {
		sign("stalls", "stalls", "warning", map[string]string{"stalls": u32(c.Stalls), "connects": u32(c.Connects)})
	}
	if c.TCPStalls16K >= 2 && c.TCPStalls16K*2 >= c.TCPStalls {
		sign("tcp_freeze_16k", "tcp_freeze_16k", "warning", map[string]string{"tcp_stalls": u32(c.TCPStalls), "tcp_stalls_16k": u32(c.TCPStalls16K), "connects": u32(c.Connects)})
	}
	if c.Freezes >= 2 {
		sign("freezes", "freezes", "warning", map[string]string{"freezes": u32(c.Freezes)})
	}
	if c.LossPermille != nil && *c.LossPermille >= lossHighPermille && c.packets >= lossMinPackets {
		sign("high_loss", "high_loss", "warning", map[string]string{"loss_permille": u32(*c.LossPermille)})
	}
	if c.RttMs != nil && *c.RttMs >= rttHighMs && c.rttN >= rttMinSamples {
		sign("high_rtt", "high_rtt", "info", map[string]string{"rtt_ms": u32(*c.RttMs)})
	}
	// the signals are in the order of their weight, so the first is the verdict
	switch {
	case len(c.Signals) > 0:
		c.Verdict = map[string]string{"rejects": "rejected", "unanswered": "unanswered", "answers_lost": "answers_lost", "stalls": "stalled",
			"tcp_freeze_16k": "throttled", "freezes": "frozen", "high_loss": "lossy", "high_rtt": "slow"}[c.Signals[0]]
	case c.Connects+c.Rejects+c.Stalls+c.Drops == 0:
		c.Verdict = "no_attempts"
	default:
		c.Verdict = "ok"
	}
}

// nodes are the nodes of the person's selection with what the panel knows of each, by name.
func nodes(in Input) []Node {
	out := []Node{}
	at := map[string]int{}
	for _, a := range in.User.GetNodeAccess() {
		if a.GetSelected() {
			at[a.GetNodeId()] = len(out)
			out = append(out, Node{ID: a.GetNodeId(), Name: a.GetNodeName(), Protocols: a.GetProtocols(), Status: "unknown", profiles: a.GetProfileIds(), relayed: a.Relayed == nil || a.GetRelayed(),
				NoCounters: slices.Contains(in.Connection.GetNodesWithoutCounters(), a.GetNodeId())})
		}
	}
	for _, c := range in.Overview.GetNodes() {
		if i, ok := at[c.GetId()]; ok {
			n := &out[i]
			n.Status, n.Reason = enumName("NODE_STATUS_", c.GetStatus().String()), c.GetReason().GetCode()
			n.Name = cmp.Or(n.Name, c.GetName())
		}
	}
	for _, c := range in.Checks.GetCountryChecks() {
		if i, ok := at[c.GetNodeId()]; ok {
			out[i].Country, out[i].Verdict, out[i].Confidence = c.GetCountry(), enumName("COUNTRY_VERDICT_", c.GetVerdict().String()), c.GetConfidence()
			out[i].countryStale = countryStale(c)
		}
	}
	for _, row := range in.Checks.GetRows() {
		if i, ok := at[row.GetNodeId()]; ok {
			for _, cell := range row.GetCells() {
				if cell.GetDeployed() && cell.GetFailStreak() > 0 {
					out[i].CheckFail, out[i].Streak = true, max(out[i].Streak, cell.GetFailStreak())
				}
			}
			out[i].checks, out[i].checksUnknown = readChecks(in, out[i], row)
		}
	}
	for _, r := range in.Connection.GetRows() { // a relay they went through counts also when it is switched off by now
		if i, ok := at[r.GetNodeId()]; ok && r.GetViaNodeId() != "" {
			out[i].relayed = true
		}
	}
	for _, a := range in.Alerts.GetActive() {
		if i, ok := at[a.GetNodeId()]; ok && a.GetKind() == adminv1.AlertKind_ALERT_KIND_NODE_DOWN {
			out[i].SinceUnix = cmp.Or(a.GetOpenedUnix(), a.GetFirstSeenUnix())
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name+out[i].ID < out[j].Name+out[j].ID })
	return out
}
