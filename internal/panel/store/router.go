package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/mistgate/mistgate/internal/routerlink"
)

// The rows behind router and router_command (migration 00189).

const (
	// RouterCommandTTL is how long a command may wait for the router, and an answer to it for the panel.
	RouterCommandTTL = 24 * time.Hour
	// routerCommandsKept is how many commands of one router are kept, whatever their age.
	routerCommandsKept = 200
)

// The states of a command. Given to the router, it is waiting or started once the router says so.
const (
	RouterQueued    = "queued"
	RouterGiven     = "given"
	RouterCancelled = "cancelled"
	RouterExpired   = "expired" // never given
	RouterUnknown   = "unknown" // given, and what became of it is not known
)

const (
	routerOut  = `closed_at = 0 AND state IN ('given', 'waiting', 'started')` // with the router
	routerOpen = `closed_at = 0 AND state IN ('queued', 'given', 'waiting', 'started')`
)

var (
	// ErrRouterBound: another router key is bound to the device already.
	ErrRouterBound = errors.New("store: another router key is bound to this device")
	// ErrRouterCommandOpen: the same command is waiting or running already.
	ErrRouterCommandOpen = errors.New("store: the same command is not finished yet")
	// ErrRouterStale: a poll without the number of the last answer.
	ErrRouterStale = errors.New("store: the poll does not follow the last answer")
)

// Router is a device's router as it said last.
type Router struct {
	DeviceID                 string
	DeviceKeyHash, PublicKey []byte
	BoundAt, SeenAt          time.Time
	LastSeq                  int64
	Trusted                  bool // it holds this panel's key
	Live                     bool // the device is there and still has the key the binding was made with
	Level                    string
	RemoteLogin              bool
	ACMEAccount              string
	State                    string // routerlink.State as JSON, "" = none yet
	StateAt, WatchUntil      time.Time
	Turn                     string // what its next poll has to bring, "" = it never brought one
}

// RouterCommand is one command of the owner.
type RouterCommand struct {
	ID, DeviceID     string
	Seq              int64
	Act, Args, Actor string
	State, Code      string
	CreatedAt        time.Time
	TakenAt          time.Time // when the panel heard that the router has it
	ClosedAt         time.Time
}

// Router returns the router of a device, ErrNotFound when none is bound. The caller compares DeviceKeyHash.
func (s *Store) Router(ctx context.Context, deviceID string) (Router, error) {
	r := Router{DeviceID: deviceID}
	var bound, seen, stateAt, watch int64
	err := s.R.QueryRowContext(ctx, `SELECT device_key_hash, public_key, bound_at, seen_at, last_seq, trusted, level, remote_login,
		acme_account, state_json, state_at, watch_until, turn, EXISTS (SELECT 1 FROM device d WHERE d.id = router.device_id
		AND d.key_hash = router.device_key_hash AND d.revoked_at IS NULL AND d.blocked_at IS NULL) FROM router WHERE device_id = ?`, deviceID).
		Scan(&r.DeviceKeyHash, &r.PublicKey, &bound, &seen, &r.LastSeq, &r.Trusted, &r.Level, &r.RemoteLogin, &r.ACMEAccount, &r.State, &stateAt, &watch, &r.Turn, &r.Live)
	if errors.Is(err, sql.ErrNoRows) {
		return Router{}, ErrNotFound
	}
	r.BoundAt, r.SeenAt, r.StateAt, r.WatchUntil = fromUnix(bound), unixTime(seen), unixTime(stateAt), unixTime(watch)
	return r, err
}

