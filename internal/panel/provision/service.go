package provision

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/nodeshare"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
	"github.com/mistgate/mistgate/internal/plugin"
	"golang.org/x/crypto/ssh"
)

const (
	defaultEnrollmentTTL = time.Hour
	sshPasswordMaxBytes  = 1024
	maxBinaryBytes       = 256 << 20
)

var provisionNodeName = regexp.MustCompile(`^[a-z0-9-]{2,24}$`)

// subHostDomainPattern is a lower-case DNS name of at least two labels (the subscription host service checks it fully).
var subHostDomainPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// NodeSpec is the node metadata reserved by one provisioning job.
type NodeSpec struct {
	ID, Name, Address, CountryCode, Location, Provider string
	// Sharing is who the node is handed out to; the zero value lets the panel decide when the node is made.
	Sharing store.NodeShareChoice
}

// NodeManager joins a durable installation job to the fleet CA and agent stream.
type NodeManager interface {
	CreateProvisionEnrollment(context.Context, NodeSpec, string, time.Time, time.Time) (token, caFingerprint string, err error)
	ProvisionNodeState(context.Context, string) (state string, connected bool, err error)
	// EnrollInSession exchanges the token for a node certificate of csrDER without the node dialling the panel: the first
	// subscription host enrols inside the SSH session, before it can reach the panel.
	EnrollInSession(ctx context.Context, token string, csrDER []byte) (nodeID string, certPEM, caPEM []byte, err error)
}

// SubHostAPI is the panel's subscription host (internal/panel/subhost) as the SSH install of the first host sees it
// (design/adr/0018-panel-behind-nat.md).
type SubHostAPI interface {
	// PrepareInstall checks that a first host may be installed for domain (and siteName, the node's own site on 443) on the
	// server sshHost, and returns the bridge path the role will have (a secret). Nothing is stored.
	PrepareInstall(ctx context.Context, sshHost, domain, siteName string, skipDNS bool) (path string, err error)
	// ActivateInstalled turns the role on for the installed node (off -> on); pin is its site's leaf, which the panel
	// verifies it by until the node reports one. Doing it again for the same install is no change.
	// actor is the admin who started the install (its audit rows name them). An empty pin is refused.
	ActivateInstalled(ctx context.Context, actor, nodeID, domain, siteName, path, pin string) error
	// DeactivateInstalled turns the role off again after an install that did not complete (on -> off, never once ready).
	DeactivateInstalled(ctx context.Context, actor, nodeID string) error
	// CheckInstallDNS checks, once the install read the server's global IPv6 addresses, that both names point at the server:
	// the A records at sshHost, the AAAA records at one of ipv6. PrepareInstall checked only the A records.
	CheckInstallDNS(ctx context.Context, sshHost, domain, siteName string, ipv6 []netip.Addr) error
}

// BinarySource returns a node binary from the currently trusted release, its size and the sha256 (hex) in the signed
// manifest. The reader is a local file on the VPS edition and a network stream on the edge, hence the context. The
// caller verifies the bytes it transfers against the digest.
type BinarySource interface {
	OpenNodeBinary(ctx context.Context, goos, goarch string) (io.ReadCloser, int64, string, error)
}

// Config contains the services needed for durable SSH provisioning.
type Config struct {
	StepUp    func(context.Context) error
	Nodes     NodeManager
	Binaries  BinarySource
	PanelAddr string
	AgentSNI  string
	// LinkURL (wss://host/<secret-prefix>/) makes the node enrol over the panel's public link instead of the mTLS
	// endpoint (--link-url, no --panel or --sni), and its host:port is what the node's reachability probe dials. Set by
	// the edge edition only; PanelAddr is then unused. With neither, installs say panel_address_not_configured.
	LinkURL string
	// LinkPrefix is the secret path prefix of the panel's agent link ("/<prefix>/"): the first subscription host enrols with
	// wss://<domain><LinkPrefix>. SubHost installs that host; nil (the edge edition) refuses such installs.
	LinkPrefix string
	SubHost    SubHostAPI
	// EnrollmentEndpoint, when set, supplies the live mTLS address or signed link for an ordinary node.
	// An unavailable endpoint is reported as panel_address_not_configured.
	EnrollmentEndpoint func() (panelAddr, linkURL string, err error)
	// Kick, when set, is called instead of waking the in-process worker loop whenever a job is queued: a host without
	// a loop (the edge alarm) wakes its own runner. It runs inside the request that queued the job, so it must not block.
	Kick       func()
	Log        *slog.Logger
	Now        func() time.Time
	SSH        *Client
	WaitOnline time.Duration
	RetryDelay time.Duration
}

// Service exposes the owner-only provisioning API and runs durable jobs.
type Service struct {
	st        *store.Store
	vault     *vault.Vault
	cfg       Config
	ssh       *Client
	work      chan struct{}
	accessMu  sync.Mutex
	cancelMu  sync.Mutex
	active    map[string]context.CancelFunc
	drainMu   sync.Mutex // one Drain pass at a time; held for a whole job
	recovered bool       // Drain has requeued the jobs a dead process left running (guarded by drainMu)
	// rotateFrom is when the replacement of the panel's key may go on after a start; only the goroutine of Run uses it
	rotateFrom time.Time
}

type credentials struct {
	Method           string `json:"method,omitempty"`
	Username         string `json:"username,omitempty"`
	Password         string `json:"password"`
	PrivateKey       []byte `json:"private_key,omitempty"`
	InstallPanelKey  bool   `json:"install_panel_key,omitempty"`
	EnrollmentToken  string `json:"enrollment_token,omitempty"`
	CAFingerprint    string `json:"ca_fingerprint,omitempty"`
	TokenExpiresUnix int64  `json:"token_expires_unix,omitempty"`
	// The install of the first subscription host: its domain, its site name and the bridge path of its role.
	SubHostDomain   string `json:"subscription_host_domain,omitempty"`
	SubHostSiteName string `json:"subscription_host_site_name,omitempty"`
	SubHostPath     string `json:"subscription_host_path,omitempty"`
	SubHostSkipDNS  bool   `json:"subscription_host_skip_dns,omitempty"` // the owner skipped the DNS check
}

