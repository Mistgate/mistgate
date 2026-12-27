package plugin

import "testing"

func TestNameUnder(t *testing.T) {
	for _, c := range []struct {
		name, domain   string
		under, overlap bool
	}{
		{"example.com", "example.com", true, true},
		{"A.Example.com.", "example.com", true, true},
		{"example.com", "a.example.com", false, true},
		{"xexample.com", "example.com", false, false},
		{"example.com", "xexample.com", false, false},
		{"", "example.com", false, false},
		{"example.com", "", false, false},
	} {
		if got := NameUnder(c.name, c.domain); got != c.under {
			t.Errorf("NameUnder(%q, %q) = %v", c.name, c.domain, got)
		}
		if got := NamesOverlap(c.name, c.domain); got != c.overlap {
			t.Errorf("NamesOverlap(%q, %q) = %v", c.name, c.domain, got)
		}
	}
}
