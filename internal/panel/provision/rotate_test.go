//go:build !js

package provision

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
	"golang.org/x/crypto/ssh"
)

// rotateServer is a node's sshd that lets in the keys of its authorized_keys, which the panel's scripts read and write. Every
// login by key and every command is an event the test may act on.
type rotateServer struct {
	*fakeSSHD
	mu      sync.Mutex
	file    []byte
	down    bool
	refuse  string                          // a fingerprint that is refused though it is in the file
	always  string                          // a fingerprint that is let in though it is not in the file
	logins  []string                        // the fingerprints that were let in
	before  func(event string) error        // an error drops the event: the panel sees a broken connection
	after   func(event string)              // the event has happened, the panel does not have the answer yet
	written func(was, now []byte) (ok bool) // looks at every write
}

const (
	eventLogin = "login"
	eventRead  = "read"
	eventWrite = "write"
)

func newRotateServer(t *testing.T, file string) *rotateServer {
	d := &rotateServer{file: []byte(file)}
	d.fakeSSHD = newFakeSSHD(t, loginMethods{password: true, key: true}, func(command string, channel ssh.Channel) ([]byte, error) {
		event := eventRead
		if strings.Contains(command, "cur=none") {
			event = eventWrite
		}
		if err := d.event(event); err != nil {
			return nil, err
		}
		if d.after != nil {
			defer d.after(event)
		}
		if event == eventRead {
			d.mu.Lock()
			defer d.mu.Unlock()
			return append([]byte("sha256:"+authorizedKeysDigest(d.file)+"\n"), d.file...), nil
		}
		contents, err := io.ReadAll(channel)
		if err != nil {
			return nil, err
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		words := strings.Fields(command)
		if strings.Trim(words[len(words)-2], "'") != authorizedKeysDigest(d.file) {
			return nil, exitError(13)
		}
		if strings.Trim(words[len(words)-1], "'") != authorizedKeysDigest(contents) {
			return nil, exitError(15)
		}
		if d.written != nil && !d.written(d.file, contents) {
			return nil, errors.New("refused by the test")
		}
		d.file = contents
		return nil, nil
	})
	d.passwordCheck = func(string) bool { return false }
	d.keyCheck = func(key ssh.PublicKey) bool {
		if d.event(eventLogin) != nil {
			return false
		}
		fingerprint := ssh.FingerprintSHA256(key)
		d.mu.Lock()
		ok := fingerprint != d.refuse && (fingerprint == d.always || len(withoutKey(d.file, fingerprint)) != len(d.file))
		if ok {
			d.logins = append(d.logins, fingerprint)
		}
		d.mu.Unlock()
		if d.after != nil {
			d.after(eventLogin)
		}
		return ok
	}
	return d
}

type exitError int

func (e exitError) Error() string { return "exit " + strconv.Itoa(int(e)) }
func (e exitError) ExitCode() int { return int(e) }

func (d *rotateServer) event(name string) error {
	if d.before == nil {
		return nil
	}
	return d.before(name)
}

func (d *rotateServer) contents() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return string(d.file)
}

func (d *rotateServer) entered(fingerprint string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Contains(d.logins, fingerprint)
}

// rotateFleet is a panel with nodes whose servers hold its key, and a clock the test moves.
type rotateFleet struct {
	t       *testing.T
	st      *store.Store
	svc     *Service
	now     time.Time
	old     store.PanelSSHKey
	new     store.PanelSSHKey
	servers map[string]*rotateServer // by node name
	ports   map[string]*rotateServer
	mu      sync.Mutex
	dials   map[string]int
}

const ownerLine = "# the owner's\nssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIIsomebodyelse not-a-key\n"