// NewService builds the provisioning API and its background worker.
func NewService(st *store.Store, vlt *vault.Vault, cfg Config) (*Service, error) {
	if st == nil || vlt == nil || cfg.Nodes == nil || cfg.Binaries == nil || cfg.StepUp == nil {
		return nil, errors.New("provision: store, vault, node manager, binary source and step-up are required")
	}
	if cfg.AgentSNI == "" {
		return nil, errors.New("provision: agent SNI is required")
	}
	if cfg.PanelAddr != "" {
		host, port, err := net.SplitHostPort(cfg.PanelAddr)
		portNumber, portErr := strconv.Atoi(port)
		if err != nil || host == "" || portErr != nil || portNumber < 1 || portNumber > 65535 || strings.ContainsRune(host, '\x00') {
			return nil, errors.New("provision: agent panel address must be host:port")
		}
	}
	if cfg.LinkURL != "" {
		u, err := url.Parse(cfg.LinkURL)
		if err != nil || u.Scheme != "wss" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("provision: agent link address must be wss://host/<prefix>")
		}
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.SSH == nil {
		cfg.SSH = NewClient()
	}
	if cfg.WaitOnline <= 0 {
		cfg.WaitOnline = 2 * time.Minute
	}
	if cfg.RetryDelay <= 0 {
		cfg.RetryDelay = 2 * time.Second
	}
	return &Service{st: st, vault: vlt, cfg: cfg, ssh: cfg.SSH, work: make(chan struct{}, 1), active: make(map[string]context.CancelFunc)}, nil
}

func (c Config) enrollmentEndpoint() (panelAddr, linkURL string) {
	if c.EnrollmentEndpoint != nil {
		panelAddr, linkURL, _ = c.EnrollmentEndpoint()
		return panelAddr, linkURL
	}
	return c.PanelAddr, c.LinkURL
}

// panelAddress is the host:port a node must be able to reach: the link's when it enrols over the link, else the panel
// address of the mTLS endpoint. Empty: neither is configured.
func (c Config) panelAddress() string {
	panelAddr, link := c.enrollmentEndpoint()
	if link == "" {
		return panelAddr
	}
	u, err := url.Parse(link)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// subHostLink is the link URL the subscription host for domain enrols with: the panel's link prefix behind the domain.
func (c Config) subHostLink(domain string) string {
	if c.LinkPrefix == "" || domain == "" {
		return ""
	}
	return "wss://" + domain + c.LinkPrefix
}

// subHostDomain is the requested subscription host domain, lower case; "" = an ordinary node.
func subHostDomain(raw string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
}

// Handler mounts the owner-only ProvisioningService Connect handler.
func (s *Service) Handler(opts ...connect.HandlerOption) (string, http.Handler) {
	options := append([]connect.HandlerOption{connect.WithReadMaxBytes(64 << 10)}, opts...)
	return adminv1connect.NewProvisioningServiceHandler(s, options...)
}

// GetSSHFingerprint reads the remote SSH host key without sending authentication.
func (s *Service) GetSSHFingerprint(ctx context.Context, req *connect.Request[adminv1.GetSSHFingerprintRequest]) (*connect.Response[adminv1.GetSSHFingerprintResponse], error) {
	target, err := NewTarget(req.Msg.Host, req.Msg.Port)
	if err != nil {
		return nil, invalidArgument("invalid SSH target")
	}
	fingerprint, algorithm, err := s.ssh.Fingerprint(ctx, target)
	if err != nil {
		if errors.Is(err, ErrUnsafeTarget) || errors.Is(err, ErrNoAddress) {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("ssh_target_not_public"))
		}
		if errors.Is(err, ErrPlatformRefused) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("ssh_target_refused"))
		}
		if errors.Is(err, context.Canceled) {
			return nil, connect.NewError(connect.CodeCanceled, errors.New("ssh_fingerprint_canceled"))
		}
		if isTimeoutError(err) {
			return nil, connect.NewError(connect.CodeDeadlineExceeded, errors.New("ssh_fingerprint_timeout"))
		}
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("ssh_fingerprint_unavailable"))
	}
	known, found, err := s.knownServerNode(ctx, target.Host(), target.Port(), fingerprint)
	if err != nil {
		s.cfg.Log.Error("look up the node of a server", "code", "known_server_lookup_failed", "err", err)
		return nil, internalConnectError()
	}
	out := &adminv1.GetSSHFingerprintResponse{Host: target.Host(), Port: uint32(target.Port()), Fingerprint: fingerprint, Algorithm: algorithm}
	if found {
		out.KnownNodeId, out.KnownNodeName = known.NodeID, known.NodeName
	}
	return connect.NewResponse(out), nil
}

// errServerHasNode is the public code of a server that already runs a live node of this panel; its detail is the node's name
// ("server_has_node: name=ro", the form the web and the MCP layer read).
const errServerHasNode = "server_has_node"

// knownServerNode finds a node that is not retired and whose saved SSH access names this server: the same host and port, or
// the same pinned host key (one server answers to several DNS names, and keeps its key under all of them). A retired
// node's server may be installed again, so its access never matches.
func (s *Service) knownServerNode(ctx context.Context, host string, port uint16, fingerprint string) (store.NodeServerAccess, bool, error) {
	items, err := s.st.NodeServerAccesses(ctx)
	if err != nil {
		return store.NodeServerAccess{}, false, err
	}
	var byKey *store.NodeServerAccess
	for i, item := range items {
		if item.NodeRetired {
			continue
		}
		if strings.EqualFold(item.SSHHost, host) && item.SSHPort == port {
			return item, true, nil
		}
		if byKey == nil && fingerprint != "" && item.HostFingerprint == fingerprint {
			byKey = &items[i]
		}
	}
	if byKey != nil {
		return *byKey, true, nil
	}
	return store.NodeServerAccess{}, false, nil
}

// serverHasNodeError refuses an install onto a server the panel already runs a node on. It names the node and says nothing
// about deleting anything.
func serverHasNodeError(name string) error {
	return connect.NewError(connect.CodeFailedPrecondition, errors.New(errServerHasNode+": "+url.Values{"name": {name}}.Encode()))
}

