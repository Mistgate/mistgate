package cause

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/countryreach"
)

const (
	now  = int64(1_800_000_000)
	hour = int64(3600)

	online    = adminv1.NodeStatus_NODE_STATUS_ONLINE
	down      = adminv1.NodeStatus_NODE_STATUS_DOWN
	noTraffic = adminv1.NodeStatus_NODE_STATUS_NO_TRAFFIC
)

// world is a person with an unlimited term and quota, five places, one profile and the given nodes, all online, whose checks pass;
// they were on two hours ago and their phone connected there.
func world(ids ...string) *Input {
	in := &Input{
		Now: now, Hours: 24,
		User: &adminv1.GetUserResponse{
			User:     &adminv1.User{Id: "alice", Status: adminv1.UserStatus_USER_STATUS_ACTIVE, DeviceLimit: 5, DevicesUsed: 1, LastSeenUnix: now - 2*hour},
			Devices:  []*adminv1.Device{{Id: "phone"}},
			Profiles: []*adminv1.ProfileRef{{Id: "main", Protocol: "hysteria2"}},
		},
		Connection: &adminv1.GetUserConnectionResponse{},
		Overview:   &adminv1.OverviewResponse{},
		Checks:     &adminv1.GetChecksResponse{IntervalS: 300, Columns: []*adminv1.CheckColumn{{ProfileId: "main", Protocol: "hysteria2"}, {ProfileId: "other", Protocol: "hysteria2"}}},
		Alerts:     &adminv1.ListAlertsResponse{},
	}
	for _, id := range ids {
		in.User.NodeAccess = append(in.User.NodeAccess, &adminv1.NodeAccess{NodeId: id, NodeName: id, Selected: true, Protocols: []string{"hysteria2"}, ProfileIds: []string{"main"}, Relayed: proto.Bool(false)})
		in.Overview.Nodes = append(in.Overview.Nodes, &adminv1.NodeCard{Id: id, Name: id, Status: online})
		in.Checks.Rows = append(in.Checks.Rows, &adminv1.CheckRow{NodeId: id, Cells: []*adminv1.CheckCell{passed(), {}}})
	}
	if len(ids) > 0 {
		in.Connection.Rows = []*adminv1.DeviceConnection{{DeviceId: "phone", NodeId: ids[0], NodeName: ids[0], Protocol: "hysteria2", Connects: 4, OnlineS: 900, LastHourUnix: now - 3*hour}}
	}
	return in
}

func cell(st adminv1.CheckStatus, ago int64, streak uint32, code string) *adminv1.CheckCell {
	return &adminv1.CheckCell{Deployed: true, FailStreak: streak, Last: &adminv1.CheckResult{Status: st, AtUnix: now - ago, ErrorCode: code}}
}
func passed() *adminv1.CheckCell { return cell(adminv1.CheckStatus_CHECK_STATUS_OK, 60, 0, "") }
func failed() *adminv1.CheckCell {
	return cell(adminv1.CheckStatus_CHECK_STATUS_FAILED, 60, 2, "timeout")
}
func skipped(code string) *adminv1.CheckCell {
	return cell(adminv1.CheckStatus_CHECK_STATUS_SKIPPED, 0, 0, code)
}

func (in *Input) status(i int, st adminv1.NodeStatus) *Input {
	in.Overview.Nodes[i].Status = st
	return in
}

// silent is a node that lost its agent: the panel skips its checks, and what they said before is no news.
func (in *Input) silent(i int) *Input {
	id := in.Overview.Nodes[i].Id
	in.Alerts.Active = append(in.Alerts.Active, &adminv1.Alert{Id: "a", Kind: adminv1.AlertKind_ALERT_KIND_NODE_DOWN, NodeId: id, OpenedUnix: now - 2*hour})
	return in.status(i, down).cells(i, skipped("node_offline"))
}
func (in *Input) cells(i int, cells ...*adminv1.CheckCell) *Input {
	in.Checks.Rows[i].Cells = cells
	return in
}
func (in *Input) row(f func(r *adminv1.DeviceConnection)) *Input {
	f(in.Connection.Rows[0])
	return in
}
func (in *Input) user(f func(u *adminv1.User)) *Input {
	f(in.User.User)
	return in
}
func (in *Input) with(f func(in *Input)) *Input {
	f(in)
	return in
}

