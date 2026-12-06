package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// The proposal store tests run on both drivers: proposal_sqlite_test.go hands them SQLite, d1_proposal_test.go the fake D1.

var propNow = time.Unix(1_800_000_000, 0).UTC()

func propNew(subject, to string) NewProposal {
	return NewProposal{
		Kind: "port_move", NodeID: "nod_a", Subject: subject, Reason: "silent_port", Status: ProposalAwaiting,
		Change: ProposalChange{Field: "port", From: "8443", To: to, Args: map[string]string{"old_port_hours": "72"}},
		Facts:  []Fact{{Key: "devices", Code: "people_on_refresh", Params: map[string]string{"devices": "3", "hours": "6"}}},
		Why:    []Evidence{{Source: "probe", Verdict: "nothing_arrives", By: "de1", At: propNow.Unix(), Count: 4}},
	}
}

func propAdmin(t *testing.T, s *Store, id, name string) {
	t.Helper()
	if _, err := s.W.ExecContext(context.Background(), `INSERT INTO admin (id, display_name, role, user_handle, created_at) VALUES (?, ?, 'owner', ?, 1)`,
		id, name, []byte(id)); err != nil {
		t.Fatal(err)
	}
}

func propMust(t *testing.T, s *Store, np NewProposal, now time.Time) Proposal {
	t.Helper()
	p, created, err := s.InsertProposal(context.Background(), np, now)
	if err != nil || !created {
		t.Fatalf("InsertProposal = %+v, created %v, %v", p, created, err)
	}
	return p
}

func propStatus(t *testing.T, err error) string {
	t.Helper()
	var se *ProposalStateError
	if !errors.As(err, &se) || !errors.Is(err, ErrProposalState) {
		t.Fatalf("error = %v, want a *ProposalStateError", err)
	}
	return se.Status
}

