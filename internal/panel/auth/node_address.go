package auth

import (
	"context"
	"encoding/json"
	"maps"
	"net/netip"
	"strconv"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/logscrub"
)

// Node addresses and certificate pins are the owner's: an API token sees them only when the owner has allowed it for that token
// (api_token.allow_node_addresses, set by SetApiTokenNodeAddresses from the owner's session with a step-up). The handlers that
// build an answer with an address ask HidesNodeAddresses and, when it is true, leave the field empty and set address_hidden.
//
// The signed-in owner and the panel's own paths (rollouts, checks, the link to the nodes) are not tokens and read the address from
// the database as before. The MCP channel is cut like the API: an agent over /mcp is a token, and what its tools show comes from
// the same answers. The two plans that need an address to work (the IPv6 entry, the subscription host's site name) and the
// password rotation of a server ask for it with WithNodeAddresses and show none of it, or only what the owner approves.

// HidesNodeAddresses reports whether the answer to this call must leave node addresses and certificate pins out: the caller is an
// API token (over the API, MCP or the assistant) without the owner's permission, and the MCP layer did not ask for them.
func HidesNodeAddresses(ctx context.Context) bool {
	p := PrincipalFrom(ctx)
	if !p.Token || p.AllowNodeAddresses {
		return false
	}
	return !(p.Channel == ChannelMCP && internalAddresses(ctx))
}

// HidesInboundAddresses is the same question for an inbound (the same rule since the MCP channel is cut too).
func HidesInboundAddresses(ctx context.Context) bool { return HidesNodeAddresses(ctx) }

type internalAddressesKey struct{}

// WithNodeAddresses lets the MCP layer's own in-process call read node addresses that a token without the permission may not: a
// plan that needs one to work reads it this way and never shows it. It counts only on the MCP channel and cannot come over HTTP.
func WithNodeAddresses(ctx context.Context) context.Context {
	return context.WithValue(ctx, internalAddressesKey{}, true)
}

func internalAddresses(ctx context.Context) bool {
	on, _ := ctx.Value(internalAddressesKey{}).(bool)
	return on
}

// nodeNamesKey holds the host names (and addresses) of the nodes for a token without the permission, read once per request on first
// use: logscrub.Addrs cuts what is written as an IP address, and the exact names are cut here. A failed read cuts the whole text.
type nodeNamesKey struct{}

type nodeNames struct {
	once  sync.Once
	load  func() ([]string, error)
	names []cutName
	ok    bool
}

func (n *nodeNames) get() ([]cutName, bool) {
	n.once.Do(func() {
		list, err := n.load()
		keep := list[:0:0]
		for _, a := range list {
			if addressLike(a) {
				keep = append(keep, a)
			}
		}
		n.names, n.ok = prepareNames(keep), err == nil
	})
	return n.names, n.ok
}

// withNodeNames puts the lazy reader of the node names into ctx for a token without the permission.
func (s *Service) withNodeNames(ctx context.Context, p Principal) context.Context {
	if !p.Token || p.AllowNodeAddresses {
		return ctx
	}
	if n, _ := ctx.Value(nodeNamesKey{}).(*nodeNames); n != nil {
		return ctx // an in-process call of the MCP layer inside one request of the agent: the names are read once for all of them
	}
	return context.WithValue(ctx, nodeNamesKey{}, &nodeNames{load: func() ([]string, error) {
		all, err := s.st.NodeAddressStrings(ctx)
		if err != nil {
			return nil, err
		}
		var out []string
		for _, a := range all {
			out = append(out, a)
		}
		return out, nil
	}})
}

