//go:build !js

package store

import (
	"context"
	"strings"
	"testing"
)

func TestUserIncidentScopeProofOnSQLite(t *testing.T) { userIncidentScopeProof(t, openTemp(t)) }

func TestUserIncidentScopeFleetOnSQLite(t *testing.T) { userIncidentScopeFleetProof(t, openTemp(t)) }

func TestUserIncidentScopePageOnSQLite(t *testing.T) { userIncidentScopePageProof(t, openTemp(t)) }

func TestUserIncidentProofOnSQLite(t *testing.T) { userIncidentProof(t, openTemp(t)) }

// The tick must not scan the audience or the alerts: the plans of its statements search by index, whatever the number of people
// (the open incidents and the fleet are small and may be scanned).
func TestUserIncidentPlans(t *testing.T) {
	st := openTemp(t)
	userIncidentProof(t, st)
	args := []any{1800000000, "incident_all_down", 1, "", 100, 1799999400, 1799999700, 1799996400, 1, 1799996400, 1799996400, 1, 1}
	for _, scope := range []int{1, 2} {
		args[11] = scope
		for i, q := range userIncidentSQL {
			rows, err := st.R.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+q, args[:userIncidentArgs[i]]...)
			if err != nil {
				t.Fatal(i, err)
			}
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				// SCAN c is intended in statements 7 and 8: the small CTE of the people of the hot groups, and the chats of scope all (O(chats) while an incident is open).
				// a search by the status of the person or by the protocol of the key walks the whole audience as well
				for _, bad := range []string{"SCAN a", "SCAN b", "SCAN u", "SCAN c", "SCAN d", "SCAN nd", "SCAN x", "SCAN health_alert", "SCAN user ", "SCAN device_credential", "INDEX user_status", "INDEX device_credential_protocol"} {
					if (i == 7 || i == 8) && bad == "SCAN c" {
						continue
					}
					if detail == bad || strings.HasPrefix(detail, bad+" ") || strings.Contains(detail, bad) && strings.HasPrefix(bad, "INDEX") {
						t.Errorf("statement %d scans: %s", i, detail)
					}
				}
			}
			rows.Close()
		}
	}
}
