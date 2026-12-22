//go:build !js

package dns

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/adblock"
)

func (e *env) rules() *adminv1.GetResolverRulesResponse {
	e.t.Helper()
	r, err := e.s.GetResolverRules(e.ctx, connect.NewRequest(&adminv1.GetResolverRulesRequest{}))
	if err != nil {
		e.t.Fatal(err)
	}
	return r.Msg
}

func (e *env) setRules(version string, block, allow []string) (*adminv1.SetResolverRulesResponse, error) {
	r, err := e.s.SetResolverRules(e.ctx, connect.NewRequest(&adminv1.SetResolverRulesRequest{Rules: &adminv1.ResolverRules{Block: block, Allow: allow}, Version: version}))
	if err != nil {
		return nil, err
	}
	return r.Msg, nil
}

// refused checks the code and the whole text of a refusal and that nothing was stored.
func (e *env) refused(version string, block, allow []string, code connect.Code, message string) {
	e.t.Helper()
	before := e.rules()
	_, err := e.setRules(version, block, allow)
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != code || ce.Message() != message {
		e.t.Errorf("got %v, want %v %q", err, code, message)
	}
	if after := e.rules(); after.Version != before.Version {
		e.t.Errorf("a refused save changed the rules: %v", after.Rules)
	}
}

func (e *env) auditRows() []string {
	e.t.Helper()
	rows, err := e.st.R.QueryContext(e.ctx, `SELECT action || ' ' || params FROM audit ORDER BY rowid`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, row)
	}
	return out
}

func TestResolverRules(t *testing.T) {
	e := newEnv(t)
	changed := 0
	e.s.BlockingWith(adblock.CleanName, func() { changed++ })
	first := e.rules()
	if !first.Supported || len(first.Rules.Block)+len(first.Rules.Allow) != 0 || first.Version == "" {
		t.Fatalf("before the first save: %v", first)
	}

	saved, err := e.setRules(first.Version,
		[]string{"https://Ads.Example/banner", "", "ads.example.", "b.example"},
		[]string{" Реклама.РФ ", "b.example"})
	if err != nil {
		t.Fatal(err)
	}
	block, allow := []string{"ads.example", "b.example"}, []string{"b.example", "xn--80aanufhx.xn--p1ai"}
	if got := e.rules(); !slices.Equal(saved.Rules.Block, block) || !slices.Equal(saved.Rules.Allow, allow) ||
		!slices.Equal(got.Rules.Block, block) || !slices.Equal(got.Rules.Allow, allow) || got.Version != saved.Version || saved.Version == first.Version {
		t.Fatalf("saved %v, read %v", saved, got)
	}

	// A name in punycode comes with the way it reads, in both answers.
	readable := map[string]string{"xn--80aanufhx.xn--p1ai": "реклама.рф"}
	if got := e.rules(); !maps.Equal(got.UnicodeNames, readable) || !maps.Equal(saved.UnicodeNames, readable) {
		t.Errorf("readable names: %v and %v", saved.UnicodeNames, got.UnicodeNames)
	}

	// Refusals say which value in which list.
	v := saved.Version
	e.refused(v, []string{"ok.example", "co.uk"}, nil, connect.CodeInvalidArgument, "resolver_rule_invalid: domain=co.uk&list=block")
	e.refused(v, nil, []string{"localhost"}, connect.CodeInvalidArgument, "resolver_rule_invalid: domain=localhost&list=allow")
	e.refused(v, nil, []string{"192.0.2.1"}, connect.CodeInvalidArgument, "resolver_rule_invalid: domain=192.0.2.1&list=allow")
	e.refused(v, nil, []string{"not a name"}, connect.CodeInvalidArgument, "resolver_rule_invalid: domain=not+a+name&list=allow")
	long := strings.Repeat("!", 5000)
	e.refused(v, []string{long}, nil, connect.CodeInvalidArgument, "resolver_rule_invalid: domain="+strings.Repeat("%21", 100)+"%E2%80%A6&list=block")

	// A save over rules its sender did not read: the version of before the last save.
	e.refused(first.Version, []string{"c.example"}, nil, connect.CodeAborted, "resolver_rules_stale")
	e.refused("", []string{"c.example"}, nil, connect.CodeAborted, "resolver_rules_stale")

	// The limit counts different names of one list.
	many := make([]string, MaxResolverNames+1)
	for i := range many {
		many[i] = "n" + strconv.Itoa(i) + ".example"
	}
	e.refused(v, many, nil, connect.CodeInvalidArgument, "resolver_rules_too_many: list=block")
	e.refused(v, nil, many, connect.CodeInvalidArgument, "resolver_rules_too_many: list=allow")
	full, err := e.setRules(v, append(many[:MaxResolverNames], many[0]), []string{"b.example"})
	if err != nil || len(full.Rules.Block) != MaxResolverNames {
		t.Fatalf("%d names: %v", MaxResolverNames, err)
	}

	// The same rules again: nothing is written, audited or built.
	if _, err := e.setRules(full.Version, full.Rules.Block, full.Rules.Allow); err != nil || changed != 2 {
		t.Fatalf("an unchanged save: %v, %d changes told", err, changed)
	}
	want := []string{
		`resolver_rules {"allow_added":2,"allow_removed":0,"block_added":2,"block_removed":0}`,
		`resolver_rules {"allow_added":0,"allow_removed":1,"block_added":1000,"block_removed":2}`,
	}
	if got := e.auditRows(); !slices.Equal(got, want) {
		t.Errorf("audit: %q, want %q", got, want)
	}

	// A restart of the panel reads the same rules.
	again := New(e.st)
	again.BlockingWith(adblock.CleanName, func() {})
	old := e.s
	e.s = again
	if got := e.rules(); got.Version != full.Version || !slices.Equal(got.Rules.Block, full.Rules.Block) || !slices.Equal(got.Rules.Allow, full.Rules.Allow) {
		t.Errorf("after a restart: %d and %d names", len(got.Rules.Block), len(got.Rules.Allow))
	}
	e.s = old

	cleared, err := e.setRules(full.Version, nil, nil)
	if err != nil || cleared.Version != first.Version || changed != 3 {
		t.Fatalf("cleared: %v %v, %d changes told", cleared, err, changed)
	}
}

