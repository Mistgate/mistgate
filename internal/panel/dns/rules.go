package dns

// The owner's own rules of the blocking on the node resolver: names to block besides the ad block lists and names never to
// block. One setting for the whole fleet. internal/panel/adblock builds them into the list the nodes download.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"golang.org/x/net/idna"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/edition"
	"github.com/mistgate/mistgate/internal/panel/store"
)

const (
	settingResolverRules = "resolver.rules"
	// MaxResolverNames is how many names each of the two lists takes.
	MaxResolverNames = 1000
)

// ResolverRules are the owner's rules, names as the node compares them. Allow is stronger than every list and than Block.
type ResolverRules struct {
	Block []string `json:"block,omitempty"`
	Allow []string `json:"allow,omitempty"`
}

// LoadResolverRules reads the rules and the stored value they come from: "" and no rules before the first save.
func LoadResolverRules(ctx context.Context, st *store.Store) (ResolverRules, string, error) {
	var r ResolverRules
	raw, err := st.Setting(ctx, settingResolverRules)
	if errors.Is(err, store.ErrNotFound) {
		return r, "", nil
	}
	if err != nil || raw == "" {
		return r, raw, err
	}
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return ResolverRules{}, raw, fmt.Errorf("dns: stored resolver rules: %w", err)
	}
	return r, raw, nil
}

// BlockingWith lets the rules be saved: clean turns what a person typed into the name of a rule, or refuses it, and changed
// is told of every saved change. Without it the panel has no blocking (the Cloudflare edition). Call it before serving.
func (s *Service) BlockingWith(clean func(string) (string, bool), changed func()) {
	s.cleanName, s.rulesChanged = clean, changed
}

// rulesVersion names one state of the rules, for SetResolverRules to refuse a write over a change its sender did not see.
func rulesVersion(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:8])
}

func rulesProto(r ResolverRules) *adminv1.ResolverRules {
	return &adminv1.ResolverRules{Block: r.Block, Allow: r.Allow}
}

// UnicodeName is a name stored in punycode as a person reads it, "" for a name that reads as it stands (or that is not
// valid punycode).
func UnicodeName(name string) string {
	u, err := idna.Display.ToUnicode(name)
	if err != nil || u == name {
		return ""
	}
	return u
}

// unicodeNames are the readable forms of the rules that have one, by stored name.
func unicodeNames(r ResolverRules) map[string]string {
	out := map[string]string{}
	for _, name := range slices.Concat(r.Block, r.Allow) {
		if u := UnicodeName(name); u != "" {
			out[name] = u
		}
	}
	return out
}

// refusal is a coded refusal, "code: k=v&k=v", worded by the admin UI ("err.<code>", web/src/lib/errors.ts).
func refusal(c connect.Code, code string, kv url.Values) error {
	if len(kv) > 0 {
		code += ": " + kv.Encode()
	}
	return connect.NewError(c, errors.New(code))
}

// cleanRules is one of the two lists as it is stored: clean names, sorted, none twice.
func (s *Service) cleanRules(list string, in []string) ([]string, error) {
	var out []string
	for _, v := range in {
		if strings.TrimSpace(v) == "" {
			continue // an empty line of the field
		}
		name, ok := s.cleanName(v)
		if !ok {
			if r := []rune(v); len(r) > 100 {
				v = string(r[:100]) + "…"
			}
			return nil, refusal(connect.CodeInvalidArgument, "resolver_rule_invalid", url.Values{"list": {list}, "domain": {v}})
		}
		out = append(out, name)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > MaxResolverNames {
		return nil, refusal(connect.CodeInvalidArgument, "resolver_rules_too_many", url.Values{"list": {list}})
	}
	return out, nil
}

// changes counts the names that came and went between two lists of different names.
func changes(old, next []string) (added, removed int) {
	for _, name := range next {
		if !slices.Contains(old, name) {
			added++
		}
	}
	return added, len(old) - (len(next) - added)
}

func (s *Service) GetResolverRules(ctx context.Context, _ *connect.Request[adminv1.GetResolverRulesRequest]) (*connect.Response[adminv1.GetResolverRulesResponse], error) {
	r, raw, err := LoadResolverRules(ctx, s.st)
	if err != nil {
		return nil, s.internal("resolver rules", err)
	}
	return connect.NewResponse(&adminv1.GetResolverRulesResponse{Rules: rulesProto(r), Version: rulesVersion(raw), Supported: s.cleanName != nil, UnicodeNames: unicodeNames(r)}), nil
}

func (s *Service) SetResolverRules(ctx context.Context, req *connect.Request[adminv1.SetResolverRulesRequest]) (*connect.Response[adminv1.SetResolverRulesResponse], error) {
	if s.cleanName == nil {
		return nil, edition.Refuse(edition.NodeBlocking) // only the Cloudflare edition serves without BlockingWith
	}
	var next ResolverRules
	var err error
	if next.Block, err = s.cleanRules("block", req.Msg.GetRules().GetBlock()); err != nil {
		return nil, err
	}
	if next.Allow, err = s.cleanRules("allow", req.Msg.GetRules().GetAllow()); err != nil {
		return nil, err
	}
	old, raw, err := LoadResolverRules(ctx, s.st)
	if err != nil {
		return nil, s.internal("resolver rules", err)
	}
	stale := refusal(connect.CodeAborted, "resolver_rules_stale", nil)
	if req.Msg.GetVersion() != rulesVersion(raw) {
		return nil, stale
	}
	b, err := json.Marshal(next)
	if err != nil {
		return nil, s.internal("resolver rules", err)
	}
	value := string(b)
	if len(next.Block)+len(next.Allow) == 0 {
		value = ""
	}
	if value != raw {
		// Compare and swap: two saves that read the same rules must not both be taken.
		if err := s.swapSetting(ctx, settingResolverRules, raw, value); errors.Is(err, store.ErrConflict) {
			return nil, stale
		} else if err != nil {
			return nil, s.internal("set resolver rules", err)
		}
		// One row with the counts, not the names.
		blockAdded, blockRemoved := changes(old.Block, next.Block)
		allowAdded, allowRemoved := changes(old.Allow, next.Allow)
		s.audit(ctx, "resolver_rules", map[string]any{"block_added": blockAdded, "block_removed": blockRemoved, "allow_added": allowAdded, "allow_removed": allowRemoved})
		s.rulesChanged()
	}
	return connect.NewResponse(&adminv1.SetResolverRulesResponse{Rules: rulesProto(next), Version: rulesVersion(value), UnicodeNames: unicodeNames(next)}), nil
}
