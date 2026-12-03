package subsettings

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dlclark/regexp2"
	"gopkg.in/yaml.v3"
)

func TestMihomoOrderedGroups(t *testing.T) {
	const head = `proxies:
  - {name: Static, type: direct}
  - {name: Another, type: direct}
proxy-providers:
  Example: {type: file, path: example.yaml}
proxy-groups:
  - name: Pick
    type: fallback
`
	for _, tc := range []struct {
		name, fields string
		want         []string
		providers    bool
		use          []string
	}{
		{"explicit and unique final names", "    proxies: [Static, DIRECT]\n    mistgate-ordered-proxies: true\n", []string{"Static", "DIRECT", "Zulu", "Static ·", "Alpha", "Zulu ·", "Another"}, false, nil},
		{"ordered overlapping expressions with lookahead", "    proxies: [DIRECT]\n    mistgate-ordered-proxies: true\n    filter: '^Z(?=ulu ·$)`^[AZ]`.*'\n", []string{"DIRECT", "Zulu ·", "Zulu", "Alpha", "Another", "Static ·", "Static"}, false, nil},
		{"empty with reject", "    mistgate-ordered-proxies: true\n    filter: '^Nothing$'\n    empty-fallback: REJECT\n", []string{"REJECT"}, false, nil},
		{"empty by default", "    mistgate-ordered-proxies: true\n    filter: '^Nothing$'\n", []string{"COMPATIBLE"}, false, nil},
		{"empty locals with explicit provider", "    mistgate-ordered-proxies: true\n    filter: '^Nothing$'\n    use: [Example]\n", nil, false, []string{"Example"}},
		{"include all providers without locals", "    mistgate-ordered-proxies: true\n    include-all-providers: true\n    filter: '^Nothing$'\n", nil, true, nil},
		{"provider only", "    use: [Example]\n", nil, false, []string{"Example"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := apply(t, head+tc.fields, MihomoOptions{}, "Zulu", "Static", "Alpha", "Zulu")
			if strings.Contains(out, mihomoOrderedProxiesKey) {
				t.Fatalf("Mistgate group flag reached the subscription:\n%s", out)
			}
			info, err := loadTemplate(out)
			if err != nil {
				t.Fatal(err)
			}
			g := info.groups[0]
			if !slices.Equal(g.Proxies, tc.want) || g.IncludeAll || g.IncludeAllProxies ||
				strings.Contains(out, "include-all-providers: true") != tc.providers || !slices.Equal(g.Use, tc.use) {
				t.Fatalf("group = %+v; want members %q, include-all-providers %t, use %q", g, tc.want, tc.providers, tc.use)
			}
		})
	}
	t.Run("native flags are not expanded", func(t *testing.T) {
		for _, native := range []string{"include-all-proxies", "include-all"} {
			base := head + "    proxies: [DIRECT]\n    " + native + ": true\n"
			for _, suffix := range []string{"", "    mistgate-ordered-proxies: false\n"} {
				out, _ := apply(t, base+suffix, MihomoOptions{}, "Zulu", "Alpha")
				if !strings.Contains(out, native+": true") || strings.Contains(out, mihomoOrderedProxiesKey) {
					t.Fatalf("native group flags changed:\n%s", out)
				}
				info, err := loadTemplate(out)
				if err != nil {
					t.Fatal(err)
				}
				if got := info.groups[0].Proxies; !slices.Equal(got, []string{"DIRECT"}) {
					t.Fatalf("native group gained members: %q", got)
				}
			}
		}
	})
	t.Run("Mihomo integer provider flags", func(t *testing.T) {
		for _, tc := range []struct {
			name, fields, providers string
			members                 []string
		}{
			{"native", "    proxies: [DIRECT]\n", "1", []string{"DIRECT"}},
			{"opted in", "    mistgate-ordered-proxies: true\n    filter: '^Nothing$'\n", "1", nil},
			{"disabled", "    mistgate-ordered-proxies: true\n    filter: '^Nothing$'\n", "0", []string{"COMPATIBLE"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				providerFlag := "    include-all-providers: " + tc.providers + "\n"
				text := head + tc.fields + providerFlag
				if err := CheckMihomoTemplate(text, false); err != nil {
					t.Fatal(err)
				}
				out, _ := apply(t, text, MihomoOptions{}, "Zulu")
				info, err := loadTemplate(out)
				if err != nil {
					t.Fatal(err)
				}
				if got := info.groups[0].Proxies; !slices.Equal(got, tc.members) {
					t.Fatalf("members = %q, want %q", got, tc.members)
				}
				if !strings.Contains(out, providerFlag) {
					t.Fatalf("provider flag changed:\n%s", out)
				}
			})
		}
	})
	t.Run("conflicting native flags are rejected", func(t *testing.T) {
		for _, flag := range []string{"include-all-proxies", "include-all", "INCLUDE-ALL-PROXIES", "INCLUDE-ALL"} {
			text := head + "    mistgate-ordered-proxies: true\n    " + flag + ": true\n"
			if err := CheckMihomoTemplate(text, false); err == nil || !strings.Contains(err.Error(), "cannot be enabled with") {
				t.Fatalf("%s: save validation error = %v", flag, err)
			}
		}
	})
	t.Run("the opt-in must be a YAML boolean", func(t *testing.T) {
		for _, value := range []string{`"on"`, `"yes"`, "on", "1", "null", "", "[true]"} {
			text := head + "    mistgate-ordered-proxies: " + value + "\n"
			if err := CheckMihomoTemplate(text, false); err == nil || !strings.Contains(err.Error(), "mistgate-ordered-proxies must be a YAML boolean") {
				t.Fatalf("%s: save validation error = %v", value, err)
			}
		}
	})
	t.Run("provider names cannot collide with opted-in groups", func(t *testing.T) {
		base := strings.Replace(head, "name: Pick", "name: Example", 1) + "    use: [Example]\n"
		if err := CheckMihomoTemplate(base, false); err != nil {
			t.Fatalf("native provider-only group: %v", err)
		}
		text := base + "    mistgate-ordered-proxies: true\n    filter: '^not a trial server$'\n"
		if err := CheckMihomoTemplate(text, false); err == nil || !strings.Contains(err.Error(), "requires distinct names") {
			t.Fatalf("save validation error = %v", err)
		}
	})
	t.Run("ordered option errors point to the source", func(t *testing.T) {
		const text = `# @mistgate-if ["grp_demo"]
mixed-port: 7890
# @mistgate-end
proxy-groups:
  - name: Pick
    type: select
    mistgate-ordered-proxies: true
    filter: []
`
		err := CheckMihomoGroups(context.Background(), text, []string{"grp_demo"}, false)
		if err == nil || !strings.Contains(err.Error(), "line 8:") {
			t.Fatalf("save validation error = %v, want authored line 8", err)
		}
	})
	t.Run("ordered proxies suppress the no-servers warning", func(t *testing.T) {
		if got := MihomoTemplateWarnings(head+"    mistgate-ordered-proxies: true\n", false); len(got) != 0 {
			t.Fatalf("warnings = %+v", got)
		}
	})
	t.Run("include all providers ignores use when provider map is empty", func(t *testing.T) {
		out, _ := apply(t, `proxy-groups:
  - name: Pick
    type: select
    mistgate-ordered-proxies: true
    include-all-providers: true
    use: [Ignored]
    filter: '^Nothing$'
`, MihomoOptions{}, "Zulu")
		info, err := loadTemplate(out)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.groups[0].Proxies; !slices.Equal(got, []string{"COMPATIBLE"}) {
			t.Fatalf("members = %q", got)
		}
	})
	t.Run("aliases and inherited flags stay local", func(t *testing.T) {
		const text = `x-default: &default
  type: select
  mistgate-ordered-proxies: true
  proxies: &shared [DIRECT] # shared list
x-group: &aliased
  <<: *default
  name: Aliased
proxy-groups:
  - *aliased
  - &original
    <<: *default
    name: Changed
    mistgate-ordered-proxies: &flag true
    proxies: &list
      - &member REJECT # anchored member
  - name: Outside
    type: select
    proxies: *list
  - name: Inherited
    <<: *default
    mistgate-ordered-proxies: false
x-copy: *original
x-flag: *flag
x-flag-copy: *flag
x-member: *member
`
		out, _ := apply(t, text, MihomoOptions{}, "Zulu", "Alpha")
		if strings.Contains(out, mihomoOrderedProxiesKey) {
			t.Fatalf("Mistgate group flag reached the subscription:\n%s", out)
		}
		if err := CheckMihomoTemplate(out, false); err != nil {
			t.Fatalf("changed output does not pass validation: %v\n%s", err, out)
		}
		var d struct {
			Groups   []tplGroup `yaml:"proxy-groups"`
			Alias    tplGroup   `yaml:"x-group"`
			Copy     tplGroup   `yaml:"x-copy"`
			Flag     bool       `yaml:"x-flag"`
			FlagCopy bool       `yaml:"x-flag-copy"`
			Member   string     `yaml:"x-member"`
		}
		if err := yaml.Unmarshal([]byte(out), &d); err != nil {
			t.Fatal(err)
		}
		want := [][]string{{"DIRECT", "Zulu", "Alpha"}, {"REJECT", "Zulu", "Alpha"}, {"REJECT"}, {"DIRECT"}}
		for i, g := range d.Groups {
			if g.IncludeAll || g.IncludeAllProxies || !slices.Equal(g.Proxies, want[i]) {
				t.Fatalf("group %s = %+v; want %q without local auto-inclusion", g.Name, g, want[i])
			}
		}
		if !slices.Equal(d.Alias.Proxies, []string{"DIRECT"}) || !slices.Equal(d.Copy.Proxies, []string{"REJECT"}) || !d.Flag || !d.FlagCopy || d.Member != "REJECT" {
			t.Fatalf("source values changed: %+v\n%s", d, out)
		}
		for _, comment := range []string{"# shared list", "# anchored member"} {
			if !strings.Contains(out, comment) {
				t.Fatalf("lost %q:\n%s", comment, out)
			}
		}
	})
	t.Run("alias keys at the root and inside a group", func(t *testing.T) {
		const text = `x-groups-key: &groups-key proxy-groups
x-proxies-key: &proxies-key proxies
x-include-key: &include-key mistgate-ordered-proxies
*groups-key:
  - name: Pick
    type: select
    *include-key: true
    *proxies-key: [DIRECT]
`
		out, _ := apply(t, text, MihomoOptions{}, "Zulu", "Alpha")
		if strings.Contains(out, "*include-key:") {
			t.Fatalf("Mistgate group flag reached the subscription:\n%s", out)
		}
		info, err := loadTemplate(out)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.groups[0]; got.OrderedProxies.Kind != 0 || !slices.Equal(got.Proxies, []string{"DIRECT", "Zulu", "Alpha"}) {
			t.Fatalf("group = %+v", got)
		}
		if err := CheckMihomoTemplate(out, false); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("an alias key does not bypass the root shape check", func(t *testing.T) {
		const text = `x-key: &key proxy-groups
x-list: &list [{name: Pick, type: select, include-all-proxies: true}]
*key: *list
`
		if err := CheckMihomoTemplate(text, false); err == nil || !strings.Contains(err.Error(), "must be a list written out") {
			t.Fatalf("save validation error = %v", err)
		}
	})
	t.Run("invalid expression is rejected without its text", func(t *testing.T) {
		const text = head + "    mistgate-ordered-proxies: true\n    filter: '.*`(private-pattern'\n"
		out, err := ApplyMihomoTemplate(text, []MihomoServer{serverNode(t, "private-node")}, MihomoOptions{})
		if len(out) != 0 || err == nil || !strings.Contains(err.Error(), "invalid filter") || strings.Contains(err.Error(), "private-") {
			t.Fatalf("output = %q, error = %v", out, err)
		}
		if err := CheckMihomoTemplate(text, false); err == nil || !strings.Contains(err.Error(), "invalid filter") {
			t.Fatalf("save validation error = %v", err)
		}
	})
	t.Run("filter budget reserves clock polling time", func(t *testing.T) {
		for _, remaining := range []time.Duration{-time.Second, mihomoFilterClockSlack / 2} {
			f := mihomoGroupFilters{
				compiled: map[string]*regexp2.Regexp{".*": regexp2.MustCompile(".*", regexp2.None)},
				deadline: time.Now().Add(remaining),
			}
			got, err := f.orderedMembers([]string{"DIRECT"}, []string{"Zulu"}, nil, ".*")
			if got != nil || !errors.Is(err, ErrMihomoFilterBudget) {
				t.Fatalf("members = %q, error = %v", got, err)
			}
		}
	})
}

func TestMihomoFilterBudgetNative(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("regexp2 cannot enforce a deadline during synchronous WebAssembly matching")
	}
	const text = `proxy-groups:
  - name: Pick
    type: select
    mistgate-ordered-proxies: true
    filter: '^(\w+\s?)*$'
`
	t.Run("render", func(t *testing.T) {
		servers := []MihomoServer{serverNode(t, strings.Repeat("a", 64)+"!")}
		start := time.Now()
		got, err := ApplyMihomoTemplate(text, servers, MihomoOptions{})
		if got != nil || !errors.Is(err, ErrMihomoFilterBudget) {
			t.Fatalf("render returned %q, %v; want filter budget error and no profile", got, err)
		}
		if elapsed := time.Since(start); elapsed >= 800*time.Millisecond {
			t.Errorf("render exceeded 800 ms: %s", elapsed)
		}
	})
	t.Run("save with sample names", func(t *testing.T) {
		if err := CheckMihomoTemplate(text, false); !errors.Is(err, ErrMihomoFilterBudget) {
			t.Fatalf("save validation returned %v; want filter budget error", err)
		}
	})
}
