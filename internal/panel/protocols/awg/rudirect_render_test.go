package awg

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/dnsdefaults"
	"github.com/mistgate/mistgate/internal/plugin"
)

func ruDirectFragment(t *testing.T, s Settings, f plugin.ClientFormat, direct bool) plugin.Fragment {
	t.Helper()
	in := renderInput(t, s, f)
	in.RUDirect = direct
	frag, ok := New().Render(in)
	if !ok {
		t.Fatalf("Render(%s) refused", f)
	}
	return frag
}

func confLine(conf, key string) string {
	for _, l := range strings.Split(conf, "\n") {
		if k, v, ok := strings.Cut(l, " = "); ok && k == key {
			return v
		}
	}
	return ""
}

func TestRUDirectConfGolden(t *testing.T) {
	golden(t, "awg31.rudirect.conf", ruDirectFragment(t, fixture31(), plugin.FormatAWGConf, true).Data)
	conf := string(ruDirectFragment(t, fixture31(), plugin.FormatAWGConf, true).Data)
	if strings.Contains(confLine(conf, "Address"), ":") || strings.Contains(confLine(conf, "AllowedIPs"), ":") {
		t.Errorf("no IPv6 in the key: Address %q", confLine(conf, "Address"))
	}
	// everything but the two lines is the ordinary key
	plain := strings.Split(string(ruDirectFragment(t, fixture31(), plugin.FormatAWGConf, false).Data), "\n")
	for i, l := range strings.Split(conf, "\n") {
		if k, _, _ := strings.Cut(l, " = "); k != "Address" && k != "AllowedIPs" && l != plain[i] {
			t.Errorf("line %d differs: %q vs %q", i, l, plain[i])
		}
	}
}

// The vpn:// key holds the same list as its config text; the rest of last_config is the ordinary key's.
func TestRUDirectVpnKeyGolden(t *testing.T) {
	_, last, _ := decodeKey(t, ruDirectFragment(t, fixture31(), plugin.FormatAmneziaVPN, true))
	conf := string(ruDirectFragment(t, fixture31(), plugin.FormatAWGConf, true).Data)
	if last["config"] != conf {
		t.Error("config of the vpn:// key differs from the .conf")
	}
	var allowed []string
	for _, v := range last["allowed_ips"].([]any) {
		allowed = append(allowed, v.(string))
	}
	if strings.Join(allowed, ", ") != confLine(conf, "AllowedIPs") || len(allowed) != len(RUDirectAllowedIPs()) {
		t.Errorf("allowed_ips (%d entries) differ from the AllowedIPs of the config", len(allowed))
	}
	delete(last, "config")
	delete(last, "allowed_ips")
	js, err := json.MarshalIndent(last, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "awg31.rudirect.vpn.json", append(js, '\n'))
}

// The flag reaches only the two formats of the key; the Mihomo proxy keeps the whole route list and the address as they were.
func TestRUDirectLeavesOtherFormatsAlone(t *testing.T) {
	for _, f := range []plugin.ClientFormat{plugin.FormatMihomo, plugin.FormatMistgate} {
		in := renderInput(t, fixture31(), f)
		in.Capabilities = []string{"awg=3.1"}
		a, ok1 := New().Render(in)
		in.RUDirect = true
		b, ok2 := New().Render(in)
		if !ok1 || !ok2 || string(a.Data) != string(b.Data) {
			t.Errorf("%s changes with RUDirect", f)
		}
	}
}

func TestRUDirectDNS(t *testing.T) {
	for _, tc := range []struct{ pair, want [2]string }{ // want: in the "Russian services direct" key
		{[2]string{"77.88.8.8", "77.88.8.1"}, [2]string{fallbackDNS1, fallbackDNS2}},
		{[2]string{"77.88.8.8", "9.9.9.9"}, [2]string{"9.9.9.9", "9.9.9.9"}},
		{[2]string{"9.9.9.9", "77.88.8.8"}, [2]string{"9.9.9.9", "9.9.9.9"}},
		{[2]string{"9.9.9.9", "149.112.112.112"}, [2]string{"9.9.9.9", "149.112.112.112"}},
		// The node's own resolver, with and without ad blocking: a public server next to it would answer past it.
		{[2]string{dnsdefaults.NodeResolverBlock, dnsdefaults.NodeResolverBlock}, [2]string{dnsdefaults.NodeResolverBlock, dnsdefaults.NodeResolverBlock}},
		{[2]string{dnsdefaults.NodeResolver, dnsdefaults.NodeResolver}, [2]string{dnsdefaults.NodeResolver, dnsdefaults.NodeResolver}},
	} {
		pair := tc.pair
		for _, direct := range []bool{false, true} {
			in := renderInput(t, fixture31(), plugin.FormatAWGConf)
			in.RUDirect = direct
			in.DNS = pair[:]
			frag, ok := New().Render(in)
			if !ok {
				t.Fatal("render failed")
			}
			got := strings.Split(confLine(string(frag.Data), "DNS"), ", ")
			if !direct {
				if got[0] != pair[0] || got[1] != pair[1] {
					t.Errorf("plain DNS = %v", got)
				}
				continue
			}
			in.Format = plugin.FormatAmneziaVPN
			vpn, ok := New().Render(in)
			if !ok {
				t.Fatal("vpn render failed")
			}
			doc, _, _ := decodeKey(t, vpn)
			if doc["dns1"] != got[0] || doc["dns2"] != got[1] {
				t.Errorf("vpn DNS = %v, %v; conf DNS = %v", doc["dns1"], doc["dns2"], got)
			}
			if got[0] != tc.want[0] || got[1] != tc.want[1] {
				t.Errorf("DNS of %v = %v, want %v", pair, got, tc.want)
			}
			for _, ip := range got {
				a := netip.MustParseAddr(ip)
				covered := false
				for _, prefix := range RUDirectAllowedIPs() {
					if netip.MustParsePrefix(prefix).Contains(a) {
						covered = true
						break
					}
				}
				if !covered {
					t.Errorf("DNS %s outside AllowedIPs", ip)
				}
			}
		}
	}
}