func propCount(t *testing.T, s *Store, where string, args ...any) int {
	t.Helper()
	var n int
	if err := s.R.QueryRowContext(context.Background(), `SELECT count(*) FROM proposal WHERE `+where, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func runProposalStoreTests(t *testing.T, open func(*testing.T) *Store) {
	ctx := context.Background()

	t.Run("the tables are empty after the migration", func(t *testing.T) {
		s := open(t)
		modes, err := s.ListAutomationModes(ctx, "")
		if err != nil || len(modes) != 0 {
			t.Fatalf("automation modes = %v, %v: the migration wrote a row", modes, err)
		}
		if n := propCount(t, s, `1 = 1`); n != 0 {
			t.Fatalf("%d proposals after the migration", n)
		}
	})

	t.Run("insert, read back and list", func(t *testing.T) {
		s := open(t)
		propAdmin(t, s, "adm_a", "Anna")
		p := propMust(t, s, propNew("inb_1", "2087"), propNow)
		if p.Status != ProposalAwaiting || p.Kind != "port_move" || p.NodeID != "nod_a" || p.Subject != "inb_1" || p.Reason != "silent_port" ||
			p.Change.To != "2087" || p.Change.Args["old_port_hours"] != "72" || len(p.Facts) != 1 || p.Facts[0].Params["devices"] != "3" ||
			len(p.Why) != 1 || p.Why[0].Count != 4 || !p.CreatedAt.Equal(propNow) || p.DecidedBy != "" || !p.DecidedAt.IsZero() ||
			!p.RetryAfter.IsZero() || !p.AppliedAt.IsZero() || p.OutcomeCode != "" || len(p.OutcomeParams) != 0 || p.Reverts != "" || len(p.ID) < 8 {
			t.Fatalf("inserted = %+v", p)
		}
		got, err := s.GetProposal(ctx, p.ID)
		if err != nil || got.ID != p.ID || got.Change.To != p.Change.To {
			t.Fatalf("GetProposal = %+v, %v", got, err)
		}
		if _, err := s.GetProposal(ctx, "prp_nope"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown id: %v", err)
		}
		other := propNew("inb_2", "2088")
		other.NodeID = "nod_b"
		propMust(t, s, other, propNow.Add(time.Second))
		all, err := s.ListProposals(ctx, ProposalFilter{})
		if err != nil || len(all) != 2 || all[0].Subject != "inb_2" {
			t.Fatalf("list = %+v, %v (newest first)", all, err)
		}
		if l, _ := s.ListProposals(ctx, ProposalFilter{NodeID: "nod_a"}); len(l) != 1 || l[0].ID != p.ID {
			t.Fatalf("by node = %+v", l)
		}
		if l, _ := s.ListProposals(ctx, ProposalFilter{Kind: "relay_leg"}); len(l) != 0 {
			t.Fatalf("by kind = %+v", l)
		}
		if l, _ := s.ListProposals(ctx, ProposalFilter{IDs: []string{p.ID, "prp_nope"}}); len(l) != 1 || l[0].ID != p.ID {
			t.Fatalf("by ids = %+v", l)
		}
		if _, err := s.AcceptProposal(ctx, p.ID, "adm_a", propNow); err != nil {
			t.Fatal(err)
		}
		if l, _ := s.ListProposals(ctx, ProposalFilter{OpenOnly: true}); len(l) != 2 {
			t.Fatalf("open only = %d, want 2 (awaiting and applying)", len(l))
		}
		if n, err := s.CountAwaitingProposals(ctx); err != nil || n != 1 {
			t.Fatalf("awaiting = %d, %v", n, err)
		}
		if l, _ := s.ListProposals(ctx, ProposalFilter{Limit: 1}); len(l) != 1 {
			t.Fatalf("limit = %d", len(l))
		}
		if l, _ := s.OpenProposals(ctx, "port_move"); len(l) != 2 {
			t.Fatalf("open of kind = %d", len(l))
		}
		if l, _ := s.ApplyingProposals(ctx); len(l) != 1 || l[0].ID != p.ID || l[0].DecidedByName != "Anna" {
			t.Fatalf("applying = %+v", l)
		}
	})

	t.Run("a second insert of the same proposal writes nothing", func(t *testing.T) {
		s := open(t)
		first := propMust(t, s, propNew("inb_1", "2087"), propNow)
		again := propNew("inb_1", "2087")
		again.Why[0].Count = 99 // the evidence is frozen at creation
		got, created, err := s.InsertProposal(ctx, again, propNow.Add(time.Hour))
		if err != nil || created || got.ID != first.ID || got.Why[0].Count != 4 || !got.CreatedAt.Equal(propNow) {
			t.Fatalf("second insert = %+v, created %v, %v", got, created, err)
		}
		if n := propCount(t, s, `kind = 'port_move'`); n != 1 {
			t.Fatalf("%d rows, want 1", n)
		}
		// the same change in mode auto is a conflict: the open one is to be accepted, not duplicated
		auto := propNew("inb_1", "2087")
		auto.Status = ProposalApplying
		got, created, err = s.InsertProposal(ctx, auto, propNow)
		if !errors.Is(err, ErrProposalOpen) || created || got.ID != first.ID {
			t.Fatalf("applying insert over the same awaiting = %+v, %v, %v", got, created, err)
		}
	})

	t.Run("parallel inserts leave one open proposal", func(t *testing.T) {
		s := open(t)
		var wg sync.WaitGroup
		created := make([]bool, 6)
		errs := make([]error, 6)
		for i := range created {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, created[i], errs[i] = s.InsertProposal(ctx, propNew("inb_1", "2087"), propNow)
			}()
		}
		wg.Wait()
		n := 0
		for i := range created {
			if errs[i] != nil {
				t.Fatalf("insert %d: %v", i, errs[i])
			}
			if created[i] {
				n++
			}
		}
		if n != 1 || propCount(t, s, `subject = 'inb_1'`) != 1 {
			t.Fatalf("%d inserts created, %d rows; want 1 and 1", n, propCount(t, s, `subject = 'inb_1'`))
		}
	})

	t.Run("another change replaces the awaiting one", func(t *testing.T) {
		s := open(t)
		old := propMust(t, s, propNew("inb_1", "2087"), propNow)
		fresh := propMust(t, s, propNew("inb_1", "2096"), propNow.Add(time.Minute))
		if fresh.ID == old.ID || fresh.Status != ProposalAwaiting || fresh.Change.To != "2096" {
			t.Fatalf("new = %+v", fresh)
		}
		got, _ := s.GetProposal(ctx, old.ID)
		if got.Status != ProposalStale || got.OutcomeCode != "replaced" || !got.AppliedAt.Equal(propNow.Add(time.Minute)) {
			t.Fatalf("old = %+v, want stale / replaced", got)
		}
		if open, _ := s.OpenProposals(ctx, "port_move"); len(open) != 1 || open[0].ID != fresh.ID {
			t.Fatalf("open = %+v", open)
		}
		// an applying one is never replaced
		if _, err := s.AcceptProposal(ctx, fresh.ID, "", propNow.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		got, created, err := s.InsertProposal(ctx, propNew("inb_1", "2111"), propNow.Add(2*time.Minute))
		if !errors.Is(err, ErrProposalOpen) || created || got.ID != fresh.ID {
			t.Fatalf("insert over an applying = %+v, %v, %v", got, created, err)
		}
	})

	t.Run("two windows accept: exactly one wins", func(t *testing.T) {
		s := open(t)
		p := propMust(t, s, propNew("inb_1", "2087"), propNow)
		const n = 8
		var wg sync.WaitGroup
		errs := make([]error, n)
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = s.AcceptProposal(ctx, p.ID, "adm_"+string(rune('a'+i)), propNow.Add(time.Duration(i)*time.Second))
			}()
		}
		wg.Wait()
		wins := 0
		for _, err := range errs {
			switch {
			case err == nil:
				wins++
			default:
				if st := propStatus(t, err); st != ProposalApplying {
					t.Errorf("the loser saw status %q, want applying", st)
				}
			}
		}
		got, _ := s.GetProposal(ctx, p.ID)
		if wins != 1 || got.Status != ProposalApplying || got.DecidedBy == "" || got.DecidedAt.IsZero() {
			t.Fatalf("%d winners, row %+v", wins, got)
		}
		if _, err := s.AcceptProposal(ctx, "prp_nope", "adm_a", propNow); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown id: %v", err)
		}
	})

	t.Run("accept against stale: exactly one wins", func(t *testing.T) {
		s := open(t)
		for i := range 12 {
			p := propMust(t, s, propNew("inb_"+string(rune('a'+i)), "2087"), propNow)
			var wg sync.WaitGroup
			var accErr, staleErr error
			wg.Add(2)
			go func() { defer wg.Done(); _, accErr = s.AcceptProposal(ctx, p.ID, "adm_a", propNow) }()
			go func() {
				defer wg.Done()
				_, staleErr = s.StaleProposal(ctx, p.ID, "resolved", map[string]string{"since": "1"}, propNow)
			}()
			wg.Wait()
			got, _ := s.GetProposal(ctx, p.ID)
			switch {
			case accErr == nil && staleErr != nil:
				if got.Status != ProposalApplying || propStatus(t, staleErr) != ProposalApplying {
					t.Fatalf("accept won, row %+v, stale err %v", got, staleErr)
				}
			case accErr != nil && staleErr == nil:
				if got.Status != ProposalStale || got.OutcomeCode != "resolved" || propStatus(t, accErr) != ProposalStale {
					t.Fatalf("stale won, row %+v, accept err %v", got, accErr)
				}
			default:
				t.Fatalf("accept %v, stale %v: want exactly one winner", accErr, staleErr)
			}
		}
	})

	t.Run("reject sets retry_after and the proposal is not made again before", func(t *testing.T) {
		s := open(t)
		propAdmin(t, s, "adm_a", "Anna")
		p := propMust(t, s, propNew("inb_1", "2087"), propNow)
		got, err := s.RejectProposal(ctx, p.ID, "adm_a", false, propNow)
		if err != nil || got.Status != ProposalRejected || got.DecidedBy != "adm_a" || got.DecidedByName != "Anna" ||
			!got.RetryAfter.Equal(propNow.Add(24*time.Hour)) || !got.DecidedAt.Equal(propNow) {
			t.Fatalf("reject = %+v, %v", got, err)
		}
		if modes, _ := s.ListAutomationModes(ctx, ""); len(modes) != 0 {
			t.Fatalf("a plain reject wrote a mode: %+v", modes)
		}
		// a second window cannot reject or accept it any more
		if _, err := s.RejectProposal(ctx, p.ID, "adm_a", false, propNow); propStatus(t, err) != ProposalRejected {
			t.Fatalf("second reject: %v", err)
		}
		if _, err := s.AcceptProposal(ctx, p.ID, "adm_a", propNow); propStatus(t, err) != ProposalRejected {
			t.Fatalf("accept after reject: %v", err)
		}
		for _, at := range []time.Duration{time.Hour, 24*time.Hour - time.Second} {
			if _, created, err := s.InsertProposal(ctx, propNew("inb_1", "2087"), propNow.Add(at)); !errors.Is(err, ErrProposalSnoozed) || created {
				t.Fatalf("insert %v after the reject: created %v, %v; want ErrProposalSnoozed", at, created, err)
			}
		}
		again, created, err := s.InsertProposal(ctx, propNew("inb_1", "2087"), propNow.Add(24*time.Hour))
		if err != nil || !created || again.ID == p.ID {
			t.Fatalf("insert at retry_after = %+v, %v, %v", again, created, err)
		}
		// another subject is not held back
		propMust(t, s, propNew("inb_2", "2087"), propNow)
	})

	t.Run("never writes the server's mode in the same batch", func(t *testing.T) {
		s := open(t)
		propAdmin(t, s, "adm_a", "Anna")
		p := propMust(t, s, propNew("inb_1", "2087"), propNow)
		got, err := s.RejectProposal(ctx, p.ID, "adm_a", true, propNow)
		if err != nil || got.Status != ProposalRejected || !got.RetryAfter.Equal(propNow.Add(24*time.Hour)) {
			t.Fatalf("never = %+v, %v", got, err)
		}
		modes, _ := s.ListAutomationModes(ctx, "port_move")
		if len(modes) != 1 || modes[0].Scope != AutomationScopeServer || modes[0].ScopeID != "inb_1" || modes[0].Mode != AutomationOff ||
			modes[0].SetBy != "adm_a" || modes[0].SetByName != "Anna" || !modes[0].SetAt.Equal(propNow) {
			t.Fatalf("modes = %+v", modes)
		}
		// never on a proposal that is not awaiting changes nothing, and writes no mode
		q := propMust(t, s, propNew("inb_2", "2087"), propNow)
		if _, err := s.AcceptProposal(ctx, q.ID, "adm_a", propNow); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RejectProposal(ctx, q.ID, "adm_a", true, propNow); propStatus(t, err) != ProposalApplying {
			t.Fatalf("never on an applying one: %v", err)
		}
		if modes, _ := s.ListAutomationModes(ctx, ""); len(modes) != 1 {
			t.Fatalf("a refused never wrote a mode: %+v", modes)
		}
		// never on an already rejected one writes the mode only
		r := propMust(t, s, propNew("inb_3", "2087"), propNow)
		if _, err := s.RejectProposal(ctx, r.ID, "adm_a", false, propNow); err != nil {
			t.Fatal(err)
		}
		got, err = s.RejectProposal(ctx, r.ID, "adm_a", true, propNow.Add(time.Hour))
		if err != nil || got.Status != ProposalRejected || !got.RetryAfter.Equal(propNow.Add(24*time.Hour)) {
			t.Fatalf("never on a rejected one = %+v, %v", got, err)
		}
		if modes, _ := s.ListAutomationModes(ctx, ""); len(modes) != 2 || modes[1].ScopeID != "inb_3" {
			t.Fatalf("modes = %+v", modes)
		}
	})

	t.Run("finishing: only an applying proposal, once", func(t *testing.T) {
		s := open(t)
		p := propMust(t, s, propNew("inb_1", "2087"), propNow)
		if _, err := s.FinishProposal(ctx, p.ID, ProposalApplied, "", nil, propNow); propStatus(t, err) != ProposalAwaiting {
			t.Fatalf("finish of an awaiting one: %v", err)
		}
		if _, err := s.FinishProposal(ctx, p.ID, ProposalAwaiting, "", nil, propNow); err == nil {
			t.Fatal("finished as awaiting")
		}
		if _, err := s.AcceptProposal(ctx, p.ID, "", propNow); err != nil { // the panel itself
			t.Fatal(err)
		}
		if _, err := s.StaleProposal(ctx, p.ID, "mode_off", nil, propNow); propStatus(t, err) != ProposalApplying {
			t.Fatalf("stale of an applying one: %v", err)
		}
		const n = 5
		var wg sync.WaitGroup
		errs := make([]error, n)
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = s.FinishProposal(ctx, p.ID, ProposalApplied, "port_moved", map[string]string{"port": "2087"}, propNow.Add(time.Minute))
			}()
		}
		wg.Wait()
		wins := 0
		for _, err := range errs {
			if err == nil {
				wins++
			} else if propStatus(t, err) != ProposalApplied {
				t.Errorf("loser: %v", err)
			}
		}
		got, _ := s.GetProposal(ctx, p.ID)
		if wins != 1 || got.Status != ProposalApplied || got.OutcomeCode != "port_moved" || got.OutcomeParams["port"] != "2087" ||
			!got.AppliedAt.Equal(propNow.Add(time.Minute)) || got.DecidedBy != "" {
			t.Fatalf("%d winners, row %+v", wins, got)
		}
		if l, _ := s.AppliedProposalsSince(ctx, "port_move", propNow); len(l) != 1 || l[0].ID != p.ID {
			t.Fatalf("applied since = %+v", l)
		}
		if l, _ := s.AppliedProposalsSince(ctx, "port_move", propNow.Add(2*time.Minute)); len(l) != 0 {
			t.Fatalf("applied since a later time = %+v", l)
		}
		// failed and stale end an applying one too; an attempt is applied or failed, never stale
		for _, status := range []string{ProposalFailed, ProposalStale} {
			q := propMust(t, s, propNew("inb_"+status, "2087"), propNow)
			s.AcceptProposal(ctx, q.ID, "", propNow)
			got, err := s.FinishProposal(ctx, q.ID, status, "node_rejected", map[string]string{"port": "2087"}, propNow)
			if err != nil || got.Status != status {
				t.Fatalf("finish as %s = %+v, %v", status, got, err)
			}
		}
	})

	t.Run("attempts are the applied and the failed ones", func(t *testing.T) {
		s := open(t)
		var ids []string
		for i, status := range []string{ProposalApplied, ProposalFailed, ProposalStale} {
			p := propMust(t, s, propNew("inb_"+status, "2087"), propNow)
			s.AcceptProposal(ctx, p.ID, "", propNow)
			if _, err := s.FinishProposal(ctx, p.ID, status, "", nil, propNow.Add(time.Duration(i)*time.Minute)); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, p.ID)
		}
		got, err := s.AttemptedProposalsSince(ctx, "port_move", propNow)
		if err != nil || len(got) != 2 || got[0].ID != ids[0] || got[1].ID != ids[1] {
			t.Fatalf("attempts = %+v, %v; want the applied and the failed one", got, err)
		}
		if got, _ := s.AttemptedProposalsSince(ctx, "port_move", propNow.Add(time.Minute)); len(got) != 1 || got[0].ID != ids[1] {
			t.Fatalf("attempts since a later time = %+v", got)
		}
	})

	t.Run("revert: a new applying proposal with from and to swapped", func(t *testing.T) {
		s := open(t)
		propAdmin(t, s, "adm_a", "Anna")
		p := propMust(t, s, propNew("inb_1", "2087"), propNow)
		if _, err := s.RevertProposal(ctx, p.ID, "adm_a", propNow); propStatus(t, err) != ProposalAwaiting {
			t.Fatalf("revert of an awaiting one: %v", err)
		}
		s.AcceptProposal(ctx, p.ID, "adm_a", propNow)
		if _, err := s.RevertProposal(ctx, p.ID, "adm_a", propNow); propStatus(t, err) != ProposalApplying {
			t.Fatalf("revert of an applying one: %v", err)
		}
		if _, err := s.FinishProposal(ctx, p.ID, ProposalApplied, "port_moved", nil, propNow); err != nil {
			t.Fatal(err)
		}
		// something else is open for the subject: a conflict, nothing is written
		other := propMust(t, s, propNew("inb_1", "2200"), propNow)
		got, err := s.RevertProposal(ctx, p.ID, "adm_a", propNow)
		if !errors.Is(err, ErrProposalOpen) || got.ID != other.ID {
			t.Fatalf("revert with an open one = %+v, %v; want ErrProposalOpen", got, err)
		}
		if n := propCount(t, s, `reverts <> ''`); n != 0 {
			t.Fatalf("a refused revert wrote %d rows", n)
		}
		s.StaleProposal(ctx, other.ID, "resolved", nil, propNow)
		rev, err := s.RevertProposal(ctx, p.ID, "adm_a", propNow.Add(time.Hour))
		if err != nil || rev.Status != ProposalApplying || rev.Reverts != p.ID || rev.Change.From != "2087" || rev.Change.To != "8443" ||
			rev.Change.Field != "port" || rev.DecidedBy != "adm_a" || !rev.DecidedAt.Equal(propNow.Add(time.Hour)) || rev.Subject != "inb_1" {
			t.Fatalf("revert = %+v, %v", rev, err)
		}
		// the same one cannot be undone twice, whether the first revert is applying or applied
		if _, err := s.RevertProposal(ctx, p.ID, "adm_a", propNow); propStatus(t, err) != "reverted" {
			t.Fatalf("second revert while applying: %v", err)
		}
		if got, err := s.RevertedProposals(ctx, []string{p.ID, rev.ID, "prp_none"}); err != nil || len(got) != 1 || !got[p.ID] {
			t.Fatalf("reverted = %v, %v; want only the original", got, err)
		}
		s.FinishProposal(ctx, rev.ID, ProposalApplied, "port_moved", nil, propNow)
		if _, err := s.RevertProposal(ctx, p.ID, "adm_a", propNow); propStatus(t, err) != "reverted" {
			t.Fatalf("second revert once applied: %v", err)
		}
		// a failed revert leaves the original revertible again
		q := propMust(t, s, propNew("inb_2", "2087"), propNow)
		s.AcceptProposal(ctx, q.ID, "", propNow)
		s.FinishProposal(ctx, q.ID, ProposalApplied, "port_moved", nil, propNow)
		r1, err := s.RevertProposal(ctx, q.ID, "adm_a", propNow)
		if err != nil {
			t.Fatal(err)
		}
		s.FinishProposal(ctx, r1.ID, ProposalFailed, "node_rejected", nil, propNow)
		if _, err := s.RevertProposal(ctx, q.ID, "adm_a", propNow); err != nil {
			t.Fatalf("revert after a failed revert: %v", err)
		}
		if _, err := s.RevertProposal(ctx, "prp_nope", "adm_a", propNow); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown id: %v", err)
		}
	})

	t.Run("a value that parses as an address is refused", func(t *testing.T) {
		s := open(t)
		for name, mutate := range map[string]func(*NewProposal){
			"change.from":      func(np *NewProposal) { np.Change.From = "192.0.2.10" },
			"change.to v6":     func(np *NewProposal) { np.Change.To = "2001:db8::1" },
			"change.args":      func(np *NewProposal) { np.Change.Args["via"] = "192.0.2.0/24" },
			"change.field":     func(np *NewProposal) { np.Change.Field = "198.51.100.7" },
			"facts value":      func(np *NewProposal) { np.Facts[0].Value = "203.0.113.5" },
			"facts params":     func(np *NewProposal) { np.Facts[0].Params["host"] = "2001:db8::/32" },
			"why.by":           func(np *NewProposal) { np.Why[0].By = "192.0.2.1" },
			"why.params":       func(np *NewProposal) { np.Why[0].Params = map[string]string{"peer": "[2001:db8::2]"} },
			"address and port": func(np *NewProposal) { np.Why[0].By = "192.0.2.1:443" },
		} {
			np := propNew("inb_1", "2087")
			mutate(&np)
			if _, created, err := s.InsertProposal(ctx, np, propNow); !errors.Is(err, ErrProposalAddress) || created {
				t.Errorf("%s: created %v, %v; want ErrProposalAddress", name, created, err)
			}
		}
		if n := propCount(t, s, `1 = 1`); n != 0 {
			t.Fatalf("%d rows written by refused inserts", n)
		}
		// ports, names and codes are not addresses
		np := propNew("inb_1", "2087")
		np.Why[0].By = "de1"
		np.Facts[0].Params["until"] = "1800259200"
		propMust(t, s, np, propNow)
		// the outcome of the executor is held to the same rule
		p, _ := s.ListProposals(ctx, ProposalFilter{})
		s.AcceptProposal(ctx, p[0].ID, "", propNow)
		if _, err := s.FinishProposal(ctx, p[0].ID, ProposalFailed, "node_rejected", map[string]string{"why": "192.0.2.9"}, propNow); !errors.Is(err, ErrProposalAddress) {
			t.Fatalf("outcome with an address: %v", err)
		}
		if got, _ := s.GetProposal(ctx, p[0].ID); got.Status != ProposalApplying {
			t.Fatalf("the refused finish changed the row: %+v", got)
		}
	})

	t.Run("a proposal needs its parts", func(t *testing.T) {
		s := open(t)
		for name, mutate := range map[string]func(*NewProposal){
			"no kind":    func(np *NewProposal) { np.Kind = "" },
			"no node":    func(np *NewProposal) { np.NodeID = "" },
			"no subject": func(np *NewProposal) { np.Subject = "" },
			"no reason":  func(np *NewProposal) { np.Reason = "" },
			"no field":   func(np *NewProposal) { np.Change.Field = "" },
			"bad status": func(np *NewProposal) { np.Status = ProposalApplied },
		} {
			np := propNew("inb_1", "2087")
			mutate(&np)
			if _, _, err := s.InsertProposal(ctx, np, propNow); err == nil {
				t.Errorf("%s: accepted", name)
			}
		}
	})

	t.Run("an auto proposal starts applying and is the panel's", func(t *testing.T) {
		s := open(t)
		np := propNew("inb_1", "2087")
		np.Status = ProposalApplying
		p := propMust(t, s, np, propNow)
		if p.Status != ProposalApplying || p.DecidedBy != "" || !p.DecidedAt.Equal(propNow) {
			t.Fatalf("auto proposal = %+v", p)
		}
		if _, created, err := s.InsertProposal(ctx, propNew("inb_1", "2200"), propNow); !errors.Is(err, ErrProposalOpen) || created {
			t.Fatalf("insert over an applying one: %v", err)
		}
	})

	t.Run("modes: set, overwrite, clear, validate", func(t *testing.T) {
		s := open(t)
		propAdmin(t, s, "adm_a", "Anna")
		set := func(kind, scope, id, mode string, at time.Time) error {
			return s.SetAutomationMode(ctx, kind, scope, id, mode, "adm_a", at)
		}
		for _, e := range []error{
			set("port_move", AutomationScopePanel, "", AutomationSuggest, propNow),
			set("port_move", AutomationScopeNode, "nod_a", AutomationAuto, propNow),
			set("port_move", AutomationScopeServer, "inb_1", AutomationOff, propNow),
			set("reality_target", AutomationScopePanel, "", AutomationOff, propNow),
		} {
			if e != nil {
				t.Fatal(e)
			}
		}
		if err := set("port_move", AutomationScopeNode, "nod_a", AutomationOff, propNow.Add(time.Hour)); err != nil { // overwrite
			t.Fatal(err)
		}
		all, err := s.ListAutomationModes(ctx, "")
		if err != nil || len(all) != 4 {
			t.Fatalf("modes = %+v, %v", all, err)
		}
		pm, _ := s.ListAutomationModes(ctx, "port_move")
		if len(pm) != 3 {
			t.Fatalf("port_move modes = %+v", pm)
		}
		var node AutomationMode
		for _, m := range pm {
			if m.Scope == AutomationScopeNode {
				node = m
			}
		}
		if node.Mode != AutomationOff || node.ScopeID != "nod_a" || node.SetByName != "Anna" || !node.SetAt.Equal(propNow.Add(time.Hour)) {
			t.Fatalf("overwritten node mode = %+v", node)
		}
		if err := set("port_move", AutomationScopeNode, "nod_a", "", propNow); err != nil { // clear
			t.Fatal(err)
		}
		if err := set("port_move", AutomationScopeNode, "nod_a", "", propNow); err != nil { // clearing nothing is fine
			t.Fatal(err)
		}
		if pm, _ = s.ListAutomationModes(ctx, "port_move"); len(pm) != 2 {
			t.Fatalf("after the clear: %+v", pm)
		}
		for name, e := range map[string]error{
			"no kind":          set("", AutomationScopePanel, "", AutomationOff, propNow),
			"unknown scope":    set("port_move", "world", "x", AutomationOff, propNow),
			"panel with an id": set("port_move", AutomationScopePanel, "x", AutomationOff, propNow),
			"node without id":  set("port_move", AutomationScopeNode, "", AutomationOff, propNow),
			"unknown mode":     set("port_move", AutomationScopePanel, "", "yes", propNow),
		} {
			if e == nil {
				t.Errorf("%s: accepted", name)
			}
		}
	})

	t.Run("snoozed subjects and the prune of ended proposals", func(t *testing.T) {
		s := open(t)
		propAdmin(t, s, "adm_a", "Anna")
		a := propMust(t, s, propNew("inb_1", "2087"), propNow)
		if _, err := s.RejectProposal(ctx, a.ID, "adm_a", false, propNow); err != nil {
			t.Fatal(err)
		}
		b := propMust(t, s, propNew("inb_2", "2087"), propNow)
		if m, err := s.SnoozedProposals(ctx, "port_move", propNow.Add(time.Hour)); err != nil || len(m) != 1 || !m["inb_1"].Equal(propNow.Add(ProposalRetryAfter)) {
			t.Fatalf("snoozed = %v, %v; want inb_1 until the retry time only", m, err)
		}
		if m, _ := s.SnoozedProposals(ctx, "port_move", propNow.Add(ProposalRetryAfter)); len(m) != 0 {
			t.Fatalf("snoozed at the retry time = %v", m)
		}
		if m, _ := s.SnoozedProposals(ctx, "relay_leg", propNow); len(m) != 0 {
			t.Fatalf("snoozed of another kind = %v", m)
		}
		// the open one and the one that ended less than the cutoff ago stay; the old ended ones go
		c := propMust(t, s, propNew("inb_3", "2087"), propNow)
		s.AcceptProposal(ctx, c.ID, "", propNow)
		if _, err := s.FinishProposal(ctx, c.ID, ProposalApplied, "", nil, propNow); err != nil {
			t.Fatal(err)
		}
		cutoff := propNow.Add(48 * time.Hour)
		if n, err := s.PruneProposals(ctx, cutoff); err != nil || n != 2 {
			t.Fatalf("prune = %d, %v; want the rejected and the applied one", n, err)
		}
		if _, err := s.GetProposal(ctx, b.ID); err != nil {
			t.Fatalf("an awaiting proposal was pruned: %v", err)
		}
		if n, err := s.PruneProposals(ctx, cutoff); err != nil || n != 0 {
			t.Fatalf("second prune = %d, %v", n, err)
		}
	})
}
