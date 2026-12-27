package provision

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
	"golang.org/x/crypto/ssh"
)

var knownServerNow = time.Unix(1_800_000_000, 0).UTC()

// addNodeWithAccess puts a node and its saved SSH access in the store, the way a finished install leaves them.
func addNodeWithAccess(t *testing.T, st *store.Store, id, name, host string, port int, fingerprint string) {
	t.Helper()
	ctx := context.Background()
	if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, 'edge.example.org', 'active', ?)`, id, name, knownServerNow.Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO node_server_access (node_id, node_name, ssh_host, ssh_port, ssh_username, host_fingerprint, password, configured_at)
		VALUES (?, ?, ?, ?, 'root', ?, ?, ?)`, id, name, host, port, fingerprint, []byte("sealed"), knownServerNow.Unix()); err != nil {
		t.Fatal(err)
	}
}

func validTestFingerprint(b byte) string {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = b
	}
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(raw)
}

// The wizard's first step and node_install_plan read the host key through GetSSHFingerprint: it names the live node the
// server already runs, by its host and port or by its host key under any other name, and ignores a retired node.
func TestGetSSHFingerprintNamesTheNodeOfAKnownServer(t *testing.T) {
	signer := testSigner(t)
	live := ssh.FingerprintSHA256(signer.PublicKey())
	for _, tc := range []struct {
		name         string
		host         string
		port         int
		fingerprint  string
		retire       bool
		wantKnownRun bool
	}{
		{name: "same host and port", host: "node.example.com", port: 22, fingerprint: validTestFingerprint(1), wantKnownRun: true},
		{name: "same host key under another name", host: "old.example.org", port: 22, fingerprint: live, wantKnownRun: true},
		{name: "same host key on another port", host: "node.example.com", port: 2222, fingerprint: live, wantKnownRun: true},
		{name: "another server", host: "other.example.org", port: 22, fingerprint: validTestFingerprint(2)},
		{name: "same host on another port, another key", host: "node.example.com", port: 2222, fingerprint: validTestFingerprint(3)},
		{name: "a retired node's server may be used again", host: "node.example.com", port: 22, fingerprint: live, retire: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := drainStore(t)
			addNodeWithAccess(t, st, "nod_known", "ro", tc.host, tc.port, tc.fingerprint)
			if tc.retire {
				if err := st.RetireNode(ctx, "nod_known", knownServerNow); err != nil {
					t.Fatal(err)
				}
			}
			svc := drainService(t, st, Config{SSH: testSSHClient(t, signer, make(chan string, 1))})
			resp, err := svc.GetSSHFingerprint(ctx, connect.NewRequest(&adminv1.GetSSHFingerprintRequest{Host: "node.example.com", Port: 22}))
			if err != nil {
				t.Fatal(err)
			}
			if resp.Msg.GetFingerprint() != live {
				t.Fatalf("fingerprint = %q", resp.Msg.GetFingerprint())
			}
			if tc.wantKnownRun {
				if resp.Msg.GetKnownNodeName() != "ro" || resp.Msg.GetKnownNodeId() != "nod_known" {
					t.Fatalf("known node = %q %q, want ro", resp.Msg.GetKnownNodeId(), resp.Msg.GetKnownNodeName())
				}
			} else if resp.Msg.GetKnownNodeName() != "" || resp.Msg.GetKnownNodeId() != "" {
				t.Fatalf("known node = %q %q, want none", resp.Msg.GetKnownNodeId(), resp.Msg.GetKnownNodeName())
			}
		})
	}
}

