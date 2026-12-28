//go:build !js

package store

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
)

var rotationNow = time.Unix(1_800_000_000, 0).UTC()

func rotationKey(name string) PanelSSHKey {
	return PanelSSHKey{PrivateKey: []byte(name + " sealed"), PublicKey: name + " public", Fingerprint: "SHA256:" + name, CreatedAt: rotationNow}
}

// rotationStore has the key "old" and three nodes with it: de1, nl1 and the retired us1. fi1 has a password only.
func rotationStore(t *testing.T) *Store {
	t.Helper()
	st, ctx := openTemp(t), context.Background()
	if _, err := st.CreatePanelSSHKeyIfAbsent(ctx, rotationKey("old")); err != nil {
		t.Fatal(err)
	}
	for _, n := range []struct{ name, key string }{{"de1", "SHA256:old"}, {"nl1", "SHA256:old"}, {"us1", "SHA256:old"}, {"fi1", ""}} {
		if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, 'edge.example.com', 'active', 1)`, "nod_"+n.name, n.name); err != nil {
			t.Fatal(err)
		}
		if err := st.InsertNodeServerAccess(ctx, NodeServerAccess{NodeID: "nod_" + n.name, SSHHost: n.name + ".example.com", SSHPort: 22, SSHUser: "root",
			HostFingerprint: "SHA256:host", Password: []byte{}, PanelKeyFingerprint: n.key, ConfiguredAt: rotationNow}); err != nil {
			t.Fatal(err)
		}
	}
	retireForTest(t, st, "nod_us1")
	return st
}

func retireForTest(t *testing.T, st *Store, id string) {
	t.Helper()
	if _, err := st.W.ExecContext(context.Background(), `UPDATE node SET state = 'retired' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
}

func rotationStates(t *testing.T, st *Store) map[string]string {
	t.Helper()
	nodes, err := st.PanelKeyRotationNodes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, n := range nodes {
		out[n.NodeName] = n.State
	}
	return out
}

// liveNodes are the live nodes with the key of that fingerprint, as a caller of the start sees them.
func liveNodes(t *testing.T, st *Store, fingerprint string) []string {
	t.Helper()
	var raw string
	if err := st.R.QueryRowContext(context.Background(), `SELECT json_group_array(a.node_id) FROM node_server_access a JOIN node n ON n.id = a.node_id
		WHERE n.state != 'retired' AND a.panel_key_fp = ?`, fingerprint).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		t.Fatal(err)
	}
	return ids
}

func mustStart(t *testing.T, st *Store, from, to string) {
	t.Helper()
	if err := st.StartPanelKeyRotation(context.Background(), "SHA256:"+from, liveNodes(t, st, "SHA256:"+from), rotationKey(to), "adm_owner", rotationNow); err != nil {
		t.Fatal(err)
	}
}

