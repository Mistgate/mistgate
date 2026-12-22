//go:build !js

package mcp

import (
	"cmp"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	submirrorv1 "github.com/mistgate/mistgate/gen/mistgate/submirror/v1"
	"github.com/mistgate/mistgate/gen/mistgate/submirror/v1/submirrorv1connect"
)

// The subscription mirrors are the nodes that serve people's subscriptions while the panel cannot be reached (ADR 0020). Every
// change is the owner's, through a plan as for the subscription host (tools_subhost.go). A mirror's full address holds the secret
// path of the subscriptions: the panel leaves it out for a token, and no view here has a field for it.

type mirrorStatusView struct {
	ReportedUnix   int64  `json:"reported_unix"`
	Error          string `json:"error,omitempty"`
	CertPublic     bool   `json:"cert_public"`
	CertError      string `json:"cert_error,omitempty"`
	LastSyncUnix   int64  `json:"last_sync_unix,omitempty"`
	Synced         bool   `json:"synced"`
	Snapshots      uint32 `json:"snapshots"`
	Bytes          uint64 `json:"bytes"`
	Served         uint64 `json:"served"`
	RefusedDevices uint64 `json:"refused_devices"`
	LastPassUnix   int64  `json:"last_pass_unix,omitempty"`
	PassFailed     uint64 `json:"pass_failed"`
}

type mirrorView struct {
	NodeID         string            `json:"node_id"`
	Node           string            `json:"node"`
	Name           string            `json:"name"`
	CreatedUnix    int64             `json:"created_unix"`
	NodeOnline     bool              `json:"node_online"`
	AgentSupported bool              `json:"agent_supported"`
	Status         *mirrorStatusView `json:"status,omitempty"`
}

type mirrorsView struct {
	Mirrors []mirrorView `json:"mirrors"`
	Max     uint32       `json:"max"`
}

func mirrorsViewOf(r *submirrorv1.ListSubscriptionMirrorsResponse) mirrorsView {
	v := mirrorsView{Mirrors: []mirrorView{}, Max: r.GetMax()}
	for _, m := range r.GetMirrors() {
		x := mirrorView{NodeID: clean(m.GetNodeId(), 64), Node: nm(m.GetNodeName()), Name: clean(m.GetName(), 253), CreatedUnix: m.GetCreatedUnix(),
			NodeOnline: m.GetNodeOnline(), AgentSupported: m.GetAgentSupported()}
		if s := m.GetStatus(); s != nil {
			x.Status = &mirrorStatusView{ReportedUnix: s.GetReportedUnix(), Error: clean(s.GetError(), 64), CertPublic: s.GetCertPublic(), CertError: clean(s.GetCertError(), 64),
				LastSyncUnix: s.GetLastSyncUnix(), Synced: s.GetSynced(), Snapshots: s.GetSnapshots(), Bytes: s.GetBytes(), Served: s.GetServed(),
				RefusedDevices: s.GetRefusedDevices(), LastPassUnix: s.GetLastPassUnix(), PassFailed: s.GetPassFailed()}
		}
		v.Mirrors = append(v.Mirrors, x)
	}
	return v
}

func subscriptionMirrorTools() []toolDef {
	list := readTool("subscription_mirrors_list", ProfileAdmin, procs(submirrorv1connect.SubscriptionMirrorServiceListSubscriptionMirrorsProcedure),
		"The subscription mirrors: the nodes that serve people's subscriptions while the panel cannot be reached, with the DNS name of each, and max, how many there can be. "+
			"status is what the node last reported, absent until it did: error says why the mirror's site does not run (empty = it runs; with role_not_saved it may still run by its earlier role), "+
			"cert_public whether its certificate is a publicly trusted one, cert_error why not yet, synced whether it had every subscription due, snapshots and bytes what it keeps, "+
			"served and refused_devices the requests answered without the panel and those of new devices it had nothing for, last_pass_unix when the panel last answered a request the mirror passed on, pass_failed how many it did not answer. The counts start anew with the node's agent. "+
			"The full address of a mirror is never here: it holds a secret path, and no tool gives it.",
		func(c *call, _ noArgs) (any, error) {
			r, err := c.mirrors()
			if err != nil {
				return nil, err
			}
			return mirrorsViewOf(r), nil
		})
	return []toolDef{list, mirrorSetPlanTool(), mirrorSetApplyTool(), mirrorRemovePlanTool(), mirrorRemoveApplyTool()}
}

