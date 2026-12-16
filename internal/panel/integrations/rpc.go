package integrations

import (
	"context"
	"errors"
	"net/http"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// Handler is the admin IntegrationStatusService. Behind the session middleware: the role of the signed-in admin (of the token's
// profile, for a token) decides which rows come with their state and which as needs_owner.
func (s *Service) Handler(opts ...connect.HandlerOption) (string, http.Handler) {
	return adminv1connect.NewIntegrationStatusServiceHandler(rpc{s}, append([]connect.HandlerOption{connect.WithReadMaxBytes(1 << 10)}, opts...)...)
}

type rpc struct{ s *Service }

func (r rpc) GetIntegrationStatus(ctx context.Context, req *connect.Request[adminv1.GetIntegrationStatusRequest]) (*connect.Response[adminv1.GetIntegrationStatusResponse], error) {
	a, ok := auth.AdminFrom(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("a signed-in admin is required"))
	}
	rows := r.s.Rows(ctx, a.Role == store.RoleOwner, req.Msg.GetProblemsOnly())
	out := &adminv1.GetIntegrationStatusResponse{CheckedUnix: r.s.now().Unix(), Rows: make([]*adminv1.IntegrationRow, len(rows))}
	for i, row := range rows {
		out.Rows[i] = &adminv1.IntegrationRow{
			Id: row.ID, Group: row.Group, State: row.State, Reason: row.Reason, CheckedUnix: row.Checked, LastOkUnix: row.LastOK,
			Count: row.Count, Page: row.Page, DependsOn: row.DependsOn, Affects: row.Affects,
		}
	}
	return connect.NewResponse(out), nil
}
