//go:build !js

package provision

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// GetPanelSSHKeyRotation shows the replacement of the panel's SSH key that goes on, or the last one.
func (s *Service) GetPanelSSHKeyRotation(ctx context.Context, _ *connect.Request[adminv1.GetPanelSSHKeyRotationRequest]) (*connect.Response[adminv1.GetPanelSSHKeyRotationResponse], error) {
	view, err := s.rotationView(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.GetPanelSSHKeyRotationResponse{Rotation: view}), nil
}

// StartPanelSSHKeyRotation makes a new key and lets the worker put it on the nodes that have the old one. Asked again for the same key
// it answers with the replacement that goes on: a second new key is never made.
func (s *Service) StartPanelSSHKeyRotation(ctx context.Context, req *connect.Request[adminv1.StartPanelSSHKeyRotationRequest]) (*connect.Response[adminv1.StartPanelSSHKeyRotationResponse], error) {
	by, err := s.rotationCaller(ctx, req.Msg.Confirm, req.Msg.Fingerprint)
	if err != nil {
		return nil, err
	}
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	next, err := s.newPanelSSHKey()
	if err != nil {
		s.cfg.Log.Error("make a new panel SSH key", "code", "panel_key_failed", "err", err)
		return nil, internalConnectError()
	}
	err = s.st.StartPanelKeyRotation(ctx, req.Msg.Fingerprint, req.Msg.NodeIds, next, by, s.cfg.Now())
	if errors.Is(err, store.ErrPanelKeyRotationActive) {
		rotation, readErr := s.st.PanelKeyRotation(ctx)
		if readErr != nil || rotation.OldKey.Fingerprint != req.Msg.Fingerprint {
			return nil, s.rotationError("start", err)
		}
	} else if err != nil {
		return nil, s.rotationError("start", err)
	}
	view, viewErr := s.rotationView(ctx)
	if viewErr != nil {
		return nil, viewErr
	}
	if err == nil {
		if err := s.audit(ctx, "panel.ssh_key_rotate_start", map[string]string{
			"old_fingerprint": req.Msg.Fingerprint, "fingerprint": next.Fingerprint, "nodes": strconv.Itoa(len(view.Nodes)),
		}); err != nil {
			return nil, internalConnectError()
		}
		s.signalWorker()
	}
	return connect.NewResponse(&adminv1.StartPanelSSHKeyRotationResponse{Rotation: view}), nil
}