func TestPanelKeyRotationKeepsTheOldKeyUntilNoNodeNeedsIt(t *testing.T) {
	st, ctx := rotationStore(t), context.Background()
	mustStart(t, st, "old", "new")
	if key, err := st.PanelSSHKey(ctx); err != nil || !reflect.DeepEqual(key, rotationKey("new")) {
		t.Fatalf("the panel's key = %+v, %v", key, err)
	}
	r, err := st.PanelKeyRotation(ctx)
	if err != nil || string(r.OldKey.PrivateKey) != "old sealed" || r.OldKey.PublicKey != "old public" || r.OldKey.Fingerprint != "SHA256:old" ||
		r.NewFingerprint != "SHA256:new" || r.StartedBy != "adm_owner" || !r.Active() || r.Held {
		t.Fatalf("replacement = %+v, %v", r, err)
	}
	if got, want := rotationStates(t, st), map[string]string{"de1": "waiting", "nl1": "waiting", "us1": "waiting"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("nodes = %v, want %v", got, want)
	}
	complete := func(want bool, when string) {
		t.Helper()
		done, err := st.CompletePanelKeyRotation(ctx, rotationNow)
		if err != nil || done != want {
			t.Fatalf("complete %s = %v, %v", when, done, err)
		}
	}
	if err := st.PanelKeyNodeDone(ctx, "nod_de1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("a node is done before its new key was proven: %v", err)
	}
	for _, id := range []string{"nod_de1", "nod_nl1"} {
		complete(false, "with "+id+" waiting")
		if err := st.PanelKeyNodeSwitched(ctx, id, rotationNow); err != nil {
			t.Fatal(err)
		}
		complete(false, "with "+id+" cleaning")
		if err := st.PanelKeyNodeDone(ctx, id); err != nil {
			t.Fatal(err)
		}
		if a, err := st.NodeServerAccess(ctx, id); err != nil || a.PanelKeyFingerprint != "SHA256:new" {
			t.Fatalf("%s has the key %q, %v", id, a.PanelKeyFingerprint, err)
		}
	}
	// a live access of the old key the list does not know still holds it
	if err := st.SetNodeServerPanelKey(ctx, "nod_fi1", "SHA256:old"); err != nil {
		t.Fatal(err)
	}
	complete(false, "with an access of the old key outside the list")
	if err := st.SetNodeServerPanelKey(ctx, "nod_fi1", ""); err != nil {
		t.Fatal(err)
	}
	complete(true, "with a retired node only")
	if r, err = st.PanelKeyRotation(ctx); err != nil || len(r.OldKey.PrivateKey) != 0 || r.Active() || !r.FinishedAt.Equal(rotationNow) {
		t.Fatalf("finished replacement = %+v, %v", r, err)
	}
	complete(false, "twice")

	mustStart(t, st, "new", "third")
	if got, want := rotationStates(t, st), map[string]string{"de1": "waiting", "nl1": "waiting"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("nodes of the second replacement = %v, want %v", got, want)
	}
}

func TestPanelKeyRotationStartIsRefused(t *testing.T) {
	st, ctx := rotationStore(t), context.Background()
	start := func(from string) error {
		return st.StartPanelKeyRotation(ctx, "SHA256:"+from, liveNodes(t, st, "SHA256:"+from), rotationKey("new"), "adm_owner", rotationNow)
	}
	if err := start("other"); !errors.Is(err, ErrPanelKeyChanged) {
		t.Fatalf("start for another key: %v", err)
	}
	job := NodeProvisionJob{ID: "prv_1", NodeID: "nod_new", Name: "se1", Address: "se1.example.com", CountryCode: "SE", SSHHost: "198.51.100.22", SSHPort: 22,
		HostFingerprint: "SHA256:pin", Secret: []byte("sealed"), CreatedBy: "adm_owner", CreatedAt: rotationNow, UpdatedAt: rotationNow}
	if err := st.CreateNodeProvisionJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"queued", "running", "cancel_requested"} {
		if _, err := st.W.ExecContext(ctx, `UPDATE node_provision_job SET state = ?`, state); err != nil {
			t.Fatal(err)
		}
		if err := start("old"); !errors.Is(err, ErrProvisionActive) {
			t.Fatalf("start with an installation %s: %v", state, err)
		}
	}
	if key, err := st.PanelSSHKey(ctx); err != nil || key.Fingerprint != "SHA256:old" {
		t.Fatalf("a refused start changed the key: %+v, %v", key, err)
	}
	if _, err := st.W.ExecContext(ctx, `UPDATE node_provision_job SET state = 'failed'`); err != nil {
		t.Fatal(err)
	}
	for _, nodes := range [][]string{nil, {"nod_de1"}, {"nod_de1", "nod_nl1", "nod_us1"}} {
		if err := st.StartPanelKeyRotation(ctx, "SHA256:old", nodes, rotationKey("new"), "adm_owner", rotationNow); !errors.Is(err, ErrPanelKeyNodesChanged) {
			t.Fatalf("start for the nodes %v: %v", nodes, err)
		}
	}
	mustStart(t, st, "old", "new")
	if err := st.StartPanelKeyRotation(ctx, "SHA256:new", nil, rotationKey("third"), "adm_owner", rotationNow); !errors.Is(err, ErrPanelKeyRotationActive) {
		t.Fatalf("second start: %v", err)
	}
	if r, err := st.PanelKeyRotation(ctx); err != nil || r.OldKey.Fingerprint != "SHA256:old" {
		t.Fatalf("the second start touched the old key: %+v, %v", r, err)
	}
}

