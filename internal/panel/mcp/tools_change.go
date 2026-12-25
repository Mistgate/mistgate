//go:build !js

package mcp

import (
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/decoy"
	panelupdate "github.com/mistgate/mistgate/internal/panel/update"
	"github.com/mistgate/mistgate/internal/panel/warp"
)

// The change tools. The plan step reads what it needs to describe the change in the panel's own
// words (never an agent-supplied description) and applies the danger rules; apply calls only procedures allow-listed
// for its approved grant. A summary never embeds untrusted text: names go in the facts, marked untrusted.

const (
	dangerStepUp          = "step_up"            // the operation itself asks for a step-up
	dangerFleet           = "fleet"              // it changes what runs on the nodes
	dangerBulk            = "bulk"               // many users at once
	dangerUserChangeLimit = "user_change_limit"  // this plan exceeds the token's unattended user-change limit
	dangerPanelSite       = "panel_site"         // it changes the site the panel shows at its own address (no node)
	dangerLibrary         = "decoy_library"      // it changes the library of decoy sites only: nothing running moves yet
	dangerIrreversible    = "irreversible"       // it cannot be undone
	dangerSSHKeyEdit      = "ssh_key_edit"       // the panel edits one login's authorized_keys and checks the result
	dangerSSHKeysAdd      = "ssh_keys_add"       // the panel adds a key to each selected login and checks it
	dangerSSHPassword     = "ssh_password_login" // the panel logs in with the saved password after removing its own key
	maxMCPNodeTargets     = 20
)

const tokenUserChangeDescription = "A token may make at most 10 user changes without owner approval during the fixed one-hour window that starts with its first counted change."

// failedPreconditionMessage returns only the panel's exact precondition text. Retry classification is intentionally limited
// to the known rollout-start blockers below; other failures keep the normal failed-plan behavior.
func failedPreconditionMessage(err error) (string, bool) {
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeFailedPrecondition {
		return "", false
	}
	return ce.Message(), true
}

func retryRolloutStart(err error) error {
	message, ok := failedPreconditionMessage(err)
	if !ok {
		return nil
	}
	switch message {
	case "a rollout is already active",
		"the active rollout is paused; resume or cancel it before adding a node",
		"the active rollout uses a different release; finish it before updating this node":
		return retryLater("rollout_active", "an agent rollout is active now", retryLaterDelay)
	case "an OS update of a node is running; wait for it to finish":
		return retryLater("rollout_active", "an OS rollout is active now", retryLaterDelay)
	case "the GitHub node bundle is being installed":
		return retryLater("node_bundle_busy", "the GitHub node bundle is being installed or synced", retryLaterDelay)
	case "a panel update is being installed":
		return retryLater("panel_busy", "a panel update is being installed", retryLaterDelay)
	default:
		return nil
	}
}

func (c *call) userChangeBudget(asked int) ([]string, []Fact, error) {
	if c.e.cfg.UserChangeBudget == nil {
		return nil, nil, nil
	}
	used, limit, exempt, err := c.e.cfg.UserChangeBudget(c.ctx)
	if err != nil {
		return nil, nil, errors.New("cannot check the token's fixed one-hour user-change limit")
	}
	if exempt || used+asked <= limit {
		return nil, nil, nil
	}
	fact := codedFact("user_change_limit", fmt.Sprintf("this token has used %d of %d user changes in its fixed one-hour window", used, limit),
		"user_change_limit", "used", strconv.Itoa(used), "limit", strconv.Itoa(limit))
	return []string{dangerUserChangeLimit}, []Fact{fact}, nil
}

func mergeDanger(dst []string, add ...string) []string {
	for _, v := range add {
		if v != "" && !slices.Contains(dst, v) {
			dst = append(dst, v)
		}
	}
	return dst
}

func changeTools() []toolDef {
	var out []toolDef
	for _, g := range [][]toolDef{
		change(userCreate), change(userUpdate), change(usersNodesSet), change(userDisable), change(userEnable), change(userResetTraffic), change(deviceRevoke), change(alertMute), change(alertClose),
		change(warpRestart), change(warpReregister),
		change(nodeFix), change(rolloutStart), change(nodeUpdateSchedule), change(nodeUpdateScheduleCancel), change(updateTimezone), change(updateDownloadTimeout),
		change(rolloutPause), change(rolloutResume), change(rolloutCancel), change(nodeRollback),
		change(osRolloutStart), change(osRolloutPause), change(osRolloutResume), change(osRolloutCancel),
		change(nodeDecoy), change(nodeCheckSource),
	} {
		out = append(out, g...)
	}
	return out
}

type nodeDecoyArgs struct {
	ReasonField
	Node         string         `json:"node" jsonschema:"node id or exact name"`
	Mode         string         `json:"mode" jsonschema:"builtin, panel or own"`
	BundleBase64 string         `json:"bundle_base64,omitempty" jsonschema:"base64 ZIP or TAR static site up to 2 MiB; for own, give this or files, omitted otherwise"`
	Files        []decoyFileArg `json:"files,omitempty" jsonschema:"the own site as a list of files, when you cannot make an archive: at most 64 files and 2 MiB, one must be index.html at the top; give this or bundle_base64, omitted for other modes"`
}

var nodeDecoy = changeSpec[nodeDecoyArgs]{
	name: "node_decoy", min: ProfileAdmin, danger: true, maxArgs: maxUploadArgsJSON,
	procs: procs(adminv1connect.NodeServiceListNodesProcedure, adminv1connect.NodeServiceGetNodeProcedure,
		adminv1connect.NodeServiceSetNodeDecoyModeProcedure),
	desc: "Choose builtin, the panel's decoy site, or an own static site for one node. " +
		"For own, give the site as files (a list of {path, content} text files, or content_base64 for a small image: use this when you cannot make an archive) or as bundle_base64 (a ZIP or TAR), one of the two. " +
		"The site is small, static and self-contained: plain HTML and one style sheet, 3 to 5 pages with index.html at the top and a 404.html in the same style, every link a path from the root, " +
		"no external scripts, fonts, images, analytics, embeds or links to other sites, no forms, nothing that names a VPN, a proxy or this panel. " +
		"A model's answer is length-capped, so keep the files under about 20 KB in total (the limit is 2 MiB) and send them in one call. " +
		"When generating an own site, never repeat the subject or look of sites already made for other nodes.",
	plan: func(c *call, a nodeDecoyArgs) (*planned, error) {
		id, name, err := c.nodeRef(a.Node)
		if err != nil {
			return nil, err
		}
		r, err := c.cl.Node.GetNode(c.ctx, connect.NewRequest(&adminv1.GetNodeRequest{NodeId: id}))
		if err != nil {
			return nil, apiError(err)
		}
		node := r.Msg.GetNode()
		if node == nil {
			return nil, errors.New("node state is unavailable")
		}
		var bundle *decoy.Bundle
		switch a.Mode {
		case decoy.ModeBuiltin:
			if a.BundleBase64 != "" || len(a.Files) > 0 {
				return nil, errors.New("bundle_base64 and files are only allowed with own mode")
			}
		case decoy.ModePanel:
			if a.BundleBase64 != "" || len(a.Files) > 0 {
				return nil, errors.New("bundle_base64 and files are only allowed with own mode")
			}
			if !node.GetDecoyPanelAvailable() {
				return nil, errors.New("panel decoy site is unavailable")
			}
		case decoy.ModeOwn:
			if !node.GetDecoyOwnAvailable() {
				return nil, errors.New("own decoy sites are unavailable in this edition")
			}
			var archive []byte
			if bundle, archive, err = a.ownBundle(); err != nil {
				return nil, err
			}
			// what is stored and applied is the archive, whichever way the site came
			a.BundleBase64, a.Files = base64.StdEncoding.EncodeToString(archive), nil
		default:
			return nil, errors.New("mode must be builtin, panel or own")
		}
		facts := []Fact{{Key: "node", Value: nm(name), Untrusted: true}, {Key: "mode", Value: a.Mode}}
		summary := "Change the decoy site for one node. The owner must approve this change before it is applied."
		if bundle != nil {
			var size int
			files := bundle.Files()
			for _, f := range files {
				size += len(f.Content)
			}
			listing, err := decoyFileFacts(bundle)
			if err != nil {
				return nil, err
			}
			facts = append(facts, Fact{Key: "bundle", Value: spacedHash(bundle.Hash())},
				Fact{Key: "files", Value: fmt.Sprint(len(files))}, Fact{Key: "bytes", Value: fmt.Sprint(size)})
			facts = append(facts, listing...)
			summary = fmt.Sprintf("Change the decoy site for one node to an own static site of %d files, %d bytes. The owner must approve this change before it is applied.", len(files), size)
		}
		a.Node = id
		return &planned{Summary: summary, Facts: facts, Danger: []string{dangerFleet}, Params: a}, nil
	},
	apply: func(c *call, a nodeDecoyArgs, _ Plan) (done, error) {
		var archive []byte
		if a.Mode == decoy.ModeOwn {
			var err error
			archive, err = base64.StdEncoding.Strict().DecodeString(a.BundleBase64)
			if err != nil {
				return done{}, failure("plan_unreadable", "the stored site archive is unreadable: make a new plan")
			}
		}
		_, err := c.cl.Node.SetNodeDecoyMode(c.ctx, connect.NewRequest(&adminv1.SetNodeDecoyModeRequest{
			NodeId: a.Node, Mode: a.Mode, BundleArchive: archive,
		}))
		if err != nil {
			return done{}, apiError(err)
		}
		return doneWith("node_decoy_applied", "Node decoy site change applied."), nil
	},
}

// ---------------------------------------------------------------------------------------------------------------------
// WARP

type warpRestartArgs struct {
	ReasonField
	Node string `json:"node" jsonschema:"node id or exact name"`
}

var warpRestart = changeSpec[warpRestartArgs]{
	name: "warp_restart", min: ProfileAdmin,
	procs: procs(adminv1connect.NodeServiceListNodesProcedure, adminv1connect.NodeServiceGetNodeProcedure,
		adminv1connect.WarpServiceGetWarpProcedure, adminv1connect.WarpServiceRestartWarpProcedure),
	desc: "Restart one node's WARP tunnel. The plan names the profiles that may blink for a few seconds; no owner approval is needed.",
	plan: func(c *call, a warpRestartArgs) (*planned, error) {
		id, name, err := c.nodeRef(a.Node)
		if err != nil {
			return nil, err
		}
		node, err := c.cl.Node.GetNode(c.ctx, connect.NewRequest(&adminv1.GetNodeRequest{NodeId: id}))
		if err != nil {
			return nil, apiError(err)
		}
		switch node.Msg.GetNode().GetStatus() {
		case adminv1.NodeStatus_NODE_STATUS_ONLINE, adminv1.NodeStatus_NODE_STATUS_BLIP,
			adminv1.NodeStatus_NODE_STATUS_NO_TRAFFIC, adminv1.NodeStatus_NODE_STATUS_UPDATING:
		case adminv1.NodeStatus_NODE_STATUS_DOWN, adminv1.NodeStatus_NODE_STATUS_PENDING:
			return nil, errors.New("node is offline")
		case adminv1.NodeStatus_NODE_STATUS_RETIRED:
			return nil, errors.New("node is retired")
		default:
			return nil, errors.New("node status is unavailable")
		}
		w, err := c.cl.Warp.GetWarp(c.e.cfg.Auth.WithPlanning(c.ctx), connect.NewRequest(&adminv1.GetWarpRequest{NodeId: id}))
		if err != nil {
			return nil, apiError(err)
		}
		if w.Msg.GetAccount() == nil {
			return nil, errors.New("node has no WARP account")
		}
		if !w.Msg.GetAccount().GetEnabled() {
			return nil, errors.New("WARP account is paused")
		}
		profiles := make([]string, 0, len(w.Msg.GetInbounds()))
		for _, in := range w.Msg.GetInbounds() {
			profiles = append(profiles, nm(in.GetProfileName()))
		}
		profileList := strings.Join(profiles, ", ")
		if profileList == "" {
			profileList = "none"
		}
		return &planned{
			Summary: "Restart the WARP tunnel on one node. The listed WARP egress profiles may blink for a few seconds.",
			Facts:   []Fact{{Key: "node", Value: nm(name), Untrusted: true}, {Key: "profiles", Value: profileList, Untrusted: true}},
			Params:  warpRestartArgs{Node: id},
		}, nil
	},
	apply: func(c *call, a warpRestartArgs, _ Plan) (done, error) {
		r, err := c.cl.Warp.RestartWarp(c.ctx, connect.NewRequest(&adminv1.RestartWarpRequest{NodeId: a.Node}))
		if err != nil {
			return done{}, apiError(err)
		}
		if !r.Msg.GetConfirmed() {
			return doneWith("warp_restart_unconfirmed", "Restart sent, but the node did not confirm the pause before resume."), nil
		}
		return doneWith("warp_restarted", "WARP tunnel restarted."), nil
	},
}

