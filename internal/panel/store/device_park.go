package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// An idle device (device_idle.go) does not fill a place, so while every place is taken its keys must not work either: it is
// parked, and the nodes do not get its keys (accDesiredCredsSQL). Nothing is deleted. With a free place it is parked no more.
//
// The danger is to park a device that works but was not seen. So silence counts only where the panel could have heard: every
// server that gives this person a key of this device must have been heard for the whole idle term, short breaks aside.
const (
	// statsBreak is the longest pause between two reports of a node that is no gap: an agent update or a reconnect. A node also
	// has to have reported within it to be believed now.
	statsBreak = 10 * time.Minute
	// statsSettle is how long the silence of a node is not believed after a gap, after its first report, and after a server
	// was switched on: a phone that is off for the night has to have its chance to connect.
	statsSettle = 24 * time.Hour
	// awgSilence: a failed read of an AmneziaWG interface looks like silence to the panel, so a server on which nobody's
	// traffic was seen for this long proves nothing about its keys.
	// It is well under the shortest idle term (7 days): with a server that is not read, a device must not become idle sooner.
	awgSilence = 3 * 24 * time.Hour
)

// accLimitOnSQL is the condition "the device limit refuses": every mode but the one that only counts.
const accLimitOnSQL = `coalesce((SELECT v FROM setting WHERE k = '` + SettingLinkDeviceLimit + `'), '') IN ('` + LinkModeEnforce + `', '` + LinkModeStrict + `')`

func seconds(d time.Duration) int64 { return int64(d / time.Second) }

// ParkIdleDevices parks the idle devices of everybody whose places are all taken, and releases those that are idle no more or
// whose person has a free place. It returns how many devices changed: the nodes have to be told when it is not 0. Parking
// needs the nodes to be believed, releasing does not. In the mode that only counts, and with the idle term off, nothing is parked.
func (a Access) ParkIdleDevices(ctx context.Context, now time.Time) (int, error) {
	idle, _ := deviceIdleSQL("d", "?1")
	full := `u.device_limit > 0 AND (` + accLimitDevices("u.id", "?1") + `) >= u.device_limit`
	release := `UPDATE device AS d SET parked_at = 0 WHERE d.parked_at <> 0 AND NOT (` + accLimitOnSQL + ` AND ` + idle + ` AND d.revoked_at IS NULL AND ` + accLimitDevice + `
		AND EXISTS (SELECT 1 FROM user u WHERE u.id = d.user_id AND ` + full + `))`
	park := `UPDATE device SET parked_at = ?1 WHERE id IN (SELECT d.id FROM device d JOIN user u ON u.id = d.user_id
		WHERE ` + accLimitOnSQL + ` AND d.parked_at = 0 AND d.revoked_at IS NULL AND ` + idle + ` AND ` + accLimitDevice + ` AND ` + full + `
		  AND NOT EXISTS (` + unheardServerSQL + `))`
	res, err := a.s.batch(ctx, Stmt{Query: release, Args: []any{unix(now)}},
		Stmt{Query: park, Args: []any{unix(now), seconds(statsBreak), seconds(statsSettle), seconds(awgSilence)}})
	if err != nil {
		return 0, err
	}
	return int(res[0].RowsAffected + res[1].RowsAffected), nil
}

// devicePlace is where a device stands with the limit of its person.
type devicePlace struct {
	limit  AccessLimitError
	parked bool
	holds  bool // it fills a place
}

func (p devicePlace) idle() bool { return p.parked || !p.holds }

// devicePlaceSQL reads the devicePlace of the device ?1 at ?2.
var devicePlaceSQL = `SELECT (` + accLimitDevices("u.id", "?2") + `) AS used, u.device_limit, d.parked_at, CASE WHEN ` + accLimitDeviceAt("d", "?2") + ` THEN 1 ELSE 0 END AS holds
	FROM device d JOIN user u ON u.id = d.user_id WHERE d.id = ?1`

func scanDevicePlace(r rowScanner) (devicePlace, error) {
	var p devicePlace
	var parkedAt, holds int64
	err := r.Scan(&p.limit.Used, &p.limit.Limit, &parkedAt, &holds)
	p.parked, p.holds = parkedAt != 0, holds != 0
	return p, err
}

// ParkedDevice is an *AccessLimitError while the device is parked: its keys work nowhere, so none may be handed out or replaced.
func (a Access) ParkedDevice(ctx context.Context, deviceID string, now time.Time) error {
	p, err := scanDevicePlace(a.s.R.QueryRowContext(ctx, devicePlaceSQL, deviceID, unix(now)))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if p.parked {
		return &p.limit
	}
	return nil
}

// unheardServerSQL lists the servers that should give a key of the device d of the person u and whose silence proves nothing
// at ?1. ?2 is statsBreak, ?3 statsSettle, ?4 awgSilence. A node the owner retired or that never joined, and a server that is
// switched off or not given to the person, serve nobody and are left out. A time ahead of the panel's clock (it was set back)
// proves nothing until the next report puts it right.
var unheardServerSQL = strings.ReplaceAll(`SELECT 1 FROM device_credential c
			JOIN profile p ON p.protocol = c.protocol AND (c.profile_id IS NULL OR c.profile_id = p.id)
			JOIN inbound i ON i.profile_id = p.id AND i.enabled = 1
			JOIN node n ON n.id = i.node_id AND n.state = 'active'
			LEFT JOIN inbound_traffic t ON t.inbound_id = i.id
			WHERE c.device_id = d.id AND c.revoked_at IS NULL
			  AND (u.all_nodes = 1 OR EXISTS (SELECT 1 FROM user_node un WHERE un.user_id = u.id AND un.node_id = i.node_id))
			  AND EXISTS (SELECT 1 FROM user_group_profile gp WHERE gp.profile_id = p.id AND `+accUserInGroup+` AND `+accGroupGetsNode+`)
			  AND NOT (abs(?1 - n.stats_at) <= ?2 AND ?1 - n.stats_gap_at >= ?3 AND ?1 - n.stats_blind_at >= {term} AND ?1 - i.enabled_at >= ?3
			    AND (c.protocol <> 'awg' OR (t.inbound_id IS NOT NULL AND abs(?1 - t.used_at) <= ?4 AND ?1 - t.blind_at >= {term})))`,
	"{term}", `(`+deviceIdleDaysSQL+`) * 86400`)