// mirrors reads the names whole: for a token that may not see node addresses, a name under a node's own host name would come back
// cut, and then two mirrors look the same. The answer to the agent is cut on its way out (cutAddresses), and the panel leaves the
// address of a mirror empty all the same.
func (c *call) mirrors() (*submirrorv1.ListSubscriptionMirrorsResponse, error) {
	r, err := c.cl.SubMirror.ListSubscriptionMirrors(c.withAddresses(), connect.NewRequest(&submirrorv1.ListSubscriptionMirrorsRequest{}))
	if err != nil {
		return nil, apiError(err)
	}
	return r.Msg, nil
}

// mirrorName is the name of the node's mirror, "" when the node is none.
func mirrorName(r *submirrorv1.ListSubscriptionMirrorsResponse, nodeID string) string {
	for _, m := range r.GetMirrors() {
		if m.GetNodeId() == nodeID {
			return m.GetName()
		}
	}
	return ""
}

// unchangedMirror refuses an apply when the node's mirror is not the one the owner saw in the plan.
func (c *call) unchangedMirror(nodeID, before string) error {
	r, err := c.mirrors()
	if err != nil {
		return err
	}
	if mirrorName(r, nodeID) != before {
		return failure("changed_since_plan", "the node's mirror changed after the plan; make a new plan")
	}
	return nil
}

const mirrorDNSRefused = "sub_mirror_dns_mismatch: the name does not point at the node"

// mirrorApplyError keeps the panel's code. The values of a DNS mismatch are addresses of the node: the agent is not told them.
func mirrorApplyError(err error) error {
	err = apiError(err)
	var oe *outcomeError
	if errors.As(err, &oe) && oe.out.Code == "sub_mirror_dns_mismatch" {
		oe.msg = mirrorDNSRefused
	}
	return err
}

// mirrorLinksFact: until the node hears of the change it goes on as it was, which is what a mirror is for.
func mirrorLinksFact(name string) Fact {
	f := codedFact("warning", "Once the node hears from the panel, subscription links with the name "+name+" stop working.", "mirror_links_stop", "name", name)
	f.UntrustedParams = []string{"name"}
	return f
}

type mirrorSetArgs struct {
	ReasonField
	NodeID       string `json:"node_id" jsonschema:"id or exact name of the node"`
	Name         string `json:"name" jsonschema:"DNS name of the mirror, pointing at the node and used by nothing else, e.g. m1.example.com"`
	SkipDNSCheck bool   `json:"skip_dns_check,omitempty" jsonschema:"set only when the DNS record is proxied or not yet visible to the panel"`
}

type mirrorSetParams struct {
	NodeID, Node, Name string
	Before             string // the name of the node's mirror when the plan was made, "" = it was none
	SkipDNSCheck       bool
}

