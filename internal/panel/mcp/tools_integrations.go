//go:build !js

package mcp

import (
	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
)

func integrationsTools() []toolDef {
	return []toolDef{
		readTool("integrations_status", ProfileReadonly, procs(adminv1connect.IntegrationStatusServiceGetIntegrationStatusProcedure),
			"State of the panel's outside links (Telegram bots, the watcher, the AI assistant, backups, the subscription host, the reachability sources and so on): "+
				"the rows that need attention first, each with a short reason code, the page that fixes it, what it depends on and what it affects; "+
				"every other row only as a count per state. Nothing is checked on the spot, it is what the panel already knows. A row the token's role may not see "+
				"is needs_owner; a feature the Cloudflare edition lacks is edition_unavailable. Set problems_only to leave the counts out.",
			func(c *call, in integrationsArgs) (any, error) {
				r, err := c.cl.Integrations.GetIntegrationStatus(c.ctx, connect.NewRequest(&adminv1.GetIntegrationStatusRequest{ProblemsOnly: in.ProblemsOnly}))
				if err != nil {
					return nil, apiError(err)
				}
				return integrationsView(r.Msg, in.ProblemsOnly), nil
			}),
	}
}

type integrationsArgs struct {
	ProblemsOnly bool `json:"problems_only,omitempty" jsonschema:"only the rows that need attention (needs_action, degraded, broken)"`
}

type integrationRowV struct {
	ID        string   `json:"id"`
	Group     string   `json:"group"`
	State     string   `json:"state"`
	Reason    string   `json:"reason,omitempty"`
	Count     uint32   `json:"count,omitempty"`
	LastOK    int64    `json:"last_ok_unix,omitempty"`
	Page      string   `json:"page,omitempty"`
	DependsOn []string `json:"depends_on,omitempty"`
	Affects   []string `json:"affects,omitempty"`
}

type integrationsV struct {
	CheckedUnix int64             `json:"checked_unix"`
	Problems    []integrationRowV `json:"problems"`
	Others      map[string]int    `json:"others,omitempty"`
}

// integrationsView puts the rows that need attention first and counts the others by state.
func integrationsView(r *adminv1.GetIntegrationStatusResponse, problemsOnly bool) *integrationsV {
	v := &integrationsV{CheckedUnix: r.GetCheckedUnix(), Problems: []integrationRowV{}}
	for _, row := range r.GetRows() {
		switch row.GetState() {
		case "needs_action", "degraded", "broken":
			v.Problems = append(v.Problems, integrationRowV{ID: row.GetId(), Group: row.GetGroup(), State: row.GetState(), Reason: row.GetReason(),
				Count: row.GetCount(), LastOK: row.GetLastOkUnix(), Page: row.GetPage(), DependsOn: row.GetDependsOn(), Affects: row.GetAffects()})
		default:
			if problemsOnly {
				continue
			}
			if v.Others == nil {
				v.Others = map[string]int{}
			}
			v.Others[row.GetState()]++
		}
	}
	return v
}
