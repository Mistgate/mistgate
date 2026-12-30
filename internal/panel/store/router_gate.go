package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mistgate/mistgate/internal/routerlink"
)

// The rows behind router_gate and router_login (migration 00190). A sign-in that is over by its time, or whose router is not the
// bound, live one any more, counts as closed in every query here before anything writes it so.

const (
	// RouterLoginPreparingTTL is how long the node has to confirm a sign-in, RouterLoginAskingTTL how long the router has to take
	// it, and RouterLoginTTL the longest a sign-in lasts at all.
	RouterLoginPreparingTTL = 2 * time.Minute
	RouterLoginAskingTTL    = 15 * time.Minute
	RouterLoginTTL          = 6 * time.Hour
	// routerLoginKept is how long a closed sign-in is kept.
	routerLoginKept = 24 * time.Hour
	// RouterGateStatusTTL: an older report of the gate says nothing.
	RouterGateStatusTTL = 5 * time.Minute
	// MaxRouterGateMembers is how many routers' names a gate takes.
	MaxRouterGateMembers = 64
)

// The states of a sign-in the panel sets itself; the others are the router's (routerlink).
const (
	RouterLoginPreparing = "preparing"
	RouterLoginAsking    = "asking"
)

// Why the panel closes a sign-in.
const (
	LoginGateUnreachable = "gate_unreachable"
	LoginNoAnswer        = "no_answer"
	LoginMaxTime         = "max_time"
	LoginInterrupted     = "interrupted"
	LoginEndedPanel      = "ended_panel"
	LoginDeviceRemoved   = "device_removed"
	LoginSwitchOff       = "switch_off"
	LoginLevelChanged    = "level_changed"
)

// ErrRouterLoginOpen: the router has a sign-in that is not over.
var ErrRouterLoginOpen = errors.New("store: a sign-in of this router is open")

// RouterGate is the gate as the owner set it and as its node reported last.
type RouterGate struct {
	NodeID, Domain    string
	CAARequired       bool
	SetAt             time.Time
	Error, Pin        string
	Routers, Browsers uint32
	StatusAt          time.Time // zero = the node said nothing of this gate yet
}

// RouterLogin is one remote sign-in. It holds no secret.
type RouterLogin struct {
	ID, DeviceID       string
	PublicKey          []byte
	CommandID          string
	Addrs              []string
	Actor, State, Code string
	CAAPresent         bool
	CreatedAt, AskedAt time.Time
	ReadyAt, ClosedAt  time.Time
}

// routerLoginDue is true of a sign-in l whose time is over; param is the placeholder of the time, in Unix seconds. The time is a
// parameter: written into the text it would make every poll a new statement for the caches of prepared ones.
func routerLoginDue(param string) string {
	return fmt.Sprintf(`(%s >= CASE l.state WHEN 'preparing' THEN l.created_at + %d WHEN 'asking' THEN min(l.asked_at + %d, l.created_at + %d)
		ELSE l.created_at + %[4]d END)`, param, seconds(RouterLoginPreparingTTL), seconds(RouterLoginAskingTTL), seconds(RouterLoginTTL))
}

// routerLoginBound is true of a sign-in l whose router is still bound to a live device with the key it was opened for.
const routerLoginBound = `EXISTS (SELECT 1 FROM router r JOIN device d ON d.id = r.device_id AND d.key_hash = r.device_key_hash
	WHERE r.device_id = l.device_id AND r.public_key = l.public_key AND d.revoked_at IS NULL AND d.blocked_at IS NULL)`

// endRouterLogins closes the open sign-ins l that match where with code, an SQL expression. A login.open the router was not given yet
// is cancelled and the router hears nothing; one it was given is followed by login.close (while the router is still the bound one).
func endRouterLogins(where string, args []any, code string, now time.Time) []Stmt {
	with := func(first ...any) []any { return append(first, args...) }
	open := `id IN (SELECT l.command_id FROM router_login l WHERE l.closed_at = 0 AND (` + where + `))`
	return []Stmt{
		{Query: `INSERT INTO router_command (id, device_id, act, args_json, actor, created_at)
			SELECT 'rcm_c_' || l.id, l.device_id, 'login.close', json_object('id', l.id), l.actor, ? FROM router_login l
			WHERE l.closed_at = 0 AND (` + where + `) AND ` + routerLoginBound + `
			AND EXISTS (SELECT 1 FROM router_command c WHERE c.id = l.command_id AND c.seq > 0)`, Args: with(unix(now))},
		{Query: `UPDATE router_command SET state = 'cancelled', closed_at = ? WHERE closed_at = 0 AND state = 'queued' AND ` + open, Args: with(unix(now))},
		{Query: `UPDATE router_command SET state = 'unknown', closed_at = ? WHERE closed_at = 0 AND state = 'given' AND taken_at = 0 AND ` + open, Args: with(unix(now))},
		{Query: `UPDATE router_login AS l SET state = 'closed', code = ` + code + `, closed_at = ? WHERE l.closed_at = 0 AND (` + where + `)`, Args: with(unix(now))},
	}
}

