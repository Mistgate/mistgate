//go:build !js

package mcp

// The owner's own rules of the blocking on the node resolver (DnsService): read them, and add and remove names. The change
// takes names to add and to remove, not the whole lists, so that "never block example.com" is one step.

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/adblock"
	"github.com/mistgate/mistgate/internal/panel/dns"
)

func resolverRulesTools() []toolDef {
	return slices.Concat(
		[]toolDef{
			readTool("resolver_rules_get", ProfileReadonly, procs(adminv1connect.DnsServiceGetResolverRulesProcedure),
				"The owner's own rules of the blocking on the node resolver, for the whole fleet: block (sites blocked besides the ad block lists) and allow (sites never blocked, stronger than every list and than block). A rule covers the name and everything under it. unicode_names reads the xn-- names of the page in their own script; pass a rule back by its name in block or allow. Up to 100 names of each list from offset (next_offset); block_total and allow_total count them all. supported false: this panel has no blocking.",
				func(c *call, in resolverRulesGetArgs) (any, error) {
					if in.Offset < 0 {
						return nil, errors.New("offset must not be negative")
					}
					r, err := c.resolverRules()
					if err != nil {
						return nil, err
					}
					v := &resolverRulesV{Supported: r.GetSupported(), BlockTotal: len(r.GetRules().GetBlock()), AllowTotal: len(r.GetRules().GetAllow()), all: r.GetRules()}
					v.page(in.Offset, maxListLimit)
					return v, nil
				}),
		},
		change(resolverRulesSet),
	)
}

type resolverRulesGetArgs struct {
	Offset int `json:"offset,omitempty" jsonschema:"names of each list to skip (next_offset of the previous page)"`
}

type resolverRulesV struct {
	Block        []string          `json:"block"`
	Allow        []string          `json:"allow"`
	UnicodeNames map[string]string `json:"unicode_names,omitempty"` // the xn-- names of this page as a person reads them
	BlockTotal   int               `json:"block_total"`
	AllowTotal   int               `json:"allow_total"`
	NextOffset   int               `json:"next_offset,omitempty"`
	Supported    bool              `json:"supported"`

	all          *adminv1.ResolverRules
	offset, size int
}

func (v *resolverRulesV) page(offset, size int) {
	// Cut to the longer list before anything is added to it: an offset near the largest int would overflow.
	total := max(v.BlockTotal, v.AllowTotal)
	offset = min(offset, total)
	v.offset, v.size = offset, size
	part := func(names []string) []string {
		from := min(offset, len(names))
		out := []string{}
		for _, n := range names[from : from+min(size, len(names)-from)] {
			out = append(out, clean(n, 253))
		}
		return out
	}
	v.Block, v.Allow, v.NextOffset = part(v.all.GetBlock()), part(v.all.GetAllow()), 0
	v.UnicodeNames = map[string]string{}
	for _, n := range slices.Concat(v.Block, v.Allow) {
		if u := dns.UnicodeName(n); u != "" {
			v.UnicodeNames[n] = clean(u, 253)
		}
	}
	if size < total-offset {
		v.NextOffset = offset + size
	}
}

func (v *resolverRulesV) shrink() bool {
	if v.size <= 1 {
		return false
	}
	v.page(v.offset, v.size/2)
	return true
}

func (c *call) resolverRules() (*adminv1.GetResolverRulesResponse, error) {
	r, err := c.cl.DNS.GetResolverRules(c.ctx, connect.NewRequest(&adminv1.GetResolverRulesRequest{}))
	if err != nil {
		return nil, apiError(err)
	}
	return r.Msg, nil
}

type resolverRulesArgs struct {
	ReasonField
	AllowAdd    []string `json:"allow_add,omitempty" jsonschema:"sites never to block, each with everything under it: this is how to unblock a site. A domain or the address of a page"`
	AllowRemove []string `json:"allow_remove,omitempty" jsonschema:"rules to take off the never-block list, as resolver_rules_get names them: the lists apply to them again"`
	BlockAdd    []string `json:"block_add,omitempty" jsonschema:"sites to block besides the lists, each with everything under it"`
	BlockRemove []string `json:"block_remove,omitempty" jsonschema:"rules to take off the block list, as resolver_rules_get names them"`
}

// listChange is one list after names were taken off it and put on it, and what of that changes it.
func listChange(list, add, remove []string) (next, added, removed []string) {
	for _, n := range list {
		if slices.Contains(remove, n) && !slices.Contains(add, n) {
			removed = append(removed, n)
		} else {
			next = append(next, n)
		}
	}
	for _, n := range add {
		if !slices.Contains(next, n) {
			next, added = append(next, n), append(added, n)
		}
	}
	return next, added, removed
}