// CheckSSH authenticates only after the submitted fingerprint exactly matches the host key.
func (s *Service) CheckSSH(ctx context.Context, req *connect.Request[adminv1.CheckSSHRequest]) (*connect.Response[adminv1.CheckSSHResponse], error) {
	defer func() { req.Msg.Password, req.Msg.PrivateKey, req.Msg.PrivateKeyPassphrase = "", "", "" }()
	if err := s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	// The first subscription host: the server need not reach the panel (it is what will make the panel reachable), nor need
	// the panel's address be set; its own domain is probed instead, for information.
	domain := subHostDomain(req.Msg.SubscriptionHostDomain)
	host := domain != ""
	probeAddr := s.cfg.panelAddress()
	if host {
		if s.cfg.SubHost == nil {
			return nil, connect.NewError(connect.CodeUnimplemented, errors.New("subscription_host_unavailable"))
		}
		if !subHostDomainPattern.MatchString(domain) || len(domain) > 253 {
			return nil, invalidArgument("invalid subscription host domain")
		}
		probeAddr = net.JoinHostPort(domain, "443")
	} else if probeAddr == "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("panel_address_not_configured"))
	}
	target, err := NewTarget(req.Msg.Host, req.Msg.Port)
	username := sshUsername(req.Msg.Username)
	password := req.Msg.GetPassword()
	method, privateKey, loginErr := parseSSHLogin(req.Msg.GetUsePanelKey(), password, req.Msg.GetPrivateKey(), req.Msg.GetPrivateKeyPassphrase())
	defer func() { password = "" }()
	defer clear(privateKey)
	if err != nil || !validFingerprint(req.Msg.Fingerprint) || !validSSHUsername(username) || loginErr != nil {
		if loginErr != nil && !errors.Is(loginErr, errInvalidSSHLogin) {
			return nil, privateKeyConnectError(loginErr)
		}
		return nil, invalidArgument("invalid SSH credentials or target")
	}
	var conn *Connection
	switch method {
	case "panel_key":
		conn, _, err = s.dialPanelKey(ctx, target, username, req.Msg.Fingerprint)
		if errors.Is(err, ErrAuthRejected) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("ssh_panel_key_not_accepted"))
		}
	case "private_key":
		var signer ssh.Signer
		var private any
		signer, private, err = signerFromPrivateKey(privateKey)
		if err == nil {
			conn, err = s.ssh.DialKey(ctx, target, username, signer, req.Msg.Fingerprint)
		}
		clearPrivateKey(private)
	default:
		conn, err = s.ssh.DialAs(ctx, target, username, password, req.Msg.Fingerprint)
	}
	if err != nil {
		return nil, sshConnectError(err)
	}
	defer conn.Close()
	remote, err := readPreflightFor(ctx, conn, probeAddr, host)
	if err != nil {
		return nil, preflightConnectError(err)
	}
	if _, code := supportedPreflightFor(remote.facts, host); code != "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New(code))
	}
	return connect.NewResponse(&adminv1.CheckSSHResponse{Preflight: remote.facts}), nil
}

