//go:build !js

package mcp

import (
	"errors"
	"strconv"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1/nodecheckv1connect"
)

// node_check_sources and node_check_source: the owner's switches of the public services the node checks call (the IP region check
// and the site access check). Reading lists them; a change is a plan that the owner approves. Both hold names of public services
// and the state of a switch, never a node or an address.

const checkSourcesNote = "check is ip_region (where the node's address is seen, from the services it asks) or site_reach (which sites open from the node); " +
	"the same id can be a source of one and a site of the other, so a switch is named by check and id. A source that is switched off is not asked by any node from the next run on (a run already sent to a node ends as it was sent), but its vote and its part in the verdict are gone at once; " +
	"the canary (canary true) is the one the IP region check cannot run without, and when it is off that check does not run at all. " +
	"The site check needs at least one control (group controls) and one site on. A source with opt_in true is off in a run until it is switched on here. " +
	"host is the public service's name; a result is the node's own view, not the user's."

type checkSourcesArg struct {
	Check string `json:"check,omitempty" jsonschema:"ip_region or site_reach; empty = both"`
}

type checkSourceV struct {
	Check   string `json:"check"`
	ID      string `json:"id"`
	Group   string `json:"group"`
	Host    string `json:"host"`
	Enabled bool   `json:"enabled"`
	OptIn   bool   `json:"opt_in,omitempty"`
	V6      bool   `json:"v6,omitempty"`
	Plain   bool   `json:"plain,omitempty"`
	Canary  bool   `json:"canary,omitempty"`
}

// CheckSourcesV is the node_check_sources result.
type CheckSourcesV struct {
	Sources []checkSourceV `json:"sources"`
	Off     int            `json:"off"`
	Note    string         `json:"note"`
}

func (v *CheckSourcesV) shrink() bool { return cut(&v.Sources) }

func checkSourceOf(s *nodecheckv1.CheckSource) checkSourceV {
	return checkSourceV{Check: clean(s.GetCheck(), 12), ID: clean(s.GetId(), 32), Group: clean(s.GetGroup(), 20), Host: clean(s.GetHost(), 64),
		Enabled: s.GetEnabled(), OptIn: s.GetOptIn(), V6: s.GetV6(), Plain: s.GetPlain(), Canary: s.GetCanary()}
}

func checkSourcesTools() []toolDef {
	return []toolDef{
		readTool("node_check_sources", ProfileReadonly, procs(nodecheckv1connect.NodeCheckServiceGetCheckSourcesProcedure),
			"The switches of the public services the node checks ask: for the IP region check every source (the GeoIP-style services and the services whose flags it reads) and for the site access check "+
				"every site and control, each with its host, group and whether it is on (enabled). off is how many are off. A switched-off source is not asked from the next run on (a run already sent to a node ends as it was sent), and it stops counting in a verdict at once. "+
				"Change one with node_check_source_plan. It reads what is stored and starts nothing; no node or address is part of the answer.",
			func(c *call, in checkSourcesArg) (any, error) { return c.checkSources(in) }),
	}
}

func (c *call) checkSources(in checkSourcesArg) (*CheckSourcesV, error) {
	if in.Check != "" && in.Check != "ip_region" && in.Check != "site_reach" {
		return nil, errors.New("check: ip_region, site_reach or empty")
	}
	r, err := c.cl.NodeCheck.GetCheckSources(c.ctx, connect.NewRequest(&nodecheckv1.GetCheckSourcesRequest{}))
	if err != nil {
		return nil, apiError(err)
	}
	v := &CheckSourcesV{Sources: []checkSourceV{}, Note: checkSourcesNote}
	for _, s := range r.Msg.GetSources() {
		if in.Check != "" && s.GetCheck() != in.Check {
			continue
		}
		sv := checkSourceOf(s)
		if !sv.Enabled {
			v.Off++
		}
		v.Sources = append(v.Sources, sv)
	}
	return v, nil
}