// TextCutter is what the MCP layer cuts the text of a tool's answer with: for a token the owner has not allowed to see node addresses
// (and for the assistant, whose hidden token never has the permission) a function that cuts the exact addresses of the nodes, else
// nil. The plans the tool stored for the owner's approval are not cut: only what goes back to the agent is. The context it returns
// carries the list of names, so the tool's in-process API calls read it no more than once with the cutter (the call of an agent over
// /mcp has it from the request already).
func (s *Service) TextCutter(ctx context.Context) (context.Context, func(string) string) {
	p := PrincipalFrom(ctx)
	if _, assistant := assistantIdentityFrom(ctx); assistant {
		p = Principal{Token: true}
	}
	hidden := s.withNodeNames(ctx, p)
	n, _ := hidden.Value(nodeNamesKey{}).(*nodeNames)
	if n == nil {
		return ctx, nil
	}
	return hidden, func(t string) string {
		names, ok := n.get()
		if !ok {
			return logscrub.Host
		}
		return cutPrepared(t, names)
	}
}

// CutText cuts from a text of the panel's own (an error, a detail, a parameter) the IP addresses in it and the addresses of the
// nodes, host names too. The caller asks HidesNodeAddresses first.
func CutText(ctx context.Context, s string) string {
	s = logscrub.Addrs(s)
	if s == "" {
		return s
	}
	n, _ := ctx.Value(nodeNamesKey{}).(*nodeNames)
	if n == nil {
		return s
	}
	names, ok := n.get()
	if !ok {
		return logscrub.Host
	}
	return cutPrepared(s, names)
}

// cutName is a name to cut, made ready once per request: its lower-case form, how it is written and so where it ends.
type cutName struct {
	low  string
	kind byte // '4' an IPv4 address, '6' an IPv6 one, 'd' a domain, 'o' any other string (a pin)
}

// addressLike reports whether a string of the node list is worth cutting from a text: an IP, a name with a dot (a FQDN) or a long
// token such as a pin. A one-word name a server calls itself ("ubuntu", "node", "vps-12") is also an ordinary word of the answers.
func addressLike(a string) bool {
	if len(a) < 3 {
		return false
	}
	if _, err := netip.ParseAddr(strings.Trim(a, "[]")); err == nil {
		return true
	}
	return strings.Contains(a, ".") || len(a) >= 20
}

// prepareNames makes the names ready: each IP in the forms it can be written (as stored, canonical, and for IPv6 expanded).
func prepareNames(names []string) []cutName {
	seen := map[string]bool{}
	var out []cutName
	add := func(low string, kind byte) {
		if low != "" && !seen[low] {
			seen[low] = true
			out = append(out, cutName{low, kind})
		}
	}
	for _, name := range names {
		low := asciiLower(strings.TrimSpace(name))
		if a, err := netip.ParseAddr(strings.Trim(low, "[]")); err == nil {
			a = a.Unmap()
			if a.Is4() {
				add(a.String(), '4')
				add(low, '4')
			} else {
				add(a.WithZone("").String(), '6')
				add(a.WithZone("").StringExpanded(), '6')
				b := a.As16()
				var parts [8]string
				for i := range parts {
					parts[i] = strconv.FormatUint(uint64(b[2*i])<<8|uint64(b[2*i+1]), 16)
				}
				add(strings.Join(parts[:], ":"), '6') // every group, no zeros dropped
				add(strings.Trim(low, "[]"), '6')
			}
			continue
		}
		switch {
		case strings.Contains(low, ".") && strings.ContainsAny(low, "abcdefghijklmnopqrstuvwxyz"):
			add(low, 'd')
		default:
			add(low, 'o')
		}
	}
	return out
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isHex(c byte) bool   { return isDigit(c) || c >= 'a' && c <= 'f' }

// stands reports whether the name at low[i:j] is a whole one and not a part of a longer name or number, and from where the text
// to cut starts (a domain takes the labels before it).
func (n cutName) stands(low string, i, j int) (start int, ok bool) {
	at := func(k int) byte {
		if k < 0 || k >= len(low) {
			return 0
		}
		return low[k]
	}
	switch n.kind {
	case '4':
		if isDigit(at(j)) || at(j) == '.' && isDigit(at(j+1)) || isDigit(at(i-1)) || at(i-1) == '.' && isDigit(at(i-2)) {
			return 0, false
		}
		return i, true
	case '6':
		if isHex(at(j)) || at(j) == ':' && isHex(at(j+1)) || isHex(at(i-1)) {
			return 0, false
		}
		return i, true
	}
	if nameChar(at(j)) && !(at(j) == '.' && !nameChar(at(j+1))) {
		return 0, false
	}
	if i > 0 && nameChar(low[i-1]) {
		if n.kind != 'd' || low[i-1] != '.' {
			return 0, false
		}
		for i > 0 && nameChar(low[i-1]) { // the labels before it
			i--
		}
	}
	return i, true
}

// cutNames is cutPrepared for names that are not prepared yet.
func cutNames(s string, names []string) string { return cutPrepared(s, prepareNames(names)) }

// cutPrepared replaces each name in s, whatever its case, by logscrub.Host where it stands alone: not as a part of a longer host name
// or number. "nl1.example.net" is cut from "dial nl1.example.net:443" and stays in "xnl1.example.net" and "nl1.example.network"; a
// domain goes with the subdomains before it ("sub.example.com", but not "example.community" or "my-example.com"); an IPv4 address
// is cut from "203.0.113.40.sslip.io" and not from "203.0.113.401".
func cutPrepared(s string, names []cutName) string {
	if len(names) == 0 || s == "" {
		return s
	}
	low := asciiLower(s)
	for _, n := range names {
		if !strings.Contains(low, n.low) {
			continue
		}
		var b strings.Builder
		last := 0
		for from := 0; from < len(low); {
			i := strings.Index(low[from:], n.low)
			if i < 0 {
				break
			}
			i += from
			j := i + len(n.low)
			from = i + 1
			start, ok := n.stands(low, i, j)
			if !ok || start < last {
				continue
			}
			b.WriteString(s[last:start])
			b.WriteString(logscrub.Host)
			last, from = j, j
		}
		if last > 0 {
			b.WriteString(s[last:])
			s = b.String()
			low = asciiLower(s)
		}
	}
	return s
}

func nameChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.'
}

