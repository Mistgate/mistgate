package dns

// The ad block lists of the blocking on the node resolver: how they stand, a new attempt at their download and what they do
// with a name. internal/panel/adblock does the work; a panel without blocking (the Cloudflare edition) has none of it.

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// AdblockLists is the ad block lists of a panel that builds them (adblock.Service).
type AdblockLists interface {
	Lists() *adminv1.GetAdblockListsResponse // not to be changed
	Retry() bool                             // false: too soon after the last one
	Check(ctx context.Context, domain string) (*adminv1.CheckAdblockDomainResponse, error)
}

// ListsWith gives the service the ad block lists. Without it their calls are unimplemented. Call it before serving.
func (s *Service) ListsWith(l AdblockLists) { s.lists = l }

func noLists() error {
	return connect.NewError(connect.CodeUnimplemented, errors.New("not available on this edition"))
}

func (s *Service) GetAdblockLists(context.Context, *connect.Request[adminv1.GetAdblockListsRequest]) (*connect.Response[adminv1.GetAdblockListsResponse], error) {
	if s.lists == nil {
		return nil, noLists()
	}
	return connect.NewResponse(s.lists.Lists()), nil
}

func (s *Service) RetryAdblockLists(ctx context.Context, _ *connect.Request[adminv1.RetryAdblockListsRequest]) (*connect.Response[adminv1.RetryAdblockListsResponse], error) {
	if s.lists == nil {
		return nil, noLists()
	}
	if !s.lists.Retry() {
		return nil, refusal(connect.CodeResourceExhausted, "adblock_retry_too_soon", nil)
	}
	s.audit(ctx, "adblock_retry", map[string]any{})
	return connect.NewResponse(&adminv1.RetryAdblockListsResponse{}), nil
}

// CheckAdblockDomain puts the domain into no log, no audit row and no error.
func (s *Service) CheckAdblockDomain(ctx context.Context, req *connect.Request[adminv1.CheckAdblockDomainRequest]) (*connect.Response[adminv1.CheckAdblockDomainResponse], error) {
	if s.lists == nil {
		return nil, noLists()
	}
	r, err := s.lists.Check(ctx, req.Msg.GetDomain())
	var refused *connect.Error
	if errors.As(err, &refused) {
		return nil, refused
	}
	if err != nil {
		return nil, s.internal("adblock check", err)
	}
	return connect.NewResponse(r), nil
}
