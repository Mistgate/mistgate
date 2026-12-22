package enginever

import (
	"os"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
)

// The numbers the panel shows are the ones in go.mod (that Hysteria is really built from that version is internal/vendorcheck's test).
func TestConstantsAreWhatGoModBuilds(t *testing.T) {
	raw, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	mod, err := modfile.ParseLax("go.mod", raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	built := map[string]string{}
	for _, r := range mod.Require {
		built[r.Mod.Path] = r.Mod.Version
	}
	for path, want := range map[string]string{"github.com/apernet/hysteria/core/v2": Hysteria, "github.com/amnezia-vpn/amneziawg-go/v3": AmneziaWG} {
		if built[path] != want {
			t.Errorf("go.mod builds %s %s, the panel would show %s: change the constant", path, built[path], want)
		}
	}
}

func TestParse(t *testing.T) {
	for _, c := range []struct {
		protocol, line string
		want           Version
	}{
		{"hysteria2", "hysteria core v2.14.1", Version{Version: "2.14.1"}},
		{"vless", "xray-core v26.11.9", Version{Version: "26.11.9"}},
		{"awg", "amneziawg-go v3.1.20261116", Version{Version: "3.1.20261116"}},
		{"awg", "amneziawg kernel module, genl v3, maxattr 34", Version{Kernel: true}},
		{"awg", "amneziawg (backend chosen at the first inbound)", Version{}},
		{"awg", "amneziawg (no backend)", Version{}},
		{"mist", "Mist v1.0.0-rc.1 build 2026-12-22", Version{Version: "1.0.0-rc.1", Build: "2026-12-22"}},
		{"mist", "Mist v2.1.0", Version{Version: "2.1.0"}},
		{"mist", "Mist v1 (experimental)", Version{}},
		{"dnstunnel", "MasterDnsVPN b996849 + mistgate", Version{Build: "b996849"}},
		{"resolver", "mistgate-dns v0.1.5", Version{Version: "0.1.5"}},
		// the number is golang.org/x/net's, and go-mtproto's is a constant nobody changes
		{"trusttunnel", "TrustTunnel h2/h3, v0.64.0", Version{}},
		{"mtproto", "go-mtproto 0.2", Version{}},
		// a node says what it likes
		{"hysteria2", "", Version{}},
		{"hysteria2", "hysteria core v2.14.1; rm", Version{}},
		{"hysteria2", "hysteria core v2.14.1\n", Version{}},
		{"hysteria2", "hysteria core v2.14." + strings.Repeat("1", 60), Version{}},
		{"hysteria2", "hysteria core v2.14.1-<b>", Version{}},
		{"hysteria2", "xray-core v26.11.9", Version{}},
		{"mist", "Mist v1.0.0 build 2026-13-45", Version{}},
		{"mist", "Mist v1.0.0-<b> build 2026-12-22", Version{}},
		{"dnstunnel", "MasterDnsVPN not-a-commit + mistgate", Version{}},
		{"dnstunnel", "MasterDnsVPN b996849", Version{}},
		{"awg", "amneziawg kernel module is not loaded", Version{}},
		{"tomorrow", "tomorrow v1.0.0", Version{}},
	} {
		if got := Parse(c.protocol, c.line); got != c.want {
			t.Errorf("Parse(%q, %q) = %+v, want %+v", c.protocol, c.line, got, c.want)
		}
	}
}

func TestCompareIsByNumberNotByText(t *testing.T) {
	if Compare("2.9.0", "2.14.1") >= 0 || Compare("26.11.9", "26.3.27") <= 0 || Compare("1.0.0-rc.2", "1.0.0") >= 0 || Compare("2.14.1", "2.14.1") != 0 {
		t.Fatal("versions are ordered as text")
	}
}