// asciiLower folds ASCII letters only, so that offsets in the copy are those of the original.
func asciiLower(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' {
			b := []byte(s)
			for ; i < len(b); i++ {
				if c := b[i]; c >= 'A' && c <= 'Z' {
					b[i] = c + 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

// HideNode empties the addresses of a node card: its address and its IPv6 addresses (the entry, the source, the list and the one
// the last check named).
func HideNode(ctx context.Context, n *adminv1.Node) {
	n.Address, n.AddressHidden = "", true
	if v := n.Ipv6; v != nil {
		v.EntryOn = v.EntryOn || v.Entry != ""
		v.Entry, v.Src, v.Addresses = "", "", nil
		if v.LastCheck != nil {
			v.LastCheck.Address = ""
		}
	}
	CutMessage(ctx, n)
}

// HideInbound empties what points at the node in an inbound: the certificate pin, the server name when it is the node's own address
// (the node's address stands in for it when no name is set), and addresses in the last error.
func HideInbound(ctx context.Context, in *adminv1.Inbound, nodeAddress string) {
	in.CertPinSha256, in.AddressHidden = "", true
	if nodeAddress != "" && strings.EqualFold(in.TlsServerName, nodeAddress) {
		in.TlsServerName = ""
	}
	if nodeAddress != "" && strings.EqualFold(in.TlsServerNameOverride, nodeAddress) {
		in.TlsServerNameOverride = ""
	}
	CutMessage(ctx, in)
}

// HideCheckResult empties the exit address of a synthetic check and cuts addresses from its error detail.
func HideCheckResult(ctx context.Context, r *adminv1.CheckResult) {
	if r == nil {
		return
	}
	r.ExitIp, r.AddressHidden = "", true
	CutMessage(ctx, r)
}

// HideDoctorItem drops the node's IPv6 addresses from a doctor line (the ipv6 check reports "addrs" and "src") and cuts addresses
// from its text.
func HideDoctorItem(ctx context.Context, it *adminv1.DoctorItem) {
	it.AddressHidden = true
	delete(it.Params, "addrs")
	delete(it.Params, "src")
	CutMessage(ctx, it)
}

// freeText says whether a string field of a response holds text of the panel's own or of a node (an error, a detail, a reason) in
// which an address may be quoted. The values of every map<string, string> (the parameters of an event, an alert, a status reason) are
// cut whatever the field is called.
func freeText(name string) bool {
	switch name {
	case "error", "detail", "details", "message", "reason", "note", "notes", "summary", "text", "error_detail", "last_error", "bind_error":
		return true
	}
	return strings.HasSuffix(name, "_error") || strings.HasPrefix(name, "error_") || strings.HasSuffix(name, "_detail")
}

// CutMessage cuts addresses (CutText) from every map<string, string> value and every free-text string field of m, at any depth. The
// handler that builds an answer for a token without the permission calls it on the part it has made; what it clears by name (the
// address itself, the pin) is cleared before.
func CutMessage(ctx context.Context, m proto.Message) {
	if m != nil {
		cutMessage(ctx, m.ProtoReflect())
	}
}

func cutMessage(ctx context.Context, m protoreflect.Message) {
	type set struct {
		fd protoreflect.FieldDescriptor
		v  protoreflect.Value
	}
	var todo []set
	var mapSets []func()
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsMap():
			mv := fd.MapValue()
			v.Map().Range(func(k protoreflect.MapKey, e protoreflect.Value) bool {
				switch {
				case mv.Kind() == protoreflect.StringKind:
					if cut := CutText(ctx, e.String()); cut != e.String() {
						mapSets = append(mapSets, func() { v.Map().Set(k, protoreflect.ValueOfString(cut)) })
					}
				case mv.Message() != nil:
					cutMessage(ctx, e.Message())
				}
				return true
			})
		case fd.IsList():
			l := v.List()
			for i := 0; i < l.Len(); i++ {
				switch {
				case fd.Message() != nil:
					cutMessage(ctx, l.Get(i).Message())
				case fd.Kind() == protoreflect.StringKind && freeText(string(fd.Name())):
					if cut := CutText(ctx, l.Get(i).String()); cut != l.Get(i).String() {
						l.Set(i, protoreflect.ValueOfString(cut))
					}
				}
			}
		case fd.Message() != nil:
			cutMessage(ctx, v.Message())
		case fd.Kind() == protoreflect.StringKind && freeText(string(fd.Name())):
			if cut := CutText(ctx, v.String()); cut != v.String() {
				todo = append(todo, set{fd, protoreflect.ValueOfString(cut)})
			}
		}
		return true
	})
	for _, t := range todo {
		m.Set(t.fd, t.v)
	}
	for _, f := range mapSets {
		f()
	}
}

