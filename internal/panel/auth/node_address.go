package auth

import (
	"context"
	"encoding/json"
	"maps"
	"strings"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/logscrub"
)

// Node addresses and certificate pins are the owner's: an API token sees them only when the owner has allowed it for that token
// (api_token.allow_node_addresses, set by SetApiTokenNodeAddresses from the owner's session with a step-up). The handlers that
// build an answer with an address ask HidesNodeAddresses and, when it is true, leave the field empty and set address_hidden.
//
// The signed-in owner and the panel's own paths (rollouts, checks, the link to the nodes) are not tokens and read the address from
// the database as before. The in-process MCP channel is not cut either: the MCP tools turn the raw answer into their own views,
// which never carry an address (internal/panel/mcp), and a few of them need it to work (the IPv6 entry plan picks one).

// HidesNodeAddresses reports whether the answer to this call must leave node addresses and certificate pins out: the caller is an
// API token without the owner's permission, over the API channel. An unknown channel counts as the API.
func HidesNodeAddresses(ctx context.Context) bool {
	p := PrincipalFrom(ctx)
	return p.Token && !p.AllowNodeAddresses && p.Channel != ChannelMCP && p.Channel != ChannelAssistant
}

// HidesInboundAddresses is the same question for an inbound, whichever channel the token uses: the MCP views show the inbound's
// effective server name, which is the node's own address when no name is set, and nothing in MCP reads the certificate pin.
func HidesInboundAddresses(ctx context.Context) bool {
	p := PrincipalFrom(ctx)
	return p.Token && !p.AllowNodeAddresses
}

// HideNode empties the addresses of a node card: its address and its IPv6 addresses (the entry, the source, the list and the one
// the last check named).
func HideNode(n *adminv1.Node) {
	n.Address, n.AddressHidden = "", true
	if v := n.Ipv6; v != nil {
		v.Entry, v.Src, v.Addresses = "", "", nil
		if v.LastCheck != nil {
			v.LastCheck.Address = ""
		}
	}
}

// HideInbound empties what points at the node in an inbound: the certificate pin, the server name when it is the node's own address
// (the node's address stands in for it when no name is set), and addresses in the last error.
func HideInbound(in *adminv1.Inbound, nodeAddress string) {
	in.CertPinSha256, in.AddressHidden = "", true
	if nodeAddress != "" && strings.EqualFold(in.TlsServerName, nodeAddress) {
		in.TlsServerName = ""
	}
	in.LastError = logscrub.Addrs(in.LastError)
}

// HideCheckResult empties the exit address of a synthetic check and cuts addresses from its error detail.
func HideCheckResult(r *adminv1.CheckResult) {
	if r == nil {
		return
	}
	r.ExitIp, r.AddressHidden = "", true
	r.ErrorDetail = logscrub.Addrs(r.ErrorDetail)
}

// HideDoctorItem drops the node's IPv6 addresses from a doctor line (the ipv6 check reports "addrs" and "src") and cuts addresses
// from its text.
func HideDoctorItem(it *adminv1.DoctorItem) {
	it.AddressHidden = true
	it.Detail = logscrub.Addrs(it.Detail)
	it.Params = HideParams(it.Params)
	delete(it.Params, "addrs")
	delete(it.Params, "src")
}

// HideParams is the parameters of an event, an alert or a doctor line with addresses cut from every value. It returns a copy.
func HideParams(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := maps.Clone(m)
	for k, v := range out {
		out[k] = logscrub.Addrs(v)
	}
	return out
}

// HideAuditParams removes the address keys ("address", "addr") of an audit row's JSON parameters, at any depth, as the MCP audit
// view does. Parameters without one, or that are not JSON, come back as they were.
func HideAuditParams(raw string) string {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil || !dropAddress(v) {
		return raw
	}
	b, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return string(b)
}

// dropAddress deletes the address keys under v and reports whether it deleted any.
func dropAddress(v any) (dropped bool) {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range []string{"address", "addr"} {
			if _, ok := x[k]; ok {
				delete(x, k)
				dropped = true
			}
		}
		for _, e := range x {
			dropped = dropAddress(e) || dropped
		}
	case []any:
		for _, e := range x {
			dropped = dropAddress(e) || dropped
		}
	}
	return dropped
}
