//go:build !js

package dns

import (
	"context"
	"errors"
	"slices"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

type fakeLists struct {
	taken bool
	err   error
}

func (f *fakeLists) Lists() *adminv1.GetAdblockListsResponse {
	return &adminv1.GetAdblockListsResponse{BuiltNames: 7}
}

func (f *fakeLists) Retry() bool { return f.taken }

func (f *fakeLists) Check(_ context.Context, domain string) (*adminv1.CheckAdblockDomainResponse, error) {
	return &adminv1.CheckAdblockDomainResponse{Domain: domain}, f.err
}

func TestAdblockCalls(t *testing.T) {
	e := newEnv(t)
	get := func() (*connect.Response[adminv1.GetAdblockListsResponse], error) {
		return e.s.GetAdblockLists(e.ctx, connect.NewRequest(&adminv1.GetAdblockListsRequest{}))
	}
	retry := func() error {
		_, err := e.s.RetryAdblockLists(e.ctx, connect.NewRequest(&adminv1.RetryAdblockListsRequest{}))
		return err
	}
	check := func() (*connect.Response[adminv1.CheckAdblockDomainResponse], error) {
		return e.s.CheckAdblockDomain(e.ctx, connect.NewRequest(&adminv1.CheckAdblockDomainRequest{Domain: "secret.example"}))
	}

	// A panel without blocking.
	_, gerr := get()
	_, cerr := check()
	for _, err := range []error{gerr, retry(), cerr} {
		if connect.CodeOf(err) != connect.CodeUnimplemented {
			t.Errorf("without lists: %v", err)
		}
	}

	lists := &fakeLists{}
	e.s.ListsWith(lists)
	if r, err := get(); err != nil || r.Msg.BuiltNames != 7 {
		t.Errorf("lists: %v %v", r, err)
	}
	if err := retry(); connect.CodeOf(err) != connect.CodeResourceExhausted || err.Error() != "resource_exhausted: adblock_retry_too_soon" {
		t.Errorf("too soon: %v", err)
	}
	lists.taken = true
	if err := retry(); err != nil {
		t.Errorf("retry: %v", err)
	}
	if r, err := check(); err != nil || r.Msg.Domain != "secret.example" {
		t.Errorf("check: %v %v", r, err)
	}
	lists.err = connect.NewError(connect.CodeAborted, errors.New("adblock_check_busy"))
	if _, err := check(); connect.CodeOf(err) != connect.CodeAborted {
		t.Errorf("busy: %v", err)
	}
	lists.err = errors.New("database is closed")
	if _, err := check(); connect.CodeOf(err) != connect.CodeInternal {
		t.Errorf("broken: %v", err)
	}
	// One row, for the retry that was taken; no checked name.
	if got := e.auditRows(); !slices.Equal(got, []string{"adblock_retry {}"}) {
		t.Errorf("audit: %q", got)
	}
}
