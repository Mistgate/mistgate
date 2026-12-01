//go:build !js

package subhost

import (
	"context"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	subhostv1 "github.com/mistgate/mistgate/gen/mistgate/subhost/v1"
	nodesubhost "github.com/mistgate/mistgate/internal/node/subhost"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
	"google.golang.org/protobuf/proto"
)

// RecoveryPreparer checks the saved SSH login without writes. The returned apply operation uses that
// connection to recheck and update the enrolled agent; close releases it whether apply ran or not.
type RecoveryPreparer func(ctx context.Context, nodeID, changeID string, role *agentv1.SubHostRole, access *agentv1.SubHostAccess, action string) (apply func(context.Context) error, close func(), err error)

// SetRecoveryPreparer attaches the admin surface's provisioner before serving requests.
func (s *Service) SetRecoveryPreparer(prepare RecoveryPreparer) { s.cfg.PrepareRecovery = prepare }

func recoveryFailure(reason string) error {
	return coded(connect.CodeFailedPrecondition, "sub_host_recovery_failed", "reason", reason)
}

func requireRecoveryOwner(ctx context.Context, st state, expected string) error {
	if auth.PrincipalFrom(ctx).Token {
		return coded(connect.CodePermissionDenied, "sub_host_recovery_failed", "reason", "owner_required")
	}
	if expected == "" {
		return recoveryFailure("change_id_required")
	}
	return checkChange(st, expected)
}

func (s *Service) readChange(ctx context.Context) (state, error) {
	st, err := loadState(ctx, s.cfg.Store)
	if err != nil {
		return st, s.internal("read state", err)
	}
	return st, nil
}

func (s *Service) fleetControlCapacity(ctx context.Context) (int, error) {
	nodes, err := s.cfg.Store.Nodes(ctx, false)
	if err != nil {
		return 0, err
	}
	active := 0
	for _, node := range nodes {
		if node.State != "retired" {
			active++
		}
	}
	return nodesubhost.ControlCapacity(active), nil
}

func (s *Service) controlIdentities(ctx context.Context) ([]*agentv1.SubHostAgentIdentity, error) {
	certs, err := s.cfg.Store.ActiveNodeCerts(ctx, s.cfg.Now())
	if err != nil {
		return nil, err
	}
	agents := make([]*agentv1.SubHostAgentIdentity, len(certs))
	for i, cert := range certs {
		agents[i] = &agentv1.SubHostAgentIdentity{NodeId: cert.NodeID, Serial: cert.Serial, ValidUntilUnix: cert.NotAfter.Unix()}
	}
	return agents, nil
}

func hostRole(domain, site, path string, capacity int, agents []*agentv1.SubHostAgentIdentity) *agentv1.SubHostRole {
	return &agentv1.SubHostRole{Names: []string{domain}, Path: path, SiteName: site, ControlCapacity: uint32(capacity), ControlAgents: agents}
}

// recoveryAccess is controlAccess with a required, independently verifiable successor route.
// Call with mu held. With an explicit site name the bridge dials with public verification
// even before the agent can report its certificate; no pin is invented or carried over.
func (s *Service) recoveryAccess(ctx context.Context, st state) (*agentv1.SubHostAccess, error) {
	host, sni, _, _, verified := s.cfg.Fleet.SubHostTarget(ctx, st.Next, st.NextSiteName, "")
	access := s.controlAccess(ctx, st)
	if host == "" || sni == "" || (!verified && st.NextSiteName == "") || access.GetMoveReceipt() == "" ||
		!slices.ContainsFunc(access.GetHosts(), func(h *agentv1.BridgeDial) bool {
			return h.EntryNodeId == st.Next && h.Host == host && h.Sni == sni && h.Path == nodesubhost.AgentPath(st.NextPath)
		}) {
		return nil, recoveryFailure("route_incomplete")
	}
	return access, nil
}

// hostRecoverySettings constructs precisely the successor settings applyRouting/controlAccess publish.
// Call with mu held; unlike routine refresh, do not use a stale or incomplete allowlist for SSH.
func (s *Service) hostRecoverySettings(ctx context.Context, st state) (*agentv1.SubHostRole, *agentv1.SubHostAccess, error) {
	access, err := s.recoveryAccess(ctx, st)
	if err != nil {
		return nil, nil, err
	}
	capacity, err := s.fleetControlCapacity(ctx)
	if err != nil {
		return nil, nil, recoveryFailure("route_incomplete")
	}
	ids, err := s.controlIdentities(ctx)
	if err != nil || !slices.ContainsFunc(ids, func(id *agentv1.SubHostAgentIdentity) bool { return id.NodeId == st.Next }) {
		return nil, nil, recoveryFailure("node_certificate_invalid")
	}
	return hostRole(st.Domain, st.NextSiteName, st.NextPath, capacity, ids), access, nil
}

