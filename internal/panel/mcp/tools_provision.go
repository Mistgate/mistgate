//go:build !js

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	subhostv1 "github.com/mistgate/mistgate/gen/mistgate/subhost/v1"
	"github.com/mistgate/mistgate/gen/mistgate/subhost/v1/subhostv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/provision"
)

var (
	sshUserShape = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,31}$`)
)

// nodeFieldMessages words the codes of provision.NodeFieldProblem for the agent, one per field with its rule.
var nodeFieldMessages = map[string]string{
	"invalid_node_name":     "name: 2 to 24 characters, Latin letters, digits and hyphens",
	"invalid_node_address":  "address: a domain name with at least two labels or an IP address, without https://, a port or a path",
	"invalid_country_code":  "country_code: empty or two Latin letters, such as DE",
	"invalid_node_location": "location: at most 100 characters, no control characters",
	"invalid_node_provider": "provider: at most 100 characters, no control characters",
}

type accessListArgs struct{}

type serverAccessView struct {
	NodeID string `json:"node_id"`
	Name   string `json:"name"`
	Host   string `json:"host,omitempty"`
	// AddressHidden: host is left out, because the owner has not allowed this token to see node addresses.
	AddressHidden   bool   `json:"address_hidden,omitempty"`
	Username        string `json:"username"`
	Fingerprint     string `json:"fingerprint"`
	ConfiguredUnix  int64  `json:"configured_unix"`
	RotationPending bool   `json:"rotation_pending"`
	Retired         bool   `json:"retired,omitempty"`
	PasswordSaved   bool   `json:"password_saved"`
	PasswordLogin   bool   `json:"password_login"`
	PanelKeyFP      string `json:"panel_key_fingerprint"`
	// PanelKeyLost: the panel's key was replaced without this node, so the panel cannot log in there with a key.
	PanelKeyLost bool `json:"panel_key_lost,omitempty"`
}

func nodeProvisionTools() []toolDef {
	list := readTool("node_server_access_list", ProfileAdmin,
		procs(adminv1connect.ProvisioningServiceListNodeServerAccessProcedure),
		"List SSH connection metadata for installed nodes, retired ones marked (their access stays until the owner forgets it). Passwords are never returned or revealed.",
		func(c *call, _ accessListArgs) (any, error) {
			r, err := c.cl.Provisioning.ListNodeServerAccess(c.ctx, connect.NewRequest(&adminv1.ListNodeServerAccessRequest{}))
			if err != nil {
				return nil, apiError(err)
			}
			out := make([]serverAccessView, 0, len(r.Msg.GetAccess()))
			for _, a := range r.Msg.GetAccess() {
				host := net.JoinHostPort(a.GetHost(), strconv.FormatUint(uint64(a.GetPort()), 10))
				if a.GetAddressHidden() {
					host = "" // the owner has not allowed this token to see node addresses
				}
				out = append(out, serverAccessView{
					NodeID: a.GetNodeId(), Name: a.GetNodeName(), Host: host, AddressHidden: a.GetAddressHidden(),
					Username: a.GetUsername(), Fingerprint: a.GetFingerprint(), ConfiguredUnix: a.GetConfiguredUnix(),
					RotationPending: a.GetRotationPending(), Retired: a.GetNodeRetired(),
					PasswordSaved: a.GetPasswordSaved(), PasswordLogin: a.GetPasswordLogin(), PanelKeyFP: a.GetPanelKeyFingerprint(),
					PanelKeyLost: a.GetPanelKeyLost(),
				})
			}
			return out, nil
		})
	return []toolDef{
		list, nodeInstallPlanTool(), nodeInstallApplyTool(), passwordRotatePlanTool(), passwordRotateApplyTool(),
		nodeServerKeysListTool(), nodeServerKeyAddPlanTool(), nodeServerKeyAddApplyTool(), nodeServerKeysAddPlanTool(), nodeServerKeysAddApplyTool(),
		nodeServerKeyRemovePlanTool(), nodeServerKeyRemoveApplyTool(),
	}
}

type nodeInstallArgs struct {
	ReasonField
	Host        string `json:"host" jsonschema:"public SSH hostname or IP of a server you control"`
	Port        uint32 `json:"port,omitempty" jsonschema:"SSH port; defaults to 22"`
	Username    string `json:"username" jsonschema:"SSH login; root or a user with non-interactive sudo"`
	Name        string `json:"name" jsonschema:"unique node name, 2-24 letters, digits or hyphens"`
	Address     string `json:"address" jsonschema:"public address clients use to reach the node"`
	CountryCode string `json:"country_code,omitempty" jsonschema:"two-letter country code"`
	Location    string `json:"location,omitempty" jsonschema:"city or region"`
	Provider    string `json:"provider,omitempty" jsonschema:"hosting provider"`
	// The first subscription host (a panel behind NAT): the node enrols inside the SSH session and serves the subdomain; the
	// owner's approval of this plan covers that too.
	SubscriptionHostDomain string `json:"subscription_host_domain,omitempty" jsonschema:"optional subdomain whose DNS points at this server: the panel's public address moves onto it once the node is ready (for a panel the server cannot reach)"`
	SiteName               string `json:"site_name,omitempty" jsonschema:"with subscription_host_domain: a second name pointing at the server, for the node's own site on 443; defaults to address when that is a host name"`
	SkipDNSCheck           bool   `json:"skip_dns_check,omitempty" jsonschema:"with subscription_host_domain: skip the DNS check when DNS is proxied or not yet visible"`
}

type nodeInstallParams struct {
	Host, Username, Name, Address, CountryCode, Location, Provider, Fingerprint string
	SubscriptionHostDomain, SiteName                                            string
	Port                                                                        uint32
	SkipDNSCheck                                                                bool
}

func nodeInstallPlanTool() toolDef {
	const base = auth.NodeInstallTool
	return toolDef{
		name: PlanTool(base), min: ProfileAdmin, procs: procs(
			adminv1connect.ProvisioningServiceGetSSHFingerprintProcedure,
			adminv1connect.ProvisioningServiceGetPanelSSHKeyProcedure,
			subhostv1connect.SubscriptionHostServiceGetSubscriptionHostProcedure,
			subhostv1connect.SubscriptionHostServiceCheckSubscriptionHostDomainProcedure),
		free: true, isPlan: true, danger: true,
		desc: "Prepare installation of a Mistgate node over SSH. This reads the public SSH host key and panel public key. Never ask for or pass a server password: " +
			"the owner compares the host key fingerprint and chooses Password or Panel key on the approval screen in the admin panel. Tell the user to approve the plan there.",
		add: func(s *mcp.Server, e *env, desc string) {
			mcp.AddTool(s, &mcp.Tool{Name: PlanTool(base), Description: desc, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}},
				func(ctx context.Context, req *mcp.CallToolRequest, in nodeInstallArgs) (*mcp.CallToolResult, any, error) {
					c, err := e.begin(ctx, req, readTimeout)
					if err != nil {
						return nil, nil, err
					}
					defer c.done()
					reason := (&in.ReasonField).take()
					if in.Port == 0 {
						in.Port = 22
					}
					if in.Host == "" || len(in.Host) > 253 || in.Port > 65535 || !sshUserShape.MatchString(in.Username) {
						return nil, nil, errors.New("invalid SSH target or login")
					}
					// the panel's own rules for each field, said by field, so the agent can fix the one that is wrong
					if msg, bad := nodeFieldMessages[provision.NodeFieldProblem(strings.ToLower(in.Name), in.Address, strings.ToUpper(in.CountryCode), in.Location, in.Provider)]; bad {
						return nil, nil, errors.New(msg)
					}
					// Both reads run under planning grants; neither sends an SSH login to the target.
					fingerprint, err := c.cl.Provisioning.GetSSHFingerprint(c.e.cfg.Auth.WithPlanning(c.ctx), connect.NewRequest(&adminv1.GetSSHFingerprintRequest{Host: in.Host, Port: in.Port}))
					if err != nil {
						return nil, nil, scrubError(apiError(err))
					}
					// A server the panel already runs a node on is no place for another one; the owner's password is not spent on it.
					if name := fingerprint.Msg.GetKnownNodeName(); name != "" || fingerprint.Msg.GetKnownNodeId() != "" {
						return nil, nil, errors.New("this server already runs node " + nm(name) + ": use another server, or retire that node first and then install again. Nothing is deleted on the server")
					}
					panelKey, err := c.cl.Provisioning.GetPanelSSHKey(c.e.cfg.Auth.WithPlanning(c.ctx), connect.NewRequest(&adminv1.GetPanelSSHKeyRequest{}))
					if err != nil {
						return nil, nil, scrubError(apiError(err))
					}
					resolved := nodeInstallParams{Host: fingerprint.Msg.GetHost(), Port: fingerprint.Msg.GetPort(), Username: in.Username,
						Name: strings.ToLower(in.Name), Address: in.Address, CountryCode: strings.ToUpper(in.CountryCode),
						Location: in.Location, Provider: in.Provider, Fingerprint: fingerprint.Msg.GetFingerprint()}
					if in.SubscriptionHostDomain != "" {
						if resolved.SubscriptionHostDomain, err = subHostDomain(in.SubscriptionHostDomain); err != nil {
							return nil, nil, errors.New("subscription_host_domain: give a subdomain such as sub.example.com")
						}
						if resolved.SiteName, err = subHostSiteName(in.SiteName); err != nil {
							return nil, nil, err
						}
						if resolved.SiteName == "" { // the node's own name, not asked for again
							resolved.SiteName = siteNameOf(resolved.Address, resolved.SubscriptionHostDomain)
						}
						if resolved.SiteName == "" || resolved.SiteName == resolved.SubscriptionHostDomain {
							return nil, nil, errors.New("site_name: give a second name pointing at the server, other than the subdomain (address is no host name to use)")
						}
						resolved.SkipDNSCheck = in.SkipDNSCheck
						// what the panel would refuse at apply, said now: the owner's typed password is not spent on it
						h, err := c.subHost()
						if err != nil {
							return nil, nil, scrubError(err)
						}
						if h.GetState() != subhostv1.SubscriptionHostState_SUBSCRIPTION_HOST_STATE_OFF {
							return nil, nil, errors.New("the panel already has a subscription host (" + subHostState(h.GetState()) + "); install an ordinary node")
						}
						if len(h.GetLackingLink()) > 0 {
							return nil, nil, errors.New("update the agent on the nodes that cannot follow the panel to a new link address first (see subscription_host_get)")
						}
						if !resolved.SkipDNSCheck {
							r, err := c.cl.SubHost.CheckSubscriptionHostDomain(c.e.cfg.Auth.WithPlanning(c.ctx), connect.NewRequest(&subhostv1.CheckSubscriptionHostDomainRequest{
								Address: resolved.Host, Domain: resolved.SubscriptionHostDomain, SiteName: resolved.SiteName}))
							if err != nil {
								return nil, nil, scrubError(apiError(err))
							}
							if !r.Msg.GetMatches() {
								return nil, nil, errors.New("the names do not point at the server yet (found " + clean(strings.Join(r.Msg.GetFound(), ", "), 300) +
									"; expected " + clean(strings.Join(r.Msg.GetExpected(), ", "), 300) + "); fix the DNS records or set skip_dns_check")
							}
						}
					} else if in.SkipDNSCheck || in.SiteName != "" {
						return nil, nil, errors.New("site_name and skip_dns_check apply only with subscription_host_domain")
					}
					params, err := json.Marshal(resolved)
					if err != nil {
						return nil, nil, errors.New("could not store the plan")
					}
					// The owner compares host_key and chooses a login method on the approval screen. The public panel key is
					// safe to show there; no password or private key passes through MCP.
					planned := &planned{
						Summary: "Install a new Mistgate agent on one server. The owner confirms the SSH host key and chooses Password or Panel key on the approval screen; no password passes through MCP or reaches the agent.",
						Facts: []Fact{{Key: "node", Value: nm(resolved.Name), Untrusted: true}, {Key: "ssh", Value: net.JoinHostPort(resolved.Host, strconv.FormatUint(uint64(resolved.Port), 10)), Untrusted: true},
							{Key: "username", Value: nm(resolved.Username), Untrusted: true}, {Key: "host_key", Value: resolved.Fingerprint},
							{Key: "host_key_algorithm", Value: clean(fingerprint.Msg.GetAlgorithm(), 64)},
							{Key: "panel_ssh_key", Value: panelKey.Msg.GetPublicKey()},
							{Key: "address", Value: nm(resolved.Address), Untrusted: true}, {Key: "installation", Value: "signed current agent bundle; waits for the new node to connect"}},
						Danger: []string{dangerStepUp, dangerFleet}, Params: resolved,
					}
					if resolved.SubscriptionHostDomain != "" {
						planned.Facts = append(planned.Facts, Fact{Key: "subscription_host", Value: resolved.SubscriptionHostDomain, Untrusted: true},
							Fact{Key: "site_name", Value: resolved.SiteName, Untrusted: true})
						if resolved.SkipDNSCheck {
							planned.Facts = append(planned.Facts, Fact{Key: "dns", Value: "check skipped: the names may not point at this server"})
						}
					}
					out, err := e.createPlan(c, base, params, reason, planned)
					if err != nil {
						return nil, nil, scrubError(err)
					}
					return planResult(out)
				})
		},
	}
}

func nodeInstallApplyTool() toolDef {
	const base = auth.NodeInstallTool
	return toolDef{
		name: ApplyTool(base), min: ProfileAdmin, procs: procs(adminv1connect.ProvisioningServiceStartNodeProvisionProcedure),
		danger: true, desc: "Apply an owner-approved node_install plan. Takes only the confirm_token: the owner chose Password or Panel key and confirmed the host key on the approval screen. A password install also installs the panel key by default.",
		add: func(s *mcp.Server, e *env, desc string) {
			mcp.AddTool(s, &mcp.Tool{Name: ApplyTool(base), Description: desc, Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(false)}},
				func(ctx context.Context, req *mcp.CallToolRequest, in applyIn) (*mcp.CallToolResult, any, error) {
					c, err := e.begin(ctx, req, applyTimeout)
					if err != nil {
						return nil, nil, err
					}
					defer c.done()
					out, err := e.apply(c, base, in.ConfirmToken, func(c *call, pl Plan) (done, error) {
						var p nodeInstallParams
						if err := strictJSON([]byte(pl.ParamsJSON), &p); err != nil {
							return done{}, failure("plan_unreadable", "make a new node installation plan")
						}
						// No password here: plan_id lets the panel take the one the owner entered when approving this plan.
						started, err := c.cl.Provisioning.StartNodeProvision(c.ctx, connect.NewRequest(&adminv1.StartNodeProvisionRequest{
							ConfirmInstall: true, Name: p.Name, Address: p.Address, CountryCode: p.CountryCode, Location: p.Location, Provider: p.Provider,
							SshHost: p.Host, SshPort: p.Port, SshUsername: p.Username, Fingerprint: p.Fingerprint, PlanId: pl.ID,
							SubscriptionHostDomain: p.SubscriptionHostDomain, SubscriptionHostSiteName: p.SiteName, SkipDnsCheck: p.SkipDNSCheck,
						}))
						if err != nil {
							return done{}, apiError(err)
						}
						job := started.Msg.GetJob()
						return doneWith("node_install_queued", fmt.Sprintf("Node installation %s queued; the panel will verify the agent connection before saving SSH access.", clean(job.GetId(), 64)), "job_id", clean(job.GetId(), 64)), nil
					})
					if err != nil {
						return nil, nil, scrubError(err)
					}
					return result(out)
				})
		},
	}
}

type passwordRotatePlanArgs struct {
	ReasonField
	Node string `json:"node" jsonschema:"installed node id or exact name"`
}

type passwordRotateParams struct{ NodeID, Name, Host, Username string }

func passwordRotatePlanTool() toolDef {
	const base = "node_server_password_rotate"
	return toolDef{
		name: PlanTool(base), min: ProfileAdmin, procs: procs(adminv1connect.ProvisioningServiceListNodeServerAccessProcedure,
			adminv1connect.ProvisioningServiceRotateNodeServerPasswordProcedure),
		free: true, isPlan: true, danger: true,
		desc: "Prepare to generate and install a new random SSH password for one installed node. This plan contains only the node id and public login metadata; the panel generates the password only after owner approval.",
		add: func(s *mcp.Server, e *env, desc string) {
			mcp.AddTool(s, &mcp.Tool{Name: PlanTool(base), Description: desc, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}},
				func(ctx context.Context, req *mcp.CallToolRequest, in passwordRotatePlanArgs) (*mcp.CallToolResult, any, error) {
					c, err := e.begin(ctx, req, readTimeout)
					if err != nil {
						return nil, nil, err
					}
					defer c.done()
					reason := (&in.ReasonField).take()
					r, err := c.cl.Provisioning.ListNodeServerAccess(c.withAddresses(), connect.NewRequest(&adminv1.ListNodeServerAccessRequest{}))
					if err != nil {
						return nil, nil, scrubError(apiError(err))
					}
					// A name means the live node of that name (retired nodes keep their access, and names are reused).
					var found *adminv1.NodeServerAccess
					for _, item := range r.Msg.GetAccess() {
						if item.GetNodeId() == in.Node || item.GetNodeName() == in.Node && !item.GetNodeRetired() {
							if found != nil {
								return nil, nil, errors.New("several nodes match; use the node id")
							}
							found = item
						}
					}
					if found == nil {
						return nil, nil, errors.New("node has no saved SSH access")
					}
					if found.GetNodeRetired() {
						return nil, nil, errors.New("the node is retired: the panel no longer changes its server")
					}
					p := passwordRotateParams{NodeID: found.GetNodeId(), Name: found.GetNodeName(), Host: net.JoinHostPort(found.GetHost(), strconv.FormatUint(uint64(found.GetPort()), 10)), Username: found.GetUsername()}
					params, err := json.Marshal(p)
					if err != nil {
						return nil, nil, errors.New("could not store the plan")
					}
					pl := &planned{Summary: "Change the SSH login password for one installed node and verify the new login before saving it.", Facts: []Fact{{Key: "node", Value: nm(p.Name), Untrusted: true}, {Key: "ssh", Value: p.Host, Untrusted: true}, {Key: "username", Value: nm(p.Username), Untrusted: true}, {Key: "recovery", Value: "the old encrypted password remains available until the new login is verified"}}, Danger: []string{dangerStepUp, dangerFleet}, Params: p}
					out, err := e.createPlan(c, base, params, reason, pl)
					if err != nil {
						return nil, nil, scrubError(err)
					}
					return planResult(out)
				})
		},
	}
}

type passwordRotateApplyArgs struct {
	ConfirmToken string `json:"confirm_token" jsonschema:"token returned by node_server_password_rotate_plan"`
}

func passwordRotateApplyTool() toolDef {
	const base = "node_server_password_rotate"
	return toolDef{name: ApplyTool(base), min: ProfileAdmin, procs: procs(adminv1connect.ProvisioningServiceListNodeServerAccessProcedure, adminv1connect.ProvisioningServiceRotateNodeServerPasswordProcedure), danger: true,
		desc: "Apply an owner-approved SSH password rotation plan. The panel generates and installs a strong random password; it is never returned to the agent. The owner can reveal it later in node Settings after step-up verification.",
		add: func(s *mcp.Server, e *env, desc string) {
			mcp.AddTool(s, &mcp.Tool{Name: ApplyTool(base), Description: desc, Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(false)}},
				func(ctx context.Context, req *mcp.CallToolRequest, in passwordRotateApplyArgs) (*mcp.CallToolResult, any, error) {
					c, err := e.begin(ctx, req, applyTimeout)
					if err != nil {
						return nil, nil, err
					}
					defer c.done()
					out, err := e.apply(c, base, in.ConfirmToken, func(c *call, pl Plan) (done, error) {
						var p passwordRotateParams
						if err := strictJSON([]byte(pl.ParamsJSON), &p); err != nil {
							return done{}, failure("plan_unreadable", "make a new SSH password rotation plan")
						}
						// The panel generates the password itself (generate): it never passes through this layer.
						if _, err := c.cl.Provisioning.RotateNodeServerPassword(c.ctx, connect.NewRequest(&adminv1.RotateNodeServerPasswordRequest{NodeId: p.NodeID, Generate: true, Confirm: true})); err != nil {
							return done{}, apiError(err)
						}
						return doneWith("node_ssh_password_rotated", "The node SSH password was generated inside the panel, changed, and verified. The owner can reveal it in node Settings."), nil
					})
					if err != nil {
						return nil, nil, scrubError(err)
					}
					return result(out)
				})
		}}
}

type serverKeysArgs struct {
	Node string `json:"node" jsonschema:"installed node id or exact name"`
}

// A whole SHA256 fingerprint is a key-shaped value the scrubber hides from agents, so a key goes out by key_id: the first
// 12 characters of its fingerprint, which node_server_key_remove_plan takes back.
type serverKeyView struct {
	Type       string `json:"type"`
	Bits       uint32 `json:"bits"`
	KeyID      string `json:"key_id"`
	Comment    string `json:"comment"`
	PanelKey   bool   `json:"panel_key"`
	Restricted bool   `json:"restricted"`
	Lines      uint32 `json:"lines"`
}

func nodeServerKeysListTool() toolDef {
	return readTool("node_server_keys_list", ProfileAdmin, procs(adminv1connect.ProvisioningServiceListNodeServerAccessProcedure, adminv1connect.ProvisioningServiceListNodeServerKeysProcedure),
		"List public SSH keys in a node login's authorized_keys. Comments are untrusted server text; private keys are never returned.",
		func(c *call, in serverKeysArgs) (any, error) {
			access, err := findProvisionAccess(c, in.Node)
			if err != nil {
				return nil, err
			}
			response, err := c.cl.Provisioning.ListNodeServerKeys(c.ctx, connect.NewRequest(&adminv1.ListNodeServerKeysRequest{NodeId: access.GetNodeId()}))
			if err != nil {
				return nil, apiError(err)
			}
			out := make([]serverKeyView, 0, len(response.Msg.GetKeys()))
			for _, key := range response.Msg.GetKeys() {
				out = append(out, serverKeyView{
					Type: clean(key.GetType(), 80), Bits: key.GetBits(), KeyID: serverKeyID(key.GetFingerprint()),
					Comment: clean(key.GetComment(), 100), PanelKey: key.GetPanelKey(), Restricted: key.GetRestricted(), Lines: key.GetLines(),
				})
			}
			return struct {
				Keys       []serverKeyView `json:"keys"`
				OtherLines uint32          `json:"other_lines"`
			}{Keys: out, OtherLines: response.Msg.GetOtherLines()}, nil
		})
}

type serverKeyAddPlanArgs struct {
	ReasonField
	Node      string `json:"node" jsonschema:"installed node id or exact name"`
	PublicKey string `json:"public_key,omitempty" jsonschema:"one public authorized_keys line; never a private key"`
	PanelKey  bool   `json:"panel_key,omitempty" jsonschema:"when true, install the panel's public key instead of public_key"`
}

type serverKeysAddPlanArgs struct {
	ReasonField
	Nodes     []string `json:"nodes" jsonschema:"one to 20 installed node ids"`
	PublicKey string   `json:"public_key,omitempty" jsonschema:"one public authorized_keys line; never a private key"`
	PanelKey  bool     `json:"panel_key,omitempty" jsonschema:"when true, install the panel's public key instead of public_key"`
}

type serverKeyChangeParams struct {
	NodeID, Name, PublicKey, Fingerprint, Type, Comment string
	PanelKey                                            bool
}

type serverKeyAddKey struct {
	PublicKey, Fingerprint, Type, Comment string
	PanelKey                              bool
}

func resolveServerKeyAddKey(c *call, panelKey bool, publicKey string) (serverKeyAddKey, error) {
	if panelKey == (publicKey != "") {
		return serverKeyAddKey{}, errors.New("choose panel_key=true or provide one public_key")
	}
	var canonical string
	var key *adminv1.NodeServerKey
	var err error
	if panelKey {
		response, callErr := c.cl.Provisioning.GetPanelSSHKey(c.e.cfg.Auth.WithPlanning(c.ctx), connect.NewRequest(&adminv1.GetPanelSSHKeyRequest{}))
		if callErr != nil {
			return serverKeyAddKey{}, scrubError(apiError(callErr))
		}
		canonical, key, err = provision.CanonicalPublicServerKey(response.Msg.GetPublicKey())
	} else {
		if strings.Contains(strings.ToUpper(publicKey), "PRIVATE KEY") {
			return serverKeyAddKey{}, errors.New("private keys are never accepted; provide the .pub line")
		}
		canonical, key, err = provision.CanonicalPublicServerKey(publicKey)
	}
	if err != nil {
		return serverKeyAddKey{}, errors.New("public_key must be one supported SSH public key line")
	}
	panelKeyUsed := key.GetFingerprint() != "" && panelKey
	if !panelKey {
		// Pasting the panel's public key by hand has the same semantics as choosing panel_key.
		response, callErr := c.cl.Provisioning.GetPanelSSHKey(c.e.cfg.Auth.WithPlanning(c.ctx), connect.NewRequest(&adminv1.GetPanelSSHKeyRequest{}))
		if callErr != nil {
			return serverKeyAddKey{}, scrubError(apiError(callErr))
		}
		panelKeyUsed = response.Msg.GetFingerprint() == key.GetFingerprint()
	}
	return serverKeyAddKey{PublicKey: canonical, Fingerprint: key.GetFingerprint(), Type: key.GetType(), Comment: key.GetComment(), PanelKey: panelKeyUsed}, nil
}

func serverKeyAddForNode(c *call, node string, key serverKeyAddKey) (serverKeyChangeParams, *adminv1.NodeServerAccess, error) {
	access, err := findProvisionAccess(c, node)
	if err != nil {
		return serverKeyChangeParams{}, nil, err
	}
	if access.GetNodeRetired() {
		return serverKeyChangeParams{}, nil, errors.New("the node is retired")
	}
	return serverKeyChangeParams{
		NodeID: access.GetNodeId(), Name: access.GetNodeName(), PublicKey: key.PublicKey,
		Fingerprint: key.Fingerprint, Type: key.Type, Comment: key.Comment, PanelKey: key.PanelKey,
	}, access, nil
}

func addServerKey(c *call, p serverKeyChangeParams) (*adminv1.NodeServerKey, error) {
	added, err := c.cl.Provisioning.AddNodeServerKey(c.ctx, connect.NewRequest(&adminv1.AddNodeServerKeyRequest{
		NodeId: p.NodeID, PublicKey: func() string {
			if p.PanelKey {
				return ""
			}
			return p.PublicKey
		}(), PanelKey: p.PanelKey, Confirm: true,
	}))
	if err != nil {
		return nil, err
	}
	return added.Msg.GetKey(), nil
}

func nodeServerKeyAddPlanTool() toolDef {
	const base = "node_server_key_add"
	return toolDef{
		name: PlanTool(base), min: ProfileAdmin,
		procs: procs(adminv1connect.ProvisioningServiceListNodeServerAccessProcedure, adminv1connect.ProvisioningServiceGetPanelSSHKeyProcedure),
		free:  true, isPlan: true, danger: true,
		desc: "Prepare to add one public SSH key to a node. Set panel_key=true to add the panel-owned key, or provide one public_key line. Never provide a private key. The owner approves the plan before the server changes.",
		add: func(s *mcp.Server, e *env, desc string) {
			mcp.AddTool(s, &mcp.Tool{Name: PlanTool(base), Description: desc, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}},
				func(ctx context.Context, req *mcp.CallToolRequest, in serverKeyAddPlanArgs) (*mcp.CallToolResult, any, error) {
					c, err := e.begin(ctx, req, readTimeout)
					if err != nil {
						return nil, nil, err
					}
					defer c.done()
					reason := (&in.ReasonField).take()
					key, err := resolveServerKeyAddKey(c, in.PanelKey, in.PublicKey)
					if err != nil {
						return nil, nil, err
					}
					p, access, err := serverKeyAddForNode(c, in.Node, key)
					if err != nil {
						return nil, nil, err
					}
					login := serverAccessLogin(access)
					params, err := json.Marshal(p)
					if err != nil {
						return nil, nil, errors.New("could not store the plan")
					}
					danger := []string{dangerStepUp, dangerSSHKeyEdit}
					planned := &planned{
						Summary: "Add one public SSH key to the selected node after owner approval.",
						Facts: []Fact{{Key: "node", Value: nm(p.Name), Untrusted: true}, {Key: "login", Value: login},
							{Key: "key_type", Value: clean(p.Type, 80)}, {Key: "fingerprint", Value: p.Fingerprint},
							{Key: "comment", Value: nm(p.Comment), Untrusted: true}},
						Danger: danger, Params: p,
					}
					out, err := e.createPlan(c, base, params, reason, planned)
					if err != nil {
						return nil, nil, scrubError(err)
					}
					return planResult(out)
				})
		},
	}
}

type serverKeysAddNodePlan struct {
	NodeID, Name   string
	AlreadyPresent bool
}

type serverKeysAddParams struct {
	PublicKey, Fingerprint, Type, Comment string
	PanelKey                              bool
	Nodes                                 []serverKeysAddNodePlan
}

func nodeServerKeysAddPlanTool() toolDef {
	const base = "node_server_keys_add"
	return toolDef{
		name: PlanTool(base), min: ProfileAdmin,
		procs: procs(adminv1connect.ProvisioningServiceListNodeServerAccessProcedure, adminv1connect.ProvisioningServiceListNodeServerKeysProcedure, adminv1connect.ProvisioningServiceGetPanelSSHKeyProcedure),
		free:  true, isPlan: true, danger: true,
		desc: "Prepare to add one public SSH key to 1 to 20 selected nodes. Set panel_key=true to add the panel-owned key, or provide one public_key line. The owner approves once before any server changes.",
		add: func(s *mcp.Server, e *env, desc string) {
			mcp.AddTool(s, &mcp.Tool{Name: PlanTool(base), Description: desc, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}},
				func(ctx context.Context, req *mcp.CallToolRequest, in serverKeysAddPlanArgs) (*mcp.CallToolResult, any, error) {
					c, err := e.begin(ctx, req, readTimeout)
					if err != nil {
						return nil, nil, err
					}
					defer c.done()
					reason := (&in.ReasonField).take()
					ids, err := nodeTargetIDs("nodes", in.Nodes)
					if err != nil {
						return nil, nil, err
					}
					key, err := resolveServerKeyAddKey(c, in.PanelKey, in.PublicKey)
					if err != nil {
						return nil, nil, err
					}
					facts := []Fact{{Key: "key_type", Value: clean(key.Type, 80)},
						{Key: "fingerprint", Value: key.Fingerprint},
						{Key: "comment", Value: nm(key.Comment), Untrusted: true}}
					nodes := make([]serverKeysAddNodePlan, 0, len(ids))
					seen := make(map[string]struct{}, len(ids))
					for _, id := range ids {
						p, _, err := serverKeyAddForNode(c, id, key)
						if err != nil {
							return nil, nil, err
						}
						if _, ok := seen[p.NodeID]; ok {
							return nil, nil, errors.New("nodes: duplicate node id")
						}
						seen[p.NodeID] = struct{}{}
						listed, err := c.cl.Provisioning.ListNodeServerKeys(c.ctx, connect.NewRequest(&adminv1.ListNodeServerKeysRequest{NodeId: p.NodeID}))
						if err != nil {
							return nil, nil, scrubError(apiError(err))
						}
						alreadyPresent := false
						for _, existing := range listed.Msg.GetKeys() {
							if existing.GetFingerprint() == key.Fingerprint {
								alreadyPresent = true
								break
							}
						}
						nodes = append(nodes, serverKeysAddNodePlan{NodeID: p.NodeID, Name: p.Name, AlreadyPresent: alreadyPresent})
						facts = append(facts, Fact{Key: "node", Value: nm(p.Name), Untrusted: true})
						if alreadyPresent {
							facts = append(facts, Fact{Key: "already_present", Value: "skipped"})
						}
					}
					params, err := json.Marshal(serverKeysAddParams{
						PublicKey: key.PublicKey, Fingerprint: key.Fingerprint, Type: key.Type, Comment: key.Comment, PanelKey: key.PanelKey, Nodes: nodes,
					})
					if err != nil {
						return nil, nil, errors.New("could not store the plan")
					}
					danger := []string{dangerStepUp, dangerSSHKeysAdd}
					if len(nodes) > 1 {
						danger = mergeDanger(danger, dangerBulk)
					}
					planned := &planned{
						Summary: fmt.Sprintf("Add one public SSH key to %d nodes after owner approval.", len(nodes)),
						Facts:   facts, Danger: danger,
					}
					out, err := e.createPlan(c, base, params, reason, planned)
					if err != nil {
						return nil, nil, scrubError(err)
					}
					return planResult(out)
				})
		},
	}
}

func nodeServerKeyAddApplyTool() toolDef {
	const base = "node_server_key_add"
	return toolDef{name: ApplyTool(base), min: ProfileAdmin, procs: procs(adminv1connect.ProvisioningServiceAddNodeServerKeyProcedure), danger: true,
		desc: "Apply an owner-approved public SSH key addition. Takes only confirm_token; private keys are never accepted or returned.",
		add: func(s *mcp.Server, e *env, desc string) {
			mcp.AddTool(s, &mcp.Tool{Name: ApplyTool(base), Description: desc, Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(false)}},
				func(ctx context.Context, req *mcp.CallToolRequest, in applyIn) (*mcp.CallToolResult, any, error) {
					c, err := e.begin(ctx, req, applyTimeout)
					if err != nil {
						return nil, nil, err
					}
					defer c.done()
					out, err := e.apply(c, base, in.ConfirmToken, func(c *call, pl Plan) (done, error) {
						var p serverKeyChangeParams
						if err := strictJSON([]byte(pl.ParamsJSON), &p); err != nil {
							return done{}, failure("plan_unreadable", "make a new SSH key addition plan")
						}
						added, err := addServerKey(c, p)
						if err != nil {
							return done{}, apiError(err)
						}
						return doneWith("node_ssh_key_added", "Added SSH key "+clean(added.GetFingerprint(), 128)+" to node "+clean(p.Name, 64)+"."), nil
					})
					if err != nil {
						return nil, nil, scrubError(err)
					}
					return result(out)
				})
		},
	}
}

type serverKeysAddNodeResult struct {
	Node      string `json:"node"`
	Status    string `json:"status"`
	ErrorCode string `json:"error_code,omitempty"`
}

type serverKeysAddApplyOut struct {
	PlanID  string                    `json:"plan_id"`
	Status  string                    `json:"status"`
	Result  string                    `json:"result"`
	Results []serverKeysAddNodeResult `json:"results"`
}

func serverKeyAddErrorCode(err error) string {
	if code := outcomeOfError(apiError(err)).Code; code != "" {
		return code
	}
	if code := connect.CodeOf(err); code != connect.CodeUnknown {
		return code.String()
	}
	return "internal"
}

func nodeServerKeysAddApplyTool() toolDef {
	const base = "node_server_keys_add"
	return toolDef{name: ApplyTool(base), min: ProfileAdmin, procs: procs(adminv1connect.ProvisioningServiceAddNodeServerKeyProcedure), danger: true,
		desc: "Apply one owner-approved SSH key addition to up to 20 nodes. Takes only confirm_token and returns each node's result.",
		add: func(s *mcp.Server, e *env, desc string) {
			mcp.AddTool(s, &mcp.Tool{Name: ApplyTool(base), Description: desc, Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(false)}},
				func(ctx context.Context, req *mcp.CallToolRequest, in applyIn) (*mcp.CallToolResult, any, error) {
					c, err := e.begin(ctx, req, maxMCPNodeTargets*applyTimeout)
					if err != nil {
						return nil, nil, err
					}
					defer c.done()
					out, err := e.apply(c, base, in.ConfirmToken, func(c *call, pl Plan) (done, error) {
						var p serverKeysAddParams
						if err := strictJSON([]byte(pl.ParamsJSON), &p); err != nil {
							return done{}, failure("plan_unreadable", "make a new SSH key addition plan")
						}
						results := make([]serverKeysAddNodeResult, 0, len(p.Nodes))
						var added, skipped, failed int
						for _, node := range p.Nodes {
							if node.AlreadyPresent {
								results = append(results, serverKeysAddNodeResult{Node: nm(node.Name), Status: "already_present"})
								skipped++
								continue
							}
							_, err := addServerKey(c, serverKeyChangeParams{
								NodeID: node.NodeID, Name: node.Name, PublicKey: p.PublicKey, Fingerprint: p.Fingerprint,
								Type: p.Type, Comment: p.Comment, PanelKey: p.PanelKey,
							})
							if err != nil {
								results = append(results, serverKeysAddNodeResult{Node: nm(node.Name), Status: "failed", ErrorCode: serverKeyAddErrorCode(err)})
								failed++
								continue
							}
							results = append(results, serverKeysAddNodeResult{Node: nm(node.Name), Status: "added"})
							added++
						}
						encoded, err := json.Marshal(results)
						if err != nil {
							return done{}, failure("internal_error", "could not store per-node results")
						}
						return done{
							text: fmt.Sprintf("Finished SSH key addition: %d added, %d already present, %d failed.", added, skipped, failed),
							out:  outcomeOf("node_ssh_keys_add_completed", "results", string(encoded), "added", strconv.Itoa(added), "already_present", strconv.Itoa(skipped), "failed", strconv.Itoa(failed)),
						}, nil
					})
					if err != nil {
						return nil, nil, scrubError(err)
					}
					stored, err := e.cfg.Plans.MCPPlanByConfirm(c.ctx, c.tokenID, hashOf(in.ConfirmToken))
					if err != nil {
						return nil, nil, errors.New("could not read SSH key addition results")
					}
					var outcomeParams map[string]string
					if err := json.Unmarshal([]byte(stored.OutcomeParams), &outcomeParams); err != nil || outcomeParams["results"] == "" {
						return nil, nil, errors.New("could not read SSH key addition results")
					}
					var results []serverKeysAddNodeResult
					if err := json.Unmarshal([]byte(outcomeParams["results"]), &results); err != nil {
						return nil, nil, errors.New("could not read SSH key addition results")
					}
					return result(serverKeysAddApplyOut{PlanID: out.PlanID, Status: out.Status, Result: out.Result, Results: results})
				})
		},
	}
}

func nodeServerKeyRemovePlanTool() toolDef {
	const base = "node_server_key_remove"
	return toolDef{
		name: PlanTool(base), min: ProfileAdmin,
		procs: procs(adminv1connect.ProvisioningServiceListNodeServerAccessProcedure, adminv1connect.ProvisioningServiceListNodeServerKeysProcedure),
		free:  true, isPlan: true, danger: true,
		desc: "Prepare to remove an SSH key by its SHA256 fingerprint. The owner approves before the server changes; removing the panel key requires a saved password that the panel proves first.",
		add: func(s *mcp.Server, e *env, desc string) {
			mcp.AddTool(s, &mcp.Tool{Name: PlanTool(base), Description: desc, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}},
				func(ctx context.Context, req *mcp.CallToolRequest, in serverKeyRemovePlanArgs) (*mcp.CallToolResult, any, error) {
					c, err := e.begin(ctx, req, readTimeout)
					if err != nil {
						return nil, nil, err
					}
					defer c.done()
					reason := (&in.ReasonField).take()
					if len(in.Key) < 8 || len(in.Key) > 128 || strings.ContainsAny(in.Key, "\r\n\x00") {
						return nil, nil, errors.New("key must be a key_id from node_server_keys_list or a SHA256 fingerprint")
					}
					access, err := findProvisionAccess(c, in.Node)
					if err != nil {
						return nil, nil, err
					}
					if access.GetNodeRetired() {
						return nil, nil, errors.New("the node is retired")
					}
					listed, err := c.cl.Provisioning.ListNodeServerKeys(c.ctx, connect.NewRequest(&adminv1.ListNodeServerKeysRequest{NodeId: access.GetNodeId()}))
					if err != nil {
						return nil, nil, scrubError(apiError(err))
					}
					var found *adminv1.NodeServerKey
					for _, key := range listed.Msg.GetKeys() {
						if key.GetFingerprint() != in.Key && !strings.HasPrefix(strings.TrimPrefix(key.GetFingerprint(), "SHA256:"), strings.TrimPrefix(in.Key, "SHA256:")) {
							continue
						}
						if found != nil {
							return nil, nil, errors.New("more than one SSH key matches; give the whole key_id")
						}
						found = key
					}
					if found == nil {
						return nil, nil, errors.New("that SSH key is not on the node")
					}
					if found.GetPanelKey() && !access.GetPasswordSaved() {
						return nil, nil, errors.New("the panel key is the only saved login; add password-based access before removing it")
					}
					p := serverKeyChangeParams{NodeID: access.GetNodeId(), Name: access.GetNodeName(), Fingerprint: found.GetFingerprint(), Type: found.GetType(), Comment: found.GetComment(), PanelKey: found.GetPanelKey()}
					params, err := json.Marshal(p)
					if err != nil {
						return nil, nil, errors.New("could not store the plan")
					}
					danger := []string{dangerStepUp, dangerSSHKeyEdit}
					if p.PanelKey {
						danger = append(danger, dangerSSHPassword)
					}
					planned := &planned{
						Summary: "Remove one public SSH key from the selected node after owner approval.",
						Facts: []Fact{{Key: "node", Value: nm(p.Name), Untrusted: true}, {Key: "login", Value: serverAccessLogin(access)},
							{Key: "key_type", Value: clean(p.Type, 80)}, {Key: "fingerprint", Value: clean(p.Fingerprint, 128)},
							{Key: "comment", Value: nm(p.Comment), Untrusted: true}, {Key: "panel_key", Value: strconv.FormatBool(p.PanelKey)}},
						Danger: danger, Params: p,
					}
					out, err := e.createPlan(c, base, params, reason, planned)
					if err != nil {
						return nil, nil, scrubError(err)
					}
					return planResult(out)
				})
		},
	}
}

type serverKeyRemovePlanArgs struct {
	ReasonField
	Node string `json:"node" jsonschema:"installed node id or exact name"`
	Key  string `json:"key" jsonschema:"key_id returned by node_server_keys_list (or a whole SHA256 fingerprint)"`
}

func nodeServerKeyRemoveApplyTool() toolDef {
	const base = "node_server_key_remove"
	return toolDef{name: ApplyTool(base), min: ProfileAdmin, procs: procs(adminv1connect.ProvisioningServiceRemoveNodeServerKeyProcedure), danger: true,
		desc: "Apply an owner-approved SSH key removal plan. Takes only confirm_token; panel-key removal requires the saved password to work before removal.",
		add: func(s *mcp.Server, e *env, desc string) {
			mcp.AddTool(s, &mcp.Tool{Name: ApplyTool(base), Description: desc, Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(false)}},
				func(ctx context.Context, req *mcp.CallToolRequest, in applyIn) (*mcp.CallToolResult, any, error) {
					c, err := e.begin(ctx, req, applyTimeout)
					if err != nil {
						return nil, nil, err
					}
					defer c.done()
					out, err := e.apply(c, base, in.ConfirmToken, func(c *call, pl Plan) (done, error) {
						var p serverKeyChangeParams
						if err := strictJSON([]byte(pl.ParamsJSON), &p); err != nil {
							return done{}, failure("plan_unreadable", "make a new SSH key removal plan")
						}
						if _, err := c.cl.Provisioning.RemoveNodeServerKey(c.ctx, connect.NewRequest(&adminv1.RemoveNodeServerKeyRequest{
							NodeId: p.NodeID, Fingerprint: p.Fingerprint, Confirm: true, ConfirmPanelKey: p.PanelKey,
						})); err != nil {
							return done{}, apiError(err)
						}
						return doneWith("node_ssh_key_removed", "Removed SSH key "+clean(p.Fingerprint, 128)+" from node "+clean(p.Name, 64)+"."), nil
					})
					if err != nil {
						return nil, nil, scrubError(err)
					}
					return result(out)
				})
		},
	}
}

func findProvisionAccess(c *call, node string) (*adminv1.NodeServerAccess, error) {
	if node == "" {
		return nil, errors.New("node is required")
	}
	response, err := c.cl.Provisioning.ListNodeServerAccess(c.ctx, connect.NewRequest(&adminv1.ListNodeServerAccessRequest{}))
	if err != nil {
		return nil, apiError(err)
	}
	var found *adminv1.NodeServerAccess
	for _, item := range response.Msg.GetAccess() {
		if item.GetNodeId() == node || item.GetNodeName() == node && !item.GetNodeRetired() {
			if found != nil {
				return nil, errors.New("several nodes match; use the node id")
			}
			found = item
		}
	}
	if found == nil {
		return nil, errors.New("node has no saved SSH access")
	}
	return found, nil
}

func serverAccessLogin(access *adminv1.NodeServerAccess) string {
	if access.GetPanelKeyFingerprint() != "" {
		return "panel key"
	}
	if access.GetPasswordSaved() {
		if access.GetPasswordLogin() {
			return "saved password"
		}
		return "saved password; SSH login not verified"
	}
	return "no saved password or panel key"
}

func serverKeyID(fingerprint string) string {
	id := strings.TrimPrefix(fingerprint, "SHA256:")
	if len(id) > 12 {
		id = id[:12]
	}
	return clean(id, 12)
}

func validFingerprint(value string) bool {
	return strings.HasPrefix(value, "SHA256:") && len(value) >= 20 && len(value) <= 128 && !strings.ContainsAny(value, "\r\n\x00")
}
