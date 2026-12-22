//go:build !js

package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/edition"
	"github.com/mistgate/mistgate/internal/panel/integrations"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// integrationsCore wires the core of a VPS panel on a fresh store (what Build starts from).
func integrationsCore(t *testing.T) *core {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "panel.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	key := make([]byte, vault.KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	vlt, err := vault.New(key)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	authSvc, err := auth.New(st, auth.Config{RPID: "example.com", Origins: []string{"https://example.com"}, Vault: vlt}, log)
	if err != nil {
		t.Fatal(err)
	}
	k, err := wireCore(Config{
		Store: st, Vault: vlt, Auth: authSvc, Clock: time.Now, Logger: log,
		Instance: InstanceConfig{PublicURL: "https://example.com", AdminPrefix: "/admin/", RPID: "example.com",
			RPOrigins: []string{"https://example.com"}, AgentSNI: "agent.example.com", SubPrefix: "/sub/"},
		DataDir: t.TempDir(), MasterKey: key,
	})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func rowsOf(t *testing.T, k *core, owner bool) map[string]integrations.Row {
	t.Helper()
	out := map[string]integrations.Row{}
	for _, r := range k.integ.Rows(context.Background(), owner, false) {
		out[r.ID] = r
	}
	return out
}

// The rows of the edge that say "unavailable in this edition" are the features of internal/panel/edition, no more and no fewer.
func TestEditionLackingRowsAreTheEditionsFeatures(t *testing.T) {
	ids := integrations.IDs()
	features := edition.Unavailable(true)
	for row, feature := range editionLacking {
		if !slices.Contains(ids, row) {
			t.Errorf("%s is not a row", row)
		}
		if feature != "" && !slices.Contains(features, feature) {
			t.Errorf("%s stands for %q, which the edge has", row, feature)
		}
	}
	// every feature the edge lacks that has a row of its own is covered
	covered := map[string]bool{}
	for _, feature := range editionLacking {
		covered[feature] = true
	}
	for _, f := range []string{edition.Backups, edition.MCP, edition.Assistant, edition.DecoyOwn, edition.TSPUProbe, edition.OwnProbes, edition.SubscriptionHost} {
		if !covered[f] {
			t.Errorf("the edge lacks %q but no row says so", f)
		}
	}
}
func TestVPSHasEveryRowAndNoneIsUnavailable(t *testing.T) {
	k := integrationsCore(t)
	rows := rowsOf(t, k, true)
	for _, id := range integrations.IDs() {
		r, ok := rows[id]
		if !ok {
			t.Errorf("the VPS has no function for the row %s", id)
			continue
		}
		if r.State == integrations.EditionUnavailable || r.State == integrations.NeedsOwner || r.State == "" {
			t.Errorf("%s on a fresh VPS panel: %+v", id, r)
		}
	}
	for id, want := range map[string]string{
		"telegram_admin_bot": integrations.NotConfigured, "telegram_people_bot": integrations.NotConfigured, "panel_watcher": integrations.NotConfigured,
		"assistant": integrations.NotConfigured, "mcp_tokens": integrations.NotConfigured, "approvals": integrations.OK,
		"scheduled_tasks": integrations.NotConfigured, "turnstile": integrations.NotConfigured, "backups": integrations.NotConfigured,
		"warp": integrations.NotConfigured, "domains": integrations.OK, "subscription_host": integrations.NotConfigured,
		"client_api": integrations.Off, "decoy_photos": integrations.NotConfigured, "metrics": integrations.Off,
		"reach_globalping": integrations.Off, "reach_blocklists": integrations.Off, "reach_tspuprobe": integrations.Off,
		"reach_cheburcheck": integrations.Off, "reach_bsbord": integrations.Off, "reach_klick": integrations.Off, "reach_ownprobe": integrations.Off,
		"edge_edition": integrations.Off,
	} {
		if got := rows[id].State; got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	if r := rows["panel_watcher"]; r.Reason != "not_seen" {
		t.Errorf("a watcher nobody saw: %+v", r)
	}
	// a helper sees the rows that are not the owner's, and the others bare
	for id, r := range rowsOf(t, k, false) {
		if r.State == integrations.NeedsOwner && (r.Reason != "" || r.Count != 0) {
			t.Errorf("%s is not bare: %+v", id, r)
		}
	}
	if n := countState(rowsOf(t, k, false), integrations.NeedsOwner); n != 8 {
		t.Errorf("a helper must get 8 rows as needs_owner, got %d", n)
	}
}

// A source whose settings cannot be read is not one that is off: its open alert would be closed as if the source worked again.
func TestAReachSourceThatCannotBeReadHoldsItsAlert(t *testing.T) {
	k := integrationsCore(t)
	if err := k.st.Close(); err != nil {
		t.Fatal(err)
	}
	rows := rowsOf(t, k, true)
	for _, id := range []string{"reach_globalping", "reach_tspuprobe", "reach_cheburcheck", "reach_bsbord", "reach_ownprobe"} {
		if r := rows[id]; !integrations.ReachCond(id, integrations.Status{State: r.State, Reason: r.Reason}).Unknown {
			t.Errorf("%s: %+v", id, r)
		}
	}
}

func countState(rows map[string]integrations.Row, state string) int {
	n := 0
	for _, r := range rows {
		if r.State == state {
			n++
		}
	}
	return n
}

// A failed backup: the row is broken, the alert opens at once with its code, and the first success closes both. The bucket the
// owner named is nowhere in what the status says.
func TestBackupFailureThroughTheWiring(t *testing.T) {
	k := integrationsCore(t)
	ctx := context.Background()
	const bucket = "private-bucket-name"
	now := time.Now()
	if err := k.st.SavePanelBackupSettings(ctx, store.PanelBackupSettings{AccountID: "0123456789abcdef", Bucket: bucket, AccessKeyID: "AKIDEXAMPLE",
		Enabled: true, IntervalHours: 24, RetentionDays: 7, Jurisdiction: "default"}, now); err != nil {
		t.Fatal(err)
	}
	if st := rowsOf(t, k, true)["backups"]; st.State != integrations.OK {
		t.Fatalf("configured and never failed: %+v", st)
	}
	if len(k.integ.Conditions(ctx)) != 0 {
		t.Fatal("no alert before a failure")
	}
	if err := k.st.RecordPanelBackupRun(ctx, now, false, "upload_failed"); err != nil {
		t.Fatal(err)
	}
	row := rowsOf(t, k, true)["backups"]
	if row.State != integrations.Broken || row.Reason != "last_backup_failed" {
		t.Fatalf("a failed backup: %+v", row)
	}
	conds := k.integ.Conditions(ctx)
	if len(conds) != 1 || conds[0].Kind != "backup_failed" || conds[0].Subject != "backup" || conds[0].Params["error_code"] != "upload_failed" || conds[0].NodeID != "" {
		t.Fatalf("the alert of a failed backup: %+v", conds)
	}
	for _, owner := range []bool{true, false} {
		body, _ := json.Marshal(rowsOf(t, k, owner))
		for _, secret := range []string{bucket, "0123456789abcdef", "AKIDEXAMPLE"} {
			if strings.Contains(string(body), secret) {
				t.Errorf("owner=%v: the status carries %q", owner, secret)
			}
		}
	}
	if err := k.st.RecordPanelBackupRun(ctx, now.Add(time.Hour), true, ""); err != nil {
		t.Fatal(err)
	}
	if got := k.integ.Conditions(ctx); len(got) != 0 {
		t.Errorf("the first success must close the alert: %+v", got)
	}
	if r := rowsOf(t, k, true)["backups"]; r.State != integrations.OK || r.LastOK == 0 {
		t.Errorf("after a success: %+v", r)
	}
	// a success that could not prune old copies is a warning, not a failure
	if err := k.st.RecordPanelBackupRun(ctx, now.Add(2*time.Hour), true, "retention_failed"); err != nil {
		t.Fatal(err)
	}
	if r := rowsOf(t, k, true)["backups"]; r.State != integrations.Degraded || len(k.integ.Conditions(ctx)) != 0 {
		t.Errorf("a retention warning: %+v", r)
	}
}

func TestWatcherRowThroughTheWiring(t *testing.T) {
	k := integrationsCore(t)
	k.integ.NoteWatcher()
	if r := rowsOf(t, k, false)["panel_watcher"]; r.State != integrations.OK || r.LastOK == 0 {
		t.Errorf("the watcher knocked: %+v", r)
	}
}