// Only protocol reason codes can cross the RPC or audit boundary. In particular, never forward
// a transport error or any remote output, even if a future preparer stops sanitizing it.
func recoveryReason(err error) string {
	if err == nil {
		return "ok"
	}
	switch v := err.Error(); v {
	case "ssh_access_missing", "ssh_access_unavailable", "ssh_target_not_public", "ssh_target_refused", "ssh_host_key_changed",
		"ssh_authentication_failed", "ssh_password_auth_unavailable", "ssh_connection_canceled", "ssh_connection_timeout", "ssh_connection_failed",
		"ssh_preflight_failed", "ssh_preflight_canceled", "ssh_preflight_timeout", "node_identity_mismatch", "node_certificate_invalid",
		"node_agent_version_unsupported", "node_tcp_443_in_use", "node_recovery_conflict", "node_recovery_restart_failed",
		"node_recovery_failed", "node_recovery_invalid":
		return v
	default:
		return "node_recovery_failed"
	}
}

func (s *Service) recoverySSH(ctx context.Context, nodeID, changeID, action string, role *agentv1.SubHostRole, access *agentv1.SubHostAccess, beforeApply func() error) error {
	if s.cfg.PrepareRecovery == nil {
		return recoveryFailure("unavailable")
	}
	params := map[string]string{"node_id": nodeID, "change_id": changeID, "operation": action}
	s.audit(ctx, "sub_host_recovery_start", params)
	result := "not_applied"
	defer func() {
		params["result"] = result
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		s.audit(auditCtx, "sub_host_recovery_result", params)
	}()
	apply, closeSSH, err := s.cfg.PrepareRecovery(ctx, nodeID, changeID, role, access, action)
	if err != nil {
		result = recoveryReason(err)
		return recoveryFailure(result)
	}
	defer closeSSH()
	if err := beforeApply(); err != nil {
		return err
	}
	if err := apply(ctx); err != nil {
		result = recoveryReason(err)
		return recoveryFailure(result)
	}
	result = "ok"
	return nil
}

// startRecovery runs under op. It may resume only the same target, site and independent bridge path.
func (s *Service) startRecovery(ctx context.Context, nodeID, siteName, expected string) error {
	from, err := s.readChange(ctx)
	if err != nil {
		return err
	}
	if err := requireRecoveryOwner(ctx, from, expected); err != nil {
		return err
	}
	if from.recoveryCleanupPending() {
		return recoveryFailure("cleanup_pending")
	}
	if from.State == stateOn && from.ReadyAt == "" {
		return recoveryFailure("host_never_ready")
	}
	if nodeID == from.Node {
		return coded(connect.CodeInvalidArgument, "sub_host_same_node")
	}
	next := from
	switch {
	case from.State == stateOn:
		next.State, next.Next, next.NextSiteName, next.NextPath = stateMoving, nodeID, siteName, newPath()
		next.ChangeID = newChangeID()
		next.RecoveryID = next.ChangeID
	case from.recovery() && from.Next == nodeID && from.NextSiteName == siteName:
	default:
		return wrongState()
	}
	check := func() error {
		if s.bridgeUp(from.Node) {
			return recoveryFailure("old_bridge_up")
		}
		_, err := s.fitNode(ctx, nodeID, from.Domain, siteName, true)
		return err
	}
	if err := check(); err != nil {
		return err
	}
	s.mu.Lock()
	role, access, err := s.hostRecoverySettings(ctx, next)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.recoverySSH(ctx, nodeID, next.ChangeID, "host", role, access, func() error {
		return s.transition(ctx, func(st *state) error {
			if *st != from {
				return checkChangeOrRouting(from, *st)
			}
			if err := check(); err != nil {
				return err
			}
			r, a, err := s.hostRecoverySettings(ctx, next)
			if err != nil {
				return err
			}
			if !proto.Equal(r, role) || !proto.Equal(a, access) {
				return recoveryFailure("route_incomplete")
			}
			// The persisted change and its successor's path precede both fleet settings and any SSH write.
			*st = next
			return nil
		})
	})
}

func checkChangeOrRouting(expected, current state) error {
	if err := checkChange(current, expected.changeID()); err != nil {
		return err
	}
	return recoveryFailure("node_recovery_conflict")
}

// checkRecoveryDNS is read-only and must be called without holding the routing mutex.
func (s *Service) checkRecoveryDNS(ctx context.Context, st state) error {
	n, err := s.cfg.Store.Node(ctx, st.Next)
	if err != nil {
		return s.internal("read successor", err)
	}
	c, err := s.dnsOf(ctx, n, st.Domain, st.NextSiteName)
	if err != nil {
		return s.internal("check successor DNS", err)
	}
	if !c.matches {
		return dnsMismatch(c)
	}
	return nil
}

