//go:build !js

package mcp

import (
	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
)

// The DNS records of the DNS tunnel (experimental protocol "dnstunnel"; profile.proto GetDnsTunnelRecords): the two records the
// owner adds at the registrar so that the zone of a server is answered by its node, and what the public DNS holds. A read. The
// lookups are the panel's, to public resolvers; nothing on any host changes. Like every read here it never shows the address of a
// node: the A record says that its value is the node's address and not what it is, and an address the DNS holds instead is "[addr]".

func dnsTunnelTools() []toolDef {
	return []toolDef{
		readToolWithin(applyTimeout, "dnstunnel_records", ProfileReadonly,
			procs(adminv1connect.NodeServiceListNodesProcedure, adminv1connect.NodeServiceGetNodeProcedure, adminv1connect.ProfileServiceGetDnsTunnelRecordsProcedure),
			"The DNS records of the DNS tunnel servers (protocol dnstunnel, experimental) of one node, and the state of each in the public DNS. "+
				"A server answers one zone; the owner delegates it to the node with an NS record of the zone and an A record of its name server. "+
				"Per server: the zone, the name server, the records (type, name, value, state) and a verdict. "+
				"A record's state is found, missing, other_value (it exists with another value; seen says what, addresses as [addr]), taken (another server of this panel holds the zone or the name server; taken_by names its node) or lookup_failed (nothing is known). "+
				"The verdict is the first that applies: ok, taken, lookup_failed, no_ns, wrong_ns, no_a, wrong_a, has_aaaa (the name server also has an IPv6 address, which the node does not serve) or not_reached (the records are right but a query for the zone did not come to this node). "+
				"reached says whether a query for the zone, made through public resolvers, was answered by this node (yes, no, or unchecked while a record is wrong). "+
				"public_reported is whether the node has told the panel its public key, without which the app cannot use the server. "+
				"The A record's value is the node's address: it is not shown here (value_is node_address); the admin panel shows it. The lookups take a few seconds and change nothing. No addresses, keys or tokens.",
			func(c *call, in nodeArg) (any, error) {
				id, name, err := c.nodeRef(in.Node)
				if err != nil {
					return nil, err
				}
				n, err := c.cl.Node.GetNode(c.ctx, connect.NewRequest(&adminv1.GetNodeRequest{NodeId: id}))
				if err != nil {
					return nil, apiError(err)
				}
				v := &DNSTunnelRecordsV{NodeID: id, Node: nm(name), Servers: []dnsTunnelServerV{}}
				for _, in := range n.Msg.GetInbounds() {
					if in.GetProtocol() != "dnstunnel" {
						continue
					}
					r, err := c.cl.Profile.GetDnsTunnelRecords(c.ctx, connect.NewRequest(&adminv1.GetDnsTunnelRecordsRequest{InboundId: in.GetId(), Check: true}))
					if err != nil {
						return nil, apiError(err)
					}
					v.Servers = append(v.Servers, dnsTunnelServerView(r.Msg))
				}
				return v, nil
			}),
	}
}

// DNSTunnelRecordsV is dnstunnel_records.
type DNSTunnelRecordsV struct {
	NodeID  string             `json:"node_id"`
	Node    string             `json:"node"`
	Servers []dnsTunnelServerV `json:"servers"`
}

type dnsTunnelServerV struct {
	InboundID      string             `json:"inbound_id"`
	Profile        string             `json:"profile"`
	Zone           string             `json:"zone"`
	NSName         string             `json:"ns_name"`
	Verdict        string             `json:"verdict"`
	Reached        string             `json:"reached"`
	CheckedUnix    int64              `json:"checked_unix,omitempty"`
	PublicReported bool               `json:"public_reported"`
	Records        []dnsTunnelRecordV `json:"records"`
}

type dnsTunnelRecordV struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
	// ValueIs says what the value is where it is not shown: the A record's is the node's address.
	ValueIs string   `json:"value_is,omitempty"`
	State   string   `json:"state"`
	Seen    []string `json:"seen,omitempty"`
	TakenBy string   `json:"taken_by,omitempty"`
}

func dnsTunnelServerView(r *adminv1.GetDnsTunnelRecordsResponse) dnsTunnelServerV {
	v := dnsTunnelServerV{InboundID: clean(r.GetInboundId(), 64), Profile: nm(r.GetProfileName()), Zone: clean(r.GetZone(), 160), NSName: clean(r.GetNsName(), 160),
		Verdict: clean(r.GetVerdict(), 24), Reached: clean(r.GetReached(), 12), CheckedUnix: r.GetCheckedUnix(), PublicReported: r.GetPublicReported(),
		Records: []dnsTunnelRecordV{}}
	for _, rec := range r.GetRecords() {
		out := dnsTunnelRecordV{Type: clean(rec.GetType(), 8), Name: clean(rec.GetName(), 160), State: clean(rec.GetState(), 20), TakenBy: nm(rec.GetTakenBy())}
		if rec.GetType() == "A" {
			out.ValueIs = "node_address"
		} else {
			out.Value = noAddr(clean(rec.GetValue(), 160))
		}
		for _, seen := range rec.GetSeen() {
			out.Seen = append(out.Seen, noAddr(clean(seen, 160)))
		}
		v.Records = append(v.Records, out)
	}
	return v
}
