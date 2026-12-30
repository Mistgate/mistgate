package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// PasswordCred is an admin's password + authenticator-code credential.
type PasswordCred struct {
	AdminID    string
	Login      string // lower case
	Hash       string // argon2id PHC string
	TOTPSecret []byte // sealed by the caller (vault); the store never sees the plain secret
	TOTPStep   int64  // last accepted 30 s step
}

// PasswordByLogin returns the credential for a (lower-case) login name, or ErrNotFound.
func (s *Store) PasswordByLogin(ctx context.Context, login string) (PasswordCred, error) {
	var c PasswordCred
	err := s.R.QueryRowContext(ctx,
		`SELECT admin_id, login, hash, totp_secret, totp_step FROM admin_password WHERE login = ?`, login).
		Scan(&c.AdminID, &c.Login, &c.Hash, &c.TOTPSecret, &c.TOTPStep)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// PasswordByAdmin returns the password credential of an admin, or ErrNotFound.
func (s *Store) PasswordByAdmin(ctx context.Context, adminID string) (PasswordCred, error) {
	var c PasswordCred
	err := s.R.QueryRowContext(ctx,
		`SELECT admin_id, login, hash, totp_secret, totp_step FROM admin_password WHERE admin_id = ?`, adminID).
		Scan(&c.AdminID, &c.Login, &c.Hash, &c.TOTPSecret, &c.TOTPStep)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// AdminHasPassword reports whether the admin can sign in with a password.
func (s *Store) AdminHasPassword(ctx context.Context, adminID string) (bool, error) {
	var ok bool
	err := s.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM admin_password WHERE admin_id = ?)`, adminID).Scan(&ok)
	return ok, err
}

// AnyPassword reports whether any admin can sign in with a password (the sign-in page
// offers the password form only then).
func (s *Store) AnyPassword(ctx context.Context) (bool, error) {
	var ok bool
	err := s.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM admin_password)`).Scan(&ok)
	return ok, err
}

// ErrLoginTaken: another admin signs in with this login.
var ErrLoginTaken = errors.New("store: login taken")

// SetPasswordHash replaces the password of an admin's password login and ends the admin's other sessions, all but keep, and sign-ins to
// routers in the same batch (endSessions); ErrNotFound if the admin has none.
func (s *Store) SetPasswordHash(ctx context.Context, adminID, hash string, keep []byte, now time.Time) (EndedSessions, error) {
	return s.changePassword(ctx, adminID, keep, now, Stmt{Query: `UPDATE admin_password SET hash = ? WHERE admin_id = ?`, Args: []any{hash, adminID}})
}

func (s *Store) changePassword(ctx context.Context, adminID string, keep []byte, now time.Time, change Stmt) (EndedSessions, error) {
	ended, err := s.endSessions(ctx, adminID, now, otherSessions(adminID, keep),
		guard(`EXISTS (SELECT 1 FROM admin_password WHERE admin_id = ?)`, adminID), change)
	if errors.Is(err, errGuard) {
		err = ErrNotFound
	}
	return ended, err
}

