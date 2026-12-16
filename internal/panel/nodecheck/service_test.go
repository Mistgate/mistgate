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

// Every method of the service is built (each check has its own tests). The handler refuses a request body over 16 KiB.
func TestHandlerRefusesARequestOver16KiB(t *testing.T) {
	path, h := New(nil, nil, slog.Default(), time.Now).Handler()
	if path != "/mistgate.nodecheck.v1.NodeCheckService/" {
		t.Fatalf("handler path = %q", path)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	cli := nodecheckv1connect.NewNodeCheckServiceClient(srv.Client(), srv.URL)
	ctx := context.Background()

	_, err := cli.GetIpRegion(ctx, connect.NewRequest(&nodecheckv1.GetIpRegionRequest{NodeId: strings.Repeat("x", 17<<10)}))
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Errorf("a 17 KiB request: %v, want resource_exhausted", err)
	}
}