// say puts an answer in one line: cause, what follows, what else, what was not checked.
func say(w Why) string {
	item := func(it Item) string {
		var names []string
		for _, n := range it.Nodes {
			names = append(names, n.Name)
		}
		s := it.Code
		if len(names) > 0 {
			s += "(" + strings.Join(names, "+") + fmt.Sprintf(" of %d)", it.NodesTotal)
		}
		if it.Count+it.Value > 0 {
			s += fmt.Sprintf("=%d", it.Count+it.Value)
		}
		return s
	}
	out := "none: " + w.NoCause
	if w.Cause != nil {
		out = map[bool]string{true: "certain: ", false: "likely: "}[w.Certain] + item(*w.Cause)
	}
	if len(w.Because) > 0 {
		out += "; because " + strings.Join(w.Because, ",")
	}
	for i, it := range w.Also {
		out += map[bool]string{true: "; also ", false: ", "}[i == 0] + item(it)
	}
	for i, g := range w.NotChecked {
		out += map[bool]string{true: "; not checked ", false: ", "}[i == 0] + g.What + map[bool]string{true: "", false: "(" + g.NodeName + ")"}[g.NodeID == ""] + ":" + g.Reason
	}
	return out
}

func TestWhy(t *testing.T) {
	noRows := func(in *Input) { in.Connection.Rows = nil }
	type row = adminv1.DeviceConnection
	type user = adminv1.User
	for _, tc := range []struct {
		name string
		in   *Input
		want string
	}{
		{"all is well", world("de1", "nl1"), "none: no_sign"},

		// the access
		{"disabled, whatever else", world("de1").silent(0).user(func(u *user) { u.Status = adminv1.UserStatus_USER_STATUS_DISABLED }),
			"certain: disabled; because keys_paused; also node_down(de1 of 1); not checked counters(de1):node_offline, checks(de1):node_offline"},
		{"expired, and the refusals only beside it", world("de1").user(func(u *user) { u.ExpiresUnix = now - 60 }).row(func(r *row) { r.Rejects = 14 }),
			"certain: expired; because keys_paused; also rejects_auth(de1 of 1)=14"},
		{"over quota", world("de1").user(func(u *user) { u.Status = adminv1.UserStatus_USER_STATUS_LIMITED }), "certain: over_quota; because keys_paused"},
		{"expired and over quota", world("de1").user(func(u *user) { u.ExpiresUnix, u.QuotaBytes, u.UsedBytes = now-60, 5, 6 }), "certain: expired; because keys_paused; also over_quota"},
		{"no profiles", world("de1").with(func(in *Input) { in.User.Profiles, in.User.NodeAccess[0].Protocols = nil, nil }), "certain: no_profiles"},
		{"no nodes", world(), "certain: no_node_access"},
		{"nothing deployed", world("de1", "nl1").with(func(in *Input) { in.User.NodeAccess[0].Protocols, in.User.NodeAccess[1].Protocols = nil, nil }), "certain: nothing_deployed"},

		// a silent node is never certain, one or all of them
		{"the only node is silent", world("de1").silent(0), "likely: node_down(de1 of 1); because counters_stale; not checked counters(de1):node_offline, checks(de1):node_offline"},
		{"old failures of a silent node are no news", world("de1").silent(0).cells(0, failed()),
			"likely: node_down(de1 of 1); because counters_stale; not checked counters(de1):node_offline, checks(de1):node_offline"},
		{"every node is silent", world("de1", "nl1").silent(0).silent(1),
			"likely: node_down(de1+nl1 of 2); because counters_stale; not checked counters(de1):node_offline, checks(de1):node_offline, counters(nl1):node_offline, checks(nl1):node_offline"},
		{"one is silent, the other fails", world("de1", "nl1").silent(0).status(1, noTraffic).cells(1, failed()),
			"likely: node_down(de1 of 2); because counters_stale; also node_unreachable(nl1 of 2); not checked counters(de1):node_offline, checks(de1):node_offline"},
		{"one is silent with old failures, the other fails", world("de1", "nl1").silent(0).cells(0, failed()).cells(1, failed()),
			"likely: node_down(de1 of 2); because counters_stale; also node_unreachable(nl1 of 2); not checked counters(de1):node_offline, checks(de1):node_offline"},
		{"a silent node where nothing of theirs runs", world("de1", "nl1").silent(1).with(func(in *Input) { in.User.NodeAccess[1].Protocols = nil }), "none: no_sign"},

		// connected, fresh checks fail
		{"every node fails", world("de1", "nl1").status(0, noTraffic).status(1, noTraffic).cells(0, failed()).cells(1, failed()), "certain: node_unreachable(de1+nl1 of 2)"},
		{"every node fails, but the person is on", world("de1").status(0, noTraffic).cells(0, failed()).user(func(u *user) { u.Online = true }), "likely: node_unreachable(de1 of 1)"},
		{"every node fails, seen 59 minutes ago", world("de1").cells(0, failed()).user(func(u *user) { u.LastSeenUnix = now - 59*60 }), "likely: node_unreachable(de1 of 1)"},
		{"every node fails, seen an hour ago", world("de1").cells(0, failed()).user(func(u *user) { u.LastSeenUnix = now - hour }), "certain: node_unreachable(de1 of 1)"},
		{"every node fails, a connection in this hour", world("de1").cells(0, failed()).row(func(r *row) { r.LastHourUnix = now - hour }), "likely: node_unreachable(de1 of 1)"},
		{"every node fails, no counters to tell", world("de1").cells(0, failed()).with(func(in *Input) { in.Connection = nil }), "likely: node_unreachable(de1 of 1); not checked counters:unavailable"},
		{"every node fails, one does not count", world("de1", "nl1").cells(0, failed()).cells(1, failed()).with(func(in *Input) { in.Connection.NodesWithoutCounters = []string{"nl1"} }),
			"likely: node_unreachable(de1+nl1 of 2); not checked counters(nl1):agent_old"},
		{"every node fails, a relay leads to one", world("de1", "nl1").cells(0, failed()).cells(1, failed()).with(func(in *Input) { in.User.NodeAccess[1].Relayed = proto.Bool(true) }),
			"likely: node_unreachable(de1+nl1 of 2)"},
		{"every node fails, whether a relay leads there is not said", world("de1").cells(0, failed()).with(func(in *Input) { in.User.NodeAccess[0].Relayed = nil }), "likely: node_unreachable(de1 of 1)"},
		{"every node fails, they came through a relay today", world("de1").cells(0, failed()).row(func(r *row) { r.ViaNodeId = "msk1" }), "likely: node_unreachable(de1 of 1)"},
		{"every node fails, the answer names no profiles", world("de1").cells(0, failed()).with(func(in *Input) { in.User.NodeAccess[0].ProfileIds = nil }), "likely: node_unreachable(de1 of 1)"},
		{"a profile they get on another node only fails here", world("de1").with(func(in *Input) {
			in.User.Profiles = append(in.User.Profiles, &adminv1.ProfileRef{Id: "other", Protocol: "hysteria2"})
		}).cells(0, passed(), failed()), "none: no_sign"},
		{"and does not hide that theirs fails", world("de1").with(func(in *Input) {
			in.User.Profiles = append(in.User.Profiles, &adminv1.ProfileRef{Id: "other", Protocol: "hysteria2"})
		}).cells(0, failed(), passed()), "certain: node_unreachable(de1 of 1)"},
		{"a profile added a moment ago has no check yet", world("de1").cells(0, failed()).with(func(in *Input) { in.User.NodeAccess[0].ProfileIds = []string{"main", "new"} }),
			"likely: node_unreachable(de1 of 1); not checked checks(de1):not_yet"},
		{"a profile of another node added here a moment ago", world("de1").with(func(in *Input) {
			in.User.Profiles = append(in.User.Profiles, &adminv1.ProfileRef{Id: "other", Protocol: "hysteria2"})
			in.User.NodeAccess[0].ProfileIds = []string{"main", "other"}
		}).cells(0, failed(), &adminv1.CheckCell{}), "likely: node_unreachable(de1 of 1); not checked checks(de1):not_yet"},
		{"no profiles named: one that does not run here is not theirs here", world("de1").with(func(in *Input) {
			in.User.Profiles = append(in.User.Profiles, &adminv1.ProfileRef{Id: "other", Protocol: "hysteria2"})
			in.User.NodeAccess[0].ProfileIds = nil
		}), "none: no_sign"},
		{"one of two fails", world("de1", "nl1").status(0, noTraffic).cells(0, failed()), "likely: node_unreachable(de1 of 2)"},
		{"another person's profile fails", world("de1").status(0, noTraffic).cells(0, passed(), failed()), "none: unclear; also node_problem(de1 of 1)"},
		{"another person's profile passes", world("de1").cells(0, failed(), passed()), "certain: node_unreachable(de1 of 1)"},
		{"one of their two profiles fails", world("de1").with(func(in *Input) { in.Checks.Columns[1].ProfileId = "main" }).cells(0, failed(), passed()),
			"none: unclear; also node_problem(de1 of 1)"},
		{"one fails, one is not known", world("de1").with(func(in *Input) { in.Checks.Columns[1].ProfileId = "main" }).cells(0, failed(), skipped("client_unsupported")),
			"likely: node_unreachable(de1 of 1); not checked checks(de1):client_unsupported"},
		{"one failed round", world("de1").cells(0, cell(adminv1.CheckStatus_CHECK_STATUS_FAILED, 60, 1, "timeout")), "none: incomplete; not checked checks(de1):confirming"},
		{"the last failure is three intervals old", world("de1").cells(0, cell(adminv1.CheckStatus_CHECK_STATUS_FAILED, 900, 9, "timeout")), "certain: node_unreachable(de1 of 1)"},
		{"older than that", world("de1").cells(0, cell(adminv1.CheckStatus_CHECK_STATUS_FAILED, 901, 9, "timeout")), "none: incomplete; not checked checks(de1):stale"},
		{"a pass that is too old", world("de1").cells(0, cell(adminv1.CheckStatus_CHECK_STATUS_OK, 901, 0, "")), "none: incomplete; not checked checks(de1):stale"},
		{"the node's status is not known", world("de1").cells(0, failed()).with(func(in *Input) { in.Overview = nil }), "likely: node_unreachable(de1 of 1); not checked node_status:unavailable"},
		{"the node is updating", world("de1").cells(0, failed()).status(0, adminv1.NodeStatus_NODE_STATUS_UPDATING), "likely: node_unreachable(de1 of 1)"},
		{"no profiles named: what passes is of a protocol not given to them", world("de1").with(func(in *Input) {
			in.User.NodeAccess[0].ProfileIds, in.Checks.Columns[1] = nil, &adminv1.CheckColumn{ProfileId: "main", Protocol: "awg"}
		}).cells(0, failed(), passed()), "likely: node_unreachable(de1 of 1)"},
		{"no profiles named: plain WireGuard is theirs under its own name", world("de1").with(func(in *Input) {
			in.User.NodeAccess[0].ProfileIds = nil
			in.Checks.Columns[1], in.User.NodeAccess[0].Protocols = &adminv1.CheckColumn{ProfileId: "main", Protocol: "awg", AwgVersion: "wg"}, []string{"hysteria2", "wg"}
		}).cells(0, failed(), passed()), "none: unclear; also node_problem(de1 of 1)"},
		{"the panel's way out is suspected", world("de1").cells(0, failed()).with(checkAlert("panel_egress", "", "")), "likely: node_unreachable(de1 of 1)"},
		{"the path of the checks is suspected", world("de1").cells(0, failed()).with(checkAlert("probe_path", "", "")), "likely: node_unreachable(de1 of 1)"},
		{"the panel's UDP path to the node is suspected", world("de1").cells(0, failed()).with(checkAlert("inb", "de1", "health.alert.check_failed.why.panel_udp_path")), "likely: node_unreachable(de1 of 1)"},
		{"an alert about the node itself", world("de1").cells(0, failed()).with(checkAlert("inb", "de1", "health.alert.check_failed.why.timeout")), "certain: node_unreachable(de1 of 1)"},
		{"the alerts cannot be read", world("de1").cells(0, failed()).with(func(in *Input) { in.Alerts = nil }), "likely: node_unreachable(de1 of 1); not checked alerts:unavailable"},

		// a check that did not run is not a failed one
		{"no client for the profile, and they connect", world("de1").cells(0, skipped("client_unsupported")), "none: no_sign; not checked checks(de1):client_unsupported"},
		{"the profile is off, and they connect", world("de1").cells(0, skipped("inbound_disabled")), "none: no_sign; not checked checks(de1):inbound_disabled"},
		{"no client for the profile, no connections", world("de1").cells(0, skipped("client_unsupported")).with(noRows).user(func(u *user) { u.LastSeenUnix = now - 25*hour }),
			"none: incomplete; not checked checks(de1):client_unsupported"},
		{"no client for the profile, and a sign", world("de1").cells(0, skipped("client_unsupported")).row(func(r *row) { r.Rejects = 2 }),
			"none: incomplete; also rejects_auth(de1 of 1)=2; not checked checks(de1):client_unsupported"},
		{"no client for one profile, the other is late", world("de1").with(func(in *Input) { in.Checks.Columns[1].ProfileId = "main" }).cells(0, skipped("client_unsupported"), skipped("inbound_pending")),
			"none: incomplete; not checked checks(de1):client_unsupported, checks(de1):inbound_pending"},
		{"the profile failed to start", world("de1").cells(0, skipped("inbound_failed")), "none: incomplete; not checked checks(de1):inbound_failed"},
		{"a row shorter than the header", world("de1").with(func(in *Input) { in.Checks.Columns[1].ProfileId = "main" }).cells(0, failed()),
			"likely: node_unreachable(de1 of 1); not checked checks(de1):not_yet"},
		{"still being set up", world("de1").cells(0, skipped("inbound_pending")), "none: incomplete; not checked checks(de1):inbound_pending"},
		{"no round yet", world("de1").cells(0, &adminv1.CheckCell{Deployed: true}), "none: incomplete; not checked checks(de1):not_yet"},
		{"no row for the node", world("de1").with(func(in *Input) { in.Checks.Rows = nil }), "none: incomplete; not checked checks(de1):not_yet"},

		// the counters and the country
		{"refusals name no cause", world("de1").row(func(r *row) { r.Rejects = 14 }), "none: unclear; also rejects_auth(de1 of 1)=14"},
		{"the node does not answer", world("de1", "nl1").row(func(r *row) { r.Protocol, r.Connects, r.Initiations, r.Stalls = "awg", 0, 9, 9 }),
			"likely: handshake_unanswered(de1 of 2)=9; also stalls(de1 of 2)=9"},
		{"the answers are lost", world("de1").row(func(r *row) { r.Protocol, r.Initiations, r.Responses, r.ResponsesUnmatched = "awg", 9, 9, 8 }), "likely: handshake_answers_lost(de1 of 1)=8"},
		{"connections do not complete", world("de1").row(func(r *row) { r.Stalls = 3 }), "likely: stalls(de1 of 1)=3"},
		{"they freeze at the start", world("de1").row(func(r *row) { r.TcpStalls, r.TcpStalls_16K = 4, 3 }), "likely: tcp_freeze_16k(de1 of 1)=3"},
		{"loss, the worst of two devices", world("de1").with(func(in *Input) {
			in.Connection.Rows[0].LossPermille, in.Connection.Rows[0].PktsSent = 60, 900
			in.Connection.Rows = append(in.Connection.Rows, &row{DeviceId: "tablet", NodeId: "de1", NodeName: "de1", Protocol: "hysteria2", LossPermille: 120, PktsSent: 900})
		}), "likely: high_loss(de1 of 1)=120"},
		{"the worst comes first", world("de1").with(func(in *Input) {
			in.Connection.Rows[0].LossPermille, in.Connection.Rows[0].PktsSent = 120, 900
			in.Connection.Rows = append(in.Connection.Rows, &row{DeviceId: "tablet", NodeId: "de1", NodeName: "de1", Protocol: "hysteria2", LossPermille: 60, PktsSent: 900})
		}), "likely: high_loss(de1 of 1)=120"},
		{"stalls of two devices add up", world("de1").with(func(in *Input) {
			in.Connection.Rows[0].Stalls = 3
			in.Connection.Rows = append(in.Connection.Rows, &row{DeviceId: "tablet", NodeId: "de1", NodeName: "de1", Protocol: "hysteria2", Stalls: 4})
		}), "likely: stalls(de1 of 1)=7"},
		{"delay alone", world("de1").row(func(r *row) { r.RttMs, r.RttSamples = 450, 5 }), "likely: high_rtt(de1 of 1)=450"},
		{"a node they no longer have", world("de1").row(func(r *row) { r.NodeId, r.NodeName, r.Stalls = "old", "old", 5 }), "none: unclear; also stalls(old of 1)=5"},
		{"they connect only to a node they no longer have", world("de1").row(func(r *row) { r.NodeId = "old" }), "none: unclear"},
		{"they connected days ago", world("de1").with(func(in *Input) { in.Hours = 168 }).row(func(r *row) { r.LastHourUnix = now - 30*hour }), "none: unclear"},
		{"they connected days ago, and only tried today", world("de1").with(func(in *Input) { in.Hours, in.User.User.LastSeenUnix = 168, now-100*hour }).row(func(r *row) { r.Stalls, r.LastHourUnix = 2, now-hour }),
			"none: unclear"},
		{"blocked in the country", world("de1").with(country(adminv1.CountryVerdict_COUNTRY_VERDICT_BLOCKED)), "likely: node_blocked_in_country(de1 of 1)"},
		{"partly blocked", world("de1").with(country(adminv1.CountryVerdict_COUNTRY_VERDICT_PARTIAL)).row(func(r *row) { r.Freezes = 2 }), "likely: freezes(de1 of 1)=2; also node_partly_in_country(de1 of 1)"},
		{"silent, and blocked in the country before", world("de1", "nl1").silent(0).with(country(adminv1.CountryVerdict_COUNTRY_VERDICT_BLOCKED)),
			"likely: node_down(de1 of 2); because counters_stale; not checked counters(de1):node_offline, checks(de1):node_offline"},
		{"silent, and partly blocked before", world("de1", "nl1").silent(0).with(country(adminv1.CountryVerdict_COUNTRY_VERDICT_PARTIAL)),
			"likely: node_down(de1 of 2); because counters_stale; not checked counters(de1):node_offline, checks(de1):node_offline"},
		{"the country check is too old", world("de1").with(func(in *Input) {
			in.Checks.CountryChecks = []*adminv1.CountryCheck{{NodeId: "de1", Country: "RU", Verdict: adminv1.CountryVerdict_COUNTRY_VERDICT_UNKNOWN, GlobalpingVerdict: adminv1.CountryVerdict_COUNTRY_VERDICT_BLOCKED}}
		}), "none: incomplete; not checked country(de1):stale"},
		{"too old, but another source is fresh", world("de1").with(func(in *Input) {
			in.Checks.CountryChecks = []*adminv1.CountryCheck{{NodeId: "de1", Country: "RU", Verdict: adminv1.CountryVerdict_COUNTRY_VERDICT_OK, GlobalpingVerdict: adminv1.CountryVerdict_COUNTRY_VERDICT_BLOCKED}}
		}), "none: no_sign"},
		{"the country check is fresh", world("de1").with(func(in *Input) {
			in.Checks.CountryChecks = []*adminv1.CountryCheck{{NodeId: "de1", Country: "RU", Verdict: adminv1.CountryVerdict_COUNTRY_VERDICT_OK, GlobalpingVerdict: adminv1.CountryVerdict_COUNTRY_VERDICT_OK,
				SourceVerdicts: []*adminv1.SourceVerdict{{Source: "globalping", Verdict: adminv1.CountryVerdict_COUNTRY_VERDICT_OK}}}}
		}), "none: no_sign"},
		{"only on a list", world("de1").with(country(adminv1.CountryVerdict_COUNTRY_VERDICT_LISTED)), "none: no_sign"},

		// devices
		{"a blocked device is no cause", world("de1").with(func(in *Input) { in.User.BlockedDevices = []*adminv1.BlockedDevice{{Id: "old"}} }), "none: no_sign; also device_blocked"},
		{"every place is taken", world("de1").user(func(u *user) { u.DevicesUsed = 5 }).with(func(in *Input) { in.User.Devices[0].Idle = true }), "none: no_sign; also device_limit_reached, device_idle"},
		{"every place is taken and a device was refused", world("de1").user(func(u *user) { u.DevicesUsed = 5 }).with(func(in *Input) {
			in.Alerts.Active = []*adminv1.Alert{{Id: "l", Kind: adminv1.AlertKind_ALERT_KIND_DEVICE_LIMIT, Subject: "alice"}}
		}), "likely: device_limit_reached"},
		{"a device was refused, now there is room", world("de1").with(func(in *Input) {
			in.Alerts.Active = []*adminv1.Alert{{Id: "l", Kind: adminv1.AlertKind_ALERT_KIND_DEVICE_LIMIT, Subject: "alice"}}
		}), "none: no_sign"},
		{"idle with places free", world("de1").with(func(in *Input) { in.User.Devices[0].Idle = true }), "none: no_sign"},

		// nothing seen
		{"never came", world("de1").with(noRows).with(func(in *Input) { in.User.Devices, in.User.User.LastSeenUnix = nil, 0 }), "none: never_connected"},
		{"never came, but the counters cannot be read", world("de1").with(func(in *Input) { in.User.Devices, in.User.User.LastSeenUnix, in.Connection = nil, 0, nil }),
			"none: incomplete; not checked counters:unavailable"},
		{"never came, but one node does not count", world("de1", "nl1").with(noRows).with(func(in *Input) {
			in.User.Devices, in.User.User.LastSeenUnix, in.Connection.NodesWithoutCounters = nil, 0, []string{"nl1"}
		}), "none: incomplete; not checked counters(nl1):agent_old"},
		{"never came, and the alerts cannot be read", world("de1").with(noRows).with(func(in *Input) { in.User.Devices, in.User.User.LastSeenUnix, in.Alerts = nil, 0, nil }),
			"none: never_connected; not checked alerts:unavailable"},
		{"no attempts", world("de1").with(noRows).user(func(u *user) { u.LastSeenUnix = now - 25*hour }), "none: no_attempts"},
		{"no attempts, but seen in the window", world("de1").with(noRows), "none: unclear"},
		{"no attempts, but one node does not count", world("de1", "nl1").with(noRows).with(func(in *Input) {
			in.User.User.LastSeenUnix, in.Connection.NodesWithoutCounters = now-25*hour, []string{"nl1"}
		}), "none: incomplete; not checked counters(nl1):agent_old"},
		{"online without a counted connect", world("de1").row(func(r *row) { r.Protocol, r.Connects = "vless", 0 }), "none: no_sign"},

		// a source that cannot be read is never "all is well"
		{"no counters", world("de1").with(func(in *Input) { in.Connection = nil }), "none: incomplete; not checked counters:unavailable"},
		{"no status", world("de1").with(func(in *Input) { in.Overview = nil }), "none: incomplete; not checked node_status:unavailable"},
		{"no checks", world("de1").with(func(in *Input) { in.Checks = nil }), "none: incomplete; not checked checks:unavailable"},
		{"no alerts", world("de1").with(func(in *Input) { in.Alerts = nil }), "none: incomplete; not checked alerts:unavailable"},
		{"no events", world("de1").with(func(in *Input) { in.EventsFailed = true }), "none: incomplete; not checked events:unavailable"},
		{"one node has no status", world("de1", "nl1").with(func(in *Input) { in.Overview.Nodes = in.Overview.Nodes[:1] }), "none: incomplete; not checked node_status(nl1):unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := say(Diagnose(*tc.in).Why); got != tc.want {
				t.Errorf("\n got %s\nwant %s", got, tc.want)
			}
		})
	}
}