// UpgradePasswordHash replaces the hash of an admin's password login with newHash only while it is still oldHash
// (re-hashing an older profile at sign-in must not undo a password change made meanwhile). One statement: safe on D1.
func (s *Store) UpgradePasswordHash(ctx context.Context, adminID, oldHash, newHash string) (bool, error) {
	res, err := s.W.ExecContext(ctx, `UPDATE admin_password SET hash = ? WHERE admin_id = ? AND hash = ?`, newHash, adminID, oldHash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// SetTOTPSecret replaces the authenticator secret (sealed by the caller) of an admin's password login, and ends sessions and sign-ins as
// SetPasswordHash does. The last accepted step never goes back, so a code that was used once stays used. ErrNotFound if the admin has none.
func (s *Store) SetTOTPSecret(ctx context.Context, adminID string, sealed []byte, step int64, keep []byte, now time.Time) (EndedSessions, error) {
	return s.changePassword(ctx, adminID, keep, now, Stmt{Query: `UPDATE admin_password SET totp_secret = ?, totp_step = max(totp_step, ?) WHERE admin_id = ?`,
		Args: []any{sealed, step, adminID}})
}

// AddPassword gives an admin who has none a password login (c.Login lower case, c.Hash and the sealed c.TOTPSecret).
// ErrLoginTaken when another admin has the login, ErrAccessExists when this admin already has a password login,
// ErrNotFound for an unknown admin.
func (s *Store) AddPassword(ctx context.Context, c PasswordCred, now time.Time) error {
	results, err := s.batch(ctx,
		Stmt{Query: passwordConflicts, Args: []any{c.AdminID, c.AdminID, c.Login}, Returning: true},
		Stmt{Query: `INSERT INTO admin_password (admin_id, login, hash, totp_secret, totp_step, created_at)
		SELECT ?, ?, ?, ?, ?, ? WHERE ` + passwordFree,
			Args: []any{c.AdminID, c.Login, c.Hash, c.TOTPSecret, c.TOTPStep, unix(now), c.AdminID, c.AdminID, c.Login}},
	)
	if err != nil {
		return err
	}
	if results[1].RowsAffected == 1 {
		return nil
	}
	return passwordInsertErrorState(results[0].Rows[0])
}

// passwordFree holds when the admin exists, has no password login yet and nobody has the login. Args: admin, admin, login.
const passwordFree = `EXISTS (SELECT 1 FROM admin WHERE id = ?)
	AND NOT EXISTS (SELECT 1 FROM admin_password WHERE admin_id = ?)
	AND NOT EXISTS (SELECT 1 FROM admin_password WHERE login = ?)`

// passwordConflicts says which part of passwordFree fails, for passwordInsertErrorState. Args: admin, admin, login.
const passwordConflicts = `SELECT EXISTS (SELECT 1 FROM admin WHERE id = ?) AS admin_exists,
	EXISTS (SELECT 1 FROM admin_password WHERE admin_id = ?) AS has_password,
	EXISTS (SELECT 1 FROM admin_password WHERE login = ?) AS login_taken`

func passwordInsertErrorState(row []any) error {
	admin, _ := row[0].(int64)
	has, _ := row[1].(int64)
	taken, _ := row[2].(int64)
	switch {
	case admin == 0:
		return ErrNotFound
	case has != 0:
		return ErrAccessExists
	case taken != 0:
		return ErrLoginTaken
	}
	return ErrNotFound
}

// AdminLogin is an admin with its password login, for the operator's command line.
type AdminLogin struct {
	Admin
	Login    string // "" = no password login
	Passkeys int
}

// AdminLogins lists every admin, oldest first, with its password login and how many passkeys it has.
func (s *Store) AdminLogins(ctx context.Context) ([]AdminLogin, error) {
	rows, err := s.R.QueryContext(ctx, `
		SELECT a.id, a.display_name, a.role, a.created_at, COALESCE(p.login, ''), (SELECT count(*) FROM passkey k WHERE k.admin_id = a.id)
		FROM admin a LEFT JOIN admin_password p ON p.admin_id = a.id ORDER BY a.created_at, a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AdminLogin
	for rows.Next() {
		var a AdminLogin
		var created int64
		if err := rows.Scan(&a.ID, &a.DisplayName, &a.Role, &created, &a.Login, &a.Passkeys); err != nil {
			return nil, err
		}
		a.CreatedAt = fromUnix(created)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ResetPasswordLogin is the operator's way back in (mistgate auth reset-login), in one atomic batch: c becomes the
// admin's password login (a new password and authenticator secret for its existing login, or a new login when create
// is set), the lockouts named in clearLocks (and every one whose key starts with a clearLockPrefixes entry) are lifted, every session of the admin ends, with it every open remote sign-in to a router that they opened, and the audit row is written.
// The last accepted authenticator step of an existing login never goes back. It returns how many sessions ended.
func (s *Store) ResetPasswordLogin(ctx context.Context, c PasswordCred, create bool, clearLocks, clearLockPrefixes []string, now time.Time, audit AuditEntry) (int, error) {
	var condition string
	var conditionArgs []any
	var credential Stmt
	if create {
		condition = passwordFree
		conditionArgs = []any{c.AdminID, c.AdminID, c.Login}
		credential = Stmt{Query: `INSERT INTO admin_password (admin_id, login, hash, totp_secret, totp_step, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`, Args: []any{c.AdminID, c.Login, c.Hash, c.TOTPSecret, c.TOTPStep, unix(now)}}
	} else {
		condition = `EXISTS (SELECT 1 FROM admin_password WHERE admin_id = ? AND login = ?)`
		conditionArgs = []any{c.AdminID, c.Login}
		credential = Stmt{Query: `UPDATE admin_password SET hash = ?, totp_secret = ?, totp_step = max(totp_step, ?)
			WHERE admin_id = ? AND login = ?`,
			Args: []any{c.Hash, c.TOTPSecret, c.TOTPStep, c.AdminID, c.Login}}
	}
	statements := []Stmt{guard(condition, conditionArgs...), credential}
	for _, k := range clearLocks {
		statements = append(statements, Stmt{Query: `DELETE FROM login_failure WHERE login = ?`, Args: []any{k}})
	}
	for _, p := range clearLockPrefixes {
		statements = append(statements, Stmt{Query: `DELETE FROM login_failure WHERE substr(login, 1, length(?)) = ?`, Args: []any{p, p}})
	}
	sessionIndex := len(statements)
	statements = append(statements, Stmt{Query: `DELETE FROM session WHERE admin_id = ?`, Args: []any{c.AdminID}})
	statements = append(statements, endRouterLogins(`l.actor = ?`, []any{c.AdminID}, `'`+LoginEndedPanel+`'`, now)...)
	if audit.Params == "" {
		audit.Params = "{}"
	}
	if audit.Source == "" {
		audit.Source = AuditPanel
	}
	statements = append(statements, Stmt{Query: `INSERT INTO audit (ts, actor, action, params, result, source, ip) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		Args: []any{unix(now), audit.Actor, audit.Action, audit.Params, audit.Result, audit.Source, audit.IP}})
	results, err := s.batch(ctx, statements...)
	if err != nil {
		if errors.Is(err, errGuard) {
			if !create {
				return 0, ErrNotFound
			}
			var admin, hasPassword, loginTaken int64
			if err := s.R.QueryRowContext(ctx, passwordConflicts, c.AdminID, c.AdminID, c.Login).
				Scan(&admin, &hasPassword, &loginTaken); err != nil {
				return 0, err
			}
			return 0, passwordInsertErrorState([]any{admin, hasPassword, loginTaken})
		}
		return 0, err
	}
	return int(results[sessionIndex].RowsAffected), nil
}

// AdvanceTOTPStep records step as used. It returns false if step is not newer than the
// last accepted one, which is how a code is made single-use (also across racing requests).
func (s *Store) AdvanceTOTPStep(ctx context.Context, adminID string, step int64) (bool, error) {
	res, err := s.W.ExecContext(ctx,
		`UPDATE admin_password SET totp_step = ? WHERE admin_id = ? AND totp_step < ?`, step, adminID, step)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// LoginFailure is the effective lockout state of a login name.
type LoginFailure struct {
	Failures    int
	LockedUntil time.Time // zero when not locked
}

// Locked reports whether the login is locked at now.
func (f LoginFailure) Locked(now time.Time) bool { return f.LockedUntil.After(now) }

// effective drops state that has aged out: a finished lockout and failures older than window.
func effective(failures int, lockedUntil, lastAt int64, now time.Time, window time.Duration) LoginFailure {
	if lockedUntil != 0 && lockedUntil <= unix(now) {
		return LoginFailure{}
	}
	if lockedUntil == 0 && fromUnix(lastAt).Add(window).Before(now) {
		return LoginFailure{}
	}
	f := LoginFailure{Failures: failures}
	if lockedUntil != 0 {
		f.LockedUntil = fromUnix(lockedUntil)
	}
	return f
}

// LoginFailures returns the lockout state of login (zero value if it has none).
func (s *Store) LoginFailures(ctx context.Context, login string, now time.Time, window time.Duration) (LoginFailure, error) {
	var failures int
	var locked, last int64
	err := s.R.QueryRowContext(ctx, `SELECT failures, locked_until, last_at FROM login_failure WHERE login = ?`, login).
		Scan(&failures, &locked, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return LoginFailure{}, nil
	}
	if err != nil {
		return LoginFailure{}, err
	}
	return effective(failures, locked, last, now, window), nil
}

// RecordLoginFailure counts one failed sign-in for login. Reaching maxFailures failures within
// window locks the login for lock. At most once a minute it also drops stale rows, so the table cannot grow
// without bound from names an attacker makes up, and a flood of attempts does not read all of it each time.
func (s *Store) RecordLoginFailure(ctx context.Context, login string, now time.Time, maxFailures int, window, lock time.Duration) (LoginFailure, error) {
	nowUnix := unix(now)
	cutoff := now.Add(-window)
	staleBefore := cutoff.Unix()
	if cutoff.Nanosecond() > 0 {
		staleBefore++
	}
	expired := `(login_failure.locked_until <> 0 AND login_failure.locked_until <= ?)
		OR (login_failure.locked_until = 0 AND login_failure.last_at < ?)`
	count := `CASE WHEN ` + expired + ` THEN 1 ELSE login_failure.failures + 1 END`
	stmts := []Stmt{
		{Query: `INSERT INTO login_failure (login, failures, locked_until, last_at)
			VALUES (?, 1, CASE WHEN 1 >= ? THEN ? ELSE 0 END, ?)
			ON CONFLICT(login) DO UPDATE SET
				failures = ` + count + `,
				locked_until = CASE WHEN (` + count + `) >= ? THEN ? ELSE 0 END,
				last_at = excluded.last_at
			RETURNING failures, locked_until, last_at`,
			Args: []any{login, int64(maxFailures), unix(now.Add(lock)), nowUnix,
				nowUnix, staleBefore, nowUnix, staleBefore, int64(maxFailures), unix(now.Add(lock))}, Returning: true},
	}
	// a clock that went back sweeps too
	if swept := s.loginFailureSwept.Load(); (nowUnix < swept || nowUnix-swept >= 60) && s.loginFailureSwept.CompareAndSwap(swept, nowUnix) {
		stmts = append(stmts, Stmt{Query: `DELETE FROM login_failure WHERE last_at < ? AND locked_until < ?`,
			Args: []any{unix(now.Add(-window)), nowUnix}})
	}
	results, err := s.batch(ctx, stmts...)
	if err != nil {
		return LoginFailure{}, err
	}
	if len(results[0].Rows) != 1 {
		return LoginFailure{}, errors.New("store: login failure update returned no row")
	}
	failures, _ := results[0].Rows[0][0].(int64)
	lockedUntil, _ := results[0].Rows[0][1].(int64)
	f := LoginFailure{Failures: int(failures)}
	if lockedUntil != 0 {
		f.LockedUntil = fromUnix(lockedUntil)
	}
	if f.Failures >= maxFailures {
		f.LockedUntil = now.Add(lock)
	}
	return f, nil
}

// ClearLoginFailures forgets the failures of login after a successful sign-in.
func (s *Store) ClearLoginFailures(ctx context.Context, login string) error {
	_, err := s.W.ExecContext(ctx, `DELETE FROM login_failure WHERE login = ?`, login)
	return err
}

// LockLoginFailure locks a live failure count once it has reached the maximum failed proofs.
func (s *Store) LockLoginFailure(ctx context.Context, login string, maxFailures int, now time.Time, window, lock time.Duration) (LoginFailure, error) {
	nowUnix := unix(now)
	_, err := s.W.ExecContext(ctx, `UPDATE login_failure
		SET locked_until = CASE WHEN locked_until > ? THEN locked_until ELSE ? END
		WHERE login = ? AND failures >= ?`, nowUnix, unix(now.Add(lock)), login, maxFailures)
	if err != nil {
		return LoginFailure{}, err
	}
	return s.LoginFailures(ctx, login, now, window)
}

// ReleaseLoginFailure removes one reserved attempt without clearing earlier failures and clears a lock when the remaining
// failure count drops below the limit.
func (s *Store) ReleaseLoginFailure(ctx context.Context, login string, maxFailures int) error {
	_, err := s.batch(ctx,
		Stmt{Query: `DELETE FROM login_failure WHERE login = ? AND failures = 1`, Args: []any{login}},
		Stmt{Query: `UPDATE login_failure
			SET failures = failures - 1,
				locked_until = CASE WHEN failures - 1 >= ? THEN locked_until ELSE 0 END
			WHERE login = ? AND failures > 1`, Args: []any{maxFailures, login}},
	)
	return err
}
