package provision

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	nodesubhost "github.com/mistgate/mistgate/internal/node/subhost"
	"github.com/mistgate/mistgate/internal/panel/store"
	"golang.org/x/crypto/ssh"
)

func TestSubHostRecoveryPinnedSSHTransaction(t *testing.T) {
	for _, name := range []string{"openssl", "stat", "timeout", "flock", "sha256sum", "sync"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("managed host command %s not installed", name)
		}
	}
	const (
		nodeID    = "nod_bbbbbbbbbbbbbbbbbbbbbbbbbb"
		changeID  = "a-recovery-change"
		secret    = "/private-successor-path-that-must-not-appear-in-argv/"
		initial   = `{"node_id":"` + nodeID + `","panel":"original.example.com:443","unknown":{"large":18446744073709551615,"nested":["keep",true]}}`
		preflight = "distribution=ubuntu\nversion=22.04\nkernel=6.8.0\narchitecture=x86_64\n" +
			"cpu_count=4\nmemory_bytes=1073741824\ndisk_available_bytes=1073741824\nsystemd=yes\nnftables=yes\n" +
			"already_enrolled=yes\nexisting_node_id=" + nodeID + "\npanel_reachable=no\n"
	)
	ctx := context.Background()
	dir, commands := t.TempDir(), t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, value string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), mode); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()
		value, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(value)
	}
	absent := func(path string) {
		t.Helper()
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be absent: %v", filepath.Base(path), err)
		}
	}
	meta := filepath.Join(dir, "agent.json")
	identity := filepath.Join(dir, "identity.pem")
	backup := filepath.Join(dir, ".subhost-recovery-"+changeID)
	attemptFiles := []string{
		filepath.Join(dir, ".subhost-recovery-new."+changeID),
		filepath.Join(dir, ".subhost-recovery-before."+changeID),
		filepath.Join(dir, ".subhost-recovery-restore."+changeID),
	}
	assertClean := func() {
		t.Helper()
		for _, path := range attemptFiles {
			absent(path)
		}
	}
	bin := filepath.Join(commands, "mistgate-node")
	write(meta, initial, 0o600)
	const versionOnly = "#!/bin/sh\nprintf 'mistgate-node %s\\n' \"$(cat \"$TEST_RECOVERY_DIR/version\")\"\n"
	buildRecoveryExecutable(t, bin)
	write(filepath.Join(commands, "systemctl"), `#!/bin/sh
set -eu
cd "$TEST_RECOVERY_DIR"
case "$1:${3:-}" in
  show:LoadState) echo loaded ;;
  show:ExecStart) printf '{ path=%s ; argv[]=%s run --state-dir %s ; ignore_errors=no ; }\n' "$TEST_RECOVERY_BIN" "$TEST_RECOVERY_BIN" "$TEST_RECOVERY_DIR" ;;
  show:MainPID) cat pid ;;
  start:*)
    for candidate in agent.json .subhost-recovery-before.*; do
      [ ! -f "$candidate" ] || [ "$(stat -c '%a' "$candidate")" = 600 ] || exit 1
    done
    # An independently committed update lands after the edit but before startup
    # fails, at the same lock boundary used by set-panel and enrollment.
    if [ -f next-meta ] || [ -f next-identity ]; then
      (
        flock -x 9
        if [ -f next-meta ]; then mv -T next-meta agent.json; fi
        if [ -f next-identity ]; then mv -T next-identity identity.pem; fi
      ) 9>>agent.json.lock
      exit 1
    fi
    if [ -f require-meta ] && ! cmp -s require-meta agent.json; then exit 1; fi
    echo 42 >pid ;;
  stop:*) echo 0 >pid; touch stopped ;;
  is-active:*) [ "$(cat pid)" != 0 ] ;;
  *) exit 1 ;;
esac
`, 0o700)
	write(filepath.Join(commands, "ss"), `#!/bin/sh
cd "$TEST_RECOVERY_DIR"
if [ -f foreign ]; then
  echo 'LISTEN 0 32 *:443 *:* users:(("other",pid=20,fd=1))'
elif [ "$(cat pid)" != 0 ]; then
  echo 'LISTEN 0 32 *:443 *:* users:(("mistgate-node",pid=42,fd=1))'
fi
`, 0o700)
	write(filepath.Join(commands, "sleep"), "#!/bin/sh\nexit 0\n", 0o700)
	write(filepath.Join(dir, "version"), "v0.2.2-dev.4", 0o600)
	write(filepath.Join(dir, "pid"), "42\n", 0o600)
	uid := strconv.Itoa(os.Geteuid())
	replaceLayout := strings.NewReplacer("/var/lib/mistgate-node", dir, "/usr/local/bin/mistgate-node", bin,
		"= 0:700", "= "+uid+":700", "= 0:600", "= "+uid+":600",
		`$(id -u)" = 0`, `$(id -u)" = `+uid)
	proofCapture := filepath.Join(dir, "proof-capture")
	proofReplay := filepath.Join(dir, "proof-replay")
	wrongAction := filepath.Join(dir, "proof-wrong-action")
	server := newFakeSSHD(t, loginMethods{password: true}, func(command string, channel ssh.Channel) ([]byte, error) {
		if strings.Contains(command, secret) || strings.Contains(command, initial) {
			return nil, errors.New("secret was passed in the SSH command")
		}
		if strings.Contains(command, "panel_reachable=%s") {
			if strings.Contains(command, "/dev/tcp") {
				return nil, errors.New("recovery tried the dead panel endpoint")
			}
			if _, err := os.Stat(filepath.Join(dir, "foreign-id")); err == nil {
				return []byte(strings.Replace(preflight, nodeID, "nod_aaaaaaaaaaaaaaaaaaaaaaaaaa", 1)), nil
			}
			return []byte(preflight), nil
		}
		var input io.Reader = channel
		proofCommand := strings.Contains(command, "IFS= read -r challenge")
		if proofCommand {
			if _, err := os.Stat(proofReplay); err == nil {
				input, err := io.ReadAll(channel)
				if err != nil {
					return nil, err
				}
				if bytes.Contains(input, []byte(secret)) {
					return nil, errors.New("recovery data sent before proof verification")
				}
				return os.ReadFile(proofCapture)
			}
			if _, err := os.Stat(wrongAction); err == nil {
				challenge, err := io.ReadAll(channel)
				if err != nil {
					return nil, err
				}
				input = strings.NewReader(strings.Replace(string(challenge), " host ", " agent ", 1))
			}
		}
		cmd := exec.Command("sh", "-c", replaceLayout.Replace(command))
		cmd.Env = append(os.Environ(), "PATH="+commands+":"+os.Getenv("PATH"), "TEST_RECOVERY_DIR="+dir, "TEST_RECOVERY_BIN="+bin)
		cmd.Stdin = input
		output, err := cmd.Output()
		if proofCommand && err == nil {
			err = os.WriteFile(proofCapture, output, 0o600)
		}
		return output, err
	})
	st := drainStore(t)
	svc := drainService(t, st, Config{SSH: server.client(), EnrollmentEndpoint: func() (string, string, error) { return "", "", nil }})
	now := svc.cfg.Now()
	ca := store.CARow{ID: "ca_test", CertPEM: "ca", Fingerprint: "test", KeyEnc: []byte{1}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}
	if err := st.InsertCA(ctx, ca, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateEnrollment(ctx, &store.NodeRow{ID: nodeID, Name: "node-a", Address: "node-a.example.com"}, "", []byte("token"), "owner", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	identityPEM, certPEM := recoveryTestCertificate(t, nodeID, now, 1)
	write(identity, identityPEM, 0o600)
	if _, err := st.Enroll(ctx, []byte("token"), []byte("csr"), now, false, func(string) (store.CertRow, error) {
		return store.CertRow{Serial: "1", NodeID: nodeID, CAID: ca.ID, PEM: certPEM,
			NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), IssuedAt: now}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertNodeServerAccess(ctx, store.NodeServerAccess{NodeID: nodeID, SSHHost: "node-a.example.com", SSHPort: 22,
		SSHUser: "root", HostFingerprint: server.fingerprint(), Password: svc.sealAccessPassword(nodeID, authTestPassword),
		PasswordLogin: true, ConfiguredAt: now}); err != nil {
		t.Fatal(err)
	}
	role := &agentv1.SubHostRole{Path: secret, Names: []string{"sub.example.com"}, SiteName: "node-a.example.com",
		ControlCapacity: 64, ControlAgents: []*agentv1.SubHostAgentIdentity{{NodeId: nodeID, Serial: "1", ValidUntilUnix: now.Add(time.Hour).Unix()}}}
	access := &agentv1.SubHostAccess{Domain: "sub.example.com", MoveReceipt: "move", Hosts: []*agentv1.BridgeDial{{
		EntryNodeId: nodeID, Host: "node-a.example.com", Port: 443, Sni: role.SiteName, Path: nodesubhost.AgentPath(role.Path),
	}}}
	checkRefusal := func(reason string) {
		t.Helper()
		apply, close, err := svc.PrepareSubHostRecovery(ctx, nodeID, changeID, role, access, "host")
		if close != nil {
			defer close()
		}
		if err == nil || err.Error() != reason || apply != nil {
			t.Fatalf("preflight error = %v, want %s", err, reason)
		}
		absent(backup)
		absent(filepath.Join(dir, "stopped"))
	}
	setPin := func(pin string) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, "UPDATE node_server_access SET host_fingerprint = ? WHERE node_id = ?", pin, nodeID); err != nil {
			t.Fatal(err)
		}
	}
	setPin(ssh.FingerprintSHA256(testSigner(t).PublicKey()))
	checkRefusal("ssh_host_key_changed")
	if tried, _, _ := server.received(); len(tried) != 0 {
		t.Fatal("saved password sent to an unpinned host")
	}
	setPin(server.fingerprint())
	write(filepath.Join(dir, "foreign-id"), "wrong node", 0o600)
	checkRefusal(recoveryIdentity)
	if err := os.Remove(filepath.Join(dir, "foreign-id")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dir, "foreign"), "occupied", 0o600)
	checkRefusal("node_tcp_443_in_use")
	if err := os.Remove(filepath.Join(dir, "foreign")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dir, "version"), "v0.2.2-dev.3", 0o600)
	checkRefusal(recoveryUnsupported)
	write(filepath.Join(dir, "version"), "0.2.2-dev.4", 0o600)
	parked := bin + ".compatible"
	if err := os.Rename(bin, parked); err != nil {
		t.Fatal(err)
	}
	write(bin, versionOnly, 0o700) // a stock build can report the same version without supporting these fields
	checkRefusal(recoveryUnsupported)
	write(bin, versionOnly+"# SubHostAccess json:\"sub_host_access,omitempty\"\n"+
		"# ControlAgents\x1fjson:\"control_agents,omitempty\"\n"+
		"# github.com/mistgate/mistgate/internal/node/agent.(*Agent).dialSubHostAccess\n", 0o700)
	checkRefusal(recoveryUnsupported) // even a route-capable build must support durable move receipts
	if err := os.Rename(parked, bin); err != nil {
		t.Fatal(err)
	}
	wrongIdentity, _ := recoveryTestCertificate(t, nodeID, now, 2)
	write(identity, wrongIdentity, 0o600)
	checkRefusal(recoveryCertificate)
	write(identity, identityPEM, 0o600)

	prepare := func(action string, role *agentv1.SubHostRole, access *agentv1.SubHostAccess) (func(context.Context) error, func()) {
		t.Helper()
		apply, close, err := svc.PrepareSubHostRecovery(ctx, nodeID, changeID, role, access, action)
		if err != nil {
			t.Fatal(err)
		}
		return apply, close
	}
	apply, close := prepare("host", role, access)
	absent(backup)
	absent(filepath.Join(dir, "stopped"))
	if read(meta) != initial {
		t.Fatal("preflight changed metadata")
	}
	write(identity, certPEM, 0o600) // the pinned peer knows only the public enrollment certificate
	write(proofReplay, "", 0o600)
	checkRefusal(recoveryCertificate)
	if err := os.Remove(proofReplay); err != nil {
		t.Fatal(err)
	}
	write(identity, identityPEM, 0o600)
	write(wrongAction, "", 0o600)
	checkRefusal(recoveryCertificate)
	if err := os.Remove(wrongAction); err != nil {
		t.Fatal(err)
	}
	write(meta, initial+"\n", 0o600)
	if err := apply(ctx); err == nil || err.Error() != recoveryConflict {
		t.Fatalf("stale CAS returned %v", err)
	}
	close()
	absent(backup)
	absent(filepath.Join(dir, "stopped"))
	write(meta, initial, 0o600)

	apply, close = prepare("host", role, access)
	requireMeta := filepath.Join(dir, "require-meta")
	write(requireMeta, initial, 0o600) // every attempt with edited metadata fails to start
	if err := apply(ctx); err == nil || err.Error() != "node_recovery_restart_failed" {
		t.Fatalf("interrupted restart returned %v", err)
	}
	close()
	if read(meta) != initial || read(backup) != initial || strings.TrimSpace(read(filepath.Join(dir, "pid"))) != "42" {
		t.Fatal("failed restart did not atomically restore the old metadata and service, or lost the protected original")
	}
	if info, err := os.Stat(backup); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("original backup was not private: %v", err)
	}
	assertClean()

	role.SiteName = "node-renamed.example.com"
	prior := initial + "\n" // agent metadata can change independently between attempts
	write(meta, prior, 0o600)
	write(requireMeta, prior, 0o600)
	apply, close = prepare("host", role, access)
	if err := apply(ctx); err == nil || err.Error() != "node_recovery_restart_failed" {
		t.Fatalf("repeated interrupted restart returned %v", err)
	}
	close()
	if read(meta) != prior || read(backup) != initial || strings.TrimSpace(read(filepath.Join(dir, "pid"))) != "42" {
		t.Fatal("retry did not restore its own pre-edit metadata while retaining the operation's original")
	}
	assertClean()
	if err := os.Remove(requireMeta); err != nil {
		t.Fatal(err)
	}

	concurrent := strings.Replace(initial, "original.example.com", "changed.example.com", 1)
	write(filepath.Join(dir, "next-meta"), concurrent, 0o600)
	apply, close = prepare("host", role, access)
	if err := apply(ctx); err == nil || err.Error() != "node_recovery_restart_failed" {
		t.Fatalf("restart with concurrent metadata update returned %v", err)
	}
	close()
	if read(meta) != concurrent || read(backup) != initial || strings.TrimSpace(read(filepath.Join(dir, "pid"))) != "42" {
		t.Fatal("failed restart overwrote a concurrent metadata update or did not leave the agent running")
	}
	assertClean()

	write(filepath.Join(dir, "next-identity"), wrongIdentity, 0o600)
	apply, close = prepare("host", role, access)
	if err := apply(ctx); err == nil || err.Error() != "node_recovery_restart_failed" {
		t.Fatalf("restart with concurrent enrollment change returned %v", err)
	}
	close()
	if read(identity) != wrongIdentity || !strings.Contains(read(meta), `"sub_host":`) || read(backup) != initial {
		t.Fatal("failed restart rolled back metadata after the enrollment changed")
	}
	assertClean()
	write(identity, identityPEM, 0o600)

	apply, close = prepare("host", role, access)
	if err := apply(ctx); err != nil {
		t.Fatal(err)
	}
	close()
	absent(backup)
	var installed struct {
		Role struct {
			Path          string
			SiteName      string `json:"site_name"`
			ControlAgents []struct {
				ValidUntil int64 `json:"valid_until_unix"`
			} `json:"control_agents"`
		} `json:"sub_host"`
	}
	installedRaw := read(meta)
	if json.Unmarshal([]byte(installedRaw), &installed) != nil || installed.Role.Path != secret || len(installed.Role.ControlAgents) != 1 ||
		installed.Role.ControlAgents[0].ValidUntil != role.ControlAgents[0].ValidUntilUnix ||
		installed.Role.SiteName != role.SiteName || !strings.Contains(installedRaw, `"large":18446744073709551615`) {
		t.Fatal("host update did not preserve unknown state and the exact persisted role format")
	}

	// A lost process may leave the edited bytes and the original backup. If
	// restarting those same bytes fails on retry, there is no new edit to undo.
	write(backup, initial, 0o600)
	write(requireMeta, initial, 0o600)
	write(filepath.Join(dir, "pid"), "0\n", 0o600)
	for _, path := range attemptFiles {
		write(path, initial, 0o600)
	}
	otherChange := attemptFiles[0] + "-other"
	write(otherChange, "other change's staged settings", 0o600)
	apply, close = prepare("host", role, access)
	if err := apply(ctx); err == nil || err.Error() != "node_recovery_restart_failed" {
		t.Fatalf("interrupted identical edit returned %v", err)
	}
	close()
	if read(meta) != installedRaw || read(backup) != initial || strings.TrimSpace(read(filepath.Join(dir, "pid"))) != "0" {
		t.Fatal("no-write retry changed live metadata, discarded the cancellation backup, or unexpectedly started")
	}
	assertClean()
	if read(otherChange) != "other change's staged settings" {
		t.Fatal("retry removed files belonging to another change")
	}
	if err := os.Remove(requireMeta); err != nil {
		t.Fatal(err)
	}
	apply, close = prepare("host", role, access)
	if err := apply(ctx); err != nil {
		t.Fatal(err)
	}
	close()
	absent(backup)
	assertClean()

	restored := &agentv1.SubHostAccess{Domain: access.Domain, Hosts: []*agentv1.BridgeDial{{EntryNodeId: "old", Host: "old.example.com", Port: 443}}}
	write(requireMeta, read(meta), 0o600)
	apply, close = prepare("agent", nil, restored)
	if err := apply(ctx); err == nil || err.Error() != "node_recovery_restart_failed" {
		t.Fatalf("access-only failure returned %v", err)
	}
	close()
	absent(backup)
	assertClean()
	if err := os.Remove(requireMeta); err != nil {
		t.Fatal(err)
	}
	apply, close = prepare("agent", nil, restored)
	if err := apply(ctx); err != nil {
		t.Fatal(err)
	}
	close()
	if got := read(meta); !strings.Contains(got, `"sub_host":`) || !strings.Contains(got, `"host":"old.example.com"`) || strings.Contains(got, `"move_receipt"`) {
		t.Fatal("access-only recovery changed the role or failed to replace the routes")
	}
	beforeCancel := read(meta)
	write(requireMeta, beforeCancel, 0o600)
	apply, close = prepare("cancel", &agentv1.SubHostRole{Path: role.Path}, restored)
	if err := apply(ctx); err == nil || err.Error() != "node_recovery_restart_failed" {
		t.Fatalf("cancellation restart failure returned %v", err)
	}
	close()
	if read(meta) != beforeCancel || read(backup) != beforeCancel {
		t.Fatal("failed cancellation did not restore its immediate edit and retain the business backup")
	}
	assertClean()
	if err := os.Remove(requireMeta); err != nil {
		t.Fatal(err)
	}
	apply, close = prepare("cancel", &agentv1.SubHostRole{Path: role.Path}, restored)
	if err := apply(ctx); err != nil {
		t.Fatal(err)
	}
	close()
	if got := read(meta); strings.Contains(got, `"sub_host":`) || !strings.Contains(got, `"host":"old.example.com"`) || !strings.Contains(got, `"large":18446744073709551615`) {
		t.Fatal("cancel did not clear exactly the prepared role")
	}
	absent(backup)
	// Interrupted cancellation may already have removed the role and route.
	// A no-write cleanup clears the leftover backup and attempt files.
	cancelled := read(meta)
	write(backup, beforeCancel, 0o600)
	for _, path := range attemptFiles {
		write(path, installedRaw, 0o600)
	}
	write(filepath.Join(dir, "pid"), "0\n", 0o600)
	apply, close = prepare("cancel", &agentv1.SubHostRole{Path: role.Path}, restored)
	if err := apply(ctx); err != nil {
		t.Fatal(err)
	}
	close()
	if read(meta) != cancelled || strings.TrimSpace(read(filepath.Join(dir, "pid"))) != "42" {
		t.Fatal("no-write cancellation changed metadata or did not resume the agent")
	}
	absent(backup)
	assertClean()
}