// BindRouter binds a router's key to the live device that holds deviceKeyHash. The same key again changes nothing; another one is
// ErrRouterBound until the device has a new key of its own. With another router the commands of the one before are over, and a new
// binding ends the open sign-in.
// ErrNotFound: the device was removed or got a new key meanwhile.
func (s *Store) BindRouter(ctx context.Context, deviceID string, deviceKeyHash, publicKey []byte, now time.Time) error {
	const other = `device_id = ? AND EXISTS (SELECT 1 FROM router r WHERE r.device_id = router_command.device_id AND r.public_key <> ?)`
	stmts := []Stmt{
		guard(`EXISTS (SELECT 1 FROM device WHERE id = ?1 AND key_hash = ?2 AND kind = 'link' AND revoked_at IS NULL AND blocked_at IS NULL)
			AND NOT EXISTS (SELECT 1 FROM router WHERE device_id = ?1 AND device_key_hash = ?2 AND public_key <> ?3)`, deviceID, deviceKeyHash, publicKey),
		Stmt{Query: `UPDATE router_command SET state = CASE state WHEN 'queued' THEN 'cancelled' ELSE 'unknown' END, closed_at = ?
			WHERE ` + other + ` AND ` + routerOpen, Args: []any{unix(now), deviceID, publicKey}},
	}
	stmts = append(stmts, endRouterLogins(`l.device_id = ? AND EXISTS (SELECT 1 FROM router r WHERE r.device_id = l.device_id AND (r.device_key_hash <> ? OR r.public_key <> ?))`,
		[]any{deviceID, deviceKeyHash, publicKey}, `'`+LoginDeviceRemoved+`'`, now)...)
	_, err := s.batch(ctx, append(stmts,
		Stmt{Query: `INSERT INTO router (device_id, device_key_hash, public_key, bound_at) VALUES (?1, ?2, ?3, ?4)
			ON CONFLICT (device_id) DO UPDATE SET device_key_hash = excluded.device_key_hash, public_key = excluded.public_key, bound_at = excluded.bound_at,
			seen_at = 0, trusted = 1, level = 'unset', remote_login = 0, acme_account = '', state_json = '', state_at = 0, turn = ''
			WHERE device_key_hash <> excluded.device_key_hash OR public_key <> excluded.public_key`,
			Args: []any{deviceID, deviceKeyHash, publicKey, unix(now)}})...)
	if !errors.Is(err, errGuard) {
		return err
	}
	if r, err := s.Router(ctx, deviceID); err == nil && bytes.Equal(r.DeviceKeyHash, deviceKeyHash) && !bytes.Equal(r.PublicKey, publicKey) {
		return ErrRouterBound
	}
	return ErrNotFound
}

// RouterReport is a poll whose signature was checked.
type RouterReport struct {
	DeviceID    string
	PublicKey   []byte
	Last        int64
	Trusted     bool
	Level       string
	RemoteLogin bool
	ACMEAccount string
	State       string // "" = not sent this time
	Results     []routerlink.Result
	Login       *routerlink.PollLogin // nil = the router has no sign-in
	Turn        *string               // what the poll brought, nil = the router does not know the field
	NextTurn    string                // what the next one has to bring
}

// RouterTurn is what the panel has for the router now.
type RouterTurn struct {
	Command    *RouterCommand // nil = none
	Moving     bool           // a command is on its way, or ended a moment ago
	NoState    bool
	WatchUntil time.Time
	Login      string // the state of the open sign-in, "" = none
	GateMoved  bool   // the gate's role changed with this poll or since the last one: a sign-in ended
}