// Somebody saves between the read of the version and the write: the second write is refused as stale and the first stays.
func TestResolverRulesSavedInBetween(t *testing.T) {
	e := newEnv(t)
	changed := 0
	e.s.BlockingWith(adblock.CleanName, func() { changed++ })
	swap := e.s.swapSetting
	e.s.swapSetting = func(ctx context.Context, key, old, value string) error {
		if err := swap(ctx, key, old, `{"block":["first.example"]}`); err != nil {
			t.Fatal(err)
		}
		return swap(ctx, key, old, value)
	}
	_, err := e.setRules(e.rules().Version, []string{"second.example"}, nil)
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeAborted || ce.Message() != "resolver_rules_stale" {
		t.Fatalf("got %v", err)
	}
	if got := e.rules().Rules.Block; !slices.Equal(got, []string{"first.example"}) || changed != 0 || len(e.auditRows()) != 0 {
		t.Fatalf("stored %q, %d changes told", got, changed)
	}
}

// A panel without blocking (the Cloudflare edition) says so and saves nothing.
func TestResolverRulesWithoutBlocking(t *testing.T) {
	e := newEnv(t)
	got := e.rules()
	if got.Supported {
		t.Fatal("supported without blocking")
	}
	_, err := e.setRules(got.Version, []string{"ads.example"}, nil)
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeFailedPrecondition || ce.Message() != "unavailable_in_edition: feature=node_blocking" {
		t.Fatalf("save: %v", err)
	}
	if r := e.rules(); len(r.Rules.Block) != 0 || len(e.auditRows()) != 0 {
		t.Fatalf("something was saved: %v", r.Rules)
	}
}