type warpReregisterArgs struct {
	ReasonField
	Node string `json:"node" jsonschema:"node id or exact name"`
}

var warpReregister = changeSpec[warpReregisterArgs]{
	name: "warp_reregister", min: ProfileAdmin, danger: true,
	procs: procs(adminv1connect.NodeServiceListNodesProcedure, adminv1connect.WarpServiceGetWarpProcedure,
		adminv1connect.WarpServiceRegisterWarpProcedure),
	desc: "Register a new anonymous WARP device in place of the node's current account. This changes its WARP exit IP and accepts Cloudflare's terms after the owner approves the plan.",
	plan: func(c *call, a warpReregisterArgs) (*planned, error) {
		id, name, err := c.nodeRef(a.Node)
		if err != nil {
			return nil, err
		}
		w, err := c.cl.Warp.GetWarp(c.e.cfg.Auth.WithPlanning(c.ctx), connect.NewRequest(&adminv1.GetWarpRequest{NodeId: id}))
		if err != nil {
			return nil, apiError(err)
		}
		if w.Msg.GetAccount() == nil {
			return nil, errors.New("node has no WARP account to replace")
		}
		if !w.Msg.GetAgentSupports() {
			return nil, errors.New("node agent does not support WARP")
		}
		profiles := make([]string, 0, len(w.Msg.GetInbounds()))
		for _, in := range w.Msg.GetInbounds() {
			profiles = append(profiles, nm(in.GetProfileName()))
		}
		profileList := strings.Join(profiles, ", ")
		if profileList == "" {
			profileList = "none"
		}
		return &planned{
			Summary: "Register a new anonymous WARP device to replace the current account on one node. This changes the node's WARP exit IP and accepts Cloudflare's terms for this account after owner approval.",
			Facts: []Fact{
				{Key: "node", Value: nm(name), Untrusted: true},
				{Key: "profiles", Value: profileList, Untrusted: true},
				codedFact("effect", "", "warp_reregister"),
				{Key: "terms_url", Value: warp.TOSURL},
			},
			Danger: []string{dangerStepUp}, Params: warpReregisterArgs{Node: id},
		}, nil
	},
	apply: func(c *call, a warpReregisterArgs, _ Plan) (done, error) {
		_, err := c.cl.Warp.RegisterWarp(c.ctx, connect.NewRequest(&adminv1.RegisterWarpRequest{
			NodeId: a.Node, AcceptTos: true, TosUrlShown: warp.TOSURL, ReplaceExisting: true,
		}))
		if err != nil {
			return done{}, apiError(err)
		}
		return doneWith("warp_registered", "New WARP device registered, replacing the previous account."), nil
	},
}

func fmtBytes(n uint64) string {
	switch {
	case n == 0:
		return "unlimited"
	case n >= 1<<30:
		return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GiB"
	case n >= 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MiB"
	}
	return strconv.FormatUint(n, 10) + " bytes"
}

func fmtTime(unix int64) string {
	if unix == 0 {
		return "never"
	}
	return time.Unix(unix, 0).UTC().Format("2006-01-02 15:04 UTC")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// codedFact is a line in the panel's own words with the code and values the owner's UI words it by (Fact.Code); value
// stays the English line the agent reads.
func codedFact(key, value, code string, kv ...string) Fact {
	f := Fact{Key: key, Value: value, Code: code}
	if len(kv) > 0 {
		f.Params = map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			f.Params[kv[i]] = kv[i+1]
		}
	}
	return f
}

// changeFact is "from -> to" of one field of a user update; from and to are the raw values (bytes, unix, a reset name).
func changeFact(key, value, from, to string) Fact {
	return codedFact(key, value, "change", "from", from, "to", to)
}

func quotaFact(bytes uint64, reset string) Fact {
	return codedFact("quota", fmtBytes(bytes)+", reset "+reset, "quota", "bytes", strconv.FormatUint(bytes, 10), "reset", reset)
}

func termFact(days uint32) Fact {
	if days == 0 {
		return codedFact("term", "never expires", "never")
	}
	return codedFact("term", plural(int(days), "day", "days"), "days", "n", strconv.Itoa(int(days)))
}

// appsFact is the apps of a new user: "default" when the request named none.
func appsFact(named *appsArg, resolved appsOn) Fact {
	if named == nil {
		return codedFact("apps", "default", "default")
	}
	return codedFact("apps", resolved.text(), resolved.code())
}

func nodesFact(key string, n *nodesArg) Fact {
	if w := n.word(); w != "all" {
		return codedFact(key, n.text(), "some", "n", w)
	}
	return codedFact(key, n.text(), "all")
}

func secondsFact(key string, s uint32) Fact {
	return codedFact(key, strconv.FormatUint(uint64(s), 10)+" s", "seconds", "n", strconv.FormatUint(uint64(s), 10))
}

func timeFact(key string, unix int64) Fact {
	return codedFact(key, fmtTime(unix), "time", "unix", strconv.FormatInt(unix, 10))
}