// TakeRouterPoll stores what a poll said and takes the command to answer with. A command that was given and not confirmed (its number
// is above the router's last) is given again, the same one; only without such a command does the oldest waiting one get its number,
// above everything the panel gave and the router has seen, so that a panel restored from a backup never uses a number twice.
// login.close goes before the others that wait; login.open goes only while its sign-in waits for it and the gate is ready.
// ErrRouterStale: the poll did not bring the number of the last answer, or this key is not bound any more; nothing was changed, and
// RenewRouterTurn tells which it is.
func (s *Store) TakeRouterPoll(ctx context.Context, p RouterReport, now time.Time) (RouterTurn, error) {
	at, dead := unix(now), unix(now.Add(-RouterCommandTTL))
	told := make([]int64, 0, len(p.Results))
	// A router that never brought a number is taken as it is; one that did has to bring the one it was given.
	turn, next, known := "", "", p.Turn == nil
	if p.Turn != nil {
		turn, next, known = *p.Turn, p.NextTurn, *p.Turn != ""
	}
	stmts := []Stmt{
		guard(`EXISTS (SELECT 1 FROM router WHERE device_id = ? AND public_key = ? AND turn = ? AND ?)`, p.DeviceID, p.PublicKey, turn, boolInt(known)),
		{Query: `SELECT coalesce((SELECT id FROM router_login WHERE device_id = ?1 AND closed_at = 0), '') AS login
			FROM router WHERE device_id = ?1`, Args: []any{p.DeviceID}, Returning: true},
		{Query: `UPDATE router SET seen_at = ?1, last_seq = MAX(last_seq, ?2), trusted = ?3, level = ?4, remote_login = ?5, acme_account = ?6,
			state_json = CASE ?7 WHEN '' THEN state_json ELSE ?7 END, state_at = CASE ?7 WHEN '' THEN state_at ELSE ?1 END, turn = ?9 WHERE device_id = ?8`,
			Args: []any{at, p.Last, boolInt(p.Trusted), p.Level, boolInt(p.RemoteLogin), p.ACMEAccount, p.State, p.DeviceID, next}},
		{Query: `UPDATE router_command SET taken_at = ? WHERE device_id = ? AND closed_at = 0 AND taken_at = 0 AND seq BETWEEN 1 AND ?`, Args: []any{at, p.DeviceID, p.Last}},
	}
	for _, r := range p.Results {
		told = append(told, r.Seq)
		from, closed := routerOut, int64(0)
		if r.Final() { // a result that comes late still tells what became of the command
			from, closed = `state IN ('given', 'waiting', 'started', 'unknown')`, at
		}
		stmts = append(stmts, Stmt{Query: `UPDATE router_command SET state = ?, code = ?, closed_at = ?, taken_at = CASE taken_at WHEN 0 THEN ? ELSE taken_at END
			WHERE device_id = ? AND seq = ? AND seq > 0 AND act = ? AND ` + from,
			Args: []any{r.State, r.Code, closed, at, p.DeviceID, r.Seq, r.Act}})
	}
	toldJSON, err := json.Marshal(told)
	if err != nil {
		return RouterTurn{}, err
	}
	stmts = append(stmts, routerLoginReport(p, now)...)
	// With a full list the result of a command may not have fit: it may still come.
	forgot := p.Last
	if len(p.Results) >= routerlink.MaxResults {
		forgot = 0
	}
	stmts = append(stmts,
		// The router took it and has nothing to say of it: its memory of the result is gone.
		Stmt{Query: `UPDATE router_command SET state = 'unknown', closed_at = ? WHERE device_id = ? AND ` + routerOut + `
			AND (seq <= ? AND seq NOT IN (SELECT value FROM json_each(?)) OR created_at <= ?)`, Args: []any{at, p.DeviceID, forgot, string(toldJSON), dead}},
		Stmt{Query: `UPDATE router_command SET state = 'expired', closed_at = ? WHERE device_id = ? AND closed_at = 0 AND state = 'queued' AND created_at <= ?`, Args: []any{at, p.DeviceID, dead}})
	// login.open goes only while its sign-in waits for the router and the node's gate is up, and only to a router whose polls cannot be
	// sent again by somebody else.
	// now is the placeholder of the time.
	ready := func(now string) string {
		return `(act <> 'login.open' OR EXISTS (SELECT 1 FROM router_login l, router_gate g WHERE l.command_id = router_command.id
		AND EXISTS (SELECT 1 FROM router r WHERE r.device_id = l.device_id AND r.turn <> '')
		AND l.closed_at = 0 AND l.state = 'asking' AND NOT ` + routerLoginDue(now) + ` AND ` + routerLoginBound + `
		AND g.pin_sha256 <> '' AND g.status_error = '' AND g.status_at > ` + now + ` - ` + strconv.FormatInt(seconds(RouterGateStatusTTL), 10) + `))`
	}
	if p.Trusted {
		stmts = append(stmts,
			Stmt{Query: `UPDATE router_command SET state = 'given', seq = (SELECT last_seq + 1 FROM router WHERE device_id = ?1)
				WHERE id = (SELECT id FROM router_command WHERE device_id = ?1 AND closed_at = 0 AND state = 'queued' AND ` + ready("?3") + `
				ORDER BY act = 'login.close' DESC, created_at, id LIMIT 1)
				AND NOT EXISTS (SELECT 1 FROM router_command WHERE device_id = ?1 AND closed_at = 0 AND state = 'given' AND seq > ?2)`,
				Args: []any{p.DeviceID, p.Last, at}},
			Stmt{Query: `UPDATE router SET last_seq = (SELECT MAX(seq) FROM router_command WHERE device_id = ?1 AND seq > 0)
				WHERE device_id = ?1 AND last_seq < (SELECT MAX(seq) FROM router_command WHERE device_id = ?1 AND seq > 0)`,
				Args: []any{p.DeviceID}})
	}
	stmts = append(stmts,
		Stmt{Query: `SELECT ` + routerCommandColumns + ` FROM router_command WHERE device_id = ?1 AND closed_at = 0 AND state = 'given' AND ?2
			AND seq > ?3 AND ` + ready("?4") + ` ORDER BY seq LIMIT 1`, Args: []any{p.DeviceID, boolInt(p.Trusted), p.Last, at}, Returning: true},
		Stmt{Query: `SELECT watch_until, state_json = '' AS no_state, (EXISTS (SELECT 1 FROM router_command WHERE device_id = ?1 AND closed_at = 0
			AND state IN ('queued', 'given', 'started')) OR EXISTS (SELECT 1 FROM router_command WHERE device_id = ?1 AND closed_at > ?2)) AS moving,
			coalesce((SELECT id FROM router_login WHERE device_id = ?1 AND closed_at = 0), '') AS login,
			coalesce((SELECT state FROM router_login WHERE device_id = ?1 AND closed_at = 0), '') AS login_state FROM router WHERE device_id = ?1`,
			Args: []any{p.DeviceID, unix(now.Add(-2 * time.Minute))}, Returning: true})
	results, err := s.batch(ctx, stmts...)
	if errors.Is(err, errGuard) {
		return RouterTurn{}, ErrRouterStale
	}
	if err != nil {
		return RouterTurn{}, err
	}
	var out RouterTurn
	if rows := results[len(results)-2].Rows; len(rows) > 0 {
		c, err := scanRouterCommand(batchRow(rows[0]))
		if err != nil {
			return RouterTurn{}, err
		}
		out.Command = &c
	}
	rows := results[len(results)-1].Rows
	if len(rows) == 0 {
		return RouterTurn{}, ErrNotFound
	}
	var watch, noState, moving int64
	var login, loginBefore string
	if err := batchRow(rows[0]).Scan(&watch, &noState, &moving, &login, &out.Login); err != nil {
		return RouterTurn{}, err
	}
	if err := batchRow(results[1].Rows[0]).Scan(&loginBefore); err != nil {
		return RouterTurn{}, err
	}
	// A sign-in may have ended in another process (mistgate auth reset-login), which cannot tell the node: the router's login.close does.
	out.GateMoved = login != loginBefore || out.Command != nil && out.Command.Act == "login.close"
	out.WatchUntil, out.NoState, out.Moving = unixTime(watch), noState != 0, moving != 0
	return out, nil
}