func newRotateFleet(t *testing.T, names ...string) *rotateFleet {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &rotateFleet{t: t, st: st, now: time.Unix(1_800_000_000, 0).UTC(), servers: map[string]*rotateServer{}, ports: map[string]*rotateServer{}, dials: map[string]int{}}
	f.restart()
	if f.old, _, err = f.svc.ensurePanelSSHKey(ctx); err != nil {
		t.Fatal(err)
	}
	for i, name := range names {
		server := newRotateServer(t, ownerLine+f.old.PublicKey+"\n")
		port := 2200 + i
		f.servers[name], f.ports[strconv.Itoa(port)] = server, server
		if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, 'edge.example.com', 'active', 1)`, "nod_"+name, name); err != nil {
			t.Fatal(err)
		}
		if err := st.InsertNodeServerAccess(ctx, store.NodeServerAccess{NodeID: "nod_" + name, SSHHost: name + ".example.com", SSHPort: uint16(port),
			SSHUser: "root", HostFingerprint: server.fingerprint(), Password: []byte{}, PanelKeyFingerprint: f.old.Fingerprint, ConfiguredAt: f.now}); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// restart is a panel that starts on the same database.
func (f *rotateFleet) restart() {
	f.t.Helper()
	vlt, err := vault.New(make([]byte, vault.KeySize))
	if err != nil {
		f.t.Fatal(err)
	}
	client := NewClient()
	client.timeout = 2 * time.Second
	client.resolver = testResolver{netip.MustParseAddr("8.8.8.8")}
	client.dialer = testDialer(func(ctx context.Context, network, address string) (net.Conn, error) {
		_, port, _ := net.SplitHostPort(address)
		f.mu.Lock()
		f.dials[port]++
		f.mu.Unlock()
		server := f.ports[port]
		if server.down {
			return nil, errors.New("connection refused")
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.listener.Addr().String())
	})
	f.svc = &Service{st: f.st, vault: vlt, ssh: client, cfg: Config{
		Now: func() time.Time { return f.now }, StepUp: func(context.Context) error { return nil }, Log: slog.New(slog.DiscardHandler),
	}}
}

// live are the live nodes that have the old key.
func (f *rotateFleet) live() []string {
	f.t.Helper()
	all, err := f.st.NodeServerAccesses(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	var ids []string
	for _, a := range all {
		if !a.NodeRetired && a.PanelKeyFingerprint == f.old.Fingerprint {
			ids = append(ids, a.NodeID)
		}
	}
	return ids
}

func (f *rotateFleet) start() {
	f.t.Helper()
	next, err := f.svc.newPanelSSHKey()
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.st.StartPanelKeyRotation(context.Background(), f.old.Fingerprint, f.live(), next, "adm_owner", f.now); err != nil {
		f.t.Fatal(err)
	}
	f.new = next
}

// run does everything that can be done at this moment of the clock.
func (f *rotateFleet) run() {
	f.t.Helper()
	for range 50 {
		ran, err := f.svc.rotateNext(context.Background())
		if err != nil {
			f.t.Fatal(err)
		}
		if !ran {
			return
		}
	}
	f.t.Fatal("the replacement does not come to rest")
}

func (f *rotateFleet) rotation() store.PanelKeyRotation {
	f.t.Helper()
	r, err := f.st.PanelKeyRotation(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// states are "state" or "state code" by node name.
func (f *rotateFleet) states() map[string]string {
	f.t.Helper()
	nodes, err := f.st.PanelKeyRotationNodes(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]string{}
	for _, n := range nodes {
		out[n.NodeName] = strings.TrimSpace(n.State + " " + n.ErrorCode)
	}
	return out
}

func (f *rotateFleet) wantStates(want map[string]string) {
	f.t.Helper()
	if got := f.states(); !reflect.DeepEqual(got, want) {
		f.t.Fatalf("nodes = %v, want %v", got, want)
	}
}

func (f *rotateFleet) recorded(name string) string {
	f.t.Helper()
	access, err := f.st.NodeServerAccess(context.Background(), "nod_"+name)
	if err != nil {
		f.t.Fatal(err)
	}
	return access.PanelKeyFingerprint
}

func (f *rotateFleet) wantFinished(names ...string) {
	f.t.Helper()
	if r := f.rotation(); r.Active() || len(r.OldKey.PrivateKey) != 0 {
		f.t.Fatalf("the replacement is not finished: %v", f.states())
	}
	for _, name := range names {
		if got, want := f.servers[name].contents(), ownerLine+f.new.PublicKey+"\n"; got != want {
			f.t.Errorf("%s has the file\n%s\nwant\n%s", name, got, want)
		}
		if got := f.recorded(name); got != f.new.Fingerprint {
			f.t.Errorf("%s is recorded with the key %s, want the new one", name, got)
		}
	}
}

func TestRotateReplacesTheKeyOnEveryNode(t *testing.T) {
	f := newRotateFleet(t, "de1", "nl1")
	f.start()
	f.run()
	f.wantStates(map[string]string{"de1": "done", "nl1": "done"})
	f.wantFinished("de1", "nl1")
	rows, err := f.st.R.QueryContext(context.Background(), `SELECT actor, action, params FROM audit ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var actor, action, params string
		if err := rows.Scan(&actor, &action, &params); err != nil {
			t.Fatal(err)
		}
		if actor != "adm_owner" || !strings.Contains(params, f.new.Fingerprint) || strings.Contains(params, "AAAA") {
			t.Errorf("audit row %s of %s: %s", action, actor, params)
		}
		if strings.HasPrefix(action, "node.") && !strings.Contains(params, `"node":"`) {
			t.Errorf("audit row %s does not name the node: %s", action, params)
		}
		actions = append(actions, action)
	}
	if want := []string{"node.ssh_key_replace", "node.ssh_key_replace", "panel.ssh_key_rotate_finish"}; !reflect.DeepEqual(actions, want) {
		t.Errorf("audit = %v, want %v", actions, want)
	}
}