// StartNodeProvision stores the selected SSH login sealed to this job and queues installation. The MCP apply sends
// plan_id instead and the login choice comes from that plan's approval (ownerLogin).
func (s *Service) StartNodeProvision(ctx context.Context, req *connect.Request[adminv1.StartNodeProvisionRequest]) (*connect.Response[adminv1.StartNodeProvisionResponse], error) {
	defer func() {
		req.Msg.Password, req.Msg.PrivateKey, req.Msg.PrivateKeyPassphrase = "", "", ""
	}()
	if err := s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	if !req.Msg.ConfirmInstall {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("confirm_install_required"))
	}
	domain := subHostDomain(req.Msg.SubscriptionHostDomain)
	if domain != "" {
		// The first subscription host enrols inside the SSH session: the panel need not be reachable from it.
		if s.cfg.SubHost == nil {
			return nil, connect.NewError(connect.CodeUnimplemented, errors.New("subscription_host_unavailable"))
		}
		if s.cfg.LinkPrefix == "" {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("panel_link_not_configured"))
		}
	} else if s.cfg.panelAddress() == "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("panel_address_not_configured"))
	}
	fromPlan := req.Msg.PlanId != ""
	usePanelKey := req.Msg.GetUsePanelKey()
	target, err := NewTarget(req.Msg.SshHost, req.Msg.SshPort)
	username := sshUsername(req.Msg.SshUsername)
	if err != nil || !validFingerprint(req.Msg.Fingerprint) || !validSSHUsername(username) ||
		fromPlan && (req.Msg.Password != "" || usePanelKey || req.Msg.PrivateKey != "" || req.Msg.PrivateKeyPassphrase != "" || len(req.Msg.PlanId) > 64) {
		return nil, invalidArgument("invalid SSH credentials or target")
	}
	method := ""
	var privateKey []byte
	installPanelKey := req.Msg.GetInstallPanelKey()
	if !fromPlan {
		method, privateKey, err = parseSSHLogin(usePanelKey, req.Msg.GetPassword(), req.Msg.GetPrivateKey(), req.Msg.GetPrivateKeyPassphrase())
		if err != nil {
			if !errors.Is(err, errInvalidSSHLogin) {
				return nil, privateKeyConnectError(err)
			}
			return nil, invalidArgument("invalid SSH credentials or target")
		}
		if method == "private_key" {
			installPanelKey = true // an owner's private key is never saved for future access.
		}
	} else if installPanelKey {
		return nil, invalidArgument("MCP node installs choose access through the approved login")
	}
	defer clear(privateKey)
	name := strings.ToLower(req.Msg.Name)
	country := strings.ToUpper(req.Msg.CountryCode)
	if code := NodeFieldProblem(name, req.Msg.Address, country, req.Msg.Location, req.Msg.Provider); code != "" {
		return nil, invalidArgument(code)
	}
	// Before the owner's approved login is taken from the plan: a refusal here leaves it for another server.
	if known, found, err := s.knownServerNode(ctx, target.Host(), target.Port(), req.Msg.Fingerprint); err != nil {
		s.cfg.Log.Error("look up the node of a server", "code", "known_server_lookup_failed", "err", err)
		return nil, internalConnectError()
	} else if found {
		return nil, serverHasNodeError(known.NodeName)
	}
	switch gate, err := s.st.RouterGate(ctx); {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		s.cfg.Log.Error("read the router gate", "code", "store_failed", "err", err)
		return nil, internalConnectError()
	case plugin.NameUnder(req.Msg.Address, gate.Domain): // as fleet.gateDomainRefusal
		return nil, connect.NewError(connect.CodeAlreadyExists, errors.New("router_gate_address_taken"))
	}
	sharing, err := nodeshare.Choice(req.Msg.Sharing)
	if err != nil {
		return nil, err
	}
	admin, ok := auth.AdminFrom(ctx)
	if !ok || admin.ID == "" {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("not signed in"))
	}
	password := req.Msg.Password
	if fromPlan {
		var panelKey bool
		if password, panelKey, err = s.ownerLogin(ctx, req.Msg.PlanId, req.Msg.Fingerprint); err != nil {
			return nil, err
		}
		if panelKey {
			method = "panel_key"
		} else {
			method = "password"
			installPanelKey = true
		}
	}
	defer func() { password = "" }()
	if method == "panel_key" || method == "private_key" || installPanelKey {
		if _, _, err := s.ensurePanelSSHKey(ctx); err != nil {
			s.cfg.Log.Error("load panel SSH key for install", "err", err)
			return nil, internalConnectError()
		}
	}
	if method == "password" && !validPassword(password) {
		return nil, invalidArgument("invalid SSH credentials or target")
	}
	var hostPath, siteName string
	if domain != "" {
		siteName = subHostDomain(req.Msg.SubscriptionHostSiteName)
		if hostPath, err = s.cfg.SubHost.PrepareInstall(ctx, target.Host(), domain, siteName, req.Msg.SkipDnsCheck); err != nil {
			var connectErr *connect.Error
			if errors.As(err, &connectErr) {
				return nil, connectErr
			}
			s.cfg.Log.Error("prepare the subscription host install", "code", "sub_host_prepare_failed", "err", err)
			return nil, internalConnectError()
		}
	}
	now := s.cfg.Now().UTC()
	job := store.NodeProvisionJob{
		ID: store.NewID("prv_"), NodeID: store.NewID("nod_"), Name: name, Address: req.Msg.Address,
		CountryCode: country, Location: req.Msg.Location, Provider: req.Msg.Provider,
		SSHHost: target.Host(), SSHPort: target.Port(), HostFingerprint: req.Msg.Fingerprint,
		CreatedBy: admin.ID, CreatedAt: now, UpdatedAt: now, Sharing: sharing,
	}
	secret, err := s.sealCredentials(job.ID, credentials{
		Method: method, Username: username, Password: password, PrivateKey: privateKey, InstallPanelKey: installPanelKey,
		SubHostDomain: domain, SubHostSiteName: siteName, SubHostPath: hostPath, SubHostSkipDNS: domain != "" && req.Msg.SkipDnsCheck,
	})
	if err != nil {
		return nil, internalConnectError()
	}
	job.Secret = secret
	if err := s.st.CreateNodeProvisionJob(ctx, job); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, connect.NewError(connect.CodeAlreadyExists, errors.New("name_taken"))
		}
		s.cfg.Log.Error("save node provisioning job", "err", err)
		return nil, internalConnectError()
	}
	audit := map[string]string{"job_id": job.ID, "node_id": job.NodeID, "name": job.Name, "auth": method}
	if sharing.Mode != "" {
		audit["sharing"] = sharing.Mode
		if len(sharing.GroupIDs) > 0 {
			audit["groups"] = strings.Join(sharing.GroupIDs, ",")
		}
	}
	s.audit(ctx, "node.ssh_provision_start", audit)
	s.signalWorker()
	return connect.NewResponse(&adminv1.StartNodeProvisionResponse{Job: toProvisionJob(job)}), nil
}

// ownerLogin takes, once, the SSH login the owner approved for node_install planID, and only with the host key they confirmed.
func (s *Service) ownerLogin(ctx context.Context, planID, fingerprint string) (string, bool, error) {
	p := auth.PrincipalFrom(ctx)
	if !p.Token || p.Channel != auth.ChannelMCP {
		return "", false, invalidArgument("plan_id is used only by the MCP server")
	}
	sealed, err := s.st.TakeMCPPlanOwnerSecret(ctx, planID, p.TokenID, auth.NodeInstallTool)
	if errors.Is(err, store.ErrNotFound) {
		return "", false, connect.NewError(connect.CodeFailedPrecondition, errors.New("owner_login_missing"))
	}
	if err != nil {
		s.cfg.Log.Error("read the owner's node install login", "err", err)
		return "", false, internalConnectError()
	}
	secret, err := auth.OpenNodeInstallSecret(s.vault, planID, sealed)
	if err != nil {
		return "", false, internalConnectError()
	}
	if secret.Fingerprint != fingerprint {
		secret.Password = ""
		return "", false, connect.NewError(connect.CodeFailedPrecondition, errors.New("host_key_not_confirmed_by_owner"))
	}
	if secret.PanelKey {
		if secret.Password != "" {
			return "", false, invalidArgument("invalid SSH credentials or target")
		}
		return "", true, nil
	}
	if !validPassword(secret.Password) {
		return "", false, invalidArgument("invalid SSH credentials or target")
	}
	return secret.Password, false, nil
}