func country(v adminv1.CountryVerdict) func(*Input) {
	return func(in *Input) {
		in.Checks.CountryChecks = []*adminv1.CountryCheck{{NodeId: "de1", Country: "RU", Verdict: v}}
	}
}

func checkAlert(subject, node, why string) func(*Input) {
	return func(in *Input) {
		in.Alerts.Active = []*adminv1.Alert{{Id: "c", Kind: adminv1.AlertKind_ALERT_KIND_CHECK_FAILED, Subject: subject, NodeId: node, WhyKey: why}}
	}
}

// The words by which the health checks blame the panel's own path are theirs; a renamed one must be renamed here too.
func TestPanelSuspectedKnowsTheWords(t *testing.T) {
	src, err := os.ReadFile("../health/eval.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, re := range []string{`panelEgressSubject\s*= "panel_egress"`, `panelProbeSubject\s*= "probe_path"`, `panelUDPPathVariant\s*= "panel_udp_path"`} {
		if !regexp.MustCompile(re).Match(src) {
			t.Errorf("health/eval.go has no %s", re)
		}
	}
	if countryreach.SourceGlobalping != "globalping" {
		t.Error("the source of the country check has another name")
	}
}

func TestWhySaysSinceWhenAndWhere(t *testing.T) {
	if n := Diagnose(*world("de1").silent(0)).Why.Cause.Nodes[0]; n.SinceUnix != now-2*hour {
		t.Errorf("silent since %d", n.SinceUnix)
	}
	if n := Diagnose(*world("de1").with(country(adminv1.CountryVerdict_COUNTRY_VERDICT_TCP_BLOCKED))).Why.Cause.Nodes[0]; n.Country != "RU" {
		t.Errorf("blocked in %q", n.Country)
	}
}