func TestRotateKeepsTheOldKeyWhenTheNewOneIsRefused(t *testing.T) {
	f := newRotateFleet(t, "de1")
	f.start()
	server := f.servers["de1"]
	was := server.contents()
	server.refuse = f.new.Fingerprint
	f.run()
	f.wantStates(map[string]string{"de1": "waiting ssh_panel_key_not_accepted"})
	if got := server.contents(); got != was {
		t.Fatalf("the file was not put back:\n%s", got)
	}
	if f.recorded("de1") != f.old.Fingerprint || len(f.rotation().OldKey.PrivateKey) == 0 {
		t.Fatal("the old key was given up")
	}
}

// The new key opened the server, and stops doing so once the file without the old key is in place: both keys come back.
func TestRotatePutsTheOldKeyBackWhenTheServerRefusesTheFileWithoutIt(t *testing.T) {
	f := newRotateFleet(t, "de1")
	f.start()
	server := f.servers["de1"]
	server.written = func(_, now []byte) bool {
		// the server's lock is held
		server.refuse = ""
		if len(withoutKey(now, f.old.Fingerprint)) == len(now) {
			server.refuse = f.new.Fingerprint
		}
		return true
	}
	f.run()
	f.wantStates(map[string]string{"de1": "cleaning ssh_panel_key_not_accepted"})
	for _, key := range []store.PanelSSHKey{f.old, f.new} {
		if !strings.Contains(server.contents(), key.PublicKey) {
			t.Fatalf("a key is gone:\n%s", server.contents())
		}
	}
	server.written = nil
	f.now = f.now.Add(time.Hour)
	f.run()
	f.wantFinished("de1")
}

// The panel stops at each moment of the work, before the server did something and after it did but before the panel heard of it. At
// no moment may the server be left without a key that was proven, and the next start finishes with the same new key.
func TestRotateSurvivesAStopAtEveryStep(t *testing.T) {
	stopped := 0
	for step := 1; ; step++ {
		reached := false
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("step %d late %t", step, late), func(t *testing.T) {
				f := newRotateFleet(t, "de1")
				f.start()
				server := f.servers["de1"]
				ctx, stop := context.WithCancel(context.Background())
				defer stop()
				events := 0
				check := func(string) {
					if f.recorded("de1") == f.new.Fingerprint && !server.entered(f.new.Fingerprint) {
						t.Error("the new key is recorded before it opened the server")
					}
				}
				server.written = func(_, now []byte) bool {
					// the server's lock is held
					oldIn := len(withoutKey(now, f.old.Fingerprint)) != len(now)
					if !oldIn && !slices.Contains(server.logins, f.new.Fingerprint) {
						t.Error("the old key is removed before the new one opened the server")
					}
					return true
				}
				server.before = func(event string) error {
					check(event)
					if events++; events == step && !late {
						reached = true
						stop()
						return errors.New("stopped")
					}
					return nil
				}
				server.after = func(event string) {
					if events == step && late {
						reached = true
						stop()
					}
				}
				if _, err := f.svc.rotateNext(ctx); err != nil && ctx.Err() == nil {
					t.Fatal(err)
				}
				server.before, server.after = func(event string) error { check(event); return nil }, nil
				if key, err := f.st.PanelSSHKey(context.Background()); err != nil || key.Fingerprint != f.new.Fingerprint {
					t.Fatalf("the panel's key after the stop = %v, %v", key.Fingerprint, err)
				}
				f.restart()
				f.run()
				f.wantFinished("de1")
			})
		}
		if !reached {
			break
		}
		stopped++
	}
	if stopped < 8 {
		t.Fatalf("only %d moments were tried", stopped)
	}
}