// RetryNodeProvision requeues a failed or cancelled job with freshly supplied SSH login credentials. A cancelled job
// may have changed the host already; the worker's resume path (preflight identity check, enroll --resume-key) picks
// up from there. A job whose node was retired cannot come back.
func (s *Service) RetryNodeProvision(ctx context.Context, req *connect.Request[adminv1.RetryNodeProvisionRequest]) (*connect.Response[adminv1.RetryNodeProvisionResponse], error) {
	defer func() {
		req.Msg.Password, req.Msg.PrivateKey, req.Msg.PrivateKeyPassphrase = "", "", ""
	}()
	if err := s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	username := sshUsername(req.Msg.SshUsername)
	method, privateKey, loginErr := parseSSHLogin(req.Msg.GetUsePanelKey(), req.Msg.GetPassword(), req.Msg.GetPrivateKey(), req.Msg.GetPrivateKeyPassphrase())
	defer clear(privateKey)
	if !req.Msg.ConfirmInstall || !validSSHUsername(username) || loginErr != nil {
		if loginErr != nil && !errors.Is(loginErr, errInvalidSSHLogin) {
			return nil, privateKeyConnectError(loginErr)
		}
		return nil, invalidArgument("confirmation and exactly one valid SSH login are required")
	}
	installPanelKey := req.Msg.GetInstallPanelKey()
	if method == "private_key" {
		installPanelKey = true
	}
	if method == "panel_key" || method == "private_key" || installPanelKey {
		if _, _, err := s.ensurePanelSSHKey(ctx); err != nil {
			s.cfg.Log.Error("load panel SSH key for retry", "err", err)
			return nil, internalConnectError()
		}
	}
	job, err := s.st.NodeProvisionJob(ctx, req.Msg.JobId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("provision_job_not_found"))
	}
	if err != nil {
		s.cfg.Log.Error("read node provisioning job", "err", err)
		return nil, internalConnectError()
	}
	notRetryable := connect.NewError(connect.CodeFailedPrecondition, errors.New("provision_job_not_retryable"))
	if job.State != "failed" && job.State != "cancelled" {
		return nil, notRetryable
	}
	if state, _, err := s.cfg.Nodes.ProvisionNodeState(ctx, job.NodeID); err != nil && !errors.Is(err, store.ErrNotFound) {
		s.cfg.Log.Error("read node state before provisioning retry", "job_id", job.ID, "err", err)
		return nil, internalConnectError()
	} else if state == "retired" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("node_retired"))
	}
	// A failed subscription host install kept its role (residualSecret): the retry is one too.
	hostFields := s.hostFields(job.ID, job.Secret)
	secret, err := s.sealCredentials(job.ID, credentials{
		Method: method, Username: username, Password: req.Msg.Password, PrivateKey: privateKey,
		InstallPanelKey: installPanelKey, SubHostDomain: hostFields.SubHostDomain, SubHostSiteName: hostFields.SubHostSiteName,
		SubHostPath: hostFields.SubHostPath, SubHostSkipDNS: hostFields.SubHostSkipDNS,
	})
	if err != nil {
		return nil, internalConnectError()
	}
	now := s.cfg.Now().UTC()
	switch err := s.st.RetryNodeProvisionJob(ctx, job.ID, job.State, secret, now); {
	case errors.Is(err, store.ErrConflict):
		return nil, notRetryable // a concurrent retry or cancellation won
	case errors.Is(err, store.ErrNameTaken):
		return nil, connect.NewError(connect.CodeAlreadyExists, errors.New("name_taken"))
	case err != nil:
		s.cfg.Log.Error("retry node provisioning job", "job_id", job.ID, "err", err)
		return nil, internalConnectError()
	}
	job.State, job.Phase, job.ErrorCode, job.Secret, job.UpdatedAt = "queued", "queued", "", secret, now
	s.audit(ctx, "node.ssh_provision_retry", map[string]string{"job_id": job.ID, "node_id": job.NodeID})
	s.signalWorker()
	return connect.NewResponse(&adminv1.RetryNodeProvisionResponse{Job: toProvisionJob(job)}), nil
}

// CancelNodeProvision stops a queued install immediately or asks the active SSH
// worker to stop. An active cancellation is reported as uncertain because remote
// commands may already have changed the host.
func (s *Service) CancelNodeProvision(ctx context.Context, jobID string) (string, error) {
	if err := s.cfg.StepUp(ctx); err != nil {
		return "", err
	}
	jobID = strings.TrimSpace(jobID)
	if len(jobID) < 5 || len(jobID) > 64 {
		return "", invalidArgument("invalid provisioning job id")
	}
	job, err := s.st.NodeProvisionJob(ctx, jobID)
	if errors.Is(err, store.ErrNotFound) {
		return "", connect.NewError(connect.CodeNotFound, errors.New("provision_job_not_found"))
	}
	if err != nil {
		s.cfg.Log.Error("read node provisioning job before cancellation", "err", err)
		return "", internalConnectError()
	}
	// A queued subscription host install keeps its role when it is cancelled (residualSecret): its retry is a host install.
	state, changed, err := s.st.RequestCancelNodeProvisionJob(ctx, jobID, s.cfg.Now().UTC(), s.residualSecret(job))
	if errors.Is(err, store.ErrConflict) {
		return "", connect.NewError(connect.CodeFailedPrecondition, errors.New("provision_job_not_cancellable"))
	}
	if err != nil {
		s.cfg.Log.Error("request node provisioning cancellation", "job_id", jobID, "err", err)
		return "", internalConnectError()
	}
	if state == "cancel_requested" {
		s.cancelWorker(jobID)
	}
	if changed {
		s.audit(ctx, "node.ssh_provision_cancel", map[string]string{
			"job_id": jobID, "node_id": job.NodeID, "state": state,
		})
	}
	return state, nil
}

func (s *Service) cancelWorker(jobID string) {
	s.cancelMu.Lock()
	cancel := s.active[jobID]
	s.cancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// GetNodeProvision returns public job status; its encrypted secret is omitted.
func (s *Service) GetNodeProvision(ctx context.Context, req *connect.Request[adminv1.GetNodeProvisionRequest]) (*connect.Response[adminv1.GetNodeProvisionResponse], error) {
	job, err := s.st.NodeProvisionJob(ctx, req.Msg.JobId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("provision_job_not_found"))
	}
	if err != nil {
		s.cfg.Log.Error("read node provisioning job", "err", err)
		return nil, internalConnectError()
	}
	return connect.NewResponse(&adminv1.GetNodeProvisionResponse{Job: toProvisionJob(job)}), nil
}

// ListNodeProvisions returns the most recently updated provisioning jobs.
func (s *Service) ListNodeProvisions(ctx context.Context, _ *connect.Request[adminv1.ListNodeProvisionsRequest]) (*connect.Response[adminv1.ListNodeProvisionsResponse], error) {
	jobs, err := s.st.NodeProvisionJobs(ctx, 100)
	if err != nil {
		s.cfg.Log.Error("list node provisioning jobs", "err", err)
		return nil, internalConnectError()
	}
	out := &adminv1.ListNodeProvisionsResponse{Jobs: make([]*adminv1.NodeProvisionJob, 0, len(jobs))}
	for _, job := range jobs {
		out.Jobs = append(out.Jobs, toProvisionJob(job))
	}
	return connect.NewResponse(out), nil
}

