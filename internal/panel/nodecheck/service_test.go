//go:build !js

package nodecheck

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1/nodecheckv1connect"
)

// Until a check is built on it, every method of the service answers Unimplemented (and nothing else); the handler refuses a request
// body over 16 KiB.
func TestEveryMethodIsUnimplementedUntilItsCheckExists(t *testing.T) {
	path, h := New(nil, nil, slog.Default(), time.Now).Handler()
	if path != "/mistgate.nodecheck.v1.NodeCheckService/" {
		t.Fatalf("handler path = %q", path)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	cli := nodecheckv1connect.NewNodeCheckServiceClient(srv.Client(), srv.URL)
	ctx := context.Background()

	_, err := cli.GetIpRegion(ctx, connect.NewRequest(&nodecheckv1.GetIpRegionRequest{NodeId: "nod_1"}))
	_, err2 := cli.GetSiteAccess(ctx, connect.NewRequest(&nodecheckv1.GetSiteAccessRequest{NodeId: "nod_1"}))
	_, err3 := cli.GetTspuMatrix(ctx, connect.NewRequest(&nodecheckv1.GetTspuMatrixRequest{NodeId: "nod_1"}))
	_, err4 := cli.GetLatencyMap(ctx, connect.NewRequest(&nodecheckv1.GetLatencyMapRequest{NodeId: "nod_1"}))
	_, err5 := cli.GetFleetChecks(ctx, connect.NewRequest(&nodecheckv1.GetFleetChecksRequest{}))
	_, err6 := cli.RunNodeCheck(ctx, connect.NewRequest(&nodecheckv1.RunNodeCheckRequest{NodeId: "nod_1", Check: "ip_region"}))
	for i, err := range []error{err, err2, err3, err4, err5, err6} {
		if connect.CodeOf(err) != connect.CodeUnimplemented {
			t.Errorf("method %d: %v, want unimplemented", i, err)
		}
	}

	_, err = cli.GetIpRegion(ctx, connect.NewRequest(&nodecheckv1.GetIpRegionRequest{NodeId: strings.Repeat("x", 17<<10)}))
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Errorf("a 17 KiB request: %v, want resource_exhausted", err)
	}
}