// ruleNames are the names of one argument as the panel stores them.
func ruleNames(arg string, in []string) ([]string, error) {
	var out []string
	for _, v := range in {
		name, ok := adblock.CleanName(v)
		if !ok {
			return nil, fmt.Errorf("%s: %q is not a site name (write one like example.com; one label, a whole zone such as co.uk and an IP address are refused)", arg, clean(v, 100))
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out, nil
}

var resolverRulesSet = changeSpec[resolverRulesArgs]{
	name: "resolver_rules_set", min: ProfileAdmin, danger: true,
	procs: procs(adminv1connect.DnsServiceGetResolverRulesProcedure, adminv1connect.DnsServiceSetResolverRulesProcedure),
	desc:  "Add sites to and remove sites from the owner's own rules of the blocking on the node resolver, for the whole fleet. To unblock a site give it in allow_add. allow is stronger than every ad block list and than block. Waits for owner approval.",
	plan: func(c *call, a resolverRulesArgs) (*planned, error) {
		for _, f := range []struct {
			arg   string
			names *[]string
		}{{"allow_add", &a.AllowAdd}, {"allow_remove", &a.AllowRemove}, {"block_add", &a.BlockAdd}, {"block_remove", &a.BlockRemove}} {
			names, err := ruleNames(f.arg, *f.names)
			if err != nil {
				return nil, err
			}
			*f.names = names
		}
		r, err := c.resolverRules()
		if err != nil {
			return nil, err
		}
		if !r.GetSupported() {
			return nil, errors.New("this panel has no blocking on the node resolver")
		}
		block, allow := r.GetRules().GetBlock(), r.GetRules().GetAllow()
		// A rule that is not there cannot be removed: most often the list holds a parent of the name instead.
		for _, f := range []struct {
			arg           string
			remove, names []string
		}{{"allow_remove", a.AllowRemove, allow}, {"block_remove", a.BlockRemove, block}} {
			for _, n := range f.remove {
				if !slices.Contains(f.names, n) {
					return nil, fmt.Errorf("%s: %s is not on that list; read it with resolver_rules_get", f.arg, n)
				}
			}
		}
		nextBlock, blockAdded, blockRemoved := listChange(block, a.BlockAdd, a.BlockRemove)
		nextAllow, allowAdded, allowRemoved := listChange(allow, a.AllowAdd, a.AllowRemove)
		if len(blockAdded)+len(blockRemoved)+len(allowAdded)+len(allowRemoved) == 0 {
			return nil, errors.New("nothing to change: the rules already say this")
		}
		if max(len(nextBlock), len(nextAllow)) > dns.MaxResolverNames {
			return nil, fmt.Errorf("one list takes at most %d sites", dns.MaxResolverNames)
		}
		// What is stored and applied is what the card shows: the names that change something.
		a.BlockAdd, a.BlockRemove, a.AllowAdd, a.AllowRemove = blockAdded, blockRemoved, allowAdded, allowRemoved
		line := func(added, removed []string) string {
			var parts []string
			// The owner reads a name in its own script, with what the node compares next to it.
			name := func(n string) string {
				if u := dns.UnicodeName(n); u != "" {
					return u + " (" + n + ")"
				}
				return n
			}
			for _, n := range added {
				parts = append(parts, "+ "+name(n))
			}
			for _, n := range removed {
				parts = append(parts, "- "+name(n))
			}
			return strings.Join(parts, ", ")
		}
		var facts []Fact
		if v := line(blockAdded, blockRemoved); v != "" {
			f, err := approvalTextFacts("block_rules", v)
			if err != nil {
				return nil, err
			}
			facts = append(facts, f...)
		}
		if v := line(allowAdded, allowRemoved); v != "" {
			f, err := approvalTextFacts("allow_rules", v)
			if err != nil {
				return nil, err
			}
			facts = append(facts, f...)
		}
		if err := approvalFactsSize(facts, 16<<10, "resolver rules"); err != nil {
			return nil, err
		}
		summary := fmt.Sprintf("Change the owner's own rules of the blocking on the node resolver, for the whole fleet: %d added to and %d removed from the block list, %d added to and %d removed from the never-block list. The owner must approve this change.",
			len(blockAdded), len(blockRemoved), len(allowAdded), len(allowRemoved))
		return &planned{Summary: summary, Facts: facts, Danger: []string{dangerFleet}, Params: a}, nil
	},
	// The names are added to and removed from the rules as they are now: what was changed meanwhile stays.
	apply: func(c *call, a resolverRulesArgs, _ Plan) (done, error) {
		r, err := c.resolverRules()
		if err != nil {
			return done{}, err
		}
		block, _, _ := listChange(r.GetRules().GetBlock(), a.BlockAdd, a.BlockRemove)
		allow, _, _ := listChange(r.GetRules().GetAllow(), a.AllowAdd, a.AllowRemove)
		if _, err := c.cl.DNS.SetResolverRules(c.ctx, connect.NewRequest(&adminv1.SetResolverRulesRequest{Rules: &adminv1.ResolverRules{Block: block, Allow: allow}, Version: r.GetVersion()})); err != nil {
			return done{}, apiError(err)
		}
		return doneWith("resolver_rules_saved", "Resolver rules saved."), nil
	},
}