// ListNodeProvisionEvents returns only stable event codes, never remote output.
func (s *Service) ListNodeProvisionEvents(ctx context.Context, req *connect.Request[adminv1.ListNodeProvisionEventsRequest]) (*connect.Response[adminv1.ListNodeProvisionEventsResponse], error) {
	if _, err := s.st.NodeProvisionJob(ctx, req.Msg.JobId); errors.Is(err, store.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("provision_job_not_found"))
	} else if err != nil {
		s.cfg.Log.Error("read node provisioning job for events", "err", err)
		return nil, internalConnectError()
	}
	if req.Msg.AfterId > uint64(^uint64(0)>>1) {
		return nil, invalidArgument("event cursor is out of range")
	}
	limit := int(req.Msg.Limit)
	if limit == 0 {
		limit = 100
	}
	events, next, err := s.st.NodeProvisionEvents(ctx, req.Msg.JobId, int64(req.Msg.AfterId), limit)
	if err != nil {
		s.cfg.Log.Error("list node provisioning events", "err", err)
		return nil, internalConnectError()
	}
	out := &adminv1.ListNodeProvisionEventsResponse{Events: make([]*adminv1.NodeProvisionEvent, 0, len(events)), NextAfterId: uint64(next)}
	for _, event := range events {
		out.Events = append(out.Events, &adminv1.NodeProvisionEvent{Id: uint64(event.ID), Phase: event.Phase, Code: event.Code, CreatedUnix: event.CreatedAt.Unix()})
	}
	return connect.NewResponse(out), nil
}

func (s *Service) sealCredentials(jobID string, secret credentials) ([]byte, error) {
	plain, err := json.Marshal(secret)
	if err != nil {
		return nil, err
	}
	ciphertext := s.vault.Seal(plain, store.NodeProvisionCredentialsAAD(jobID))
	clearBytes(plain)
	return ciphertext, nil
}

func (s *Service) openCredentials(jobID string, ciphertext []byte) (credentials, error) {
	plain, err := s.vault.Open(ciphertext, store.NodeProvisionCredentialsAAD(jobID))
	if err != nil {
		return credentials{}, err
	}
	defer clearBytes(plain)
	var secret credentials
	if err := json.Unmarshal(plain, &secret); err != nil {
		clear(secret.PrivateKey)
		return credentials{}, err
	}
	if secret.Username == "" { // Credentials sealed by the previous root-only wizard.
		secret.Username = "root"
	}
	if secret.Method == "" {
		secret.Method = "password" // jobs written before the login method field used a password.
	}
	if !validSSHUsername(secret.Username) ||
		secret.Method == "password" && (!validPassword(secret.Password) || len(secret.PrivateKey) != 0) ||
		secret.Method == "panel_key" && (secret.Password != "" || len(secret.PrivateKey) != 0) ||
		secret.Method == "private_key" && (secret.Password != "" || len(secret.PrivateKey) == 0 || !secret.InstallPanelKey) ||
		secret.Method != "password" && secret.Method != "panel_key" && secret.Method != "private_key" {
		clear(secret.PrivateKey)
		return credentials{}, errors.New("provision: encrypted SSH password is invalid")
	}
	if secret.Method == "private_key" {
		_, private, err := signerFromPrivateKey(secret.PrivateKey)
		clearPrivateKey(private)
		if err != nil {
			clear(secret.PrivateKey)
			return credentials{}, errors.New("provision: encrypted SSH key is invalid")
		}
	}
	return secret, nil
}

// hostFields reads only the subscription host fields of a job secret, also of the residual a failed host install keeps
// (residualSecret), which holds no login.
func (s *Service) hostFields(jobID string, ciphertext []byte) credentials {
	if len(ciphertext) == 0 {
		return credentials{}
	}
	plain, err := s.vault.Open(ciphertext, store.NodeProvisionCredentialsAAD(jobID))
	if err != nil {
		return credentials{}
	}
	defer clearBytes(plain)
	var fields credentials
	if json.Unmarshal(plain, &fields) != nil {
		return credentials{}
	}
	out := credentials{SubHostDomain: fields.SubHostDomain, SubHostSiteName: fields.SubHostSiteName, SubHostPath: fields.SubHostPath,
		SubHostSkipDNS: fields.SubHostSkipDNS}
	fields.Password, fields.EnrollmentToken = "", ""
	clear(fields.PrivateKey)
	return out
}

func sshUsername(value string) string {
	if value == "" {
		return "root"
	}
	return value
}

// ListNodeServerAccess returns connection metadata only; encrypted credentials stay inside the panel.
func (s *Service) ListNodeServerAccess(ctx context.Context, _ *connect.Request[adminv1.ListNodeServerAccessRequest]) (*connect.Response[adminv1.ListNodeServerAccessResponse], error) {
	items, err := s.st.NodeServerAccesses(ctx)
	if err != nil {
		s.cfg.Log.Error("list node server access", "err", err)
		return nil, internalConnectError()
	}
	out := &adminv1.ListNodeServerAccessResponse{Access: make([]*adminv1.NodeServerAccess, 0, len(items))}
	keys, err := s.knownPanelKeys(ctx)
	if err != nil {
		s.cfg.Log.Error("read the panel SSH keys for the server access list", "code", "store_failed", "err", err)
		return nil, internalConnectError()
	}
	known := keyFingerprints(keys)
	hide := auth.HidesNodeAddresses(ctx) // the SSH host is the node's address (or a name that resolves to it)
	for _, item := range items {
		v := nodeServerAccessView(item)
		v.PanelKeyLost = item.PanelKeyFingerprint != "" && !slices.Contains(known, item.PanelKeyFingerprint)
		if hide {
			v.Host, v.AddressHidden = "", true
		}
		out.Access = append(out.Access, v)
	}
	return connect.NewResponse(out), nil
}

