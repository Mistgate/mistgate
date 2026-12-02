package subsettings

import (
	"errors"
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
		{"explicit and unique final names", "    proxies: [Static, DIRECT]\n    include-all-proxies: true\n", []string{"Static", "DIRECT", "Zulu", "Static ·", "Alpha", "Zulu ·", "Another"}, false, nil},
		{"ordered overlapping expressions with lookahead", "    proxies: [DIRECT]\n    include-all-proxies: true\n    filter: '^Z(?=ulu ·$)`^[AZ]`.*'\n", []string{"DIRECT", "Zulu ·", "Zulu", "Alpha", "Another", "Static ·", "Static"}, false, nil},
		{"empty with reject", "    include-all-proxies: true\n    filter: '^Nothing$'\n    empty-fallback: REJECT\n", []string{"REJECT"}, false, nil},
		{"empty by default", "    include-all-proxies: true\n    filter: '^Nothing$'\n", []string{"COMPATIBLE"}, false, nil},
		{"empty locals with explicit provider", "    include-all-proxies: true\n    filter: '^Nothing$'\n    use: [Example]\n", nil, false, []string{"Example"}},
		{"include all implies providers", "    include-all: true\n    include-all-providers: false\n    filter: '^Nothing$'\n", nil, true, nil},
		{"include all providers without locals", "    include-all-proxies: true\n    include-all-providers: true\n    filter: '^Nothing$'\n", nil, true, nil},
		{"provider only", "    use: [Example]\n", nil, false, []string{"Example"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := apply(t, head+tc.fields, MihomoOptions{}, "Zulu", "Static", "Alpha", "Zulu")
			info, err := loadTemplate(out)
			if err != nil {
				t.Fatal(err)
			}
			g := info.groups[0]
			if !slices.Equal(g.Proxies, tc.want) || g.IncludeAll || g.IncludeAllProxies || g.IncludeAllProviders != tc.providers || !slices.Equal(g.Use, tc.use) {
				t.Fatalf("group = %+v; want members %q, include-all-providers %t, use %q", g, tc.want, tc.providers, tc.use)
			}
		})
	}
	t.Run("include all providers ignores use when provider map is empty", func(t *testing.T) {
		out, _ := apply(t, `proxy-groups:
  - name: Pick
    type: select
    include-all: true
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
  include-all-proxies: true
  proxies: &shared [DIRECT] # shared list
x-group: &aliased
  <<: *default
  name: Aliased
proxy-groups:
  - *aliased
  - &original
    <<: *default
    name: Changed
    include-all: &flag true
    proxies: &list
      - &member REJECT # anchored member
  - name: Outside
    type: select
    proxies: *list
  - name: Inherited
    <<: *default
    include-all-proxies: false
x-copy: *original
x-flag: *flag
x-member: *member
`
		out, _ := apply(t, text, MihomoOptions{}, "Zulu", "Alpha")
		if err := CheckMihomoTemplate(out, false); err != nil {
			t.Fatalf("changed output does not pass validation: %v\n%s", err, out)
		}
		var d struct {
			Groups []tplGroup `yaml:"proxy-groups"`
			Alias  tplGroup   `yaml:"x-group"`
			Copy   tplGroup   `yaml:"x-copy"`
			Flag   bool       `yaml:"x-flag"`
			Member string     `yaml:"x-member"`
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
		if !d.Alias.IncludeAllProxies || !slices.Equal(d.Alias.Proxies, []string{"DIRECT"}) || !d.Copy.IncludeAll || !d.Copy.IncludeAllProxies || !slices.Equal(d.Copy.Proxies, []string{"REJECT"}) || !d.Flag || d.Member != "REJECT" {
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
x-include-key: &include-key include-all-proxies
*groups-key:
  - name: Pick
    type: select
    *include-key: true
    *proxies-key: [DIRECT]
`
		out, _ := apply(t, text, MihomoOptions{}, "Zulu", "Alpha")
		info, err := loadTemplate(out)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.groups[0]; got.IncludeAllProxies || !slices.Equal(got.Proxies, []string{"DIRECT", "Zulu", "Alpha"}) {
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
		const text = head + "    include-all-proxies: true\n    filter: '.*`(private-pattern'\n"
		out, err := ApplyMihomoTemplate(text, []MihomoServer{serverNode(t, "private-node")}, MihomoOptions{})
		if len(out) != 0 || err == nil || !strings.Contains(err.Error(), "invalid filter") || strings.Contains(err.Error(), "private-") {
			t.Fatalf("output = %q, error = %v", out, err)
		}
		if err := CheckMihomoTemplate(text, false); err == nil || !strings.Contains(err.Error(), "invalid filter") {
			t.Fatalf("save validation error = %v", err)
		}
	})
	t.Run("expired filter budget", func(t *testing.T) {
		f := mihomoGroupFilters{
			compiled: map[string]*regexp2.Regexp{".*": regexp2.MustCompile(".*", regexp2.None)},
			deadline: time.Now().Add(-time.Second),
		}
		got, err := f.orderedMembers(tplGroup{Filter: ".*", Proxies: []string{"DIRECT"}}, []string{"Zulu"}, nil)
		if got != nil || !errors.Is(err, errMihomoFilterBudget) {
			t.Fatalf("members = %q, error = %v", got, err)
		}
	})
}
