//go:build js

package provision

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// The edge edition has no replacement of the panel's SSH key yet.
var errRotationUnavailable = connect.NewError(connect.CodeUnimplemented, errors.New("panel_ssh_key_rotation_unavailable"))

func (*Service) rotateNext(context.Context) (bool, error) { return false, nil }

func (*Service) GetPanelSSHKeyRotation(context.Context, *connect.Request[adminv1.GetPanelSSHKeyRotationRequest]) (*connect.Response[adminv1.GetPanelSSHKeyRotationResponse], error) {
	return nil, errRotationUnavailable
}

func (*Service) StartPanelSSHKeyRotation(context.Context, *connect.Request[adminv1.StartPanelSSHKeyRotationRequest]) (*connect.Response[adminv1.StartPanelSSHKeyRotationResponse], error) {
	return nil, errRotationUnavailable
}

func (*Service) RetryPanelSSHKeyRotation(context.Context, *connect.Request[adminv1.RetryPanelSSHKeyRotationRequest]) (*connect.Response[adminv1.RetryPanelSSHKeyRotationResponse], error) {
	return nil, errRotationUnavailable
}

func (*Service) FinishPanelSSHKeyRotation(context.Context, *connect.Request[adminv1.FinishPanelSSHKeyRotationRequest]) (*connect.Response[adminv1.FinishPanelSSHKeyRotationResponse], error) {
	return nil, errRotationUnavailable
}
