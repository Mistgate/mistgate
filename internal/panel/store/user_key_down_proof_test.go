package store

import (
	"context"
	"testing"
)

// keyDownWireGuardProof runs on SQLite and on D1: a silent key of a plain WireGuard profile gets no "your key is down"
// notice, as the person's page does not have the key; the same key of an AmneziaWG profile does.
func keyDownWireGuardProof(t *testing.T, st *Store) {
	f := newScopeFleet(t, st)
	now := f.now.Unix()
	since := now - 1200
	f.exec(`UPDATE device SET last_seen_at=?, model='phone' WHERE id='dev_usr_fa'`, since)
	f.exec(`UPDATE device_credential SET profile_id='prf_fg' WHERE id='cred_usr_fa'`)
	f.exec(`UPDATE node SET last_seen_at=? WHERE id='nod_fg'`, now)
	f.exec(`INSERT INTO inbound (id,profile_id,node_id,created_at,updated_at) VALUES ('inb_alt','prf_fg','nod_fh',1,1)`) // a node that works
	f.exec(`INSERT INTO link_hour (node_id,hour_start,inbound_id,cred_id,user_id,online_s) VALUES ('nod_fg',?,'inb_fg','cred_usr_fa','usr_fa',60)`, since-100)
	f.exec(`INSERT INTO health_alert (id,kind,severity,node_id,title_key,first_seen,last_seen,created_at,opened_at) VALUES ('alt_wg','country_blocked',3,'nod_fg','t',?,?,1,?)`, since, since, since)
	kind := UserNoticeKindSettings{Mode: "auto", Channels: UserNoticeTelegram, QuietMin: 10, QuietMaxHours: 24, UsualHours: 1, CooldownMin: 60, CauseBeforeMin: 10, CauseAfterMin: 10, RequireCause: true}
	for _, c := range []struct {
		settings string
		want     int64
	}{{`{"version":"wg"}`, 0}, {`{"version":"3.1"}`, 1}} {
		f.exec(`UPDATE profile SET settings_json=? WHERE id='prf_fg'`, c.settings)
		if got, _, err := st.ProduceUserKeyDown(context.Background(), f.now, kind); err != nil || got != c.want {
			t.Fatalf("%s: %d notices, %v; want %d", c.settings, got, err, c.want)
		}
	}
}