func TestPanelKeyRotationLeavesRetiredAndForeignAccessAlone(t *testing.T) {
	st, ctx := rotationStore(t), context.Background()
	mustStart(t, st, "old", "new")
	if err := st.PanelKeyNodeSwitched(ctx, "nod_us1", rotationNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("switched a retired node: %v", err)
	}
	if err := st.SetNodeServerPanelKey(ctx, "nod_de1", "SHA256:somebody"); err != nil {
		t.Fatal(err)
	}
	if err := st.PanelKeyNodeSwitched(ctx, "nod_de1", rotationNow); !errors.Is(err, ErrConflict) {
		t.Fatalf("switched a node with another key: %v", err)
	}
	for id, want := range map[string]string{"nod_us1": "SHA256:old", "nod_de1": "SHA256:somebody"} {
		if a, err := st.NodeServerAccess(ctx, id); err != nil || a.PanelKeyFingerprint != want {
			t.Errorf("%s has the key %q, %v; want %q", id, a.PanelKeyFingerprint, err, want)
		}
	}
}

func TestPanelKeyRotationFinishesWithoutTheNamedNodesOnly(t *testing.T) {
	st, ctx := rotationStore(t), context.Background()
	mustStart(t, st, "old", "new")
	finish := func(old string, ids ...string) error {
		return st.FinishPanelKeyRotationWithout(ctx, "SHA256:"+old, ids, rotationNow)
	}
	if err := finish("old", "nod_nl1", "nod_de1"); !errors.Is(err, ErrPanelKeyNotTried) {
		t.Fatalf("finish with nodes nobody tried: %v", err)
	}
	if err := st.PanelKeyNodeSwitched(ctx, "nod_de1", rotationNow); err != nil {
		t.Fatal(err)
	}
	if err := st.PanelKeyAttemptFailed(ctx, "nod_nl1", "ssh_unreachable", rotationNow.Add(time.Hour), rotationNow); err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]string{nil, {"nod_nl1"}, {"nod_de1", "nod_nl1", "nod_us1"}, {"nod_de1", "nod_nl1", "nod_nl1"}} {
		if err := finish("old", ids...); !errors.Is(err, ErrPanelKeyNodesChanged) {
			t.Fatalf("finish without %v: %v", ids, err)
		}
	}
	if err := finish("other", "nod_de1", "nod_nl1"); !errors.Is(err, ErrPanelKeyNodesChanged) {
		t.Fatalf("finish of another replacement: %v", err)
	}
	if r, err := st.PanelKeyRotation(ctx); err != nil || string(r.OldKey.PrivateKey) != "old sealed" {
		t.Fatalf("a refused finish touched the old key: %+v, %v", r, err)
	}
	if err := finish("old", "nod_nl1", "nod_de1"); err != nil {
		t.Fatal(err)
	}
	if got, want := rotationStates(t, st), map[string]string{"de1": "old_left", "nl1": "lost", "us1": "waiting"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("nodes = %v, want %v", got, want)
	}
	if r, err := st.PanelKeyRotation(ctx); err != nil || len(r.OldKey.PrivateKey) != 0 || r.Active() {
		t.Fatalf("finished replacement = %+v, %v", r, err)
	}
}