// expireRouterLogins is endRouterLogins of the sign-ins that match where and are over, each with the reason that holds.
func expireRouterLogins(where string, args []any, now time.Time) []Stmt {
	return endRouterLogins(where+` AND (`+routerLoginDue("?")+` OR NOT `+routerLoginBound+`)`, append(slices.Clone(args), unix(now)),
		`CASE WHEN NOT `+routerLoginBound+` THEN '`+LoginDeviceRemoved+`' WHEN l.state = 'preparing' THEN '`+LoginGateUnreachable+
			`' WHEN l.state = 'asking' THEN '`+LoginNoAnswer+`' ELSE '`+LoginMaxTime+`' END`, now)
}

// RouterGate returns the gate, ErrNotFound when none is set.
func (s *Store) RouterGate(ctx context.Context) (RouterGate, error) {
	var g RouterGate
	var set, at, routers, browsers int64
	err := s.R.QueryRowContext(ctx, `SELECT node_id, domain, caa_required, set_at, status_error, pin_sha256, routers, browsers, status_at
		FROM router_gate`).Scan(&g.NodeID, &g.Domain, &g.CAARequired, &set, &g.Error, &g.Pin, &routers, &browsers, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return RouterGate{}, ErrNotFound
	}
	g.SetAt, g.StatusAt = fromUnix(set), unixTime(at)
	g.Routers, g.Browsers = uint32(routers), uint32(browsers)
	return g, err
}

// SetRouterGate stores the gate. Another node or domain ends the open sign-ins and forgets the status. Asking for the CAA record again
// ends them too: the node may hold certificates for the names it saw without one, and a new set_at, always a later one, gives the
// routers new names.
// ErrNotFound: no such node, or a retired one.
func (s *Store) SetRouterGate(ctx context.Context, nodeID, domain string, caaRequired bool, now time.Time) error {
	const same = `router_gate.node_id = excluded.node_id AND router_gate.domain = excluded.domain`
	stmts := []Stmt{guard(`EXISTS (SELECT 1 FROM node WHERE id = ? AND state <> 'retired')`, nodeID)}
	stmts = append(stmts, endRouterLogins(`EXISTS (SELECT 1 FROM router_gate g WHERE g.node_id <> ? OR g.domain <> ? OR g.caa_required < ?)`,
		[]any{nodeID, domain, boolInt(caaRequired)}, `'`+LoginEndedPanel+`'`, now)...)
	stmts = append(stmts, Stmt{Query: `INSERT INTO router_gate (one, node_id, domain, caa_required, set_at) VALUES (1, ?, ?, ?, ?)
		ON CONFLICT (one) DO UPDATE SET node_id = excluded.node_id, domain = excluded.domain, caa_required = excluded.caa_required,
		set_at = CASE WHEN ` + same + ` AND router_gate.caa_required >= excluded.caa_required THEN router_gate.set_at ELSE max(excluded.set_at, router_gate.set_at + 1) END,
		status_error = CASE WHEN ` + same + ` THEN router_gate.status_error ELSE '' END,
		pin_sha256 = CASE WHEN ` + same + ` THEN router_gate.pin_sha256 ELSE '' END,
		status_at = CASE WHEN ` + same + ` THEN router_gate.status_at ELSE 0 END`,
		Args: []any{nodeID, domain, boolInt(caaRequired), unix(now)}})
	_, err := s.batch(ctx, stmts...)
	if errors.Is(err, errGuard) {
		return ErrNotFound
	}
	return err
}

// RemoveRouterGate switches the gate off and ends the open sign-ins; false when there was none.
func (s *Store) RemoveRouterGate(ctx context.Context, now time.Time) (bool, error) {
	stmts := append(endRouterLogins(`1 = 1`, nil, `'`+LoginEndedPanel+`'`, now), Stmt{Query: `DELETE FROM router_gate`})
	res, err := s.batch(ctx, stmts...)
	if err != nil {
		return false, err
	}
	return res[len(res)-1].RowsAffected > 0, nil
}