// RotateNodeServerPassword changes the OS login password over the pinned SSH connection and verifies it
// with a fresh authentication before the panel promotes the encrypted credential. With generate the panel makes the
// password itself (the MCP rotation): it is never returned, the owner can reveal it after step-up.
func (s *Service) RotateNodeServerPassword(ctx context.Context, req *connect.Request[adminv1.RotateNodeServerPasswordRequest]) (*connect.Response[adminv1.RotateNodeServerPasswordResponse], error) {
	defer func() { req.Msg.NewPassword = "" }()
	if err := s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	newPassword := req.Msg.NewPassword
	if req.Msg.Generate && newPassword == "" {
		newPassword = rand.Text()
	}
	defer func() { newPassword = "" }()
	if !req.Msg.Confirm || req.Msg.Generate && req.Msg.NewPassword != "" || len(newPassword) < 12 || !validPassword(newPassword) ||
		len(req.Msg.NodeId) > 64 || req.Msg.NodeId == "" {
		return nil, invalidArgument("confirmation and a strong SSH password are required")
	}
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	access, err := s.st.NodeServerAccess(ctx, req.Msg.NodeId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("node_server_access_not_found"))
	}
	if err != nil {
		s.cfg.Log.Error("read node server access", "err", err)
		return nil, internalConnectError()
	}
	if access.NodeRetired {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("node_retired"))
	}
	current, err := s.openAccessPassword(access.NodeID, access.Password)
	if err != nil {
		return nil, internalConnectError()
	}
	defer func() { current = "" }()
	if access.PendingPassword != nil && access.PanelKeyFingerprint == "" {
		// A rotation never builds on an undecided one: both candidates unverified is a refusal here.
		resolved, unverified, err := s.resolvePendingAccessPassword(ctx, access, current)
		if err != nil {
			return nil, err
		}
		if unverified != "" {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("ssh_rotation_recovery_required"))
		}
		current = resolved
		access.Password = s.sealAccessPassword(access.NodeID, resolved)
		access.PasswordLogin = true
	}
	if current != "" && newPassword == current {
		return nil, invalidArgument("new password must differ from the current password")
	}
	conn, viaKey, err := s.dialAccess(ctx, access)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("ssh_authentication_failed"))
	}
	defer conn.Close()
	target, err := NewTarget(access.SSHHost, uint32(access.SSHPort))
	if err != nil {
		return nil, internalConnectError()
	}
	pendingPlain := []byte(newPassword)
	pendingCiphertext := s.vault.Seal(pendingPlain, store.PendingNodeServerPasswordAAD(access.NodeID))
	clearBytes(pendingPlain)
	if err := s.st.SetPendingNodeServerPassword(ctx, access.NodeID, pendingCiphertext, req.Msg.Generate, s.cfg.Now().UTC()); err != nil {
		return nil, internalConnectError()
	}
	if err := runSSH(ctx, conn, "chpasswd", strings.NewReader(access.SSHUser+":"+newPassword+"\n"), 20*time.Second); err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("ssh_password_change_unverified"))
	}
	verified, err := s.ssh.DialAs(ctx, target, access.SSHUser, newPassword, access.HostFingerprint)
	passwordLogin := err == nil
	if err == nil {
		_ = verified.Close()
	} else if viaKey && (errors.Is(err, ErrNoPasswordAuth) || errors.Is(err, ErrAuthRejected)) {
		passwordLogin = false
	} else {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("ssh_password_change_unverified"))
	}
	promoted := s.sealAccessPassword(access.NodeID, newPassword)
	if err := s.st.CommitPendingNodeServerPassword(ctx, access.NodeID, promoted, !req.Msg.Generate, passwordLogin, s.cfg.Now().UTC()); err != nil {
		return nil, internalConnectError()
	}
	s.audit(ctx, "node.ssh_password_rotate", map[string]string{
		"node_id": access.NodeID, "generated": strconv.FormatBool(req.Msg.Generate),
		"first": strconv.FormatBool(len(access.Password) == 0), "login_checked": strconv.FormatBool(true),
	})
	return connect.NewResponse(&adminv1.RotateNodeServerPasswordResponse{Rotated: true}), nil
}

// ForgetNodeServerAccess deletes the saved access of a retired node, sealed password included. Retiring keeps it on
// purpose (the password may be one only the panel knows), so forgetting is the owner's own step-up protected decision.
func (s *Service) ForgetNodeServerAccess(ctx context.Context, req *connect.Request[adminv1.ForgetNodeServerAccessRequest]) (*connect.Response[adminv1.ForgetNodeServerAccessResponse], error) {
	if err := s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	nodeID := req.Msg.GetNodeId()
	if nodeID == "" || len(nodeID) > 64 {
		return nil, invalidArgument("invalid node id")
	}
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	switch err := s.st.ForgetNodeServerAccess(ctx, nodeID); {
	case errors.Is(err, store.ErrNotFound):
		return nil, connect.NewError(connect.CodeNotFound, errors.New("node_server_access_not_found"))
	case errors.Is(err, store.ErrConflict):
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("node_not_retired"))
	case err != nil:
		s.cfg.Log.Error("forget node server access", "err", err)
		return nil, internalConnectError()
	}
	s.audit(ctx, "node.ssh_access_forget", map[string]string{"node_id": nodeID})
	return connect.NewResponse(&adminv1.ForgetNodeServerAccessResponse{}), nil
}

func nodeServerAccessView(item store.NodeServerAccess) *adminv1.NodeServerAccess {
	return &adminv1.NodeServerAccess{NodeId: item.NodeID, NodeName: item.NodeName, Host: item.SSHHost,
		Port: uint32(item.SSHPort), Username: item.SSHUser, Fingerprint: item.HostFingerprint,
		ConfiguredUnix: item.ConfiguredAt.Unix(), RotationPending: item.PendingPassword != nil,
		PasswordGenerated: item.PasswordGenerated, NodeRetired: item.NodeRetired, PasswordSaved: len(item.Password) > 0,
		PasswordLogin: item.PasswordLogin, PanelKeyFingerprint: item.PanelKeyFingerprint}
}

func (s *Service) openAccessPassword(nodeID string, ciphertext []byte) (string, error) {
	if len(ciphertext) == 0 {
		return "", nil
	}
	plain, err := s.vault.Open(ciphertext, store.NodeServerAccessPasswordAAD(nodeID))
	if err != nil {
		return "", err
	}
	defer clearBytes(plain)
	if !validPassword(string(plain)) {
		return "", errors.New("provision: encrypted SSH password is invalid")
	}
	return string(plain), nil
}