// A restored database does not go on by itself: which nodes have which key by now is not known.
func TestRestoreHoldsThePanelKeyRotation(t *testing.T) {
	st, ctx := rotationStore(t), context.Background()
	mustStart(t, st, "old", "new")
	if err := st.PanelKeyAttemptFailed(ctx, "nod_de1", "ssh_unreachable", rotationNow.Add(time.Hour), rotationNow); err != nil {
		t.Fatal(err)
	}
	if err := st.HoldRestoredWork(ctx, rotationNow); err != nil {
		t.Fatal(err)
	}
	if r, err := st.PanelKeyRotation(ctx); err != nil || !r.Held || string(r.OldKey.PrivateKey) != "old sealed" {
		t.Fatalf("restored replacement = %+v, %v", r, err)
	}
	if err := st.ResumePanelKeyRotation(ctx, "SHA256:other"); !errors.Is(err, ErrPanelKeyChanged) {
		t.Fatalf("resume of another replacement: %v", err)
	}
	if err := st.ResumePanelKeyRotation(ctx, "SHA256:old"); err != nil {
		t.Fatal(err)
	}
	if r, err := st.PanelKeyRotation(ctx); err != nil || r.Held {
		t.Fatalf("resumed replacement = %+v, %v", r, err)
	}
	nodes, err := st.PanelKeyRotationNodes(ctx)
	if err != nil || len(nodes) != 3 || nodes[0].NodeName != "de1" || !nodes[0].NextAt.IsZero() || nodes[0].Attempts != 1 || nodes[0].ErrorCode != "ssh_unreachable" {
		t.Fatalf("nodes after the resume = %+v, %v", nodes, err)
	}
}

func TestPanelKeyRotationMigrationDownRefusesAnUnfinishedOne(t *testing.T) {
	st, ctx := rotationStore(t), context.Background()
	mustStart(t, st, "old", "new")
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, st.W, sub)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(ctx, 191); err == nil {
		t.Fatal("the migration went down and erased the old key")
	}
	if r, err := st.PanelKeyRotation(ctx); err != nil || string(r.OldKey.PrivateKey) != "old sealed" {
		t.Fatalf("after the refused migration = %+v, %v", r, err)
	}
	for _, id := range []string{"nod_de1", "nod_nl1"} {
		if err := errors.Join(st.PanelKeyNodeSwitched(ctx, id, rotationNow), st.PanelKeyNodeDone(ctx, id)); err != nil {
			t.Fatal(err)
		}
	}
	if done, err := st.CompletePanelKeyRotation(ctx, rotationNow); err != nil || !done {
		t.Fatalf("complete = %v, %v", done, err)
	}
	if _, err := provider.DownTo(ctx, 191); err != nil {
		t.Fatalf("down after the end: %v", err)
	}
	if _, err := provider.UpTo(ctx, 192); err != nil {
		t.Fatalf("up again: %v", err)
	}
}

// The new key is on the panel's disk before a server loses the old one, whatever happens to the power.
func TestPanelKeyRotationIsOnTheDiskAtOnce(t *testing.T) {
	st, ctx := rotationStore(t), context.Background()
	mode := func() (n int) {
		t.Helper()
		if err := st.W.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// the mode each change of the replacement is written in
	for _, q := range []string{`CREATE TABLE seen (what TEXT, mode INTEGER)`,
		`CREATE TRIGGER seen_start AFTER INSERT ON panel_ssh_key_rotation BEGIN INSERT INTO seen SELECT 'start', synchronous FROM pragma_synchronous; END`,
		`CREATE TRIGGER seen_switch AFTER UPDATE ON node_server_access BEGIN INSERT INTO seen SELECT 'switch', synchronous FROM pragma_synchronous; END`} {
		if _, err := st.W.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	usual := mode()
	mustStart(t, st, "old", "new")
	if err := st.PanelKeyNodeSwitched(ctx, "nod_de1", rotationNow); err != nil {
		t.Fatal(err)
	}
	var seen string
	if err := st.W.QueryRowContext(ctx, `SELECT group_concat(what || mode, ' ') FROM seen`).Scan(&seen); err != nil {
		t.Fatal(err)
	}
	if seen != "start2 switch2" {
		t.Errorf("written with %q, want 2 (FULL) for both", seen)
	}
	if got := mode(); got != usual || usual != 1 {
		t.Errorf("synchronous = %d afterwards, %d before, want 1 (NORMAL)", got, usual)
	}
}
