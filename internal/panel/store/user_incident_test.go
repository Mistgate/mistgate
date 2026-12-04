//go:build !js

package store

import (
	"context"
	"strings"
	"testing"
)

func TestUserIncidentProofOnSQLite(t *testing.T) { userIncidentProof(t, openTemp(t)) }

// The tick must not scan the audience or the alerts: the plans of its statements search by index, whatever the number of people
// (the open incidents and the fleet are small and may be scanned).
func TestUserIncidentPlans(t *testing.T) {
	st := openTemp(t)
	userIncidentProof(t, st)
	args := []any{1800000000, "incident_all_down", 1, "", 100, 1799999400, 1799999700, 1799996400, 1, 1799996400, 1799996400}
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
			// a search by the status of the person or by the protocol of the key walks the whole audience as well
			for _, bad := range []string{"SCAN a", "SCAN b", "SCAN u", "SCAN c", "SCAN d", "SCAN nd", "SCAN x", "SCAN health_alert", "SCAN user ", "SCAN device_credential", "INDEX user_status", "INDEX device_credential_protocol"} {
				if detail == bad || strings.HasPrefix(detail, bad+" ") || strings.Contains(detail, bad) && strings.HasPrefix(bad, "INDEX") {
					t.Errorf("statement %d scans: %s", i, detail)
				}
			}
		}
		rows.Close()
	}
}