func (s *Service) sealAccessPassword(nodeID, password string) []byte {
	plain := []byte(password)
	ciphertext := s.vault.Seal(plain, store.NodeServerAccessPasswordAAD(nodeID))
	clearBytes(plain)
	return ciphertext
}

func (s *Service) openPendingPassword(nodeID string, ciphertext []byte) (string, error) {
	plain, err := s.vault.Open(ciphertext, store.PendingNodeServerPasswordAAD(nodeID))
	if err != nil {
		return "", err
	}
	defer clearBytes(plain)
	if len(plain) < 12 || !validPassword(string(plain)) {
		return "", errors.New("provision: encrypted pending SSH password is invalid")
	}
	return string(plain), nil
}

// audit writes one provisioning event as the caller and returns storage errors so sensitive responses can fail closed.
func (s *Service) audit(ctx context.Context, action string, params map[string]string) error {
	admin, ok := auth.AdminFrom(ctx)
	if !ok {
		return nil
	}
	return s.auditAs(ctx, admin.ID, action, params)
}

// auditAs writes the event for actor: the background worker has no caller, so it names who started the job.
func (s *Service) auditAs(ctx context.Context, actor, action string, params map[string]string) error {
	b, _ := json.Marshal(params)
	if err := s.st.Audit(ctx, s.cfg.Now(), store.AuditEntry{Actor: actor, Action: action, Params: string(b), Result: "ok"}); err != nil {
		s.cfg.Log.Warn("audit node provisioning", "action", action, "err", err)
		return err
	}
	return nil
}

func (s *Service) signalWorker() {
	if s.cfg.Kick != nil {
		s.cfg.Kick()
		return
	}
	select {
	case s.work <- struct{}{}:
	default:
	}
}

func toProvisionJob(job store.NodeProvisionJob) *adminv1.NodeProvisionJob {
	return &adminv1.NodeProvisionJob{
		Id: job.ID, NodeId: job.NodeID, Name: job.Name, SshHost: job.SSHHost, SshPort: uint32(job.SSHPort),
		State: job.State, Phase: job.Phase, ErrorCode: job.ErrorCode,
		CreatedUnix: job.CreatedAt.Unix(), UpdatedUnix: job.UpdatedAt.Unix(),
	}
}

func validPassword(password string) bool {
	return password != "" && len(password) <= sshPasswordMaxBytes && utf8.ValidString(password) && !strings.ContainsAny(password, "\x00\r\n")
}

// The refusals of one node field, each its own code so the wizard can show it next to that field.
const (
	errNodeName     = "invalid_node_name"
	errNodeAddress  = "invalid_node_address"
	errNodeCountry  = "invalid_country_code"
	errNodeLocation = "invalid_node_location"
	errNodeProvider = "invalid_node_provider"
)

// NodeFieldProblem checks the metadata of a new node by the rules StartNodeProvision applies (the name already lower case,
// the country upper case) and returns the code of the first field that breaks one, or "" when all hold: the name is 2-24 of
// a-z, 0-9 and "-"; the address is a public-style host name (at least two labels) or an IP address, without scheme, port or
// path; the country is empty or two letters; the location and the provider are plain text of at most 100 characters.
func NodeFieldProblem(name, address, countryCode, location, provider string) string {
	switch {
	case !provisionNodeName.MatchString(name):
		return errNodeName
	case !validNodeAddress(address):
		return errNodeAddress
	case !validCountryCode(countryCode):
		return errNodeCountry
	case !validPlainText(location, 100):
		return errNodeLocation
	case !validPlainText(provider, 100):
		return errNodeProvider
	}
	return ""
}

func validCountryCode(value string) bool {
	if value == "" {
		return true
	}
	if len(value) != 2 {
		return false
	}
	return value[0] >= 'A' && value[0] <= 'Z' && value[1] >= 'A' && value[1] <= 'Z'
}

func validPlainText(value string, max int) bool {
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) > max {
		return false
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func validNodeAddress(value string) bool {
	if len(value) > 253 || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\x00/\\@?#[]") {
		return false
	}
	if net.ParseIP(value) != nil {
		return true
	}
	target, err := NewTarget(value, 22)
	return err == nil && target.Host() == strings.ToLower(strings.TrimSuffix(value, "."))
}

func invalidArgument(message string) error {
	return connect.NewError(connect.CodeInvalidArgument, errors.New(message))
}

func internalConnectError() error {
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

func sshConnectError(err error) error {
	code := publicSSHCode(err)
	status := connect.CodeUnavailable
	switch code {
	case "ssh_target_not_public":
		status = connect.CodeInvalidArgument
	case "ssh_target_refused", "ssh_host_key_changed", "ssh_password_auth_unavailable":
		status = connect.CodeFailedPrecondition
	case "ssh_connection_canceled":
		status = connect.CodeCanceled
	case "ssh_connection_timeout":
		status = connect.CodeDeadlineExceeded
	case "ssh_authentication_failed":
		status = connect.CodeUnauthenticated
	}
	return connect.NewError(status, errors.New(code))
}

func preflightConnectError(err error) error {
	var code preflightFailure
	if errors.As(err, &code) {
		return connect.NewError(connect.CodeFailedPrecondition, errors.New(string(code)))
	}
	if errors.Is(err, context.Canceled) {
		return connect.NewError(connect.CodeCanceled, errors.New("ssh_preflight_canceled"))
	}
	if isTimeoutError(err) {
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("ssh_preflight_timeout"))
	}
	return connect.NewError(connect.CodeFailedPrecondition, errors.New("ssh_preflight_failed"))
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var networkErr net.Error
	return errors.As(err, &networkErr) && networkErr.Timeout()
}

func clearBytes(data []byte) {
	for i := range data {
		data[i] = 0
	}
}

func versionAtLeast(version string, major, minor int) bool {
	parts := strings.SplitN(version, ".", 3)
	if len(parts) == 0 {
		return false
	}
	gotMajor, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	gotMinor := 0
	if len(parts) > 1 {
		gotMinor, err = strconv.Atoi(parts[1])
		if err != nil {
			return false
		}
	}
	return gotMajor > major || gotMajor == major && gotMinor >= minor
}

func invalidPreflightFacts() error {
	return errors.New("provision: malformed remote preflight response")
}