// HideParams is the parameters of an event, an alert or a doctor line with addresses cut from every value. It returns a copy.
func HideParams(ctx context.Context, m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := maps.Clone(m)
	for k, v := range out {
		out[k] = CutText(ctx, v)
	}
	return out
}

// HideAuditParams removes the address keys ("address", "addr") of an audit row's JSON parameters, at any depth, as the MCP audit
// view does, and cuts addresses from the other values (CutText). Parameters that need neither, or that are not JSON, come back as
// they were.
func HideAuditParams(ctx context.Context, raw string) string {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return raw
	}
	dropped := dropAddress(v)
	if cutValues(ctx, v) {
		dropped = true
	}
	if !dropped {
		return raw
	}
	b, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return string(b)
}

// cutValues cuts addresses from every string under v and reports whether it changed any.
func cutValues(ctx context.Context, v any) (changed bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if s, ok := e.(string); ok {
				if cut := CutText(ctx, s); cut != s {
					x[k], changed = cut, true
				}
				continue
			}
			changed = cutValues(ctx, e) || changed
		}
	case []any:
		for i, e := range x {
			if s, ok := e.(string); ok {
				if cut := CutText(ctx, s); cut != s {
					x[i], changed = cut, true
				}
				continue
			}
			changed = cutValues(ctx, e) || changed
		}
	}
	return changed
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
