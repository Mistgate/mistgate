//go:build !js

package mcp

import (
	"errors"
	"slices"
	"strings"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
)

// The replacement of the panel's own SSH key on the nodes (provision/rotate.go). The plans read the panel's database only: no node is
// connected to before the owner approved. The apply starts the work and returns; the panel goes on by itself.

const dangerSSHKeyRotate = "ssh_key_rotate" // the panel edits authorized_keys on every node listed

type panelKeyRotationView struct {
	State string `json:"state"`
	// The keys by the first 12 characters of their fingerprints, as in node_server_keys_list.
	KeyID        string                     `json:"key_id"`
	OldKeyID     string                     `json:"old_key_id,omitempty"`
	StartedUnix  int64                      `json:"started_unix,omitempty"`
	FinishedUnix int64                      `json:"finished_unix,omitempty"`
	Nodes        []panelKeyRotationNodeView `json:"nodes"`
}

type panelKeyRotationNodeView struct {
	NodeID          string `json:"node_id"`
	Name            string `json:"name"`
	State           string `json:"state"`
	ErrorCode       string `json:"error_code,omitempty"`
	Attempts        uint32 `json:"attempts"`
	NextAttemptUnix int64  `json:"next_attempt_unix,omitempty"`
}

func panelKeyRotation(c *call) (*adminv1.PanelSSHKeyRotation, error) {
	r, err := c.cl.Provisioning.GetPanelSSHKeyRotation(c.ctx, connect.NewRequest(&adminv1.GetPanelSSHKeyRotationRequest{}))
	if err != nil {
		return nil, apiError(err)
	}
	return r.Msg.GetRotation(), nil
}

func panelKeyTools() []toolDef {
	get := readTool("panel_ssh_key_rotation_get", ProfileAdmin, procs(adminv1connect.ProvisioningServiceGetPanelSSHKeyRotationProcedure),
		"Show the replacement of the panel's own SSH key: none, running, held (after a restored backup, until the owner lets it go on) or finished, and each node's state. "+
			"waiting: the new key is not proven there yet; cleaning: it is, the old one is still to be removed; done; retired: the panel does not connect to it; "+
			"lost and old_left: the owner finished without the node. No key is returned.",
		func(c *call, _ struct{}) (any, error) {
			r, err := panelKeyRotation(c)
			if err != nil {
				return nil, err
			}
			out := panelKeyRotationView{State: r.GetState(), KeyID: serverKeyID(r.GetFingerprint()), OldKeyID: serverKeyID(r.GetOldFingerprint()),
				StartedUnix: r.GetStartedUnix(), FinishedUnix: r.GetFinishedUnix(), Nodes: []panelKeyRotationNodeView{}}
			for _, n := range r.GetNodes() {
				out.Nodes = append(out.Nodes, panelKeyRotationNodeView{NodeID: n.GetNodeId(), Name: nm(n.GetNodeName()), State: n.GetState(),
					ErrorCode: n.GetErrorCode(), Attempts: n.GetAttempts(), NextAttemptUnix: n.GetNextUnix()})
			}
			return out, nil
		})
	return slices.Concat([]toolDef{get}, change(panelKeyRotate), change(panelKeyRotateFinish))
}

type panelKeyArgs struct{ ReasonField }

// panelKeyStored is what the owner approved: the key that is replaced, whether the replacement goes on already, and the nodes to
// begin with or to finish without.
type panelKeyStored struct {
	Fingerprint string
	Resume      bool
	NodeIDs     []string
}

// namesFacts is a list of names from data; no names, no line.
func namesFacts(key string, names []string) ([]Fact, error) {
	if len(names) == 0 {
		return nil, nil
	}
	return approvalTextFacts(key, strings.Join(names, ", "))
}

func rotationOpen(n *adminv1.PanelSSHKeyRotationNode) bool {
	return n.GetState() == "waiting" || n.GetState() == "cleaning"
}

func rotationActive(r *adminv1.PanelSSHKeyRotation) bool {
	return r.GetState() == "running" || r.GetState() == "held"
}

