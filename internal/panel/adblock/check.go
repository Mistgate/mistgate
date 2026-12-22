//go:build !js

package adblock

// What the built list does with one name, without building it.

import (
	"bufio"
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// found is what one stored copy says about a name and its parents.
type found struct {
	id    string
	list  *List
	lines map[rule]string // the line each of its rules was read from
}

// Check says what the list built now would do with a domain: it reads the stored copies line by line, keeps only the rules
// on the name and its parents, and puts them together as Build does. The domain is a person's business: it goes into no log
// and no error. An error a person can act on is a *connect.Error. It may be called from any goroutine.
func (s *Service) Check(ctx context.Context, domain string) (*adminv1.CheckAdblockDomainResponse, error) {
	name, ok := hostName(domain)
	if !ok || tooWide(name) {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("adblock_domain_invalid"))
	}
	if !s.checking.TryLock() {
		return nil, connect.NewError(connect.CodeAborted, errors.New("adblock_check_busy"))
	}
	defer s.checking.Unlock()
	rules, err := s.cfg.Rules(ctx)
	var own []string
	if err == nil {
		own, err = s.cfg.OwnNames(ctx)
	}
	if gone := ctx.Err(); gone != nil {
		return nil, connect.NewError(connect.CodeCanceled, gone)
	}
	if err != nil {
		return nil, err
	}
	chain := map[string]bool{}
	for p := range suffixes(name) {
		chain[p] = true
	}
	var copies []found
	for i := range sources {
		f, err := os.Open(s.path(i))
		if err != nil {
			continue // a source without a copy is not in the built list either
		}
		c, ok := scan(ctx, f, chain)
		_ = f.Close()
		if ok {
			c.id = sources[i].id
			copies = append(copies, c)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, connect.NewError(connect.CodeCanceled, err)
	}
	if len(copies) == 0 {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("adblock_list_not_ready"))
	}
	return verdict(name, copies, rules, own), nil
}

// scan reads one stored copy for the rules on the names of chain. False: the copy is not one that a list is built with, or
// ctx ended.
func scan(ctx context.Context, r io.Reader, chain map[string]bool) (found, bool) {
	c := found{list: &List{rules: map[rule]bool{}, bad: map[rule]bool{}}, lines: map[rule]string{}}
	in := bufio.NewScanner(r)
	in.Buffer(nil, maxSource+1)
	blocking := 0
	for n := 0; in.Scan(); n++ {
		if n%4096 == 0 && ctx.Err() != nil {
			return c, false
		}
		line, ok := ruleText(strings.TrimPrefix(in.Text(), bom))
		if !ok {
			continue
		}
		rl, bad, ok := parseRule(line)
		if !ok {
			continue
		}
		if !bad && !rl.allow {
			blocking++
		}
		if !chain[rl.name] {
			continue
		}
		c.list.add(rl, bad)
		if !bad {
			c.lines[rl] = line
		}
	}
	// Parse refuses a copy with fewer names. ponytail: this counts the lines, a name twice too; telling them apart would take
	// all the names into memory, and the copy passed Parse before it was stored.
	return c, in.Err() == nil && blocking >= minBlocking
}

// verdict is the answer for a name from the rules on it and on its parents.
func verdict(name string, copies []found, rules Rules, own []string) *adminv1.CheckAdblockDomainResponse {
	lists := make([]*List, len(copies))
	for i, c := range copies {
		lists[i] = c.list
	}
	listBlock, listAllow := merge(lists...)
	// blocked says what a node does with the name under the built rules, and what they block.
	blocked := func(own []string) (bool, map[string]bool) {
		block, allow := maps.Clone(listBlock), maps.Clone(listAllow)
		apply(block, allow, rules, own)
		return match(block, name) != "" && match(allow, name) == "", block
	}
	isBlocked, block := blocked(own)

	r := &adminv1.CheckAdblockDomainResponse{Domain: name}
	fromList := func(v adminv1.AdblockVerdict, deciding rule) {
		r.Verdict = v
		for _, c := range copies {
			if line, ok := c.lines[deciding]; ok {
				r.ListId, r.Rule = c.id, line
				return
			}
		}
	}
	mine, never := ownerNames(rules.Block), ownerNames(rules.Allow)
	maps.DeleteFunc(mine, func(n string, _ bool) bool { return !block[n] }) // lifted for an own name
	isOwn := slices.ContainsFunc(own, func(o string) bool {
		o, ok := normalize(strings.TrimSuffix(o, "."))
		return ok && o == name
	})
	switch {
	case isOwn:
		r.Verdict = adminv1.AdblockVerdict_ADBLOCK_VERDICT_PROTECTED
	case match(never, name) != "":
		r.Verdict, r.Rule = adminv1.AdblockVerdict_ADBLOCK_VERDICT_ALLOWED_BY_OWN_RULE, match(never, name)
	case isBlocked && match(mine, name) != "":
		r.Verdict, r.Rule = adminv1.AdblockVerdict_ADBLOCK_VERDICT_BLOCKED_BY_OWN_RULE, match(mine, name)
	case isBlocked:
		fromList(adminv1.AdblockVerdict_ADBLOCK_VERDICT_BLOCKED_BY_LIST, rule{name: match(block, name)})
	case match(listAllow, name) != "":
		// Also an exception that gave way to a rule of the owner elsewhere and took the blocks under it with it (overrule).
		fromList(adminv1.AdblockVerdict_ADBLOCK_VERDICT_ALLOWED_BY_LIST, rule{name: match(listAllow, name), allow: true})
	default:
		r.Verdict = adminv1.AdblockVerdict_ADBLOCK_VERDICT_NOT_BLOCKED
		if without, _ := blocked(nil); without {
			r.Verdict = adminv1.AdblockVerdict_ADBLOCK_VERDICT_PROTECTED
		}
	}
	return r
}