type nodeCheckSourceArgs struct {
	ReasonField
	Check   string `json:"check" jsonschema:"ip_region or site_reach"`
	ID      string `json:"id" jsonschema:"the source or site id from node_check_sources"`
	Enabled bool   `json:"enabled" jsonschema:"true to switch it on, false to switch it off"`
}

var nodeCheckSource = changeSpec[nodeCheckSourceArgs]{
	name: "node_check_source", min: ProfileAdmin, danger: true,
	procs: procs(nodecheckv1connect.NodeCheckServiceGetCheckSourcesProcedure, nodecheckv1connect.NodeCheckServiceSetCheckSourceProcedure),
	desc: "Switch one public service of the node checks on or off: a source of the IP region check or a site of the site access check (see node_check_sources for the ids). " +
		"A switched-off service is not asked by any node from the next run on (a run already sent to a node ends as it was sent), and it stops counting in a verdict at once. Switching off the canary stops the whole IP region check; switching off every control or every site stops the site check.",
	plan: func(c *call, a nodeCheckSourceArgs) (*planned, error) {
		if a.Check != "ip_region" && a.Check != "site_reach" {
			return nil, errors.New("check must be ip_region or site_reach")
		}
		cur, err := c.checkSource(a.Check, a.ID)
		if err != nil {
			return nil, err
		}
		if cur.Enabled == a.Enabled {
			if a.Enabled {
				return nil, errors.New("that source is already on")
			}
			return nil, errors.New("that source is already off")
		}
		summary := "Switch a public service of the node checks on."
		switch {
		case !a.Enabled && cur.Canary:
			summary = "Switch off the canary of the IP region check: no node runs that check until it is switched on again."
		case !a.Enabled:
			summary = "Switch a public service of the node checks off: no node asks it from the next run on, and its answer stops counting at once."
		}
		facts := []Fact{
			{Key: "check", Value: cur.Check},
			{Key: "name", Value: cur.ID},
			codedFact("from", strconv.FormatBool(cur.Enabled), "boolean", "value", strconv.FormatBool(cur.Enabled)),
			codedFact("to", strconv.FormatBool(a.Enabled), "boolean", "value", strconv.FormatBool(a.Enabled)),
		}
		return &planned{Summary: summary, Facts: facts, Danger: []string{dangerFleet}, Params: nodeCheckSourceArgs{Check: a.Check, ID: a.ID, Enabled: a.Enabled},
			AuditParams: map[string]any{"check": a.Check, "source": a.ID, "enabled": a.Enabled}}, nil
	},
	apply: func(c *call, a nodeCheckSourceArgs, _ Plan) (done, error) {
		r, err := c.cl.NodeCheck.SetCheckSource(c.ctx, connect.NewRequest(&nodecheckv1.SetCheckSourceRequest{Check: a.Check, Id: a.ID, Enabled: a.Enabled}))
		if err != nil {
			return done{}, apiError(err)
		}
		s := r.Msg.GetSource()
		return doneWith("node_check_source_changed", "The source is now "+onOff(s.GetEnabled())+".", "check", clean(s.GetCheck(), 12), "name", clean(s.GetId(), 32), "enabled", strconv.FormatBool(s.GetEnabled())), nil
	},
}

// checkSource finds one switch by check and id in the panel's list: an id the panel does not list is refused here, before a plan exists.
func (c *call) checkSource(check, id string) (checkSourceV, error) {
	r, err := c.cl.NodeCheck.GetCheckSources(c.ctx, connect.NewRequest(&nodecheckv1.GetCheckSourcesRequest{}))
	if err != nil {
		return checkSourceV{}, apiError(err)
	}
	for _, s := range r.Msg.GetSources() {
		if s.GetCheck() == check && s.GetId() == id {
			return checkSourceOf(s), nil
		}
	}
	return checkSourceV{}, errors.New("no such source in that check: see node_check_sources")
}