func mirrorSetPlanTool() toolDef {
	const base = "subscription_mirror_set"
	return planToolDef(base, procs(submirrorv1connect.SubscriptionMirrorServiceListSubscriptionMirrorsProcedure, submirrorv1connect.SubscriptionMirrorServiceCheckSubscriptionMirrorProcedure,
		adminv1connect.NodeServiceListNodesProcedure),
		"Prepare to make a node a subscription mirror, or to give a mirror another name: the node then serves people's subscriptions under that name on its TCP 443, also while the panel cannot be reached. "+
			"The plan checks the node and that the name points at it. A refusal starts with its code: sub_mirror_node_unfit (reason=agent_too_old, reality_foreign_target, hysteria2_site_443, "+
			"port_443_unshareable, relay_tcp_443, relay_bridge_tcp_443 or retired), sub_mirror_name_taken, sub_mirror_name_invalid, sub_mirror_dns_mismatch (skip_dns_check bypasses it), sub_mirror_limit; "+
			"the apply can add sub_mirror_no_public_address. The owner approves with a fresh sign-in.",
		func(c *call, in mirrorSetArgs) (*mcp.CallToolResult, any, error) {
			reason := (&in.ReasonField).take()
			name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(in.Name)), ".") // the check below says whether it is one
			id, node, err := c.nodeRef(in.NodeID)
			if err != nil {
				return nil, nil, err
			}
			all, err := c.mirrors()
			if err != nil {
				return nil, nil, scrubError(err)
			}
			before := mirrorName(all, id)
			if before == "" && len(all.GetMirrors()) >= int(all.GetMax()) {
				return nil, nil, fmt.Errorf("sub_mirror_limit: max=%d: remove a mirror first", all.GetMax())
			}
			// with the addresses: the card names the one the DNS should hold, and subHostPlan cuts it for the agent
			r, err := c.cl.SubMirror.CheckSubscriptionMirror(c.e.cfg.Auth.WithPlanning(c.withAddresses()), connect.NewRequest(&submirrorv1.CheckSubscriptionMirrorRequest{NodeId: id, Name: name}))
			if err != nil {
				return nil, nil, scrubError(apiError(err))
			}
			if before == name {
				return nil, nil, errors.New("the node is a mirror with this name already")
			}
			check := r.Msg
			switch unfit := clean(check.GetUnfit(), 64); unfit {
			case "":
			case "name_taken":
				return nil, nil, errors.New("sub_mirror_name_taken: the panel, a node, a service or another mirror has this name")
			default:
				return nil, nil, errors.New("sub_mirror_node_unfit: reason=" + unfit)
			}
			facts := []Fact{{Key: "node", Value: nm(node), Untrusted: true}, {Key: "name", Value: name, Untrusted: true}}
			if before != "" {
				facts = append(facts, Fact{Key: "from", Value: before, Untrusted: true})
			}
			skip := false
			switch {
			case !check.GetDnsChecked():
			case check.GetDnsMatches():
				facts = append(facts, codedFact("dns", "The name points at the node.", "mirror_dns_ok"))
			case !in.SkipDNSCheck:
				return nil, nil, errors.New(mirrorDNSRefused + "; fix the DNS record or set skip_dns_check")
			default:
				skip = true // only here: where the owner's card says the name points at the node, the apply checks it again
				found := cmp.Or(clean(strings.Join(check.GetDnsFound(), ", "), 300), "—")
				expected := cmp.Or(clean(strings.Join(check.GetDnsExpected(), ", "), 300), "—")
				facts = append(facts, codedFact("dns", "The name does not point at the node: found "+found+", expected "+expected+" (check skipped).", "mirror_dns_mismatch",
					"found", found, "expected", expected))
			}
			// in every plan and before the other warnings: the card shows the facts and not the summary
			facts = append(facts, codedFact("warning", "Whoever controls this node can read the subscriptions that pass through it and the password typed on the subscription page.", "mirror_node_reads"))
			if check.GetTakesOverPort() {
				facts = append(facts, codedFact("warning", "The node's TCP 443 becomes shared: the connections open on it now break once.", "mirror_takes_port"))
			}
			if check.GetStrangersSeeMirror() {
				facts = append(facts, codedFact("warning", "Whoever opens the node by its IP address will see the mirror's site.", "mirror_seen_by_strangers"))
			}
			if before != "" {
				facts = append(facts, mirrorLinksFact(before))
			}
			return subHostPlan(c, base, mirrorSetParams{NodeID: id, Node: node, Name: name, Before: before, SkipDNSCheck: skip}, reason,
				"Let this node serve people's subscriptions under this name, also while the panel cannot be reached.", facts)
		})
}