var panelKeyRotate = changeSpec[panelKeyArgs]{
	name: "panel_ssh_key_rotate", min: ProfileAdmin, danger: true,
	procs: procs(adminv1connect.ProvisioningServiceStartPanelSSHKeyRotationProcedure, adminv1connect.ProvisioningServiceRetryPanelSSHKeyRotationProcedure,
		adminv1connect.ProvisioningServiceListNodeServerAccessProcedure),
	planProcs: procs(adminv1connect.ProvisioningServiceGetPanelSSHKeyRotationProcedure, adminv1connect.ProvisioningServiceListNodeServerAccessProcedure),
	desc: "Replace the panel's own SSH key on every node that has it. The panel makes a new key, puts it next to the old one, proves it with a login and only then removes the old one; " +
		"an unreachable node keeps the old key and is tried again. While a replacement goes on or is held, the plan goes on with it and tries the waiting nodes now. Follow it with panel_ssh_key_rotation_get.",
	plan: func(c *call, _ panelKeyArgs) (*planned, error) {
		r, err := panelKeyRotation(c)
		if err != nil {
			return nil, err
		}
		if !validFingerprint(r.GetFingerprint()) {
			return nil, errors.New("the panel has no SSH key yet: there is nothing to replace")
		}
		list, err := c.cl.Provisioning.ListNodeServerAccess(c.ctx, connect.NewRequest(&adminv1.ListNodeServerAccessRequest{}))
		if err != nil {
			return nil, apiError(err)
		}
		resume := rotationActive(r)
		var nodes, nodeIDs, without, retired []string
		for _, a := range list.Msg.GetAccess() {
			switch name := nm(a.GetNodeName()); {
			case a.GetNodeRetired():
				if a.GetPanelKeyFingerprint() != "" {
					retired = append(retired, name)
				}
			case a.GetPanelKeyFingerprint() == r.GetFingerprint():
				if !resume {
					nodes, nodeIDs = append(nodes, name), append(nodeIDs, a.GetNodeId())
				}
			case a.GetPanelKeyFingerprint() == "" || a.GetPanelKeyLost():
				without = append(without, name)
			}
		}
		if resume {
			for _, n := range r.GetNodes() {
				if rotationOpen(n) {
					nodes = append(nodes, nm(n.GetNodeName()))
				}
			}
		}
		nodeFacts, err1 := namesFacts("nodes", nodes)
		withoutFacts, err2 := namesFacts("nodes_without_panel_key", without)
		retiredFacts, err3 := namesFacts("retired_nodes", retired)
		if err := errors.Join(err1, err2, err3); err != nil {
			return nil, err
		}
		facts := slices.Concat(nodeFacts, withoutFacts, retiredFacts)
		facts = append(facts, Fact{Key: "current_key", Value: r.GetFingerprint()})
		stored := panelKeyStored{Fingerprint: r.GetFingerprint(), Resume: resume, NodeIDs: nodeIDs}
		summary := "Replace the panel's SSH key on the nodes that have it."
		if resume {
			stored.Fingerprint = r.GetOldFingerprint()
			summary = "Go on with the replacement of the panel's SSH key and try the waiting nodes now."
			if r.GetState() == "held" {
				facts = append(facts, codedFact("state", "The replacement is on hold: the panel was restored from a backup. Go on only if this is the panel in use, not a copy of it.", "panel_key_held"))
			}
			facts = append(facts, codedFact("effect", "The panel goes on with the replacement and tries the waiting nodes now. No new key is made.", "panel_key_resume"))
		} else {
			facts = append(facts, codedFact("effect", "The panel makes a new key, puts it on each node and checks the login. Only then it removes the old one.", "panel_key_replace"))
		}
		facts = append(facts,
			codedFact("recovery", "If a node is unreachable, its old key stays and the panel tries again by itself.", "panel_key_unreachable"),
			codedFact("hoster_key", "If your hoster adds the panel's key to new servers, replace it there too.", "panel_key_hoster"))
		danger := []string{dangerStepUp, dangerSSHKeyRotate}
		if len(nodes) > 1 {
			danger = append(danger, dangerBulk)
		}
		return &planned{Summary: summary, Facts: facts, Danger: danger, Params: stored}, nil
	},
	applyStored: func(c *call, pl Plan) (done, error) {
		p, err := storedPanelKey(pl)
		if err != nil {
			return done{}, err
		}
		if p.Resume {
			if _, err := c.cl.Provisioning.RetryPanelSSHKeyRotation(c.ctx, connect.NewRequest(&adminv1.RetryPanelSSHKeyRotationRequest{Confirm: true, OldFingerprint: p.Fingerprint})); err != nil {
				return done{}, apiError(err)
			}
			return doneWith("panel_ssh_key_rotate_resumed", "The replacement of the panel's SSH key goes on. Follow it with panel_ssh_key_rotation_get."), nil
		}
		list, err := c.cl.Provisioning.ListNodeServerAccess(c.ctx, connect.NewRequest(&adminv1.ListNodeServerAccessRequest{}))
		if err != nil {
			return done{}, apiError(err)
		}
		var nodeIDs []string
		for _, a := range list.Msg.GetAccess() {
			if !a.GetNodeRetired() && a.GetPanelKeyFingerprint() == p.Fingerprint {
				nodeIDs = append(nodeIDs, a.GetNodeId())
			}
		}
		slices.Sort(nodeIDs)
		if planned := slices.Sorted(slices.Values(p.NodeIDs)); !slices.Equal(nodeIDs, planned) {
			return done{}, failure("changed_since_plan", "the nodes with the panel's key changed after the plan; make a new plan")
		}
		if _, err := c.cl.Provisioning.StartPanelSSHKeyRotation(c.ctx, connect.NewRequest(&adminv1.StartPanelSSHKeyRotationRequest{Confirm: true, Fingerprint: p.Fingerprint})); err != nil {
			return done{}, apiError(err)
		}
		return doneWith("panel_ssh_key_rotate_started", "The replacement of the panel's SSH key has started. Follow it with panel_ssh_key_rotation_get."), nil
	},
}

