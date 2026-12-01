package health

import (
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The sweep removes the proposals that ended more than 90 days ago, and keeps the younger ones and every open one.
func TestSweepPrunesEndedProposalsAfterNinetyDays(t *testing.T) {
	e := newEnv(t)
	now := e.clock.Now()
	day := 24 * time.Hour
	add := func(subject string, age time.Duration, end string) string {
		at := now.Add(-age)
		p, _, err := e.st.InsertProposal(e.ctx, store.NewProposal{Kind: "port_move", NodeID: "de1", Subject: subject, Reason: "silent_port",
			Status: store.ProposalAwaiting, Change: store.ProposalChange{Field: "port", From: "8443", To: "2087"}}, at)
		if err != nil {
			t.Fatal(err)
		}
		switch end {
		case "":
		case "stale":
			if _, err := e.st.StaleProposal(e.ctx, p.ID, "resolved", nil, at); err != nil {
				t.Fatal(err)
			}
		}
		return p.ID
	}
	oldEnded := add("inb_1", 91*day, "stale")
	youngEnded := add("inb_2", 89*day, "stale")
	oldOpen := add("inb_3", 120*day, "")

	e.s.sweep(e.ctx)

	if _, err := e.st.GetProposal(e.ctx, oldEnded); err == nil {
		t.Error("a proposal that ended 91 days ago is still there")
	}
	for name, id := range map[string]string{"one that ended 89 days ago": youngEnded, "an open one": oldOpen} {
		if _, err := e.st.GetProposal(e.ctx, id); err != nil {
			t.Errorf("%s was pruned: %v", name, err)
		}
	}
}
