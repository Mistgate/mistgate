package fleet

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// What a node says of its last update is held to the same bounds as its build and boot: what cannot be true reads "not said".
func TestLastUpdateLeavesOutImpossibleTimes(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	parse := func(at, from, to int64) store.LastUpdateRow {
		info := helloInfo(&agentv1.Hello{LastUpdate: &agentv1.LastUpdate{Outcome: agentv1.UpdateOutcome_UPDATE_OUTCOME_OK, AtUnix: at, FromBuilt: from, ToBuilt: to}}, true, now)
		var r store.LastUpdateRow
		if err := json.Unmarshal([]byte(info.LastUpdateJSON), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := parse(now.Unix(), 5, 6); r.AtUnix != now.Unix() || r.FromBuilt != 5 || r.ToBuilt != 6 {
		t.Errorf("a plain report: %+v", r)
	}
	if r := parse(9_000_000_000_000_000, -1, now.Unix()+2*86400); r.AtUnix != 0 || r.FromBuilt != 0 || r.ToBuilt != 0 {
		t.Errorf("an impossible report: %+v", r)
	}
}

func TestCommitEventWithAnImpossibleBuildIsNotRecorded(t *testing.T) {
	e := newEnv(t)
	a := e.enroll("nodea")
	now := time.Now()
	commit := func(from, to int64) (store.LastUpdateRow, bool) {
		e.f.recordCommit(e.ctx, a.nodeID, store.EventRow{Time: now, Params: map[string]string{"from_built": strconv.FormatInt(from, 10), "to_built": strconv.FormatInt(to, 10)}})
		n, err := e.st.Node(e.ctx, a.nodeID)
		if err != nil {
			t.Fatal(err)
		}
		return n.LastUpdate()
	}
	if r, ok := commit(1, 9_000_000_000_000_000); ok {
		t.Errorf("recorded %+v", r)
	}
	if r, ok := commit(9_000_000_000_000_000, 7); !ok || r.ToBuilt != 7 || r.FromBuilt != 0 {
		t.Errorf("recorded %+v %v", r, ok)
	}
}