// SetRouterGateStatus keeps what the gate's node reports; nothing for another node or another gate name.
func (s *Store) SetRouterGateStatus(ctx context.Context, nodeID, name, code, pin string, routers, browsers uint32, now time.Time) error {
	_, err := s.W.ExecContext(ctx, `UPDATE router_gate SET status_error = ?, pin_sha256 = ?, routers = ?, browsers = ?, status_at = ?
		WHERE node_id = ? AND ? = 'gate.' || domain`, code, pin, int64(routers), int64(browsers), unix(now), nodeID, name)
	return err
}

// RouterGateMember is a router the gate's role names: one with an open sign-in.
type RouterGateMember struct {
	DeviceID  string
	PublicKey []byte
	LoginID   string
	State     string
	CreatedAt time.Time
}

// RouterGateMembers returns the live routers of the role, at most MaxRouterGateMembers. A router without an open sign-in is not one:
// the node could get a certificate for a name it knows before the CAA record is there, and a sign-in opens only with the record.
func (s *Store) RouterGateMembers(ctx context.Context, now time.Time) ([]RouterGateMember, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT r.device_id, r.public_key, l.id, l.state, l.created_at
		FROM router r JOIN device d ON d.id = r.device_id AND d.key_hash = r.device_key_hash AND d.revoked_at IS NULL AND d.blocked_at IS NULL
		JOIN router_login l ON l.device_id = r.device_id AND l.closed_at = 0 AND l.public_key = r.public_key AND NOT `+routerLoginDue("?")+`
		ORDER BY r.device_id LIMIT ?`, unix(now), MaxRouterGateMembers)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RouterGateMember
	for rows.Next() {
		var m RouterGateMember
		var created int64
		if err := rows.Scan(&m.DeviceID, &m.PublicKey, &m.LoginID, &m.State, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = fromUnix(created)
		out = append(out, m)
	}
	return out, rows.Err()
}

// RouterAccount is a router's account with the certificate authority, and whose router it is. Model is "" when the app told none.
type RouterAccount struct{ DeviceID, Account, Model, UserName string }

// RouterGateAccounts returns the ACME accounts of the linked routers that told one, by the person's name. A parked device is
// among them. One that was removed or blocked is not: blocking revokes the device, and an unblocked one comes back as another.
func (s *Store) RouterGateAccounts(ctx context.Context) ([]RouterAccount, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT r.device_id, r.acme_account, d.model, u.name FROM router r JOIN device d ON d.id = r.device_id
		AND d.key_hash = r.device_key_hash AND d.revoked_at IS NULL JOIN user u ON u.id = d.user_id WHERE r.acme_account <> ''
		ORDER BY u.name COLLATE NOCASE, r.device_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RouterAccount
	for rows.Next() {
		var a RouterAccount
		if err := rows.Scan(&a.DeviceID, &a.Account, &a.Model, &a.UserName); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// OpenRouterLogin writes a sign-in in preparing, only while the router may have one and has none that is not over.
// g is the gate it was made for. ErrRouterLoginOpen: the router has one. ErrNotFound: the router or the gate changed meanwhile.
func (s *Store) OpenRouterLogin(ctx context.Context, l RouterLogin, g RouterGate, now time.Time) error {
	addrs, err := json.Marshal(l.Addrs)
	if err != nil {
		return err
	}
	const may = `EXISTS (SELECT 1 FROM router r JOIN device d ON d.id = r.device_id AND d.key_hash = r.device_key_hash
		WHERE r.device_id = ?1 AND r.public_key = ?2 AND r.trusted = 1 AND r.remote_login = 1 AND r.level IN ('full', 'consent')
		AND d.revoked_at IS NULL AND d.blocked_at IS NULL) AND EXISTS (SELECT 1 FROM router_gate WHERE node_id = ?3 AND domain = ?4 AND set_at = ?5)
		AND NOT EXISTS (SELECT 1 FROM router_login WHERE device_id = ?1 AND closed_at = 0)`
	stmts := expireRouterLogins(`l.device_id = ?`, []any{l.DeviceID}, now)
	stmts = append(stmts, guard(may, l.DeviceID, l.PublicKey, g.NodeID, g.Domain, unix(g.SetAt)),
		Stmt{Query: `INSERT INTO router_login (id, device_id, public_key, command_id, addrs_json, actor, caa_present, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, Args: []any{l.ID, l.DeviceID, l.PublicKey, l.CommandID, string(addrs), l.Actor, boolInt(l.CAAPresent), unix(now)}})
	_, err = s.batch(ctx, stmts...)
	if !errors.Is(err, errGuard) {
		return err
	}
	var open bool
	if err := s.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM router_login l WHERE l.device_id = ? AND l.closed_at = 0
		AND NOT `+routerLoginDue("?")+` AND `+routerLoginBound+`)`, l.DeviceID, unix(now)).Scan(&open); err != nil {
		return err
	}
	if open {
		return ErrRouterLoginOpen
	}
	return ErrNotFound
}

// ConfirmRouterLogins: the node runs the settings that held these sign-ins. Each one still in preparing goes to asking and gets its
// login.open command, in one batch.
func (s *Store) ConfirmRouterLogins(ctx context.Context, nodeID string, ids []string, now time.Time) error {
	list, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	waiting := `l.id IN (SELECT value FROM json_each(?)) AND l.closed_at = 0 AND l.state = 'preparing'`
	_, err = s.batch(ctx,
		Stmt{Query: `INSERT INTO router_command (id, device_id, act, args_json, actor, created_at)
			SELECT l.command_id, l.device_id, 'login.open', json_object('id', l.id), l.actor, ? FROM router_login l WHERE ` + waiting + `
			AND NOT ` + routerLoginDue("?") + ` AND ` + routerLoginBound + ` AND EXISTS (SELECT 1 FROM router_gate g WHERE g.node_id = ?)`,
			Args: []any{unix(now), string(list), unix(now), nodeID}},
		Stmt{Query: `UPDATE router_login AS l SET state = 'asking', asked_at = ? WHERE ` + waiting + `
			AND EXISTS (SELECT 1 FROM router_command c WHERE c.id = l.command_id)`, Args: []any{unix(now), string(list)}})
	return err
}

// CloseRouterLogin ends the open sign-in of a router ("" = whichever it is) and returns its id; "" when there was none.
func (s *Store) CloseRouterLogin(ctx context.Context, deviceID, loginID string, now time.Time) (string, error) {
	const which = `l.device_id = ? AND ? IN ('', l.id)`
	args := []any{deviceID, loginID}
	stmts := append([]Stmt{{Query: `SELECT l.id AS id FROM router_login l WHERE l.closed_at = 0 AND ` + which, Args: args, Returning: true}},
		endRouterLogins(which, args, `'`+LoginEndedPanel+`'`, now)...)
	res, err := s.batch(ctx, stmts...)
	if err != nil || len(res[0].Rows) == 0 {
		return "", err
	}
	var id string
	err = batchRow(res[0].Rows[0]).Scan(&id)
	return id, err
}

// EndedRouterLogin is a remote sign-in that EndSession closed.
type EndedRouterLogin struct{ ID, DeviceID string }

// EndSession is the logout of an admin: the session goes, and with it every open remote sign-in to a router that this admin opened,
// from whichever of their sessions (a sign-in does not keep the session it was opened from). It returns those sign-ins.
func (s *Store) EndSession(ctx context.Context, tokenHash []byte, adminID string, now time.Time) ([]EndedRouterLogin, error) {
	const which = `l.actor = ?`
	args := []any{adminID}
	stmts := append([]Stmt{{Query: `SELECT l.id AS id, l.device_id AS device_id FROM router_login l WHERE l.closed_at = 0 AND ` + which, Args: args, Returning: true}},
		endRouterLogins(which, args, `'`+LoginEndedPanel+`'`, now)...)
	res, err := s.batch(ctx, append(stmts, Stmt{Query: `DELETE FROM session WHERE token_hash = ?`, Args: []any{tokenHash}})...)
	if err != nil {
		return nil, err
	}
	var out []EndedRouterLogin
	for _, row := range res[0].Rows {
		var l EndedRouterLogin
		if err := batchRow(row).Scan(&l.ID, &l.DeviceID); err != nil {
			return out, err
		}
		out = append(out, l)
	}
	return out, nil
}

// SweepRouterLogins closes the sign-in of a router that is over and says whether there was one.
func (s *Store) SweepRouterLogins(ctx context.Context, deviceID string, now time.Time) (bool, error) {
	res, err := s.batch(ctx, expireRouterLogins(`l.device_id = ?`, []any{deviceID}, now)...)
	if err != nil {
		return false, err
	}
	return res[len(res)-1].RowsAffected > 0, nil
}

// LatestRouterLogin returns the open sign-in of a router, or else the last one of the past day; ErrNotFound when there is none.
func (s *Store) LatestRouterLogin(ctx context.Context, deviceID string, now time.Time) (RouterLogin, error) {
	return s.routerLogin(ctx, `device_id = ? AND (closed_at = 0 OR closed_at > ?) ORDER BY closed_at = 0 DESC, created_at DESC, id DESC LIMIT 1`,
		deviceID, unix(now.Add(-routerLoginKept)))
}

// RouterLoginByID returns one sign-in that is not over, ErrNotFound otherwise: what login.open is made of.
func (s *Store) RouterLoginByID(ctx context.Context, id string, now time.Time) (RouterLogin, error) {
	return s.routerLogin(ctx, `id = (SELECT l.id FROM router_login l WHERE l.id = ? AND l.closed_at = 0 AND NOT `+routerLoginDue("?")+
		` AND `+routerLoginBound+`)`, id, unix(now))
}

func (s *Store) routerLogin(ctx context.Context, where string, args ...any) (RouterLogin, error) {
	var l RouterLogin
	var addrs string
	var created, asked, ready, closed int64
	err := s.R.QueryRowContext(ctx, `SELECT id, device_id, public_key, command_id, addrs_json, actor, state, code, caa_present,
		created_at, asked_at, ready_at, closed_at FROM router_login WHERE `+where, args...).Scan(&l.ID, &l.DeviceID, &l.PublicKey, &l.CommandID,
		&addrs, &l.Actor, &l.State, &l.Code, &l.CAAPresent, &created, &asked, &ready, &closed)
	if errors.Is(err, sql.ErrNoRows) {
		return RouterLogin{}, ErrNotFound
	}
	if err != nil {
		return RouterLogin{}, err
	}
	l.CreatedAt, l.AskedAt, l.ReadyAt, l.ClosedAt = fromUnix(created), unixTime(asked), unixTime(ready), unixTime(closed)
	return l, json.Unmarshal([]byte(addrs), &l.Addrs)
}

// routerLoginReport is what a poll says of the sign-ins: it runs inside TakeRouterPoll, after the results are stored.
func routerLoginReport(p RouterReport, now time.Time) []Stmt {
	at := unix(now)
	stmts := expireRouterLogins(`l.device_id = ?`, []any{p.DeviceID}, now)
	for _, r := range p.Results {
		if r.Act == routerlink.ActLoginOpen && r.State == routerlink.ResultFailed {
			code := r.Code
			if code == "" {
				code = routerlink.ResultFailed
			}
			stmts = append(stmts, Stmt{Query: `UPDATE router_login SET state = 'closed', code = ?, closed_at = ? WHERE device_id = ? AND closed_at = 0
				AND command_id IN (SELECT id FROM router_command WHERE device_id = ? AND seq = ? AND act = 'login.open')`,
				Args: []any{code, at, p.DeviceID, p.DeviceID, r.Seq}})
		}
	}
	// A sign-in in preparing was never told to the router: nothing it says can be about that one.
	const mine = ` WHERE id = ? AND device_id = ? AND closed_at = 0 AND state <> 'preparing'`
	off := ""
	if !p.RemoteLogin {
		off = LoginSwitchOff
	} else if p.Level != "full" && p.Level != "consent" {
		off = LoginLevelChanged
	}
	if l := p.Login; l == nil && off == "" {
		// The router has the command and says nothing of a sign-in: it started again. With a full list of results the command's own
		// may not have fit, and it says why: wait for it.
		stmts = append(stmts, Stmt{Query: `UPDATE router_login SET state = 'closed', code = ?, closed_at = ? WHERE device_id = ? AND closed_at = 0
			AND state <> 'preparing' AND EXISTS (SELECT 1 FROM router_command c WHERE c.id = router_login.command_id AND c.seq BETWEEN 1 AND ?
			AND (? = 0 OR c.state <> 'given'))`, Args: []any{LoginInterrupted, at, p.DeviceID, p.Last, boolInt(len(p.Results) >= routerlink.MaxResults)}})
	} else if l != nil && l.State == routerlink.LoginClosed {
		code := l.Code
		if code == "" {
			code = routerlink.ResultFailed
		}
		stmts = append(stmts, Stmt{Query: `UPDATE router_login SET state = 'closed', code = ?, closed_at = ?` + mine, Args: []any{code, at, l.ID, p.DeviceID}})
	} else if l != nil && routerlink.LiveLoginState(l.State) {
		stmts = append(stmts, Stmt{Query: `UPDATE router_login SET state = ?1, ready_at = CASE WHEN ?1 = 'ready' AND ready_at = 0 THEN ?2 ELSE ready_at END
			WHERE id = ?3 AND device_id = ?4 AND closed_at = 0 AND state <> 'preparing'`, Args: []any{l.State, at, l.ID, p.DeviceID}})
	}
	// Remote sign-in is not allowed at home now. A sign-in left open, or its command still waiting, would open the router when it is
	// allowed again. A reason the router gave above stays.
	if off != "" {
		stmts = append(stmts, endRouterLogins(`l.device_id = ?`, []any{p.DeviceID}, `'`+off+`'`, now)...)
	}
	return stmts
}
