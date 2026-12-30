//go:build !js

package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSetupTokenStatus(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	if admin, expiry, active, err := s.SetupTokenStatus(ctx, now); err != nil || admin || active || !expiry.IsZero() {
		t.Fatalf("empty store status = admin %v, expiry %v, active %v, err %v", admin, expiry, active, err)
	}
	if err := s.PutSetupToken(ctx, []byte("setup"), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if admin, expiry, active, err := s.SetupTokenStatus(ctx, now); err != nil || admin || !active || !expiry.Equal(now.Add(time.Hour)) {
		t.Fatalf("pending token status = admin %v, expiry %v, active %v, err %v", admin, expiry, active, err)
	}
	if admin, expiry, active, err := s.SetupTokenStatus(ctx, now.Add(time.Hour)); err != nil || admin || active || !expiry.IsZero() {
		t.Fatalf("expired token status = admin %v, expiry %v, active %v, err %v", admin, expiry, active, err)
	}
	firstAdmin(t, s, now)
	if admin, _, active, err := s.SetupTokenStatus(ctx, now); err != nil || !admin || active {
		t.Fatalf("completed setup status = admin %v, active %v, err %v", admin, active, err)
	}
}

func firstAdmin(t *testing.T, s *Store, now time.Time) Admin {
	t.Helper()
	ctx := context.Background()
	if err := s.PutSetupToken(ctx, []byte("t"), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	a := Admin{ID: NewID("adm_"), DisplayName: "Ada", Role: RoleOwner, UserHandle: []byte("h-" + NewID(""))}
	pk := Passkey{ID: NewID("pk_"), AdminID: a.ID, CredentialID: []byte("cred-1"), PublicKey: []byte("k"), Name: "First"}
	if err := s.CreateFirstAdmin(ctx, []byte("t"), now, a, pk); err != nil {
		t.Fatal(err)
	}
	return a
}

// Stale rows are dropped, but not looked for on every attempt: once a minute is enough, also after the clock went back.
func TestStaleLoginFailuresAreSweptOnceAMinute(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	const window, lock = time.Hour, 15 * time.Minute
	record := func(login string, at time.Time) {
		t.Helper()
		if _, err := s.RecordLoginFailure(ctx, login, at, 5, window, lock); err != nil {
			t.Fatal(err)
		}
	}
	rows := func() (n int) {
		t.Helper()
		if err := s.R.QueryRowContext(ctx, `SELECT count(*) FROM login_failure`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	record("a", now.Add(-2*time.Hour))
	record("b", now)
	if rows() != 1 {
		t.Fatalf("a stale row stayed: %d rows", rows())
	}
	record("c", now.Add(-90*time.Minute)) // the clock went back: sweeps, nothing is stale yet
	record("d", now.Add(-90*time.Minute+30*time.Second))
	if _, err := s.W.ExecContext(ctx, `UPDATE login_failure SET last_at = 1 WHERE login = 'c'`); err != nil {
		t.Fatal(err)
	}
	record("e", now.Add(-90*time.Minute+59*time.Second))
	if rows() != 4 {
		t.Fatalf("swept again within the minute: %d rows", rows())
	}
	record("e", now.Add(-90*time.Minute+60*time.Second))
	if rows() != 3 {
		t.Fatalf("not swept after a minute: %d rows", rows())
	}
}

func TestLoginFailures(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	const window, lock = time.Hour, 15 * time.Minute

	if f, err := s.LoginFailures(ctx, "ada", now, window); err != nil || f.Failures != 0 || f.Locked(now) {
		t.Fatalf("fresh login: %+v %v", f, err)
	}
	for i := 1; i <= 4; i++ {
		f, err := s.RecordLoginFailure(ctx, "ada", now, 5, window, lock)
		if err != nil || f.Failures != i || f.Locked(now) {
			t.Fatalf("failure %d: %+v %v", i, f, err)
		}
	}
	f, err := s.RecordLoginFailure(ctx, "ada", now, 5, window, lock)
	if err != nil || f.Failures != 5 || !f.Locked(now) || !f.LockedUntil.Equal(now.Add(lock)) {
		t.Fatalf("fifth failure: %+v %v", f, err)
	}
	if got, _ := s.LoginFailures(ctx, "ada", now.Add(lock-time.Second), window); !got.Locked(now.Add(lock - time.Second)) {
		t.Error("lock ended early")
	}
	// After the lock: clean slate, and the next failure starts counting at one.
	after := now.Add(lock + time.Second)
	if got, _ := s.LoginFailures(ctx, "ada", after, window); got.Failures != 0 || got.Locked(after) {
		t.Errorf("lock did not end: %+v", got)
	}
	if f, _ := s.RecordLoginFailure(ctx, "ada", after, 5, window, lock); f.Failures != 1 || f.Locked(after) {
		t.Errorf("count after the lock: %+v", f)
	}
	// Failures older than the window do not add up; other logins are independent.
	s.RecordLoginFailure(ctx, "bob", now, 5, window, lock)
	s.RecordLoginFailure(ctx, "bob", now, 5, window, lock)
	later := now.Add(window + time.Minute)
	if f, _ := s.RecordLoginFailure(ctx, "bob", later, 5, window, lock); f.Failures != 1 {
		t.Errorf("stale failures counted: %+v", f)
	}
	if f, _ := s.LoginFailures(ctx, "carol", now, window); f.Failures != 0 {
		t.Error("logins share a counter")
	}
	// A success forgets.
	if err := s.ClearLoginFailures(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if f, _ := s.LoginFailures(ctx, "bob", later, window); f.Failures != 0 {
		t.Errorf("not cleared: %+v", f)
	}
	for range 2 {
		if _, err := s.RecordLoginFailure(ctx, "reserved", later, 5, window, lock); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ReleaseLoginFailure(ctx, "reserved", 5); err != nil {
		t.Fatal(err)
	}
	if f, _ := s.LoginFailures(ctx, "reserved", later, window); f.Failures != 1 {
		t.Errorf("released one reservation cleared the earlier failure: %+v", f)
	}
	if err := s.ReleaseLoginFailure(ctx, "reserved", 5); err != nil {
		t.Fatal(err)
	}
	if f, _ := s.LoginFailures(ctx, "reserved", later, window); f.Failures != 0 {
		t.Errorf("released last reservation left a failure: %+v", f)
	}
	// Stale rows (made-up logins) are dropped as new failures come in.
	for _, name := range []string{"x1", "x2", "x3"} {
		s.RecordLoginFailure(ctx, name, now, 5, window, lock)
	}
	s.RecordLoginFailure(ctx, "fresh", later.Add(time.Hour), 5, window, lock)
	var n int
	s.R.QueryRow(`SELECT count(*) FROM login_failure WHERE login IN ('x1','x2','x3')`).Scan(&n)
	if n != 0 {
		t.Errorf("%d stale rows survived", n)
	}
}

func TestReleaseLoginFailureClearsLockBelowTheLimit(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	for range 5 {
		if _, err := s.RecordLoginFailure(ctx, "owner", now, 6, time.Hour, 15*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	locked, err := s.LockLoginFailure(ctx, "owner", 5, now, time.Hour, 15*time.Minute)
	if err != nil || !locked.Locked(now) {
		t.Fatalf("failure state before release: %+v, %v", locked, err)
	}
	if err := s.ReleaseLoginFailure(ctx, "owner", 5); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoginFailures(ctx, "owner", now, time.Hour)
	if err != nil || got.Failures != 4 || got.Locked(now) {
		t.Fatalf("failure state after release: %+v, %v; want four failures and no lock", got, err)
	}
}

func TestPasswordCredential(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now().UTC()
	s.PutSetupToken(ctx, []byte("t"), now.Add(time.Hour))
	a := Admin{ID: NewID("adm_"), DisplayName: "Ada", Role: RoleOwner, UserHandle: []byte("h")}
	if err := s.CreateFirstAdminPassword(ctx, []byte("t"), now, a, PasswordCred{Login: "ada", Hash: "$argon2id$x", TOTPSecret: []byte("sealed"), TOTPStep: 7}); err != nil {
		t.Fatal(err)
	}
	// The token is spent, and there is no passkey row.
	if err := s.CreateFirstAdminPassword(ctx, []byte("t"), now, Admin{ID: "adm_2", DisplayName: "x", Role: RoleOwner, UserHandle: []byte("h2")}, PasswordCred{Login: "eve", Hash: "h", TOTPSecret: []byte("s")}); !errors.Is(err, ErrSetupClosed) {
		t.Fatalf("second password admin: %v", err)
	}
	if pks, _ := s.PasskeysByAdmin(ctx, a.ID); len(pks) != 0 {
		t.Error("password admin has a passkey")
	}
	c, err := s.PasswordByLogin(ctx, "ada")
	if err != nil || c.AdminID != a.ID || c.Hash != "$argon2id$x" || string(c.TOTPSecret) != "sealed" || c.TOTPStep != 7 {
		t.Fatalf("round trip: %+v %v", c, err)
	}
	if _, err := s.PasswordByLogin(ctx, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown login: %v", err)
	}
	if ok, _ := s.AdminHasPassword(ctx, a.ID); !ok {
		t.Error("AdminHasPassword")
	}
	if ok, _ := s.AdminHasPassword(ctx, "adm_other"); ok {
		t.Error("AdminHasPassword for another admin")
	}
	// A TOTP step can only move forward, once per value.
	for _, tc := range []struct {
		step int64
		want bool
	}{{7, false}, {6, false}, {8, true}, {8, false}, {20, true}, {9, false}} {
		if got, err := s.AdvanceTOTPStep(ctx, a.ID, tc.step); err != nil || got != tc.want {
			t.Errorf("step %d: %v %v, want %v", tc.step, got, err, tc.want)
		}
	}
	// A password sign-in makes its session only while the credential it checked is still the current one: a reset that
	// lands between the check and the insert wins.
	sess := Session{TokenHash: []byte("tok1"), AdminID: a.ID, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}
	if _, err := s.RecordLoginFailure(ctx, c.Login, now, 5, time.Hour, 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := s.CreatePasswordSession(ctx, sess, c, c.Login, "code:"+c.Login); err != nil {
		t.Fatalf("session with the current credential: %v", err)
	}
	if f, err := s.LoginFailures(ctx, c.Login, now, time.Hour); err != nil || f.Failures != 0 {
		t.Fatalf("successful password session left login failures: %+v, %v", f, err)
	}
	for range 5 {
		if _, err := s.RecordLoginFailure(ctx, c.Login, now, 5, time.Hour, 15*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	sess.TokenHash = []byte("tok_locked")
	if err := s.CreatePasswordSession(ctx, sess, c, c.Login, "code:"+c.Login); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session while the login is locked: %v", err)
	}
	if err := s.ClearLoginFailures(ctx, c.Login); err != nil {
		t.Fatal(err)
	}
	if _, err := s.W.ExecContext(ctx, `UPDATE admin_password SET hash = 'new', totp_secret = x'00' WHERE admin_id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	sess.TokenHash = []byte("tok2")
	if err := s.CreatePasswordSession(ctx, sess, c, c.Login, "code:"+c.Login); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session with a replaced credential: %v", err)
	}
	if _, _, err := s.SessionWithAdmin(ctx, []byte("tok2")); err == nil {
		t.Error("the stale sign-in left a session")
	}
}

func TestUpgradePasswordHashIsCompareAndSwap(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	a := firstAdmin(t, s, now)
	if err := s.AddPassword(ctx, PasswordCred{AdminID: a.ID, Login: "owner", Hash: "old", TOTPSecret: []byte("sealed")}, now); err != nil {
		t.Fatal(err)
	}

	if changed, err := s.UpgradePasswordHash(ctx, a.ID, "wrong", "new"); err != nil || changed {
		t.Fatalf("wrong old hash: changed=%v err=%v", changed, err)
	}
	c, err := s.PasswordByAdmin(ctx, a.ID)
	if err != nil || c.Hash != "old" {
		t.Fatalf("hash after wrong compare: %q err=%v", c.Hash, err)
	}
	if changed, err := s.UpgradePasswordHash(ctx, a.ID, "old", "new"); err != nil || !changed {
		t.Fatalf("right old hash: changed=%v err=%v", changed, err)
	}
	c, err = s.PasswordByAdmin(ctx, a.ID)
	if err != nil || c.Hash != "new" {
		t.Fatalf("hash after upgrade: %q err=%v", c.Hash, err)
	}
	if changed, err := s.UpgradePasswordHash(ctx, "adm_unknown", "old", "new"); err != nil || changed {
		t.Fatalf("unknown admin: changed=%v err=%v", changed, err)
	}
}

func TestPasskeyAddRemove(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	a := firstAdmin(t, s, now)
	first, _ := s.PasskeysByAdmin(ctx, a.ID)
	if len(first) != 1 || !first[0].LastUsedAt.IsZero() {
		t.Fatalf("first passkey: %+v", first)
	}
	// The only passkey of an admin without a password stays.
	if _, err := s.DeletePasskey(ctx, a.ID, first[0].ID, nil, now); !errors.Is(err, ErrLastMethod) {
		t.Fatalf("last passkey removed: %v", err)
	}
	if err := s.AddPasskey(ctx, Passkey{ID: "pk_2", AdminID: a.ID, CredentialID: []byte("cred-2"), PublicKey: []byte("k"), Name: "Phone", Transports: []string{"hybrid"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPasskey(ctx, Passkey{ID: "pk_3", AdminID: a.ID, CredentialID: []byte("cred-2"), PublicKey: []byte("k")}, now); err == nil {
		t.Fatal("duplicate credential id accepted")
	}
	s.TouchPasskey(ctx, []byte("cred-2"), 1, 0, now.Add(time.Minute))
	got, _ := s.PasskeyByCredentialID(ctx, []byte("cred-2"))
	if !got.LastUsedAt.Equal(now.Add(time.Minute)) || got.Name != "Phone" {
		t.Errorf("passkey: %+v", got)
	}
	// Another admin's (or an unknown) id is NotFound, not a silent success.
	if _, err := s.DeletePasskey(ctx, "adm_other", "pk_2", nil, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("foreign delete: %v", err)
	}
	if _, err := s.DeletePasskey(ctx, a.ID, "pk_nope", nil, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown delete: %v", err)
	}
	if _, err := s.DeletePasskey(ctx, a.ID, "pk_2", nil, now); err != nil {
		t.Fatal(err)
	}
	if pks, _ := s.PasskeysByAdmin(ctx, a.ID); len(pks) != 1 {
		t.Errorf("%d passkeys left", len(pks))
	}
	// With a password on the account the last passkey may go.
	s.W.Exec(`INSERT INTO admin_password (admin_id, login, hash, totp_secret, created_at) VALUES (?, 'ada', 'h', x'00', 1)`, a.ID)
	if _, err := s.DeletePasskey(ctx, a.ID, first[0].ID, nil, now); err != nil {
		t.Fatalf("last passkey with a password fallback: %v", err)
	}
}

func TestAdminSessionManagement(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	a := firstAdmin(t, s, now)
	mk := func(tok string, seen time.Duration, admin string) {
		t.Helper()
		if err := s.CreateSession(ctx, Session{TokenHash: []byte(tok), AdminID: admin, CreatedAt: now, LastSeenAt: now.Add(seen), ExpiresAt: now.Add(time.Hour), IP: "203.0.113.1", UserAgent: "ua"}); err != nil {
			t.Fatal(err)
		}
	}
	mk("s1", 0, a.ID)
	mk("s2", time.Minute, a.ID)
	mk("s3", 2*time.Minute, a.ID)
	list, err := s.SessionsByAdmin(ctx, a.ID)
	if err != nil || len(list) != 3 || string(list[0].TokenHash) != "s3" || list[2].IP != "203.0.113.1" {
		t.Fatalf("list: %+v %v", list, err)
	}
	if _, err := s.DeleteAdminSession(ctx, "adm_other", []byte("s1"), now); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted another admin's session")
	}
	if n, err := s.DeleteAdminSession(ctx, a.ID, []byte("s1"), now); n.Count != 1 || err != nil {
		t.Fatalf("delete own: %v %v", n, err)
	}
	if _, err := s.DeleteAdminSession(ctx, a.ID, []byte("s1"), now); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted twice")
	}
	if n, err := s.DeleteOtherSessions(ctx, a.ID, []byte("s2"), now); n.Count != 1 || err != nil {
		t.Fatalf("others: %v %v", n, err)
	}
	if list, _ := s.SessionsByAdmin(ctx, a.ID); len(list) != 1 || string(list[0].TokenHash) != "s2" {
		t.Fatalf("remaining: %+v", list)
	}
	// Without a current session to keep, "all others" is all of them.
	if n, _ := s.DeleteOtherSessions(ctx, a.ID, nil, now); n.Count != 1 {
		t.Errorf("nil keep deleted %v", n)
	}
}

func TestAuditList(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	a := firstAdmin(t, s, now)
	add := func(actor, action, source, ip string) {
		t.Helper()
		if err := s.Audit(ctx, now, AuditEntry{Actor: actor, Action: action, Result: "ok", Source: source, IP: ip}); err != nil {
			t.Fatal(err)
		}
	}
	add(a.ID, "login", "", "203.0.113.1") // defaults to panel
	add("anonymous", "login", AuditPanel, "")
	add(a.ID, "node_add", AuditBot, "")
	add(a.ID, "user_create", AuditMCP, "")
	add(a.ID, "user_create", AuditAPI, "198.51.100.2")
	add(a.ID, "node_restart", AuditBot, "")

	all, err := s.ListAudit(ctx, "", 0, 100)
	if err != nil || len(all) != 6 || all[0].Action != "node_restart" || all[5].Action != "login" {
		t.Fatalf("all: %+v %v", all, err)
	}
	if all[5].Source != AuditPanel || all[5].IP != "203.0.113.1" || all[5].ActorName != "Ada" || all[4].ActorName != "" || all[4].Actor != "anonymous" {
		t.Errorf("row fields: %+v / %+v", all[5], all[4])
	}
	bot, _ := s.ListAudit(ctx, AuditBot, 0, 100)
	if len(bot) != 2 || bot[0].Action != "node_restart" || bot[1].Action != "node_add" {
		t.Errorf("bot filter: %+v", bot)
	}
	// Paging by id, newest first, with the source filter.
	p1, _ := s.ListAudit(ctx, "", 0, 4)
	p2, _ := s.ListAudit(ctx, "", p1[len(p1)-1].ID, 4)
	if len(p1) != 4 || len(p2) != 2 || p1[3].ID <= p2[0].ID || p2[1].ID != all[5].ID {
		t.Errorf("paging: %d %d", len(p1), len(p2))
	}
	if rows, _ := s.ListAudit(ctx, AuditMCP, bot[0].ID, 10); len(rows) != 1 {
		t.Errorf("filter + cursor: %+v", rows)
	}
	if err := s.Audit(ctx, now, AuditEntry{Actor: "x", Action: "y", Result: "ok", Source: "telepathy"}); err == nil {
		t.Error("unknown audit source accepted")
	}
}

// One kind of action: some exact actions, some prefixes (with LIKE's own characters taken literally), the failures.
func TestAuditListByKind(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now()
	for _, r := range [][2]string{
		{"login", "fail"}, {"login", "ok"}, {"user_create", "ok"}, {"userXcreate", "ok"}, {"users_disable", "ok"},
		{"node.retire", "ok"}, {"nodeXretire", "ok"}, {"call", "ok"}, {"lockout", "locked"}, {"captcha", ""},
	} {
		if err := s.Audit(ctx, now, AuditEntry{Actor: "a", Action: r[0], Result: r[1]}); err != nil {
			t.Fatal(err)
		}
	}
	actions := func(q AuditQuery) string {
		t.Helper()
		q.Limit = 100
		rows, err := s.ListAuditQuery(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for i := len(rows) - 1; i >= 0; i-- {
			out = append(out, rows[i].Action+"/"+rows[i].Result)
		}
		return strings.Join(out, " ")
	}
	if got := actions(AuditQuery{Actions: []string{"login", "lockout"}}); got != "login/fail login/ok lockout/locked" {
		t.Errorf("actions: %s", got)
	}
	if got := actions(AuditQuery{Prefixes: []string{"user_", "users_", "node."}}); got != "user_create/ok users_disable/ok node.retire/ok" {
		t.Errorf("prefixes (an underscore or a dot is not a wildcard): %s", got)
	}
	if got := actions(AuditQuery{Actions: []string{"call"}, Prefixes: []string{"user_"}}); got != "user_create/ok call/ok" {
		t.Errorf("both: %s", got)
	}
	if got := actions(AuditQuery{Failed: true}); got != "login/fail lockout/locked" {
		t.Errorf("failures: %s", got)
	}
	if got := actions(AuditQuery{Failed: true, Actions: []string{"lockout"}, Source: AuditPanel}); got != "lockout/locked" {
		t.Errorf("failures of one action and source: %s", got)
	}
}

func TestDatabaseFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no POSIX mode bits on Windows")
	}
	old := umask(0o022) // a permissive umask: the code must not depend on the process having set a strict one
	defer umask(old)
	ctx := context.Background()
	dir := t.TempDir()
	check := func(path string) {
		t.Helper()
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s has mode %04o", filepath.Base(path), fi.Mode().Perm())
		}
	}
	// New database: main file, and the WAL/SHM files once there has been a write.
	path := filepath.Join(dir, "new.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	s.SetSettings(ctx, map[string]string{"a": "b"})
	check(path)
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); err == nil {
			check(path + suffix)
		}
	}
	s.Close()
	// An existing world-readable database (older install) is tightened on open.
	old2 := filepath.Join(dir, "old.db")
	if err := os.WriteFile(old2, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chmod(old2, 0o644)
	s2, err := Open(ctx, old2)
	if err != nil {
		t.Fatal(err)
	}
	s2.SetSettings(ctx, map[string]string{"a": "b"})
	check(old2)
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(old2 + suffix); err == nil {
			check(old2 + suffix)
		}
	}
	s2.Close()
}

// The agent-facing filters run in SQL: an action substring, an actor substring (id or name), a time window, and they
// combine with the paging cursor, so a page is full of matching rows instead of being thinned afterwards.
func TestAuditQuerySinceActorContains(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now()
	add := func(at time.Time, actor, action, result string) {
		t.Helper()
		if err := s.Audit(ctx, at, AuditEntry{Actor: actor, Action: action, Result: result}); err != nil {
			t.Fatal(err)
		}
	}
	add(now.Add(-48*time.Hour), "mcp:tok_a", "user_create", "ok")
	add(now.Add(-2*time.Hour), "mcp:tok_a", "user_disable", "ok")
	add(now.Add(-time.Hour), "token:tok_b", "node_restart", "fail")
	add(now.Add(-time.Minute), "anonymous", "login", "fail")
	actions := func(q AuditQuery) string {
		t.Helper()
		q.Limit = 100
		rows, err := s.ListAuditQuery(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for i := len(rows) - 1; i >= 0; i-- {
			out = append(out, rows[i].Action)
		}
		return strings.Join(out, " ")
	}
	if got := actions(AuditQuery{Since: now.Add(-24 * time.Hour)}); got != "user_disable node_restart login" {
		t.Errorf("since: %s", got)
	}
	if got := actions(AuditQuery{Contains: "user_"}); got != "user_create user_disable" {
		t.Errorf("contains: %s", got)
	}
	if got := actions(AuditQuery{Contains: "user%"}); got != "" {
		t.Errorf("a percent sign is literal: %s", got)
	}
	if got := actions(AuditQuery{Actor: "tok_a"}); got != "user_create user_disable" {
		t.Errorf("actor: %s", got)
	}
	if got := actions(AuditQuery{Actor: "tok_", Failed: true, Since: now.Add(-24 * time.Hour)}); got != "node_restart" {
		t.Errorf("actor, failed and since: %s", got)
	}
}

func TestPruneAudit(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now()
	for i, age := range []time.Duration{500, 450, 401, 399, 1} {
		if err := s.Audit(ctx, now.Add(-age*24*time.Hour), AuditEntry{Actor: "a", Action: fmt.Sprint("x", i), Result: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.PruneAudit(ctx, now.Add(-400*24*time.Hour), 2) // a batch smaller than the backlog
	if err != nil || n != 3 {
		t.Fatalf("pruned %d: %v", n, err)
	}
	rows, _ := s.ListAudit(ctx, "", 0, 10)
	if len(rows) != 2 || rows[0].Action != "x4" || rows[1].Action != "x3" {
		t.Fatalf("left: %+v", rows)
	}
}

func TestPruneAuditCapsBatchesPerSweep(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now()
	const batch = 2000
	const rows = auditPruneMaxBatches*batch + 3
	_, err := s.W.ExecContext(ctx, `WITH RECURSIVE seq(n) AS (
		SELECT 1 UNION ALL SELECT n + 1 FROM seq WHERE n < ?
	)
	INSERT INTO audit (ts, actor, action, params, result, source)
	SELECT ?, 'a', 'bulk', '{}', 'ok', 'panel' FROM seq`, rows, now.Add(-500*24*time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}

	got, err := s.PruneAudit(ctx, now.Add(-400*24*time.Hour), batch)
	if err != nil || got != auditPruneMaxBatches*batch {
		t.Fatalf("first sweep pruned %d: %v, want %d", got, err, auditPruneMaxBatches*batch)
	}
	var left int
	if err := s.R.QueryRowContext(ctx, `SELECT count(*) FROM audit WHERE action = 'bulk'`).Scan(&left); err != nil || left != 3 {
		t.Fatalf("rows after first sweep = %d, %v, want 3", left, err)
	}
	got, err = s.PruneAudit(ctx, now.Add(-400*24*time.Hour), batch)
	if err != nil || got != 3 {
		t.Fatalf("next sweep pruned %d: %v, want the remaining 3", got, err)
	}
}

// The change of a credential and the end of the sessions are one transaction: when the sessions cannot end, the credential stays.
func TestCredentialChangeIsOneTransactionWithTheSessions(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	a := firstAdmin(t, s, now)
	pks, err := s.PasskeysByAdmin(ctx, a.ID)
	if err != nil || len(pks) != 1 {
		t.Fatalf("passkeys: %+v %v", pks, err)
	}
	if err := s.CreateSession(ctx, Session{TokenHash: []byte("s1"), AdminID: a.ID, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO admin_password (admin_id, login, hash, totp_secret, created_at) VALUES ('` + a.ID + `', 'ada', 'old', x'01', 1)`,
		`CREATE TRIGGER session_stays BEFORE DELETE ON session BEGIN SELECT RAISE(ABORT, 'the session stays'); END`,
	} {
		if _, err := s.W.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for what, change := range map[string]func() (EndedSessions, error){
		"password":      func() (EndedSessions, error) { return s.SetPasswordHash(ctx, a.ID, "new", nil, now) },
		"authenticator": func() (EndedSessions, error) { return s.SetTOTPSecret(ctx, a.ID, []byte{2}, 1, nil, now) },
		"passkey":       func() (EndedSessions, error) { return s.DeletePasskey(ctx, a.ID, pks[0].ID, nil, now) },
	} {
		if _, err := change(); err == nil || !strings.Contains(err.Error(), "the session stays") {
			t.Errorf("%s: %v, want the error of the sessions", what, err)
		}
	}
	c, err := s.PasswordByAdmin(ctx, a.ID)
	if err != nil || c.Hash != "old" || len(c.TOTPSecret) != 1 || c.TOTPSecret[0] != 1 {
		t.Errorf("the password login changed: %+v %v", c, err)
	}
	if pks, err := s.PasskeysByAdmin(ctx, a.ID); err != nil || len(pks) != 1 {
		t.Errorf("the passkey is gone: %+v %v", pks, err)
	}
}
