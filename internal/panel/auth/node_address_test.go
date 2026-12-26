package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
		"a token of the MCP":                {with(Principal{Token: true, Channel: ChannelMCP}), true},
		"the assistant of the signed-in":    {with(Principal{Token: true, Channel: ChannelMCP, Assistant: true}), true},
		"the assistant channel":             {with(Principal{Token: true, Channel: ChannelAssistant}), true},
		"the MCP layer asks itself":         {WithNodeAddresses(with(Principal{Token: true, Channel: ChannelMCP})), false},
		"the same ask over the API":         {WithNodeAddresses(with(Principal{Token: true, Channel: ChannelAPI})), true},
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
	ctx := context.Background()
	HideNode(ctx, n)
	if !n.Ipv6.EntryOn || n.Address != "" || !n.AddressHidden || n.Ipv6.Entry != "" || n.Ipv6.Src != "" || len(n.Ipv6.Addresses) != 0 || n.Ipv6.LastCheck.Address != "" {
		t.Errorf("node after HideNode: %+v", n)
	}
	if !n.Ipv6.EntrySupported || !n.Ipv6.LastCheck.Passed || n.Ipv6.LastCheck.Sender != "nl1" {
		t.Errorf("HideNode cut more than the addresses: %+v", n.Ipv6)
	}
	HideNode(ctx, &adminv1.Node{}) // a node without an IPv6 document

	in := &adminv1.Inbound{CertPinSha256: "PINPINPIN", TlsServerName: "DE1.Example.org", LastError: "listen 203.0.113.5:443: bind failed", Port: 443,
		Http3Error: "listen udp 203.0.113.5:443: bind failed"}
	HideInbound(ctx, in, "de1.example.org")
	if in.CertPinSha256 != "" || in.TlsServerName != "" || !in.AddressHidden || in.Port != 443 || strings.Contains(in.LastError+in.Http3Error, "203.0.113.5") {
		t.Errorf("inbound after HideInbound: %+v", in)
	}
	other := &adminv1.Inbound{CertPinSha256: "PIN", TlsServerName: "www.microsoft.com"}
	HideInbound(ctx, other, "de1.example.org")
	if other.TlsServerName != "www.microsoft.com" || other.CertPinSha256 != "" {
		t.Errorf("a server name that is not the node's address: %+v", other)
	}
}

func TestHideTextsAndParams(t *testing.T) {
	r := &adminv1.CheckResult{ExitIp: "198.51.100.7", ExitCountry: "DE", ErrorDetail: "exit 203.0.113.8 via 2001:db8::1", LatencyMs: 9}
	ctx := context.Background()
	HideCheckResult(ctx, r)
	if r.ExitIp != "" || !r.AddressHidden || r.ExitCountry != "DE" || r.LatencyMs != 9 || strings.Contains(r.ErrorDetail, "203.0.113.8") || strings.Contains(r.ErrorDetail, "2001:db8::1") {
		t.Errorf("check result: %+v", r)
	}
	HideCheckResult(ctx, nil)

	it := &adminv1.DoctorItem{Detail: "src 2001:db8::7", Params: map[string]string{"addrs": "2001:db8::7,2001:db8::8", "src": "2001:db8::7", "iface": "eth0", "note": "peer 198.51.100.7"}}
	HideDoctorItem(ctx, it)
	if _, ok := it.Params["addrs"]; ok || it.Params["src"] != "" || it.Params["iface"] != "eth0" || !it.AddressHidden ||
		strings.Contains(it.Params["note"], "198.51.100.7") || strings.Contains(it.Detail, "2001:db8::7") {
		t.Errorf("doctor item: %+v", it)
	}

	orig := map[string]string{"error": "dial 198.51.100.7:443"}
	got := HideParams(ctx, orig)
	if strings.Contains(got["error"], "198.51.100.7") || !strings.Contains(orig["error"], "198.51.100.7") {
		t.Errorf("HideParams = %v, original %v", got, orig)
	}
	if HideParams(ctx, nil) != nil {
		t.Error("HideParams(nil) is not nil")
	}

	if got := HideAuditParams(ctx, `{"node":"de1","address":"2001:db8::7","by":"nl1","nested":{"addr":"x","keep":1},"id":12345678901234567890}`); strings.Contains(got, "address") || strings.Contains(got, `"addr"`) ||
		!strings.Contains(got, `"keep":1`) || !strings.Contains(got, "12345678901234567890") || !strings.Contains(got, `"node":"de1"`) {
		t.Errorf("HideAuditParams = %s", got)
	}
	for _, raw := range []string{``, `{}`, `not json`, `{"node":"de1","id":12345678901234567890}`} {
		if got := HideAuditParams(ctx, raw); got != raw {
			t.Errorf("HideAuditParams(%q) = %q, want it unchanged", raw, got)
		}
	}
}