func successorOf(st state) state {
	st.Node, st.SiteName, st.Path, st.BootstrapPin = st.Next, st.NextSiteName, st.NextPath, ""
	return st
}

func (s *Service) previousHostLost(st state) bool {
	return st.recovery() && !s.bridgeUp(st.Node) && !s.cfg.Fleet.HasSession(st.Node)
}

func (r rpc) RecoverSubscriptionHostNode(ctx context.Context, req *connect.Request[subhostv1.RecoverSubscriptionHostNodeRequest]) (*connect.Response[subhostv1.RecoverSubscriptionHostNodeResponse], error) {
	s := r.s
	if err := s.stepUp(ctx); err != nil {
		return nil, err
	}
	s.op.Lock()
	defer s.op.Unlock()
	st, err := s.readChange(ctx)
	if err != nil {
		return nil, err
	}
	if err := requireRecoveryOwner(ctx, st, req.Msg.ExpectedChangeId); err != nil {
		return nil, err
	}
	if !st.recovery() {
		return nil, wrongState()
	}
	if st.recoveryCleanupPending() {
		return nil, recoveryFailure("cleanup_pending")
	}
	id := req.Msg.NodeId
	if id == "" || id == st.Node || id == st.Next {
		return nil, recoveryFailure("node_not_pending")
	}
	n, err := s.cfg.Store.Node(ctx, id)
	if err == store.ErrNotFound {
		return nil, recoveryFailure("node_not_pending")
	}
	if err != nil {
		return nil, s.internal("read pending node", err)
	}
	if n.State == "pending" || n.State == "retired" {
		return nil, recoveryFailure("node_not_pending")
	}
	// The SSH preflight checks the installed executable, not capabilities cached before disconnection.
	pending := func(access *agentv1.SubHostAccess) error {
		if s.cfg.Fleet.HasSubHostMoveReceipt(id, access.GetMoveReceipt()) {
			return recoveryFailure("node_not_pending")
		}
		return nil
	}
	if err := s.checkRecoveryDNS(ctx, st); err != nil {
		return nil, err
	}
	if missing := s.notReadyHost(ctx, successorOf(st)); len(missing) > 0 {
		return nil, nextNotReady(missing)
	}
	s.mu.Lock()
	access, err := s.recoveryAccess(ctx, st)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := pending(access); err != nil {
		return nil, err
	}
	err = s.recoverySSH(ctx, id, st.ChangeID, "agent", nil, access, func() error {
		if err := s.checkRecoveryDNS(ctx, st); err != nil {
			return err
		}
		if missing := s.notReadyHost(ctx, successorOf(st)); len(missing) > 0 {
			return nextNotReady(missing)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		current, err := s.readChange(ctx)
		if err != nil {
			return err
		}
		if current != st {
			return checkChangeOrRouting(st, current)
		}
		a, err := s.recoveryAccess(ctx, current)
		if err != nil {
			return err
		}
		if !proto.Equal(a, access) {
			return recoveryFailure("route_incomplete")
		}
		return pending(a)
	})
	if err != nil {
		return nil, err
	}
	h, err := s.view(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&subhostv1.RecoverSubscriptionHostNodeResponse{Host: h}), nil
}

func nextNotReady(missing []string) error {
	return coded(connect.CodeFailedPrecondition, "sub_host_next_not_ready", "not_ready", strings.Join(missing, ","))
}

// Cancel stops advertising the successor before SSH can remove its prepared role. Failure leaves
// the same change visible and retryable, even if the panel or SSH connection is interrupted.
func (s *Service) cleanupRecovery(ctx context.Context, st state, expected string) (state, error) {
	if err := requireRecoveryOwner(ctx, st, expected); err != nil {
		return st, err
	}
	cleanup := st
	cleanup.RecoveryCleanup = st.RecoveryID
	if !st.recoveryCleanupPending() {
		if err := s.transition(ctx, func(current *state) error {
			if *current != st {
				return checkChangeOrRouting(st, *current)
			}
			*current = cleanup
			return nil
		}); err != nil {
			return st, err
		}
	}
	s.mu.Lock()
	access := s.controlAccess(ctx, cleanup)
	s.mu.Unlock()
	role := &agentv1.SubHostRole{Path: st.NextPath}
	return cleanup, s.recoverySSH(ctx, st.Next, st.ChangeID, "cancel", role, access, func() error {
		current, err := s.readChange(ctx)
		if err == nil && current != cleanup {
			return checkChangeOrRouting(cleanup, current)
		}
		return err
	})
}
