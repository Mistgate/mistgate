package subsettings

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dlclark/regexp2"
	"gopkg.in/yaml.v3"
)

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
		if !g.IncludeAll && !g.IncludeAllProxies {
			continue
		}
		members, err := filters.orderedMembers(g, names, t.proxies)
		if err != nil {
			return fmt.Errorf("proxy-groups[%d]: %w", i, err)
		}
		if len(members) == 0 {
			count := len(g.Use)
			if g.IncludeAll || g.IncludeAllProviders {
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
		if group.Kind == yaml.AliasNode || group.Anchor != "" ||
			groupValueHasAnchor(group, "proxies") ||
			g.IncludeAllProxies && groupValueHasAnchor(group, "include-all-proxies") ||
			g.IncludeAll && (groupValueHasAnchor(group, "include-all") || groupValueHasAnchor(group, "include-all-providers")) {
			// Keep original anchor definitions inline and before their readers. A
			// local merge overlay changes this group without changing what any alias sees.
			group = mapOf(&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}, group)
			groups.Content[i] = group
		}
		seq := quotedSeqOf(members)
		if old, _ := rootValue(group, "proxies"); old != nil && old.Kind == yaml.SequenceNode {
			// Keep the authored scalars and their comments. The decoded list
			// can be shorter than the YAML sequence (e.g. a null item).
			seq.Style = old.Style
			seq.Content = append(old.Content, seq.Content[len(g.Proxies):]...)
		}
		setGroupValue(group, "proxies", seq)
		if g.IncludeAllProxies {
			setGroupBool(group, "include-all-proxies", false)
		}
		if g.IncludeAll {
			setGroupBool(group, "include-all", false)
			if !g.IncludeAllProviders {
				setGroupBool(group, "include-all-providers", true)
			}
		}
	}
	return nil
}

func groupValueHasAnchor(group *yaml.Node, key string) bool {
	v, _ := rootValue(group, key)
	return v != nil && hasYAMLAnchor(v)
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

func setGroupValue(group *yaml.Node, key string, value *yaml.Node) {
	if old, i := rootValue(group, key); old != nil {
		copyYAMLComments(value, old)
		group.Content[i] = value
	} else {
		group.Content = append(group.Content, strNode(key), value)
	}
}

func setGroupBool(group *yaml.Node, key string, enabled bool) {
	value := "false"
	if enabled {
		value = "true"
	}
	setGroupValue(group, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: value})
}