// The exact addresses of the nodes (host names) are cut from every text and parameter, not only what is written as an IP address.
func TestCutMessageCutsNodeNames(t *testing.T) {
	names := &nodeNames{load: func() ([]string, error) { return []string{"de1.vpn.example.org"}, nil }}
	ctx := context.WithValue(context.Background(), nodeNamesKey{}, names)
	alert := &adminv1.Alert{Params: map[string]string{"server_name": "DE1.vpn.example.org", "days": "9"}}
	CutMessage(ctx, alert)
	if alert.Params["server_name"] != "<host>" || alert.Params["days"] != "9" {
		t.Errorf("alert params: %v", alert.Params)
	}
	in := &adminv1.Inbound{LastError: "tls: lookup de1.vpn.example.org on 203.0.113.9:53 failed", Port: 443}
	CutMessage(ctx, in)
	if in.LastError != "tls: lookup <host> on <ip>:port failed" || in.Port != 443 {
		t.Errorf("inbound: %+v", in)
	}
	list := &adminv1.ListProfilesResponse{Profiles: []*adminv1.ProfileSummary{{Warnings: []*adminv1.StatusReason{{Code: "inbound_failed", Params: map[string]string{"error": "dial de1.vpn.example.org:443"}}}}}}
	CutMessage(ctx, list)
	if got := list.Profiles[0].Warnings[0].Params["error"]; got != "dial <host>:443" {
		t.Errorf("nested warning: %q", got)
	}
	// a name that could not be read cuts the whole text
	failed := context.WithValue(context.Background(), nodeNamesKey{}, &nodeNames{load: func() ([]string, error) { return nil, context.Canceled }})
	if got := CutText(failed, "any text"); got != "<host>" {
		t.Errorf("failed read: %q", got)
	}
	if got := CutText(failed, ""); got != "" {
		t.Errorf("failed read of nothing: %q", got)
	}
}

func TestCutNamesBoundaries(t *testing.T) {
	names := []string{"nl1", "example.com", "203.0.113.4", "2001:db8::1"}
	for in, want := range map[string]string{
		"dial nl1:443":                       "dial <host>:443",
		"NL1 is down":                        "<host> is down",
		"snl12 and nl1.other.org":            "snl12 and nl1.other.org",
		"see sub.example.com now":            "see <host> now",
		"mail admin@example.com.":            "mail admin@<host>.",
		"example.community my-example.com":   "example.community my-example.com",
		"to 203.0.113.4, from 1203.0.113.4":  "to <host>, from 1203.0.113.4",
		"203.0.113.45":                       "203.0.113.45",
		"203.0.113.4.sslip.io":               "<host>.sslip.io",
		"203.0.113.4.5":                      "203.0.113.4.5",
		"at 2001:DB8:0:0:0:0:0:1 up":         "at <host> up",
		"[2001:db8::1]:443 and 2001:db8::12": "[<host>]:443 and 2001:db8::12",
	} {
		if got := cutNames(in, names); got != want {
			t.Errorf("cutNames(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFilterCutsAnswersAndErrors(t *testing.T) {
	n := &nodeNames{load: func() ([]string, error) { return []string{"203.0.113.9", "de1.example.org"}, nil }}
	ctx := context.WithValue(context.Background(), nodeNamesKey{}, n)
	// a Connect error: the message is cut, a detail that names an address is dropped, another stays
	detail := func(s string) map[string]any {
		return map[string]any{"type": "x", "value": base64.RawStdEncoding.EncodeToString([]byte(s))}
	}
	e := map[string]any{"code": "invalid_argument", "message": "acme_needs_domain: address=203.0.113.9&node=n", "details": []any{detail("at 203.0.113.9"), detail("fine")}}
	raw, _ := json.Marshal(e)
	out, ok := cleanAnswer(ctx, "/x.Y/Z", 400, "application/json", "", raw)
	if !ok || strings.Contains(string(out), "203.0.113.9") || !strings.Contains(string(out), "address=<host>&node=n") {
		t.Fatalf("error not cut: %v %s", ok, out)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil || len(got["details"].([]any)) != 1 {
		t.Fatalf("details: %v %s", err, out)
	}
	// an answer of a kind it cannot read is not let through
	if _, ok := cleanAnswer(ctx, "/x.Y/Z", 200, "application/octet-stream", "", []byte("203.0.113.9")); ok {
		t.Fatal("an unknown content type went through")
	}
	// plain JSON: a key and a nested value
	out, _ = cleanAnswer(ctx, "/x.Y/Z", 200, "application/json", "", []byte(`{"a":{"de1.example.org":["x de1.example.org y"]},"n":1}`))
	if strings.Contains(string(out), `y"`) && strings.Contains(string(out), "x de1.example.org y") || !strings.Contains(string(out), `"de1.example.org":`) || !strings.Contains(string(out), `"n":1`) {
		t.Fatalf("json: %s", out)
	}
}

// A one-word name that a server gives itself is not an address: the keys and the words of an answer stay whole.
func TestOneWordAddressIsCutButKeysStay(t *testing.T) {
	// The list holds what the store gives: the owner's addresses as they are (one word too) and only dotted names a server calls itself.
	n := &nodeNames{load: func() ([]string, error) { return []string{"vpn1", "203.0.113.9"}, nil }}
	ctx := context.WithValue(context.Background(), nodeNamesKey{}, n)
	in := `{"node":{"id":"nod_a","os":"Ubuntu 22.04","addr":"203.0.113.9"}}`
	out, ok := cleanAnswer(ctx, "/x.Y/Z", 200, "application/json", "", []byte(in))
	if !ok || string(out) != `{"node":{"addr":"<host>","id":"nod_a","os":"Ubuntu 22.04"}}` {
		t.Fatalf("%v %s", ok, out)
	}
	if got := CutText(ctx, "dial vpn1:443 on node vpn12"); got != "dial <host>:443 on node vpn12" {
		t.Fatalf("text: %s", got)
	}
}
