//go:build !js

package store

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
)

func TestKeyDownDatabase(t *testing.T) {
	ctx := context.Background()
	st := openTemp(t)
	f := newScopeFleet(t, st)
	now := f.now.Unix()
	since := now - 1200
	f.exec(`UPDATE device SET last_seen_at=?, model='phone' WHERE id='dev_usr_fa'`, since)
	f.exec(`UPDATE device_credential SET profile_id='prf_fg' WHERE id='cred_usr_fa'`)
	f.exec(`UPDATE node SET last_seen_at=? WHERE id='nod_fg'`, now)
	f.exec(`INSERT INTO inbound (id,profile_id,node_id,created_at,updated_at) VALUES ('inb_alt','prf_fg','nod_fh',1,1)`)
	f.exec(`INSERT INTO link_hour (node_id,hour_start,inbound_id,cred_id,user_id,online_s) VALUES ('nod_fg',?,'inb_fg','cred_usr_fa','usr_fa',60)`, since-100)
	f.exec(`INSERT INTO health_alert (id,kind,severity,node_id,title_key,first_seen,last_seen,created_at,opened_at) VALUES ('alt_key','country_blocked',3,'nod_fg','t',?,?,1,?)`, since, since, since)
	kind := UserNoticeKindSettings{Mode: "auto", Channels: UserNoticeTelegram, QuietMin: 10, QuietMaxHours: 24, UsualHours: 1, CooldownMin: 60, CauseBeforeMin: 10, CauseAfterMin: 10, RequireCause: true, DeviceName: true}
	produce := func(wantOpen, wantResolved int64) {
		t.Helper()
		a, b, err := st.ProduceUserKeyDown(ctx, f.now, kind)
		if err != nil || a != wantOpen || b != wantResolved {
			t.Fatalf("produce = %d, %d, %v; want %d, %d", a, b, err, wantOpen, wantResolved)
		}
	}
	produce(1, 0)
	produce(0, 0)
	var n UserNotice
	if err := st.R.QueryRow(`SELECT user_id,dedupe,params_json FROM user_notice WHERE kind='incident_key_down'`).Scan(&n.UserID, &n.Dedupe, &n.ParamsJSON); err != nil {
		t.Fatal(err)
	}
	var p struct {
		Device string   `json:"device"`
		Since  int64    `json:"since"`
		Nodes  []string `json:"nodes"`
		Alt    bool     `json:"alt"`
		Name   string   `json:"name"`
	}
	if err := json.Unmarshal([]byte(n.ParamsJSON), &p); err != nil || p.Device != "dev_usr_fa" || p.Since != since || len(p.Nodes) != 1 || p.Nodes[0] != "nod_fg" || !p.Alt || p.Name != "phone" {
		t.Fatalf("params %+v: %v", p, err)
	}
	if ok, err := st.KeyDownStill(ctx, n); err != nil || !ok {
		t.Fatalf("fresh %v %v", ok, err)
	}
	f.exec(`UPDATE health_alert SET resolved_at=? WHERE id='alt_key'`, now)
	if ok, err := st.KeyDownStill(ctx, n); err != nil || ok {
		t.Fatalf("cause gone: %v %v", ok, err)
	}
	noCause := n
	noCause.ParamsJSON = `{"device":"dev_usr_fa","since":` + jsonInt(since) + `,"nodes":["nod_fg"],"cause":false}`
	if ok, err := st.KeyDownStill(ctx, noCause); err != nil || !ok {
		t.Fatalf("without require_cause the notice needs no open alert: %v %v", ok, err)
	}
	if _, w, err := st.UserNoticeWork(ctx, f.now); err != nil || w {
		t.Fatalf("no cause and no recovery: work %v %v", w, err)
	}
	f.exec(`INSERT INTO user_notify_setting (key,value_json) VALUES ('notice.incident_key_down','{"require_cause":false}')`)
	if _, w, err := st.UserNoticeWork(ctx, f.now); err != nil || !w {
		t.Fatalf("work without require_cause %v %v", w, err)
	}
	f.exec(`DELETE FROM user_notify_setting WHERE key='notice.incident_key_down'`)
	f.exec(`UPDATE health_alert SET resolved_at=0 WHERE id='alt_key'`)
	f.exec(`UPDATE device SET last_seen_at=? WHERE id='dev_usr_fa'`, since+1)
	if ok, err := st.KeyDownStill(ctx, n); err != nil || ok {
		t.Fatalf("stale %v %v", ok, err)
	}
	produce(0, 0) // cooldown blocks the new handshake time
	f.exec(`UPDATE device SET last_seen_at=? WHERE id='dev_usr_fa'`, now+1)
	produce(0, 0) // the original was not sent
	// Delivered long after it was made (an approval that waited): the recovery window counts from delivery.
	f.exec(`UPDATE user_notice SET result='sent',created_at=?,done_at=?,tg_message_refs='{"chat":123}' WHERE dedupe=?`, now-30*3600, now, n.Dedupe)
	produce(0, 1)
	produce(0, 0)
	if f.count(`SELECT count(*) FROM user_notice WHERE dedupe LIKE '%:resolved'`) != 1 {
		t.Fatal("missing recovery")
	}
}

func jsonInt(v int64) string { return strconv.FormatInt(v, 10) }

func TestKeyDownRevoked(t *testing.T) {
	st := openTemp(t)
	f := newScopeFleet(t, st)
	f.exec(`UPDATE device SET revoked_at=1,last_seen_at=? WHERE id='dev_usr_fa'`, f.now.Unix()-1200)
	f.exec(`UPDATE device_credential SET profile_id='prf_fg' WHERE id='cred_usr_fa'`)
	f.alert("alt_revoked", "nod_fg")
	k := UserNoticeKindSettings{Mode: "auto", Channels: UserNoticeTelegram, QuietMaxHours: 24}
	a, _, err := st.ProduceUserKeyDown(context.Background(), f.now, k)
	if err != nil || a != 0 {
		t.Fatalf("revoked %d %v", a, err)
	}
}
