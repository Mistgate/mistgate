package auth

import (
	"context"
	"strings"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

func TestHidesNodeAddresses(t *testing.T) {
	with := func(p Principal) context.Context { return context.WithValue(context.Background(), principalKey{}, p) }
	for name, tc := range map[string]struct {
		ctx  context.Context
		want bool
	}{
		"the owner's session":               {context.Background(), false},
		"a token over the API":              {with(Principal{Token: true, Channel: ChannelAPI}), true},
		"a token, any profile":              {with(Principal{Token: true, Profile: "admin", Channel: ChannelAPI}), true},
		"a token with no channel set":       {with(Principal{Token: true}), true},
		"a token the owner allowed":         {with(Principal{Token: true, Channel: ChannelAPI, AllowNodeAddresses: true}), false},
		"a token of the in-process MCP":     {with(Principal{Token: true, Channel: ChannelMCP}), false},
		"the assistant of the signed-in":    {with(Principal{Token: true, Channel: ChannelMCP, Assistant: true}), false},
		"the assistant channel":             {with(Principal{Token: true, Channel: ChannelAssistant}), false},
		"a bulk permission is not this one": {with(Principal{Token: true, Channel: ChannelAPI, AllowBulkUserChanges: true}), true},
	} {
		if got := HidesNodeAddresses(tc.ctx); got != tc.want {
			t.Errorf("%s: HidesNodeAddresses = %v, want %v", name, got, tc.want)
		}
	}
}

func TestHidesInboundAddresses(t *testing.T) {
	with := func(p Principal) context.Context { return context.WithValue(context.Background(), principalKey{}, p) }
	for name, tc := range map[string]struct {
		ctx  context.Context
		want bool
	}{
		"the owner's session":       {context.Background(), false},
		"a token over the API":      {with(Principal{Token: true, Channel: ChannelAPI}), true},
		"a token of the MCP":        {with(Principal{Token: true, Channel: ChannelMCP}), true},
		"the assistant":             {with(Principal{Token: true, Channel: ChannelMCP, Assistant: true}), true},
		"a token the owner allowed": {with(Principal{Token: true, Channel: ChannelMCP, AllowNodeAddresses: true}), false},
	} {
		if got := HidesInboundAddresses(tc.ctx); got != tc.want {
			t.Errorf("%s: HidesInboundAddresses = %v, want %v", name, got, tc.want)
		}
	}
}

func TestHideNodeAndInbound(t *testing.T) {
	n := &adminv1.Node{Address: "198.51.100.7", Ipv6: &adminv1.NodeIpv6{
		Entry: "2001:db8::7", Src: "2001:db8::8", EntrySupported: true, UnavailableReason: "",
		Addresses: []*adminv1.Ipv6Address{{Address: "2001:db8::7", PrefixLen: 64}},
		LastCheck: &adminv1.CheckIpv6Response{Address: "2001:db8::7", Passed: true, Sender: "nl1"},
	}}
	HideNode(n)
	if n.Address != "" || !n.AddressHidden || n.Ipv6.Entry != "" || n.Ipv6.Src != "" || len(n.Ipv6.Addresses) != 0 || n.Ipv6.LastCheck.Address != "" {
		t.Errorf("node after HideNode: %+v", n)
	}
	if !n.Ipv6.EntrySupported || !n.Ipv6.LastCheck.Passed || n.Ipv6.LastCheck.Sender != "nl1" {
		t.Errorf("HideNode cut more than the addresses: %+v", n.Ipv6)
	}
	HideNode(&adminv1.Node{}) // a node without an IPv6 document

	in := &adminv1.Inbound{CertPinSha256: "PINPINPIN", TlsServerName: "DE1.Example.org", LastError: "listen 203.0.113.5:443: bind failed", Port: 443}
	HideInbound(in, "de1.example.org")
	if in.CertPinSha256 != "" || in.TlsServerName != "" || !in.AddressHidden || in.Port != 443 || strings.Contains(in.LastError, "203.0.113.5") {
		t.Errorf("inbound after HideInbound: %+v", in)
	}
	other := &adminv1.Inbound{CertPinSha256: "PIN", TlsServerName: "www.microsoft.com"}
	HideInbound(other, "de1.example.org")
	if other.TlsServerName != "www.microsoft.com" || other.CertPinSha256 != "" {
		t.Errorf("a server name that is not the node's address: %+v", other)
	}
}

func TestHideTextsAndParams(t *testing.T) {
	r := &adminv1.CheckResult{ExitIp: "198.51.100.7", ExitCountry: "DE", ErrorDetail: "exit 203.0.113.8 via 2001:db8::1", LatencyMs: 9}
	HideCheckResult(r)
	if r.ExitIp != "" || !r.AddressHidden || r.ExitCountry != "DE" || r.LatencyMs != 9 || strings.Contains(r.ErrorDetail, "203.0.113.8") || strings.Contains(r.ErrorDetail, "2001:db8::1") {
		t.Errorf("check result: %+v", r)
	}
	HideCheckResult(nil)

	it := &adminv1.DoctorItem{Detail: "src 2001:db8::7", Params: map[string]string{"addrs": "2001:db8::7,2001:db8::8", "src": "2001:db8::7", "iface": "eth0", "note": "peer 198.51.100.7"}}
	HideDoctorItem(it)
	if _, ok := it.Params["addrs"]; ok || it.Params["src"] != "" || it.Params["iface"] != "eth0" || !it.AddressHidden ||
		strings.Contains(it.Params["note"], "198.51.100.7") || strings.Contains(it.Detail, "2001:db8::7") {
		t.Errorf("doctor item: %+v", it)
	}

	orig := map[string]string{"error": "dial 198.51.100.7:443"}
	got := HideParams(orig)
	if strings.Contains(got["error"], "198.51.100.7") || !strings.Contains(orig["error"], "198.51.100.7") {
		t.Errorf("HideParams = %v, original %v", got, orig)
	}
	if HideParams(nil) != nil {
		t.Error("HideParams(nil) is not nil")
	}

	if got := HideAuditParams(`{"node":"de1","address":"2001:db8::7","by":"nl1","nested":{"addr":"x","keep":1},"id":12345678901234567890}`); strings.Contains(got, "address") || strings.Contains(got, `"addr"`) ||
		!strings.Contains(got, `"keep":1`) || !strings.Contains(got, "12345678901234567890") || !strings.Contains(got, `"node":"de1"`) {
		t.Errorf("HideAuditParams = %s", got)
	}
	for _, raw := range []string{``, `{}`, `not json`, `{"node":"de1","id":12345678901234567890}`} {
		if got := HideAuditParams(raw); got != raw {
			t.Errorf("HideAuditParams(%q) = %q, want it unchanged", raw, got)
		}
	}
}
