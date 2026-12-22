//go:build !js

package adblock

import (
	"bytes"
	"compress/gzip"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// names builds one list from the sources and returns its lines without the comments.
func names(t *testing.T, own []string, sources ...string) []string {
	t.Helper()
	var lists []*List
	for _, s := range sources {
		lists = append(lists, mustRead(t, "test", s))
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSuffix(unpack(t, mustBuild(t, lists, own)), "\n"), "\n") {
		if !strings.HasPrefix(line, "#") {
			got = append(got, line)
		}
	}
	return got
}

func mustRead(t *testing.T, source, text string) *List {
	t.Helper()
	l, err := read(source, strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func mustBuild(t *testing.T, lists []*List, own []string) []byte {
	t.Helper()
	b, err := Build(lists, own)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func unpack(t *testing.T, b []byte) string {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if !z.ModTime.IsZero() || z.Name != "" {
		t.Errorf("gzip header carries time %v and name %q", z.ModTime, z.Name)
	}
	text, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestRules(t *testing.T) {
	long := strings.Repeat("a", 63)
	for _, c := range []struct {
		line    string
		want    []string // what the line adds to the built list
		skipped int
	}{
		{line: "||ads.example^", want: []string{"ads.example"}},
		{line: "||ads.example^|", want: []string{"ads.example"}},
		{line: "||ADS.Example^", want: []string{"ads.example"}},
		{line: "  ||ads.example^\r", want: []string{"ads.example"}},
		{line: "\ufeff||ads.example^", want: []string{"ads.example"}},
		{line: "||ads.example^$important", want: []string{"ads.example"}},
		{line: "||ad_1.r1---x.example^", want: []string{"ad_1.r1---x.example"}},
		{line: "||реклама.example^", want: []string{"xn--80aanufhx.example"}},
		{line: "||github.io^", want: []string{"github.io"}}, // the private section of the public suffix list
		{line: "||" + long + ".example^", want: []string{long + ".example"}},
		{line: "@@||ok.example^", want: []string{"@ok.example"}},
		{line: "@@||ok.example^|", want: []string{"@ok.example"}},
		{line: "@@|ok.example^|", want: []string{"@ok.example"}},
		{line: "@@||ok.example^$important", want: []string{"@ok.example"}},
		{line: ""},
		{line: "! comment"},
		{line: "# comment"},
		{line: "[Adblock Plus]"},

		{line: "|ads.example^|", skipped: 1},
		{line: "@@|ok.example^", skipped: 1},
		{line: "||ads.example", skipped: 1},
		{line: "||ads.example|", skipped: 1},
		{line: "||ads.^", skipped: 1},
		{line: "||.ads.example^", skipped: 1},
		{line: ".ads.example^", skipped: 1},
		{line: "||ads.", skipped: 1},
		{line: "ads.example", skipped: 1},
		{line: "0.0.0.0 ads.example", skipped: 1},
		{line: "||ads*.example^", skipped: 1},
		{line: "/banner[0-9]+/", skipped: 1},
		{line: "://ads.example^", skipped: 1},
		{line: "||ads.example^$third-party", skipped: 1},
		{line: "||ads.example^$important,dnstype=A", skipped: 1},
		{line: "||ads.example^$", skipped: 1},
		{line: "||ads.example/path^", skipped: 1},
		{line: "||ads.exa\x00mple^", skipped: 1},
		{line: "||192.0.2.1^", skipped: 1},
		{line: "||2001:db8::1^", skipped: 1},
		{line: "||a" + long + ".example^", skipped: 1},
		{line: "||" + strings.Repeat(long+".", 4) + "example^", skipped: 1},
		{line: "||" + strings.Repeat("a", 100_000) + "^", skipped: 1},
		// Too wide: one label, or a zone of the ICANN section.
		{line: "||com^", skipped: 1},
		{line: "||localdomain^", skipped: 1},
		{line: "||co.uk^", skipped: 1},
		{line: "||pl.ua^", skipped: 1},
		{line: "@@||co.uk^", skipped: 1},
	} {
		// The first line keeps the list from being empty and takes a BOM of the case to the middle of the file.
		first := "||keep.example^\n"
		text := first + c.line
		if strings.HasPrefix(c.line, "\ufeff") {
			text = c.line + "\n" + first
		}
		got := names(t, nil, text)
		want := append([]string{"keep.example"}, c.want...)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%.80q: got %q, want %q", c.line, got, want)
		}
		if n := mustRead(t, "test", text).Skipped; n != c.skipped {
			t.Errorf("%.80q: skipped %d, want %d", c.line, n, c.skipped)
		}
	}
}

func TestBadfilter(t *testing.T) {
	got := names(t, nil,
		"||keep.example^\n||gone.example^\n||also.example^$important\n@@||ok.example^\n@@||stays.example^\n||pl.ua^",
		"||gone.example^$badfilter\n||also.example^$important,badfilter\n@@||ok.example^$badfilter\n||stays.example^$badfilter\n||pl.ua^$badfilter")
	if want := []string{"keep.example", "@stays.example"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestParentsAndExceptions(t *testing.T) {
	// The child of a blocked name goes, the exception between the two stays: the node lets all of ok.example.test through.
	got := names(t, nil,
		"||ads.ok.example.test^\n@@||ok.example.test^\n||a.b.example.test^",
		"||example.test^\n||notexample.test^")
	if want := []string{"example.test", "notexample.test", "@ok.example.test"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestOwnNames(t *testing.T) {
	source := "||example.com^\n||ads.example.com^\n||node.example.org^\n||sub.node.example.org^\n" +
		"@@||node.example.net^\n||xn--80aanufhx.example^\n||other.example^"
	got := names(t, []string{"Panel.Example.COM.", "node.example.org", "node.example.net", "реклама.example", "192.0.2.1", ""}, source)
	// The parent rule of panel.example.com is gone, another name under that parent stays blocked, and no own name is
	// written, not even as an exception.
	want := []string{"ads.example.com", "other.example", "sub.node.example.org"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestFormatAndOrder(t *testing.T) {
	a := mustRead(t, "https://a.example/list", "||b.example^\n||a.example^\n@@||d.example^\n@@||c.example^")
	b := mustRead(t, "https://b.example/list", "||e.example^\n||a.example^")
	first := mustBuild(t, []*List{a, b}, nil)
	want := "# mistgate blocklist 1\n" +
		"# Built from these lists, each licensed under GPL-3.0:\n" +
		"# https://a.example/list\n" +
		"# https://b.example/list\n" +
		"a.example\nb.example\ne.example\n@c.example\n@d.example\n"
	if got := unpack(t, first); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	a = mustRead(t, "https://a.example/list", "@@||c.example^\r\n@@||d.example^\r\n||a.example^\r\n||b.example^\r\n")
	b = mustRead(t, "https://b.example/list", "||a.example^\n||e.example^")
	if !bytes.Equal(first, mustBuild(t, []*List{b, a}, nil)) {
		t.Error("the same rules in another order give other bytes")
	}
}

// filler is n rules that block n names.
func filler(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("||n" + strconv.Itoa(i) + ".example^\n")
	}
	return b.String()
}

func TestRefused(t *testing.T) {
	full := filler(minBlocking)
	l, err := Parse("test", strings.NewReader(full+"||a.example^$popup\n"))
	if err != nil {
		t.Fatal(err)
	}
	if l.Blocking != minBlocking || l.Skipped != 1 {
		t.Errorf("blocking %d, skipped %d", l.Blocking, l.Skipped)
	}
	for _, c := range []struct{ name, text, err string }{
		{"too few", filler(minBlocking - 1), "want at least"},
		{"a page instead of the list", "<!DOCTYPE html>\n<p>Not found</p>\n", "want at least"},
		{"too large", full + "!" + strings.Repeat("x", maxSource), "larger than"},
		{"canary", full + "||google.com^", "blocks google.com"},
		{"canary by its parent", full + "||githubusercontent.com^", "blocks raw.githubusercontent.com"},
		{"canary allowed elsewhere only", full + "||telegram.org^\n@@||web.telegram.org^", "blocks telegram.org"},
	} {
		if _, err := Parse("test", strings.NewReader(c.text)); err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: got %v, want %q", c.name, err, c.err)
		}
	}
	// An exception of the same source, on the name or above it, or a $badfilter, clears a canary as it does on a node.
	for _, ok := range []string{
		"||google.com^\n@@||google.com^",
		"||www.google.com^\n@@||google.com^",
		"||google.com^\n||google.com^$badfilter",
		"||safe.google.com^",
	} {
		if _, err := Parse("test", strings.NewReader(full+ok)); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
}

func TestBuildRefused(t *testing.T) {
	if _, err := Build(nil, nil); err == nil {
		t.Error("built a list from nothing")
	}
	// The second source takes back the exception the first one passed with.
	a := mustRead(t, "a", "||google.com^\n@@||google.com^")
	b := mustRead(t, "b", "@@||google.com^$badfilter")
	if _, err := Build([]*List{a, b}, nil); err == nil || !strings.Contains(err.Error(), "blocks google.com") {
		t.Errorf("canary: got %v", err)
	}

	big := &List{rules: make(map[rule]bool, maxNames+1)}
	for i := range maxNames {
		big.rules[rule{name: "n" + strconv.Itoa(i) + ".example"}] = true
	}
	if _, err := Build([]*List{big}, nil); err != nil {
		t.Errorf("%d names: %v", maxNames, err)
	}
	big.rules[rule{name: "one.example", allow: true}] = true
	if _, err := Build([]*List{big}, nil); err == nil {
		t.Errorf("built %d names", maxNames+1)
	}
}

func TestKeepOld(t *testing.T) {
	const day = 24 * time.Hour
	for _, c := range []struct {
		old, new int
		age      time.Duration
		keep     bool
	}{
		{200_000, 99_999, day, true},
		{200_000, 99_999, 7 * day, true},
		{200_000, 99_999, 7*day + time.Second, false},
		{200_000, 100_000, day, false}, // exactly half is not more than half
		{200_000, 300_000, day, false},
		{0, 100_000, day, false},
	} {
		if got := KeepOld(c.old, c.new, c.age); got != c.keep {
			t.Errorf("KeepOld(%d, %d, %v) = %v", c.old, c.new, c.age, got)
		}
	}
}