// Over random mixes: certain is said only of the codes that may be certain, a cause always has its evidence, no finding about the
// person is dropped, nothing is said twice, and the order in which the sources list things changes nothing.
func TestWhyHolds(t *testing.T) {
	causes := map[string]int{}
	for seed := range uint64(3000) {
		rnd := rand.New(rand.NewPCG(seed, 7))
		chance := func(pct int) bool { return rnd.IntN(100) < pct }
		in := world("de1", "nl1", "fi1")
		in.User.User.Status = adminv1.UserStatus(1 + max(0, rnd.IntN(12)-8))
		in.User.User.DevicesUsed, in.User.User.Online = uint32(rnd.IntN(6)), chance(20)
		in.User.User.LastSeenUnix = now - int64(rnd.IntN(4))*hour
		in.User.Devices = append(in.User.Devices, &adminv1.Device{Id: "tablet", Idle: chance(30)})
		in.User.BlockedDevices = []*adminv1.BlockedDevice{{Id: "one"}, {Id: "two"}}
		in.User.Devices[0].Idle = chance(30)
		in.Connection.Rows = nil
		for i := range 3 {
			if chance(20) {
				in.User.NodeAccess[i].Protocols, in.User.NodeAccess[i].ProfileIds = nil, nil
			}
			in.User.NodeAccess[i].Relayed = proto.Bool(chance(10))
			switch rnd.IntN(4) {
			case 0:
				in.silent(i)
			case 1:
				in.cells(i, failed())
			case 2:
				in.cells(i, skipped("client_unsupported"))
			}
			for range rnd.IntN(3) {
				in.Connection.Rows = append(in.Connection.Rows, &adminv1.DeviceConnection{DeviceId: []string{"phone", "tablet"}[rnd.IntN(2)], NodeId: in.User.NodeAccess[i].NodeId,
					NodeName: in.User.NodeAccess[i].NodeName, Protocol: []string{"hysteria2", "awg", "vless"}[rnd.IntN(3)], Connects: uint32(rnd.IntN(3)), Rejects: uint32(max(0, rnd.IntN(9)-6)),
					Stalls: uint32(rnd.IntN(5)), Freezes: uint32(rnd.IntN(4)), Initiations: uint32(rnd.IntN(9)), Responses: uint32(rnd.IntN(9)), LastHourUnix: now - int64(rnd.IntN(5))*hour})
			}
		}
		for _, drop := range []func(){func() { in.Connection = nil }, func() { in.Overview = nil }, func() { in.Checks = nil }, func() { in.Alerts = nil }} {
			if chance(5) {
				drop()
			}
		}
		r := Diagnose(*in)
		w := r.Why
		causes[say(Why{Cause: w.Cause, Certain: w.Certain, NoCause: w.NoCause})]++
		all := slices.Clone(w.Also)
		if w.Cause != nil {
			all = append(all, *w.Cause)
		}
		if (w.Cause == nil) != (w.NoCause != "") || w.Certain && w.Cause == nil {
			t.Fatalf("seed %d: %s", seed, say(w))
		}
		if w.Certain && !slices.Contains(append(slices.Clone(certainCodes), "node_unreachable"), w.Cause.Code) {
			t.Fatalf("seed %d: certain of %s", seed, w.Cause.Code)
		}
		if w.NoCause == "no_attempts" && len(w.NotChecked) > 0 || w.NoCause == "no_sign" && slices.ContainsFunc(w.NotChecked, func(g Gap) bool { return !slices.Contains(lasting, g.Reason) }) {
			t.Fatalf("seed %d: %s", seed, say(w))
		}
		if w.Certain && w.Cause.Code == "node_unreachable" && slices.ContainsFunc(in.User.NodeAccess, func(a *adminv1.NodeAccess) bool { return len(a.Protocols) > 0 && a.GetRelayed() }) {
			t.Fatalf("seed %d: certain although a relay leads around: %s", seed, say(w))
		}
		seen := map[string]bool{}
		var evidence []string
		for _, it := range all {
			if len(it.Evidence) == 0 {
				t.Fatalf("seed %d: %s without evidence", seed, it.Code)
			}
			evidence = append(evidence, it.Evidence...)
			k := it.Code
			for _, n := range it.Nodes {
				k += "/" + n.ID
			}
			if it.Code == "device_idle" {
				k += it.Devices[0]
			}
			if seen[k] {
				t.Fatalf("seed %d: %s twice", seed, k)
			}
			seen[k] = true
		}
		for _, f := range r.Findings {
			if f.conn != nil && !slices.ContainsFunc(all, func(it Item) bool { return it.Code == f.Code && slices.Contains(it.Evidence, f.Evidence[0]) }) {
				t.Fatalf("seed %d: %s %v is lost in %s", seed, f.Code, f.Evidence, say(w))
			}
		}

		rnd.Shuffle(3, func(i, j int) {
			a := in.User.NodeAccess
			a[i], a[j] = a[j], a[i]
		})
		slices.Reverse(in.User.Devices)
		slices.Reverse(in.User.BlockedDevices)
		if in.Connection != nil {
			slices.Reverse(in.Connection.Rows)
		}
		if in.Checks != nil {
			slices.Reverse(in.Checks.Rows)
		}
		if in.Alerts != nil {
			slices.Reverse(in.Alerts.Active)
		}
		if again := Diagnose(*in).Why; !reflect.DeepEqual(again, w) {
			t.Fatalf("seed %d: the order of the sources changed the answer\n%s\n%s", seed, say(w), say(again))
		}
	}
	for _, code := range []string{"certain: node_unreachable", "certain: disabled", "certain: nothing_deployed", "likely: node_down", "likely: node_unreachable", "none: incomplete"} {
		if !slices.ContainsFunc(slices.Collect(keys(causes)), func(k string) bool { return strings.HasPrefix(k, code) }) {
			t.Errorf("no mix gives %q", code)
		}
	}
}

