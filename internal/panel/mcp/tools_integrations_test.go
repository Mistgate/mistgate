package mcp

import (
	"context"
	"slices"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// GetIntegrationStatus is the fake panel's answer: a few rows of every kind, with the fields the real handler fills.
func (w *world) GetIntegrationStatus(_ context.Context, req *connect.Request[adminv1.GetIntegrationStatusRequest]) (*connect.Response[adminv1.GetIntegrationStatusResponse], error) {
	rows := []*adminv1.IntegrationRow{
		{Id: "telegram_admin_bot", Group: "notify", State: "broken", Reason: "revoked", Page: "/integrations", DependsOn: []string{"domains"}, Affects: []string{"backups"}, CheckedUnix: 1790800000},
		{Id: "warp", Group: "cloudflare", State: "degraded", Reason: "node_down", Count: 2, LastOkUnix: 1790700000, Page: "/nodes"},
		{Id: "approvals", Group: "ai", State: "ok"},
		{Id: "updates", Group: "updates", State: "ok", LastOkUnix: 1790700000},
		{Id: "backups", Group: "cloudflare", State: "needs_owner"},
		{Id: "metrics", Group: "ops", State: "needs_owner"},
		{Id: "reach_ownprobe", Group: "reach", State: "edition_unavailable"},
	}
	if req.Msg.GetProblemsOnly() {
		var problems []*adminv1.IntegrationRow
		for _, r := range rows {
			if r.GetState() == "broken" || r.GetState() == "degraded" || r.GetState() == "needs_action" {
				problems = append(problems, r)
			}
		}
		rows = problems
	}
	return connect.NewResponse(&adminv1.GetIntegrationStatusResponse{Rows: rows, CheckedUnix: 1790800000}), nil
}

// integrations_status: every profile has it (a read of states and codes), the rows that need attention come first with their
// reasons and the graph, the others only as counts, and problems_only leaves the counts out.
func TestIntegrationsStatusTool(t *testing.T) {
	e := newTestEnv(t)
	for _, profile := range []Profile{ProfileReadonly, ProfileOperator, ProfileAdmin} {
		_, secret := e.token(profile)
		s := e.session(secret)
		if !slices.Contains(toolNames(t, s), "integrations_status") {
			t.Fatalf("%v does not see integrations_status", profile)
		}
		out := decode[integrationsV](t, mustOK(t, s, "integrations_status", map[string]any{}))
		if out.CheckedUnix != 1790800000 || len(out.Problems) != 2 || out.Problems[0].ID != "telegram_admin_bot" || out.Problems[1].ID != "warp" {
			t.Fatalf("%v: problems: %+v", profile, out)
		}
		bot := out.Problems[0]
		if bot.State != "broken" || bot.Reason != "revoked" || bot.Page != "/integrations" || !slices.Equal(bot.DependsOn, []string{"domains"}) || !slices.Equal(bot.Affects, []string{"backups"}) {
			t.Errorf("%v: the bot row: %+v", profile, bot)
		}
		if w := out.Problems[1]; w.Count != 2 || w.LastOK != 1790700000 {
			t.Errorf("%v: the WARP row: %+v", profile, w)
		}
		if out.Others["ok"] != 2 || out.Others["needs_owner"] != 2 || out.Others["edition_unavailable"] != 1 || len(out.Others) != 3 {
			t.Errorf("%v: the counts: %+v", profile, out.Others)
		}
		only := decode[integrationsV](t, mustOK(t, s, "integrations_status", map[string]any{"problems_only": true}))
		if len(only.Problems) != 2 || len(only.Others) != 0 {
			t.Errorf("%v: problems_only: %+v", profile, only)
		}
		noCanary(t, "integrations_status", mustOK(t, s, "integrations_status", map[string]any{}))
	}
}
