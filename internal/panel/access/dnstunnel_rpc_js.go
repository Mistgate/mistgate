//go:build js

package access

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// GetDnsTunnelRecords: no inbound of the DNS tunnel exists in this edition, so there is nothing to answer for.
func (*Service) GetDnsTunnelRecords(context.Context, *connect.Request[adminv1.GetDnsTunnelRecordsRequest]) (*connect.Response[adminv1.GetDnsTunnelRecordsResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, errors.New("the DNS tunnel is not part of this edition"))
}