// uniqueIDs checks a list of ids: 1..maxIDs, well formed, without repeats (repeats are dropped).
func uniqueIDs(what string, ids []string, allowEmpty bool) ([]string, error) {
	if len(ids) == 0 && !allowEmpty {
		return nil, errors.New(what + ": at least one id")
	}
	if len(ids) > maxIDs {
		return nil, fmt.Errorf("%s: at most %d ids at once", what, maxIDs)
	}
	var out []string
	for _, id := range ids {
		if err := validID(what, id); err != nil {
			return nil, err
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

func nodeTargetIDs(what string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, errors.New(what + ": at least one node id")
	}
	if len(ids) > maxMCPNodeTargets {
		return nil, fmt.Errorf("%s: at most %d nodes at once", what, maxMCPNodeTargets)
	}
	out, err := uniqueIDs(what, ids, false)
	if err != nil {
		return nil, err
	}
	if len(out) != len(ids) {
		return nil, errors.New(what + ": duplicate node id")
	}
	return out, nil
}

func quotaReset(s string) (adminv1.QuotaReset, error) {
	switch s {
	case "":
		return adminv1.QuotaReset_QUOTA_RESET_UNSPECIFIED, nil
	case "none":
		return adminv1.QuotaReset_QUOTA_RESET_NONE, nil
	case "day":
		return adminv1.QuotaReset_QUOTA_RESET_DAY, nil
	case "week":
		return adminv1.QuotaReset_QUOTA_RESET_WEEK, nil
	case "month":
		return adminv1.QuotaReset_QUOTA_RESET_MONTH, nil
	case "rolling_month":
		return adminv1.QuotaReset_QUOTA_RESET_ROLLING_MONTH, nil
	}
	return 0, errors.New("quota_reset: none, day, week, month or rolling_month")
}

// appsArg names the apps to switch. A field left out keeps the user's current value (on a new user: Happ and AmneziaVPN on,
// Telegram off), so turning one app on or off touches that app alone.
type appsArg struct {
	Happ     *bool `json:"happ,omitempty" jsonschema:"the subscription link (Happ and the other link apps)"`
	Amnezia  *bool `json:"amnezia,omitempty" jsonschema:"AmneziaVPN keys"`
	Telegram *bool `json:"telegram,omitempty" jsonschema:"the Telegram proxy (MTProto): the person gets a key and tg:// links; switching it off revokes the key"`
	Mistgate *bool `json:"mistgate,omitempty" jsonschema:"the Mistgate desktop app, a key for each device; it rides on the subscription link and works only while happ is on too; switching it off refuses new connections and gives the devices already connected no servers (their keys are kept)"`
}

// appsOn is the three toggles of a user, every one decided.
type appsOn struct{ Happ, Amnezia, Telegram, Mistgate bool }

// newUserApps is what a user gets when the apps are not named.
var newUserApps = appsOn{Happ: true, Amnezia: true, Mistgate: true}

func appsOf(u *adminv1.User) appsOn {
	return appsOn{Happ: u.GetApps().GetHapp(), Amnezia: u.GetApps().GetAmnezia(), Telegram: u.GetApps().GetTelegram(), Mistgate: mistgateOn(u.GetApps())}
}

// over is the toggles with the fields of a laid over base; a == nil is base.
func (a *appsArg) over(base appsOn) appsOn {
	if a == nil {
		return base
	}
	if a.Happ != nil {
		base.Happ = *a.Happ
	}
	if a.Amnezia != nil {
		base.Amnezia = *a.Amnezia
	}
	if a.Telegram != nil {
		base.Telegram = *a.Telegram
	}
	if a.Mistgate != nil {
		base.Mistgate = *a.Mistgate
	}
	return base
}

// mistgateOn is the Mistgate app switch of the toggles a user came with; the panel always sends it, and a toggle set without it
// (an older panel) is the default: on.
func mistgateOn(a *adminv1.AppToggles) bool { return a == nil || a.Mistgate == nil || a.GetMistgate() }

// onOff is a switch as the facts word it.
func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// explicit is a with every toggle set to the value of o: what a plan stores, so that the apply does what the plan said whatever
// the user looks like by then.
func (o appsOn) explicit() *appsArg {
	return &appsArg{Happ: &o.Happ, Amnezia: &o.Amnezia, Telegram: &o.Telegram, Mistgate: &o.Mistgate}
}

type nodesArg struct {
	All     bool     `json:"all,omitempty" jsonschema:"true: every node, including nodes added later"`
	NodeIDs []string `json:"node_ids,omitempty"`
}

// proto is the toggles to send; nil (the panel's default) when the apps were not named at all. On a change, give a plan's
// explicit toggles.
func (a *appsArg) proto() *adminv1.AppToggles {
	if a == nil {
		return nil
	}
	o := a.over(newUserApps)
	return &adminv1.AppToggles{Happ: o.Happ, Amnezia: o.Amnezia, Telegram: o.Telegram, Mistgate: &o.Mistgate}
}

func (n *nodesArg) proto() *adminv1.NodeSelection {
	if n == nil {
		return nil
	}
	return &adminv1.NodeSelection{All: n.All, NodeIds: n.NodeIDs}
}

// check refuses toggles with neither Happ nor AmneziaVPN on (Telegram is added to one of them, it cannot stand alone).
func (o appsOn) check() error {
	if !o.Happ && !o.Amnezia {
		return errors.New("apps: at least one of happ and amnezia must be on (telegram comes in addition)")
	}
	return nil
}

func (n *nodesArg) check() error {
	if n == nil {
		return nil
	}
	if n.All && len(n.NodeIDs) > 0 {
		return errors.New("nodes: either all or a list, not both")
	}
	if !n.All && len(n.NodeIDs) == 0 {
		return errors.New("nodes: all=true or a list of node ids")
	}
	_, err := uniqueIDs("nodes.node_ids", n.NodeIDs, true)
	return err
}

func (o appsOn) text() string {
	var s string
	switch {
	case o.Happ && o.Amnezia:
		s = "Subscription link and AmneziaVPN keys"
	case o.Happ:
		s = "Subscription link only"
	default:
		s = "AmneziaVPN keys only"
	}
	if o.Telegram {
		s += " and the Telegram proxy"
	}
	return s
}

func (n *nodesArg) text() string {
	switch {
	case n == nil || n.All:
		return "all nodes"
	}
	return plural(len(n.NodeIDs), "node", "nodes")
}

// code is the ways as the owner's UI words them: both, happ (the subscription link), amnezia (the keys), each with
// "+telegram" when the Telegram proxy is on.
func (o appsOn) code() string {
	c := "amnezia"
	switch {
	case o.Happ && o.Amnezia:
		c = "both"
	case o.Happ:
		c = "happ"
	}
	if o.Telegram {
		c += "+telegram"
	}
	return c
}

// word is "all" or how many nodes.
func (n *nodesArg) word() string {
	if n == nil || n.All {
		return "all"
	}
	return strconv.Itoa(len(n.NodeIDs))
}

func checkName(s string) error {
	if uuidShape.MatchString(s) {
		return errors.New("name looks like a credential id")
	}
	if clean(s, 1000) != strings.TrimSpace(s) || s == "" || len([]rune(s)) > 64 {
		return errors.New("name: 1 to 64 characters, no control characters")
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------------
// user_create

type userCreateArgs struct {
	ReasonField
	Name          string    `json:"name" jsonschema:"1 to 64 characters, unique ignoring case"`
	GroupID       string    `json:"group_id" jsonschema:"required by the panel: the group of the new user (users_search shows the group id of existing users)"`
	QuotaBytes    uint64    `json:"quota_bytes,omitempty" jsonschema:"traffic quota in bytes; 0 = unlimited"`
	QuotaReset    string    `json:"quota_reset,omitempty" jsonschema:"none, day, week, month (default) or rolling_month"`
	TermDays      uint32    `json:"term_days,omitempty" jsonschema:"valid for this many days from now; 0 = never expires"`
	DeviceLimit   uint32    `json:"device_limit,omitempty" jsonschema:"0 = the panel's default"`
	Apps          *appsArg  `json:"apps,omitempty" jsonschema:"absent = Happ and AmneziaVPN on, Telegram off; a field left out of it keeps that default"`
	Nodes         *nodesArg `json:"nodes,omitempty" jsonschema:"absent = all nodes"`
	SpeedLimitBps uint64    `json:"speed_limit_bps,omitempty" jsonschema:"per person: all the devices of the user together on one node (so two nodes at once can reach twice this); 0 = no limit"`
	// DeviceSpeedLimitBps is the other limit: each device of the user alone. Both can be set; a device is held to the lower.
	DeviceSpeedLimitBps uint64 `json:"device_speed_limit_bps,omitempty" jsonschema:"per device: no single device of the user goes faster than this; 0 = no separate device limit"`
	DNSPresetID         string `json:"dns_preset_id,omitempty"`
}

var userCreate = changeSpec[userCreateArgs]{
	name: "user_create", min: ProfileOperator,
	procs: procs(adminv1connect.UserServiceListUsersProcedure, adminv1connect.UserServiceCreateUserProcedure,
		adminv1connect.GroupServiceListGroupsProcedure, adminv1connect.DnsServiceListDnsPresetsProcedure,
		adminv1connect.SubscriptionServiceGetSubscriptionSettingsProcedure, adminv1connect.NodeServiceListNodesProcedure),
	desc: "Create a user. The subscription link is never shown to agents: the owner copies it in the admin panel.",
	plan: func(c *call, a userCreateArgs) (*planned, error) {
		if err := checkName(a.Name); err != nil {
			return nil, err
		}
		if _, err := quotaReset(a.QuotaReset); err != nil {
			return nil, err
		}
		if a.TermDays > 3650 || a.DeviceLimit > 100 {
			return nil, errors.New("term_days is at most 3650 and device_limit at most 100")
		}
		if err := validID("group_id", a.GroupID); err != nil {
			return nil, err
		}
		group, err := c.groupByID(a.GroupID)
		if err != nil {
			return nil, err
		}
		if a.DNSPresetID != "" {
			if err := validID("dns_preset_id", a.DNSPresetID); err != nil {
				return nil, err
			}
		}
		apps := a.Apps.over(newUserApps)
		if err := apps.check(); err != nil {
			return nil, err
		}
		if err := a.Nodes.check(); err != nil {
			return nil, err
		}
		dnsPresetID := a.DNSPresetID
		dnsSource := "user override"
		if dnsPresetID == "" {
			dnsPresetID = group.GetDnsPresetId()
			dnsSource = "group default"
		}
		if dnsPresetID == "" {
			settings, err := c.subscriptionSnapshot()
			if err != nil {
				return nil, err
			}
			dnsPresetID = settings.settings.GetDefaultDnsPresetId()
			dnsSource = "instance default"
		}
		dnsPresetName := ""
		if dnsPresetID != "" {
			preset, err := c.dnsPreset(dnsPresetID)
			if err != nil {
				return nil, err
			}
			dnsPresetName = preset.GetName()
		} else {
			presets, err := c.cl.DNS.ListDnsPresets(c.ctx, connect.NewRequest(&adminv1.ListDnsPresetsRequest{}))
			if err != nil {
				return nil, apiError(err)
			}
			for _, preset := range presets.Msg.GetPresets() {
				if preset.GetIsDefault() {
					dnsPresetName = preset.GetName()
					break
				}
			}
			if dnsPresetName == "" {
				dnsPresetName = "bundled default"
			}
		}
		r, err := c.cl.User.ListUsers(c.ctx, connect.NewRequest(&adminv1.ListUsersRequest{Query: a.Name, PageSize: maxUsersPage}))
		if err != nil {
			return nil, apiError(err)
		}
		for _, u := range r.Msg.GetUsers() {
			if strings.EqualFold(u.GetName(), a.Name) {
				return nil, errors.New("a user with this name already exists")
			}
		}
		reset := a.QuotaReset
		if reset == "" {
			reset = "month"
		}
		term := "never expires"
		if a.TermDays > 0 {
			term = plural(int(a.TermDays), "day", "days")
		}
		summary := fmt.Sprintf("Create one user with a %s quota (reset: %s), term: %s, on %s.", fmtBytes(a.QuotaBytes), reset, term, a.Nodes.text())
		deviceLimit := a.DeviceLimit
		deviceLimitLabel := strconv.FormatUint(uint64(deviceLimit), 10)
		if deviceLimit == 0 {
			deviceLimitLabel = "5 (panel default)"
		}
		facts := []Fact{
			{Key: "name", Value: nm(a.Name), Untrusted: true},
			{Key: "group", Value: nm(group.GetName()), Untrusted: true},
			{Key: "device_limit", Value: deviceLimitLabel},
			{Key: "dns_preset", Value: nm(dnsPresetName) + " (" + dnsSource + ")", Untrusted: true},
			quotaFact(a.QuotaBytes, reset),
			termFact(a.TermDays),
			appsFact(a.Apps, apps),
			nodesFact("nodes", a.Nodes),
		}
		if a.Apps != nil && a.Apps.Mistgate != nil {
			facts = append(facts, codedFact("app_mistgate", onOff(apps.Mistgate), onOff(apps.Mistgate)))
		}
		named, err := c.nodeNameFacts("nodes", a.Nodes)
		if err != nil {
			return nil, err
		}
		facts = append(facts, named...)
		if a.SpeedLimitBps > 0 || a.DeviceSpeedLimitBps > 0 {
			summary += " Speed limits: " + speedLimitsText(a.SpeedLimitBps, a.DeviceSpeedLimitBps) + "."
			facts = append(facts,
				Fact{Key: "speed_limit", Value: fmt.Sprintf("%d bit/s per person on one node (0 = none)", a.SpeedLimitBps)},
				Fact{Key: "device_speed_limit", Value: fmt.Sprintf("%d bit/s per device (0 = none)", a.DeviceSpeedLimitBps)})
		}
		return &planned{Summary: summary, Facts: facts}, nil
	},
	apply: func(c *call, a userCreateArgs, _ Plan) (done, error) {
		reset, _ := quotaReset(a.QuotaReset)
		r, err := c.cl.User.CreateUser(c.ctx, connect.NewRequest(&adminv1.CreateUserRequest{
			Name: a.Name, GroupId: a.GroupID, QuotaBytes: a.QuotaBytes, QuotaReset: reset, TermDays: a.TermDays,
			DeviceLimit: a.DeviceLimit, Apps: a.Apps.proto(), Nodes: a.Nodes.proto(), SpeedLimitBps: a.SpeedLimitBps, DeviceSpeedLimitBps: a.DeviceSpeedLimitBps, DnsPresetId: a.DNSPresetID,
		}))
		if err != nil {
			return done{}, apiError(err)
		}
		// The link is a credential: CreateUser does not return it to a token, and nothing of it is read here.
		return doneWith("user_created", fmt.Sprintf("User created (id %s). The subscription link is not shown to agents; the owner copies it in the admin panel.",
			r.Msg.GetUser().GetId())), nil
	},
}

// nodeNameFacts names the nodes of a list; nothing for all nodes.
func (c *call) nodeNameFacts(key string, n *nodesArg) ([]Fact, error) {
	if n == nil || n.All {
		return nil, nil
	}
	nodes, err := c.listNodes()
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, x := range nodes {
		names[x.GetId()] = x.GetName()
	}
	out := make([]string, len(n.NodeIDs))
	for i, id := range n.NodeIDs {
		out[i] = nm(valueOrDefault(names[id], id))
	}
	return approvalTextFacts(key, strings.Join(out, ", "))
}

// speedLimitsText names the two speed limits of a user: per person on one node, per device.
func speedLimitsText(person, device uint64) string {
	word := func(bps uint64) string {
		if bps == 0 {
			return "none"
		}
		return fmt.Sprintf("%d bit/s", bps)
	}
	return word(person) + " per person on one node, " + word(device) + " per device"
}

// ---------------------------------------------------------------------------------------------------------------------
// user_update

type userUpdateArgs struct {
	ReasonField
	UserID           string    `json:"user_id"`
	Name             *string   `json:"name,omitempty"`
	SubscriptionName *string   `json:"subscription_name,omitempty" jsonschema:"name shown on the public subscription page; empty uses the account name"`
	GroupID          *string   `json:"group_id,omitempty" jsonschema:"the MAIN group id (users_search shows it as group_id): it decides DNS, the Mihomo template, the response headers and the colour as well as access. The old main group is left unless add_group_ids names it"`
	AddGroupIDs      []string  `json:"add_group_ids,omitempty" jsonschema:"group ids to add as EXTRA groups (groups_list): the person also gets what each gives, a profile on a node when one and the same group holds the profile and gets the node. An extra group adds access only. A group that is the main group is skipped; at most 16 groups in all"`
	RemoveGroupIDs   []string  `json:"remove_group_ids,omitempty" jsonschema:"extra group ids to take the person out of (not the main group: change group_id for that). With group_id and add_group_ids it makes B the main group and keeps A: group_id B, add_group_ids [A]"`
	QuotaBytes       *uint64   `json:"quota_bytes,omitempty" jsonschema:"0 = unlimited"`
	QuotaReset       *string   `json:"quota_reset,omitempty" jsonschema:"none, day, week, month or rolling_month"`
	ExpiresUnix      *int64    `json:"expires_unix,omitempty" jsonschema:"unix seconds; 0 = never. A future date lifts 'expired'"`
	DeviceLimit      *uint32   `json:"device_limit,omitempty"`
	Apps             *appsArg  `json:"apps,omitempty"`
	Nodes            *nodesArg `json:"nodes,omitempty"`
	SpeedLimitBps    *uint64   `json:"speed_limit_bps,omitempty" jsonschema:"per person: all the devices of the user together on one node; 0 = remove the limit"`
	// DeviceSpeedLimitBps is the per-device limit: each device of the user alone.
	DeviceSpeedLimitBps *uint64 `json:"device_speed_limit_bps,omitempty" jsonschema:"per device: no single device goes faster than this; 0 = remove the limit"`
	DNSPresetID         *string `json:"dns_preset_id,omitempty" jsonschema:"empty string = inherit"`
	// PagePassword changes the password of the person's own page. The password is never shown to you or stored: the owner reads a new one in the admin panel.
	PagePassword *string `json:"page_password,omitempty" jsonschema:"what to do with the password the person's own page asks for: change (a new password, the link and the apps stay the same; the old password and every browser that entered it stop working), remove (the page opens on the link alone, with no question) or restore (ask for a password again, a new one). You never see the password; the owner reads it in the admin panel"`
}

// pagePasswordAction is the API's word for what user_update does to the page password.
func pagePasswordAction(word string) (adminv1.PagePasswordAction, error) {
	switch word {
	case "change":
		return adminv1.PagePasswordAction_PAGE_PASSWORD_ACTION_CHANGE, nil
	case "remove":
		return adminv1.PagePasswordAction_PAGE_PASSWORD_ACTION_REMOVE, nil
	case "restore":
		return adminv1.PagePasswordAction_PAGE_PASSWORD_ACTION_RESTORE, nil
	}
	return 0, errors.New("page_password must be change, remove or restore")
}

func checkSubscriptionName(name string) error {
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 || strings.ContainsFunc(name, unicode.IsControl) {
		return errors.New("subscription_name must be at most 64 characters without control characters")
	}
	return nil
}

var userUpdate = changeSpec[userUpdateArgs]{
	name: "user_update", min: ProfileOperator,
	procs: procs(adminv1connect.UserServiceGetUserProcedure, adminv1connect.UserServiceUpdateUserProcedure, adminv1connect.GroupServiceListGroupsProcedure, adminv1connect.NodeServiceListNodesProcedure),
	desc:  "Change a user's account name, public subscription-page name, main group, extra groups (add_group_ids, remove_group_ids: the person gets what all their groups give; the plan lists the profiles and nodes they gain and lose), quota, expiry, device limit, apps (Happ link, AmneziaVPN keys, Telegram proxy, Mistgate app), nodes, speed limit or DNS preset. Only the fields you give change, inside apps too. The password of the person's own page can be changed, removed or restored (page_password); you never see it. " + tokenUserChangeDescription,
	plan: func(c *call, a userUpdateArgs) (*planned, error) {
		cur, err := c.getUser(a.UserID)
		if err != nil {
			return nil, err
		}
		u := cur.GetUser()
		var facts []Fact
		add := func(key, value string, untrusted bool) {
			facts = append(facts, Fact{Key: key, Value: value, Untrusted: untrusted})
		}
		change := func(key, value, from, to string) { facts = append(facts, changeFact(key, value, from, to)) }
		add("user", nm(u.GetName()), true)
		n := 0
		if a.Name != nil {
			if err := checkName(*a.Name); err != nil {
				return nil, err
			}
			add("name", nm(u.GetName())+" -> "+nm(*a.Name), true)
			n++
		}
		if a.SubscriptionName != nil {
			if err := checkSubscriptionName(*a.SubscriptionName); err != nil {
				return nil, err
			}
			add("subscription_name", nm(u.GetSubscriptionName())+" -> "+nm(strings.TrimSpace(*a.SubscriptionName)), true)
			n++
		}
		if a.GroupID != nil {
			if err := validID("group_id", *a.GroupID); err != nil {
				return nil, err
			}
			add("group", nm(u.GetGroupName())+" -> group id "+clean(*a.GroupID, 80), true)
			n++
		}
		if len(a.AddGroupIDs)+len(a.RemoveGroupIDs) > 0 {
			addIDs, err := uniqueIDs("add_group_ids", a.AddGroupIDs, true)
			if err != nil {
				return nil, err
			}
			removeIDs, err := uniqueIDs("remove_group_ids", a.RemoveGroupIDs, true)
			if err != nil {
				return nil, err
			}
			a.AddGroupIDs, a.RemoveGroupIDs = addIDs, removeIDs
			groups, err := c.groups()
			if err != nil {
				return nil, err
			}
			names := map[string]string{}
			for _, g := range groups {
				names[g.GetId()] = g.GetName()
			}
			list := func(ids []string) (string, error) {
				var out []string
				for _, id := range ids {
					name, ok := names[id]
					if !ok {
						return "", fmt.Errorf("no group with id %s (group ids are in groups_list)", clean(id, 60))
					}
					out = append(out, nm(name))
				}
				return strings.Join(out, ", "), nil
			}
			if len(addIDs) > 0 {
				v, err := list(addIDs)
				if err != nil {
					return nil, err
				}
				facts = append(facts, Fact{Key: "groups_added", Value: v, Untrusted: true})
			}
			if len(removeIDs) > 0 {
				v, err := list(removeIDs)
				if err != nil {
					return nil, err
				}
				facts = append(facts, Fact{Key: "groups_removed", Value: v, Untrusted: true})
			}
			n++
		}
		if a.GroupID != nil || len(a.AddGroupIDs)+len(a.RemoveGroupIDs) > 0 {
			// what the groups do to the person: the panel checks the change (refusals come as they are) and says the profiles and nodes
			r, err := c.cl.User.UpdateUser(c.e.cfg.Auth.WithPlanning(c.ctx), connect.NewRequest(&adminv1.UpdateUserRequest{
				UserId: a.UserID, GroupId: a.GroupID, AddGroupIds: a.AddGroupIDs, RemoveGroupIds: a.RemoveGroupIDs, DryRun: true,
			}))
			if err != nil {
				return nil, apiError(err)
			}
			nodeFacts, err := c.accessImpactFacts(r.Msg.GetImpact())
			if err != nil {
				return nil, err
			}
			facts = append(facts, nodeFacts...)
		}
		if a.QuotaBytes != nil {
			change("quota", fmtBytes(u.GetQuotaBytes())+" -> "+fmtBytes(*a.QuotaBytes), strconv.FormatUint(u.GetQuotaBytes(), 10), strconv.FormatUint(*a.QuotaBytes, 10))
			n++
		}
		if a.QuotaReset != nil {
			if _, err := quotaReset(*a.QuotaReset); err != nil {
				return nil, err
			}
			was := enumName("QUOTA_RESET_", u.GetQuotaReset().String())
			change("quota_reset", was+" -> "+*a.QuotaReset, was, *a.QuotaReset)
			n++
		}
		if a.ExpiresUnix != nil {
			if *a.ExpiresUnix < 0 {
				return nil, errors.New("expires_unix cannot be negative")
			}
			change("expires", fmtTime(u.GetExpiresUnix())+" -> "+fmtTime(*a.ExpiresUnix), strconv.FormatInt(u.GetExpiresUnix(), 10), strconv.FormatInt(*a.ExpiresUnix, 10))
			n++
		}
		if a.DeviceLimit != nil {
			if *a.DeviceLimit > 100 {
				return nil, errors.New("device_limit is at most 100")
			}
			change("device_limit", fmt.Sprintf("%d -> %d", u.GetDeviceLimit(), *a.DeviceLimit), strconv.Itoa(int(u.GetDeviceLimit())), strconv.Itoa(int(*a.DeviceLimit)))
			n++
		}
		if a.Apps != nil {
			was := appsOf(u)
			now := a.Apps.over(was) // a field left out keeps the user's value
			if err := now.check(); err != nil {
				return nil, err
			}
			// The Mistgate app has a fact of its own (the three words of "apps" would otherwise double): named alone, it is the only one.
			if a.Apps.Happ != nil || a.Apps.Amnezia != nil || a.Apps.Telegram != nil || a.Apps.Mistgate == nil {
				change("apps", was.text()+" -> "+now.text(), was.code(), now.code())
			}
			if a.Apps.Mistgate != nil {
				change("app_mistgate", onOff(was.Mistgate)+" -> "+onOff(now.Mistgate), onOff(was.Mistgate), onOff(now.Mistgate))
			}
			a.Apps = now.explicit()
			n++
		}
		if a.Nodes != nil {
			if err := a.Nodes.check(); err != nil {
				return nil, err
			}
			was := &nodesArg{All: u.GetNodes().GetAll(), NodeIDs: u.GetNodes().GetNodeIds()}
			change("nodes", was.text()+" -> "+a.Nodes.text(), was.word(), a.Nodes.word())
			// both lists by name: two of one length read the same as a count, and the nodes that go are half of the change
			for _, l := range []struct {
				key  string
				list *nodesArg
			}{{"nodes before", was}, {"nodes after", a.Nodes}} {
				named, err := c.nodeNameFacts(l.key, l.list)
				if err != nil {
					return nil, err
				}
				facts = append(facts, named...)
			}
			n++
		}
		if a.SpeedLimitBps != nil {
			change("speed_limit", fmt.Sprintf("per person on one node: %d -> %d bit/s (0 = none)", u.GetSpeedLimitBps(), *a.SpeedLimitBps),
				strconv.FormatUint(u.GetSpeedLimitBps(), 10), strconv.FormatUint(*a.SpeedLimitBps, 10))
			n++
		}
		if a.DeviceSpeedLimitBps != nil {
			change("device_speed_limit", fmt.Sprintf("per device: %d -> %d bit/s (0 = none)", u.GetDeviceSpeedLimitBps(), *a.DeviceSpeedLimitBps),
				strconv.FormatUint(u.GetDeviceSpeedLimitBps(), 10), strconv.FormatUint(*a.DeviceSpeedLimitBps, 10))
			n++
		}
		if a.DNSPresetID != nil {
			if *a.DNSPresetID != "" {
				if err := validID("dns_preset_id", *a.DNSPresetID); err != nil {
					return nil, err
				}
			}
			add("dns_preset", clean(u.GetDnsPresetId(), 80)+" -> "+clean(*a.DNSPresetID, 80), false)
			n++
		}
		if a.PagePassword != nil {
			if _, err := pagePasswordAction(*a.PagePassword); err != nil {
				return nil, err
			}
			switch word := *a.PagePassword; {
			case word == "change" && u.GetPageOpen():
				return nil, errors.New("the person's page has no password now (it was removed): use page_password restore to ask for one again")
			case word == "remove" && u.GetPageOpen(), word == "restore" && !u.GetPageOpen():
				return nil, errors.New("nothing to change: the page password is already " + map[string]string{"remove": "removed", "restore": "asked for"}[word])
			}
			// The password is computed from the link and a number, so the plan has none to show; the owner copies a new one in the admin panel.
			switch *a.PagePassword {
			case "change":
				facts = append(facts, codedFact("page_password", "change", "page_password_change"))
			case "remove":
				facts = append(facts, codedFact("page_password", "remove", "page_password_remove"))
			default:
				facts = append(facts, codedFact("page_password", "restore", "page_password_restore"))
			}
			n++
		}
		if n == 0 {
			return nil, errors.New("nothing to change: give at least one field")
		}
		danger, budgetFacts, err := c.userChangeBudget(1)
		if err != nil {
			return nil, err
		}
		facts = append(facts, budgetFacts...)
		return &planned{Summary: "Change " + plural(n, "setting", "settings") + " of one user.", Facts: facts, Danger: danger, Params: a}, nil
	},
	apply: func(c *call, a userUpdateArgs, _ Plan) (done, error) {
		req := &adminv1.UpdateUserRequest{
			UserId: a.UserID, Name: a.Name, SubscriptionName: a.SubscriptionName, GroupId: a.GroupID, AddGroupIds: a.AddGroupIDs, RemoveGroupIds: a.RemoveGroupIDs, QuotaBytes: a.QuotaBytes, ExpiresUnix: a.ExpiresUnix,
			DeviceLimit: a.DeviceLimit, Apps: a.Apps.proto(), Nodes: a.Nodes.proto(), SpeedLimitBps: a.SpeedLimitBps, DeviceSpeedLimitBps: a.DeviceSpeedLimitBps, DnsPresetId: a.DNSPresetID,
		}
		if a.QuotaReset != nil {
			q, _ := quotaReset(*a.QuotaReset)
			req.QuotaReset = &q
		}
		if a.PagePassword != nil {
			req.PagePasswordAction, _ = pagePasswordAction(*a.PagePassword)
		}
		if _, err := c.cl.User.UpdateUser(c.ctx, connect.NewRequest(req)); err != nil {
			if connect.CodeOf(err) == connect.CodeAborted { // the panel refuses a write over a person who changed after the read (stale_user)
				return done{}, failure("changed_since_plan", "the user changed after the plan; make a new plan")
			}
			return done{}, apiError(err)
		}
		return doneWith("user_updated", "User updated."), nil
	},
}

// accessImpactFacts words what a change of a person's groups does to their access, by name: the profiles and the nodes they
// gain and lose (profiles_gained, nodes_gained, profiles_lost, nodes_lost). Nothing for no impact.
func (c *call) accessImpactFacts(imp *adminv1.AccessImpact) ([]Fact, error) {
	if imp == nil {
		return nil, nil
	}
	nodeNames := map[string]string{}
	if len(imp.GetGainedNodeIds())+len(imp.GetLostNodeIds()) > 0 {
		nodes, err := c.listNodes()
		if err != nil {
			return nil, err
		}
		for _, n := range nodes {
			nodeNames[n.GetId()] = n.GetName()
		}
	}
	var facts []Fact
	profiles := func(ps []*adminv1.ImpactProfile) string {
		var out []string
		for _, p := range ps {
			out = append(out, nm(p.GetName()))
		}
		return strings.Join(out, ", ")
	}
	nodes := func(ids []string) string {
		var out []string
		for _, id := range ids {
			out = append(out, nm(valueOrDefault(nodeNames[id], id)))
		}
		return strings.Join(out, ", ")
	}
	if v := profiles(imp.GetGained()); v != "" {
		facts = append(facts, Fact{Key: "profiles_gained", Value: v, Untrusted: true})
	}
	if v := nodes(imp.GetGainedNodeIds()); v != "" {
		facts = append(facts, Fact{Key: "nodes_gained", Value: v, Untrusted: true})
	}
	if v := profiles(imp.GetLost()); v != "" {
		facts = append(facts, Fact{Key: "profiles_lost", Value: v, Untrusted: true})
	}
	if v := nodes(imp.GetLostNodeIds()); v != "" {
		facts = append(facts, Fact{Key: "nodes_lost", Value: v, Untrusted: true})
	}
	return facts, nil
}

// ---------------------------------------------------------------------------------------------------------------------
// user_disable, user_enable

type usersArgs struct {
	ReasonField
	UserIDs []string `json:"user_ids" jsonschema:"1 to 50 user ids"`
}

func usersPlan(enable bool) func(c *call, a usersArgs) (*planned, error) {
	return func(c *call, a usersArgs) (*planned, error) {
		ids, err := uniqueIDs("user_ids", a.UserIDs, false)
		if err != nil {
			return nil, err
		}
		var facts []Fact
		changes := 0 // the people a disable really disables: what the panel will count
		for _, id := range ids {
			r, err := c.getUser(id)
			if err != nil {
				return nil, err
			}
			if r.GetUser().GetStatus() != adminv1.UserStatus_USER_STATUS_DISABLED {
				changes++
			}
			facts = append(facts, Fact{Key: "users", Value: nm(r.GetUser().GetName()), Untrusted: true})
		}
		verb, effect, code := "Disable", "their connections end and their devices are dropped from the nodes", "disable"
		// Enabling gives access back: it is not counted against the token's hourly limit and never waits for the owner
		// because of how many people it names. Disabling is counted, and more than MaxUnattendedBulk at once waits.
		var danger []string
		var budgetFacts []Fact
		if enable {
			verb, effect, code = "Enable", "they can connect again", "enable"
		} else {
			var err error
			if danger, budgetFacts, err = c.userChangeBudget(changes); err != nil {
				return nil, err
			}
			if len(ids) > MaxUnattendedBulk {
				danger = mergeDanger(danger, dangerBulk)
			}
		}
		return &planned{
			Summary: verb + " " + plural(len(ids), "user", "users") + ": " + effect + ".",
			Facts: append([]Fact{
				{Key: "count", Value: strconv.Itoa(len(ids))},
				codedFact("effect", effect, code),
			}, append(facts, budgetFacts...)...),
			Danger: danger, Params: usersArgs{UserIDs: ids},
		}, nil
	}
}

func usersApply(enable bool) func(c *call, a usersArgs, _ Plan) (done, error) {
	return func(c *call, a usersArgs, _ Plan) (done, error) {
		r, err := c.cl.User.SetUsersEnabled(c.ctx, connect.NewRequest(&adminv1.SetUsersEnabledRequest{UserIds: a.UserIDs, Enabled: enable}))
		if err != nil {
			return done{}, apiError(err)
		}
		n := len(r.Msg.GetUsers())
		if enable {
			return doneWith("users_enabled", plural(n, "user", "users")+" enabled.", "n", strconv.Itoa(n)), nil
		}
		return doneWith("users_disabled", plural(n, "user", "users")+" disabled.", "n", strconv.Itoa(n)), nil
	}
}

var userDisable = changeSpec[usersArgs]{
	name: "user_disable", min: ProfileOperator, danger: true,
	procs: procs(adminv1connect.UserServiceGetUserProcedure, adminv1connect.UserServiceSetUsersEnabledProcedure),
	desc:  fmt.Sprintf("Disable up to 50 users: their connections end and their devices leave the nodes. More than %d users at once needs the owner's approval. %s", MaxUnattendedBulk, tokenUserChangeDescription),
	plan:  usersPlan(false), apply: usersApply(false),
}

var userEnable = changeSpec[usersArgs]{
	name: "user_enable", min: ProfileOperator,
	procs: procs(adminv1connect.UserServiceGetUserProcedure, adminv1connect.UserServiceSetUsersEnabledProcedure),
	desc:  "Enable up to 50 users that were disabled.",
	plan:  usersPlan(true), apply: usersApply(true),
}

// ---------------------------------------------------------------------------------------------------------------------
// user_reset_traffic

var userResetTraffic = changeSpec[usersArgs]{
	name: "user_reset_traffic", min: ProfileOperator, danger: true,
	procs: procs(adminv1connect.UserServiceGetUserProcedure, adminv1connect.UserServiceResetUserTrafficProcedure),
	desc: fmt.Sprintf("Zero the traffic counter of the current quota period for up to 50 users (a user that hit the quota is active again). "+
		"History is kept; the counter cannot be restored. More than %d users at once needs the owner's approval. %s", MaxUnattendedBulk, tokenUserChangeDescription),
	plan: func(c *call, a usersArgs) (*planned, error) {
		ids, err := uniqueIDs("user_ids", a.UserIDs, false)
		if err != nil {
			return nil, err
		}
		var facts []Fact
		var used uint64
		changes := 0 // the people whose counter or status the reset really changes: what the panel will count
		for _, id := range ids {
			r, err := c.getUser(id)
			if err != nil {
				return nil, err
			}
			used += r.GetUser().GetUsedBytes()
			if r.GetUser().GetUsedBytes() > 0 || r.GetUser().GetStatus() == adminv1.UserStatus_USER_STATUS_LIMITED {
				changes++
			}
			facts = append(facts, Fact{Key: "users", Value: nm(r.GetUser().GetName()), Untrusted: true})
		}
		danger, budgetFacts, err := c.userChangeBudget(changes)
		if err != nil {
			return nil, err
		}
		if len(ids) > MaxUnattendedBulk {
			danger = mergeDanger(danger, dangerBulk)
		}
		return &planned{
			Summary: "Reset the traffic counter of " + plural(len(ids), "user", "users") + " to zero.",
			Facts: append([]Fact{
				{Key: "count", Value: strconv.Itoa(len(ids))},
				codedFact("used", fmtBytes(used)+" in all", "bytes", "bytes", strconv.FormatUint(used, 10)),
				codedFact("effect", "the used traffic of the current period becomes 0; a user stopped by the quota can connect again", "traffic_reset"),
			}, append(facts, budgetFacts...)...),
			Danger: danger, Params: usersArgs{UserIDs: ids},
		}, nil
	},
	apply: func(c *call, a usersArgs, _ Plan) (done, error) {
		r, err := c.cl.User.ResetUserTraffic(c.ctx, connect.NewRequest(&adminv1.ResetUserTrafficRequest{UserIds: a.UserIDs}))
		if err != nil {
			return done{}, apiError(err)
		}
		n := len(r.Msg.GetUsers())
		return doneWith("traffic_reset", "Traffic counter reset for "+plural(n, "user", "users")+".", "n", strconv.Itoa(n)), nil
	},
}

// ---------------------------------------------------------------------------------------------------------------------
// device_revoke

type deviceRevokeArgs struct {
	ReasonField
	UserID   string `json:"user_id"`
	DeviceID string `json:"device_id" jsonschema:"a device id from user_devices"`
	Block    bool   `json:"block,omitempty" jsonschema:"also refuse the device's ID from now on: an app reporting that ID cannot register again until the owner unblocks it in the admin panel (not possible through this server). The ID is what the app reports: an app reporting another ID is a new device and takes a free place, so to cut off a link passed to someone else the owner also issues a new link. Only a device of kind link can be blocked, not the shared place and not an AmneziaVPN key"`
}

var deviceRevoke = changeSpec[deviceRevokeArgs]{
	name: "device_revoke", min: ProfileOperator,
	procs: procs(adminv1connect.UserServiceGetUserProcedure, adminv1connect.UserServiceRevokeDeviceProcedure),
	desc: "Revoke one device of a user: its credentials are dropped from every node and the device must be set up again. With block, its device ID is refused " +
		"until the owner unblocks it in the admin panel (unblocking is not offered here); an app reporting another ID would be a new device. " + tokenUserChangeDescription,
	plan: func(c *call, a deviceRevokeArgs) (*planned, error) {
		if err := validID("device_id", a.DeviceID); err != nil {
			return nil, err
		}
		r, err := c.getUser(a.UserID)
		if err != nil {
			return nil, err
		}
		for _, d := range r.GetDevices() {
			if d.GetId() != a.DeviceID {
				continue
			}
			facts := []Fact{
				{Key: "user", Value: nm(r.GetUser().GetName()), Untrusted: true},
				{Key: "device", Value: nm(d.GetPlatform() + " " + d.GetModel()), Untrusted: true},
				timeFact("last_seen", d.GetLastSeenUnix()),
				codedFact("effect", "the device is disconnected and must be set up again", "device"),
			}
			summary := "Revoke one device of a user: its credentials leave every node."
			if a.Block {
				if d.GetKind() != adminv1.DeviceKind_DEVICE_KIND_LINK {
					return nil, errors.New("only an app that reported a device ID can be blocked: the shared place and AmneziaVPN keys cannot")
				}
				summary = "Revoke and block one device of a user: its credentials leave every node and its app is refused until the owner unblocks it."
				facts = append(facts[:3], codedFact("effect", "the device is disconnected and its device ID cannot register again until it is unblocked in the admin panel", "device_blocked"))
				if d.GetFingerprint() != "" {
					facts = append(facts, Fact{Key: "fingerprint", Value: d.GetFingerprint()})
				}
			}
			danger, budgetFacts, err := c.userChangeBudget(1)
			if err != nil {
				return nil, err
			}
			facts = append(facts, budgetFacts...)
			return &planned{Summary: summary, Facts: facts, Danger: danger}, nil
		}
		return nil, errors.New("this user has no such device")
	},
	apply: func(c *call, a deviceRevokeArgs, _ Plan) (done, error) {
		if _, err := c.cl.User.RevokeDevice(c.ctx, connect.NewRequest(&adminv1.RevokeDeviceRequest{DeviceId: a.DeviceID, Block: a.Block})); err != nil {
			return done{}, apiError(err)
		}
		if a.Block {
			return doneWith("device_blocked", "Device revoked and blocked: its app is refused until the owner unblocks it in the admin panel."), nil
		}
		return doneWith("device_revoked", "Device revoked."), nil
	},
}

// ---------------------------------------------------------------------------------------------------------------------
// alert_mute

type alertMuteArgs struct {
	ReasonField
	AlertID   string `json:"alert_id"`
	DurationS uint32 `json:"duration_s" jsonschema:"seconds to mute for, at most 604800 (7 days); 0 unmutes"`
}

var alertMute = changeSpec[alertMuteArgs]{
	name: "alert_mute", min: ProfileOperator,
	procs: procs(adminv1connect.HealthServiceListAlertsProcedure, adminv1connect.HealthServiceMuteAlertProcedure),
	desc:  "Mute an active alert for a while, or unmute it (duration 0). A muted alert stays on the list but stops notifying.",
	plan: func(c *call, a alertMuteArgs) (*planned, error) {
		if err := validID("alert_id", a.AlertID); err != nil {
			return nil, err
		}
		if a.DurationS > 604800 {
			return nil, errors.New("duration_s is at most 604800")
		}
		r, err := c.cl.Health.ListAlerts(c.ctx, connect.NewRequest(&adminv1.ListAlertsRequest{}))
		if err != nil {
			return nil, apiError(err)
		}
		for _, al := range r.Msg.GetActive() {
			if al.GetId() != a.AlertID {
				continue
			}
			what := "for " + plural(int(a.DurationS), "second", "seconds")
			verb := "Mute"
			duration := secondsFact("duration", a.DurationS)
			if a.DurationS == 0 {
				verb, what = "Unmute", "now"
				duration = codedFact("duration", "0 s", "unmute")
			}
			kind, sev := enumName("ALERT_KIND_", al.GetKind().String()), enumName("ALERT_SEVERITY_", al.GetSeverity().String())
			return &planned{
				Summary: verb + " one active alert " + what + ".",
				Facts: []Fact{
					codedFact("alert", kind+", "+sev, "alert", "kind", kind, "severity", sev),
					{Key: "node", Value: nm(al.GetNodeName()), Untrusted: true},
					duration,
				},
			}, nil
		}
		return nil, errors.New("no such active alert")
	},
	apply: func(c *call, a alertMuteArgs, _ Plan) (done, error) {
		if _, err := c.cl.Health.MuteAlert(c.ctx, connect.NewRequest(&adminv1.MuteAlertRequest{AlertId: a.AlertID, DurationS: a.DurationS})); err != nil {
			return done{}, apiError(err)
		}
		if a.DurationS == 0 {
			return doneWith("alert_unmuted", "Alert unmuted."), nil
		}
		return doneWith("alert_muted", "Alert muted.", "seconds", strconv.FormatUint(uint64(a.DurationS), 10)), nil
	},
}

// ---------------------------------------------------------------------------------------------------------------------
// alert_close

type alertCloseArgs struct {
	ReasonField
	AlertID string `json:"alert_id"`
}

var alertClose = changeSpec[alertCloseArgs]{
	name: "alert_close", min: ProfileOperator,
	procs: procs(adminv1connect.HealthServiceListAlertsProcedure, adminv1connect.HealthServiceDismissAlertProcedure),
	desc:  "Close an active alert. It is resolved now (\"dismissed\" in the history), sends no notification and stays closed while the same problem continues; it opens again only if the problem stops and returns, or gets worse.",
	plan: func(c *call, a alertCloseArgs) (*planned, error) {
		if err := validID("alert_id", a.AlertID); err != nil {
			return nil, err
		}
		r, err := c.cl.Health.ListAlerts(c.ctx, connect.NewRequest(&adminv1.ListAlertsRequest{}))
		if err != nil {
			return nil, apiError(err)
		}
		for _, al := range r.Msg.GetActive() {
			if al.GetId() != a.AlertID {
				continue
			}
			kind, sev := enumName("ALERT_KIND_", al.GetKind().String()), enumName("ALERT_SEVERITY_", al.GetSeverity().String())
			return &planned{
				Summary: "Close one active alert: it stays closed while the problem continues.",
				Facts: []Fact{
					codedFact("alert", kind+", "+sev, "alert", "kind", kind, "severity", sev),
					{Key: "node", Value: nm(al.GetNodeName()), Untrusted: true},
				},
			}, nil
		}
		return nil, errors.New("no such active alert")
	},
	apply: func(c *call, a alertCloseArgs, _ Plan) (done, error) {
		if _, err := c.cl.Health.DismissAlert(c.ctx, connect.NewRequest(&adminv1.DismissAlertRequest{AlertId: a.AlertID})); err != nil {
			return done{}, apiError(err)
		}
		return doneWith("alert_closed", "Alert closed."), nil
	},
}

// ---------------------------------------------------------------------------------------------------------------------
// node_fix

type nodeFixArgs struct {
	ReasonField
	Node   string            `json:"node" jsonschema:"node id or exact name"`
	FixID  string            `json:"fix_id" jsonschema:"a fix id from the node's doctor report (node_doctor)"`
	Params map[string]string `json:"params,omitempty" jsonschema:"the fix's parameters, if the doctor item listed any"`
}

// fixFact names the fix for the owner: its id as the code, and for a restart of one profile on the node, which one
// (its name is data, so it is an untrusted param).
func (c *call) fixFact(nodeID, fixID string, params map[string]string) Fact {
	f := codedFact("fix", clean(fixID, 60), clean(fixID, 60))
	inb := params["inbound_id"]
	if fixID != "restart_inbound" || inb == "" {
		return f
	}
	r, err := c.cl.Node.GetNode(c.ctx, connect.NewRequest(&adminv1.GetNodeRequest{NodeId: nodeID}))
	if err != nil {
		return f // the plan still says what the fix is; the dry run below has the last word
	}
	for _, in := range r.Msg.GetInbounds() {
		if in.GetId() == inb {
			f.Params = map[string]string{"profile": nm(in.GetProfileName()), "port": strconv.Itoa(int(in.GetPort()))}
			f.UntrustedParams = []string{"profile"}
		}
	}
	return f
}

var nodeFix = changeSpec[nodeFixArgs]{
	name: "node_fix", min: ProfileAdmin, danger: true,
	procs: procs(adminv1connect.NodeServiceListNodesProcedure, adminv1connect.NodeServiceGetNodeProcedure, adminv1connect.HealthServiceApplyFixProcedure),
	desc:  "Apply one of the doctor's fixes on a node. Always needs the owner's approval in the admin panel. The plan is the node's own dry run.",
	plan: func(c *call, a nodeFixArgs) (*planned, error) {
		if err := validID("fix_id", a.FixID); err != nil {
			return nil, err
		}
		if len(a.Params) > maxParams {
			return nil, errors.New("too many params")
		}
		for k, v := range a.Params {
			if len(k) > 40 || len(v) > 200 {
				return nil, errors.New("a param is too long")
			}
		}
		id, name, err := c.nodeRef(a.Node)
		if err != nil {
			return nil, err
		}
		// The dry run changes nothing: it is the only call that runs under the planning grant, and it always says dry_run.
		r, err := c.cl.Health.ApplyFix(c.e.cfg.Auth.WithPlanning(c.ctx), connect.NewRequest(&adminv1.ApplyFixRequest{
			NodeId: id, FixId: a.FixID, Params: a.Params, DryRun: true,
		}))
		if err != nil {
			return nil, apiError(err)
		}
		if e := r.Msg.GetError(); e != "" || r.Msg.GetPlanId() == "" {
			return nil, errors.New("the node cannot plan this fix: " + clean(e, 200))
		}
		fp := r.Msg.GetPlan()
		return &planned{
			Summary: "Apply one fix on one node, as the doctor planned it. The owner has to approve it first.",
			Facts: []Fact{
				{Key: "node", Value: nm(name), Untrusted: true},
				c.fixFact(id, a.FixID, a.Params),
				{Key: "detail", Value: clean(fp.GetDetail(), 300), Untrusted: true},
				{Key: "drops_sessions", Value: strconv.FormatBool(fp.GetDisruptive())},
			},
			Danger: []string{dangerFleet}, InnerRef: r.Msg.GetPlanId(),
			Params: nodeFixArgs{Node: id, FixID: a.FixID, Params: a.Params},
		}, nil
	},
	apply: func(c *call, a nodeFixArgs, pl Plan) (done, error) {
		r, err := c.cl.Health.ApplyFix(c.ctx, connect.NewRequest(&adminv1.ApplyFixRequest{
			NodeId: a.Node, FixId: a.FixID, Params: a.Params, DryRun: false, PlanId: pl.InnerRef,
		}))
		if err != nil {
			return done{}, apiError(err)
		}
		if e := r.Msg.GetError(); e != "" || !r.Msg.GetApplied() {
			return done{}, failure("fix_not_applied", "the node did not apply the fix: "+clean(e, 200))
		}
		n := strconv.Itoa(int(r.Msg.GetAffected()))
		return doneWith("fix_applied", fmt.Sprintf("Fix applied (affected: %s).", n), "n", n), nil
	},
}

// ---------------------------------------------------------------------------------------------------------------------
// rollouts and rollback

func (c *call) updates() (*adminv1.GetUpdatesResponse, error) {
	r, err := c.cl.Update.GetUpdates(c.ctx, connect.NewRequest(&adminv1.GetUpdatesRequest{}))
	if err != nil {
		return nil, apiError(err)
	}
	return r.Msg, nil
}

var rolloutDanger = []string{dangerStepUp, dangerFleet}

func updateTimezoneName(offset int32) string {
	sign := "+"
	n := int(offset)
	if n < 0 {
		sign = "-"
		n = -n
	}
	return fmt.Sprintf("UTC%s%02d:%02d", sign, n/60, n%60)
}

func validUpdateTimezone(offset int32) bool {
	return offset >= -12*60 && offset <= 14*60 && offset%15 == 0
}

func scheduleFactTime(local string, offset int32) (string, error) {
	if !validUpdateTimezone(offset) || len(local) != len("2006-01-02T15:04") {
		return "", errors.New("invalid local date, time or timezone")
	}
	zoneName := updateTimezoneName(offset)
	t, err := time.ParseInLocation("2006-01-02T15:04", local, time.FixedZone(zoneName, int(offset)*60))
	if err != nil || t.Format("2006-01-02T15:04") != local {
		return "", errors.New("invalid local date or time")
	}
	return t.Format("2006-01-02 15:04") + " " + zoneName, nil
}

type nodeUpdateScheduleArgs struct {
	ReasonField
	NodeID                string `json:"node_id" jsonschema:"the node id from updates_status"`
	LocalDatetime         string `json:"local_datetime" jsonschema:"the desired date and time in YYYY-MM-DDTHH:mm format, interpreted in the panel's configured UTC offset"`
	TimezoneOffsetMinutes int32  `json:"timezone_offset_minutes,omitempty" jsonschema:"-"`
	ExpectedVersion       string `json:"expected_version,omitempty" jsonschema:"-"`
	ExpectedBuilt         int64  `json:"expected_built,omitempty" jsonschema:"-"`
}

var nodeUpdateSchedule = changeSpec[nodeUpdateScheduleArgs]{
	name: "node_update_schedule", min: ProfileAdmin, danger: true,
	procs: procs(adminv1connect.UpdateServiceGetUpdatesProcedure, adminv1connect.UpdateServiceScheduleNodeUpdateProcedure),
	desc:  "Schedule the currently trusted signed agent bundle for one node. The update starts only after the selected time and the owner approves this exact plan.",
	plan: func(c *call, a nodeUpdateScheduleArgs) (*planned, error) {
		if err := validID("node_id", a.NodeID); err != nil {
			return nil, err
		}
		u, err := c.updates()
		if err != nil {
			return nil, err
		}
		bundle := u.GetBundle()
		if bundle.GetStatus() != adminv1.BundleStatus_BUNDLE_STATUS_TRUSTED {
			return nil, errors.New("the update bundle is not trusted: nothing can be scheduled")
		}
		var node *adminv1.NodeUpdate
		for _, n := range u.GetNodes() {
			if n.GetNodeId() == a.NodeID {
				node = n
				break
			}
		}
		if node == nil {
			return nil, errors.New("node_id is not a node of this panel")
		}
		if !node.GetSupportsUpdate() || node.GetBuilt() >= bundle.GetBuilt() ||
			(node.GetState() != adminv1.NodeUpdateState_NODE_UPDATE_STATE_OUTDATED &&
				node.GetState() != adminv1.NodeUpdateState_NODE_UPDATE_STATE_ROLLED_BACK &&
				node.GetState() != adminv1.NodeUpdateState_NODE_UPDATE_STATE_FAILED &&
				node.GetState() != adminv1.NodeUpdateState_NODE_UPDATE_STATE_OFFLINE) {
			return nil, errors.New("this node does not have an eligible older agent")
		}
		offset := u.GetScheduleTimezoneOffsetMinutes()
		at, err := scheduleFactTime(a.LocalDatetime, offset)
		if err != nil {
			return nil, err
		}
		scheduledAt, err := time.ParseInLocation("2006-01-02T15:04", a.LocalDatetime, time.FixedZone(updateTimezoneName(offset), int(offset)*60))
		if err != nil || u.GetNowUnix() == 0 {
			return nil, errors.New("the local date, time or panel clock is invalid")
		}
		panelNow := time.Unix(u.GetNowUnix(), 0)
		if scheduledAt.Before(panelNow.Add(time.Minute)) || scheduledAt.After(panelNow.Add(365*24*time.Hour)) {
			return nil, errors.New("schedule time must be at least one minute and at most one year in the future")
		}
		facts := []Fact{
			{Key: "node", Value: nm(node.GetName()), Untrusted: true},
			{Key: "version", Value: clean(bundle.GetVersion(), 60)},
			{Key: "scheduled_at", Value: at},
			codedFact("timezone", updateTimezoneName(offset), "utc_offset", "minutes", strconv.Itoa(int(offset))),
			codedFact("effect", "the node restarts its agent; the panel runs the update health gate and automatic rollback", "restart"),
		}
		if node.GetScheduledUnix() > 0 {
			facts = append(facts, codedFact("existing_schedule", "the node's previous schedule will be replaced", "replace"))
		}
		params := a
		params.TimezoneOffsetMinutes = offset
		params.ExpectedVersion = bundle.GetVersion()
		params.ExpectedBuilt = bundle.GetBuilt()
		return &planned{
			Summary: "Schedule the signed agent update for one node at " + at + ". The exact version and time zone are pinned in the plan; the owner must approve before it is saved.",
			Facts:   facts, Danger: rolloutDanger, Params: params,
		}, nil
	},
	apply: func(c *call, a nodeUpdateScheduleArgs, _ Plan) (done, error) {
		u, err := c.updates()
		if err != nil {
			return done{}, err
		}
		if u.GetBundle().GetVersion() != a.ExpectedVersion || u.GetBundle().GetBuilt() != a.ExpectedBuilt || u.GetScheduleTimezoneOffsetMinutes() != a.TimezoneOffsetMinutes {
			return done{}, failure("changed_since_plan", "the release or schedule time zone changed after planning; make a new plan")
		}
		r, err := c.cl.Update.ScheduleNodeUpdate(c.ctx, connect.NewRequest(&adminv1.ScheduleNodeUpdateRequest{
			NodeId: a.NodeID, LocalDatetime: a.LocalDatetime, TimezoneOffsetMinutes: a.TimezoneOffsetMinutes,
			ExpectedVersion: a.ExpectedVersion, ExpectedBuilt: a.ExpectedBuilt,
		}))
		if err != nil {
			return done{}, apiError(err)
		}
		return doneWith("node_update_scheduled", "Node update scheduled for "+strconv.FormatInt(r.Msg.GetScheduledUnix(), 10)+".", "node_id", a.NodeID, "version", a.ExpectedVersion), nil
	},
}

type nodeUpdateScheduleCancelArgs struct {
	ReasonField
	NodeID string `json:"node_id" jsonschema:"the node id from updates_status"`
}

var nodeUpdateScheduleCancel = changeSpec[nodeUpdateScheduleCancelArgs]{
	name: "node_update_schedule_cancel", min: ProfileAdmin, danger: true,
	procs: procs(adminv1connect.UpdateServiceGetUpdatesProcedure, adminv1connect.UpdateServiceCancelNodeUpdateScheduleProcedure),
	desc:  "Cancel one node's pending agent update schedule. An update already in progress is not interrupted.",
	plan: func(c *call, a nodeUpdateScheduleCancelArgs) (*planned, error) {
		if err := validID("node_id", a.NodeID); err != nil {
			return nil, err
		}
		u, err := c.updates()
		if err != nil {
			return nil, err
		}
		for _, n := range u.GetNodes() {
			if n.GetNodeId() != a.NodeID {
				continue
			}
			if n.GetScheduledUnix() == 0 {
				return nil, errors.New("this node has no pending update schedule")
			}
			return &planned{Summary: "Cancel the pending update schedule for one node. The already installed agent stays unchanged.", Facts: []Fact{
				{Key: "node", Value: nm(n.GetName()), Untrusted: true},
				{Key: "scheduled_version", Value: clean(n.GetScheduledVersion(), 60)},
				timeFact("scheduled_at", n.GetScheduledUnix()),
			}, Danger: rolloutDanger, Params: a}, nil
		}
		return nil, errors.New("node_id is not a node of this panel")
	},
	apply: func(c *call, a nodeUpdateScheduleCancelArgs, _ Plan) (done, error) {
		r, err := c.cl.Update.CancelNodeUpdateSchedule(c.ctx, connect.NewRequest(&adminv1.CancelNodeUpdateScheduleRequest{NodeId: a.NodeID}))
		if err != nil {
			return done{}, apiError(err)
		}
		if !r.Msg.GetCancelled() {
			return done{}, failure("changed_since_plan", "the schedule has already been removed; check the current update status")
		}
		return doneWith("node_update_schedule_cancelled", "Node update schedule cancelled.", "node_id", a.NodeID), nil
	},
}

type updateTimezoneArgs struct {
	ReasonField
	TimezoneOffsetMinutes int32 `json:"timezone_offset_minutes" jsonschema:"fixed UTC offset for new node-update schedules, in minutes east of UTC; common values are -720 through 840"`
}

var updateTimezone = changeSpec[updateTimezoneArgs]{
	name: "update_timezone", min: ProfileAdmin, danger: true,
	procs: procs(adminv1connect.UpdateServiceGetUpdatesProcedure, adminv1connect.UpdateServiceSetUpdateTimezoneProcedure),
	desc:  "Set the panel's fixed UTC offset for entering new node-update schedules. Existing scheduled instants keep their saved offset.",
	plan: func(c *call, a updateTimezoneArgs) (*planned, error) {
		if !validUpdateTimezone(a.TimezoneOffsetMinutes) {
			return nil, errors.New("timezone_offset_minutes must be from -720 to 840 in 15-minute steps")
		}
		u, err := c.updates()
		if err != nil {
			return nil, err
		}
		return &planned{Summary: "Change the fixed UTC offset used to enter future node-update schedules. Existing schedules will keep their current instant and display offset.", Facts: []Fact{
			codedFact("from", updateTimezoneName(u.GetScheduleTimezoneOffsetMinutes()), "utc_offset", "minutes", strconv.Itoa(int(u.GetScheduleTimezoneOffsetMinutes()))),
			codedFact("to", updateTimezoneName(a.TimezoneOffsetMinutes), "utc_offset", "minutes", strconv.Itoa(int(a.TimezoneOffsetMinutes))),
		}, Danger: []string{dangerStepUp}, Params: a}, nil
	},
	apply: func(c *call, a updateTimezoneArgs, _ Plan) (done, error) {
		r, err := c.cl.Update.SetUpdateTimezone(c.ctx, connect.NewRequest(&adminv1.SetUpdateTimezoneRequest{TimezoneOffsetMinutes: a.TimezoneOffsetMinutes}))
		if err != nil {
			return done{}, apiError(err)
		}
		return doneWith("update_timezone_changed", "Schedule time zone set to "+updateTimezoneName(r.Msg.GetTimezoneOffsetMinutes())+".", "offset_minutes", strconv.Itoa(int(r.Msg.GetTimezoneOffsetMinutes()))), nil
	},
}

type updateDownloadTimeoutArgs struct {
	ReasonField
	TimeoutSeconds uint32 `json:"timeout_seconds" jsonschema:"maximum time for an agent update download, from 300 to 7200 seconds"`
}

var updateDownloadTimeout = changeSpec[updateDownloadTimeoutArgs]{
	name: "update_download_timeout", min: ProfileAdmin, danger: true,
	procs: procs(adminv1connect.UpdateServiceGetUpdatesProcedure, adminv1connect.UpdateServiceSetUpdateDownloadTimeoutProcedure),
	desc:  "Set the maximum time an agent may spend downloading its signed update binary.",
	plan: func(c *call, a updateDownloadTimeoutArgs) (*planned, error) {
		if a.TimeoutSeconds < 300 || a.TimeoutSeconds > 7200 {
			return nil, errors.New("timeout_seconds must be from 300 to 7200")
		}
		u, err := c.updates()
		if err != nil {
			return nil, err
		}
		return &planned{Summary: "Change the maximum agent update download time.", Facts: []Fact{
			codedFact("from", "seconds", "seconds", "n", strconv.FormatUint(uint64(u.GetUpdateDownloadTimeoutSeconds()), 10)),
			codedFact("to", "seconds", "seconds", "n", strconv.FormatUint(uint64(a.TimeoutSeconds), 10)),
		}, Danger: []string{dangerStepUp}, Params: a}, nil
	},
	apply: func(c *call, a updateDownloadTimeoutArgs, _ Plan) (done, error) {
		r, err := c.cl.Update.SetUpdateDownloadTimeout(c.ctx, connect.NewRequest(&adminv1.SetUpdateDownloadTimeoutRequest{TimeoutSeconds: a.TimeoutSeconds}))
		if err != nil {
			return done{}, apiError(err)
		}
		return doneWith("update_download_timeout_changed", "Agent update download timeout changed.", "timeout_seconds", strconv.FormatUint(uint64(r.Msg.GetTimeoutSeconds()), 10)), nil
	},
}

type rolloutStartArgs struct {
	ReasonField
	// NodeIDs preserves the original input shape; Nodes is the preferred multi-node form.
	NodeIDs []string `json:"node_ids,omitempty" jsonschema:"one to 20 node ids from updates_status to update now (legacy input)"`
	Nodes   []string `json:"nodes,omitempty" jsonschema:"one to 20 node ids from updates_status to update now"`
	// The bundle of the plan, pinned so the owner approves one exact release (set by the plan, not the agent).
	ExpectedVersion string `json:"expected_version,omitempty" jsonschema:"-"`
	ExpectedBuilt   int64  `json:"expected_built,omitempty" jsonschema:"-"`
}

var rolloutStart = changeSpec[rolloutStartArgs]{
	name: "rollout_start", min: ProfileAdmin, danger: true,
	procs: procs(adminv1connect.UpdateServiceGetUpdatesProcedure, adminv1connect.UpdateServiceStartRolloutProcedure),
	desc:  "Update one to 20 selected nodes now to the signed bundle, in the panel's canary order. For a future time use node_update_schedule. Needs the owner's approval in the admin panel.",
	plan: func(c *call, a rolloutStartArgs) (*planned, error) {
		if a.NodeIDs != nil && a.Nodes != nil {
			return nil, errors.New("provide either nodes or node_ids, not both")
		}
		requested, field := a.Nodes, "nodes"
		if a.Nodes == nil {
			requested, field = a.NodeIDs, "node_ids"
		}
		ids, err := nodeTargetIDs(field, requested)
		if err != nil {
			return nil, err
		}
		u, err := c.updates()
		if err != nil {
			return nil, err
		}
		if b := u.GetBundle(); b.GetStatus() != adminv1.BundleStatus_BUNDLE_STATUS_TRUSTED {
			return nil, errors.New("the update bundle is not trusted (status " + enumName("BUNDLE_STATUS_", b.GetStatus().String()) + "): nothing to roll out")
		}
		if r := u.GetRollout(); r.GetStatus() == adminv1.RolloutStatus_ROLLOUT_STATUS_RUNNING || r.GetStatus() == adminv1.RolloutStatus_ROLLOUT_STATUS_PAUSED {
			return nil, errors.New("a rollout is already active (running or paused): wait for it to finish or cancel it first")
		}
		chosen := make([]*adminv1.NodeUpdate, 0, len(ids))
		for _, n := range u.GetNodes() {
			if slices.Contains(ids, n.GetNodeId()) {
				chosen = append(chosen, n)
			}
		}
		if len(chosen) != len(ids) {
			return nil, errors.New("a node id is not a node of this panel")
		}
		for _, n := range chosen {
			if !n.GetSupportsUpdate() || n.GetBuilt() >= u.GetBundle().GetBuilt() ||
				(n.GetState() != adminv1.NodeUpdateState_NODE_UPDATE_STATE_OUTDATED &&
					n.GetState() != adminv1.NodeUpdateState_NODE_UPDATE_STATE_ROLLED_BACK &&
					n.GetState() != adminv1.NodeUpdateState_NODE_UPDATE_STATE_FAILED) {
				return nil, errors.New("a selected node has no supported online agent older than this bundle")
			}
		}
		batchSize := panelupdate.SortRolloutCandidates(chosen)
		orderedIDs := make([]string, 0, len(chosen))
		facts := []Fact{{Key: "version", Value: clean(u.GetBundle().GetVersion(), 60)},
			{Key: "batch_size", Value: strconv.Itoa(batchSize)},
			codedFact("effect", "each node restarts its agent and passes the update health gate", "restart")}
		for i, n := range chosen {
			orderedIDs = append(orderedIDs, n.GetNodeId())
			facts = append(facts,
				Fact{Key: "canary_position", Value: strconv.Itoa(i + 1)},
				Fact{Key: "node", Value: nm(n.GetName()), Untrusted: true},
				Fact{Key: "agent_version", Value: clean(n.GetVersion(), 60)},
				Fact{Key: "people_online", Value: strconv.FormatUint(uint64(n.GetOnlineUsers()), 10)},
			)
		}
		danger := slices.Clone(rolloutDanger)
		if len(ids) > 1 {
			danger = mergeDanger(danger, dangerBulk)
		}
		return &planned{
			Summary: "Update " + plural(len(ids), "selected node", "selected nodes") + " to the signed agent bundle in the panel's canary order. The owner has to approve it first.",
			Facts:   facts, Danger: danger,
			Params: rolloutStartArgs{NodeIDs: orderedIDs, ExpectedVersion: u.GetBundle().GetVersion(), ExpectedBuilt: u.GetBundle().GetBuilt()},
		}, nil
	},
	apply: func(c *call, a rolloutStartArgs, _ Plan) (done, error) {
		u, err := c.updates()
		if err != nil {
			return done{}, err
		}
		if r := u.GetRollout(); r.GetStatus() == adminv1.RolloutStatus_ROLLOUT_STATUS_RUNNING || r.GetStatus() == adminv1.RolloutStatus_ROLLOUT_STATUS_PAUSED {
			return done{}, retryLater("rollout_active", "an agent rollout is active now", retryLaterDelay)
		}
		if u.GetBundle().GetVersion() != a.ExpectedVersion || u.GetBundle().GetBuilt() != a.ExpectedBuilt {
			return done{}, failure("changed_since_plan", "the release changed after planning; make a new plan")
		}
		current := make(map[string]*adminv1.NodeUpdate, len(u.GetNodes()))
		for _, n := range u.GetNodes() {
			current[n.GetNodeId()] = n
		}
		for _, id := range a.NodeIDs {
			n := current[id]
			if n == nil || !n.GetSupportsUpdate() || n.GetBuilt() >= a.ExpectedBuilt ||
				(n.GetState() != adminv1.NodeUpdateState_NODE_UPDATE_STATE_OUTDATED &&
					n.GetState() != adminv1.NodeUpdateState_NODE_UPDATE_STATE_ROLLED_BACK &&
					n.GetState() != adminv1.NodeUpdateState_NODE_UPDATE_STATE_FAILED) {
				return done{}, failure("changed_since_plan", "the selected node set changed after planning; make a new plan")
			}
		}
		r, err := c.cl.Update.StartRollout(c.ctx, connect.NewRequest(&adminv1.StartRolloutRequest{
			NodeIds: a.NodeIDs, ExpectedVersion: a.ExpectedVersion, ExpectedBuilt: a.ExpectedBuilt,
		}))
		if err != nil {
			if retry := retryRolloutStart(err); retry != nil {
				return done{}, retry
			}
			return done{}, apiError(err)
		}
		n := len(r.Msg.GetRollout().GetSteps())
		return doneWith("rollout_started", fmt.Sprintf("Rollout %s started on %s.", clean(r.Msg.GetRollout().GetId(), 60), plural(n, "node", "nodes")), "n", strconv.Itoa(n)), nil
	},
}

type rolloutIDArgs struct {
	ReasonField
	RolloutID string `json:"rollout_id" jsonschema:"the rollout id from updates_status"`
}

// pastTense of the rollout actions, for the agent's lines and the outcome codes.
var pastTense = map[string]string{"pause": "paused", "resume": "resumed", "cancel": "cancelled"}

// rolloutAction builds pause, resume and cancel: they differ in the states they fit and the procedure they call.
func rolloutAction(name, verb, proc, desc string, fits func(adminv1.RolloutStatus) bool, doIt func(c *call, id string) error) changeSpec[rolloutIDArgs] {
	find := func(c *call, id string) (*adminv1.Rollout, error) {
		if err := validID("rollout_id", id); err != nil {
			return nil, err
		}
		u, err := c.updates()
		if err != nil {
			return nil, err
		}
		r := u.GetRollout()
		if r == nil || r.GetId() != id {
			return nil, errors.New("no such rollout (only the active or last rollout is known)")
		}
		if !fits(r.GetStatus()) {
			return nil, errors.New("the rollout is " + enumName("ROLLOUT_STATUS_", r.GetStatus().String()) + ": it cannot be " + pastTense[verb] + " now")
		}
		return r, nil
	}
	return changeSpec[rolloutIDArgs]{
		name: name, min: ProfileAdmin, danger: true,
		procs: procs(adminv1connect.UpdateServiceGetUpdatesProcedure, proc), desc: desc + " Needs the owner's approval in the admin panel.",
		plan: func(c *call, a rolloutIDArgs) (*planned, error) {
			r, err := find(c, a.RolloutID)
			if err != nil {
				return nil, err
			}
			finished := 0
			for _, s := range r.GetSteps() {
				switch s.GetState() {
				case adminv1.StepState_STEP_STATE_PASSED, adminv1.StepState_STEP_STATE_FAILED, adminv1.StepState_STEP_STATE_ROLLED_BACK, adminv1.StepState_STEP_STATE_SKIPPED:
					finished++
				}
			}
			summary := "Ask to " + verb + " the running staged update. The owner has to approve it first."
			if verb == "cancel" {
				summary = "Cancel the running staged update. Any step already in progress finishes and is checked; steps that have not started are skipped. The owner has to approve it first."
			}
			return &planned{
				Summary: summary,
				Facts: []Fact{
					{Key: "rollout", Value: clean(r.GetId(), 60)},
					{Key: "version", Value: clean(r.GetToVersion(), 60)},
					codedFact("progress", fmt.Sprintf("%d of %d nodes finished", finished, len(r.GetSteps())), "progress",
						"done", strconv.Itoa(finished), "total", strconv.Itoa(len(r.GetSteps()))),
					codedFact("action", verb, verb),
				},
				Danger: rolloutDanger,
			}, nil
		},
		apply: func(c *call, a rolloutIDArgs, _ Plan) (done, error) {
			if _, err := find(c, a.RolloutID); err != nil {
				return done{}, failure("changed_since_plan", "changed since the plan: make a new plan ("+err.Error()+")")
			}
			if err := doIt(c, a.RolloutID); err != nil {
				if retry := retryRolloutStart(err); retry != nil { // a resume waits for an OS update like a start does
					return done{}, retry
				}
				return done{}, apiError(err)
			}
			return doneWith("rollout_"+pastTense[verb], "Rollout "+pastTense[verb]+"."), nil
		},
	}
}

var (
	rolloutPause = rolloutAction("rollout_pause", "pause", adminv1connect.UpdateServicePauseRolloutProcedure, "Pause the running rollout: nodes already updated stay, the rest wait.",
		func(s adminv1.RolloutStatus) bool { return s == adminv1.RolloutStatus_ROLLOUT_STATUS_RUNNING },
		func(c *call, id string) error {
			_, err := c.cl.Update.PauseRollout(c.ctx, connect.NewRequest(&adminv1.PauseRolloutRequest{RolloutId: id}))
			return err
		})
	rolloutResume = rolloutAction("rollout_resume", "resume", adminv1connect.UpdateServiceResumeRolloutProcedure, "Resume a paused rollout.",
		func(s adminv1.RolloutStatus) bool { return s == adminv1.RolloutStatus_ROLLOUT_STATUS_PAUSED },
		func(c *call, id string) error {
			_, err := c.cl.Update.ResumeRollout(c.ctx, connect.NewRequest(&adminv1.ResumeRolloutRequest{RolloutId: id}))
			return err
		})
	rolloutCancel = rolloutAction("rollout_cancel", "cancel", adminv1connect.UpdateServiceCancelRolloutProcedure, "Cancel the rollout: a step already in progress finishes and is checked; steps that have not started are skipped.",
		func(s adminv1.RolloutStatus) bool {
			return s == adminv1.RolloutStatus_ROLLOUT_STATUS_RUNNING || s == adminv1.RolloutStatus_ROLLOUT_STATUS_PAUSED
		},
		func(c *call, id string) error {
			_, err := c.cl.Update.CancelRollout(c.ctx, connect.NewRequest(&adminv1.CancelRolloutRequest{RolloutId: id}))
			return err
		})
)

type nodeRollbackArgs struct {
	ReasonField
	Node string `json:"node" jsonschema:"node id or exact name"`
}

var nodeRollback = changeSpec[nodeRollbackArgs]{
	name: "node_rollback", min: ProfileAdmin, danger: true,
	procs: procs(adminv1connect.NodeServiceListNodesProcedure, adminv1connect.UpdateServiceGetUpdatesProcedure, adminv1connect.UpdateServiceRollbackNodeProcedure),
	desc:  "Roll one node back to the version it ran before its last update. Needs the owner's approval in the admin panel.",
	plan: func(c *call, a nodeRollbackArgs) (*planned, error) {
		id, name, err := c.nodeRef(a.Node)
		if err != nil {
			return nil, err
		}
		u, err := c.updates()
		if err != nil {
			return nil, err
		}
		for _, n := range u.GetNodes() {
			if n.GetNodeId() != id {
				continue
			}
			prev := Fact{Key: "previous_version", Value: clean(n.GetLastUpdate().GetFromVersion(), 60)}
			if prev.Value == "" {
				prev = codedFact("previous_version", "unknown", "unknown")
			}
			return &planned{
				Summary: "Roll one node back to its previous agent version. The owner has to approve it first.",
				Facts: []Fact{
					{Key: "node", Value: nm(name), Untrusted: true},
					{Key: "current_version", Value: clean(n.GetVersion(), 60)},
					prev,
					codedFact("effect", "the node restarts its agent", "restart"),
				},
				Danger: rolloutDanger, Params: nodeRollbackArgs{Node: id},
			}, nil
		}
		return nil, errors.New("node not found in the update list")
	},
	apply: func(c *call, a nodeRollbackArgs, _ Plan) (done, error) {
		if _, err := c.cl.Update.RollbackNode(c.ctx, connect.NewRequest(&adminv1.RollbackNodeRequest{NodeId: a.Node})); err != nil {
			return done{}, apiError(err)
		}
		return doneWith("rollback_started", "Rollback started."), nil
	},
}