func recoveryTestCertificate(t *testing.T, nodeID string, now time.Time, serial int64) (identityPEM, certPEM string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: nodeID},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	var identity bytes.Buffer
	if err := pem.Encode(&identity, &pem.Block{Type: "EC PRIVATE KEY", Bytes: private}); err != nil {
		t.Fatal(err)
	}
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	identity.WriteString(certPEM)
	return identity.String(), certPEM
}

// Build a real stripped Go program so the format probe is tested against compiler-emitted metadata, not hand-written bytes.
func buildRecoveryExecutable(t *testing.T, out string) {
	t.Helper()
	root := t.TempDir()
	pkg := filepath.Join(root, "internal/node/agent")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path, source string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "go.mod"), "module github.com/mistgate/mistgate\n\ngo 1.25.0\n")
	write(filepath.Join(root, "main.go"), `package main
import (
  "fmt"
  "os"
  "path/filepath"
  "github.com/mistgate/mistgate/internal/node/agent"
)
func main() {
  version, err := os.ReadFile(filepath.Join(os.Getenv("TEST_RECOVERY_DIR"), "version"))
  if err != nil { panic(err) }
  agent.Use()
  fmt.Printf("mistgate-node %s\nbuilt 1796156970\nrelease key 0000000000000000\n", version)
}
`)
	write(filepath.Join(pkg, "agent.go"), `package agent
import "encoding/json"
type Agent struct {
  SubHostAccess string `+"`"+`json:"sub_host_access,omitempty"`+"`"+`
  ControlAgents string `+"`"+`json:"control_agents,omitempty"`+"`"+`
}
type stats struct {
  SubHostMoveReceipt string `+"`"+`protobuf:"bytes,17,opt,name=sub_host_move_receipt,json=subHostMoveReceipt,proto3" json:"sub_host_move_receipt,omitempty"`+"`"+`
}
//go:noinline
func (a *Agent) dialSubHostAccess() {
  if _, err := json.Marshal(a); err != nil { panic(err) }
  if _, err := json.Marshal(stats{}); err != nil { panic(err) }
}
func Use() { new(Agent).dialSubHostAccess() }
`)
	cmd := exec.CommandContext(t.Context(), filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", out, ".")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+runtime.GOARCH, "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build stripped agent fixture: %v\n%s", err, output)
	}
}
