//go:build linux

package provision

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// openSSH is a real sshd of this test alone: its own port on 127.0.0.1, its own host key and a home directory of its own, so the
// login's own ~/.ssh is never read or written. Passwords are off.
type openSSH struct {
	t                 *testing.T
	address, home     string
	config, log       string
	login, hostKeySum string
	cmd               *exec.Cmd
}

func newOpenSSH(t *testing.T) *openSSH {
	t.Helper()
	const binary = "/usr/sbin/sshd"
	if _, err := os.Stat(binary); err != nil {
		if os.Getenv("GITHUB_ACTIONS") != "" {
			t.Fatal("no openssh-server here: the replacement of the panel's key would go untested against a real one")
		}
		t.Skip("needs openssh-server")
	}
	if os.Getuid() == 0 {
		if _, err := os.Stat("/run/sshd"); err != nil {
			t.Skip("sshd of root needs /run/sshd: run the test as an ordinary user")
		}
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	d := &openSSH{t: t, address: free.Addr().String(), home: filepath.Join(dir, "home"), config: filepath.Join(dir, "sshd_config"), log: filepath.Join(dir, "sshd.log"), login: me.Username}
	free.Close()
	if err := os.MkdirAll(filepath.Join(d.home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	hostKey := filepath.Join(dir, "host")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", hostKey).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	public, err := os.ReadFile(hostKey + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey(public)
	if err != nil {
		t.Fatal(err)
	}
	d.hostKeySum = ssh.FingerprintSHA256(key)
	config := strings.Join([]string{"ListenAddress " + d.address, "HostKey " + hostKey, "PidFile none", "AuthorizedKeysFile " + d.file(), "PasswordAuthentication no",
		"KbdInteractiveAuthentication no", "UsePAM no", "PermitRootLogin yes", "StrictModes no", "SetEnv HOME=" + d.home, "LogLevel VERBOSE", ""}, "\n")
	if err := os.WriteFile(d.config, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if d.cmd != nil {
			d.stop()
		}
		if t.Failed() {
			log, _ := os.ReadFile(d.log)
			t.Logf("sshd:\n%s", log)
		}
	})
	d.start()
	return d
}

func (d *openSSH) file() string { return filepath.Join(d.home, ".ssh", "authorized_keys") }

func (d *openSSH) start() {
	d.t.Helper()
	d.cmd = exec.Command("/usr/sbin/sshd", "-D", "-f", d.config, "-E", d.log)
	if err := d.cmd.Start(); err != nil {
		d.t.Fatal(err)
	}
	for range 100 {
		if conn, err := net.Dial("tcp", d.address); err == nil {
			conn.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	d.t.Fatal("sshd does not listen")
}

func (d *openSSH) stop() {
	_ = d.cmd.Process.Kill()
	_ = d.cmd.Wait()
	d.cmd = nil
}

func (d *openSSH) write(contents string) {
	d.t.Helper()
	if err := os.WriteFile(d.file(), []byte(contents), 0o600); err != nil {
		d.t.Fatal(err)
	}
}

func (d *openSSH) want(contents string) {
	d.t.Helper()
	got, err := os.ReadFile(d.file())
	if err != nil {
		d.t.Fatal(err)
	}
	if !bytes.Equal(got, []byte(contents)) {
		d.t.Fatalf("authorized_keys is\n%q\nwant\n%q", got, contents)
	}
}

// logins are the keys that were tried, in order, as "Accepted SHA256:..." or "Failed SHA256:...".
func (d *openSSH) logins() []string {
	d.t.Helper()
	log, err := os.ReadFile(d.log)
	if err != nil {
		d.t.Fatal(err)
	}
	var out []string
	for _, m := range regexp.MustCompile(`(Accepted|Failed) publickey for .* (SHA256:\S+)`).FindAllStringSubmatch(string(log), -1) {
		out = append(out, m[1]+" "+m[2])
	}
	return out
}

func TestRotateAgainstRealOpenSSH(t *testing.T) {
	sshd := newOpenSSH(t)
	f := newRotateFleet(t, "de1")
	if _, err := f.st.W.ExecContext(context.Background(), `UPDATE node_server_access SET ssh_username = ?, host_fingerprint = ? WHERE node_id = 'nod_de1'`, sshd.login, sshd.hostKeySum); err != nil {
		t.Fatal(err)
	}
	client := NewClient()
	client.resolver = testResolver{netip.MustParseAddr("8.8.8.8")}
	client.dialer = testDialer(func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, sshd.address)
	})
	f.svc.ssh = client

	// the owner's file: comments, a blank line, a line with blanks at its end, options on the panel's key, no newline at the end
	before, options := "# kept by hand\n\nssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIIsomebodyelse not-a-key  \n", `from="127.0.0.1,::1",no-agent-forwarding,environment="A=b c" `
	sshd.write(before + options + f.old.PublicKey)

	f.start()
	f.run()
	f.wantStates(map[string]string{"de1": "done"})
	if f.rotation().Active() {
		t.Fatal("the replacement is not finished")
	}
	sshd.want(before + options + f.new.PublicKey)
	// in with the old key; the new one proven; the new one still good after the removal; the old one refused
	if got, want := sshd.logins(), []string{"Accepted " + f.old.Fingerprint, "Accepted " + f.new.Fingerprint, "Accepted " + f.new.Fingerprint, "Failed " + f.old.Fingerprint}; !slices.Equal(got, want) {
		t.Fatalf("logins at sshd = %q, want %q", got, want)
	}

	// Once more with the server out of reach: its key stays, and the panel gets through later.
	f.old = f.new
	sshd.stop()
	f.start()
	f.run()
	if state := f.states()["de1"]; !strings.HasPrefix(state, "waiting ssh_") {
		t.Fatalf("de1 is %q, want it waiting", state)
	}
	sshd.want(before + options + f.old.PublicKey)
	sshd.start()
	f.now = f.now.Add(time.Hour)
	f.run()
	f.wantStates(map[string]string{"de1": "done"})
	sshd.want(before + options + f.new.PublicKey)
}