// RenewRouterTurn answers a poll that was not taken: it returns the number the router has to bring. first becomes the number when
// there is none yet; "" leaves it so. ErrNotFound: this key is not bound any more.
func (s *Store) RenewRouterTurn(ctx context.Context, deviceID string, publicKey []byte, first string) (string, error) {
	results, err := s.batch(ctx,
		Stmt{Query: `UPDATE router SET turn = ?1 WHERE device_id = ?2 AND public_key = ?3 AND turn = '' AND ?1 <> ''`, Args: []any{first, deviceID, publicKey}},
		Stmt{Query: `SELECT turn FROM router WHERE device_id = ? AND public_key = ?`, Args: []any{deviceID, publicKey}, Returning: true})
	if err != nil {
		return "", err
	}
	if len(results[1].Rows) == 0 {
		return "", ErrNotFound
	}
	var turn string
	err = batchRow(results[1].Rows[0]).Scan(&turn)
	return turn, err
}

const routerCommandColumns = `id, device_id, seq, act, args_json, actor, state, code, created_at, taken_at, closed_at`

func scanRouterCommand(row rowScanner) (RouterCommand, error) {
	var c RouterCommand
	var created, taken, closed int64
	err := row.Scan(&c.ID, &c.DeviceID, &c.Seq, &c.Act, &c.Args, &c.Actor, &c.State, &c.Code, &created, &taken, &closed)
	c.CreatedAt, c.TakenAt, c.ClosedAt = fromUnix(created), unixTime(taken), unixTime(closed)
	return c, err
}

