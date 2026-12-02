package subsettings

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dlclark/regexp2"
	"gopkg.in/yaml.v3"
)

const mihomoOrderedProxiesKey = "x-mistgate-ordered-proxies"

const mihomoFilterBudget = 250 * time.Millisecond

var errMihomoFilterBudget = errors.New("filter exceeded the matching time limit")

// A filter cache belongs to one render. Regexp.MatchTimeout is mutable, so
// these expressions cannot be shared across renders.
type mihomoGroupFilters struct {
	compiled map[string]*regexp2.Regexp
	deadline time.Time
}

func (f *mihomoGroupFilters) match(pattern, name string) (bool, error) {
	remaining := time.Until(f.deadline)
	if remaining <= 0 {
		return false, errMihomoFilterBudget
	}
	re := f.compiled[pattern]
	re.MatchTimeout = remaining
	matched, err := re.MatchString(name)
	if err != nil || time.Until(f.deadline) <= 0 {
		return false, errMihomoFilterBudget
	}
	return matched, nil
}

func (f *mihomoGroupFilters) orderedMembers(g tplGroup, names []string, static []tplNamed) ([]string, error) {
	members := make([]string, 0, len(g.Proxies)+len(names)+len(static))
	members = append(members, g.Proxies...)
	seen := make(map[string]bool, cap(members))
	for _, name := range members {
		seen[name] = true
	}
	if g.Filter != "" && f.compiled == nil {
		f.compiled = make(map[string]*regexp2.Regexp)
		f.deadline = time.Now().Add(mihomoFilterBudget)
	}
	// For an empty filter the single empty expression means no matching is needed.
	// In a nonempty filter, an empty component is a real regexp, just as in Mihomo.
	for pattern := range strings.SplitSeq(g.Filter, "`") {
		if g.Filter != "" && f.compiled[pattern] == nil {
			if time.Until(f.deadline) <= 0 {
				return nil, errMihomoFilterBudget
			}
			re, err := regexp2.Compile(pattern, regexp2.None)
			if err != nil {
				return nil, errors.New("invalid filter regular expression")
			}
			f.compiled[pattern] = re
		}
		add := func(name string) error {
			if seen[name] {
				return nil
			}
			if g.Filter != "" {
				matched, err := f.match(pattern, name)
				if err != nil || !matched {
					return err
				}
			}
			seen[name] = true
			members = append(members, name)
			return nil
		}
		for _, name := range names {
			if err := add(name); err != nil {
				return nil, err
			}
		}
		for _, p := range static {
			if err := add(p.Name); err != nil {
				return nil, err
			}
		}
		if g.Filter != "" && time.Until(f.deadline) <= 0 {
			return nil, errMihomoFilterBudget
		}
	}
	return members, nil
}

func expandOrderedMihomoGroups(t *tplInfo, names []string) error {
	groups, _ := rootValue(t.root, "proxy-groups")
	var filters mihomoGroupFilters
	providerCount := -1
	for i, g := range t.groups {
		if !g.OrderedProxies {
			continue
		}
		members, err := filters.orderedMembers(g, names, t.proxies)
		if err != nil {
			return fmt.Errorf("proxy-groups[%d]: %w", i, err)
		}
		if len(members) == 0 {
			count := len(g.Use)
			if g.IncludeAllProviders {
				if providerCount < 0 {
					var providers map[string]yaml.Node
					if v, _ := rootValue(t.root, "proxy-providers"); v != nil {
						if err := v.Decode(&providers); err != nil {
							return mihomoYAMLDiagnostic{err: err, prefix: "proxy-providers: "}
						}
					}
					providerCount = len(providers)
				}
				count = providerCount
			}
			if count == 0 {
				fallback := g.EmptyFallback
				if fallback == "" {
					fallback = "COMPATIBLE"
				}
				members = append(members, fallback)
			}
		}

		group := groups.Content[i]
		old, index := rootValue(group, "proxies")
		if group.Kind == yaml.AliasNode || group.Anchor != "" || old != nil && hasYAMLAnchor(old) {
			// Keep original anchor definitions inline and before their readers. A
			// local merge overlay changes this group without changing what any alias sees.
			group = mapOf(&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}, group)
			groups.Content[i] = group
			old = nil
		}
		if old == nil {
			group.Content = append(group.Content, strNode("proxies"), quotedSeqOf(members))
		} else if old.Kind == yaml.SequenceNode {
			// This list has no anchors of its own; keep the authored items,
			// including nulls and comments that the decoded list omits.
			old.Content = append(old.Content, quotedSeqOf(members[len(g.Proxies):]).Content...)
		} else {
			seq := quotedSeqOf(members)
			copyYAMLComments(seq, old)
			group.Content[index] = seq
		}
	}
	return nil
}

func hasYAMLAnchor(node *yaml.Node) bool {
	if node.Anchor != "" {
		return true
	}
	for _, child := range node.Content {
		if hasYAMLAnchor(child) {
			return true
		}
	}
	return false
}

func copyYAMLComments(dst, src *yaml.Node) {
	dst.HeadComment, dst.LineComment, dst.FootComment = src.HeadComment, src.LineComment, src.FootComment
}

func markRemovedMihomoAnchors(n *yaml.Node, removed *map[*yaml.Node]bool) {
	if n.Anchor != "" {
		if *removed == nil {
			*removed = make(map[*yaml.Node]bool)
		}
		(*removed)[n] = false
	}
	for _, c := range n.Content {
		markRemovedMihomoAnchors(c, removed)
	}
}

// Move an anchor from the dropped directive to its first remaining use.
// Later references still use the original anchor name.
func restoreMihomoYAMLAnchors(n *yaml.Node, removed map[*yaml.Node]bool) *yaml.Node {
	if n.Kind == yaml.AliasNode {
		emitted, missing := removed[n.Alias]
		if !missing || emitted {
			return n
		}
		n = n.Alias
	}
	if emitted, missing := removed[n]; missing {
		if emitted {
			return &yaml.Node{Kind: yaml.AliasNode, Value: n.Anchor, Alias: n}
		}
		removed[n] = true
	}
	for i, child := range n.Content {
		n.Content[i] = restoreMihomoYAMLAnchors(child, removed)
	}
	return n
}
