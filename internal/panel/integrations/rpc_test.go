package integrations

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// secretish is what a careless module could put into a message: none of it may be in an answer.
const secretish = "bot123456:AAH-SECRET-TOKEN chat -1001234567 bucket mistgate-prod 198.51.100.7 https://sub.example/s/abc"

func serve(t *testing.T, svc *Service, role string) adminv1connect.IntegrationStatusServiceClient {
	t.Helper()
	path, h := svc.Handler()
	mux := http.NewServeMux()
	mux.Handle(path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if role != "" {
			r = r.WithContext(auth.WithAdmin(r.Context(), store.Admin{ID: "a1", Role: role}))
		}
		h.ServeHTTP(w, r)
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return adminv1connect.NewIntegrationStatusServiceClient(srv.Client(), srv.URL)
}

func leaky(c *clock) *Service {
	svc := New(c.now)
	for _, id := range IDs() {
		svc.Set(id, fixed(Status{State: Broken, Reason: secretish, Count: 3, LastOK: t0.Add(-time.Hour)}))
	}
	return svc
}

func TestRPCAnswersByRole(t *testing.T) {
	c := &clock{t: t0}
	svc := leaky(c)
	svc.Set("telegram_admin_bot", fixed(Status{State: Broken, Reason: "revoked"}))
	for role, wantHidden := range map[string]int{store.RoleOwner: 0, store.RoleHelper: 8, store.RoleReadonly: 8} {
		resp, err := serve(t, svc, role).GetIntegrationStatus(context.Background(), connect.NewRequest(&adminv1.GetIntegrationStatusRequest{}))
		if err != nil {
			t.Fatalf("%s: %v", role, err)
		}
		hidden := 0
		for _, r := range resp.Msg.GetRows() {
			if r.GetState() == NeedsOwner {
				hidden++
				if r.GetReason() != "" || r.GetCount() != 0 || r.GetLastOkUnix() != 0 {
					t.Errorf("%s: %s must be bare: %v", role, r.GetId(), r)
				}
			}
		}
		if hidden != wantHidden || len(resp.Msg.GetRows()) != 24 {
			t.Errorf("%s: %d of %d rows hidden, want %d of 24", role, hidden, len(resp.Msg.GetRows()), wantHidden)
		}
		if resp.Msg.GetCheckedUnix() != t0.Unix() {
			t.Errorf("%s: checked_unix = %d", role, resp.Msg.GetCheckedUnix())
		}
	}
}

func TestRPCNeverCarriesWhatAModuleWrote(t *testing.T) {
	c := &clock{t: t0}
	svc := leaky(c)
	for _, role := range []string{store.RoleOwner, store.RoleHelper, store.RoleReadonly} {
		resp, err := serve(t, svc, role).GetIntegrationStatus(context.Background(), connect.NewRequest(&adminv1.GetIntegrationStatusRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := protojson.Marshal(resp.Msg)
		for _, bad := range []string{"AAH", "SECRET", "1001234567", "mistgate-prod", "198.51.100", "sub.example", "https", "bot123456"} {
			if bytes.Contains(body, []byte(bad)) {
				t.Errorf("%s: the answer carries %q: %s", role, bad, body)
			}
		}
	}
}

func TestRPCProblemsOnly(t *testing.T) {
	c := &clock{t: t0}
	svc := New(c.now)
	svc.Set("warp", fixed(Status{State: OK}))
	svc.Set("updates", fixed(Status{State: Degraded, Reason: "check_failed"}))
	resp, err := serve(t, svc, store.RoleOwner).GetIntegrationStatus(context.Background(), connect.NewRequest(&adminv1.GetIntegrationStatusRequest{ProblemsOnly: true}))
	if err != nil {
		t.Fatal(err)
	}
	if rows := resp.Msg.GetRows(); len(rows) != 1 || rows[0].GetId() != "updates" || rows[0].GetPage() != "/updates" || len(rows[0].GetAffects()) != 2 {
		t.Errorf("rows: %v", rows)
	}
}

func TestRPCNeedsASignedInAdmin(t *testing.T) {
	svc := New(nil)
	_, err := serve(t, svc, "").GetIntegrationStatus(context.Background(), connect.NewRequest(&adminv1.GetIntegrationStatusRequest{}))
	if connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("without an admin the code is %v (%v)", connect.CodeOf(err), err)
	}
}

// What the handler logs on its own errors never names a token: it logs nothing at all on a read.
func TestReadsLogNothing(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)
	c := &clock{t: t0}
	svc := leaky(c)
	if _, err := serve(t, svc, store.RoleOwner).GetIntegrationStatus(context.Background(), connect.NewRequest(&adminv1.GetIntegrationStatusRequest{})); err != nil {
		t.Fatal(err)
	}
	svc.Alert("admin_bot_down", "admin_bot", 2, cond(true, 0))
	_ = svc.Conditions(context.Background())
	if s := buf.String(); strings.TrimSpace(s) != "" {
		t.Errorf("the status of the integrations wrote to the log: %s", s)
	}
}