// AddRouterCommand queues a command for a router that is bound now. ErrNotFound: there is none. ErrRouterCommandOpen: the same command
// is not finished yet.
func (s *Store) AddRouterCommand(ctx context.Context, c RouterCommand, now time.Time) error {
	const bound = `EXISTS (SELECT 1 FROM router r JOIN device d ON d.id = r.device_id AND d.key_hash = r.device_key_hash
		WHERE r.device_id = ?1 AND d.revoked_at IS NULL AND d.blocked_at IS NULL)`
	_, err := s.batch(ctx,
		guard(bound+` AND NOT EXISTS (SELECT 1 FROM router_command WHERE device_id = ?1 AND act = ?2 AND created_at > ?3 AND `+routerOpen+`)`,
			c.DeviceID, c.Act, unix(now.Add(-RouterCommandTTL))),
		Stmt{Query: `INSERT INTO router_command (id, device_id, act, args_json, actor, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			Args: []any{c.ID, c.DeviceID, c.Act, c.Args, c.Actor, unix(now)}})
	if !errors.Is(err, errGuard) {
		return err
	}
	var ok bool
	if err := s.R.QueryRowContext(ctx, `SELECT `+bound, c.DeviceID).Scan(&ok); err != nil {
		return err
	}
	if ok {
		return ErrRouterCommandOpen
	}
	return ErrNotFound
}

// CancelRouterCommand takes back a command that was not given yet; false = it was, or there is none.
func (s *Store) CancelRouterCommand(ctx context.Context, deviceID, id string, now time.Time) (bool, error) {
	// The commands of a sign-in are not the router page's to take back.
	res, err := s.batch(ctx, Stmt{Query: `UPDATE router_command SET state = 'cancelled', closed_at = ? WHERE id = ? AND device_id = ? AND state = 'queued'
		AND act NOT LIKE 'login.%'`,
		Args: []any{unix(now), id, deviceID}})
	return err == nil && res[0].RowsAffected == 1, err
}

// RouterCommands lists the newest commands of a router. One whose time is over reads as such before the next poll says so.
func (s *Store) RouterCommands(ctx context.Context, deviceID string, limit int, now time.Time) ([]RouterCommand, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+routerCommandColumns+` FROM router_command WHERE device_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`, deviceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RouterCommand
	for rows.Next() {
		c, err := scanRouterCommand(rows)
		if err != nil {
			return nil, err
		}
		if c.ClosedAt.IsZero() && !now.Before(c.CreatedAt.Add(RouterCommandTTL)) {
			c.ClosedAt = c.CreatedAt.Add(RouterCommandTTL)
			if c.State == RouterQueued {
				c.State = RouterExpired
			} else {
				c.State = RouterUnknown
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// WatchRouter says that somebody looks at the router's page until then: it is asked for its state more often.
func (s *Store) WatchRouter(ctx context.Context, deviceID string, until time.Time) error {
	_, err := s.batch(ctx, Stmt{Query: `UPDATE router SET watch_until = ? WHERE device_id = ? AND watch_until < ?`, Args: []any{unix(until), deviceID, unix(until)}})
	return err
}

// PruneRouters drops the routers of devices that are gone or removed, and commands older than before or beyond the newest 200 of a
// router. In the same batch it closes the sign-ins that are over, closed of them, and drops those closed a day ago.
func (s *Store) PruneRouters(ctx context.Context, before, now time.Time) (pruned, closed int64, err error) {
	const gone = `device_id NOT IN (SELECT id FROM device WHERE revoked_at IS NULL)`
	stmts := []Stmt{
		{Query: `DELETE FROM router WHERE ` + gone},
		{Query: `DELETE FROM router_command WHERE created_at < ? OR ` + gone + ` OR id IN (SELECT id FROM
			(SELECT id, row_number() OVER (PARTITION BY device_id ORDER BY created_at DESC, id DESC) AS place FROM router_command) WHERE place > ?)`,
			Args: []any{unix(before), routerCommandsKept}},
		{Query: `DELETE FROM router_login WHERE closed_at > 0 AND closed_at <= ?`, Args: []any{unix(now.Add(-routerLoginKept))}},
	}
	res, err := s.batch(ctx, append(stmts, expireRouterLogins(`1 = 1`, nil, now)...)...)
	if err != nil {
		return 0, 0, err
	}
	return res[0].RowsAffected + res[1].RowsAffected, res[len(res)-1].RowsAffected, nil
}
