package proposaltest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// Setup is what a kind gives the contract: a fresh world for each case.
type Setup func(t *testing.T) Case

// Case is one world of a kind, with its proposal applying (from the value the world holds, to the value to move to). Every
// field but Settle and Reject is required.
type Case struct {
	// Proposal is the applying proposal; Change.From is what the world holds now, Change.To what the applier brings about.
	Proposal store.Proposal
	// Applier is the applier under test. Restart builds a new one over the same world, with nothing in memory: the panel after
	// a restart. Nil means the applier keeps nothing and may be used again.
	Applier func() proposal.Applier
	Restart func() proposal.Applier
	// Get reads the value of the world; Set changes it as the owner would by hand (neither From nor To).
	Get func() string
	Set func(v string)
	// Settle lets the world move on between two calls (the node reports that it works with the value). Nil: nothing to wait for.
	Settle func()
	// Reject makes the node refuse the new value; with it the contract also checks that the old value is put back and the
	// result is failed. Nil: the kind has no such step.
	Reject func()
}

const contractPasses = 8

// ApplierContract runs the contract of proposal.Applier against a kind: the applier is called on every pass while its proposal
// applies, so a repeat, a restart and a change by the owner must all be harmless:
//
//   - called again and again it reaches one result and keeps it, and writes nothing after the value is To;
//   - after a restart (a new applier, nothing in memory) it carries on from where the world is;
//   - when the world already holds To, it writes nothing and answers applied;
//   - when the owner changed the value to something else, it writes nothing and answers stale (changed_meanwhile), before the
//     first write and after To was written alike;
//   - when the node refuses (Reject), the old value is back and the answer is failed.
func ApplierContract(t *testing.T, setup Setup) {
	t.Helper()
	for name, check := range map[string]func(Case) []string{
		"repeated calls reach one result":       repeated,
		"a restart carries on":                  restarted,
		"the value is already To":               alreadyTo,
		"the owner changed it before the write": changedBefore,
		"the owner changed it after the write":  changedAfter,
		"the node refuses":                      refused,
	} {
		t.Run(name, func(t *testing.T) {
			for _, v := range check(setup(t)) {
				t.Error(v)
			}
		})
	}
}

// Violations is the contract as data: the lines it complains about for the case, for the tests of the contract itself.
func Violations(c Case) []string {
	var out []string
	for _, check := range []func(Case) []string{repeated, restarted, alreadyTo, changedBefore, changedAfter, refused} {
		out = append(out, check(c)...)
	}
	return out
}

var contractNow = time.Unix(1_800_000_000, 0).UTC()

// pass is one call of the applier, at the time of the pass.
func pass(c Case, apply proposal.Applier, i int) proposal.Result {
	return apply(context.Background(), c.Proposal, contractNow.Add(time.Duration(i)*time.Minute))
}

// settle calls the applier until it ends the proposal (settling the world between calls) and returns the result and the
// number of calls; Status "" if it never ended.
func settle(c Case, apply proposal.Applier, from int) (proposal.Result, int) {
	for i := from; i < from+contractPasses; i++ {
		if r := pass(c, apply, i); r.Status != "" {
			return r, i + 1
		}
		if c.Settle != nil {
			c.Settle()
		}
	}
	return proposal.Result{}, from + contractPasses
}

func repeated(c Case) []string {
	var out []string
	apply := c.Applier()
	r, next := settle(c, apply, 0)
	if r.Status != store.ProposalApplied {
		return append(out, fmt.Sprintf("the applier ended with %+v within %d passes, want applied", r, contractPasses))
	}
	if got := c.Get(); got != c.Proposal.Change.To {
		out = append(out, fmt.Sprintf("applied, but the world holds %q, want %q", got, c.Proposal.Change.To))
	}
	for i := 0; i < 3; i++ {
		before := c.Get()
		again := pass(c, apply, next+i)
		if again.Status != r.Status || again.Code != r.Code {
			out = append(out, fmt.Sprintf("call %d after the end answered %+v, the first end was %+v", i+1, again, r))
		}
		if after := c.Get(); after != before {
			out = append(out, fmt.Sprintf("call %d after the end changed the world from %q to %q", i+1, before, after))
		}
	}
	return out
}

func restarted(c Case) []string {
	apply := c.Applier()
	pass(c, apply, 0)
	if c.Restart != nil {
		apply = c.Restart()
	}
	r, _ := settle(c, apply, 1)
	if r.Status != store.ProposalApplied {
		return []string{fmt.Sprintf("after a restart the applier ended with %+v, want applied", r)}
	}
	if got := c.Get(); got != c.Proposal.Change.To {
		return []string{fmt.Sprintf("after a restart the world holds %q, want %q", got, c.Proposal.Change.To)}
	}
	return nil
}

func alreadyTo(c Case) []string {
	c.Set(c.Proposal.Change.To) // a crash right after the write: the value is To, the row still applying
	apply := c.Applier()
	r, _ := settle(c, apply, 0)
	var out []string
	if r.Status != store.ProposalApplied {
		out = append(out, fmt.Sprintf("with the value already To the applier ended with %+v, want applied", r))
	}
	if got := c.Get(); got != c.Proposal.Change.To {
		out = append(out, fmt.Sprintf("with the value already To the world holds %q afterwards", got))
	}
	return out
}

func changedBefore(c Case) []string {
	const other = "changed by the owner"
	c.Set(other)
	r := pass(c, c.Applier(), 0)
	var out []string
	if r.Status != store.ProposalStale || r.Code != "changed_meanwhile" {
		out = append(out, fmt.Sprintf("the value is neither From nor To, the applier answered %+v, want stale changed_meanwhile", r))
	}
	if got := c.Get(); got != other {
		out = append(out, fmt.Sprintf("the applier overwrote the owner's value: the world holds %q", got))
	}
	return out
}

func changedAfter(c Case) []string {
	const other = "changed by the owner"
	apply := c.Applier()
	pass(c, apply, 0) // To is written
	c.Set(other)
	r := pass(c, apply, 1)
	var out []string
	if r.Status != store.ProposalStale || r.Code != "changed_meanwhile" {
		out = append(out, fmt.Sprintf("the owner changed the value after the write, the applier answered %+v, want stale changed_meanwhile", r))
	}
	if got := c.Get(); got != other {
		out = append(out, fmt.Sprintf("the applier overwrote the owner's value: the world holds %q", got))
	}
	return out
}

func refused(c Case) []string {
	if c.Reject == nil {
		return nil
	}
	apply := c.Applier()
	pass(c, apply, 0) // To is written
	c.Reject()
	r, _ := settle(c, apply, 1)
	var out []string
	if r.Status != store.ProposalFailed || r.Code != "node_rejected" {
		out = append(out, fmt.Sprintf("the node refused, the applier answered %+v, want failed node_rejected", r))
	}
	if got := c.Get(); got != c.Proposal.Change.From {
		out = append(out, fmt.Sprintf("the node refused, the world holds %q, want the old value %q back", got, c.Proposal.Change.From))
	}
	return out
}
