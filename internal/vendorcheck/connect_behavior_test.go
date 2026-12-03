package vendorcheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/emptypb"
)

// Upstream's unary handler returns the context's error before it calls the procedure; the patch that moved the body of
// NewUnaryHandler into newUnaryHandler (third_party/connect/MISTGATE.md) must keep that, or a request whose client is gone
// would still run, a change of state included.
func TestPatchedConnectSkipsACanceledRequest(t *testing.T) {
	called := false
	h := connect.NewUnaryHandler("/test.v1.Test/Call", func(context.Context, *connect.Request[emptypb.Empty]) (*connect.Response[emptypb.Empty], error) {
		called = true
		return connect.NewResponse(&emptypb.Empty{}), nil
	})
	serve := func(ctx context.Context) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/test.v1.Test/Call", strings.NewReader("")).WithContext(ctx)
		req.Header.Set("Content-Type", "application/proto")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := serve(context.Background()); rec.Code != http.StatusOK || !called {
		t.Fatalf("a live request: status %d, called %v; want 200 and the procedure run", rec.Code, called)
	}
	called = false
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if serve(ctx); called {
		t.Fatal("the procedure ran for a canceled request")
	}
}
