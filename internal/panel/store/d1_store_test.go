//go:build js && wasm

package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"errors"
	"strings"
	"sync"
	"syscall/js"
	"testing"
	"time"
)

//go:embed testdata/schema.golden
var d1SchemaGolden embed.FS

func TestD1MigrationParity(t *testing.T) {
	binding := js.Global().Get("__d1")
	binding.Call("__reset")
	st, err := OpenD1(context.Background(), binding)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	got, err := normalizedSchema(context.Background(), st.R)
	if err != nil {
		t.Fatal(err)
	}
	want, err := d1SchemaGolden.ReadFile("testdata/schema.golden")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.TrimSpace(got), bytes.TrimSpace(want)) {
		t.Fatalf("D1 schema differs from the SQLite golden")
	}

	wantMigrations, err := d1Migrations()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := st.R.QueryContext(context.Background(), `SELECT version_id FROM goose_db_version
		WHERE is_applied = TRUE AND version_id > 0 ORDER BY version_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var gotVersions []int64
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			t.Fatal(err)
		}
		gotVersions = append(gotVersions, version)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(gotVersions) != len(wantMigrations) {
		t.Fatalf("applied %d migration versions, want %d", len(gotVersions), len(wantMigrations))
	}
	for i, migration := range wantMigrations {
		if gotVersions[i] != migration.version {
			t.Errorf("migration version %d = %d, want %d", i, gotVersions[i], migration.version)
		}
	}
}

func TestD1APITokenBulkUserChangesRoundTrip(t *testing.T) {
	binding := js.Global().Get("__d1")
	binding.Call("__reset")
	st, err := OpenD1(context.Background(), binding)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	now := time.Unix(123, 0).UTC()
	tok := APIToken{ID: "tok_bulk", Name: "bulk", Profile: ProfileOperator, Hint: "wxyz", RatePerMin: 120,
		CreatedBy: "adm_owner", CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour), AllowBulkUserChanges: true}
	hash := sha256.Sum256([]byte("bulk-secret"))
	if err := st.CreateAPIToken(ctx, tok, hash[:]); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetAPIToken(ctx, tok.ID)
	if err != nil || !got.AllowBulkUserChanges {
		t.Fatalf("get created token: %+v %v", got, err)
	}
	listed, err := st.ListAPITokens(ctx)
	if err != nil || len(listed) != 1 || !listed[0].AllowBulkUserChanges {
		t.Fatalf("list token: %+v %v", listed, err)
	}
	got, err = st.SetAPITokenBulk(ctx, tok.ID, false, now)
	if err != nil || got.AllowBulkUserChanges {
		t.Fatalf("set token: %+v %v", got, err)
	}
	if _, err := st.SetAPITokenBulk(ctx, "tok_missing", true, now); err != ErrNotFound {
		t.Fatalf("set unknown token = %v, want ErrNotFound", err)
	}
}

func TestD1InboundDirectInSubscriptionsRoundTripsAndDefaultsTrue(t *testing.T) {
	binding := js.Global().Get("__d1")
	binding.Call("__reset")
	st, err := OpenD1(context.Background(), binding)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	now := time.Unix(123, 0).UTC()
	if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, ?, ?, ?)`,
		"nod_direct", "de1", "de1.example.com", "active", now.Unix()); err != nil {
		t.Fatal(err)
	}
	a := st.Access()
	if err := a.CreateProfile(ctx, AccessProfile{ID: "prf_direct", Protocol: "hysteria2", Name: "direct", SettingsJSON: "{}", Version: 1, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := a.CreateInbound(ctx, AccessInbound{ID: "inb_direct", ProfileID: "prf_direct", NodeID: "nod_direct", Enabled: true, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	in, err := a.Inbound(ctx, "inb_direct")
	if err != nil {
		t.Fatal(err)
	}
	if !in.DirectInSubscriptions {
		t.Fatal("D1 did not apply the listed-by-default migration value")
	}
	full, err := a.InboundsFull(ctx, "nod_direct")
	if err != nil {
		t.Fatal(err)
	}
	byNode, err := a.InboundsOfNode(ctx, "nod_direct")
	if err != nil {
		t.Fatal(err)
	}
	if len(full) != 1 || !full[0].Inbound.DirectInSubscriptions || len(byNode) != 1 || !byNode[0].DirectInSubscriptions {
		t.Fatalf("D1 inbound readers missed the default: full=%+v byNode=%+v", full, byNode)
	}
	was := in
	in.DirectInSubscriptions = false
	if err := a.UpdateInbound(ctx, in, was, false, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := a.UpdateInbound(ctx, in, was, false, now.Add(2*time.Second)); !errors.Is(err, ErrAccessVersion) { // the same read again: D1 refuses it as SQLite does
		t.Fatalf("D1 write over a stale read = %v", err)
	}
	got, err := a.Inbound(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	fleet, err := st.FleetInbound(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.DirectInSubscriptions || fleet.DirectInSubscriptions {
		t.Fatalf("D1 round trip: access=%+v fleet=%+v", got, fleet)
	}
	full, err = a.InboundsFull(ctx, "nod_direct")
	if err != nil {
		t.Fatal(err)
	}
	byNode, err = a.InboundsOfNode(ctx, "nod_direct")
	if err != nil {
		t.Fatal(err)
	}
	if len(full) != 1 || full[0].Inbound.DirectInSubscriptions || len(byNode) != 1 || byNode[0].DirectInSubscriptions {
		t.Fatalf("D1 inbound readers missed the update: full=%+v byNode=%+v", full, byNode)
	}
}

// D1 rejects a batch whose statement ends in a comment ("SQL code did not contain a statement"), which a SQLite-backed
// fake does not notice, so the shape is checked here.
func TestD1MigrationStatementsEndInCode(t *testing.T) {
	migrations, err := d1Migrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, migration := range migrations {
		statements, err := migrationStatements(migration.name)
		if err != nil {
			t.Fatal(err)
		}
		for _, statement := range statements {
			lines := strings.Split(statement.Query, "\n")
			last := lines[len(lines)-1]
			if strings.TrimSpace(stripLineComment(last)) != strings.TrimSpace(last) {
				t.Errorf("%s: a statement ends in a comment: %q", migration.name, last)
			}
		}
	}
}

func TestD1StoreSmoke(t *testing.T) {
	binding := js.Global().Get("__d1")
	binding.Call("__reset")
	st, err := OpenD1(context.Background(), binding)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()

	// This smoke covers Setting, SetSettings, Audit, ListAudit, and NodeHello's missing-node error mapping.
	if err := st.SetSettings(ctx, map[string]string{"edge.smoke": "ready"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.NodeHello(ctx, "nod_missing", 1, HelloInfo{Instance: "instance"}, time.Unix(123, 0).UTC()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("NodeHello(missing) = %v, want ErrNotFound", err)
	}
	if value, err := st.Setting(ctx, "edge.smoke"); err != nil || value != "ready" {
		t.Fatalf("Setting() = %q, %v", value, err)
	}
	if err := st.Audit(ctx, time.Unix(123, 0).UTC(), AuditEntry{Actor: "anonymous", Action: "edge.smoke", Result: "ok"}); err != nil {
		t.Fatal(err)
	}
	rows, err := st.ListAudit(ctx, "", 0, 10)
	if err != nil || len(rows) != 1 || rows[0].Action != "edge.smoke" {
		t.Fatalf("ListAudit() = %+v, %v", rows, err)
	}
}

func TestD1SubscriptionAutoSelectSettingRoundTrips(t *testing.T) {
	binding := js.Global().Get("__d1")
	binding.Call("__reset")
	st, err := OpenD1(context.Background(), binding)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	for _, value := range []string{`{"link_auto_select":true}`, `{"link_auto_select":false}`, `{"title":"old settings"}`} {
		if err := st.SetSettings(ctx, map[string]string{"subscription_settings": value}); err != nil {
			t.Fatal(err)
		}
		got, err := st.Setting(ctx, "subscription_settings")
		if err != nil || got != value {
			t.Fatalf("D1 subscription_settings = %q, %v; want %q", got, err, value)
		}
	}
}

func TestD1AssistantBudgetSettingsAndConversationBehavior(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	if _, err := st.W.ExecContext(ctx, `INSERT INTO assistant_settings(id) VALUES(1)`); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveAssistantSettings(ctx, nil, true, 2, 2, 1, 0, 2, []byte("sealed-notes"), 30, now); err != nil {
		t.Fatal(err)
	}
	var clear string
	var notes []byte
	if err := st.R.QueryRowContext(ctx, `SELECT panel_notes,panel_notes_enc FROM assistant_settings WHERE id=1`).Scan(&clear, &notes); err != nil {
		t.Fatal(err)
	}
	if clear != "" || string(notes) != "sealed-notes" {
		t.Fatalf("D1 did not save encrypted assistant notes: clear=%q enc=%q", clear, notes)
	}

	month, provider := now.UTC().Format("2006-01"), int32(2)
	if _, err := st.W.ExecContext(ctx, `INSERT INTO assistant_provider(provider,budget_usd) VALUES(?,1)`, provider); err != nil {
		t.Fatal(err)
	}
	firstID, secondID := "asres_d1_first", "asres_d1_second"
	if ok, err := st.ReserveAssistantBudget(ctx, firstID, month, "adm_d1", provider, "deepseek-flash", .7, 1, now, now.Add(-time.Minute)); err != nil || !ok {
		t.Fatalf("first D1 reservation: accepted=%v err=%v", ok, err)
	}
	if ok, err := st.ReserveAssistantBudget(ctx, secondID, month, "adm_d1", provider, "deepseek-flash", .4, 1, now, now.Add(-time.Minute)); err != nil || ok {
		t.Fatalf("D1 reservation exceeded provider budget: accepted=%v err=%v", ok, err)
	}
	if err := st.ReconcileAssistantBudget(ctx, firstID, month, "adm_d1", provider, 10, 4, .25, true, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := st.ReconcileAssistantBudget(ctx, firstID, month, "adm_d1", provider, 10, 4, .25, true, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	var usd float64
	var input, output, turns int64
	if err := st.R.QueryRowContext(ctx, `SELECT usd,input_tokens,output_tokens,turns FROM assistant_usage WHERE month=? AND admin_id=? AND provider=?`, month, "adm_d1", provider).Scan(&usd, &input, &output, &turns); err != nil {
		t.Fatal(err)
	}
	if usd != .25 || input != 10 || output != 4 || turns != 1 {
		t.Fatalf("D1 reconciled assistant usage: usd=%v input=%d output=%d turns=%d", usd, input, output, turns)
	}
	if ok, err := st.ReserveAssistantBudget(ctx, secondID, month, "adm_d1", provider, "deepseek-flash", .7, 1, now, now.Add(-time.Minute)); err != nil || !ok {
		t.Fatalf("D1 did not release reconciled reservation headroom: accepted=%v err=%v", ok, err)
	}
	previousMonth := now.AddDate(0, -1, 0).UTC().Format("2006-01")
	if err := st.ReconcileAssistantBudget(ctx, "asres_d1_previous", previousMonth, "adm_d1", provider, 1, 1, .01, true, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if deleted, err := st.DeleteStaleAssistantBudgetReservations(ctx, now.Add(-time.Minute), now); err != nil || deleted != 1 {
		t.Fatalf("D1 earlier-month cleanup deleted=%d err=%v", deleted, err)
	}
	var previousRows, currentRows int
	if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM assistant_budget_reservation WHERE month=?`, previousMonth).Scan(&previousRows); err != nil {
		t.Fatal(err)
	}
	if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM assistant_budget_reservation WHERE month=?`, month).Scan(&currentRows); err != nil {
		t.Fatal(err)
	}
	if previousRows != 0 || currentRows != 2 {
		t.Fatalf("D1 cleanup left previous=%d current=%d reservation rows", previousRows, currentRows)
	}

	if _, err := st.W.ExecContext(ctx, `INSERT INTO assistant_conversation(id,admin_id,title_enc,summary_enc,created_at,updated_at) VALUES('cnv_d1','adm_d1',X'01',X'02',?,?)`, now.Unix(), now.Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO assistant_message(id,conversation_id,admin_id,role,body_enc,created_at) VALUES('msg_d1','cnv_d1','adm_d1','user',X'03',?)`, now.Unix()); err != nil {
		t.Fatal(err)
	}
	if deleted, err := st.DeleteAssistantConversation(ctx, "adm_d1", "cnv_d1"); err != nil || !deleted {
		t.Fatalf("D1 conversation delete: deleted=%v err=%v", deleted, err)
	}
	var count int
	if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM assistant_message WHERE conversation_id='cnv_d1'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("D1 conversation delete left messages: count=%d err=%v", count, err)
	}
	result, err := st.W.ExecContext(ctx, `INSERT INTO assistant_message(id,conversation_id,admin_id,role,body_enc,created_at)
		SELECT 'msg_late','cnv_d1','adm_d1','assistant',X'04',? WHERE EXISTS (SELECT 1 FROM assistant_conversation WHERE id='cnv_d1' AND admin_id='adm_d1')`, now.Unix())
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := result.RowsAffected(); err != nil || rows != 0 {
		t.Fatalf("D1 accepted a message after its conversation was deleted: rows=%d err=%v", rows, err)
	}
}

func TestD1PanelSSHKeyConcurrentCreateHasOneWinner(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	key := PanelSSHKey{PrivateKey: []byte("sealed-key"), PublicKey: "ssh-ed25519 AAAA test", Fingerprint: "SHA256:fp", CreatedAt: time.Unix(1_800_000_000, 0)}
	start := make(chan struct{})
	created := make(chan bool, 2)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			won, err := st.CreatePanelSSHKeyIfAbsent(ctx, key)
			created <- won
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(created)
	close(errs)
	winners := 0
	for won := range created {
		if won {
			winners++
		}
	}
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if winners != 1 {
		t.Fatalf("concurrent inserts had %d winners, want 1", winners)
	}
	got, err := st.PanelSSHKey(ctx)
	if err != nil || string(got.PrivateKey) != string(key.PrivateKey) || got.PublicKey != key.PublicKey || got.Fingerprint != key.Fingerprint {
		t.Fatalf("stored D1 panel key = %+v, err %v", got, err)
	}
}

func TestD1JobLeaseTakeExpiryAndRelease(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	binding := js.Global().Get("__d1")
	now := time.Unix(1_800_000_000, 0).UTC()

	take := func(holder string, at time.Time, want bool) {
		t.Helper()
		var got bool
		var err error
		calls := countD1Queries(t, binding, "TakeLease", func() {
			got, err = st.TakeLease(ctx, "country", holder, time.Minute, at)
		})
		if err != nil || got != want {
			t.Fatalf("TakeLease(%q, %s) = %v, %v; want %v", holder, at, got, err, want)
		}
		if calls.queries != 1 || calls.batches != 0 {
			t.Fatalf("TakeLease used %d sequential D1 calls and %d batches, want one statement", calls.queries, calls.batches)
		}
	}

	take("alice", now, true)
	take("de1.example.com", now, false)
	if err := st.ReleaseLease(ctx, "country", "de1.example.com"); err != nil {
		t.Fatal(err)
	}
	take("de1.example.com", now.Add(time.Minute-time.Second), false)
	take("de1.example.com", now.Add(time.Minute), true)
	if err := st.ReleaseLease(ctx, "country", "alice"); err != nil {
		t.Fatal(err)
	}
	take("alice", now.Add(time.Minute), false)
	if err := st.ReleaseLease(ctx, "country", "de1.example.com"); err != nil {
		t.Fatal(err)
	}
	take("alice", now.Add(time.Minute), true)
}

func TestD1TelegramLinkCodeTakeIsOneStatement(t *testing.T) {
	st := openD1Store(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	if _, err := st.W.ExecContext(ctx, `INSERT INTO admin (id, display_name, role, user_handle, created_at) VALUES ('adm_alice', 'alice', 'owner', x'01', 1)`); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 64)
	if err := st.SetTelegramLinkCode(ctx, hash, "adm_alice", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	calls := countD1Queries(t, js.Global().Get("__d1"), "TakeTelegramLinkCode", func() {
		adminID, err := st.TakeTelegramLinkCode(ctx, hash, now)
		if err != nil || adminID != "adm_alice" {
			t.Fatalf("TakeTelegramLinkCode = %q, %v", adminID, err)
		}
	})
	if calls.queries != 1 || calls.batches != 0 {
		t.Fatalf("TakeTelegramLinkCode used %d sequential D1 calls and %d batches, want one DELETE ... RETURNING statement", calls.queries, calls.batches)
	}
	if _, err := st.TakeTelegramLinkCode(ctx, hash, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second TakeTelegramLinkCode = %v, want ErrNotFound", err)
	}
}

func TestD1RecordedUpdateStepMethods(t *testing.T) {
	st := openD1Store(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	ro := RolloutRow{ID: "rol_d1_recorded", Status: RolloutRunning, ToVersion: "v2", ToBuilt: 20,
		Manifest: []byte("signed-manifest"), Signature: []byte("signature"), BatchSize: 1, CreatedAt: now}
	if err := st.CreateRollout(ctx, ro, []StepRow{{NodeID: "nod_alice", NodeName: "alice", State: StepPending}}); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.RolloutSteps(ctx, ro.ID)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("RolloutSteps = %+v, %v", loaded, err)
	}
	if _, _, err := st.DownloadStep(ctx, "nod_alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DownloadStep(pending) = %v, want ErrNotFound", err)
	}
	stale := loaded[0]
	sent := loaded[0]
	sent.RequestID, sent.RequestAt, sent.SentAt, sent.DownloadSHA = "req_d1", now, now, "sha256_d1"
	if ok, err := st.MarkStepSent(ctx, &sent); err != nil || !ok {
		t.Fatalf("MarkStepSent = %v, %v", ok, err)
	}
	stale.ErrorKey = "stale_write"
	if err := st.SaveStep(ctx, &stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale SaveStep = %v, want ErrConflict", err)
	}
	manifest, hash, err := st.DownloadStep(ctx, "nod_alice")
	if err != nil || string(manifest) != "signed-manifest" || hash != "sha256_d1" {
		t.Fatalf("DownloadStep(sent) = %q, %q, %v", manifest, hash, err)
	}
	if ok, err := st.SetStepAnswer(ctx, "nod_alice", "req_wrong", `{"ok":true}`); err != nil || ok {
		t.Fatalf("SetStepAnswer(wrong request) = %v, %v", ok, err)
	}
	if ok, err := st.SetRolloutStatus(ctx, ro.ID, []string{RolloutRunning}, RolloutPaused, "gate_failed", nil, time.Time{}); err != nil || !ok {
		t.Fatalf("pause rollout = %v, %v", ok, err)
	}
	if ok, err := st.SetStepAnswer(ctx, "nod_alice", "req_d1", `{"ok":true}`); err != nil || !ok {
		t.Fatalf("SetStepAnswer(current request) = %v, %v", ok, err)
	}
	if ok, err := st.SetStepAnswer(ctx, "nod_alice", "req_d1", `{"ok":false}`); err != nil || ok {
		t.Fatalf("SetStepAnswer(duplicate) = %v, %v", ok, err)
	}
	if ok, err := st.CancelRollout(ctx, ro.ID, "cancelled", "cancel_wait", now.Add(time.Minute)); err != nil || !ok {
		t.Fatalf("cancel rollout = %v, %v", ok, err)
	}
	waiting, err := st.Rollout(ctx, ro.ID)
	if err != nil || waiting.Status != RolloutPaused || waiting.PauseKey != "cancel_wait" || !waiting.FinishedAt.IsZero() {
		t.Fatalf("cancelled with a step on the node = %+v, %v", waiting, err)
	}
	if ok, err := st.FinishRollout(ctx, waiting, RolloutCancelled, now.Add(time.Minute)); err != nil || ok {
		t.Fatalf("finish with a step on the node = %v, %v", ok, err)
	}
	if loaded, err = st.RolloutSteps(ctx, ro.ID); err != nil {
		t.Fatal(err)
	}
	loaded[0].State = StepFailed
	if err := st.SaveStep(ctx, &loaded[0]); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.FinishRollout(ctx, waiting, RolloutCancelled, now.Add(time.Minute)); err != nil || !ok {
		t.Fatalf("finish = %v, %v", ok, err)
	}
	if ok, err := st.CancelRollout(ctx, ro.ID, "cancelled", "cancel_wait", now.Add(time.Hour)); err != nil || ok {
		t.Fatalf("cancel an ended rollout = %v, %v", ok, err)
	}
	if _, _, err := st.DownloadStep(ctx, "nod_alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DownloadStep(inactive rollout) = %v, want ErrNotFound", err)
	}
}

func TestD1RecoveryTokenLifecycle(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	if _, err := st.W.ExecContext(ctx, `INSERT INTO admin (id, display_name, role, user_handle, created_at)
		VALUES ('adm_recovery_d1', 'Alice', 'owner', x'01', 1)`); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte("recovery-token"))
	expires := time.Unix(1_800_000_000, 0).UTC()
	offer, err := st.OfferRecoveryToken(ctx, hash[:], expires)
	if err != nil || !offer.AdminExists || !offer.Found || offer.Used || !offer.Expires.Equal(expires) {
		t.Fatal("D1 did not offer the recovery token")
	}
	if live, err := st.RecoveryTokenLive(ctx, hash[:], expires.Add(-time.Second)); err != nil || !live {
		t.Fatal("D1 did not report the active recovery token as live")
	}
	if won, err := st.ConsumeRecoveryToken(ctx, hash[:], expires.Add(-time.Second)); err != nil || !won {
		t.Fatal("D1 did not consume the active recovery token")
	}
	if live, err := st.RecoveryTokenLive(ctx, hash[:], expires.Add(-time.Second)); err != nil || live {
		t.Fatal("D1 reported the used recovery token as live")
	}
	if won, err := st.ConsumeRecoveryToken(ctx, hash[:], expires.Add(-time.Second)); err != nil || won {
		t.Fatal("D1 accepted a recovery token twice")
	}
	used, err := st.OfferRecoveryToken(ctx, hash[:], expires.Add(time.Hour))
	if err != nil || !used.Found || !used.Used || !used.Expires.Equal(expires) {
		t.Fatal("D1 revived a used recovery token")
	}
	expiredHash := sha256.Sum256([]byte("expired-recovery-token"))
	if _, err := st.OfferRecoveryToken(ctx, expiredHash[:], expires); err != nil {
		t.Fatal("D1 could not offer an expiring recovery token")
	}
	if won, err := st.ConsumeRecoveryToken(ctx, expiredHash[:], expires); err != nil || won {
		t.Fatal("D1 accepted an expired recovery token")
	}
	if live, err := st.RecoveryTokenLive(ctx, expiredHash[:], expires); err != nil || live {
		t.Fatal("D1 reported the expired recovery token as live")
	}

	a, b := sha256.Sum256([]byte("recovery-token-a")), sha256.Sum256([]byte("recovery-token-b"))
	expiresA := expires.Add(30 * time.Minute)
	if _, err := st.OfferRecoveryToken(ctx, a[:], expiresA); err != nil {
		t.Fatal("D1 could not offer recovery token A")
	}
	if _, err := st.OfferRecoveryToken(ctx, b[:], expires.Add(5*time.Hour)); err != nil {
		t.Fatal("D1 could not offer recovery token B")
	}
	again, err := st.OfferRecoveryToken(ctx, a[:], expires.Add(6*time.Hour))
	if err != nil || !again.Expires.Equal(expiresA) {
		t.Fatal("D1 revived superseded recovery token A")
	}
	if live, err := st.RecoveryTokenLive(ctx, a[:], expires.Add(6*time.Hour)); err != nil || live {
		t.Fatal("D1 reported the re-offered, expired token A as live")
	}
}

func TestD1FleetBatchSmoke(t *testing.T) {
	st := openD1Store(t)
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0).UTC()
	if err := st.InsertCA(ctx, CARow{ID: "cas_d1", CertPEM: "ca", Fingerprint: "fingerprint", KeyEnc: []byte{1},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0)}, now); err != nil {
		t.Fatal(err)
	}
	node, err := st.CreateEnrollment(ctx, &NodeRow{ID: "nod_d1_stats", Name: "d1-stats", Address: "example.com"}, "", []byte("d1-stats-token"), "adm_test", now, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Access().CreateProfile(ctx, AccessProfile{ID: "prf_d1_stats", Protocol: "awg", Name: "d1-stats", SettingsJSON: "{}", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.Access().CreateInbound(ctx, AccessInbound{ID: "inb_d1_stats", ProfileID: "prf_d1_stats", NodeID: node.ID, Enabled: true, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.NodeHello(ctx, node.ID, 1, HelloInfo{AgentVersion: "test", Instance: "d1-instance"}, now); err != nil {
		t.Fatalf("NodeHello() before stats = %v", err)
	}
	if err := st.Access().CreateGroup(ctx, AccessGroup{ID: "grp_d1_stats", Name: "d1-stats", ProfileIDs: []string{"prf_d1_stats"}, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO user (id, name, group_id, all_nodes, period_start, sub_token_hash, sub_token_enc, created_at)
		VALUES ('usr_d1_stats', 'd1-stats-user', 'grp_d1_stats', 1, ?, ?, ?, ?)`, now.Unix(), []byte("d1-stats-sub"), []byte{1}, now.Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO device (id, user_id, hwid_hash, first_seen_at, last_seen_at, created_at)
		VALUES ('dev_d1_stats', 'usr_d1_stats', ?, 0, 0, ?)`, []byte("d1-stats-hwid"), now.Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO device_credential
		(id, device_id, user_id, protocol, secret_enc, data_json, created_at, profile_id, config_epoch)
		VALUES ('crd_d1_stats', 'dev_d1_stats', 'usr_d1_stats', 'awg', ?, '{}', ?, 'prf_d1_stats', 0)`, []byte{1}, now.Unix()); err != nil {
		t.Fatal(err)
	}
	binding := js.Global().Get("__d1")
	var stats FleetStatsOut
	var calls d1CallCount
	calls = countD1Queries(t, binding, "IngestStats", func() {
		stats, err = st.IngestStats(ctx, FleetStatsIn{NodeID: node.ID, Instance: "d1-instance", Session: 1, Seq: 1, Now: now, HourStart: now.Unix() / 3600 * 3600,
			Traffic:  []FleetTraffic{{CredID: "crd_d1_stats", InboundID: "inb_d1_stats", Up: 40, Down: 60}},
			Sessions: []FleetSessionRef{{CredID: "crd_d1_stats", InboundID: "inb_d1_stats", ConnectedAt: now.Add(-time.Minute)}},
			Certs:    []FleetInboundCert{{InboundID: "inb_d1_stats", Pin: "d1-stats-pin", NotAfter: now.Add(24 * time.Hour)}},
			Live: func(map[string]FleetCredRef) FleetLive {
				return FleetLive{Apply: true, SampleAt: now.Unix(), RxBps: 7, TxBps: 8, CPUPct: 9,
					UsersJSON: `{"usr_d1_stats":1699999940}`, DevicesJSON: `{"dev_d1_stats":1699999940}`, LiveJSON: `{"interval_end_unix":1700000000,"marker":"d1"}`}
			},
		})
	})
	if err != nil || stats.Duplicate {
		t.Fatalf("IngestStats() = %+v, %v", stats, err)
	}
	if calls.queries != 2 || calls.batches != 2 {
		t.Fatalf("IngestStats used %d D1 calls in %d batches, want 2 calls in 2 batches", calls.queries, calls.batches)
	}
	live, err := st.NodeLive(ctx, now, node.ID, true)
	if err != nil || len(live) != 1 || live[0].Session != 1 || live[0].RxBps != 7 || !strings.Contains(live[0].LiveJSON, "\"marker\":\"d1\"") {
		t.Fatalf("D1 NodeLive after stats = %+v, %v", live, err)
	}
	var deviceSeen, certNotAfter int64
	var certPin string
	if err := st.R.QueryRowContext(ctx, `SELECT last_seen_at FROM device WHERE id = 'dev_d1_stats'`).Scan(&deviceSeen); err != nil {
		t.Fatal(err)
	}
	if err := st.R.QueryRowContext(ctx, `SELECT cert_pin_sha256, cert_not_after FROM inbound WHERE id = 'inb_d1_stats'`).Scan(&certPin, &certNotAfter); err != nil {
		t.Fatal(err)
	}
	if deviceSeen != now.Add(-time.Minute).Unix() || certPin != "d1-stats-pin" || certNotAfter != now.Add(24*time.Hour).Unix() {
		t.Fatalf("D1 stats touch/certificate = %d / %q / %d", deviceSeen, certPin, certNotAfter)
	}
	t.Run("DeviceTrafficAndOnlineDevices", func(t *testing.T) {
		// the same batch added the traffic to the device and named it in node_live.devices, in the two round trips counted above
		var used int64
		var devices string
		if err := st.R.QueryRowContext(ctx, `SELECT used_bytes FROM device WHERE id = 'dev_d1_stats'`).Scan(&used); err != nil || used != 100 {
			t.Fatalf("D1 device used_bytes = %d, %v; want 100", used, err)
		}
		if err := st.R.QueryRowContext(ctx, `SELECT devices FROM node_live WHERE node_id = ?`, node.ID).Scan(&devices); err != nil || devices != `{"dev_d1_stats":1699999940}` {
			t.Fatalf("D1 node_live.devices = %q, %v", devices, err)
		}
		if _, err := st.W.ExecContext(ctx, `UPDATE node SET state = 'active', last_seen_at = ?, liveness_timeout_s = 90 WHERE id = ?`, now.Unix(), node.ID); err != nil {
			t.Fatal(err)
		}
		pairs, err := st.OnlineDevices(ctx, now)
		if err != nil || len(pairs) != 1 || pairs[0] != [2]string{"dev_d1_stats", node.ID} {
			t.Fatalf("D1 OnlineDevices = %v, %v", pairs, err)
		}
		data, err := st.Access().SubscriptionData(ctx, "usr_d1_stats", now, false, now, nil)
		if err != nil || len(data.OnlineDevices["dev_d1_stats"]) != 1 || data.OnlineDevices["dev_d1_stats"][0] != node.ID {
			t.Fatalf("D1 SubscriptionData.OnlineDevices = %v, %v", data.OnlineDevices, err)
		}
	})
	var duplicate bool
	calls = countD1Queries(t, binding, "IngestEvent", func() {
		duplicate, err = st.IngestEvent(ctx, node.ID, "d1-instance", 2, now, EventRow{Time: now, Severity: 1, Code: "edge.smoke.event"})
	})
	if err != nil || duplicate {
		t.Fatalf("IngestEvent() = duplicate %v, %v", duplicate, err)
	}
	if calls.queries != 1 || calls.batches != 1 {
		t.Fatalf("IngestEvent used %d D1 calls in %d batches, want 1 call in 1 batch", calls.queries, calls.batches)
	}
	calls = countD1Queries(t, binding, "NodeHello", func() {
		_, acked, helloErr := st.NodeHello(ctx, node.ID, 2, HelloInfo{AgentVersion: "test", Instance: "d1-instance"}, now)
		if helloErr != nil {
			err = helloErr
			return
		}
		if acked != 2 {
			err = errors.New("NodeHello did not return the committed sequence")
		}
	})
	if err != nil {
		t.Fatalf("NodeHello() = %v", err)
	}
	if calls.queries != 1 || calls.batches != 1 {
		t.Fatalf("NodeHello used %d D1 calls in %d batches, want 1 call in 1 batch", calls.queries, calls.batches)
	}
	reset, err := st.NodeLive(ctx, now, node.ID, true)
	if err != nil || len(reset) != 1 || reset[0].Session != 2 || reset[0].LiveJSON != "{}" {
		t.Fatalf("D1 NodeHello did not replace node_live: %+v, %v", reset, err)
	}

	enrolled, err := st.CreateEnrollment(ctx, &NodeRow{ID: "nod_d1_enroll", Name: "d1-enroll", Address: "example.com"}, "", []byte("d1-enroll-token"), "adm_test", now, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	result, err := st.Enroll(ctx, []byte("d1-enroll-token"), []byte("d1-key"), now, false, func(nodeID string) (CertRow, error) {
		return CertRow{Serial: "serial-d1", NodeID: nodeID, CAID: "cas_d1", PEM: "certificate", NotBefore: now,
			NotAfter: now.Add(24 * time.Hour), IssuedAt: now}, nil
	})
	if err != nil || result.NodeID != enrolled.ID || result.Replay {
		t.Fatalf("Enroll() = %+v, %v", result, err)
	}
	profileID := "prf_d1_applied"
	if err := st.Access().CreateProfile(ctx, AccessProfile{ID: profileID, Protocol: "awg", Name: "d1-applied", SettingsJSON: "{}", CreatedAt: now}); err != nil {
		t.Fatalf("CreateProfile() for NodeApplied: %v", err)
	}
	if err := st.Access().CreateInbound(ctx, AccessInbound{ID: "inb_d1_applied", ProfileID: profileID, NodeID: enrolled.ID, Enabled: true, CreatedAt: now}); err != nil {
		t.Fatalf("CreateInbound() for NodeApplied: %v", err)
	}
	calls = countD1Queries(t, binding, "NodeApplied", func() {
		err = st.NodeApplied(ctx, enrolled.ID, 1, false, 1, "hash", []InboundApplied{{ID: "inb_d1_applied", State: "active", Error: "", SpecHash: "d1-spec"}}, now)
	})
	if err != nil {
		t.Fatalf("NodeApplied transaction on D1: %v", err)
	}
	if calls.queries != 1 || calls.batches != 1 {
		t.Fatalf("NodeApplied used %d D1 calls in %d batches, want 1 call in 1 batch", calls.queries, calls.batches)
	}
	if err := st.SkipSeq(ctx, enrolled.ID, "d1-instance", 3, now); err != nil {
		t.Fatalf("write-only SkipSeq batch on D1: %v", err)
	}
	renewed := CertRow{Serial: "serial-renewed", NodeID: enrolled.ID, CAID: "cas_d1", PEM: "renewed", NotBefore: now, NotAfter: now.Add(48 * time.Hour), IssuedAt: now}
	calls = countD1Queries(t, binding, "RenewCert", func() { err = st.RenewCert(ctx, renewed, "serial-d1", now, time.Minute) })
	if err != nil {
		t.Fatalf("guarded RenewCert batch on D1: %v", err)
	}
	if calls.queries != 1 || calls.batches != 1 {
		t.Fatalf("RenewCert used %d D1 calls in %d batches, want 1 call in 1 batch (guard + insert + two updates)", calls.queries, calls.batches)
	}
	// A refusal (the presenting certificate is not valid for the node) is one batch too, writes nothing and maps to ErrRenewRefused.
	refused := renewed
	refused.Serial = "serial-refused"
	calls = countD1Queries(t, binding, "RenewCertRefused", func() { err = st.RenewCert(ctx, refused, "serial-unknown", now, time.Minute) })
	if !errors.Is(err, ErrRenewRefused) {
		t.Fatalf("RenewCert from an unknown certificate = %v, want ErrRenewRefused", err)
	}
	if calls.queries != 1 || calls.batches != 1 {
		t.Fatalf("refused RenewCert used %d D1 calls in %d batches, want 1 call in 1 batch", calls.queries, calls.batches)
	}
	var written int
	if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM node_cert WHERE serial = 'serial-refused'`).Scan(&written); err != nil || written != 0 {
		t.Fatalf("refused certificate rows = %d, %v, want 0", written, err)
	}
	if err := st.SetSubscriptionHostSettings(ctx, map[string]string{SubHostNextSetting: enrolled.ID}); err != nil {
		t.Fatal(err)
	}
	if err := st.RetireNode(ctx, enrolled.ID, now); !errors.Is(err, ErrSubHostInUse) {
		t.Fatalf("RetireNode on assigned successor = %v, want ErrSubHostInUse", err)
	}
	if err := st.SetSubscriptionHostSettings(ctx, nil, SubHostNextSetting); err != nil {
		t.Fatal(err)
	}
	calls = countD1Queries(t, binding, "RetireNode", func() { err = st.RetireNode(ctx, enrolled.ID, now) })
	if err != nil {
		t.Fatalf("RetireNode() = %v", err)
	}
	if calls.queries != 1 || calls.batches != 1 {
		t.Fatalf("RetireNode used %d D1 calls in %d batches, want 1 call in 1 batch", calls.queries, calls.batches)
	}
}

func TestD1NodeLiveSessionGuardsAndDuplicateStats(t *testing.T) {
	st := openD1Store(t)
	ctx := context.Background()
	now := time.Unix(1_700_000_100, 0).UTC()
	node, err := st.CreateEnrollment(ctx, &NodeRow{ID: "nod_d1_live_guards", Name: "d1-live-guards", Address: "example.com"},
		"", []byte("d1-live-guards-token"), "adm_test", now, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.NodeHello(ctx, node.ID, 1, HelloInfo{Instance: "instance-one"}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.NodeDisconnected(ctx, node.ID, 1, now, now.Add(time.Second)); err != nil {
		t.Fatalf("own NodeDisconnected() = %v", err)
	}
	rows, err := st.NodeLive(ctx, now.Add(time.Second), node.ID, true)
	if err != nil || len(rows) != 1 || rows[0].Exists {
		t.Fatalf("own disconnect left node_live row: %+v, %v", rows, err)
	}
	if _, _, err := st.NodeHello(ctx, node.ID, 2, HelloInfo{Instance: "instance-two"}, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := st.NodeDisconnected(ctx, node.ID, 1, now, now.Add(3*time.Second)); err != nil {
		t.Fatalf("foreign NodeDisconnected() = %v", err)
	}
	foreign, err := st.IngestStats(ctx, FleetStatsIn{NodeID: node.ID, Instance: "instance-two", Session: 1, Seq: 1,
		Now: now.Add(4 * time.Second), HourStart: now.Unix() / 3600 * 3600,
		Live: func(map[string]FleetCredRef) FleetLive {
			return FleetLive{Apply: true, UsersJSON: `{"usr_foreign":1}`, LiveJSON: `{"marker":"foreign"}`}
		},
	})
	if err != nil || foreign.Duplicate {
		t.Fatalf("foreign-session stats = %+v, %v", foreign, err)
	}
	rows, err = st.NodeLive(ctx, now.Add(4*time.Second), node.ID, true)
	if err != nil || len(rows) != 1 || !rows[0].Exists || rows[0].Session != 2 || rows[0].LiveJSON != "{}" {
		t.Fatalf("foreign session changed node_live: %+v, %v", rows, err)
	}

	binding := js.Global().Get("__d1")
	var duplicate FleetStatsOut
	calls := countD1Queries(t, binding, "IngestStatsDuplicate", func() {
		duplicate, err = st.IngestStats(ctx, FleetStatsIn{NodeID: node.ID, Instance: "instance-two", Session: 2, Seq: 1,
			Now: now.Add(5 * time.Second), HourStart: now.Unix() / 3600 * 3600,
			Live: func(map[string]FleetCredRef) FleetLive {
				return FleetLive{Apply: true, UsersJSON: `{"usr_duplicate":1}`, LiveJSON: `{"marker":"duplicate"}`}
			},
		})
	})
	if err != nil || !duplicate.Duplicate {
		t.Fatalf("duplicate D1 stats = %+v, %v", duplicate, err)
	}
	if calls.queries != 1 || calls.batches != 1 {
		t.Fatalf("duplicate IngestStats used %d calls in %d batches, want one read batch and no write batch", calls.queries, calls.batches)
	}
	rows, err = st.NodeLive(ctx, now.Add(5*time.Second), node.ID, true)
	if err != nil || len(rows) != 1 || rows[0].Session != 2 || rows[0].LiveJSON != "{}" {
		t.Fatalf("duplicate stats changed node_live: %+v, %v", rows, err)
	}
}

func TestD1PortChecksStorage(t *testing.T) {
	portCheckStoreProof(t, openD1Store(t))
}

func TestD1UDPPathLossStorage(t *testing.T) {
	udpPathLossStoreProof(t, openD1Store(t))
}

func TestD1PortChecksUseOneStatement(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, created_at)
		VALUES ('nod_port_count', 'node-port-count', '203.0.113.12', 1)`); err != nil {
		t.Fatal(err)
	}
	checks := []PortCheck{
		{NodeID: "nod_port_count", Port: 443, Address: "203.0.113.12", Sent: 300, Got: 300, Verdict: "ok", Sender: "panel", CheckedAt: time.Unix(100, 0)},
		{NodeID: "nod_port_count", Port: 2053, Address: "203.0.113.12", Sent: 300, Got: 290, Verdict: "lossy", Sender: "nod_sender", CheckedAt: time.Unix(100, 0)},
	}
	binding := js.Global().Get("__d1")
	var err error
	calls := countD1Queries(t, binding, "PutPortChecks", func() { err = st.PutPortChecks(ctx, checks) })
	if err != nil {
		t.Fatal(err)
	}
	if calls.queries != 1 || calls.batches != 0 {
		t.Fatalf("PutPortChecks used %d sequential queries and %d batches, want one statement", calls.queries, calls.batches)
	}
	var rows []PortCheck
	calls = countD1Queries(t, binding, "PortChecks", func() { rows, err = st.PortChecks(ctx, "nod_port_count") })
	if err != nil || len(rows) != 2 {
		t.Fatalf("PortChecks() = %+v, %v", rows, err)
	}
	if calls.queries != 1 || calls.batches != 0 {
		t.Fatalf("PortChecks used %d sequential queries and %d batches, want one read", calls.queries, calls.batches)
	}
}

func TestD1AnnouncementStorage(t *testing.T) {
	announcementStoreProof(t, openD1Store(t))
}

func TestD1SubscriptionLarge(t *testing.T) {
	subscriptionLargeProof(t, openD1Store(t))
}

func TestD1SubMirrorStorage(t *testing.T) {
	subMirrorStoreProof(t, openD1Store(t))
	subMirrorBatchProof(t, openD1Store(t))
	subMirrorChosenProof(t, openD1Store(t))
}

func TestD1TCPChecksStorage(t *testing.T) {
	tcpCheckStoreProof(t, openD1Store(t))
}

func TestD1PutTCPChecksUsesOneBatch(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, created_at)
		VALUES ('nod_tcp_count', 'node-tcp-count', '203.0.113.13', 1)`); err != nil {
		t.Fatal(err)
	}
	checks := []TCPCheck{
		{Port: 80, Role: "acme", Verdict: "ours", Sender: "panel", CheckedAt: time.Unix(100, 0)},
		{Port: 443, Role: "site", ALPN: true, Profile: "alice-hy2", Verdict: "ours", Sender: "panel", CheckedAt: time.Unix(100, 0)},
	}
	binding := js.Global().Get("__d1")
	var err error
	calls := countD1Queries(t, binding, "PutTCPChecks", func() { err = st.PutTCPChecks(ctx, "nod_tcp_count", checks) })
	if err != nil {
		t.Fatal(err)
	}
	if calls.queries != 1 || calls.batches != 1 {
		t.Fatalf("PutTCPChecks used %d sequential queries and %d batches, want one batch", calls.queries, calls.batches)
	}
	var rows []TCPCheck
	calls = countD1Queries(t, binding, "TCPChecks", func() { rows, err = st.TCPChecks(ctx, "nod_tcp_count") })
	if err != nil || len(rows) != 2 {
		t.Fatalf("TCPChecks() = %+v, %v", rows, err)
	}
	if calls.queries != 1 || calls.batches != 0 {
		t.Fatalf("TCPChecks used %d sequential queries and %d batches, want one read", calls.queries, calls.batches)
	}
}

func TestD1ResetUserPeriodDoesNotOverwriteANewerPeriod(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	oldPeriod := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	currentPeriod := oldPeriod.AddDate(0, 1, 0)
	stalePeriod := currentPeriod.AddDate(0, 1, 0)
	groupID, userID := NewID("grp_"), NewID("usr_")
	if err := st.Access().CreateGroup(ctx, AccessGroup{ID: groupID, Name: "alice", CreatedAt: oldPeriod}); err != nil {
		t.Fatal(err)
	}
	user := AccessUser{
		ID: userID, Name: "alice", GroupID: groupID, Status: "active", AppHapp: true, AppAmnezia: true,
		AllNodes: true, QuotaReset: "month", PeriodStart: oldPeriod, DeviceLimit: 5,
		SubTokenHash: []byte("alice-token-hash"), SubTokenEnc: []byte("sealed"), CreatedAt: oldPeriod,
	}
	if err := st.Access().CreateUser(ctx, user, AccessDevice{}, nil); err != nil {
		t.Fatal(err)
	}
	a := st.Access()
	if _, err := a.ResetUserPeriod(ctx, userID, oldPeriod, currentPeriod, currentPeriod); err != nil {
		t.Fatal(err)
	}
	if err := a.AddUsage(ctx, userID, 123); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ResetUserPeriod(ctx, userID, oldPeriod, stalePeriod, stalePeriod); err != nil {
		t.Fatal(err)
	}
	var periodStart, usedBytes int64
	var status string
	if err := st.R.QueryRowContext(ctx, `SELECT period_start, used_bytes, status FROM user WHERE id = ?`, userID).
		Scan(&periodStart, &usedBytes, &status); err != nil {
		t.Fatal(err)
	}
	if periodStart != currentPeriod.Unix() || usedBytes != 123 || status != "active" {
		t.Fatalf("stale reset left period=%d usage=%d status=%q; want period=%d usage=123 status=active",
			periodStart, usedBytes, status, currentPeriod.Unix())
	}
}

func TestD1AdminTrafficResetDoesNotDependOnStalePeriodStart(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	oldPeriod := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	currentPeriod := oldPeriod.AddDate(0, 1, 0)
	groupID, userID := NewID("grp_"), NewID("usr_")
	if err := st.Access().CreateGroup(ctx, AccessGroup{ID: groupID, Name: "alice", CreatedAt: oldPeriod}); err != nil {
		t.Fatal(err)
	}
	user := AccessUser{
		ID: userID, Name: "alice", GroupID: groupID, Status: "active", AppHapp: true, AppAmnezia: true,
		AllNodes: true, QuotaReset: "month", PeriodStart: oldPeriod, DeviceLimit: 5,
		SubTokenHash: []byte("alice-token-hash"), SubTokenEnc: []byte("sealed"), CreatedAt: oldPeriod,
	}
	if err := st.Access().CreateUser(ctx, user, AccessDevice{}, nil); err != nil {
		t.Fatal(err)
	}
	a := st.Access()
	if err := a.AddUsage(ctx, userID, 123); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ResetUserPeriod(ctx, userID, oldPeriod, currentPeriod, currentPeriod); err != nil {
		t.Fatal(err)
	}
	if err := a.AddUsage(ctx, userID, 321); err != nil {
		t.Fatal(err)
	}
	if err := a.ResetUserTraffic(ctx, userID, "active"); err != nil {
		t.Fatal(err)
	}
	var periodStart, usedBytes int64
	var status string
	if err := st.R.QueryRowContext(ctx, `SELECT period_start, used_bytes, status FROM user WHERE id = ?`, userID).
		Scan(&periodStart, &usedBytes, &status); err != nil {
		t.Fatal(err)
	}
	if periodStart != currentPeriod.Unix() || usedBytes != 0 || status != "active" {
		t.Fatalf("admin reset left period=%d usage=%d status=%q; want period=%d usage=0 status=active",
			periodStart, usedBytes, status, currentPeriod.Unix())
	}
}

type d1CallCount struct{ queries, batches int }

func countD1Queries(t *testing.T, binding js.Value, label string, run func()) d1CallCount {
	t.Helper()
	binding.Call("__beginQueryCount", label)
	run()
	counts := binding.Call("__endQueryCount")
	return d1CallCount{queries: counts.Get("sequentialQueries").Int(), batches: counts.Get("batchCalls").Int()}
}

func TestD1NodeOrder(t *testing.T) {
	exerciseNodeOrder(t, openD1Store(t))
}

func TestD1ProfileOrder(t *testing.T) {
	exerciseProfileOrder(t, openD1Store(t))
}

func TestD1GiveResolver(t *testing.T) {
	exerciseGiveResolver(t, openD1Store(t))
}

func TestD1NodeResolverState(t *testing.T) {
	st := openD1Store(t)
	exerciseNodeResolverState(t, st)
	// The list of node cards takes the reports with the live rows: one call, however many nodes.
	var rows []NodeLiveRow
	var err error
	calls := countD1Queries(t, js.Global().Get("__d1"), "NodeLiveWithResolver", func() {
		rows, err = st.NodeLive(context.Background(), time.Now(), "", true)
	})
	if err != nil || len(rows) != 3 || calls.queries != 1 {
		t.Fatalf("NodeLive: %d rows in %d D1 calls, %v", len(rows), calls.queries, err)
	}
}

func openD1Store(t *testing.T) *Store {
	t.Helper()
	binding := js.Global().Get("__d1")
	binding.Call("__reset")
	st, err := OpenD1(context.Background(), binding)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestD1NodeDesiredStoresSentDigest(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, created_at) VALUES ('nod_digest', 'node-digest', '203.0.113.10', 1)`); err != nil {
		t.Fatal(err)
	}
	digest := []byte(`{"r":8,"h":"sent-state"}`)
	if err := st.NodeDesired(ctx, "nod_digest", 8, "sent-state", digest); err != nil {
		t.Fatal(err)
	}
	node, gotDigest, err := st.NodeWithSentDigest(ctx, "nod_digest")
	if err != nil {
		t.Fatal(err)
	}
	if node.DesiredRevision != 8 || node.DesiredHash != "sent-state" || string(gotDigest) != string(digest) {
		t.Fatalf("node with sent digest = %+v/%q", node, gotDigest)
	}
}

func TestD1HealthSignalsUsesOneReadBatch(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	now := time.Date(2026, 10, 7, 12, 40, 0, 0, time.UTC)
	seedHealthSignals(t, st, now)
	seedTorrentEvents(t, st, now)

	binding := js.Global().Get("__d1")
	var got HealthSignalBatch
	var err error
	calls := countD1Queries(t, binding, "HealthSignals", func() {
		got, err = st.HealthSignals(ctx, now)
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.queries != 1 || calls.batches != 1 {
		t.Fatalf("HealthSignals used %d D1 calls in %d batches, want 1 call in 1 read batch", calls.queries, calls.batches)
	}
	if len(got.Users) != 3 || len(got.AWGDevices) != 1 || len(got.NodeHours) != 8 {
		t.Fatalf("signals = users %d, AWG devices %d, node hours %d", len(got.Users), len(got.AWGDevices), len(got.NodeHours))
	}
	if len(got.Torrents) != 1 || got.Torrents[0].NodeID != "nod_signals" || got.Torrents[0].Count != 2 {
		t.Fatalf("torrent signals = %+v, want only evidence-qualified attempts on nod_signals", got.Torrents)
	}
}

func TestD1BatchGuard(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	if _, err := st.W.ExecContext(ctx, `CREATE TABLE batch_guard_values (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.batch(ctx,
		Stmt{Query: `INSERT INTO batch_guard_values (id) VALUES (1)`},
		guard(`0`),
	); !errors.Is(err, errGuard) {
		t.Fatalf("false guard error = %v, want errGuard", err)
	}
	var count int
	if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM batch_guard_values`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("failed guard left %d earlier writes", count)
	}

	if _, err := st.batch(ctx, guard(`NULL`)); !errors.Is(err, errGuard) {
		t.Fatalf("NULL guard error = %v, want errGuard", err)
	}
	if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM batch_guard_values`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("NULL guard left %d writes", count)
	}

	if _, err := st.batch(ctx,
		guard(`1`),
		Stmt{Query: `INSERT INTO batch_guard_values (id) VALUES (2)`},
	); err != nil {
		t.Fatalf("true guard failed: %v", err)
	}
	if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM batch_guard_values`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("true guard left %d writes, want one", count)
	}
}

func TestD1RewrittenAuthStoreMethods(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	tokenHash := []byte("setup-auth")
	t.Run("PutSetupToken", func(t *testing.T) {
		if err := st.PutSetupToken(ctx, tokenHash, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("AuthCeremonyCAS", func(t *testing.T) {
		row := AuthCeremony{ID: "ceremony_edge_cas", Kind: "setup-password", SessionData: "{}", ExpiresAt: now.Add(time.Minute)}
		if err := st.PutAuthCeremony(ctx, row, now, 8, 100); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetAuthCeremony(ctx, row.ID, now)
		if err != nil || got.Tries != 0 {
			t.Fatalf("get: %+v %v", got, err)
		}
		if changed, err := st.FailAuthCeremony(ctx, row.ID, 3); err != nil || !changed {
			t.Fatalf("fail: changed=%v err=%v", changed, err)
		}
		got, err = st.GetAuthCeremony(ctx, row.ID, now)
		if err != nil || got.Tries != 1 {
			t.Fatalf("get after failure: %+v %v", got, err)
		}
		if consumed, err := st.ConsumeAuthCeremony(ctx, row.ID); err != nil || !consumed {
			t.Fatalf("consume after a wrong code: consumed=%v err=%v", consumed, err)
		}
		row.ID = "ceremony_edge_max"
		if err := st.PutAuthCeremony(ctx, row, now, 8, 100); err != nil {
			t.Fatal(err)
		}
		if changed, err := st.FailAuthCeremony(ctx, row.ID, 1); err != nil || !changed {
			t.Fatalf("maximum failure: changed=%v err=%v", changed, err)
		}
		if _, err := st.GetAuthCeremony(ctx, row.ID, now); !errors.Is(err, ErrAuthCeremonyNotFound) {
			t.Fatalf("ceremony after maximum failure: %v", err)
		}
	})
	a := Admin{ID: NewID("adm_"), DisplayName: "Owner", Role: RoleOwner, UserHandle: []byte("owner-handle")}
	pk := Passkey{ID: NewID("pk_"), AdminID: a.ID, CredentialID: []byte("owner-credential"), PublicKey: []byte("key"), Name: "Primary"}
	t.Run("CreateFirstAdmin", func(t *testing.T) {
		if err := st.CreateFirstAdmin(ctx, tokenHash, now, a, pk); err != nil {
			t.Fatalf("create: %v", err)
		}
		if err := st.CreateFirstAdmin(ctx, tokenHash, now, Admin{ID: "adm_second", DisplayName: "Second", Role: RoleOwner, UserHandle: []byte("other")}, Passkey{ID: "pk_second", AdminID: "adm_second", CredentialID: []byte("other-cred"), PublicKey: []byte("key")}); !errors.Is(err, ErrSetupClosed) {
			t.Fatalf("reused setup token: %v", err)
		}
	})
	t.Run("AddPassword", func(t *testing.T) {
		if err := st.AddPassword(ctx, PasswordCred{AdminID: a.ID, Login: "owner", Hash: "hash-one", TOTPSecret: []byte("sealed"), TOTPStep: 7}, now); err != nil {
			t.Fatalf("add: %v", err)
		}
		if err := st.AddPassword(ctx, PasswordCred{AdminID: a.ID, Login: "owner", Hash: "hash-two", TOTPSecret: []byte("sealed"), TOTPStep: 8}, now); !errors.Is(err, ErrAccessExists) {
			t.Fatalf("existing credential: %v", err)
		}
	})
	t.Run("UpgradePasswordHash", func(t *testing.T) {
		if changed, err := st.UpgradePasswordHash(ctx, a.ID, "wrong", "hash-wrong"); err != nil || changed {
			t.Fatalf("wrong old hash: changed=%v err=%v", changed, err)
		}
		if got, err := st.PasswordByAdmin(ctx, a.ID); err != nil || got.Hash != "hash-one" {
			t.Fatalf("credential after wrong old hash: %+v err=%v", got, err)
		}
		if changed, err := st.UpgradePasswordHash(ctx, a.ID, "hash-one", "hash-upgraded"); err != nil || !changed {
			t.Fatalf("right old hash: changed=%v err=%v", changed, err)
		}
		if got, err := st.PasswordByAdmin(ctx, a.ID); err != nil || got.Hash != "hash-upgraded" {
			t.Fatalf("credential after upgrade: %+v err=%v", got, err)
		}
		if changed, err := st.UpgradePasswordHash(ctx, "adm_unknown", "hash-one", "hash-upgraded"); err != nil || changed {
			t.Fatalf("unknown admin: changed=%v err=%v", changed, err)
		}
	})
	t.Run("RecordLoginFailure", func(t *testing.T) {
		if _, err := st.RecordLoginFailure(ctx, "owner", now, 3, time.Hour, time.Minute); err != nil {
			t.Fatal(err)
		}
		if err := st.ReleaseLoginFailure(ctx, "owner", 3); err != nil {
			t.Fatalf("release reserved failure: %v", err)
		}
		cred, err := st.PasswordByAdmin(ctx, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.RecordLoginFailure(ctx, "owner", now, 3, time.Hour, time.Minute); err != nil {
			t.Fatal(err)
		}
		sess := Session{TokenHash: []byte("session-clears-failures"), AdminID: a.ID, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}
		if err := st.CreatePasswordSession(ctx, sess, cred, "owner", "code:owner"); err != nil {
			t.Fatalf("create session and clear prior failures: %v", err)
		}
		if failure, err := st.LoginFailures(ctx, "owner", now, time.Hour); err != nil || failure.Failures != 0 {
			t.Fatalf("successful password session left failures: %+v, %v", failure, err)
		}
		if err := st.DeleteSession(ctx, sess.TokenHash); err != nil {
			t.Fatalf("delete verification session: %v", err)
		}
		for range 3 {
			if _, err := st.RecordLoginFailure(ctx, "owner", now, 3, time.Hour, time.Minute); err != nil {
				t.Fatal(err)
			}
		}
		if failure, err := st.LockLoginFailure(ctx, "owner", 3, now, time.Hour, time.Minute); err != nil || !failure.Locked(now) {
			t.Fatalf("lock reserved failures: %+v, %v", failure, err)
		}
		if err := st.ClearLoginFailures(ctx, "owner"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("PasswordSessionLockout", func(t *testing.T) {
		for range 3 {
			if _, err := st.RecordLoginFailure(ctx, "owner", now, 3, time.Hour, time.Minute); err != nil {
				t.Fatal(err)
			}
		}
		cred, err := st.PasswordByAdmin(ctx, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		sess := Session{TokenHash: []byte("locked-session"), AdminID: a.ID, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}
		if err := st.CreatePasswordSession(ctx, sess, cred, "owner", "code:owner"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("CreatePasswordSession under lock: %v", err)
		}
	})
	if _, err := st.W.ExecContext(ctx, `INSERT INTO session (token_hash, admin_id, created_at, last_seen_at, expires_at, ip, user_agent) VALUES (?, ?, ?, ?, ?, '', '')`, []byte("session-one"), a.ID, now.Unix(), now.Unix(), now.Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	t.Run("ResetPasswordLogin", func(t *testing.T) {
		for _, k := range []string{"pair:owner|203.0.113.1", "pair:owner|2001:db8::/64", "pair:owner2|203.0.113.1"} {
			if _, err := st.RecordLoginFailure(ctx, k, now, 5, time.Hour, time.Minute); err != nil {
				t.Fatal(err)
			}
		}
		ended, err := st.ResetPasswordLogin(ctx, PasswordCred{AdminID: a.ID, Login: "owner", Hash: "hash-reset", TOTPSecret: []byte("sealed-new"), TOTPStep: 3}, false,
			[]string{"owner"}, []string{"pair:owner|"}, now.Add(time.Minute), AuditEntry{Actor: a.ID, Action: "reset_login", Result: "ok"})
		if err != nil || ended != 1 {
			t.Fatalf("update: ended=%d err=%v", ended, err)
		}
		if got, err := st.PasswordByAdmin(ctx, a.ID); err != nil || got.Hash != "hash-reset" || got.TOTPStep != 7 {
			t.Fatalf("credential: %+v %v", got, err)
		}
		if failure, err := st.LoginFailures(ctx, "owner", now.Add(time.Minute), time.Hour); err != nil || failure.Failures != 0 {
			t.Fatalf("lock clear: %+v %v", failure, err)
		}
		for k, want := range map[string]int{"pair:owner|203.0.113.1": 0, "pair:owner|2001:db8::/64": 0, "pair:owner2|203.0.113.1": 1} {
			if failure, err := st.LoginFailures(ctx, k, now.Add(time.Minute), time.Hour); err != nil || failure.Failures != want {
				t.Fatalf("prefix clear %s: %+v %v, want %d", k, failure, err, want)
			}
		}
		if rows, err := st.ListAudit(ctx, "", 0, 10); err != nil || len(rows) != 1 || rows[0].Action != "reset_login" {
			t.Fatalf("audit: %+v %v", rows, err)
		}
	})
	t.Run("DeletePasskey", func(t *testing.T) {
		if _, err := st.DeletePasskey(ctx, a.ID, pk.ID, nil, now); err != nil {
			t.Fatalf("with password fallback: %v", err)
		}
	})

	if _, err := st.W.ExecContext(ctx, `INSERT INTO admin (id, display_name, role, user_handle, created_at) VALUES (?, ?, ?, ?, ?)`, "adm_helper", "Helper", RoleHelper, []byte("helper-handle"), now.Unix()); err != nil {
		t.Fatal(err)
	}
	t.Run("ResetPasswordLoginCreate", func(t *testing.T) {
		ended, err := st.ResetPasswordLogin(ctx, PasswordCred{AdminID: "adm_helper", Login: "helper", Hash: "helper-hash", TOTPSecret: []byte("helper-secret")}, true,
			nil, nil, now.Add(2*time.Minute), AuditEntry{Actor: "cli", Action: "reset_login", Result: "ok"})
		if err != nil || ended != 0 {
			t.Fatalf("create: ended=%d err=%v", ended, err)
		}
		if got, err := st.PasswordByLogin(ctx, "helper"); err != nil || got.AdminID != "adm_helper" || got.Hash != "helper-hash" {
			t.Fatalf("created credential: %+v %v", got, err)
		}
	})

	t.Run("CreateFirstAdminPassword", func(t *testing.T) {
		fresh := openD1Store(t)
		if err := fresh.PutSetupToken(ctx, []byte("setup-password"), now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		admin := Admin{ID: NewID("adm_"), DisplayName: "Password owner", Role: RoleOwner, UserHandle: []byte("password-handle")}
		if err := fresh.CreateFirstAdminPassword(ctx, []byte("setup-password"), now, admin, PasswordCred{Login: "first", Hash: "first-hash", TOTPSecret: []byte("secret")}); err != nil {
			t.Fatal(err)
		}
		if cred, err := fresh.PasswordByLogin(ctx, "first"); err != nil || cred.AdminID != admin.ID {
			t.Fatalf("CreateFirstAdminPassword: %+v %v", cred, err)
		}
	})
	t.Run("AuthCeremonyClassBudgets", func(t *testing.T) {
		fresh := openD1Store(t)
		put := func(id, kind, source string) error {
			return fresh.PutAuthCeremony(ctx, AuthCeremony{
				ID: id, Kind: kind, Source: source, SessionData: "{}", ExpiresAt: now.Add(time.Minute),
			}, now, 2, 2)
		}
		for _, row := range [][3]string{{"anon_b", "login", "source_a"}, {"anon_a", "setup", "source_b"}} {
			if err := put(row[0], row[1], row[2]); err != nil {
				t.Fatal(err)
			}
		}
		if err := put("anon_c", "login", "source_c"); err != nil {
			t.Fatalf("anonymous insert at capacity: %v", err)
		}
		if _, err := fresh.GetAuthCeremony(ctx, "anon_b", now); !errors.Is(err, ErrAuthCeremonyNotFound) {
			t.Fatalf("oldest login ceremony survived: %v", err)
		}
		if _, err := fresh.GetAuthCeremony(ctx, "anon_a", now); err != nil {
			t.Fatalf("setup ceremony was evicted: %v", err)
		}
		full := openD1Store(t)
		for _, row := range [][3]string{{"setup_one", "setup", "source_a"}, {"setup_two", "setup-password", "source_b"}} {
			if err := full.PutAuthCeremony(ctx, AuthCeremony{
				ID: row[0], Kind: row[1], Source: row[2], SessionData: "{}", ExpiresAt: now.Add(time.Minute),
			}, now, 2, 2); err != nil {
				t.Fatal(err)
			}
		}
		if err := full.PutAuthCeremony(ctx, AuthCeremony{
			ID: "login_when_no_login_can_be_evicted", Kind: "login", Source: "source_c", SessionData: "{}", ExpiresAt: now.Add(time.Minute),
		}, now, 2, 2); !errors.Is(err, ErrAuthCeremonyLimit) {
			t.Fatalf("login insertion into a full non-login class = %v, want limit", err)
		}
		for _, id := range []string{"setup_one", "setup_two"} {
			if _, err := full.GetAuthCeremony(ctx, id, now); err != nil {
				t.Errorf("non-login ceremony %q was evicted: %v", id, err)
			}
		}
		for _, row := range [][3]string{{"bound_a", "stepup", "source_b"}, {"bound_b", "totp-enroll", "source_b"}} {
			if err := put(row[0], row[1], row[2]); err != nil {
				t.Fatalf("session-bound insert with a full anonymous class: %v", err)
			}
		}
		if err := put("bound_c", "add-passkey", "source_c"); !errors.Is(err, ErrAuthCeremonyLimit) {
			t.Fatalf("session-bound capacity: %v", err)
		}
	})
}

func TestD1RewrittenTokenAndMCPPlanMethods(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	if _, err := st.W.ExecContext(ctx, `INSERT INTO admin (id, display_name, role, user_handle, created_at) VALUES ('adm_owner', 'Owner', 'owner', x'01', ?)`, now.Unix()); err != nil {
		t.Fatal(err)
	}
	newToken := func(id, name string) APIToken {
		t.Helper()
		return APIToken{ID: id, Name: name, Profile: ProfileAdmin, Hint: "wxyz", RatePerMin: 60, CreatedBy: "adm_owner", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	}
	token := newToken("tok_one", "one")
	t.Run("CreateAPIToken", func(t *testing.T) {
		if err := st.CreateAPIToken(ctx, token, []byte("secret-hash-one")); err != nil {
			t.Fatalf("create: %v", err)
		}
		if err := st.CreateAPIToken(ctx, newToken("tok_dup", "one"), []byte("secret-hash-dup")); !errors.Is(err, ErrNameTaken) {
			t.Fatalf("duplicate name: %v", err)
		}
	})
	plan := MCPPlan{ID: "pln_decide", TokenID: token.ID, Tool: "approval_tool", ParamsJSON: "{}", ConfirmHash: []byte("confirm-decide"),
		NeedsApproval: true, Status: PlanAwaiting, CreatedAt: now}
	t.Run("CreateMCPPlan", func(t *testing.T) {
		if err := st.CreateMCPPlan(ctx, plan, 5, 5); err != nil {
			t.Fatalf("create: %v", err)
		}
		gotPlan, err := st.GetMCPPlan(ctx, plan.ID)
		if err != nil || gotPlan.Status != PlanAwaiting || gotPlan.TokenName != token.Name {
			t.Fatalf("created plan: %+v %v", gotPlan, err)
		}
	})
	t.Run("DecideMCPPlan", func(t *testing.T) {
		decided, err := st.DecideMCPPlan(ctx, plan.ID, "adm_owner", false, now.Add(time.Minute))
		if err != nil || decided.Status != PlanRejected || decided.DecidedByName != "Owner" {
			t.Fatalf("decide: %+v %v", decided, err)
		}
	})

	paramsHash := sha256.Sum256([]byte("{}"))
	confirmHash := sha256.Sum256([]byte("confirm-secret"))
	secretPlan := MCPPlan{ID: "pln_secret", TokenID: token.ID, Tool: "node_install", ParamsJSON: "{}", ParamsHash: paramsHash[:], ConfirmHash: confirmHash[:],
		NeedsApproval: true, Status: PlanAwaiting, CreatedAt: now}
	t.Run("CreateMCPPlanAwaiting", func(t *testing.T) {
		if err := st.CreateMCPPlan(ctx, secretPlan, 5, 5); err != nil {
			t.Fatalf("create awaiting: %v", err)
		}
	})
	t.Run("ApproveMCPPlanWithSecret", func(t *testing.T) {
		approved, err := st.ApproveMCPPlanWithSecret(ctx, secretPlan.ID, "adm_owner", []byte("sealed-owner-secret"), now.Add(time.Minute))
		if err != nil || approved.Status != PlanApproved {
			t.Fatalf("approve: %+v %v", approved, err)
		}
	})
	t.Run("BeginApply", func(t *testing.T) {
		started, err := st.BeginApply(ctx, secretPlan.ID, token.ID, secretPlan.Tool, paramsHash[:], confirmHash[:], now.Add(2*time.Minute))
		if err != nil || started.Status != PlanApplying {
			t.Fatalf("begin apply: %+v %v", started, err)
		}
	})
	t.Run("TakeMCPPlanOwnerSecret", func(t *testing.T) {
		secret, err := st.TakeMCPPlanOwnerSecret(ctx, secretPlan.ID, token.ID, secretPlan.Tool)
		if err != nil || string(secret) != "sealed-owner-secret" {
			t.Fatalf("take: %q %v", secret, err)
		}
		if _, err := st.TakeMCPPlanOwnerSecret(ctx, secretPlan.ID, token.ID, secretPlan.Tool); !errors.Is(err, ErrNotFound) {
			t.Fatalf("take twice: %v", err)
		}
	})
	t.Run("ReleaseApply", func(t *testing.T) {
		if err := st.ReleaseApply(ctx, secretPlan.ID, PlanPlanned); !errors.Is(err, ErrPlanState) {
			t.Fatalf("release with wrong previous status: %v", err)
		}
		if got, err := st.GetMCPPlan(ctx, secretPlan.ID); err != nil || got.Status != PlanApplying {
			t.Fatalf("wrong previous status changed plan: %+v %v", got, err)
		}
		if err := st.ReleaseApply(ctx, secretPlan.ID, PlanApproved); err != nil {
			t.Fatalf("release approved apply: %v", err)
		}
		got, err := st.GetMCPPlan(ctx, secretPlan.ID)
		if err != nil || got.Status != PlanApproved || !got.ExpiresAt.Equal(now.Add(PlanTTL)) || !got.AppliedAt.IsZero() {
			t.Fatalf("released plan: %+v %v", got, err)
		}
		if err := st.ReleaseApply(ctx, secretPlan.ID, PlanApproved); !errors.Is(err, ErrPlanState) {
			t.Fatalf("release from wrong current status: %v", err)
		}
	})

	t.Run("RevokeAPIToken", func(t *testing.T) {
		revoked, err := st.RevokeAPIToken(ctx, token.ID, "adm_owner", now.Add(3*time.Minute))
		if err != nil || !revoked.Revoked() || revoked.RevokedBy != "adm_owner" {
			t.Fatalf("revoke: %+v %v", revoked, err)
		}
	})
}

func TestD1RewrittenTelegramMethods(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	for _, id := range []string{"adm_one", "adm_two"} {
		if _, err := st.W.ExecContext(ctx, `INSERT INTO admin (id, display_name, role, user_handle, created_at) VALUES (?, ?, 'owner', ?, ?)`, id, id, []byte(id), now.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	bot := TelegramBotRow{Token: []byte("sealed-token"), BotID: 10, Username: "first"}
	t.Run("SetTelegramBot", func(t *testing.T) {
		if dropped, err := st.SetTelegramBot(ctx, bot, now); err != nil || dropped != 0 {
			t.Fatalf("initial: dropped=%d err=%v", dropped, err)
		}
	})
	t.Run("BindTelegramChat", func(t *testing.T) {
		if err := st.BindTelegramChat(ctx, "adm_one", 100, now); err != nil {
			t.Fatalf("first owner: %v", err)
		}
		if err := st.BindTelegramChat(ctx, "adm_two", 100, now.Add(time.Minute)); err != nil {
			t.Fatalf("replace chat owner: %v", err)
		}
	})
	if _, err := st.TelegramLink(ctx, "adm_one"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old chat owner still linked: %v", err)
	}
	t.Run("BindTelegramChatReplacement", func(t *testing.T) {
		if err := st.BindTelegramChat(ctx, "adm_one", 101, now.Add(2*time.Minute)); err != nil {
			t.Fatalf("second link: %v", err)
		}
	})
	t.Run("SetTelegramBotReplacement", func(t *testing.T) {
		if dropped, err := st.SetTelegramBot(ctx, TelegramBotRow{Token: []byte("sealed-token-2"), BotID: 20, Username: "second"}, now.Add(3*time.Minute)); err != nil || dropped != 2 {
			t.Fatalf("switch: dropped=%d err=%v", dropped, err)
		}
	})
	t.Run("BindTelegramChatMissingAdmin", func(t *testing.T) {
		if err := st.BindTelegramChat(ctx, "missing", 102, now); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing admin: %v", err)
		}
		if err := st.BindTelegramChat(ctx, "adm_one", 103, now); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("ClearTelegramBot", func(t *testing.T) {
		if dropped, err := st.ClearTelegramBot(ctx); err != nil || dropped != 1 {
			t.Fatalf("clear: dropped=%d err=%v", dropped, err)
		}
	})
	if _, err := st.TelegramBot(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("TelegramBot after clear: %v", err)
	}
}

func TestD1NodePublicPort(t *testing.T) { nodePublicPortProof(t, openD1Store(t)) }

func TestD1ProfileSelectiveBump(t *testing.T) { profileSelectiveBumpProof(t, openD1Store(t)) }

func TestD1RewrittenAccessMethods(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	newUser := func(id, name, groupID string) AccessUser {
		return AccessUser{ID: id, Name: name, GroupID: groupID, Status: "active", AppHapp: true, AppAmnezia: true,
			AllNodes: true, QuotaReset: "month", PeriodStart: now, DeviceLimit: 5, SubTokenHash: []byte(id + "-hash"),
			SubTokenEnc: []byte("sealed"), CreatedAt: now}
	}
	createGroup := func(t *testing.T, st *Store, id string, profileIDs []string) {
		t.Helper()
		if err := st.Access().CreateGroup(ctx, AccessGroup{ID: id, Name: id, ProfileIDs: profileIDs, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	createUser := func(t *testing.T, st *Store, id, name, groupID string) {
		t.Helper()
		if err := st.Access().CreateUser(ctx, newUser(id, name, groupID), AccessDevice{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	createProfile := func(t *testing.T, st *Store, id string) {
		t.Helper()
		if err := st.Access().CreateProfile(ctx, AccessProfile{ID: id, Protocol: "hysteria2", Name: id, SettingsJSON: "{}", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	createNode := func(t *testing.T, st *Store, id string) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, '203.0.113.10', 'active', ?)`, id, id, unix(now)); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("CreateUser", func(t *testing.T) {
		st := openD1Store(t)
		createGroup(t, st, "grp_user", nil)
		createNode(t, st, "nod_user")
		u := newUser("usr_user", "User", "grp_user")
		u.AllNodes, u.NodeIDs = false, []string{"nod_user"}
		dev := AccessDevice{ID: "dev_user", UserID: u.ID, Implicit: true, CreatedAt: now}
		cred := AccessCred{ID: "crd_user", DeviceID: dev.ID, UserID: u.ID, Protocol: "hysteria2", SecretEnc: []byte("sealed"), DataJSON: `{}`, CreatedAt: now}
		if err := st.Access().CreateUser(ctx, u, dev, []AccessCred{cred}); err != nil {
			t.Fatal(err)
		}
		if got, err := st.Access().User(ctx, "usr_user"); err != nil || got.Name != "User" || len(got.NodeIDs) != 1 || got.NodeIDs[0] != "nod_user" {
			t.Fatalf("user = %+v, %v", got, err)
		}
		data, err := st.Access().SubscriptionData(ctx, u.ID, now, true, now, nil)
		if err != nil || data.Device.ID != dev.ID || len(data.DeviceCreds) != 1 || data.DeviceCreds[0].ID != cred.ID {
			t.Fatalf("user implicit credentials = %+v, %+v", data, err)
		}
	})
	t.Run("UpdateUser", func(t *testing.T) {
		st := openD1Store(t)
		createGroup(t, st, "grp_update_user", nil)
		createNode(t, st, "nod_update_user")
		createUser(t, st, "usr_update_user", "Before", "grp_update_user")
		u, err := st.Access().User(ctx, "usr_update_user")
		if err != nil {
			t.Fatal(err)
		}
		was := u
		u.Name, u.AllNodes, u.NodeIDs = "After", false, []string{"nod_update_user"}
		if err := st.Access().UpdateUser(ctx, u, was, true, AccessGroupChange{}); err != nil {
			t.Fatal(err)
		}
		if got, err := st.Access().User(ctx, u.ID); err != nil || got.Name != "After" || len(got.NodeIDs) != 1 || got.NodeIDs[0] != "nod_update_user" {
			t.Fatalf("user = %+v, %v", got, err)
		}
		// the same read again: the row and the node list have moved on, so nothing is written over them
		if err := st.Access().UpdateUser(ctx, u, was, true, AccessGroupChange{}); !errors.Is(err, ErrAccessVersion) {
			t.Fatalf("write over an old read = %v, want ErrAccessVersion", err)
		}
		gone := u
		gone.ID = "usr_nope"
		if err := st.Access().UpdateUser(ctx, gone, gone, false, AccessGroupChange{}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing person = %v, want ErrNotFound", err)
		}
		// an extension is one statement: the person with a term is moved, one without is left alone
		if _, err := st.W.ExecContext(ctx, `UPDATE user SET expires_at = ? WHERE id = ?`, int64(1_900_000_000), u.ID); err != nil {
			t.Fatal(err)
		}
		createUser(t, st, "usr_update_forever", "Forever", "grp_update_user")
		n, err := st.Access().ExtendUsers(ctx, []string{u.ID, "usr_update_forever"}, time.Unix(1_800_000_000, 0), 2)
		if err != nil || n != 1 {
			t.Fatalf("extend = %d, %v; want 1", n, err)
		}
		if got, err := st.Access().User(ctx, u.ID); err != nil || got.ExpiresAt.Unix() != 1_900_000_000+2*86400 {
			t.Fatalf("term end = %v, %v", got.ExpiresAt, err)
		}
	})
	t.Run("EnsureImplicitDeviceWithoutCredentials", func(t *testing.T) {
		st := openD1Store(t)
		createGroup(t, st, "grp_add_device", nil)
		createUser(t, st, "usr_add_device", "Device user", "grp_add_device")
		dev := AccessDevice{ID: "dev_add_device", UserID: "usr_add_device", Implicit: true, CreatedAt: now}
		got, live, created, err := st.Access().EnsureImplicitDevice(ctx, dev, nil)
		if err != nil || created || got.ID != "" || len(live) != 0 {
			t.Fatalf("EnsureImplicitDevice without credentials = %+v, %+v, %v, %v", got, live, created, err)
		}
		if data, err := st.Access().SubscriptionData(ctx, dev.UserID, now, false, now, nil); err != nil || data.Device.ID != "" || len(data.Devices) != 0 {
			t.Fatalf("device after empty ensure = %+v, %v, want none", data.Device, err)
		}
	})
	t.Run("EnsureImplicitDeviceAddsCredentials", func(t *testing.T) {
		st := openD1Store(t)
		createGroup(t, st, "grp_add_creds", nil)
		createUser(t, st, "usr_add_creds", "Credential user", "grp_add_creds")
		dev := AccessDevice{ID: "dev_add_creds", UserID: "usr_add_creds", Implicit: true, CreatedAt: now}
		cred := AccessCred{ID: "crd_add_creds", UserID: dev.UserID, Protocol: "hysteria2", SecretEnc: []byte("sealed"), DataJSON: `{}`, CreatedAt: now}
		got, live, created, err := st.Access().EnsureImplicitDevice(ctx, dev, []AccessCred{cred})
		if err != nil || !created || got.ID != dev.ID || len(live) != 1 || live[0].ID != cred.ID {
			t.Fatalf("EnsureImplicitDevice = %+v, %+v, %v, %v", got, live, created, err)
		}
		data, err := st.Access().SubscriptionData(ctx, dev.UserID, now, false, now, nil)
		if err != nil || len(data.Devices) != 1 || data.Devices[0].ID != dev.ID || len(data.Devices[0].Protocols) != 1 || data.Devices[0].Protocols[0] != cred.Protocol {
			t.Fatalf("subscription devices after add credentials = %+v, %v", data.Devices, err)
		}
	})
	t.Run("ReadBatchAndEnsureImplicitDevice", func(t *testing.T) {
		st := openD1Store(t)
		createGroup(t, st, "grp_implicit_device", nil)
		createUser(t, st, "usr_implicit_device", "Implicit device", "grp_implicit_device")
		var value string
		r := reads{}
		r.add(func(rows [][]any) error {
			if len(rows) != 1 {
				return errors.New("read batch returned no row")
			}
			return batchRow(rows[0]).Scan(&value)
		}, `SELECT 'd1' AS value`)
		if err := r.run(ctx, st); err != nil || value != "d1" {
			t.Fatalf("read batch = %q, %v", value, err)
		}

		dev := AccessDevice{ID: "dev_implicit_device_a", UserID: "usr_implicit_device", Implicit: true, CreatedAt: now}
		cred := AccessCred{ID: "crd_implicit_device_a", UserID: dev.UserID, Protocol: "hysteria2", SecretEnc: []byte("sealed"), DataJSON: `{}`, CreatedAt: now}
		got, live, created, err := st.Access().EnsureImplicitDevice(ctx, dev, []AccessCred{cred})
		if err != nil || !created || got.ID != dev.ID || len(live) != 1 {
			t.Fatalf("EnsureImplicitDevice = %+v, %+v, %v, %v", got, live, created, err)
		}
		dev.ID, cred.ID = "dev_implicit_device_b", "crd_implicit_device_b"
		got, live, created, err = st.Access().EnsureImplicitDevice(ctx, dev, []AccessCred{cred})
		if err != nil || created || got.ID != "dev_implicit_device_a" || len(live) != 1 || live[0].ID != "crd_implicit_device_a" {
			t.Fatalf("repeat EnsureImplicitDevice = %+v, %+v, %v, %v", got, live, created, err)
		}
	})
	t.Run("EnsureImplicitAWGCreds", func(t *testing.T) {
		st := openD1Store(t)
		createGroup(t, st, "grp_implicit_awg", nil)
		createUser(t, st, "usr_implicit_awg", "Implicit AWG", "grp_implicit_awg")
		profileID := "prf_implicit_awg"
		if err := st.Access().CreateProfile(ctx, AccessProfile{ID: profileID, Protocol: "awg", Name: profileID, SettingsJSON: "{}", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		dev := AccessDevice{ID: "dev_implicit_awg", UserID: "usr_implicit_awg", Implicit: true, CreatedAt: now}
		want := []AWGImplicitWant{{ProfileID: profileID, MaxIdx: 8, Issue: func(int) (AccessCred, string, error) {
			return AccessCred{ID: "crd_implicit_awg", Protocol: "awg", SecretEnc: []byte("sealed"), DataJSON: "{}"}, "pub_implicit_awg", nil
		}}}
		result, err := st.Access().EnsureImplicitAWGCreds(ctx, dev.UserID, dev, now, want)
		if err != nil || result.Device.ID == "" || len(result.Added) != 1 || len(result.Creds) != 1 {
			t.Fatalf("EnsureImplicitAWGCreds = %+v, %v; want one added and live credential", result, err)
		}
		deviceID := result.Device.ID
		result, err = st.Access().EnsureImplicitAWGCreds(ctx, dev.UserID, dev, now, want)
		if err != nil || result.Device.ID != deviceID || len(result.Added) != 0 || len(result.Creds) != 1 {
			t.Fatalf("repeat EnsureImplicitAWGCreds = %+v, %v; want one live credential and no additions", result, err)
		}
	})
	t.Run("EnsureLinkDeviceByHWID", func(t *testing.T) {
		st := openD1Store(t)
		createGroup(t, st, "grp_link_hwid", nil)
		createUser(t, st, "usr_link_hwid", "Link HWID", "grp_link_hwid")
		const userID = "usr_link_hwid"
		if err := st.SetSettings(ctx, map[string]string{SettingLinkDeviceLimit: LinkModeEnforce}); err != nil { // the limit passed below is the ceiling
			t.Fatal(err)
		}
		issue := func(tag string) LinkIssue {
			return func(deviceID string, have map[string]bool) ([]AccessCred, error) {
				if have["hysteria2"] {
					return nil, nil
				}
				return []AccessCred{{ID: "crd_link_hwid_" + tag, UserID: userID, Protocol: "hysteria2", SecretEnc: []byte("sealed"), DataJSON: `{}`}}, nil
			}
		}
		hashA, hashB, hashC := HWIDHash(userID, "aaaaaaaaaaaaaaaa"), HWIDHash(userID, "bbbbbbbbbbbbbbbb"), HWIDHash(userID, "cccccccccccccccc")
		// The shared device (a NULL hash through "IS ?"), taken over by the first HWID with its credential unchanged.
		shared, err := st.Access().EnsureLinkDevice(ctx, AccessDevice{ID: "dev_link_shared", UserID: userID, Implicit: true}, 0, now, issue("s"))
		if err != nil || shared.Device.ID != "dev_link_shared" || len(shared.Added) != 1 {
			t.Fatalf("shared device = %+v, %v", shared, err)
		}
		a, err := st.Access().EnsureLinkDevice(ctx, AccessDevice{ID: "dev_link_a", UserID: userID, HWIDHash: hashA, Platform: "ios", Client: "Happ/3"}, 2, now, issue("a"))
		if err != nil || a.Device.ID != "dev_link_shared" || a.Device.Implicit || len(a.Added) != 0 || len(a.Creds) != 1 || a.Creds[0].ID != "crd_link_hwid_s" || a.Device.Client != "Happ/3" {
			t.Fatalf("adoption = %+v, %v", a, err)
		}
		b, err := st.Access().EnsureLinkDevice(ctx, AccessDevice{ID: "dev_link_b", UserID: userID, HWIDHash: hashB}, 2, now, issue("b"))
		if err != nil || b.Device.ID != "dev_link_b" || len(b.Added) != 1 {
			t.Fatalf("second HWID = %+v, %v", b, err)
		}
		var limit *AccessLimitError
		if _, err := st.Access().EnsureLinkDevice(ctx, AccessDevice{ID: "dev_link_c", UserID: userID, HWIDHash: hashC}, 2, now, issue("c")); !errors.As(err, &limit) || limit.Used != 2 {
			t.Fatalf("a device over the ceiling: %v", err)
		}
		for hash, want := range map[string]string{string(hashA): "dev_link_shared", string(hashB): "dev_link_b", string(hashC): ""} {
			data, err := st.Access().SubscriptionData(ctx, userID, now, false, now, []byte(hash))
			if err != nil || data.Device.ID != want || len(data.Devices) != 2 {
				t.Fatalf("SubscriptionData by hash: device %q of %d, %v; want %q", data.Device.ID, len(data.Devices), err, want)
			}
		}
		if err := st.Access().TouchDevice(ctx, "dev_link_b", now.Add(2*time.Hour), now.Add(time.Hour), "18.2", "Happ/4", ""); err != nil {
			t.Fatal(err)
		}
		signals, err := st.HealthSignals(ctx, now)
		if err != nil {
			t.Fatal(err)
		}
		var fetched int64
		for _, u := range signals.Users {
			if u.ID == userID {
				fetched = u.SubscriptionFetchAt.Unix()
			}
		}
		if fetched != now.Add(2*time.Hour).Unix() {
			t.Fatalf("SubscriptionFetchAt = %d, want the touch of the second device %d", fetched, now.Add(2*time.Hour).Unix())
		}
		touchFormats(t, st, "dev_link_b", now.Add(2*time.Hour))
	})
	t.Run("LinkDeviceBlockAndIdle", func(t *testing.T) {
		st := openD1Store(t)
		createGroup(t, st, "grp_link_limit", nil)
		createUser(t, st, "usr_link_limit", "Link limit", "grp_link_limit")
		const userID = "usr_link_limit"
		if err := st.SetSettings(ctx, map[string]string{SettingLinkDeviceLimit: LinkModeEnforce}); err != nil {
			t.Fatal(err)
		}
		issue := func(tag string) LinkIssue {
			return func(deviceID string, have map[string]bool) ([]AccessCred, error) {
				if have["hysteria2"] {
					return nil, nil
				}
				return []AccessCred{{ID: "crd_link_limit_" + tag, UserID: userID, Protocol: "hysteria2", SecretEnc: []byte("sealed"), DataJSON: `{}`}}, nil
			}
		}
		hash := func(tag string) []byte { return HWIDHash(userID, tag+tag+tag+tag+tag+tag+tag+tag+tag+tag) }
		ensure := func(tag string) (LinkDeviceResult, error) {
			return st.Access().EnsureLinkDevice(ctx, AccessDevice{ID: "dev_ll_" + tag, UserID: userID, HWIDHash: hash(tag), Platform: "ios"}, 2, now, issue(tag))
		}
		for _, tag := range []string{"a", "b"} {
			if _, err := ensure(tag); err != nil {
				t.Fatal(err)
			}
		}
		var limit *AccessLimitError
		if _, err := ensure("c"); !errors.As(err, &limit) || limit.Mode != LinkModeEnforce {
			t.Fatalf("a third device at the limit: %v", err)
		}
		// A device silent for 31 days is idle and stops filling a place, but it is kept: the third device is born next to it.
		if _, err := st.W.ExecContext(ctx, `UPDATE device SET last_seen_at = ? WHERE id = 'dev_ll_a'`, now.Add(-31*24*time.Hour).Unix()); err != nil {
			t.Fatal(err)
		}
		c, err := ensure("c")
		if err != nil || c.Device.ID != "dev_ll_c" || c.Replaced != "" || !c.Born || len(c.Added) != 1 {
			t.Fatalf("a third device with an idle one = %+v, %v", c, err)
		}
		var live, replaced, liveCreds int
		st.R.QueryRowContext(ctx, `SELECT count(*) FROM device WHERE user_id = ? AND revoked_at IS NULL`, userID).Scan(&live)
		st.R.QueryRowContext(ctx, `SELECT count(*) FROM event WHERE code = 'device_replaced' AND user_id = ?`, userID).Scan(&replaced)
		st.R.QueryRowContext(ctx, `SELECT count(*) FROM device_credential WHERE device_id = 'dev_ll_a' AND revoked_at IS NULL`).Scan(&liveCreds)
		if live != 3 || replaced != 0 || liveCreds != 1 {
			t.Fatalf("live %d, device_replaced events %d, live credentials of the idle device %d; want 3, 0, 1", live, replaced, liveCreds)
		}

		// The block: the device is revoked, its HWID is not born again, the snapshot says so, and the unblock lets it back.
		if _, err := st.Access().BlockDevice(ctx, "dev_ll_b", now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Access().BlockDevice(ctx, "dev_ll_b", now); !errors.Is(err, ErrNotFound) {
			t.Fatalf("blocking a revoked device = %v, want ErrNotFound", err)
		}
		if _, err := ensure("b"); !errors.Is(err, ErrAccessBlocked) {
			t.Fatalf("the blocked HWID = %v, want ErrAccessBlocked", err)
		}
		data, err := st.Access().SubscriptionData(ctx, userID, now, false, now, hash("b"))
		if err != nil || !data.Blocked || data.LinkMode != LinkModeEnforce {
			t.Fatalf("snapshot: blocked %v, mode %q, %v", data.Blocked, data.LinkMode, err)
		}
		if list, err := st.Access().BlockedDevices(ctx, userID); err != nil || len(list) != 1 || list[0].ID != "dev_ll_b" || len(list[0].Fingerprint) != 6 {
			t.Fatalf("BlockedDevices = %+v, %v", list, err)
		}
		if _, err := st.Access().UnblockDevice(ctx, "dev_ll_b", now); err != nil {
			t.Fatal(err)
		}
		if r, err := st.Access().EnsureLinkDevice(ctx, AccessDevice{ID: "dev_ll_b2", UserID: userID, HWIDHash: hash("b")}, 2, now, issue("b2")); err != nil || r.Device.ID != "dev_ll_b2" {
			t.Fatalf("after the unblock = %+v, %v", r, err)
		}

		// STRICT revokes the shared devices in the batch that stores the mode; a revoked row older than the cutoff is pruned.
		if _, err := st.Access().RevokeDevice(ctx, "dev_ll_a", now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.W.ExecContext(ctx, `UPDATE device SET revoked_at = 5 WHERE id = 'dev_ll_a'`); err != nil {
			t.Fatal(err)
		}
		if n, err := st.PruneRevokedDevices(ctx, now.Add(-time.Hour), 10); err != nil || n != 1 {
			t.Fatalf("PruneRevokedDevices = %d, %v; want the revoked device", n, err)
		}
		if n, err := st.SaveSubscriptionSettings(ctx, nil, LinkModeStrict, now); err != nil || n != 0 {
			t.Fatalf("SaveSubscriptionSettings = %d, %v", n, err)
		}
		if _, err := st.Access().EnsureLinkDevice(ctx, AccessDevice{ID: "dev_ll_s", UserID: userID, Implicit: true}, 2, now, issue("s")); !errors.Is(err, ErrNoSharedDevice) {
			t.Fatalf("the shared device in strict = %v, want ErrNoSharedDevice", err)
		}
	})
	t.Run("RevokeDevice", func(t *testing.T) {
		st := openD1Store(t)
		createGroup(t, st, "grp_revoke_device", nil)
		createUser(t, st, "usr_revoke_device", "Revoke user", "grp_revoke_device")
		dev := AccessDevice{ID: "dev_revoke_device", UserID: "usr_revoke_device", Implicit: true, CreatedAt: now}
		cred := AccessCred{ID: "crd_revoke_device", DeviceID: dev.ID, UserID: dev.UserID, Protocol: "hysteria2", SecretEnc: []byte("sealed"), DataJSON: `{}`, CreatedAt: now}
		if _, _, created, err := st.Access().EnsureImplicitDevice(ctx, dev, []AccessCred{cred}); err != nil || !created {
			t.Fatalf("create implicit device for revoke = created %v, %v", created, err)
		}
		if userID, err := st.Access().RevokeDevice(ctx, dev.ID, now); err != nil || userID != dev.UserID {
			t.Fatalf("revoke = %q, %v", userID, err)
		}
		data, err := st.Access().SubscriptionData(ctx, dev.UserID, now, false, now, nil)
		if err != nil || len(data.Devices) != 0 {
			t.Fatalf("subscription devices after revoke = %+v, %v", data.Devices, err)
		}
	})
	t.Run("UpdateProfile", func(t *testing.T) {
		st := openD1Store(t)
		createProfile(t, st, "prf_update_profile")
		p := AccessProfile{ID: "prf_update_profile", Name: "Renamed", SettingsJSON: `{"updated":true}`}
		got, err := st.Access().UpdateProfile(ctx, p, 1, nil, true, now.Add(time.Minute))
		if err != nil || got.Name != "Renamed" || got.Version != 2 {
			t.Fatalf("updated profile = %+v, %v", got, err)
		}
	})
	t.Run("DeleteProfile", func(t *testing.T) {
		st := openD1Store(t)
		createProfile(t, st, "prf_delete_profile")
		if err := st.Access().DeleteProfile(ctx, "prf_delete_profile", now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Access().Profile(ctx, "prf_delete_profile"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("profile after delete: %v", err)
		}
	})
	t.Run("CreateInbound", func(t *testing.T) {
		st := openD1Store(t)
		createProfile(t, st, "prf_create_inbound")
		createNode(t, st, "nod_create_inbound")
		in := AccessInbound{ID: "inb_create_inbound", ProfileID: "prf_create_inbound", NodeID: "nod_create_inbound", Enabled: true, CreatedAt: now}
		if err := st.Access().CreateInbound(ctx, in); err != nil {
			t.Fatal(err)
		}
		if got, err := st.Access().Inbound(ctx, in.ID); err != nil || got.ProfileID != in.ProfileID || got.NodeID != in.NodeID {
			t.Fatalf("inbound = %+v, %v", got, err)
		}
	})
	t.Run("DeleteInbound", func(t *testing.T) {
		st := openD1Store(t)
		createProfile(t, st, "prf_delete_inbound")
		createNode(t, st, "nod_delete_inbound")
		in := AccessInbound{ID: "inb_delete_inbound", ProfileID: "prf_delete_inbound", NodeID: "nod_delete_inbound", Enabled: true, CreatedAt: now, PluginStateEnc: []byte{1, 2}, PluginPublicJSON: `{"public_key":"test"}`}
		if err := st.Access().CreateInbound(ctx, in); err != nil {
			t.Fatal(err)
		}
		if err := st.Access().DeleteInbound(ctx, in.ID, now, func(enc []byte, _, _ string) ([]byte, error) { return append([]byte("retained:"), enc...), nil }); err != nil {
			t.Fatal(err)
		}
		if got, err := st.Access().RetainedKey(ctx, in.ProfileID, in.NodeID); err != nil || string(got.StateEnc) != "retained:\x01\x02" {
			t.Fatalf("retained key = %+v, %v", got, err)
		}
	})
	t.Run("CreateGroup", func(t *testing.T) {
		st := openD1Store(t)
		createProfile(t, st, "prf_group_profile")
		createGroup(t, st, "grp_create", []string{"prf_group_profile"})
		got, err := st.Access().Group(ctx, "grp_create")
		if err != nil || len(got.ProfileIDs) != 1 || got.ProfileIDs[0] != "prf_group_profile" || got.Color != GroupTones[0] {
			t.Fatalf("group = %+v, %v", got, err)
		}
	})
	t.Run("UpdateGroup", func(t *testing.T) {
		st := openD1Store(t)
		createProfile(t, st, "prf_update_group")
		createGroup(t, st, "grp_update", nil)
		name := "Updated group"
		profileIDs := []string{"prf_update_group"}
		if err := st.Access().UpdateGroup(ctx, "grp_update", &name, &profileIDs, nil, nil); err != nil {
			t.Fatal(err)
		}
		got, err := st.Access().Group(ctx, "grp_update")
		if err != nil || got.Name != name || len(got.ProfileIDs) != 1 || got.ProfileIDs[0] != profileIDs[0] {
			t.Fatalf("group = %+v, %v", got, err)
		}
	})
	t.Run("DeleteGroup", func(t *testing.T) {
		st := openD1Store(t)
		createGroup(t, st, "grp_delete", nil)
		if err := st.Access().DeleteGroup(ctx, "grp_delete", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Access().Group(ctx, "grp_delete"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("group after delete: %v", err)
		}
	})
}

func TestD1ClientDeviceKeyMethodsUseGuardedBatch(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	if err := st.Access().CreateGroup(ctx, AccessGroup{ID: "grp_client_api", Name: "Client API", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	u := AccessUser{ID: "usr_alice", Name: "alice", GroupID: "grp_client_api", Status: "active", AppHapp: true, AppAmnezia: true,
		AllNodes: true, QuotaReset: "month", PeriodStart: now, DeviceLimit: 5, SubTokenHash: []byte("subscription-hash"),
		SubTokenEnc: []byte("sealed"), CreatedAt: now}
	if err := st.Access().CreateUser(ctx, u, AccessDevice{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSettings(ctx, map[string]string{SettingLinkDeviceLimit: LinkModeEnforce}); err != nil {
		t.Fatal(err)
	}
	issue := func(tag string) LinkIssue {
		return func(string, map[string]bool) ([]AccessCred, error) {
			return []AccessCred{{ID: "crd_" + tag, UserID: u.ID, Protocol: "hysteria2", SecretEnc: []byte("sealed"), DataJSON: `{}`}}, nil
		}
	}
	hwid := HWIDHash(u.ID, "aaaaaaaaaaaaaaaa")
	old, err := st.Access().EnsureLinkDevice(ctx, AccessDevice{ID: "dev_basic", UserID: u.ID, HWIDHash: hwid, Kind: DeviceKindLink}, 5, now, issue("basic"))
	if err != nil {
		t.Fatal(err)
	}
	keyHash, enrolHash := sha256.Sum256([]byte("key")), sha256.Sum256([]byte("enrol"))
	var enrolled LinkDeviceResult
	counts := countD1Queries(t, js.Global().Get("__d1"), "client-api-enrol-keyless", func() {
		enrolled, err = st.Access().EnrolLinkDevice(ctx,
			AccessDevice{ID: "dev_ignored", UserID: u.ID, HWIDHash: hwid, KeyHash: keyHash[:], EnrolTokenHash: enrolHash[:]}, 5, now.Add(time.Minute), issue("enrolled"))
		if err != nil {
			t.Fatalf("enrol over a keyless device: %v", err)
		}
	})
	if counts.batches != 2 { // the state is read in one batch, and everything the enrolment writes goes in one
		t.Fatalf("enrolment over a keyless device made %d batches, want a read batch and one atomic write batch", counts.batches)
	}
	if enrolled.Device.ID != old.Device.ID || !bytes.Equal(enrolled.Device.KeyHash, keyHash[:]) || len(enrolled.Creds) != 1 || enrolled.Creds[0].ID != "crd_enrolled" {
		t.Fatalf("enrolment result = %+v", enrolled)
	}
	var liveOld, liveNew int
	if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM device_credential WHERE device_id = 'dev_basic' AND revoked_at IS NULL AND id = 'crd_basic'`).Scan(&liveOld); err != nil {
		t.Fatal(err)
	}
	if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM device_credential WHERE device_id = 'dev_basic' AND revoked_at IS NULL AND id = 'crd_enrolled'`).Scan(&liveNew); err != nil {
		t.Fatal(err)
	}
	if liveOld != 0 || liveNew != 1 {
		t.Fatalf("live credentials: old %d, new %d; want 0 and 1", liveOld, liveNew)
	}
	device, owner, err := st.Access().LinkDeviceByKeyHash(ctx, keyHash[:])
	if err != nil || device.ID != "dev_basic" || owner.UserID != u.ID || !bytes.Equal(device.EnrolTokenHash, enrolHash[:]) {
		t.Fatalf("lookup = device %+v owner %+v err %v", device, owner, err)
	}

	// A new HWID: one batch for the device, its credentials and both hashes.
	secondKey := sha256.Sum256([]byte("second key"))
	counts = countD1Queries(t, js.Global().Get("__d1"), "client-api-enrol-new", func() {
		enrolled, err = st.Access().EnrolLinkDevice(ctx,
			AccessDevice{ID: "dev_second", UserID: u.ID, HWIDHash: HWIDHash(u.ID, "bbbbbbbbbbbbbbbb"), KeyHash: secondKey[:], EnrolTokenHash: enrolHash[:]}, 5, now.Add(time.Minute), issue("second"))
		if err != nil {
			t.Fatalf("enrol a new HWID: %v", err)
		}
	})
	if counts.batches != 2 || enrolled.Device.ID != "dev_second" || !enrolled.Born || len(enrolled.Creds) != 1 {
		t.Fatalf("new HWID enrolment: %d batches, %+v", counts.batches, enrolled)
	}
	// The same HWID again is refused before any write; a repeated key hash fails the batch as a whole and writes nothing.
	if _, err := st.Access().EnrolLinkDevice(ctx,
		AccessDevice{UserID: u.ID, HWIDHash: HWIDHash(u.ID, "bbbbbbbbbbbbbbbb"), KeyHash: keyHash[:], EnrolTokenHash: enrolHash[:]}, 5, now.Add(time.Minute), issue("again")); !errors.Is(err, ErrAccessExists) {
		t.Fatalf("enrol of an enrolled HWID = %v, want ErrAccessExists", err)
	}
	counts = countD1Queries(t, js.Global().Get("__d1"), "client-api-enrol-duplicate-key", func() {
		_, err = st.Access().EnrolLinkDevice(ctx,
			AccessDevice{ID: "dev_dup", UserID: u.ID, HWIDHash: HWIDHash(u.ID, "cccccccccccccccc"), KeyHash: keyHash[:], EnrolTokenHash: enrolHash[:]}, 5, now.Add(time.Minute), issue("dup"))
	})
	if !errors.Is(err, ErrAccessExists) || counts.batches != 2 {
		t.Fatalf("enrol with a duplicate key hash = %v after %d batches; want ErrAccessExists after the read and one failed write (not retried)", err, counts.batches)
	}
	var dupRows int
	if err := st.R.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM device WHERE id = 'dev_dup') + (SELECT count(*) FROM device_credential WHERE id = 'crd_dup')`).Scan(&dupRows); err != nil || dupRows != 0 {
		t.Fatalf("the failed batch left %d rows (%v)", dupRows, err)
	}

	// The key hash of a device that was set is compared to the expected one, with the user in the guard.
	if changed, err := st.Access().SetLinkDeviceKeyHash(ctx, "usr_bob", device.ID, keyHash[:], secondKey[:], enrolHash[:]); err != nil || changed {
		t.Fatalf("set by a foreign user = %v, %v; want no change", changed, err)
	}
	if _, err := st.Access().SetLinkDeviceKeyHash(ctx, u.ID, device.ID, keyHash[:], secondKey[:], enrolHash[:]); !errors.Is(err, ErrAccessExists) {
		t.Fatalf("set of a key hash that is taken = %v, want ErrAccessExists", err)
	}
	rotatedHash := sha256.Sum256([]byte("rotated-key"))
	counts = countD1Queries(t, js.Global().Get("__d1"), "client-api-key-rotation", func() {
		changed, err := st.Access().SetLinkDeviceKeyHash(ctx, u.ID, device.ID, keyHash[:], rotatedHash[:], enrolHash[:])
		if err != nil || !changed {
			t.Fatalf("rotate device key = %v, %v", changed, err)
		}
	})
	if counts.batches != 1 {
		t.Fatalf("key update made %d batches, want one atomic update", counts.batches)
	}
	if _, _, err := st.Access().LinkDeviceByKeyHash(ctx, keyHash[:]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old key lookup after rotation = %v", err)
	}
	if device, _, err := st.Access().LinkDeviceByKeyHash(ctx, rotatedHash[:]); err != nil || device.ID != "dev_basic" {
		t.Fatalf("rotated key lookup = %+v, %v", device, err)
	}

	// Removed and blocked devices keep their hashes: the lookup says so and returns no device.
	if _, err := st.Access().RevokeDevice(ctx, "dev_basic", now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if device, owner, err := st.Access().LinkDeviceByKeyHash(ctx, rotatedHash[:]); !errors.Is(err, ErrDeviceRevoked) || device.ID != "" || owner.UserID != u.ID {
		t.Fatalf("removed device lookup = %+v %+v %v", device, owner, err)
	}
	if _, err := st.Access().BlockDevice(ctx, "dev_second", now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if device, owner, err := st.Access().LinkDeviceByKeyHash(ctx, secondKey[:]); !errors.Is(err, ErrAccessBlocked) || device.ID != "" || owner.UserID != u.ID {
		t.Fatalf("blocked device lookup = %+v %+v %v", device, owner, err)
	}
	if _, _, err := st.Access().LinkDeviceByKeyHash(ctx, sha256.New().Sum(nil)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown key lookup = %v", err)
	}
	if changed, err := st.Access().SetLinkDeviceKeyHash(ctx, u.ID, old.Device.ID, nil, keyHash[:], enrolHash[:]); err != nil || changed {
		t.Fatalf("set key on revoked row = %v, %v; want no change", changed, err)
	}
}

func TestD1LinkAWGKeyCountAndRevoke(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	if err := st.Access().CreateGroup(ctx, AccessGroup{ID: "grp_link_awg", Name: "Link AWG", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	user := AccessUser{ID: "usr_link_awg", Name: "Link AWG", GroupID: "grp_link_awg", Status: "active", AppHapp: true,
		AppAmnezia: true, AllNodes: true, QuotaReset: "none", PeriodStart: now, DeviceLimit: 5, SubTokenHash: []byte("link-awg-hash"),
		SubTokenEnc: []byte("sealed"), CreatedAt: now}
	if err := st.Access().CreateUser(ctx, user, AccessDevice{}, nil); err != nil {
		t.Fatal(err)
	}
	profileID := "prf_link_awg"
	if err := st.Access().CreateProfile(ctx, AccessProfile{ID: profileID, Protocol: "awg", Name: profileID, SettingsJSON: "{}", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	want := []AWGImplicitWant{{ProfileID: profileID, MaxIdx: 8, Issue: func(int) (AccessCred, string, error) {
		return AccessCred{ID: "crd_link_awg", Protocol: "awg", SecretEnc: []byte("sealed"), DataJSON: `{}`}, "pub_link_awg", nil
	}}}
	link, err := st.Access().EnsureLinkAWGCreds(ctx, AccessDevice{ID: "dev_link_awg", UserID: user.ID, Implicit: true}, user.DeviceLimit, now, want)
	if err != nil || len(link.Added) != 1 {
		t.Fatalf("link AWG credential = %+v, %v", link, err)
	}
	if _, err := st.Access().AddAWGDevice(ctx, AWGDeviceAdd{Device: AccessDevice{ID: "dev_explicit_awg", UserID: user.ID}, ProfileID: profileID, MaxIdx: 8, Limit: 5}, now,
		func(int) (AccessCred, string, error) {
			return AccessCred{ID: "crd_explicit_awg", Protocol: "awg", SecretEnc: []byte("sealed"), DataJSON: `{}`}, "pub_explicit_awg", nil
		}); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Access().CountLinkAWGKeys(ctx); err != nil || got != 1 {
		t.Fatalf("CountLinkAWGKeys = %d, %v; want only the link peer", got, err)
	}
	if dropped, err := st.Access().RevokeLinkAWGCreds(ctx, link.Device, now); err != nil || dropped != 1 {
		t.Fatalf("RevokeLinkAWGCreds = %d, %v; want one", dropped, err)
	}
	if got, err := st.Access().CountLinkAWGKeys(ctx); err != nil || got != 0 {
		t.Fatalf("CountLinkAWGKeys after revoke = %d, %v; want zero", got, err)
	}
	var released, revoked int
	if err := st.R.QueryRowContext(ctx, `SELECT p.released_at, c.revoked_at FROM awg_peer p JOIN device_credential c ON c.id = p.credential_id WHERE c.id = 'crd_link_awg'`).Scan(&released, &revoked); err != nil || int64(released) != now.Unix() || int64(revoked) != now.Unix() {
		t.Fatalf("link peer released/revoked = %d/%d, %v; want %d", released, revoked, err, now.Unix())
	}
	keys, err := st.Access().AWGDevices(ctx, user.ID)
	if err != nil || len(keys) != 1 || keys[0].ID != "dev_explicit_awg" {
		t.Fatalf("explicit AmneziaVPN keys = %+v, %v; want the original key", keys, err)
	}

	// a parked key is not replaced, a released one is
	rotate := func() error {
		_, err := st.Access().RotateAWGDevice(ctx, "dev_explicit_awg", now, func(int) (AccessCred, string, error) {
			return AccessCred{ID: "crd_rotated_awg", Protocol: "awg", SecretEnc: []byte("sealed"), DataJSON: `{}`}, "pub_rotated_awg", nil
		})
		return err
	}
	if _, err := st.W.ExecContext(ctx, `UPDATE device SET parked_at = 1 WHERE id = 'dev_explicit_awg'`); err != nil {
		t.Fatal(err)
	}
	var limit *AccessLimitError
	if err := rotate(); !errors.As(err, &limit) || limit.Limit != 5 {
		t.Fatalf("rotation of a parked key = %v", err)
	}
	if keys, err := st.Access().AWGDevices(ctx, user.ID); err != nil || len(keys) != 1 || keys[0].CredID != "crd_explicit_awg" {
		t.Fatalf("after the refusal: %+v, %v", keys, err)
	}
	if _, err := st.W.ExecContext(ctx, `UPDATE device SET parked_at = 0 WHERE id = 'dev_explicit_awg'`); err != nil {
		t.Fatal(err)
	}
	if err := rotate(); err != nil {
		t.Fatalf("rotation of a released key = %v", err)
	}
}

// Sync and leave of the client API on D1: the credentials an enrolled device is missing are issued in one write batch after the
// read, a sync with nothing to issue is the read alone, and a leave is one atomic batch. The basic guards stay.
func TestD1EnrolledDeviceIssueAndLeaveAreOneWriteBatch(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	if err := st.Access().CreateGroup(ctx, AccessGroup{ID: "grp_enrolled_sync", Name: "Enrolled sync", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	u := AccessUser{ID: "usr_enrolled_sync", Name: "alice", GroupID: "grp_enrolled_sync", Status: "active", AppHapp: true, AppAmnezia: true,
		AllNodes: true, QuotaReset: "none", PeriodStart: now, DeviceLimit: 5, SubTokenHash: []byte("enrolled-sync-hash"),
		SubTokenEnc: []byte("sealed"), CreatedAt: now}
	if err := st.Access().CreateUser(ctx, u, AccessDevice{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSettings(ctx, map[string]string{SettingLinkDeviceLimit: LinkModeEnforce}); err != nil {
		t.Fatal(err)
	}
	if err := st.Access().CreateProfile(ctx, AccessProfile{ID: "prf_enrolled_sync", Protocol: "awg", Name: "awg", SettingsJSON: "{}", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	basic := func(string, map[string]bool) ([]AccessCred, error) {
		return []AccessCred{{ID: "crd_enrolled_sync_hy2", UserID: u.ID, Protocol: "hysteria2", SecretEnc: []byte("sealed"), DataJSON: `{}`}}, nil
	}
	none := func(string, map[string]bool) ([]AccessCred, error) { return nil, nil }
	hwid := HWIDHash(u.ID, "aaaaaaaaaaaaaaaa")
	keyHash, enrolHash := sha256.Sum256([]byte("enrolled-sync-key")), sha256.Sum256([]byte("enrolled-sync-link"))
	if _, err := st.W.ExecContext(ctx, `UPDATE user SET sub_token_hash = ? WHERE id = ?`, enrolHash[:], u.ID); err != nil { // the device's link is the current one
		t.Fatal(err)
	}
	if _, err := st.Access().EnrolLinkDevice(ctx, AccessDevice{ID: "dev_enrolled_sync", UserID: u.ID, HWIDHash: hwid, KeyHash: keyHash[:], EnrolTokenHash: enrolHash[:]}, 5, now, basic); err != nil {
		t.Fatal(err)
	}
	dev, _, err := st.Access().LinkDeviceByKeyHash(ctx, keyHash[:])
	if err != nil {
		t.Fatal(err)
	}
	want := []AWGImplicitWant{{ProfileID: "prf_enrolled_sync", MaxIdx: 8, Issue: func(int) (AccessCred, string, error) {
		return AccessCred{ID: "crd_enrolled_sync_awg", Protocol: "awg", SecretEnc: []byte("sealed"), DataJSON: `{}`}, "pub_enrolled_sync", nil
	}}}

	var issued LinkDeviceResult
	counts := countD1Queries(t, js.Global().Get("__d1"), "enrolled-issue", func() {
		issued, err = st.Access().EnsureEnrolledLinkDevice(ctx, dev, now.Add(time.Minute), none, want)
		if err != nil {
			t.Fatalf("issue to an enrolled device: %v", err)
		}
	})
	if counts.batches != 2 { // the state is read in one batch, and the peer, its credential and its address go in one
		t.Fatalf("issuing to an enrolled device made %d batches, want a read batch and one atomic write batch", counts.batches)
	}
	if issued.Device.ID != dev.ID || len(issued.Added) != 1 || issued.Added[0].Protocol != "awg" || len(issued.Creds) != 2 {
		t.Fatalf("issue result = %+v", issued)
	}
	var peers int
	if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM awg_peer WHERE credential_id = 'crd_enrolled_sync_awg' AND released_at = 0`).Scan(&peers); err != nil || peers != 1 {
		t.Fatalf("live peers = %d, %v", peers, err)
	}
	counts = countD1Queries(t, js.Global().Get("__d1"), "enrolled-nothing-to-issue", func() {
		issued, err = st.Access().EnsureEnrolledLinkDevice(ctx, dev, now.Add(2*time.Minute), none, want)
		if err != nil || len(issued.Added) != 0 || issued.Device.ID != dev.ID {
			t.Fatalf("nothing to issue = %+v, %v", issued, err)
		}
	})
	if counts.batches != 1 {
		t.Fatalf("a sync with nothing to issue made %d batches, want the read alone", counts.batches)
	}
	// The basic paths still refuse the HWID of the enrolled device.
	if _, err := st.Access().EnsureLinkAWGCreds(ctx, AccessDevice{ID: "dev_ignored", UserID: u.ID, HWIDHash: hwid}, 5, now, want); !errors.Is(err, ErrDeviceEnrolled) {
		t.Fatalf("basic AWG path on an enrolled HWID = %v, want ErrDeviceEnrolled", err)
	}
	if _, err := st.Access().EnsureLinkDevice(ctx, AccessDevice{ID: "dev_ignored", UserID: u.ID, HWIDHash: hwid}, 5, now, basic); !errors.Is(err, ErrDeviceEnrolled) {
		t.Fatalf("basic device path on an enrolled HWID = %v, want ErrDeviceEnrolled", err)
	}
	// A key that is no longer the device's gets nothing, and the failed write is not retried into success.
	stale := dev
	stale.KeyHash = sha256.New().Sum(nil)
	if _, err := st.Access().EnsureEnrolledLinkDevice(ctx, stale, now.Add(3*time.Minute), none, want); !errors.Is(err, ErrAccessExists) {
		t.Fatalf("issue with a stale key = %v, want ErrAccessExists", err)
	}

	counts = countD1Queries(t, js.Global().Get("__d1"), "enrolled-leave", func() {
		if err := st.Access().RevokeEnrolledLinkDevice(ctx, dev, now.Add(4*time.Minute)); err != nil {
			t.Fatalf("leave: %v", err)
		}
	})
	if counts.batches != 1 {
		t.Fatalf("a leave made %d batches, want one atomic batch", counts.batches)
	}
	var live, quarantined int
	if err := st.R.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM device_credential WHERE device_id = 'dev_enrolled_sync' AND revoked_at IS NULL),
		(SELECT count(*) FROM awg_peer WHERE credential_id = 'crd_enrolled_sync_awg' AND released_at > 0)`).Scan(&live, &quarantined); err != nil || live != 0 || quarantined != 1 {
		t.Fatalf("after the leave: %d live credentials, %d quarantined peers, %v", live, quarantined, err)
	}
	if _, _, err := st.Access().LinkDeviceByKeyHash(ctx, keyHash[:]); !errors.Is(err, ErrDeviceRevoked) {
		t.Fatalf("key after the leave = %v, want ErrDeviceRevoked", err)
	}
	if err := st.Access().RevokeEnrolledLinkDevice(ctx, dev, now.Add(5*time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second leave = %v, want ErrNotFound", err)
	}
}

func TestD1RewrittenDNSAndSettingsMethods(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	t.Run("DNSDelete", func(t *testing.T) {
		st := openD1Store(t)
		id := "dns_delete"
		if err := st.DNS().Create(ctx, DNSPreset{ID: id, Name: id, ServersJSON: `[]`, SplitJSON: `[]`, Transport: "plain", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.W.ExecContext(ctx, `INSERT INTO user_group (id, name, created_at, dns_preset_id) VALUES ('grp_dns_delete', 'dns group', ?, ?)`, unix(now), id); err != nil {
			t.Fatal(err)
		}
		if err := st.DNS().Delete(ctx, id); err != nil {
			t.Fatal(err)
		}
		var dns sql.NullString
		if err := st.R.QueryRowContext(ctx, `SELECT dns_preset_id FROM user_group WHERE id = 'grp_dns_delete'`).Scan(&dns); err != nil || dns.Valid {
			t.Fatalf("group DNS reference = %v, %v", dns, err)
		}
	})
	t.Run("DNSBlockAdsRoundTrip", func(t *testing.T) {
		st := openD1Store(t)
		id := "dns_block_ads"
		if err := st.DNS().Create(ctx, DNSPreset{ID: id, Name: id, ServersJSON: `[]`, SplitJSON: `[]`, Transport: "plain", BlockAds: true, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if p, err := st.DNS().Get(ctx, id); err != nil || !p.BlockAds {
			t.Fatalf("after create: %+v %v", p, err)
		}
		if err := st.DNS().Update(ctx, DNSPreset{ID: id, Name: id, ServersJSON: `[]`, SplitJSON: `[]`, Transport: "plain", UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if p, err := st.DNS().Get(ctx, id); err != nil || p.BlockAds {
			t.Fatalf("after update: %+v %v", p, err)
		}
	})
	t.Run("SetNodeOptions", func(t *testing.T) {
		st := openD1Store(t)
		nodeID := "nod_options"
		if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, '203.0.113.11', 'active', ?)`, nodeID, nodeID, unix(now)); err != nil {
			t.Fatal(err)
		}
		presetID := "dns_options"
		if err := st.DNS().Create(ctx, DNSPreset{ID: presetID, Name: presetID, ServersJSON: `[]`, SplitJSON: `[]`, Transport: "plain", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.DNS().SetNodeOptions(ctx, nodeID, []string{presetID}, presetID); err != nil {
			t.Fatal(err)
		}
		got, err := st.DNS().NodeOptions(ctx)
		if err != nil || len(got[nodeID]) != 1 || got[nodeID][0].PresetID != presetID || !got[nodeID][0].Default {
			t.Fatalf("node options = %+v, %v", got[nodeID], err)
		}
	})
	t.Run("SetSettings", func(t *testing.T) {
		st := openD1Store(t)
		if err := st.SetSettings(ctx, map[string]string{"edge.rewritten": "ready"}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSettings(ctx, map[string]string{"edge.rewritten": "updated"}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSettings(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if got, err := st.Setting(ctx, "edge.rewritten"); err != nil || got != "updated" {
			t.Fatalf("setting = %q, %v", got, err)
		}
	})
}

func TestD1RewrittenHealthProvisionUpdateMethods(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	newStore := func(t *testing.T) *Store {
		t.Helper()
		return openD1Store(t)
	}
	addNode := func(t *testing.T, st *Store, id string) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, '203.0.113.10', 'active', ?)`, id, id, now.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	newJob := func(id, nodeID, name string, created time.Time) NodeProvisionJob {
		return NodeProvisionJob{ID: id, NodeID: nodeID, Name: name, Address: "203.0.113.10", SSHHost: "203.0.113.10", SSHPort: 22,
			HostFingerprint: "SHA256:example", Secret: []byte("sealed"), CreatedBy: "admin", CreatedAt: created, UpdatedAt: created}
	}
	seedJob := func(t *testing.T, st *Store, id, nodeID, name, state string, created time.Time) {
		t.Helper()
		job := newJob(id, nodeID, name, created)
		if _, err := st.W.ExecContext(ctx, `INSERT INTO node_provision_job (
			id, node_id, name, address, ssh_host, ssh_port, host_fingerprint, secret, state, phase, created_by, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, job.ID, job.NodeID, job.Name, job.Address, job.SSHHost, job.SSHPort,
			job.HostFingerprint, job.Secret, state, state, job.CreatedBy, job.CreatedAt.Unix(), job.UpdatedAt.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	countEvents := func(t *testing.T, st *Store, jobID string) int {
		t.Helper()
		var count int
		if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM node_provision_event WHERE job_id = ?`, jobID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	newRollout := func(id string) RolloutRow {
		return RolloutRow{ID: id, Status: RolloutRunning, ToVersion: "v2", ToBuilt: 20, Manifest: []byte("manifest"), Signature: []byte("signature"),
			BatchSize: 1, CreatedAt: now}
	}

	t.Run("OpenAlert", func(t *testing.T) {
		st := newStore(t)
		a := HealthAlert{Kind: "node_down", Severity: 2, NodeID: "node_de", Subject: "agent", TitleKey: "title", WhyKey: "why"}
		first, reopened, err := st.OpenAlert(ctx, a, time.Hour, now)
		if err != nil || reopened || !first.OpenedAt.Equal(first.FirstSeen) {
			t.Fatalf("open: %+v reopened=%v err=%v", first, reopened, err)
		}
		if ok, err := st.ResolveAlert(ctx, first.ID, "cleared", now.Add(time.Minute)); err != nil || !ok {
			t.Fatalf("resolve: %v %v", ok, err)
		}
		again, reopened, err := st.OpenAlert(ctx, a, time.Hour, now.Add(30*time.Minute))
		if err != nil || !reopened || again.ID != first.ID || !again.FirstSeen.Equal(first.FirstSeen) || !again.OpenedAt.Equal(now.Add(30*time.Minute)) {
			t.Fatalf("reopen: %+v reopened=%v err=%v", again, reopened, err)
		}
		if ok, err := st.ResolveAlert(ctx, again.ID, "cleared", now.Add(40*time.Minute)); err != nil || !ok {
			t.Fatalf("resolve again: %v %v", ok, err)
		}
		fresh, reopened, err := st.OpenAlert(ctx, a, time.Hour, now.Add(2*time.Hour))
		if err != nil || reopened || fresh.ID == first.ID || !fresh.FirstSeen.Equal(fresh.OpenedAt) {
			t.Fatalf("fire after the window: %+v reopened=%v err=%v", fresh, reopened, err)
		}
	})
	t.Run("PutDoctor", func(t *testing.T) {
		st := newStore(t)
		addNode(t, st, "node_doctor")
		rows := []DoctorRow{{CheckID: "resolver", Status: 2, Detail: "old"}, {CheckID: "disk", Status: 1}}
		if err := st.PutDoctor(ctx, "node_doctor", rows, true, now); err != nil {
			t.Fatal(err)
		}
		if err := st.PutDoctor(ctx, "node_doctor", []DoctorRow{{CheckID: "resolver", Status: 1, Detail: "new"}}, false, now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		got, err := st.DoctorResults(ctx, "node_doctor")
		if err != nil || len(got) != 2 || got[0].CheckID != "disk" || got[1].Status != 1 || got[1].Detail != "new" {
			t.Fatalf("doctor rows: %+v %v", got, err)
		}
	})
	t.Run("RollupDaily", func(t *testing.T) {
		st := newStore(t)
		addNode(t, st, "node_health")
		if _, err := st.W.ExecContext(ctx, `INSERT INTO profile (id, protocol, name, settings_json, created_at, updated_at) VALUES ('prf_health', 'hysteria2', 'health', '{}', ?, ?)`, now.Unix(), now.Unix()); err != nil {
			t.Fatal(err)
		}
		if _, err := st.W.ExecContext(ctx, `INSERT INTO inbound (id, profile_id, node_id, created_at, updated_at) VALUES ('inb_health', 'prf_health', 'node_health', ?, ?)`, now.Unix(), now.Unix()); err != nil {
			t.Fatal(err)
		}
		at := now.Unix() - 2*86400 + 100
		if err := st.InsertSample(ctx, CheckSample{InboundID: "inb_health", At: time.Unix(at, 0), Status: 1, LatencyMS: 50, ConnectMS: 30, ResponseMS: 20}); err != nil {
			t.Fatal(err)
		}
		if got, err := st.SamplesSince(ctx, time.Unix(at, 0)); err != nil || len(got) != 1 || got[0].ConnectMS != 30 || got[0].ResponseMS != 20 {
			t.Fatalf("D1 sample columns: %+v %v", got, err)
		}
		if err := st.InsertSample(ctx, CheckSample{InboundID: "inb_health", At: time.Unix(at+1, 0), Status: 2, LatencyMS: 100}); err != nil {
			t.Fatal(err)
		}
		if err := st.RollupDaily(ctx, now); err != nil {
			t.Fatal(err)
		}
		rows, err := st.DailyRows(ctx, "inb_health")
		if err != nil || len(rows) != 1 || rows[0].OK != 1 || rows[0].Degraded != 1 || rows[0].P50MS != 50 || rows[0].P95MS != 100 {
			t.Fatalf("daily rows: %+v %v", rows, err)
		}
	})
	t.Run("createNodeProvisionJob", func(t *testing.T) {
		st := newStore(t)
		job := newJob("job_create", "node_create", "node-create", now)
		if err := st.createNodeProvisionJob(ctx, job, "created"); err != nil {
			t.Fatal(err)
		}
		got, err := st.NodeProvisionJob(ctx, job.ID)
		if err != nil || got.State != "queued" || countEvents(t, st, job.ID) != 1 {
			t.Fatalf("created job: %+v events=%d err=%v", got, countEvents(t, st, job.ID), err)
		}
		duplicate := newJob("job_create_2", "node_create", "node-create-2", now)
		if err := st.createNodeProvisionJob(ctx, duplicate, "created"); !errors.Is(err, ErrConflict) {
			t.Fatalf("duplicate node job: %v", err)
		}
	})
	t.Run("RequeueNodeProvisionJobs", func(t *testing.T) {
		st := newStore(t)
		seedJob(t, st, "job_running", "node_run", "node-run", "running", now)
		seedJob(t, st, "job_cancel", "node_cancel", "node-cancel", "cancel_requested", now)
		if err := st.RequeueNodeProvisionJobs(ctx, now.Add(time.Minute), nil); err != nil {
			t.Fatal(err)
		}
		if err := st.RequeueNodeProvisionJobs(ctx, now.Add(2*time.Minute), nil); err != nil {
			t.Fatal(err)
		}
		state1, _ := st.NodeProvisionJobState(ctx, "job_running")
		state2, _ := st.NodeProvisionJobState(ctx, "job_cancel")
		if state1 != "queued" || state2 != "cancelled" || countEvents(t, st, "job_running") != 1 || countEvents(t, st, "job_cancel") != 1 {
			t.Fatalf("states=%q,%q events=%d,%d", state1, state2, countEvents(t, st, "job_running"), countEvents(t, st, "job_cancel"))
		}
	})
	t.Run("RequestCancelNodeProvisionJob", func(t *testing.T) {
		st := newStore(t)
		seedJob(t, st, "job_cancel", "node_cancel", "node-cancel", "queued", now)
		state, changed, err := st.RequestCancelNodeProvisionJob(ctx, "job_cancel", now.Add(time.Minute), nil)
		if err != nil || !changed || state != "cancelled" {
			t.Fatalf("cancel queued: %q %v %v", state, changed, err)
		}
		state, changed, err = st.RequestCancelNodeProvisionJob(ctx, "job_cancel", now.Add(2*time.Minute), nil)
		if err != nil || changed || state != "cancelled" || countEvents(t, st, "job_cancel") != 1 {
			t.Fatalf("cancel again: %q %v %v events=%d", state, changed, err, countEvents(t, st, "job_cancel"))
		}
		seedJob(t, st, "job_cancel_running", "node_cancel_running", "node-cancel-running", "running", now)
		state, changed, err = st.RequestCancelNodeProvisionJob(ctx, "job_cancel_running", now.Add(time.Minute), nil)
		if err != nil || !changed || state != "cancel_requested" || countEvents(t, st, "job_cancel_running") != 1 {
			t.Fatalf("cancel running: %q %v %v events=%d", state, changed, err, countEvents(t, st, "job_cancel_running"))
		}
	})
	t.Run("FinishCancelledNodeProvisionJob", func(t *testing.T) {
		st := newStore(t)
		seedJob(t, st, "job_finish", "node_finish", "node-finish", "cancel_requested", now)
		finished, err := st.FinishCancelledNodeProvisionJob(ctx, "job_finish", now.Add(time.Minute), nil)
		if err != nil || !finished {
			t.Fatalf("finish cancellation: %v %v", finished, err)
		}
		finished, err = st.FinishCancelledNodeProvisionJob(ctx, "job_finish", now.Add(2*time.Minute), nil)
		if err != nil || finished || countEvents(t, st, "job_finish") != 1 {
			t.Fatalf("finish twice: %v %v events=%d", finished, err, countEvents(t, st, "job_finish"))
		}
	})
	t.Run("ClaimNodeProvisionJob", func(t *testing.T) {
		st := newStore(t)
		seedJob(t, st, "job_first", "node_first", "node-first", "queued", now)
		seedJob(t, st, "job_next", "node_next", "node-next", "queued", now.Add(time.Second))
		first, ok, err := st.ClaimNodeProvisionJob(ctx, now.Add(time.Minute))
		if err != nil || !ok || first.ID != "job_first" || first.State != "running" || countEvents(t, st, first.ID) != 1 {
			t.Fatalf("first claim: %+v %v %v", first, ok, err)
		}
		second, ok, err := st.ClaimNodeProvisionJob(ctx, now.Add(2*time.Minute))
		if err != nil || !ok || second.ID != "job_next" {
			t.Fatalf("second claim: %+v %v %v", second, ok, err)
		}
		if _, ok, err := st.ClaimNodeProvisionJob(ctx, now.Add(3*time.Minute)); err != nil || ok {
			t.Fatalf("empty claim: ok=%v err=%v", ok, err)
		}
	})
	t.Run("provision attempt cap", func(t *testing.T) { checkProvisionAttemptCap(t, newStore(t)) })
	t.Run("provision requeue leaves other states", func(t *testing.T) { checkProvisionRequeueLeavesOtherStates(t, newStore(t)) })
	t.Run("NodeProvisionJobsPending", func(t *testing.T) { checkProvisionPending(t, newStore(t)) })
	t.Run("updateNodeProvisionJobFromState", func(t *testing.T) {
		st := newStore(t)
		seedJob(t, st, "job_update", "node_update", "node-update", "running", now)
		if err := st.updateNodeProvisionJobFromState(ctx, "job_update", "running", "failed", "failed", "install_failed", []byte("sealed"), "failed", now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		got, err := st.NodeProvisionJob(ctx, "job_update")
		if err != nil || got.State != "failed" || got.ErrorCode != "install_failed" || countEvents(t, st, "job_update") != 1 {
			t.Fatalf("updated job: %+v events=%d err=%v", got, countEvents(t, st, "job_update"), err)
		}
		if err := st.updateNodeProvisionJobFromState(ctx, "job_update", "running", "failed", "failed", "again", nil, "", now); !errors.Is(err, ErrConflict) {
			t.Fatalf("stale state: %v", err)
		}
	})
	t.Run("CompleteNodeProvisionJob", func(t *testing.T) {
		st := newStore(t)
		addNode(t, st, "node_complete")
		seedJob(t, st, "job_complete", "node_complete", "node-complete", "running", now)
		access := NodeServerAccess{NodeID: "node_complete", NodeName: "node-complete", SSHHost: "203.0.113.10", SSHPort: 22,
			SSHUser: "user1", HostFingerprint: "SHA256:example", Password: []byte("sealed-password")}
		if err := st.CompleteNodeProvisionJob(ctx, "job_complete", access, now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		got, err := st.NodeServerAccess(ctx, "node_complete")
		if err != nil || string(got.Password) != "sealed-password" || countEvents(t, st, "job_complete") != 1 {
			t.Fatalf("completed access: %+v events=%d err=%v", got, countEvents(t, st, "job_complete"), err)
		}
		if err := st.CompleteNodeProvisionJob(ctx, "job_complete", access, now.Add(2*time.Minute)); !errors.Is(err, ErrNotFound) {
			t.Fatalf("complete twice: %v", err)
		}
	})
	t.Run("AddNodeToRunningRollout", func(t *testing.T) {
		st := newStore(t)
		rollout := newRollout("rol_join")
		if err := st.CreateRollout(ctx, rollout, []StepRow{{NodeID: "node_old", NodeName: "old", Stage: 0, State: StepPending}}); err != nil {
			t.Fatal(err)
		}
		if err := st.AddNodeToRunningRollout(ctx, rollout.ID, rollout.ToVersion, rollout.ToBuilt, 0, StepRow{NodeID: "node_new", NodeName: "new"}); err != nil {
			t.Fatal(err)
		}
		steps, err := st.RolloutSteps(ctx, rollout.ID)
		if err != nil || len(steps) != 2 || steps[0].NodeID != "node_new" || steps[0].Stage != 0 || steps[1].Stage != 1 {
			t.Fatalf("rollout steps: %+v %v", steps, err)
		}
	})
	t.Run("createRollout", func(t *testing.T) {
		st := newStore(t)
		rollout := newRollout("rol_create")
		addNode(t, st, "node_schedule")
		schedule := NodeUpdateScheduleRow{NodeID: "node_schedule", ToVersion: rollout.ToVersion, ToBuilt: rollout.ToBuilt,
			ScheduledAt: now.Add(time.Hour).Unix(), CreatedAt: now}
		if err := st.SetNodeUpdateSchedule(ctx, schedule); err != nil {
			t.Fatal(err)
		}
		if err := st.createRollout(ctx, rollout, []StepRow{{NodeID: "node_rollout", NodeName: "rollout", State: StepPending}}, &schedule, nil); err != nil {
			t.Fatal(err)
		}
		if got, err := st.ActiveRollout(ctx); err != nil || got.ID != rollout.ID {
			t.Fatalf("active rollout: %+v %v", got, err)
		}
		if schedules, err := st.NodeUpdateSchedules(ctx); err != nil || len(schedules) != 0 {
			t.Fatalf("consumed schedule: %+v %v", schedules, err)
		}
		if err := st.createRollout(ctx, newRollout("rol_second"), nil, nil, nil); !errors.Is(err, ErrConflict) {
			t.Fatalf("second active rollout: %v", err)
		}
	})
	t.Run("ReplaceWarpAccount", func(t *testing.T) {
		st := newStore(t)
		addNode(t, st, "node_warp")
		old := WarpAccountRow{NodeID: "node_warp", Source: WarpImported, SecretEnc: []byte("old"), PeerPublicKey: "old-key", CreatedAt: now, UpdatedAt: now}
		if err := st.CreateWarpAccount(ctx, old); err != nil {
			t.Fatal(err)
		}
		invalid := old
		invalid.Source = "invalid"
		if err := st.ReplaceWarpAccount(ctx, invalid); err == nil {
			t.Fatal("invalid replacement was accepted")
		}
		preserved, err := st.WarpAccount(ctx, "node_warp")
		if err != nil || string(preserved.SecretEnc) != "old" {
			t.Fatalf("failed replacement lost the old account: %+v %v", preserved, err)
		}
		next := old
		next.SecretEnc, next.PeerPublicKey, next.UpdatedAt = []byte("new"), "new-key", now.Add(time.Minute)
		if err := st.ReplaceWarpAccount(ctx, next); err != nil {
			t.Fatal(err)
		}
		got, err := st.WarpAccount(ctx, "node_warp")
		if err != nil || got.PeerPublicKey != "new-key" || string(got.SecretEnc) != "new" {
			t.Fatalf("replacement: %+v %v", got, err)
		}
	})
	t.Run("awgPrepareTx", func(t *testing.T) {
		st := newStore(t)
		addNode(t, st, "node_awg")
		if err := st.SetAwgPrepare(ctx, "node_awg", AwgPrepareRow{Want: true}); err != nil {
			t.Fatal(err)
		}
		if err := st.AwgPrepareStarted(ctx, "node_awg", now.Unix()); err != nil {
			t.Fatal(err)
		}
		if switched, err := st.AwgPrepareFinish(ctx, "node_awg", true, now.Add(time.Minute).Unix(), "", ""); err != nil || !switched {
			t.Fatalf("finish: switched=%v err=%v", switched, err)
		}
		var raw, backend string
		if err := st.R.QueryRowContext(ctx, `SELECT awg_prepare_json, awg_backend FROM node WHERE id = 'node_awg'`).Scan(&raw, &backend); err != nil {
			t.Fatal(err)
		}
		if prepared := parseAwgPrepare(raw); prepared.State != AwgPrepareDone || backend != "kernel" {
			t.Fatalf("AWG state: %+v backend=%q", prepared, backend)
		}
	})
}

func TestD1CountryChecksStorage(t *testing.T) {
	countryCheckStoreProof(t, openD1Store(t))
}

func TestD1IPv6Entry(t *testing.T) {
	ipv6EntryProof(t, openD1Store(t))
}

func TestD1CountryCheckFamilies(t *testing.T) {
	countryCheckFamilyProof(t, openD1Store(t))
}

func TestD1BlocklistChecksStorage(t *testing.T) {
	blocklistCheckStoreProof(t, openD1Store(t))
}

func TestD1TSPUChecksStorage(t *testing.T) {
	tspuCheckStoreProof(t, openD1Store(t))
}

func TestD1ExtChecksStorage(t *testing.T) {
	extCheckStoreProof(t, openD1Store(t))
}

func TestD1SilentPorts(t *testing.T) {
	silentPortStoreProof(t, openD1Store(t))
}

func TestD1SilentPortInputIsOneBatch(t *testing.T) {
	st := openD1Store(t)
	var err error
	calls := countD1Queries(t, js.Global().Get("__d1"), "SilentPortInput", func() {
		_, err = st.SilentPortInput(context.Background(), 0, 3600, 7200)
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.queries != 1 || calls.batches != 1 {
		t.Fatalf("SilentPortInput used %d D1 calls in %d batches, want 1 call in 1 read batch", calls.queries, calls.batches)
	}
}

func TestD1OwnProbeStorage(t *testing.T) {
	ownProbeStoreProof(t, openD1Store(t))
}

func TestD1OwnProbeEnrollUsesOneStatement(t *testing.T) {
	binding := js.Global().Get("__d1")
	st := openD1Store(t)
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	tokenHash, secretHash := sha256.Sum256([]byte("mgp_test_d1_token")), sha256.Sum256([]byte("mgps_test_d1_secret"))
	if err := st.CreateOwnProbe(ctx, OwnProbe{ID: "prb_d1_count", Name: "probe-de1", City: "de1", Kind: "home",
		TokenHash: tokenHash[:], TokenExpires: now.Add(time.Hour), CreatedAt: now, CreatedBy: "adm_test"}); err != nil {
		t.Fatal(err)
	}
	calls := countD1Queries(t, binding, "EnrollOwnProbe", func() {
		if _, err := st.EnrollOwnProbe(ctx, tokenHash[:], secretHash[:], 64512, "ExampleNet", "ExampleNet", "abcdef012345", now); err != nil {
			t.Fatal(err)
		}
	})
	if calls.queries != 1 || calls.batches != 0 {
		t.Fatalf("EnrollOwnProbe used %d sequential D1 calls and %d batches, want one UPDATE RETURNING", calls.queries, calls.batches)
	}
}

// The extra groups of a person on D1: the same proof as on SQLite (extra_group_test.go).
func TestD1ExtraGroups(t *testing.T) {
	extraGroupStoreProof(t, openD1Store)
}

// The node choice of many people and the counts of who really gets a node on D1: the same proof as on SQLite (users_nodes_store_test.go).
func TestD1UsersNodes(t *testing.T) {
	usersNodesStoreProof(t, openD1Store)
}

// The state of a person's page password on D1: the same proof as on SQLite (page_password_store_test.go).
func TestD1PagePassword(t *testing.T) {
	pagePasswordStoreProof(t, openD1Store)
}

func TestD1RelaysStorage(t *testing.T) {
	relayStoreProof(t, openD1Store(t))
}

func TestD1RelayModeStorage(t *testing.T) {
	relayModeStoreProof(t, openD1Store(t))
}

func TestD1RelayLegStorage(t *testing.T) {
	relayLegStoreProof(t, openD1Store(t))
}

func TestD1RelayActiveLegStorage(t *testing.T) {
	relayActiveLegProof(t, openD1Store(t))
}

func TestD1RelayCountersStorage(t *testing.T) {
	relayCounterStoreProof(t, openD1Store(t))
}

func TestD1RelayRace(t *testing.T) {
	relayRaceProof(t, openD1Store(t))
}

func TestD1ClientProbeReportsStorage(t *testing.T) {
	clientProbeStoreProof(t, openD1Store(t))
}

func TestD1LinkReasonsStorage(t *testing.T) {
	linkReasonsStoreProof(t, openD1Store(t))
}

func TestD1TunnelRefusalsStorage(t *testing.T) {
	tunnelRefusalsStoreProof(t, openD1Store(t))
}

func TestD1HelloKexStorage(t *testing.T) {
	helloKexStoreProof(t, openD1Store(t))
}

func TestD1LinkHourStorage(t *testing.T) {
	st := openD1Store(t)
	linkHourStoreProof(t, st)
	ctx := context.Background()
	since := time.Date(2026, 10, 23, 12, 20, 0, 0, time.UTC)
	var report []NodeLinkReport
	calls := countD1Queries(t, js.Global().Get("__d1"), "NodeLinkReports", func() {
		var err error
		report, err = st.NodeLinkReports(ctx, "nod_lh_a", since, true)
		if err != nil {
			t.Fatal(err)
		}
	})
	if calls.queries != 1 || calls.batches != 0 || len(report) == 0 {
		t.Fatalf("NodeLinkReports: %d D1 queries, %d batches, %d inbounds; want one query and rows", calls.queries, calls.batches, len(report))
	}
	var userLinks []UserLink
	calls = countD1Queries(t, js.Global().Get("__d1"), "UserLinksByHour", func() {
		var err error
		userLinks, err = st.UserLinksByHour(ctx, "usr_lh", since, true)
		if err != nil {
			t.Fatal(err)
		}
	})
	if calls.queries != 1 || calls.batches != 0 || len(userLinks) == 0 {
		t.Fatalf("UserLinksByHour: %d D1 queries, %d batches, %d rows; want one query and rows", calls.queries, calls.batches, len(userLinks))
	}
	var nodes []FleetConnectionNode
	calls = countD1Queries(t, js.Global().Get("__d1"), "FleetConnectionNodes", func() {
		var err error
		nodes, err = st.FleetConnectionNodes(ctx)
		if err != nil {
			t.Fatal(err)
		}
	})
	if calls.queries != 1 || calls.batches != 0 || len(nodes) != 2 {
		t.Fatalf("FleetConnectionNodes: %d D1 queries, %d batches, %d nodes; want one query and two nodes", calls.queries, calls.batches, len(nodes))
	}
	var sums []FleetNodeLinkSum
	calls = countD1Queries(t, js.Global().Get("__d1"), "FleetNodeLinkSums", func() {
		var err error
		sums, err = st.FleetNodeLinkSums(ctx, since)
		if err != nil {
			t.Fatal(err)
		}
	})
	if calls.queries != 1 || calls.batches != 0 || len(sums) == 0 {
		t.Fatalf("FleetNodeLinkSums: %d D1 queries, %d batches, %d rows; want one query and rows", calls.queries, calls.batches, len(sums))
	}
}

func TestD1NodeJournalStorage(t *testing.T) {
	nodeJournalStoreProof(t, openD1Store(t))
}

// The DNS of the link apps on D1 (migration 00069): the offer and a person's pick are written, read back in the one batch of the
// subscription's DNS read, removed by the reset with the picks per node, and taken away with a deleted preset.
func TestD1LinkDNS(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	for _, q := range []string{
		`INSERT INTO user_group (id, name, created_at) VALUES ('grp_link_dns', 'g', 1)`,
		`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_link_dns', 'alice', 'grp_link_dns', 1, x'01', x'02', 1)`,
		`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_link_dns', 'de1', '203.0.113.10', 'active', 1)`,
		`INSERT INTO dns_preset (id, name, description, builtin, servers, split, created_at, updated_at) VALUES ('dns_link_own', 'Own', '', 0, '[]', '[]', 1, 1)`,
	} {
		if _, err := st.W.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	d := st.DNS()
	if err := d.SetLinkOptions(ctx, []string{"dns_builtin_standard", "dns_link_own"}, "dns_link_own"); err != nil {
		t.Fatal(err)
	}
	if err := d.SetLinkOptions(ctx, []string{"dns_nope"}, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown preset in the offer: %v", err)
	}
	if err := d.SetUserLinkChoice(ctx, "usr_link_dns", "dns_link_own", now); err != nil {
		t.Fatal(err)
	}
	if err := d.SetUserLinkChoice(ctx, "usr_link_dns", "dns_link_own", now.Add(time.Second)); err != nil { // picked again: one row
		t.Fatal(err)
	}
	if err := d.SetUserNodeChoice(ctx, "usr_link_dns", "nod_link_dns", "dns_builtin_standard", now); err != nil {
		t.Fatal(err)
	}
	var data DNSSubscriptionData
	var err error
	calls := countD1Queries(t, js.Global().Get("__d1"), "SubscriptionData", func() { data, err = d.SubscriptionData(ctx, "usr_link_dns") })
	if err != nil || calls.queries != 1 || calls.batches != 1 {
		t.Fatalf("the DNS read: %v, %d calls in %d batches", err, calls.queries, calls.batches)
	}
	if data.LinkPick != "dns_link_own" || data.LinkPickMs != now.Add(time.Second).UnixMilli() || len(data.LinkOptions) != 2 ||
		data.LinkOptions[0] != (LinkDNSOption{PresetID: "dns_builtin_standard"}) || data.LinkOptions[1] != (LinkDNSOption{PresetID: "dns_link_own", Default: true}) {
		t.Fatalf("link data = %+v %+v %d", data.LinkOptions, data.LinkPick, data.LinkPickMs)
	}
	if n, err := d.ResetUserNodeChoices(ctx, "usr_link_dns"); err != nil || n != 2 {
		t.Fatalf("reset = %d, %v", n, err)
	}
	if err := d.SetUserLinkChoice(ctx, "usr_link_dns", "dns_link_own", now); err != nil {
		t.Fatal(err)
	}
	if err := d.Delete(ctx, "dns_link_own"); err != nil {
		t.Fatal(err)
	}
	if eff, err := d.EffectiveData(ctx, "usr_link_dns"); err != nil || eff.LinkPick != "" || len(eff.LinkOptions) != 1 || eff.LinkOptions[0].Default {
		t.Fatalf("after the preset was deleted: %+v %v", eff, err)
	}
}

func TestD1NodeRuntimeStorage(t *testing.T) {
	nodeRuntimeStoreProof(t, openD1Store(t))
}

// The client catalogue's device query is a plain read of the link devices with a VLESS credential; D1 answers it like SQLite.
func TestD1ClientCompatDevices(t *testing.T) {
	ctx := context.Background()
	st := openD1Store(t)
	now := time.Unix(1_800_000_000, 0).UTC()
	if err := st.Access().CreateGroup(ctx, AccessGroup{ID: "grp_compat", Name: "Compat", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	u := AccessUser{ID: "usr_alice", Name: "alice", GroupID: "grp_compat", Status: "active", AppHapp: true, AppAmnezia: true,
		AllNodes: true, QuotaReset: "month", PeriodStart: now, DeviceLimit: 5, SubTokenHash: []byte("subscription-hash"),
		SubTokenEnc: []byte("sealed"), CreatedAt: now}
	if err := st.Access().CreateUser(ctx, u, AccessDevice{}, nil); err != nil {
		t.Fatal(err)
	}
	issue := func(tag, protocol string) LinkIssue {
		return func(string, map[string]bool) ([]AccessCred, error) {
			return []AccessCred{{ID: "crd_" + tag, UserID: u.ID, Protocol: protocol, SecretEnc: []byte("sealed"), DataJSON: `{}`}}, nil
		}
	}
	dev := func(tag string) AccessDevice {
		return AccessDevice{ID: "dev_" + tag, UserID: u.ID, HWIDHash: HWIDHash(u.ID, tag+"aaaaaaaaaaaaaaaa"), Kind: DeviceKindLink, Platform: "android", Client: "Happ/3.4.2"}
	}
	if _, err := st.Access().EnsureLinkDevice(ctx, dev("vless"), 5, now, issue("vless", "vless")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Access().EnsureLinkDevice(ctx, dev("hy2"), 5, now, issue("hy2", "hysteria2")); err != nil {
		t.Fatal(err)
	}
	got, err := st.Access().ClientCompatDevices(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "dev_vless" || got[0].Client != "Happ/3.4.2" || got[0].Platform != "android" || got[0].Shared || got[0].LastSeenAt.IsZero() {
		t.Fatalf("devices = %+v", got)
	}
}

func TestD1RelayAudienceStorage(t *testing.T) {
	relayAudienceProof(t, openD1Store(t))
}

// How a node is handed out runs on D1 too: the first node goes to every group, a later one to none, a group made later does not
// get a held node, and a share set afterwards reads back.
func TestD1NodeShare(t *testing.T) {
	st := openD1Store(t)
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0).UTC()
	for _, g := range []string{"family", "friends"} {
		if err := st.Access().CreateGroup(ctx, AccessGroup{ID: "grp_" + g, Name: g, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"de1", "nl1"} {
		if _, err := st.CreateEnrollment(ctx, &NodeRow{ID: "nod_" + n, Name: n, Address: n + ".example.com"}, "", []byte("tok-"+n), "adm_test", now, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Access().CreateGroup(ctx, AccessGroup{ID: "grp_later", Name: "later", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	shares, err := st.NodeShares(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if shares["nod_de1"].Mode() != ShareAll || shares["nod_de1"].Receiving != 3 || shares["nod_nl1"].Mode() != ShareNone || shares["nod_nl1"].Groups != 3 {
		t.Fatalf("shares: %+v", shares)
	}
	if err := st.Access().SetNodeShare(ctx, "nod_nl1", NodeShareChoice{Mode: ShareListed, GroupIDs: []string{"grp_family", "grp_later"}}, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if shares, err = st.NodeShares(ctx); err != nil || shares["nod_nl1"].Mode() != ShareListed || shares["nod_nl1"].Receiving != 2 || shares["nod_nl1"].ChangedAt.Unix() != now.Add(time.Hour).Unix() {
		t.Fatalf("after listing: %+v %v", shares["nod_nl1"], err)
	}
	groups, err := st.Access().Groups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if want := g.Name == "friends"; want != (len(g.DisabledNodeIDs) == 1 && g.DisabledNodeIDs[0] == "nod_nl1") {
			t.Errorf("group %s: disabled %v", g.Name, g.DisabledNodeIDs)
		}
	}
	if err := st.Access().SetNodeShare(ctx, "nod_nl1", NodeShareChoice{Mode: ShareAll}, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if shares, err = st.NodeShares(ctx); err != nil || shares["nod_nl1"].Mode() != ShareAll || shares["nod_nl1"].Receiving != 3 {
		t.Fatalf("after all: %+v %v", shares["nod_nl1"], err)
	}
}

func TestD1RelayTargetChange(t *testing.T) { relayTargetChangeProof(t, openD1Store(t)) }

func TestD1InboundTraffic(t *testing.T) { inboundTrafficProof(t, openD1Store(t)) }

func TestD1WireGuardTraffic(t *testing.T) { wireGuardTrafficProof(t, openD1Store(t)) }
func TestD1InboundKey(t *testing.T)       { inboundKeyProof(t, openD1Store(t)) }

func TestD1UserNoticeWeekCounts(t *testing.T) { userNoticeWeekProof(t, openD1Store(t)) }

func TestD1RetiredInboundProof(t *testing.T) {
	retiredInboundProof(t, openD1Store(t))
}