func TestRotateWaitsForAnUnreachableNodeWithoutHoldingTheOthers(t *testing.T) {
	f := newRotateFleet(t, "de1", "nl1")
	f.start()
	f.servers["de1"].down = true
	f.run()
	f.wantStates(map[string]string{"de1": "waiting ssh_connection_failed", "nl1": "done"})
	if r := f.rotation(); !r.Active() || len(r.OldKey.PrivateKey) == 0 {
		t.Fatal("the old key was erased while a node waits")
	}
	// The time between the attempts grows to an hour: 10, 20, ... 60, 60 minutes.
	var waits []time.Duration
	for range 7 {
		nodes, err := f.st.PanelKeyRotationNodes(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		waits = append(waits, nodes[0].NextAt.Sub(f.now))
		dialled := f.dials["2200"]
		f.now = nodes[0].NextAt.Add(-time.Second)
		f.run()
		if f.dials["2200"] != dialled {
			t.Fatal("the node was tried too early")
		}
		f.now = nodes[0].NextAt
		f.run()
		if f.dials["2200"] == dialled {
			t.Fatal("the node was not tried again")
		}
	}
	m := time.Minute
	if want := []time.Duration{10 * m, 20 * m, 30 * m, 40 * m, 50 * m, 60 * m, 60 * m}; !reflect.DeepEqual(waits, want) {
		t.Fatalf("waits = %v, want %v", waits, want)
	}
	f.servers["de1"].down = false
	f.now = f.now.Add(time.Hour)
	f.run()
	f.wantFinished("de1", "nl1")
}

// A connection that breaks while the new key is being proven says nothing about the key: both stay until the next attempt.
func TestRotateKeepsBothKeysWhenTheProofBreaksOff(t *testing.T) {
	f := newRotateFleet(t, "de1")
	f.start()
	server := f.servers["de1"]
	server.after = func(event string) { server.down = event == eventWrite }
	f.run()
	f.wantStates(map[string]string{"de1": "waiting ssh_connection_failed"})
	for _, key := range []store.PanelSSHKey{f.old, f.new} {
		if !strings.Contains(server.contents(), key.PublicKey) {
			t.Fatalf("a key is gone:\n%s", server.contents())
		}
	}
	server.after, server.down = nil, false
	f.now = f.now.Add(time.Hour)
	f.run()
	f.wantFinished("de1")
}

func TestRotateDoesNotOverwriteAnEditOfTheOwner(t *testing.T) {
	f := newRotateFleet(t, "de1")
	f.start()
	server := f.servers["de1"]
	const line = "# added meanwhile\n"
	server.before = func(event string) error {
		if event == eventWrite {
			server.before = nil
			server.mu.Lock()
			server.file = append(server.file, line...)
			server.mu.Unlock()
		}
		return nil
	}
	f.run()
	f.wantStates(map[string]string{"de1": "waiting authorized_keys_changed"})
	f.now = f.now.Add(time.Hour)
	f.run()
	if got, want := server.contents(), ownerLine+f.new.PublicKey+"\n"+line; got != want {
		t.Fatalf("file =\n%s\nwant\n%s", got, want)
	}
	if f.rotation().Active() {
		t.Fatal("not finished")
	}
}

// A panel that was just updated may be put back with its data from before: until that is over, no node gets a key.
func TestRotateWaitsAfterAStart(t *testing.T) {
	f := newRotateFleet(t, "de1")
	stopped, stop := context.WithCancel(context.Background())
	stop()
	_ = f.svc.Run(stopped)
	f.start()
	f.now = f.now.Add(rotateSettle - time.Second)
	f.run()
	f.wantStates(map[string]string{"de1": "waiting"})
	if f.dials["2200"] != 0 {
		t.Fatal("the panel went to the node at once")
	}
	f.now = f.now.Add(time.Second)
	f.run()
	f.wantFinished("de1")
}

// Another tool wrote the file anew between the login with the new key and the removal of the old one.
func TestRotateKeepsTheOldKeyWhenTheNewOneIsGone(t *testing.T) {
	f := newRotateFleet(t, "de1")
	f.start()
	d, once := f.servers["de1"], false
	d.after = func(event string) {
		if event == eventLogin && !once && d.entered(f.new.Fingerprint) {
			once = true
			d.mu.Lock()
			d.file = []byte(ownerLine + f.old.PublicKey + "\n")
			d.mu.Unlock()
		}
	}
	f.run()
	f.wantStates(map[string]string{"de1": "waiting authorized_keys_changed"})
	if got := d.contents(); got != ownerLine+f.old.PublicKey+"\n" {
		t.Fatalf("the file is\n%s", got)
	}
	f.now = f.now.Add(rotateRetryMax)
	f.run()
	f.wantFinished("de1")
}

func TestRotateNeverConnectsToARetiredNode(t *testing.T) {
	f := newRotateFleet(t, "de1", "nl1")
	f.start()
	retire := func(name string) {
		if _, err := f.st.W.ExecContext(context.Background(), `UPDATE node SET state = 'retired' WHERE name = ?`, name); err != nil {
			t.Error(err)
		}
	}
	retire("de1")
	// nl1 is retired while the panel is on it: nothing is recorded, and the old key stays there
	server := f.servers["nl1"]
	server.after = func(event string) {
		if event == eventWrite {
			retire("nl1")
		}
	}
	f.run()
	if f.dials["2200"] != 0 {
		t.Fatalf("%d connections to a retired node", f.dials["2200"])
	}
	if f.recorded("nl1") != f.old.Fingerprint || !strings.Contains(server.contents(), f.old.PublicKey) {
		t.Fatal("the replacement went on on a node that was retired meanwhile")
	}
	if r := f.rotation(); r.Active() || len(r.OldKey.PrivateKey) != 0 {
		t.Fatal("retired nodes hold the old key")
	}
}

func TestRotateSaysThatTheOldKeyStillOpensTheServer(t *testing.T) {
	f := newRotateFleet(t, "de1")
	f.start()
	f.servers["de1"].always = f.old.Fingerprint // another file or an AuthorizedKeysCommand of the server
	f.run()
	f.wantStates(map[string]string{"de1": "cleaning panel_ssh_key_old_still_accepted"})
	if !f.rotation().Active() {
		t.Fatal("finished with the old key accepted")
	}
}

func TestRotateIsHeldAfterARestore(t *testing.T) {
	f := newRotateFleet(t, "de1")
	f.start()
	if err := f.st.HoldRestoredWork(context.Background(), f.now); err != nil {
		t.Fatal(err)
	}
	f.run()
	if f.dials["2200"] != 0 {
		t.Fatal("a held replacement connected to a node")
	}
	// The node was finished after the copy was made: it has the new key only.
	f.servers["de1"].file = []byte(ownerLine + f.new.PublicKey + "\n")
	if err := f.st.ResumePanelKeyRotation(context.Background(), f.old.Fingerprint); err != nil {
		t.Fatal(err)
	}
	f.run()
	f.wantFinished("de1")
}

func TestDialAccessTriesTheOtherKeyOnlyAfterARefusal(t *testing.T) {
	f := newRotateFleet(t, "de1")
	f.start()
	server := f.servers["de1"]
	access, err := f.st.NodeServerAccess(context.Background(), "nod_de1")
	if err != nil {
		t.Fatal(err)
	}
	dial := func() error {
		conn, _, err := f.svc.dialAccess(context.Background(), access)
		if err == nil {
			conn.Close()
		}
		return err
	}
	if err := dial(); err != nil || server.keyAttemptCount() == 0 || !reflect.DeepEqual(server.logins, []string{f.old.Fingerprint}) {
		t.Fatalf("login with the recorded old key: %v, let in %v", err, server.logins)
	}
	server.file, server.logins = []byte(f.new.PublicKey+"\n"), nil
	if err := dial(); err != nil || !reflect.DeepEqual(server.logins, []string{f.new.Fingerprint}) {
		t.Fatalf("login with the other key: %v, let in %v", err, server.logins)
	}
	server.down, f.dials["2200"] = true, 0
	if err := dial(); err == nil || errors.Is(err, ErrAuthRejected) || f.dials["2200"] != 1 {
		t.Fatalf("an unreachable server: %v after %d connections, want one", err, f.dials["2200"])
	}
	server.down = false
	access.HostFingerprint = "SHA256:" + strings.Repeat("A", 43)
	attempts := server.keyAttemptCount()
	if err := dial(); !errors.Is(err, ErrHostKey) || server.keyAttemptCount() != attempts {
		t.Fatalf("another host key: %v, %d keys offered", err, server.keyAttemptCount()-attempts)
	}
}

func TestSuccessorKeepsEveryOtherByte(t *testing.T) {
	line := func() (string, string) {
		public, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		key, err := ssh.NewPublicKey(public)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), ssh.FingerprintSHA256(key)
	}
	old, oldFingerprint := line()
	next, _ := line()
	other, _ := line()
	tab := strings.Replace(old, " ", " \t ", 1)
	for name, file := range map[string]string{
		"plain":                 old + " mistgate-panel\n",
		"no comment":            old + "\n",
		"no last newline":       other + "\n" + old + " c",
		"options":               `from="198.51.100.7,2001:db8::/32",no-pty ` + old + " mistgate-panel\n",
		"blanks in quotes":      `command="echo \"a b\" ssh-ed25519",restrict ` + old + " c\n",
		"key in the options":    `environment="K=` + old + `" ` + old + " c\n",
		"key in the comment":    old + " was " + old + "\n",
		"crlf":                  other + "\r\n" + `no-pty ` + old + " c\r\n",
		"indent and tabs":       " \t" + `no-pty` + "\t " + tab + "\tc  d \n",
		"two lines, comments":   "# " + old + "\n" + old + " a\n\n" + `from="198.51.100.7" ` + old + " b\n" + other + "\n",
		"somebody else's lines": "garbage\n" + other + " x\n\xff\xfe\n" + old + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			both, err := withSuccessor([]byte(file), oldFingerprint, next+" mistgate-panel")
			if err != nil {
				t.Fatal(err)
			}
			if left := withoutKey(both, oldFingerprint); len(both) <= len(file) || bytes.Contains(left, []byte("\n\n\n")) {
				t.Fatalf("both = %q", both)
			}
			// Without the old lines the file is the same with the new key in the key's place.
			want := ""
			for l := range strings.Lines(file) {
				if _, ok := parseAuthorizedKeyLine([]byte(l)); ok && len(withoutKey([]byte(l), oldFingerprint)) == 0 {
					was, is := strings.Fields(old)[1], strings.Fields(next)[1]
					at := strings.Index(l, was)
					if name == "key in the options" {
						at = strings.LastIndex(l, was)
					}
					l = l[:at] + is + l[at+len(was):]
				}
				want += l
			}
			if got := string(withoutKey(both, oldFingerprint)); got != want {
				t.Fatalf("got  %q\nwant %q", got, want)
			}
			again, err := withSuccessor(both, oldFingerprint, next)
			if err != nil || !bytes.Equal(again, both) {
				t.Fatalf("a second time: %q, %v", again, err)
			}
		})
	}
	if got, err := withSuccessor([]byte(other), oldFingerprint, next); err != nil || string(got) != other+"\n"+next+"\n" {
		t.Fatalf("a file without the old key: %q, %v", got, err)
	}
}