func mirrorSetApplyTool() toolDef {
	return applyToolDef("subscription_mirror_set", procs(submirrorv1connect.SubscriptionMirrorServiceListSubscriptionMirrorsProcedure, submirrorv1connect.SubscriptionMirrorServiceSetSubscriptionMirrorProcedure),
		"Apply an owner-approved subscription_mirror_set plan. Takes only the confirm_token.", "make a new subscription mirror plan",
		func(c *call, p mirrorSetParams) (done, error) {
			if err := c.unchangedMirror(p.NodeID, p.Before); err != nil {
				return done{}, err
			}
			if _, err := c.cl.SubMirror.SetSubscriptionMirror(c.ctx, connect.NewRequest(&submirrorv1.SetSubscriptionMirrorRequest{NodeId: p.NodeID, Name: p.Name, SkipDns: p.SkipDNSCheck})); err != nil {
				return done{}, mirrorApplyError(err)
			}
			return doneWith("subscription_mirror_set", "Node "+nm(p.Node)+" is the subscription mirror "+clean(p.Name, 253)+
				"; it answers once it is online and has its certificate: see subscription_mirrors_list."), nil
		})
}

type mirrorRemoveArgs struct {
	ReasonField
	NodeID string `json:"node_id" jsonschema:"id or exact name of the node that is a mirror"`
}

type mirrorRemoveParams struct{ NodeID, Node, Name string }

func mirrorRemovePlanTool() toolDef {
	const base = "subscription_mirror_remove"
	return planToolDef(base, procs(submirrorv1connect.SubscriptionMirrorServiceListSubscriptionMirrorsProcedure, adminv1connect.NodeServiceListNodesProcedure),
		"Prepare to stop a node being a subscription mirror: it deletes the subscriptions it kept, and links with the mirror's name stop working. A node that is offline goes on as a mirror until it hears from the panel. The owner approves with a fresh sign-in.",
		func(c *call, in mirrorRemoveArgs) (*mcp.CallToolResult, any, error) {
			reason := (&in.ReasonField).take()
			id, node, err := c.nodeRef(in.NodeID)
			if err != nil {
				return nil, nil, err
			}
			all, err := c.mirrors()
			if err != nil {
				return nil, nil, scrubError(err)
			}
			name := mirrorName(all, id)
			if name == "" {
				return nil, nil, errors.New("the node is no subscription mirror")
			}
			return subHostPlan(c, base, mirrorRemoveParams{NodeID: id, Node: node, Name: name}, reason,
				"Stop this node serving people's subscriptions; once it hears from the panel it deletes the ones it kept.",
				[]Fact{{Key: "node", Value: nm(node), Untrusted: true}, {Key: "name", Value: name, Untrusted: true}, mirrorLinksFact(name),
					codedFact("warning", "The connections open on the node's TCP 443 may break once.", "mirror_leaves_port")})
		})
}

func mirrorRemoveApplyTool() toolDef {
	return applyToolDef("subscription_mirror_remove", procs(submirrorv1connect.SubscriptionMirrorServiceListSubscriptionMirrorsProcedure, submirrorv1connect.SubscriptionMirrorServiceRemoveSubscriptionMirrorProcedure),
		"Apply an owner-approved subscription_mirror_remove plan. Takes only the confirm_token.", "make a new subscription mirror plan",
		func(c *call, p mirrorRemoveParams) (done, error) {
			if err := c.unchangedMirror(p.NodeID, p.Name); err != nil {
				return done{}, err
			}
			if _, err := c.cl.SubMirror.RemoveSubscriptionMirror(c.ctx, connect.NewRequest(&submirrorv1.RemoveSubscriptionMirrorRequest{NodeId: p.NodeID})); err != nil {
				return done{}, apiError(err)
			}
			return doneWith("subscription_mirror_removed", "Node "+nm(p.Node)+" is no subscription mirror any more; it deletes the subscriptions it kept once it hears from the panel."), nil
		})
}
