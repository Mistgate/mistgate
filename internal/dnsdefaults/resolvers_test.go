package dnsdefaults

import (
	"net/netip"
	"reflect"
	"testing"
)

func TestForCountry(t *testing.T) {
	tests := []struct {
		country string
		want    []string
	}{
		{"RU", []string{"77.88.8.8", "77.88.8.1"}},
		{"ru", []string{"77.88.8.8", "77.88.8.1"}},
		{"CN", []string{"223.5.5.5", "119.29.29.29"}},
		{"cn", []string{"223.5.5.5", "119.29.29.29"}},
		{"DE", []string{"1.1.1.1", "8.8.8.8"}},
		{"", []string{"1.1.1.1", "8.8.8.8"}},
	}
	for _, tc := range tests {
		t.Run(tc.country, func(t *testing.T) {
			got := ForCountry(tc.country)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ForCountry(%q) = %v, want %v", tc.country, got, tc.want)
			}
			got[0] = "changed"
			if again := ForCountry(tc.country); !reflect.DeepEqual(again, tc.want) {
				t.Fatalf("ForCountry(%q) returned shared storage: %v", tc.country, again)
			}
		})
	}
}

func TestNodeResolverAddress(t *testing.T) {
	for _, s := range []string{NodeResolver, NodeResolverBlock} {
		addr, err := netip.ParseAddr(s)
		if err != nil || !netip.MustParsePrefix("192.0.2.0/24").Contains(addr) || !addr.Is4() {
			t.Errorf("the node resolver's address is %q", s)
		}
	}
	if NodeResolver == NodeResolverBlock {
		t.Error("one address for both")
	}
}