func (f *rotateFleet) owner() context.Context {
	return auth.WithAdmin(context.Background(), store.Admin{ID: "adm_owner", Role: "owner"})
}

func wantCode(t *testing.T, what string, err error, code string) {
	t.Helper()
	var e *connect.Error
	if !errors.As(err, &e) || e.Message() != code {
		t.Fatalf("%s: %v, want %s", what, err, code)
	}
}

func TestRotationCallsStartRetryAndFinish(t *testing.T) {
	f := newRotateFleet(t, "de1", "nl1", "us1")
	if _, err := f.st.W.ExecContext(context.Background(), `UPDATE node SET state = 'retired' WHERE name = 'us1'`); err != nil {
		t.Fatal(err)
	}
	ctx := f.owner()
	get := func() *adminv1.PanelSSHKeyRotation {
		t.Helper()
		got, err := f.svc.GetPanelSSHKeyRotation(ctx, connect.NewRequest(&adminv1.GetPanelSSHKeyRotationRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return got.Msg.Rotation
	}
	if r := get(); r.State != "none" || r.Fingerprint != f.old.Fingerprint || len(r.Nodes) != 0 {
		t.Fatalf("before = %v", r)
	}
	nodes := f.live()
	start := func(confirm bool, fingerprint string) (*adminv1.PanelSSHKeyRotation, error) {
		got, err := f.svc.StartPanelSSHKeyRotation(ctx, connect.NewRequest(&adminv1.StartPanelSSHKeyRotationRequest{Confirm: confirm, Fingerprint: fingerprint, NodeIds: nodes}))
		if err != nil {
			return nil, err
		}
		return got.Msg.Rotation, nil
	}
	retry := func(old string) error {
		_, err := f.svc.RetryPanelSSHKeyRotation(ctx, connect.NewRequest(&adminv1.RetryPanelSSHKeyRotationRequest{Confirm: true, OldFingerprint: old}))
		return err
	}
	finish := func(ids ...string) (*adminv1.PanelSSHKeyRotation, error) {
		got, err := f.svc.FinishPanelSSHKeyRotation(ctx, connect.NewRequest(&adminv1.FinishPanelSSHKeyRotationRequest{Confirm: true, OldFingerprint: f.old.Fingerprint, NodeIds: ids}))
		if err != nil {
			return nil, err
		}
		return got.Msg.Rotation, nil
	}
	if _, err := start(false, f.old.Fingerprint); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("start without confirmation: %v", err)
	}
	other := "SHA256:" + strings.Repeat("A", 43)
	_, err := start(true, other)
	wantCode(t, "start for another key", err, "panel_ssh_key_changed")
	wantCode(t, "retry before the start", retry(f.old.Fingerprint), "panel_ssh_key_changed")

	nodes = nodes[:1]
	_, err = start(true, f.old.Fingerprint)
	wantCode(t, "start for fewer nodes than have the key", err, "panel_ssh_key_rotation_changed")
	nodes = f.live()

	first, err := start(true, f.old.Fingerprint)
	if err != nil || first.State != "running" || first.OldFingerprint != f.old.Fingerprint || first.Fingerprint == f.old.Fingerprint || len(first.Nodes) != 3 {
		t.Fatalf("start = %v, %v", first, err)
	}
	again, err := start(true, f.old.Fingerprint)
	if err != nil || again.Fingerprint != first.Fingerprint {
		t.Fatalf("the same start again = %v, %v: a second new key?", again, err)
	}
	_, err = start(true, first.Fingerprint)
	wantCode(t, "start of a second replacement", err, "panel_ssh_key_rotation_active")
	if f.new, err = f.st.PanelSSHKey(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = finish("nod_de1", "nod_nl1")
	wantCode(t, "finish before the first attempt", err, "panel_ssh_key_rotation_running")

	f.servers["de1"].down = true
	f.run()
	_, err = finish("nod_de1", "nod_nl1")
	wantCode(t, "finish with a node that is done", err, "panel_ssh_key_rotation_changed")
	if n := get().Nodes; n[0].State != "waiting" || n[0].ErrorCode != "ssh_connection_failed" || n[0].Attempts != 1 || n[0].NextUnix != f.now.Add(rotateRetry).Unix() ||
		n[1].State != "done" || n[2].State != "retired" {
		t.Fatalf("nodes = %v", n)
	}
	dialled := f.dials["2200"]
	if err := retry(f.old.Fingerprint); err != nil {
		t.Fatal(err)
	}
	if f.run(); f.dials["2200"] == dialled {
		t.Fatal("the retry did not try the node now")
	}
	last, err := finish("nod_de1")
	if err != nil || last.State != "finished" || last.Nodes[0].State != "lost" || last.FinishedUnix != f.now.Unix() {
		t.Fatalf("finish = %v, %v", last, err)
	}
	f.wantFinished("nl1")

	// de1 has the old key only. The owner puts the new one there by hand; the panel gets back in and forgets the loss.
	lost := func() map[string]bool {
		t.Helper()
		list, err := f.svc.ListNodeServerAccess(ctx, connect.NewRequest(&adminv1.ListNodeServerAccessRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, a := range list.Msg.Access {
			out[a.NodeName] = a.PanelKeyLost
		}
		return out
	}
	if got, want := lost(), map[string]bool{"de1": true, "nl1": false, "us1": true}; !reflect.DeepEqual(got, want) {
		t.Fatalf("lost = %v, want %v", got, want)
	}
	server := f.servers["de1"]
	server.down = false
	add := &adminv1.AddNodeServerKeyRequest{NodeId: "nod_de1", PanelKey: true, Confirm: true}
	if _, err := f.svc.AddNodeServerKey(ctx, connect.NewRequest(add)); err == nil {
		t.Fatal("the panel got in with a key it does not have")
	}
	server.file = append(server.file, f.new.PublicKey+"\n"...)
	if _, err := f.svc.AddNodeServerKey(ctx, connect.NewRequest(add)); err != nil {
		t.Fatal(err)
	}
	if lost()["de1"] || f.recorded("de1") != f.new.Fingerprint {
		t.Fatal("the access is still marked lost")
	}
}

func TestRotationCallsNeedTheStepUp(t *testing.T) {
	f := newRotateFleet(t, "de1")
	refused := errors.New("step-up")
	f.svc.cfg.StepUp = func(context.Context) error { return refused }
	_, start := f.svc.StartPanelSSHKeyRotation(f.owner(), connect.NewRequest(&adminv1.StartPanelSSHKeyRotationRequest{Confirm: true, Fingerprint: f.old.Fingerprint}))
	_, retry := f.svc.RetryPanelSSHKeyRotation(f.owner(), connect.NewRequest(&adminv1.RetryPanelSSHKeyRotationRequest{Confirm: true, OldFingerprint: f.old.Fingerprint}))
	_, finish := f.svc.FinishPanelSSHKeyRotation(f.owner(), connect.NewRequest(&adminv1.FinishPanelSSHKeyRotationRequest{Confirm: true, OldFingerprint: f.old.Fingerprint}))
	for what, err := range map[string]error{"start": start, "retry": retry, "finish": finish} {
		if !errors.Is(err, refused) {
			t.Errorf("%s without the step-up: %v", what, err)
		}
	}
	if _, err := f.st.PanelKeyRotation(context.Background()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a replacement was started: %v", err)
	}
}

// While the panel replaces its key on a node, nobody else adds or removes one of the two there; other keys are the owner's as ever.
func TestPanelKeysAreHeldOnANodeDuringTheReplacement(t *testing.T) {
	f := newRotateFleet(t, "de1")
	f.start()
	ctx, server := f.owner(), f.servers["de1"]
	server.file = append(server.file, f.new.PublicKey+"\n"...)
	was := server.contents()
	add := func(req *adminv1.AddNodeServerKeyRequest) error {
		req.NodeId, req.Confirm = "nod_de1", true
		_, err := f.svc.AddNodeServerKey(ctx, connect.NewRequest(req))
		return err
	}
	remove := func(fingerprint string) error {
		_, err := f.svc.RemoveNodeServerKey(ctx, connect.NewRequest(&adminv1.RemoveNodeServerKeyRequest{NodeId: "nod_de1", Fingerprint: fingerprint, Confirm: true, ConfirmPanelKey: true}))
		return err
	}
	const active = "panel_ssh_key_rotation_active"
	wantCode(t, "add the panel's key", add(&adminv1.AddNodeServerKeyRequest{PanelKey: true}), active)
	wantCode(t, "add the old key as text", add(&adminv1.AddNodeServerKeyRequest{PublicKey: f.old.PublicKey}), active)
	wantCode(t, "remove the old key", remove(f.old.Fingerprint), active)
	wantCode(t, "remove the new key", remove(f.new.Fingerprint), active)
	if server.contents() != was {
		t.Fatal("the file changed")
	}
	list, err := f.svc.ListNodeServerKeys(ctx, connect.NewRequest(&adminv1.ListNodeServerKeysRequest{NodeId: "nod_de1"}))
	if err != nil || len(list.Msg.Keys) != 2 || !list.Msg.Keys[0].PanelKey || !list.Msg.Keys[1].PanelKey {
		t.Fatalf("keys = %v, %v: both are the panel's", list, err)
	}
	own, err := f.svc.newPanelSSHKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := add(&adminv1.AddNodeServerKeyRequest{PublicKey: own.PublicKey}); err != nil {
		t.Fatal(err)
	}
	if err := remove(own.Fingerprint); err != nil || server.contents() != was {
		t.Fatalf("a key of the owner's: %v", err)
	}
	f.run()
	f.wantFinished("de1")
}