// RetryPanelSSHKeyRotation lets a held replacement go on and tries the waiting nodes now.
func (s *Service) RetryPanelSSHKeyRotation(ctx context.Context, req *connect.Request[adminv1.RetryPanelSSHKeyRotationRequest]) (*connect.Response[adminv1.RetryPanelSSHKeyRotationResponse], error) {
	if _, err := s.rotationCaller(ctx, req.Msg.Confirm, req.Msg.OldFingerprint); err != nil {
		return nil, err
	}
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	if err := s.st.ResumePanelKeyRotation(ctx, req.Msg.OldFingerprint); err != nil {
		return nil, s.rotationError("resume", err)
	}
	view, err := s.rotationView(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.audit(ctx, "panel.ssh_key_rotate_retry", map[string]string{
		"old_fingerprint": view.OldFingerprint, "fingerprint": view.Fingerprint,
	}); err != nil {
		return nil, internalConnectError()
	}
	s.signalWorker()
	return connect.NewResponse(&adminv1.RetryPanelSSHKeyRotationResponse{Rotation: view}), nil
}

// FinishPanelSSHKeyRotation ends the replacement without the named nodes and erases the old key.
func (s *Service) FinishPanelSSHKeyRotation(ctx context.Context, req *connect.Request[adminv1.FinishPanelSSHKeyRotationRequest]) (*connect.Response[adminv1.FinishPanelSSHKeyRotationResponse], error) {
	if _, err := s.rotationCaller(ctx, req.Msg.Confirm, req.Msg.OldFingerprint); err != nil {
		return nil, err
	}
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	if err := s.st.FinishPanelKeyRotationWithout(ctx, req.Msg.OldFingerprint, req.Msg.NodeIds, s.cfg.Now()); err != nil {
		return nil, s.rotationError("finish", err)
	}
	view, err := s.rotationView(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.audit(ctx, "panel.ssh_key_rotate_finish", map[string]string{
		"old_fingerprint": view.OldFingerprint, "fingerprint": view.Fingerprint, "without_nodes": strings.Join(req.Msg.NodeIds, ","),
	}); err != nil {
		return nil, internalConnectError()
	}
	return connect.NewResponse(&adminv1.FinishPanelSSHKeyRotationResponse{Rotation: view}), nil
}

// rotationCaller checks what the three changes have in common and returns the admin who asks.
func (s *Service) rotationCaller(ctx context.Context, confirm bool, fingerprint string) (string, error) {
	if err := s.cfg.StepUp(ctx); err != nil {
		return "", err
	}
	if !confirm || !validFingerprint(fingerprint) {
		return "", invalidArgument("confirmation and the key fingerprint are required")
	}
	admin, ok := auth.AdminFrom(ctx)
	if !ok || admin.ID == "" {
		return "", connect.NewError(connect.CodeUnauthenticated, errors.New("not signed in"))
	}
	return admin.ID, nil
}

func (s *Service) rotationError(what string, err error) error {
	for known, code := range map[error]string{
		store.ErrPanelKeyRotationActive: "panel_ssh_key_rotation_active",
		store.ErrPanelKeyChanged:        "panel_ssh_key_changed",
		store.ErrProvisionActive:        "provision_job_active",
		store.ErrPanelKeyNodesChanged:   "panel_ssh_key_rotation_changed",
		store.ErrPanelKeyNotTried:       "panel_ssh_key_rotation_running",
	} {
		if errors.Is(err, known) {
			return connect.NewError(connect.CodeFailedPrecondition, errors.New(code))
		}
	}
	s.cfg.Log.Error("change the replacement of the panel SSH key", "code", "store_failed", "step", what, "err", err)
	return internalConnectError()
}

func (s *Service) rotationView(ctx context.Context) (*adminv1.PanelSSHKeyRotation, error) {
	view, err := s.readRotation(ctx)
	if err != nil {
		s.cfg.Log.Error("read the replacement of the panel SSH key", "code", "store_failed", "err", err)
		return nil, internalConnectError()
	}
	return view, nil
}

func (s *Service) readRotation(ctx context.Context) (*adminv1.PanelSSHKeyRotation, error) {
	view := &adminv1.PanelSSHKeyRotation{State: "none"}
	key, err := s.st.PanelSSHKey(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	view.Fingerprint = key.Fingerprint
	rotation, err := s.st.PanelKeyRotation(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return view, nil
	}
	if err != nil {
		return nil, err
	}
	nodes, err := s.st.PanelKeyRotationNodes(ctx)
	if err != nil {
		return nil, err
	}
	view.OldFingerprint, view.StartedUnix = rotation.OldKey.Fingerprint, rotation.StartedAt.Unix()
	switch {
	case !rotation.Active():
		view.State, view.FinishedUnix = "finished", rotation.FinishedAt.Unix()
	case rotation.Held:
		view.State = "held"
	default:
		view.State = "running"
	}
	for _, n := range nodes {
		node := &adminv1.PanelSSHKeyRotationNode{NodeId: n.NodeID, NodeName: n.NodeName, State: n.State, ErrorCode: n.ErrorCode, Attempts: uint32(n.Attempts)}
		if n.Retired && (n.State == store.PanelKeyWaiting || n.State == store.PanelKeyCleaning) {
			node.State = "retired"
		}
		if !n.AttemptedAt.IsZero() {
			node.AttemptedUnix = n.AttemptedAt.Unix()
		}
		if !n.NextAt.IsZero() {
			node.NextUnix = n.NextAt.Unix()
		}
		view.Nodes = append(view.Nodes, node)
	}
	return view, nil
}