// StartNodeProvision is the last gate of the web and of the MCP apply: it refuses the server of a live node by name, with
// no word of deleting anything, and makes no job; once the node is retired the same request goes through.
func TestStartNodeProvisionRefusesTheServerOfALiveNode(t *testing.T) {
	for _, tc := range []struct {
		name        string
		host        string
		fingerprint string
	}{
		{name: "same host", host: "node.example.com", fingerprint: validTestFingerprint(1)},
		{name: "same host key under another name", host: "other.example.org", fingerprint: validTestFingerprint(9)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := auth.WithAdmin(context.Background(), store.Admin{ID: "adm_test"})
			st := drainStore(t)
			svc := drainService(t, st, Config{})
			addNodeWithAccess(t, st, "nod_known", "ro", "node.example.com", 22, validTestFingerprint(9))
			start := func() error {
				_, err := svc.StartNodeProvision(ctx, connect.NewRequest(&adminv1.StartNodeProvisionRequest{
					ConfirmInstall: true, Name: "new-1", Address: "edge.example.com", SshHost: tc.host, SshPort: 22,
					Fingerprint: tc.fingerprint, Password: "0123456789abcdef",
				}))
				return err
			}
			err := start()
			if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "server_has_node: name=ro") {
				t.Fatalf("install onto the server of a live node = %v", err)
			}
			if msg := strings.ToLower(err.Error()); strings.Contains(msg, "delet") || strings.Contains(msg, "/var/lib") {
				t.Fatalf("the refusal advises touching the server: %v", err)
			}
			if jobs, _ := st.NodeProvisionJobs(context.Background(), 10); len(jobs) != 0 {
				t.Fatalf("a refused install left %d jobs", len(jobs))
			}
			if err := st.RetireNode(context.Background(), "nod_known", knownServerNow); err != nil {
				t.Fatal(err)
			}
			if err := start(); err != nil {
				t.Fatalf("install onto the server of a retired node = %v", err)
			}
		})
	}
}

// What the worker says when /var/lib/mistgate-node holds another node's identity: for a node the panel still runs it never
// advises deleting the directory.
func TestIdentityMismatchCodeSeparatesLiveRetiredAndUnknownNodes(t *testing.T) {
	ctx := context.Background()
	st := drainStore(t)
	svc := drainService(t, st, Config{})
	addNodeWithAccess(t, st, "nod_live", "ro", "node.example.com", 22, validTestFingerprint(1))
	addNodeWithAccess(t, st, "nod_gone", "old", "gone.example.org", 22, validTestFingerprint(2))
	if err := st.RetireNode(ctx, "nod_gone", knownServerNow); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{
		"nod_live":    "node_identity_known",
		"nod_gone":    "node_identity_mismatch",
		"nod_unknown": "node_identity_mismatch",
	} {
		if got := svc.identityMismatchCode(ctx, id); got != want {
			t.Errorf("identityMismatchCode(%s) = %q, want %q", id, got, want)
		}
	}
}

// Each field of the node metadata has its own code, so the wizard shows the refusal next to the field.
func TestNodeFieldProblemNamesTheField(t *testing.T) {
	long := strings.Repeat("я", 101)
	for _, tc := range []struct {
		label                                    string
		name, address, country, location, vendor string
		want                                     string
	}{
		{label: "all good", name: "shop", address: "shop.example.org", want: ""},
		{label: "an IP address", name: "de-1", address: "203.0.113.7", country: "DE", location: "Frankfurt", vendor: "Example Hosting", want: ""},
		{label: "name too short", name: "a", address: "shop.example.org", want: "invalid_node_name"},
		{label: "name too long", name: strings.Repeat("a", 25), address: "shop.example.org", want: "invalid_node_name"},
		{label: "a host name is no node name", name: "shop.example.org", address: "shop.example.org", want: "invalid_node_name"},
		{label: "name with an underscore", name: "shop_1", address: "shop.example.org", want: "invalid_node_name"},
		{label: "address with a port", name: "shop", address: "shop.example.org:443", want: "invalid_node_address"},
		{label: "address without a dot", name: "shop", address: "localhost", want: "invalid_node_address"},
		{label: "address with a scheme", name: "shop", address: "https://shop.example.org", want: "invalid_node_address"},
		{label: "address with an underscore", name: "shop", address: "shop_1.example.org", want: "invalid_node_address"},
		{label: "address with a space around", name: "shop", address: " shop.example.org", want: "invalid_node_address"},
		{label: "country of three letters", name: "shop", address: "shop.example.org", country: "DEU", want: "invalid_country_code"},
		{label: "country in lower case", name: "shop", address: "shop.example.org", country: "de", want: "invalid_country_code"},
		{label: "location too long", name: "shop", address: "shop.example.org", location: long, want: "invalid_node_location"},
		{label: "location with a tab", name: "shop", address: "shop.example.org", location: "a\tb", want: "invalid_node_location"},
		{label: "provider with a line break", name: "shop", address: "shop.example.org", vendor: "a\nb", want: "invalid_node_provider"},
		{label: "the first broken field wins", name: "x", address: "bad", country: "DEU", want: "invalid_node_name"},
	} {
		if got := NodeFieldProblem(tc.name, tc.address, tc.country, tc.location, tc.vendor); got != tc.want {
			t.Errorf("%s: NodeFieldProblem = %q, want %q", tc.label, got, tc.want)
		}
	}
}