var panelKeyRotateFinish = changeSpec[panelKeyArgs]{
	name: "panel_ssh_key_rotate_finish", min: ProfileAdmin, danger: true,
	procs:     procs(adminv1connect.ProvisioningServiceFinishPanelSSHKeyRotationProcedure),
	planProcs: procs(adminv1connect.ProvisioningServiceGetPanelSSHKeyRotationProcedure),
	desc: "Finish the replacement of the panel's SSH key without the nodes it could not finish, and erase the old key. The panel can no longer log in with a key to the ones that waited. " +
		"Not needed when every node is done: the panel finishes by itself.",
	plan: func(c *call, _ panelKeyArgs) (*planned, error) {
		r, err := panelKeyRotation(c)
		if err != nil {
			return nil, err
		}
		if !rotationActive(r) {
			return nil, errors.New("no replacement of the panel's SSH key goes on")
		}
		stored := panelKeyStored{Fingerprint: r.GetOldFingerprint()}
		var lost, left []string
		for _, n := range r.GetNodes() {
			if !rotationOpen(n) {
				continue
			}
			if n.GetAttempts() == 0 {
				return nil, errors.New("a node was not tried yet: wait, or let a held replacement go on with panel_ssh_key_rotate_plan")
			}
			stored.NodeIDs = append(stored.NodeIDs, n.GetNodeId())
			if n.GetState() == "waiting" {
				lost = append(lost, nm(n.GetNodeName()))
			} else {
				left = append(left, nm(n.GetNodeName()))
			}
		}
		if len(stored.NodeIDs) == 0 {
			return nil, errors.New("every node is done: the panel finishes by itself")
		}
		lostFacts, err1 := namesFacts("login_lost", lost)
		leftFacts, err2 := namesFacts("old_key_left", left)
		if err := errors.Join(err1, err2); err != nil {
			return nil, err
		}
		return &planned{
			Summary: "Finish the replacement of the panel's SSH key without the nodes it is not finished on, and erase the old key.",
			Facts: slices.Concat(lostFacts, leftFacts, []Fact{
				codedFact("effect", "The panel erases the old key. To get back in, add the new key in the hoster's console.", "panel_key_finish")}),
			Danger: []string{dangerStepUp, dangerIrreversible}, Params: stored,
		}, nil
	},
	applyStored: func(c *call, pl Plan) (done, error) {
		p, err := storedPanelKey(pl)
		if err != nil {
			return done{}, err
		}
		if _, err := c.cl.Provisioning.FinishPanelSSHKeyRotation(c.ctx, connect.NewRequest(&adminv1.FinishPanelSSHKeyRotationRequest{
			Confirm: true, OldFingerprint: p.Fingerprint, NodeIds: p.NodeIDs,
		})); err != nil {
			return done{}, apiError(err)
		}
		return doneWith("panel_ssh_key_rotate_finished", "The replacement of the panel's SSH key is finished and the old key is erased."), nil
	},
}

func storedPanelKey(pl Plan) (panelKeyStored, error) {
	var p panelKeyStored
	if err := strictJSON([]byte(pl.ParamsJSON), &p); err != nil || !validFingerprint(p.Fingerprint) {
		return p, failure("plan_unreadable", "the stored plan is unreadable: make a new plan")
	}
	return p, nil
}
