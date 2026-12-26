package backup

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// What the panel was doing to nodes when the backup was made is on hold in the restored data (store.HoldRestoredWork), and only
// there: the panel the backup was made from goes on.
func TestRestoreHoldsUnfinishedWork(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dataDir, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	key, err := vault.LoadKey(dataDir, true)
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(key)
	if err != nil {
		t.Fatal(err)
	}
	sealed := v.Seal([]byte("login"), store.NodeProvisionCredentialsAAD("job_1"))
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_1', 'de1', 'de1.example', 'active', 1)`, nil},
		{`INSERT INTO update_rollout (id, status, to_version, to_built, manifest, signature, batch_size, created_at) VALUES ('rol_1', 'running', 'v2', 2, X'00', X'00', 1, 1)`, nil},
		{`INSERT INTO update_step (rollout_id, node_id, node_name, stage, state, sent_at, request_id) VALUES ('rol_1', 'nod_1', 'de1', 0, 'sent', 5, 'req_1')`, nil},
		{`INSERT INTO os_rollout (id, status, mode, reboot, created_at) VALUES ('osr_1', 'running', 'security', 'always', 1)`, nil},
		{`INSERT INTO os_step (rollout_id, node_id, node_name, stage, state, job_id, sends, params_json) VALUES ('osr_1', 'nod_1', 'de1', 0, 'rebooting', 'osj_1', 1, '{"boot_hash":"b","mode":"reboot_only","retry_count":"1"}')`, nil},
		{`INSERT INTO node_update_schedule (node_id, to_version, to_built, scheduled_at, timezone_offset_minutes, created_at) VALUES ('nod_1', 'v2', 2, 4000000000, 0, 1)`, nil},
		{`INSERT INTO node_provision_job (id, node_id, name, address, ssh_host, ssh_port, host_fingerprint, secret, state, phase, created_by, created_at, updated_at)
			VALUES ('job_1', 'nod_2', 'nl1', 'nl1.example', 'nl1.example', 22, 'SHA256:x', ?, 'running', 'connecting', 'adm_1', 1, 1)`, []any{sealed}},
		{`INSERT INTO node_provision_job (id, node_id, name, address, ssh_host, ssh_port, host_fingerprint, secret, state, phase, created_by, created_at, updated_at)
			VALUES ('job_2', 'nod_3', 'fi1', 'fi1.example', 'fi1.example', 22, 'SHA256:x', ?, 'queued', 'queued', 'adm_1', 1, 1)`, []any{v.Seal([]byte("login"), store.NodeProvisionCredentialsAAD("job_2"))}},
		{`INSERT INTO proposal (id, kind, node_id, subject, reason, status, change_json, created_at) VALUES ('prp_1', 'port_move', 'nod_1', 's', 'r', 'applying', '{}', 1)`, nil},
		{`INSERT INTO proposal (id, kind, node_id, subject, reason, status, change_json, created_at) VALUES ('prp_2', 'port_move', 'nod_1', 'other', 'r', 'awaiting', '{}', 1)`, nil},
		{`INSERT INTO api_token (id, name, name_key, profile, secret_hash, hint, rate_per_min, created_by, created_at, expires_at) VALUES ('tok_1', 'ops', 'ops', 'operator', X'01', 'x', 60, 'adm_1', 1, 4000000000)`, nil},
		{`INSERT INTO mcp_plan (id, token_id, tool, params_json, params_hash, confirm_hash, facts_json, summary, needs_approval, status, created_at, expires_at)
			VALUES ('pln_1', 'tok_1', 'rollout_start', '{}', X'01', X'01', '[]', 's', 1, 'approved', 1, 4000000000)`, nil},
	} {
		if _, err := st.W.ExecContext(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("%s: %v", q.sql, err)
		}
	}

	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(t.TempDir(), "snapshot.db")
	if err := st.SnapshotDatabase(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := CreateEncryptedArchive(ctx, dataDir, snapshot, key, "test-version", identity.Recipient().String(), time.Now(), &archive); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "restored")
	if err := RestoreEncryptedArchive(ctx, &archive, []age.Identity{identity}, target); err != nil {
		t.Fatal(err)
	}
	restored, err := store.Open(ctx, filepath.Join(target, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()

	for _, c := range []struct{ what, query, before, after string }{
		{"agent rollout", `SELECT status || ' ' || pause_key FROM update_rollout`, "running ", "paused restored"},
		{"its step", `SELECT state || ' ' || request_id || ' ' || sent_at FROM update_step`, "sent req_1 5", "pending  0"},
		{"OS update", `SELECT status || ' ' || pause_key FROM os_rollout`, "running ", "paused restored"},
		{"its step", `SELECT state || ' ' || job_id || ' ' || sends FROM os_step`, "rebooting osj_1 1", "pending  0"},
		{"what its step was to do", `SELECT params_json FROM os_step`, `{"boot_hash":"b","mode":"reboot_only","retry_count":"1"}`, `{"mode":"reboot_only","retry_count":"1","restored_boot":"b"}`},
		{"schedule", `SELECT CASE WHEN missed_at > 0 THEN 'off' ELSE 'on' END FROM node_update_schedule`, "on", "off"},
		{"SSH install", `SELECT state FROM node_provision_job WHERE id = 'job_1'`, "running", "cancel_requested"},
		{"proposal being applied", `SELECT status || ' ' || outcome_code FROM proposal WHERE id = 'prp_1'`, "applying ", "failed interrupted"},
		{"proposal waiting for the owner", `SELECT status || ' ' || outcome_code FROM proposal WHERE id = 'prp_2'`, "awaiting ", "awaiting "},
		{"agent's plan", `SELECT status FROM mcp_plan`, "approved", "expired"},
	} {
		for _, side := range []struct {
			name, want string
			st         *store.Store
		}{{"the panel", c.before, st}, {"the restored one", c.after, restored}} {
			var got string
			if err := side.st.R.QueryRowContext(ctx, c.query).Scan(&got); err != nil {
				t.Fatalf("%s: %v", c.what, err)
			}
			if got != side.want {
				t.Errorf("%s in %s: %q, want %q", c.what, side.name, got, side.want)
			}
		}
	}

	// the first start of the restored panel ends the install without going on, and drops its login
	if err := restored.RequeueNodeProvisionJobs(ctx, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"job_1": "cancelled remote_outcome_unknown", "job_2": "cancelled cancelled_before_start"} {
		var state, event string
		var secret []byte
		if err := restored.R.QueryRowContext(ctx, `SELECT state || ' ' || error_code, secret,
			(SELECT phase || ' ' || code FROM node_provision_event WHERE job_id = j.id ORDER BY rowid DESC LIMIT 1) FROM node_provision_job j WHERE id = ?`, id).
			Scan(&state, &secret, &event); err != nil {
			t.Fatal(err)
		}
		if state != want || event != want || len(secret) != 0 {
			t.Errorf("SSH install %s after the start: %q, event %q, %d bytes of the login kept; want %q", id, state, event, len(secret), want)
		}
	}
}
