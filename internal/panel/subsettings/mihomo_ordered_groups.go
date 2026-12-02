package subsettings

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dlclark/regexp2"
	"gopkg.in/yaml.v3"
)

const mihomoOrderedProxiesKey = "mistgate-ordered-proxies"

const (
	mihomoFilterBudget      = 250 * time.Millisecond
	mihomoFilterClockPeriod = 5 * time.Millisecond
	// regexp2 adds a period to the deadline and polls an approximate clock.
	mihomoFilterClockSlack = 2*mihomoFilterClockPeriod + time.Millisecond
)

func init() {
	regexp2.SetTimeoutCheckPeriod(mihomoFilterClockPeriod)
}

// ErrMihomoFilterBudget is safe to return to the template editor.
var ErrMihomoFilterBudget = errors.New("filter exceeded the matching time limit")

// A filter cache belongs to one render. Regexp.MatchTimeout is mutable, so
// these expressions cannot be shared across renders.
type mihomoGroupFilters struct {
	compiled map[string]*regexp2.Regexp
	deadline time.Time
}

func (f *mihomoGroupFilters) match(pattern, name string) (bool, error) {
	remaining := time.Until(f.deadline)
	if remaining <= mihomoFilterClockSlack {
		return false, ErrMihomoFilterBudget
	}
	re := f.compiled[pattern]
	re.MatchTimeout = remaining - mihomoFilterClockSlack
	matched, err := re.MatchString(name)
	if err != nil || time.Until(f.deadline) <= 0 {
		return false, ErrMihomoFilterBudget
	}
	return matched, nil
}