// StartNodeProvision answers with that code, not a single message for every field.
func TestStartNodeProvisionAnswersPerField(t *testing.T) {
	ctx := auth.WithAdmin(context.Background(), store.Admin{ID: "adm_test"})
	svc := drainService(t, drainStore(t), Config{})
	for _, tc := range []struct {
		field   string
		mutate  func(*adminv1.StartNodeProvisionRequest)
		wantMsg string
	}{
		{"name", func(r *adminv1.StartNodeProvisionRequest) { r.Name = "shop.example.org" }, "invalid_node_name"},
		{"address", func(r *adminv1.StartNodeProvisionRequest) { r.Address = "shop.example.org:443" }, "invalid_node_address"},
		{"country", func(r *adminv1.StartNodeProvisionRequest) { r.CountryCode = "DEU" }, "invalid_country_code"},
		{"location", func(r *adminv1.StartNodeProvisionRequest) { r.Location = strings.Repeat("x", 101) }, "invalid_node_location"},
		{"provider", func(r *adminv1.StartNodeProvisionRequest) { r.Provider = "a\x01b" }, "invalid_node_provider"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			req := &adminv1.StartNodeProvisionRequest{
				ConfirmInstall: true, Name: "shop", Address: "shop.example.org", SshHost: "node.example.com", SshPort: 22,
				Fingerprint: validTestFingerprint(1), Password: "0123456789abcdef",
			}
			tc.mutate(req)
			_, err := svc.StartNodeProvision(ctx, connect.NewRequest(req))
			var connectErr *connect.Error
			if connect.CodeOf(err) != connect.CodeInvalidArgument || !asConnectError(err, &connectErr) || connectErr.Message() != tc.wantMsg {
				t.Fatalf("StartNodeProvision = %v, want INVALID_ARGUMENT %q", err, tc.wantMsg)
			}
		})
	}
}

// An address under the domain of the routers' gate is refused before anything is installed.
func TestStartNodeProvisionRefusesTheRouterGatesDomain(t *testing.T) {
	ctx := auth.WithAdmin(context.Background(), store.Admin{ID: "adm_test"})
	st := drainStore(t)
	if _, err := st.W.ExecContext(ctx, `INSERT INTO router_gate (one, node_id, domain, caa_required, set_at) VALUES (1, 'nod_g', 'r.example.org', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	_, err := drainService(t, st, Config{}).StartNodeProvision(ctx, connect.NewRequest(&adminv1.StartNodeProvisionRequest{
		ConfirmInstall: true, Name: "shop", Address: "shop.r.example.org", SshHost: "node.example.com", SshPort: 22,
		Fingerprint: validTestFingerprint(1), Password: "0123456789abcdef",
	}))
	if connect.CodeOf(err) != connect.CodeAlreadyExists || !strings.Contains(err.Error(), "router_gate_address_taken") {
		t.Fatalf("StartNodeProvision = %v", err)
	}
}

func asConnectError(err error, target **connect.Error) bool {
	ce, ok := err.(*connect.Error)
	*target = ce
	return ok
}
