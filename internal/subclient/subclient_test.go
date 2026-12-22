package subclient

import (
	"net/http"
	"strings"
	"testing"
)

func TestCanonHWID(t *testing.T) {
	for in, want := range map[string]string{
		"0f8fad5b-d9cb-469f-a165-70867728950e":  "0f8fad5bd9cb469fa16570867728950e", // dashes go
		"0F8FAD5B-D9CB-469F-A165-70867728950E":  "0f8fad5bd9cb469fa16570867728950e", // case goes
		"  0f8fad5bd9cb469fa16570867728950e \t": "0f8fad5bd9cb469fa16570867728950e",
		"abcdefghij":                            "abcdefghij", // 10 characters is the least
		"AbC=-123456789":                        "abc=123456789",
		strings.Repeat("a", 64):                 strings.Repeat("a", 64),
		"":                                      "",
		"abcdefghi":                             "", // 9
		strings.Repeat("a", 65):                 "", // 65
		"0f8fad5b d9cb469fa165":                 "", // a space inside
		"0f8fad5b_d9cb469fa165":                 "",
		"0f8fad5b+d9cb469fa165":                 "",
		"0f8fadé5bd9cb469fa165":                 "",
		"----------":                            "", // nothing but dashes
	} {
		if got := CanonHWID(in); got != want {
			t.Errorf("CanonHWID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAcceptsGzip(t *testing.T) {
	for in, want := range map[string]bool{
		"": false, "gzip": true, "GZIP": true, "deflate, gzip;q=0.5": true, "br, gzip, deflate": true, "gzip;q=0": false, "gzip; q=0": false,
		"identity": false, "x-gzip": false, "gzip;q=0.0": false, " gzip , br": true,
	} {
		r, _ := http.NewRequest("GET", "/", nil)
		r.Header.Set("Accept-Encoding", in)
		if AcceptsGzip(r) != want {
			t.Errorf("%q: %v", in, !want)
		}
	}
}

// ?format= picks a JSON format whatever the rules chose, except a decoy, and nothing else.
func TestParam(t *testing.T) {
	for _, c := range []struct {
		query    string
		in, want Kind
	}{
		{"", Page, Page},
		{"format=xray-json", List, XrayJSON},
		{"format=sing-box", Page, SingBox},
		{"format=xray-json", Decoy, Decoy},
		{"format=mihomo", List, List},
		{"other=1", Mihomo, Mihomo},
	} {
		r, _ := http.NewRequest("GET", "/?"+c.query, nil)
		if got := Param(r, c.in); got != c.want {
			t.Errorf("Param(%q, %d) = %d, want %d", c.query, c.in, got, c.want)
		}
	}
}

type rule string

func (r rule) GetUaContains() string { return string(r) }

func TestMatch(t *testing.T) {
	rules := []rule{"", "Happ", "happ/3"} // an empty rule is none, the first match wins
	for ua, want := range map[string]int{"HAPP/3.1": 1, "curl/8": -1, "": -1} {
		if got := Match(rules, ua); got != want {
			t.Errorf("Match(%q) = %d, want %d", ua, got, want)
		}
	}
}
