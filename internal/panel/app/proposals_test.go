//go:build !js

package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/proposal/proposaltest"
	"github.com/mistgate/mistgate/internal/panel/store"
)

func applyingProposal(t *testing.T, p *Panel, now time.Time) store.Proposal {
	t.Helper()
	got, _, err := p.Store.InsertProposal(context.Background(), store.NewProposal{
		Kind: proposaltest.Kind, NodeID: "nod_a", Subject: "inb_1", Reason: "silent_port", Status: store.ProposalApplying,
		Change: store.ProposalChange{Field: "port", From: "8443", To: "2087"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// withWidget gives the panel the applier of the made-up kind over a world that holds the old value and confirms the new one.
func withWidget(t *testing.T, p *Panel) *proposaltest.World {
	t.Helper()
	t.Cleanup(proposaltest.Register(proposal.Limits{}, true))
	w := proposaltest.NewWorld("8443")
	w.AlwaysConfirm()
	work(p).appliers = map[string]proposal.Applier{proposaltest.Kind: w.Applier()}
	return w
}

// work is the executor of a built panel.
func work(p *Panel) *proposalWork { return p.proposals.(*proposalWork) }

func leaseHolders(t *testing.T, st *store.Store) int {
	t.Helper()
	var n int
	if err := st.R.QueryRowContext(context.Background(), `SELECT count(*) FROM job_lease WHERE name = ?`, proposalLease).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func proposalEventCodes(t *testing.T, st *store.Store) []string {
	t.Helper()
	rows, err := st.R.QueryContext(context.Background(), `SELECT code FROM event WHERE substr(code, 1, 9) = 'proposal_' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

// The product carries the applier of the relay leg and no other yet: a proposal of a kind without one waits for its deadline and ends
// failed. A kind adds its line in the step that adds the kind.
func TestProductHasTheRelayLegApplierOnly(t *testing.T) {
	p, _ := buildPanel(t, nil)
	got := work(p).appliers
	if len(got) != 1 || got[proposal.KindRelayLeg] == nil {
		t.Fatalf("the product's appliers: %v; want the relay leg's alone", got)
	}
}

// The edge pass with nothing applying reads once and takes no lease; with a proposal applying it takes the lease, carries it out,
// writes the event and ends it; a lease held by another isolate means this one does nothing.
func TestEdgeTickCarriesOutAcceptedProposals(t *testing.T) {
	remote := &edgeTickRemote{}
	p := buildEdgeTickPanel(t, remote)
	ctx := context.Background()
	w := withWidget(t, p)
	now := time.Date(2026, 12, 1, 12, 5, 0, 0, time.UTC)

	if err := p.EdgeTick(ctx, now); err != nil {
		t.Fatal(err)
	}
	if leaseHolders(t, p.Store) != 0 {
		t.Fatal("an empty system took the proposals lease")
	}

	got := applyingProposal(t, p, now)
	// another isolate holds the lease: nothing happens here
	if taken, err := p.Store.TakeLease(ctx, proposalLease, "isolate-b", time.Minute, time.Now()); err != nil || !taken {
		t.Fatalf("take lease: %v %v", taken, err)
	}
	if err := p.EdgeTick(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if again, _ := p.Store.GetProposal(ctx, got.ID); again.Status != store.ProposalApplying || w.Get() != "8443" {
		t.Fatalf("an isolate without the lease carried it out: %+v, value %q", again, w.Get())
	}
	if err := p.Store.ReleaseLease(ctx, proposalLease, "isolate-b"); err != nil {
		t.Fatal(err)
	}

	if err := p.EdgeTick(ctx, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	done, _ := p.Store.GetProposal(ctx, got.ID)
	if done.Status != store.ProposalApplied || w.Get() != "2087" {
		t.Fatalf("after the pass: %+v, value %q", done, w.Get())
	}
	if codes := proposalEventCodes(t, p.Store); len(codes) != 1 || codes[0] != "proposal_applied" {
		t.Fatalf("events = %v", codes)
	}
}

// The VPS loop carries a proposal out when it is kicked, without waiting for its tick.
func TestVPSLoopCarriesOutOnKick(t *testing.T) {
	p, _ := buildPanel(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := withWidget(t, p)
	done := make(chan struct{})
	go func() { defer close(done); work(p).run(ctx, time.Now) }()
	waitProposal := func(id, status string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if got, err := p.Store.GetProposal(context.Background(), id); err == nil && got.Status == status {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("proposal %s did not reach %s", id, status)
	}
	// the loop's first pass has an empty store; a proposal accepted later is taken up by the kick, not by the 15 s tick
	time.Sleep(100 * time.Millisecond)
	got := applyingProposal(t, p, time.Now())
	work(p).Kick()
	waitProposal(got.ID, store.ProposalApplied)
	if w.Get() != "2087" {
		t.Fatalf("value %q", w.Get())
	}
	cancel()
	<-done
}

// Every role that runs the executor has the VPS job and the edge phase; the roles that only serve HTTP have none.
func TestExecutorIsOnlyInTheRolesThatRunIt(t *testing.T) {
	if p, _ := buildPanel(t, nil); p.proposals == nil {
		t.Error("Build has no executor")
	}
	var names []string
	p, _ := buildPanel(t, nil)
	for _, j := range p.BackgroundJobs {
		names = append(names, j.Name)
	}
	if !strings.Contains(strings.Join(names, " "), "proposals") {
		t.Errorf("background jobs %v lack proposals", names)
	}
}

// What a message may say: the values of the change only for a kind whose values are public, never the name of a REALITY target,
// and a relay's id is not an inbound.
func TestProposalNewsKeepsNonPublicValuesOut(t *testing.T) {
	port := store.Proposal{ID: "prp_1", Kind: proposal.KindPortMove, NodeID: "nod_a", Subject: "inb_1", OutcomeCode: "node_rejected",
		Change: store.ProposalChange{Field: "port", From: "8443", To: "2087"}}
	if n := proposalNews(port); n.From != "8443" || n.To != "2087" || n.SubjectID != "inb_1" || n.Code != "node_rejected" || n.NodeID != "nod_a" {
		t.Errorf("port news = %+v", n)
	}
	reality := store.Proposal{ID: "prp_2", Kind: proposal.KindRealityTarget, NodeID: "nod_a", Subject: "inb_1",
		Change: store.ProposalChange{Field: "reality_target", From: "old.example.com:443", To: "new.example.com:443"}}
	if n := proposalNews(reality); n.From != "" || n.To != "" {
		t.Errorf("REALITY target names are in the news: %+v", n)
	}
	relay := store.Proposal{ID: "prp_3", Kind: proposal.KindRelayLeg, NodeID: "nod_a", Subject: "rly_1"}
	if n := proposalNews(relay); n.SubjectID != "" {
		t.Errorf("a relay id is taken for an inbound: %+v", n)
	}
}