func keys(m map[string]int) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// A source that answers with an error stays nil and is named.
func TestReadLeavesAFailedSourceOut(t *testing.T) {
	bad := errors.New("no")
	src := Sources{
		Connection: func(_ context.Context, r *connect.Request[adminv1.GetUserConnectionRequest]) (*connect.Response[adminv1.GetUserConnectionResponse], error) {
			if r.Msg.UserId != "alice" || r.Msg.Hours != 24 {
				t.Errorf("asked for %v", r.Msg)
			}
			return connect.NewResponse(&adminv1.GetUserConnectionResponse{}), nil
		},
		Overview: func(context.Context, *connect.Request[adminv1.OverviewRequest]) (*connect.Response[adminv1.OverviewResponse], error) {
			return nil, bad
		},
		Checks: func(context.Context, *connect.Request[adminv1.GetChecksRequest]) (*connect.Response[adminv1.GetChecksResponse], error) {
			return nil, bad
		},
		Alerts: func(context.Context, *connect.Request[adminv1.ListAlertsRequest]) (*connect.Response[adminv1.ListAlertsResponse], error) {
			return nil, bad
		},
	}
	in := Read(context.Background(), src, world("de1").User, 24, now)
	if got := in.Unavailable(); in.Connection == nil || !slices.Equal(got, []string{"node_status", "checks", "alerts"}) {
		t.Errorf("unavailable %v", got)
	}
}