func (f *mihomoGroupFilters) orderedMembers(authored, names []string, static []tplNamed, filter string) ([]string, error) {
	members := make([]string, 0, len(authored)+len(names)+len(static))
	members = append(members, authored...)
	seen := make(map[string]bool, cap(members))
	for _, name := range members {
		seen[name] = true
	}
	if filter != "" && f.compiled == nil {
		f.compiled = make(map[string]*regexp2.Regexp)
		f.deadline = time.Now().Add(mihomoFilterBudget)
	}
	// For an empty filter the single empty expression means no matching is needed.
	// In a nonempty filter, an empty component is a real regexp, just as in Mihomo.
	for pattern := range strings.SplitSeq(filter, "`") {
		if filter != "" && f.compiled[pattern] == nil {
			if time.Until(f.deadline) <= 0 {
				return nil, ErrMihomoFilterBudget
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
			if filter != "" {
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
		if filter != "" && time.Until(f.deadline) <= 0 {
			return nil, ErrMihomoFilterBudget
		}
	}
	return members, nil
}

// These options use the core's effective native keys, only for opted-in groups.
type mihomoOrderedOptions struct {
	Proxies             []string         `yaml:"proxies"`
	Use                 []string         `yaml:"use"`
	Filter              mihomoNativeText `yaml:"filter"`
	EmptyFallback       mihomoNativeText `yaml:"empty-fallback"`
	IncludeAllProxies   mihomoNativeBool `yaml:"include-all-proxies"`
	IncludeAllProviders mihomoNativeBool `yaml:"include-all-providers"`
	IncludeAll          mihomoNativeBool `yaml:"include-all"`
	proxiesKey          string
}

func readMihomoOrderedOptions(group *yaml.Node, index int) (*mihomoOrderedOptions, error) {
	prefix := fmt.Sprintf("proxy-groups[%d]: ", index)
	var raw map[string]yaml.Node
	if err := group.Decode(&raw); err != nil {
		return nil, mihomoYAMLDiagnostic{err: err, prefix: prefix}
	}
	opt := new(mihomoOrderedOptions)
	projected := mapOf()
	for _, key := range [...]string{"proxies", "use", "filter", "empty-fallback", "include-all-proxies", "include-all-providers", "include-all"} {
		actual := key
		value, ok := raw[key]
		if !ok {
			for alias, candidate := range raw {
				if !strings.EqualFold(alias, key) {
					continue
				}
				if ok {
					return nil, fmt.Errorf("%sambiguous option %s; use the exact spelling", prefix, key)
				}
				actual, value, ok = alias, candidate, true
			}
		}
		if ok {
			if key == "proxies" {
				opt.proxiesKey = actual
			}
			projected.Content = append(projected.Content, strNode(key), &value)
		}
	}
	if err := projected.Decode(opt); err != nil {
		return nil, mihomoYAMLDiagnostic{err: err, prefix: prefix}
	}
	return opt, nil
}

type mihomoOrderFlag bool

func (enabled *mihomoOrderFlag) UnmarshalYAML(n *yaml.Node) error {
	if n.ShortTag() != "!!bool" {
		return fmt.Errorf("line %d: %s must be a YAML boolean", n.Line, mihomoOrderedProxiesKey)
	}
	return n.Decode((*bool)(enabled))
}

type mihomoNativeText string

func (text *mihomoNativeText) UnmarshalYAML(n *yaml.Node) error {
	var value any
	if err := n.Decode(&value); err != nil {
		return err
	}
	switch v := value.(type) {
	case string:
		*text = mihomoNativeText(v)
	case int:
		*text = mihomoNativeText(strconv.Itoa(v))
	case int64:
		*text = mihomoNativeText(strconv.FormatInt(v, 10))
	case uint64:
		*text = mihomoNativeText(strconv.FormatUint(v, 10))
	case float64:
		*text = mihomoNativeText(strconv.FormatFloat(v, 'E', -1, 64))
	default:
		return fmt.Errorf("line %d: expected a string or number", n.Line)
	}
	return nil
}

type mihomoNativeBool bool

func (enabled *mihomoNativeBool) UnmarshalYAML(n *yaml.Node) error {
	// Mihomo's weak bool decoder accepts a YAML boolean or any integer.
	var value any
	if err := n.Decode(&value); err != nil {
		return err
	}
	switch v := value.(type) {
	case bool:
		*enabled = mihomoNativeBool(v)
	case int:
		*enabled = v != 0
	case int64:
		*enabled = v != 0
	case uint64:
		*enabled = v != 0
	default:
		return fmt.Errorf("line %d: expected a boolean or integer", n.Line)
	}
	return nil
}

func expandOrderedMihomoGroups(t *tplInfo, names []string) error {
	groups, _ := rootValue(t.root, "proxy-groups")
	var filters mihomoGroupFilters
	// Provider keys were read when the opted-in groups were validated.
	for i, g := range t.groups {
		if g.order == nil {
			continue
		}
		group := groups.Content[i]
		opt := g.order
		members, err := filters.orderedMembers(g.Proxies, names, t.proxies, string(opt.Filter))
		if err != nil {
			return fmt.Errorf("proxy-groups[%d]: %w", i, err)
		}
		if len(members) == 0 {
			count := len(g.Use)
			if opt.IncludeAllProviders {
				count = len(t.providers)
			}
			if count == 0 {
				fallback := string(opt.EmptyFallback)
				if fallback == "" {
					fallback = "COMPATIBLE"
				}
				members = append(members, fallback)
			}
		}

		old, index := rootValue(group, opt.proxiesKey)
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

// Strip the directive only from group mappings and the defaults they merge.
// An identically named provider or other YAML entry is not a directive.
func stripMihomoOrderFlags(t *tplInfo) {
	if len(t.groups) == 0 {
		return
	}
	groups, _ := rootValue(t.root, "proxy-groups")
	var seen map[*yaml.Node]bool
	var removed map[*yaml.Node]bool
	var strip func(*yaml.Node)
	strip = func(n *yaml.Node) {
		if n.Kind == yaml.AliasNode {
			n = n.Alias
		}
		if n.Anchor != "" {
			if seen[n] {
				return
			}
			if seen == nil {
				seen = make(map[*yaml.Node]bool)
			}
			seen[n] = true
		}
		if n.Kind == yaml.SequenceNode {
			for _, child := range n.Content {
				strip(child)
			}
			return
		}
		if n.Kind != yaml.MappingNode {
			return
		}
		kept := n.Content[:0]
		for i := 0; i < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if key := mappingKey(k); key.Kind == yaml.ScalarNode && key.Value == mihomoOrderedProxiesKey {
				markRemovedMihomoAnchors(k, &removed)
				markRemovedMihomoAnchors(v, &removed)
				continue
			}
			if k.Kind == yaml.ScalarNode && k.ShortTag() == "!!merge" {
				strip(v)
			}
			kept = append(kept, k, v)
		}
		clear(n.Content[len(kept):])
		n.Content = kept
	}
	strip(groups)
	if len(removed) != 0 {
		restoreMihomoYAMLAnchors(t.doc, removed)
	}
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
