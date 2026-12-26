package health

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
)

const (
	cFail = adminv1.CheckStatus_CHECK_STATUS_FAILED
	cOK   = adminv1.CheckStatus_CHECK_STATUS_OK
	cDeg  = adminv1.CheckStatus_CHECK_STATUS_DEGRADED
)

func TestLiveReadErrorDoesNotOpenAlerts(t *testing.T) {
	newStaleEnv := func() *env {
		e := newEnv(t)
		e.node("node-a", "provider", false)
		stale := e.clock.Now().Add(-2 * time.Hour)
		e.exec(`UPDATE node SET last_seen_at = ?, last_connected_at = ? WHERE id = 'node-a'`, stale.Unix(), stale.Unix())
		e.fl.set("node-a", liveState{lastSeen: stale})
		return e
	}
	control := newStaleEnv()
	control.evaluate()
	if got := control.active(); len(got) != 1 || got["node_down/node-a/"].Kind != kNodeDown {
		t.Fatalf("stale last-seen control did not open node_down: %v", got)
	}

	e := newStaleEnv()
	e.fl.mu.Lock()
	e.fl.liveErr = errString("live read failed")
	e.fl.mu.Unlock()

	e.evaluate()
	if got := e.active(); len(got) != 0 {
		t.Fatalf("live read error opened alerts: %v", got)
	}
}

func TestMissingLiveRowUsesNodeLastSeenAt(t *testing.T) {
	e := newEnv(t)
	e.node("node-a", "provider", false)
	e.exec(`UPDATE node SET last_connected_at = ? WHERE id = 'node-a'`, e.clock.Now().Add(-2*time.Hour).Unix())
	e.fl.mu.Lock()
	delete(e.fl.live, "node-a")
	e.fl.mu.Unlock()

	e.evaluate()
	if got := e.active(); len(got) != 0 {
		t.Fatalf("missing live row opened alerts despite a recent node last_seen_at: %v", got)
	}
}

// A synthetic alert opens only after two failed rounds, resolves by itself on the next passing round, and a
// failure that returns within an hour re-opens the same row.
func TestSyntheticAlertOpensAfterTwoRoundsAndReopens(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a, b := e.inbound("de1", 443), e.inbound("de1", 8443)
	e.pass(a)
	e.pass(b)

	e.fail(a, "auth")
	want(t, e.active()) // one failed round is not an alert
	e.fail(a, "auth")
	got := e.active()
	want(t, got, "check_failed/de1/"+a)
	al := got["check_failed/de1/"+a]
	if al.Severity != sevWarning { // two hy2 inbounds on the node: not the only one of its protocol
		t.Fatalf("severity %d", al.Severity)
	}
	if al.WhyKey != "health.alert.check_failed.why.auth" || al.TitleKey != "health.alert.check_failed.title" || al.Params["inbound"] != a {
		t.Fatalf("alert texts: %+v", al)
	}
	first := al.ID

	e.pass(a)
	want(t, e.active())
	if h := e.history(); len(h) != 1 || h[0].Resolution != "cleared" || h[0].ID != first {
		t.Fatalf("history: %+v", h)
	}

	// the same failure within an hour: same row, same first_seen
	e.fail(a, "auth")
	e.fail(a, "auth")
	re := e.active()["check_failed/de1/"+a]
	if re.ID != first || !re.FirstSeen.Equal(al.FirstSeen) {
		t.Fatalf("re-opened alert: %+v, first was %+v", re, al)
	}

	// after more than an hour a new row
	e.pass(a)
	e.clock.Advance(61 * time.Minute)
	e.fail(a, "auth")
	e.fail(a, "auth")
	if fresh := e.active()["check_failed/de1/"+a]; fresh.ID == first {
		t.Fatalf("an alert that ended an hour ago was re-opened: %+v", fresh)
	}
}

func TestDegradedNeverOpensAnAlertAndBreaksTheStreak(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a, b := e.inbound("de1", 443), e.inbound("de1", 8443)
	e.pass(b)
	e.fail(a, "exit_unreachable")
	e.round(a, cDeg, "http_status")
	e.fail(a, "exit_unreachable")
	want(t, e.active())
	e.round(a, cDeg, "http_status")
	e.round(a, cDeg, "http_status")
	want(t, e.active())
}

// Every probed inbound failing is one critical NO_TRAFFIC of the node (which supersedes CHECK_FAILED, and the
// node status reads it); when all of them only time out on 443 and 8443, the hoster cuts UDP as a whole.
func TestNoTrafficSupersedesCheckFailed(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a, b := e.inbound("de1", 443), e.inbound("de1", 8443)
	e.pass(b)
	e.fail(a, "timeout")
	e.fail(a, "timeout")
	got := e.active()
	want(t, got, "check_failed/de1/"+a)
	if w := got["check_failed/de1/"+a].WhyKey; w != "health.alert.check_failed.why.udp_blocked" { // b answers on another port
		t.Fatalf("why = %s", w)
	}
	if nt, _, _, _ := e.s.NodeHealth("de1"); nt {
		t.Fatal("no_traffic with one inbound still passing")
	}

	e.fail(b, "timeout")
	e.fail(b, "timeout")
	got = e.active()
	want(t, got, "no_traffic/de1/")
	nt := got["no_traffic/de1/"]
	if nt.Severity != sevCritical || nt.WhyKey != "health.alert.no_traffic.why.udp_all_blocked" || nt.Params["failed"] != "2" || nt.Params["total"] != "2" ||
		nt.Params["ports"] != "443, 8443" {
		t.Fatalf("no_traffic: %+v", nt)
	}
	if noTraffic, failed, total, _ := e.s.NodeHealth("de1"); !noTraffic || failed != 2 || total != 2 {
		t.Fatalf("node health: %v %d %d", noTraffic, failed, total)
	}
	var superseded bool
	for _, h := range e.history() {
		superseded = superseded || (h.Kind == kCheckFailed && h.Resolution == "superseded")
	}
	if !superseded {
		t.Fatalf("check_failed was not superseded: %+v", e.history())
	}

	e.pass(a)
	e.pass(b)
	want(t, e.active())
	if nt, _, _, _ := e.s.NodeHealth("de1"); nt {
		t.Fatal("no_traffic after recovery")
	}
}

func TestVLESSFailuresCountAsNoTrafficWithoutUDPDiagnosis(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider", true)
	id := e.vlessInbound("de1", 443)
	e.fail(id, "timeout")
	e.fail(id, "timeout")

	alerts := e.active()
	want(t, alerts, "no_traffic/de1/")
	if alerts["no_traffic/de1/"].WhyKey != "health.alert.no_traffic.why.unknown" {
		t.Fatalf("VLESS timeout got a UDP-specific diagnosis: %+v", alerts["no_traffic/de1/"])
	}
	if noTraffic, failed, total, _ := e.s.NodeHealth("de1"); !noTraffic || failed != 1 || total != 1 {
		t.Fatalf("VLESS node health = %v %d %d, want true 1 1", noTraffic, failed, total)
	}
}

func TestForwardedInboundAlertPorts(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider", true)
	id := e.vlessInbound("de1", 19443)
	udp := e.inbound("de1", 443)
	e.exec(`UPDATE inbound SET public_port = 443 WHERE id = ?`, id)
	e.pass(id)
	e.fail(udp, "timeout")
	e.fail(udp, "timeout")
	if a := e.active()["check_failed/de1/"+udp]; a.WhyKey != "health.alert.check_failed.why.timeout" {
		t.Errorf("TCP answering on the same external port was counted as another port: %+v", a)
	}
	e.pass(udp)
	e.fail(id, "refused")
	e.fail(id, "refused")
	if got := e.active()["check_failed/de1/"+id].Params["port"]; got != "443" {
		t.Errorf("failed probe port = %q, want 443", got)
	}
	e.fail(udp, "timeout")
	e.fail(udp, "timeout")
	if got := e.active()["no_traffic/de1/"].Params["ports"]; got != "443" {
		t.Errorf("failed external ports = %q, want 443", got)
	}
	e.pass(udp)
	e.exec(`UPDATE inbound SET state = 'failed' WHERE id = ?`, id)
	e.evaluate()
	if a := e.active()["check_failed/de1/"+id]; a.WhyKey != "health.alert.check_failed.why.not_started" || a.Params["port"] != "19443" {
		t.Errorf("listener failure should name the local port: %+v", a)
	}
}

func TestCDNFailureDoesNotMakeNodeNoTraffic(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider", true)
	id := e.vlessCDNInbound("de1", 19443)
	e.fail(id, "refused")
	e.fail(id, "refused")

	alerts := e.active()
	want(t, alerts, "check_failed/de1/"+id)
	if _, ok := alerts["no_traffic/de1/"]; ok {
		t.Fatalf("a CDN-only failure opened no_traffic: %+v", alerts["no_traffic/de1/"])
	}
	alert := alerts["check_failed/de1/"+id]
	if alert.WhyKey != "health.alert.check_failed.why.via_cdn" || alert.Params["cdn_host"] != "cdn.example.org" || alert.Params["port"] != "443" {
		t.Fatalf("CDN check alert: %+v", alert)
	}
	if noTraffic, failed, total, _ := e.s.NodeHealth("de1"); noTraffic || failed != 0 || total != 0 {
		t.Fatalf("CDN-only node health = %v %d %d, want false 0 0", noTraffic, failed, total)
	}
}

func TestMixedErrorsAndOnlyInboundOfProtocolIsCritical(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a, b := e.inbound("de1", 443), e.inbound("de1", 8443)
	e.fail(a, "tls")
	e.fail(a, "tls")
	e.fail(b, "timeout")
	e.fail(b, "timeout")
	if nt := e.active()["no_traffic/de1/"]; nt.WhyKey != "health.alert.no_traffic.why.mixed" {
		t.Fatalf("no_traffic: %+v", nt)
	}
}

func TestOnlyInboundOfItsProtocolMakesCheckFailedCritical(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a, b := e.inbound("de1", 443), e.inbound("de1", 8443)
	e.pass(b)
	e.fail(a, "tls")
	e.fail(a, "tls")
	if al := e.active()["check_failed/de1/"+a]; al.Severity != sevWarning || al.WhyKey != "health.alert.check_failed.why.tls" {
		t.Fatalf("two hy2 inbounds: %+v", al)
	}
	e.exec(`UPDATE inbound SET enabled = 0 WHERE id = ?`, b)
	e.evaluate()
	// b is off: a is now the only hy2 inbound of the node, and it is probed alone, so this is NO_TRAFFIC
	want(t, e.active(), "no_traffic/de1/")
}

// The two alerts about a key say which app it is for: a plain WireGuard key gets words of its own.
func TestKeyAlertsNamePlainWireGuard(t *testing.T) {
	e := newEnv(t)
	now := e.clock.Now()
	never := addHealthUser(e, "never-user", "active", time.Time{}, time.Time{}, time.Time{})
	stale := addHealthUser(e, "stale-user", "active", time.Time{}, time.Time{}, time.Time{})
	for _, c := range []struct{ version, suffix string }{{"3.1", ""}, {"2.0", ""}, {"wg", "_wg"}} {
		profile := e.awgProfile("keys "+c.version, `{"version":"`+c.version+`"}`)
		addHealthAWGDevice(e, never, profile, "dev_never"+c.version, now.Add(-3*time.Hour), time.Time{})
		addHealthAWGDevice(e, stale, profile, "dev_stale"+c.version, now.Add(-3*24*time.Hour), now.Add(-2*time.Hour))
		e.exec(`UPDATE profile SET critical_epoch = 1 WHERE id = ?`, profile)
		e.evaluate()
		for dev, why := range map[string]string{"dev_never": "never_connected", "dev_stale": "stale_key"} {
			if got := e.active()["user_connection//"+dev+c.version].WhyKey; got != "health.alert.user_connection.why."+why+c.suffix {
				t.Errorf("%s of a %s profile: %q", why, c.version, got)
			}
		}
	}
}

func TestUserAlertsOpenHoldRefreshAndResolve(t *testing.T) {
	e := newEnv(t)
	now := e.clock.Now().UTC().Truncate(time.Hour).Add(20 * time.Minute)
	e.clock.Advance(now.Sub(e.clock.Now()))

	expired := addHealthUser(e, "expired-user", "expired", now.Add(-5*24*time.Hour), now.Add(-10*time.Minute), now.Add(-3*24*time.Hour))
	quota := addHealthUser(e, "quota-user", "limited", now.Add(-2*24*time.Hour), now.Add(-15*time.Minute), now.Add(5*24*time.Hour))
	silent := addHealthUser(e, "silent-user", "active", now.Add(-30*time.Hour), now.Add(-2*time.Hour), time.Time{})
	never := addHealthUser(e, "never-user", "active", time.Time{}, time.Time{}, time.Time{})
	stale := addHealthUser(e, "stale-user", "active", time.Time{}, time.Time{}, time.Time{})
	profile := e.awgProfile("health-user-alerts", "")
	addHealthAWGDevice(e, never, profile, "dev_never", now.Add(-3*time.Hour), time.Time{})
	addHealthAWGDevice(e, stale, profile, "dev_stale", now.Add(-3*24*time.Hour), now.Add(-2*time.Hour))
	e.exec(`UPDATE profile SET critical_epoch = 1 WHERE id = ?`, profile)

	e.evaluate()
	active := e.active()
	want(t, active,
		"access_ended//"+expired, "access_ended//"+quota,
		"user_connection//dev_never", "user_connection//dev_stale", "user_connection//"+silent)
	if got := active["access_ended//"+expired]; got.Severity != sevWarning || got.WhyKey != "health.alert.access_ended.why.expired" ||
		got.Params["since"] != strconv.FormatInt(now.Add(-3*24*time.Hour).Unix(), 10) {
		t.Fatalf("expired alert: %+v", got)
	}
	if got := active["access_ended//"+quota]; got.WhyKey != "health.alert.access_ended.why.quota" {
		t.Fatalf("quota alert: %+v", got)
	} else if got.Params["since"] != strconv.FormatInt(now.Add(-2*24*time.Hour).Unix(), 10) {
		t.Fatalf("quota end time should be the last traffic time: %+v", got.Params)
	}
	for _, subject := range []string{"dev_never", "dev_stale", silent} {
		if got := active["user_connection//"+subject]; got.Severity != sevInfo {
			t.Errorf("user connection alert for %s: %+v", subject, got)
		}
	}
	// every alert about a person carries the user id, so the admin can open the user from a device alert
	for k, userID := range map[string]string{
		"access_ended//" + expired: expired, "access_ended//" + quota: quota,
		"user_connection//dev_never": never, "user_connection//dev_stale": stale, "user_connection//" + silent: silent,
	} {
		if got := active[k].Params["user_id"]; got != userID {
			t.Errorf("%s: params.user_id = %q, want %q", k, got, userID)
		}
	}
	firstSeen := map[string]time.Time{}
	for k, alert := range active {
		firstSeen[k] = alert.LastSeen
	}
	e.evaluate()
	for k, alert := range e.active() {
		if !alert.LastSeen.Equal(firstSeen[k]) {
			t.Errorf("unchanged %s alert refreshed immediately: %v", k, alert.LastSeen)
		}
	}
	e.clock.Advance(time.Minute)
	e.evaluate()
	for k, alert := range e.active() {
		if !alert.LastSeen.Equal(firstSeen[k]) {
			t.Errorf("unchanged %s alert refreshed before five minutes: %v", k, alert.LastSeen)
		}
	}
	e.clock.Advance(4 * time.Minute)
	e.evaluate()
	for k, alert := range e.active() {
		if !alert.LastSeen.After(firstSeen[k]) {
			t.Errorf("unchanged %s alert was not refreshed at five minutes: %v", k, alert.LastSeen)
		}
	}

	e.exec(`UPDATE device SET last_seen_at = ? WHERE user_id = ? AND hwid_hash IS NULL`,
		e.clock.Now().Add(-userAccessEndedFetchWindow-time.Second).Unix(), expired)
	e.evaluate()
	if _, ok := e.active()["access_ended//"+expired]; !ok {
		t.Fatal("expired access alert resolved while the implicit device was quiet for less than 48 hours")
	}
	if _, ok := e.active()["access_ended//"+quota]; !ok {
		t.Fatal("quota alert resolved while the implicit device was still active")
	}
	e.clock.Advance(42*time.Hour + time.Second)
	e.evaluate()
	if _, ok := e.active()["access_ended//"+expired]; ok {
		t.Fatal("expired access alert stayed open after the implicit device was quiet for 48 hours")
	}

	e.exec(`UPDATE user SET status = 'active', last_seen_at = ? WHERE id IN (?, ?)`, e.clock.Now().Unix(), expired, quota)
	e.exec(`UPDATE device SET last_seen_at = ? WHERE id = 'dev_never'`, e.clock.Now().Unix())
	e.exec(`UPDATE profile SET critical_epoch = 0 WHERE id = ?`, profile)
	e.exec(`UPDATE user SET last_seen_at = ? WHERE id = ?`, e.clock.Now().Unix(), silent)
	e.evaluate()
	want(t, e.active())
}

func TestAccessEndedRequiresPostExpiryFetchAndKnownRecentEnd(t *testing.T) {
	e := newEnv(t)
	now := e.clock.Now()
	beforeEnd := addHealthUser(e, "before-end", "expired", time.Time{}, now.Add(-time.Minute), now.Add(-30*time.Minute))
	afterEnd := addHealthUser(e, "after-end", "expired", time.Time{}, now.Add(-time.Minute), now.Add(-30*time.Minute))
	addHealthUser(e, "no-end", "expired", time.Time{}, now.Add(-time.Minute), time.Time{})
	addHealthUser(e, "old-end", "expired", now.Add(-40*24*time.Hour), now.Add(-time.Minute), now.Add(-31*24*time.Hour))
	e.exec(`UPDATE device SET last_seen_at = ? WHERE user_id = ?`, now.Add(-45*time.Minute).Unix(), beforeEnd)

	e.evaluate()
	want(t, e.active(), "access_ended//"+afterEnd)
	if got := e.active()["access_ended//"+afterEnd].Params["since"]; got != strconv.FormatInt(now.Add(-30*time.Minute).Unix(), 10) {
		t.Fatalf("access end parameter = %q, want stable end time", got)
	}
}

func TestAccessEndedHoldsOvernightAndResolvesAfterFortyNineHours(t *testing.T) {
	e := newEnv(t)
	now := e.clock.Now()
	user := addHealthUser(e, "overnight", "expired", time.Time{}, now, now.Add(-time.Minute))
	e.evaluate()
	opened := e.active()["access_ended//"+user]
	if opened.ID == "" {
		t.Fatal("access ended alert did not open after a post-expiry fetch")
	}

	e.clock.Advance(10 * time.Hour)
	e.evaluate()
	if got := e.active()["access_ended//"+user]; got.ID != opened.ID {
		t.Fatalf("access ended alert did not survive 10 hours without a fetch: %+v", got)
	}

	e.clock.Advance(39 * time.Hour)
	e.evaluate()
	if _, ok := e.active()["access_ended//"+user]; ok {
		t.Fatal("access ended alert stayed open after 49 hours without a fetch")
	}
	if history := e.history(); len(history) != 1 || history[0].Resolution != "cleared" {
		t.Fatalf("access ended history = %+v", history)
	}
}

func TestUserConnectionIdentityIgnoresLastNode(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider", true)
	e.node("nl1", "provider", true)
	now := e.clock.Now()
	user := addHealthUser(e, "silent-user", "active", now.Add(-30*time.Hour), now.Add(-time.Hour), time.Time{})
	e.exec(`UPDATE user SET last_node_id = 'de1' WHERE id = ?`, user)
	e.evaluate()
	first := e.active()["user_connection//"+user]
	if first.ID == "" {
		t.Fatal("user connection alert did not use an empty node key")
	}

	e.exec(`UPDATE user SET last_node_id = 'nl1' WHERE id = ?`, user)
	e.evaluate()
	if got := e.active()["user_connection//"+user]; got.ID != first.ID {
		t.Fatalf("changing last_node_id changed the alert: first %+v, now %+v", first, got)
	}
}

// A stale key is worth an alert only while the person uses it: not for a user whose access ended, not for a device
// quiet for weeks.
func TestStaleKeyNeedsAnActiveUserAndRecentUse(t *testing.T) {
	e := newEnv(t)
	now := e.clock.Now()
	ended := addHealthUser(e, "ended-user", "expired", time.Time{}, time.Time{}, now.Add(-24*time.Hour))
	idle := addHealthUser(e, "idle-user", "active", time.Time{}, time.Time{}, time.Time{})
	profile := e.awgProfile("stale-key-limits", "")
	addHealthAWGDevice(e, ended, profile, "dev_ended", now.Add(-30*24*time.Hour), now.Add(-2*time.Hour))
	addHealthAWGDevice(e, idle, profile, "dev_idle", now.Add(-60*24*time.Hour), now.Add(-20*24*time.Hour))
	e.exec(`UPDATE profile SET critical_epoch = 1 WHERE id = ?`, profile)
	e.evaluate()
	want(t, e.active())
}

func TestUsersImpactedHysteresisAndHourBoundary(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider", true)
	e.inbound("de1", 443)
	hour := e.clock.Now().UTC().Truncate(time.Hour)
	setNodeConnectedAt(e, "de1", hour.Add(-time.Hour))
	seedImpactHours(e, "de1", "hysteria2", hour, 1, 5)
	e.clock.Advance(hour.Add(20 * time.Minute).Sub(e.clock.Now()))
	e.evaluate()
	alertKey := "users_impacted/de1/hysteria2"
	opened := e.active()[alertKey]
	if opened.Severity != sevWarning || opened.WhyKey != "health.alert.users_impacted.why.gone" ||
		opened.Params["now"] != "1" || opened.Params["usual"] != "5" || opened.Params["users"] != "4" {
		t.Fatalf("users impacted alert: %+v", opened)
	}

	setImpactPeak(e, "de1", "hysteria2", hour, 2)
	e.evaluate()
	if got := e.active()[alertKey]; got.ID != opened.ID {
		t.Fatalf("alert did not hold in the hysteresis band: %+v", got)
	}
	setImpactPeak(e, "de1", "hysteria2", hour, 3)
	e.evaluate()
	want(t, e.active())

	setImpactPeak(e, "de1", "hysteria2", hour, 1)
	e.evaluate()
	if got := e.active()[alertKey]; got.ID != opened.ID {
		t.Fatalf("recent users_impacted alert did not reopen: %+v", got)
	}

	nextHour := hour.Add(time.Hour)
	seedImpactHistory(e, "de1", "hysteria2", nextHour, 5)
	e.clock.Advance(nextHour.Add(10 * time.Minute).Sub(e.clock.Now()))
	e.evaluate()
	if got := e.active()[alertKey]; got.ID != opened.ID {
		t.Fatalf("alert did not hold across the hour boundary: %+v", got)
	}
	e.clock.Advance(10 * time.Minute)
	e.evaluate()
	if got := e.active()[alertKey]; got.ID != opened.ID {
		t.Fatalf("alert did not continue after the new hour warmed up: %+v", got)
	}
	setImpactPeak(e, "de1", "hysteria2", nextHour, 3)
	e.evaluate()
	want(t, e.active())

}

func TestUsersImpactedWaitsForMinuteTwentyAndUsualBaseline(t *testing.T) {
	for _, tc := range []struct {
		name    string
		minute  time.Duration
		usual   int
		opensAt time.Duration
	}{
		{name: "early", minute: 19 * time.Minute, usual: 5, opensAt: 20 * time.Minute},
		{name: "usual at minimum", minute: 20 * time.Minute, usual: 5, opensAt: 20 * time.Minute},
		{name: "usual below minimum", minute: 20 * time.Minute, usual: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.node("de1", "provider", true)
			e.inbound("de1", 443)
			hour := e.clock.Now().UTC().Truncate(time.Hour)
			setNodeConnectedAt(e, "de1", hour.Add(-time.Hour))
			seedImpactHours(e, "de1", "hysteria2", hour, 0, tc.usual)
			e.clock.Advance(hour.Add(tc.minute).Sub(e.clock.Now()))
			e.evaluate()
			if tc.opensAt == 0 {
				want(t, e.active())
				return
			}
			if tc.minute < tc.opensAt {
				want(t, e.active())
				e.clock.Advance(tc.opensAt - tc.minute)
				e.evaluate()
			}
			want(t, e.active(), "users_impacted/de1/hysteria2")
		})
	}
}

func TestUsersImpactedResolvesWhenMedianFallsBelowMinimum(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider", true)
	e.inbound("de1", 443)
	hour := e.clock.Now().UTC().Truncate(time.Hour)
	setNodeConnectedAt(e, "de1", hour.Add(-time.Hour))
	seedImpactHours(e, "de1", "hysteria2", hour, 1, 5)
	e.clock.Advance(hour.Add(20 * time.Minute).Sub(e.clock.Now()))
	e.evaluate()
	alertKey := "users_impacted/de1/hysteria2"
	opened := e.active()[alertKey]
	if opened.ID == "" {
		t.Fatal("users_impacted alert did not open")
	}

	nightHour := hour.Add(10 * time.Hour)
	seedImpactHours(e, "de1", "hysteria2", nightHour, 0, 2)
	e.clock.Advance(nightHour.Add(20 * time.Minute).Sub(e.clock.Now()))
	e.evaluate()
	if got := e.active()[alertKey]; got.ID != "" {
		t.Fatalf("users_impacted alert stayed active below the usual minimum: %+v", got)
	}
	for _, alert := range e.history() {
		if alert.ID == opened.ID {
			if alert.ResolvedAt.IsZero() || alert.Resolution != "cleared" {
				t.Fatalf("users_impacted alert did not resolve as cleared: %+v", alert)
			}
			return
		}
	}
	t.Fatalf("resolved users_impacted alert %q is missing from history", opened.ID)
}

func TestUsersImpactedWaitsAfterNodeReconnect(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider", true)
	e.inbound("de1", 443)
	hour := e.clock.Now().UTC().Truncate(time.Hour)
	seedImpactHours(e, "de1", "hysteria2", hour, 1, 5)

	e.clock.Advance(hour.Add(20 * time.Minute).Sub(e.clock.Now()))
	e.evaluate()
	want(t, e.active())
	e.clock.Advance(time.Minute)
	e.evaluate()
	alertKey := "users_impacted/de1/hysteria2"
	opened := e.active()[alertKey]
	if opened.ID == "" {
		t.Fatal("users_impacted did not open after the node had been connected for 20 minutes")
	}

	e.exec(`UPDATE node SET last_connected_at = ? WHERE id = ?`, e.clock.Now().Unix(), "de1")
	e.evaluate()
	if got := e.active()[alertKey]; got.ID != opened.ID {
		t.Fatalf("users_impacted alert did not hold after the node reconnected: %+v", got)
	}
}

func TestUsersImpactedSkipsRedistributedTraffic(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider", true)
	e.node("nl1", "provider", true)
	e.inbound("de1", 443)
	e.inbound("nl1", 443)
	hour := e.clock.Now().UTC().Truncate(time.Hour)
	setNodeConnectedAt(e, "de1", hour.Add(-time.Hour))
	setNodeConnectedAt(e, "nl1", hour.Add(-time.Hour))
	seedImpactHours(e, "de1", "hysteria2", hour, 0, 10)
	seedImpactHours(e, "nl1", "hysteria2", hour, 10, 10)
	e.clock.Advance(hour.Add(20 * time.Minute).Sub(e.clock.Now()))
	e.evaluate()
	for key := range e.active() {
		if strings.HasPrefix(key, "users_impacted/") {
			t.Fatalf("traffic redistribution opened an alert: %s", key)
		}
	}
}

func TestUsersImpactedIsSuppressedByHeldActiveCheckFailed(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider", true)
	first, second := e.inbound("de1", 443), e.inbound("de1", 8443)
	hour := e.clock.Now().UTC().Truncate(time.Hour)
	setNodeConnectedAt(e, "de1", hour.Add(-time.Hour))
	seedImpactHours(e, "de1", "hysteria2", hour, 5, 5)
	e.pass(first)
	e.pass(second)
	e.fail(first, "timeout")
	e.fail(first, "timeout")
	if _, ok := e.active()["check_failed/de1/"+first]; !ok {
		t.Fatal("CHECK_FAILED did not open")
	}

	e.clock.Advance(hour.Add(40 * time.Minute).Sub(e.clock.Now()))
	setImpactPeak(e, "de1", "hysteria2", hour, 1)
	e.evaluate()
	active := e.active()
	if _, ok := active["check_failed/de1/"+first]; !ok {
		t.Fatal("stale CHECK_FAILED was not held")
	}
	if _, ok := active["users_impacted/de1/hysteria2"]; ok {
		t.Fatal("users_impacted opened while a held CHECK_FAILED explained the protocol")
	}

	sn, err := e.s.snapshot(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := e.st.DoctorResults(e.ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	accepts, err := e.st.DoctorAccepts(e.ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	signals, err := e.st.HealthSignals(e.ctx, e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	portChecks, err := e.st.PortChecks(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	liveRows, err := e.fl.Live(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	d := e.s.derive(e.ctx, e.clock.Now(), sn, indexLiveRows(liveRows), rows, acceptsByNode(accepts), signals, portChecks, nil, mustActiveAlerts(t, e))
	if !d.holdKeys[key{kCheckFailed, "de1", first}] {
		t.Fatal("test did not leave CHECK_FAILED in the held state")
	}
	if _, ok := d.conds[key{kCheckFailed, "de1", first}]; ok {
		t.Fatal("held CHECK_FAILED was also a current condition")
	}
	if _, ok := d.conds[key{kUsersImpacted, "de1", "hysteria2"}]; ok {
		t.Fatal("held CHECK_FAILED did not suppress the gone condition")
	}
}

func TestUsersImpactedIsSupersededWhenProtocolIsDisabled(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider", true)
	inbound := e.inbound("de1", 443)
	hour := e.clock.Now().UTC().Truncate(time.Hour)
	setNodeConnectedAt(e, "de1", hour.Add(-time.Hour))
	seedImpactHours(e, "de1", "hysteria2", hour, 1, 5)
	e.clock.Advance(hour.Add(20 * time.Minute).Sub(e.clock.Now()))
	e.evaluate()
	if _, ok := e.active()["users_impacted/de1/hysteria2"]; !ok {
		t.Fatal("users_impacted did not open")
	}

	e.exec(`UPDATE inbound SET enabled = 0 WHERE id = ?`, inbound)
	e.evaluate()
	if _, ok := e.active()["users_impacted/de1/hysteria2"]; ok {
		t.Fatal("users_impacted stayed open after its protocol was disabled")
	}
	found := false
	for _, alert := range e.history() {
		found = found || (alert.Kind == kUsersImpacted && alert.Resolution == "superseded")
	}
	if !found {
		t.Fatalf("disabled protocol resolution was not superseded: %+v", e.history())
	}
}

func TestUsersImpactedIsSupersededByProtocolChecks(t *testing.T) {
	for _, tc := range []struct {
		name      string
		inbounds  int
		checkFail bool
	}{
		{name: "no traffic", inbounds: 1},
		{name: "check failed", inbounds: 2, checkFail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.node("de1", "provider", true)
			first := e.inbound("de1", 443)
			var second string
			if tc.inbounds == 2 {
				second = e.inbound("de1", 8443)
			}
			hour := e.clock.Now().UTC().Truncate(time.Hour)
			setNodeConnectedAt(e, "de1", hour.Add(-time.Hour))
			seedImpactHours(e, "de1", "hysteria2", hour, 1, 5)
			e.clock.Advance(hour.Add(20 * time.Minute).Sub(e.clock.Now()))
			e.evaluate()
			if _, ok := e.active()["users_impacted/de1/hysteria2"]; !ok {
				t.Fatal("users_impacted did not open before the check failure")
			}
			e.fail(first, "timeout")
			e.fail(first, "timeout")
			if tc.checkFail {
				e.pass(second)
				e.fail(first, "timeout")
				e.fail(first, "timeout")
			}
			active := e.active()
			if _, ok := active["users_impacted/de1/hysteria2"]; ok {
				t.Fatalf("users_impacted stayed open with a node check alert: %+v", active)
			}
			if tc.checkFail {
				if _, ok := active["check_failed/de1/"+first]; !ok {
					t.Fatalf("CHECK_FAILED was not raised: %+v", active)
				}
			} else if _, ok := active["no_traffic/de1/"]; !ok {
				t.Fatalf("NO_TRAFFIC was not raised: %+v", active)
			}
			found := false
			for _, history := range e.history() {
				found = found || (history.Kind == kUsersImpacted && history.Resolution == "superseded")
			}
			if !found {
				t.Fatalf("users_impacted resolution was not superseded: %+v", e.history())
			}
		})
	}
}

func addHealthUser(e *env, name, status string, lastTraffic, fetched, expires time.Time) string {
	e.t.Helper()
	group := must(e.acc.CreateGroup(e.ctx, req(&adminv1.CreateGroupRequest{Name: name + "-group"}))).Msg.Group.Id
	created := must(e.acc.CreateUser(e.ctx, req(&adminv1.CreateUserRequest{Name: name, GroupId: group}))).Msg
	e.appFetch(created) // the app's first fetch makes the device whose last_seen_at the signal reads
	user := created.User
	trafficAt := int64(0)
	if !lastTraffic.IsZero() {
		trafficAt = lastTraffic.Unix()
	}
	var expiresAt any
	if !expires.IsZero() {
		expiresAt = expires.Unix()
	}
	e.exec(`UPDATE user SET status = ?, last_seen_at = ?, expires_at = ? WHERE id = ?`, status, trafficAt, expiresAt, user.Id)
	fetchedAt := int64(0)
	if !fetched.IsZero() {
		fetchedAt = fetched.Unix()
	}
	e.exec(`UPDATE device SET last_seen_at = ? WHERE user_id = ? AND hwid_hash IS NULL`, fetchedAt, user.Id)
	return user.Id
}

func addHealthAWGDevice(e *env, userID, profileID, deviceID string, createdAt, handshakeAt time.Time) {
	e.t.Helper()
	_, err := e.st.Access().AddAWGDevice(e.ctx, store.AWGDeviceAdd{
		Device: store.AccessDevice{ID: deviceID, UserID: userID}, ProfileID: profileID, MaxIdx: 100, Limit: 10,
	}, createdAt, func(idx int) (store.AccessCred, string, error) {
		return store.AccessCred{ID: "crd_" + deviceID, Protocol: "awg", SecretEnc: []byte{1}, DataJSON: "{}"},
			"pub_" + deviceID, nil
	})
	if err != nil {
		e.t.Fatalf("add AWG health device: %v", err)
	}
	if !handshakeAt.IsZero() {
		e.exec(`UPDATE device SET last_seen_at = ? WHERE id = ?`, handshakeAt.Unix(), deviceID)
	}
}

// Plain WireGuard has an alert of its own: the hours of its people are "wg", its servers are of the "awg" plugin like the ones of
// AmneziaWG beside it on the node.
func TestUsersImpactedOfWireGuard(t *testing.T) {
	const alert = "users_impacted/de1/wg"
	start := func(t *testing.T) (e *env, wg, awg string) {
		t.Helper()
		e = newEnv(t)
		e.node("de1", "provider", true)
		e.exec(`UPDATE node SET agent_caps = 'awg/1' WHERE id = 'de1'`)
		wg = e.awgInbound(e.awgProfile("router", `{"version":"wg"}`), "de1")
		awg = e.awgInbound(e.awgProfile("amnezia", `{"port":51821,"subnet4":"10.99.0.0/16"}`), "de1")
		hour := e.clock.Now().UTC().Truncate(time.Hour)
		setNodeConnectedAt(e, "de1", hour.Add(-time.Hour))
		seedImpactHours(e, "de1", "wg", hour, 1, 5)
		seedImpactHours(e, "de1", "awg", hour, 5, 5)
		e.clock.Advance(hour.Add(20 * time.Minute).Sub(e.clock.Now()))
		e.evaluate()
		e.evaluate()
		active := e.active()
		if _, ok := active[alert]; !ok {
			t.Fatalf("no alert for WireGuard: %+v", active)
		}
		if _, ok := active["users_impacted/de1/awg"]; ok {
			t.Fatal("an alert for AmneziaWG, whose people are all there")
		}
		return e, wg, awg
	}
	t.Run("switched off", func(t *testing.T) {
		e, wg, awg := start(t)
		e.exec(`UPDATE inbound SET enabled = 0 WHERE id = ?`, awg)
		e.evaluate()
		if _, ok := e.active()[alert]; !ok {
			t.Fatal("closed with the AmneziaWG server")
		}
		e.exec(`UPDATE inbound SET enabled = 1 - enabled WHERE id IN (?, ?)`, awg, wg)
		e.evaluate()
		if _, ok := e.active()[alert]; ok {
			t.Fatal("open with no WireGuard server left on the node")
		}
	})
	t.Run("explained by the check", func(t *testing.T) {
		e, wg, awg := start(t)
		failing := func(bad, good string) {
			t.Helper()
			for range 4 {
				e.pass(good)
				e.fail(bad, "timeout")
			}
			if _, ok := e.active()["check_failed/de1/"+bad]; !ok {
				t.Fatalf("no check_failed: %+v", e.active())
			}
		}
		failing(awg, wg)
		if _, ok := e.active()[alert]; !ok {
			t.Fatal("closed by the check of the AmneziaWG server")
		}
		failing(wg, awg)
		if _, ok := e.active()[alert]; ok {
			t.Fatal("open beside the failed check of its own server")
		}
	})
}

func seedImpactHours(e *env, nodeID, protocol string, hour time.Time, current, usual int) {
	e.t.Helper()
	seedImpactHistory(e, nodeID, protocol, hour, usual)
	setImpactPeak(e, nodeID, protocol, hour, current)
}

func seedImpactHistory(e *env, nodeID, protocol string, hour time.Time, usual int) {
	e.t.Helper()
	for day := 1; day <= 7; day++ {
		setImpactPeak(e, nodeID, protocol, hour.Add(-time.Duration(day)*24*time.Hour), usual)
	}
}

func setImpactPeak(e *env, nodeID, protocol string, hour time.Time, peak int) {
	e.t.Helper()
	e.exec(`INSERT INTO node_traffic_hour (node_id, protocol, hour_start, peak_users) VALUES (?, ?, ?, ?)
		ON CONFLICT(node_id, protocol, hour_start) DO UPDATE SET peak_users = excluded.peak_users`,
		nodeID, protocol, hour.UTC().Truncate(time.Hour).Unix(), peak)
}

func setNodeConnectedAt(e *env, nodeID string, at time.Time) {
	e.t.Helper()
	e.exec(`UPDATE node SET last_connected_at = ? WHERE id = ?`, at.Unix(), nodeID)
}

func mustActiveAlerts(t *testing.T, e *env) []store.HealthAlert {
	t.Helper()
	active, err := e.st.ActiveAlerts(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	return active
}

func TestWhyVariantWarpPath(t *testing.T) {
	spec := func(port uint16, egress string) *target {
		t := &target{}
		t.spec.Listen.Port, t.spec.Egress, t.spec.Protocol = port, egress, "hysteria2"
		return t
	}
	failing := probed{spec(443, "warp"), cell{last: &Result{ErrorCode: "exit_unreachable"}, streak: 3}}
	direct := probed{spec(8443, "direct"), cell{last: &Result{}, streak: 0}}
	if got := whyVariant(failing, []probed{failing, direct}); got != "warp_path" {
		t.Fatalf("got %s", got)
	}
	if got := whyVariant(failing, []probed{failing}); got != "exit_unreachable" {
		t.Fatalf("no passing direct inbound: %s", got)
	}
	timeout := probed{spec(443, "direct"), cell{last: &Result{ErrorCode: "timeout"}, streak: 3}}
	if got := whyVariant(timeout, []probed{timeout, direct}); got != "udp_blocked" {
		t.Fatalf("got %s", got)
	}
	if got := whyVariant(timeout, []probed{timeout}); got != "timeout" {
		t.Fatalf("got %s", got)
	}
}

// A silence shorter than the blip window is no alert; a longer one opens NODE_DOWN, suppresses the node's other
// alerts without resolving them, and resolves as node_returned when the node is back. A panel that just started
// does not call the silent nodes down while their agents reconnect.
func TestNodeDownAndBlip(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a := e.inbound("de1", 443)
	e.report("de1", false, res("disk_space", dWarn, "journald_vacuum"))
	want(t, e.active(), "doctor_warn/de1/disk_space")
	_ = a

	e.fl.set("de1", liveState{up: false, caps: []string{agentcap.Doctor}})
	e.clock.Advance(5 * time.Minute) // a blip
	e.evaluate()
	want(t, e.active(), "doctor_warn/de1/disk_space")

	e.clock.Advance(6 * time.Minute) // 11 minutes of silence
	e.evaluate()
	got := e.active()
	want(t, got, "doctor_warn/de1/disk_space", "node_down/de1/")
	if nd := got["node_down/de1/"]; nd.Severity != sevCritical || nd.Params["minutes"] == "" {
		t.Fatalf("node_down: %+v", nd)
	}

	e.fl.set("de1", liveState{up: true, caps: []string{agentcap.Doctor}, lastSeen: e.clock.Now()})
	e.evaluate()
	want(t, e.active(), "doctor_warn/de1/disk_space")
	found := false
	for _, h := range e.history() {
		if h.Kind == kNodeDown {
			found = h.Resolution == "node_returned"
		}
	}
	if !found {
		t.Fatalf("history: %+v", e.history())
	}
}

func TestNodeDownWaitsForTheStartGrace(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.StartGrace = 5 * time.Minute })
	e.node("de1", "hetzner", false)
	old := e.clock.Now().Add(-time.Hour).Unix() // long silent before the panel started
	e.exec(`UPDATE node SET last_seen_at = ?, last_connected_at = ?`, old, old)
	e.fl.set("de1", liveState{lastSeen: time.Unix(old, 0)})
	e.evaluate()
	want(t, e.active())
	e.clock.Advance(6 * time.Minute)
	e.evaluate()
	want(t, e.active(), "node_down/de1/")
}

func TestHostBlipIsAResolvedHistoryRecord(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	now := e.clock.Now()
	e.s.NodeReturned(e.ctx, "de1", now.Add(-4*time.Minute), now)
	want(t, e.active())
	h := e.history()
	if len(h) != 1 || h[0].Kind != kHostBlip || h[0].Severity != sevInfo || h[0].Resolution != "node_returned" || h[0].Params["minutes"] != "4" ||
		!h[0].FirstSeen.Equal(now.Add(-4*time.Minute)) {
		t.Fatalf("history: %+v", h)
	}
	if n, _ := e.s.AlertCounts(e.ctx); n != 0 {
		t.Fatal("a blip record was counted in the badge")
	}
}

// Doctor rows become alerts as the report says (debounce is the agent's), WARN -> FAIL supersedes, the next OK
// resolves, and a resolve right after ApplyFix is "fix_applied".
func TestDoctorAlerts(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)

	e.report("de1", false, res("disk_space", dWarn, "journald_vacuum", "used_pct", "85"), res("resolver", dOK, ""), res("ipv6", dSkip, ""))
	got := e.active()
	want(t, got, "doctor_warn/de1/disk_space")
	al := got["doctor_warn/de1/disk_space"]
	if al.Severity != sevWarning || al.WhyKey != "health.doctor.disk_space.why" || al.Params["used_pct"] != "85" || al.Params["fix_id"] != "journald_vacuum" ||
		al.TitleKey != "health.alert.doctor_warn.title" || al.Subject != "disk_space" {
		t.Fatalf("alert: %+v", al)
	}

	e.report("de1", true, res("disk_space", dFail, "journald_vacuum", "used_pct", "95")) // a partial report merges
	got = e.active()
	want(t, got, "doctor_fail/de1/disk_space")
	if got["doctor_fail/de1/disk_space"].Severity != sevCritical {
		t.Fatal("FAIL is not critical")
	}
	if h := e.history(); len(h) != 1 || h[0].Kind != kDoctorWarn || h[0].Resolution != "superseded" {
		t.Fatalf("history: %+v", h)
	}

	// the admin applies the fix, then the re-check is OK
	e.s.fixMu.Lock()
	e.s.recentFix["de1/journald_vacuum"] = e.clock.Now()
	e.s.fixMu.Unlock()
	e.report("de1", true, res("disk_space", dOK, ""))
	want(t, e.active())
	if h := e.history(); h[0].Kind != kDoctorFail || h[0].Resolution != "fix_applied" {
		t.Fatalf("history: %+v", h)
	}
	if rows, _ := e.st.DoctorResults(e.ctx, "de1"); len(rows) != 3 {
		t.Fatalf("the partial report dropped the other checks: %d rows", len(rows))
	}

	// not after a fix: cleared
	e.report("de1", true, res("resolver", dFail, ""))
	e.report("de1", true, res("resolver", dOK, ""))
	if h := e.history(); h[0].Kind != kDoctorFail || h[0].Subject != "resolver" || h[0].Resolution != "cleared" {
		t.Fatalf("history: %+v", h)
	}
}

func TestCertExpiryFromDoctorNeverDuplicatesAsDoctorAlert(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	e.report("de1", false, res("cert_expiry", dWarn, "", "days_left", "9"))
	want(t, e.active(), "cert_expiry/de1/cert")
	e.report("de1", false, res("cert_expiry", dFail, "", "days_left", "2", "inbound_id", "inb_x"))
	got := e.active()
	want(t, got, "cert_expiry/de1/inb_x")
	if got["cert_expiry/de1/inb_x"].Severity != sevCritical {
		t.Fatal("a failing certificate is critical")
	}
}

// reality_target (doctor Ш5): a broken target is a doctor alert like any other, worded by the hint; a report of an agent
// that does not have the check yet has no such row and raises nothing, and drops what an older report of a newer agent
// raised, exactly as for every other check.
func TestRealityTargetFromDoctor(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	e.report("de1", false, res("disk_space", dOK, ""), res("resolver", dOK, "")) // an older agent: no such check
	want(t, e.active())

	e.report("de1", false, res("disk_space", dOK, ""), withCode(res("reality_target", dFail, "", "hint", "no_mlkem", "inbound_id", "inb_x", "target", "a.example.com:443", "server_name", "a.example.com"), "reality_target.no_mlkem"))
	got := e.active()
	want(t, got, "doctor_fail/de1/reality_target")
	al := got["doctor_fail/de1/reality_target"]
	if al.Severity != sevCritical || al.WhyKey != "health.doctor.reality_target.why.no_mlkem" || al.Params["target"] != "a.example.com:443" || al.Params["detail_code"] != "reality_target.no_mlkem" {
		t.Fatalf("alert: %+v", al)
	}

	e.report("de1", false, res("reality_target", dWarn, "", "hint", "expiring", "days_left", "4"))
	got = e.active()
	want(t, got, "doctor_warn/de1/reality_target")
	if got["doctor_warn/de1/reality_target"].WhyKey != "health.doctor.reality_target.why.expiring" || got["doctor_warn/de1/reality_target"].Severity != sevWarning {
		t.Fatalf("alert: %+v", got["doctor_warn/de1/reality_target"])
	}

	e.report("de1", false, res("disk_space", dOK, "")) // the full report of an agent without the check replaces the rows
	want(t, e.active())
}

// While the backup servers answer there is nothing for the owner to do; a resolver that does not answer is a different matter.
func TestNodeResolverOnTheBackupServersIsInfo(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	e.report("de1", false, withCode(res("node_resolver", dWarn, ""), "node_resolver.fallback"))
	if al := e.active()["doctor_warn/de1/node_resolver"]; al.Severity != sevInfo {
		t.Fatalf("fallback: %+v", al)
	}
	e.report("de1", false, withCode(res("node_resolver", dFail, ""), "node_resolver.down"))
	if al := e.active()["doctor_fail/de1/node_resolver"]; al.Severity <= sevInfo {
		t.Fatalf("down: %+v", al)
	}
}

func TestKernelHeadersIsInfoWithoutAmneziaWG(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	e.report("de1", false, res("kernel_headers", dWarn, ""))
	if al := e.active()["doctor_warn/de1/kernel_headers"]; al.Severity != sevInfo {
		t.Fatalf("kernel_headers: %+v", al)
	}
	if n, _ := e.s.AlertCounts(e.ctx); n != 0 {
		t.Fatalf("an INFO alert is in the badge: %d", n)
	}
}

func TestUnitGenerationSeverityTracksGuardAndTunUse(t *testing.T) {
	for _, tc := range []struct {
		name string
		gen  string
		more []*agentv1.DoctorResult
		want int
	}{
		{name: "generation one misses crash guard", gen: "1", want: sevWarning},
		{name: "generation two without userspace tunnels", gen: "2", want: sevInfo},
		{name: "generation two with userspace awg", gen: "2", more: []*agentv1.DoctorResult{res("awg_backend", dOK, "", "backend", "userspace")}, want: sevWarning},
		{name: "generation two with userspace warp", gen: "2", more: []*agentv1.DoctorResult{res("warp_path", dOK, "", "backend", "userspace")}, want: sevWarning},
		{name: "generation two with a tun failure", gen: "2", more: []*agentv1.DoctorResult{res("awg_backend", dFail, "", "hint", "unit_outdated")}, want: sevWarning},
		{name: "current generation with userspace awg", gen: "3", more: []*agentv1.DoctorResult{res("awg_backend", dOK, "", "backend", "userspace")}, want: sevInfo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.node("de1", "hetzner", true)
			rows := append([]*agentv1.DoctorResult{res("unit_generation", dWarn, "refresh_unit", "unit_gen", tc.gen)}, tc.more...)
			e.report("de1", false, rows...)
			al := e.active()["doctor_warn/de1/unit_generation"]
			if al.Severity != tc.want {
				t.Fatalf("severity = %d, want %d (alert %+v)", al.Severity, tc.want, al)
			}
		})
	}
}

func TestDoctorFixIdsAreTheKnownOnes(t *testing.T) {
	e := newEnv(t)
	e.node("node_test", "test-provider", true)
	e.report("node_test", false, res("disk_space", dWarn, "rm_rf_slash"), res("resolver", dWarn, "set_resolver"), res("ipv6", dOK, "set_resolver"), res("warp_path", dFail, "reconnect_warp"), res("unit_generation", dWarn, "refresh_unit"), res("awg_backend", dWarn, "allow_forwarding"))
	rows, _ := e.st.DoctorResults(e.ctx, "node_test")
	fixes := map[string]string{}
	for _, r := range rows {
		fixes[r.CheckID] = r.FixID
	}
	if fixes["disk_space"] != "" || fixes["resolver"] != "set_resolver" || fixes["ipv6"] != "" || fixes["warp_path"] != "reconnect_warp" || fixes["unit_generation"] != "refresh_unit" || fixes["awg_backend"] != "allow_forwarding" {
		t.Fatalf("fix ids: %v", fixes)
	}
}

// A stale report says nothing about the present: its alerts stay as they are and no new ones open from it.
func TestStaleDoctorReportHoldsItsAlerts(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	e.report("de1", false, res("disk_space", dWarn, ""))
	e.clock.Advance(30 * time.Minute)
	e.evaluate()
	want(t, e.active(), "doctor_warn/de1/disk_space")
	if _, _, _, fail := e.s.NodeHealth("de1"); fail != "" {
		t.Fatal("stale doctor state reaches the node status")
	}
	e.report("de1", false, res("disk_space", dOK, "")) // a fresh report decides again
	want(t, e.active())
}

func TestStateDriftFollowsTheFleet(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	e.fl.set("de1", liveState{up: true, caps: []string{agentcap.Doctor}, drift: true})
	e.evaluate()
	want(t, e.active(), "state_drift/de1/")
	e.fl.set("de1", liveState{up: true, caps: []string{agentcap.Doctor}})
	e.evaluate()
	want(t, e.active())
}

// edgeLease is the D1 lease the Cloudflare edition takes for the evaluator pass (app.EdgeRoundLease), on the test's store.
func edgeLease(e func() *env) func(context.Context, string, time.Duration) bool {
	return func(ctx context.Context, name string, ttl time.Duration) bool {
		taken, err := e().st.TakeLease(ctx, name, store.NewID("lease_"), ttl, time.Now())
		return err == nil && taken
	}
}

// Two edge isolates on one store, both ticking while the first is inside its pass: the lease lets only the first reconcile,
// so the transition is announced once. Without the lease the second pass opens the alert and the first, resuming with the
// alerts it read before, opens it again.
func TestEdgeEvaluatorPassesOfTwoIsolatesAnnounceATransitionOnce(t *testing.T) {
	var e *env
	var opened, resolved atomic.Int32
	edge := func(c *Config) {
		c.Edge = true
		c.RoundLease = edgeLease(func() *env { return e })
		c.OnTransition = func(tr Transition) {
			if tr.Alert.Kind != kDoctorFail {
				return
			}
			if tr.Resolved {
				resolved.Add(1)
			} else {
				opened.Add(1)
			}
		}
	}
	e = newEnv(t, edge)
	a, b := e.s, e.sibling(edge)
	e.node("de1", "provider", true)

	var gate atomic.Pointer[evalGate]
	a.AddConditionSource(func(context.Context) []ExtCond { // the first isolate stops inside its pass, after it read the alerts
		if g := gate.Load(); g != nil {
			g.once.Do(func() { close(g.entered) })
			<-g.release
		}
		return nil
	})
	overlap := func(wantOpened, wantResolved int32) {
		t.Helper()
		g := &evalGate{entered: make(chan struct{}), release: make(chan struct{})}
		gate.Store(g)
		defer gate.Store(nil)
		e.exec(`UPDATE job_lease SET expires_at = 0 WHERE name = 'health-eval'`)
		ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
		defer cancel()
		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			a.EvaluateOnce(ctx)
		}()
		select {
		case <-g.entered:
		case <-time.After(10 * time.Second):
			g.finish()
			t.Fatal("the first pass never started")
		}
		// the same isolate's next tick must not wait for the pass that is still running
		again := make(chan struct{})
		go func() {
			defer close(again)
			a.EvaluateOnce(ctx)
		}()
		select {
		case <-again:
		case <-time.After(5 * time.Second):
			g.finish()
			t.Fatal("a second tick of the same isolate waits for the running pass")
		}
		b.EvaluateOnce(ctx)
		g.finish()
		<-firstDone
		if got := opened.Load(); got != wantOpened {
			t.Fatalf("doctor fail opened %d times, want %d", got, wantOpened)
		}
		if got := resolved.Load(); got != wantResolved {
			t.Fatalf("doctor fail resolved %d times, want %d", got, wantResolved)
		}
	}

	e.s.DoctorReport(e.ctx, "de1", &agentv1.DoctorReport{Results: []*agentv1.DoctorResult{res("disk_space", dFail, "journald_vacuum")}})
	overlap(1, 0)
	want(t, e.active(), "doctor_fail/de1/disk_space")
	if summary := b.NodeHealthSummaries(e.ctx)["de1"]; summary.DoctorFail != "disk_space" {
		t.Fatalf("node health summary read by the other isolate = %+v, want doctor_fail=disk_space", summary)
	}

	e.s.DoctorReport(e.ctx, "de1", &agentv1.DoctorReport{Results: []*agentv1.DoctorResult{res("disk_space", dOK, "")}})
	overlap(1, 1)
	want(t, e.active())
}

// evalGate stops a pass inside the evaluator until release is closed.
type evalGate struct {
	once        sync.Once
	entered     chan struct{}
	release     chan struct{}
	releaseOnce sync.Once
}

func (g *evalGate) finish() { g.releaseOnce.Do(func() { close(g.release) }) }

// The row the admin isolate reads holds only what there is to report: a node without a verdict has no entry, so connects and
// disconnects of healthy nodes do not rewrite the row.
func TestEdgeNodeSummaryOmitsNodesWithNothingToReport(t *testing.T) {
	var e *env
	e = newEnv(t, func(c *Config) {
		c.Edge = true
		c.RoundLease = edgeLease(func() *env { return e })
	})
	e.node("quiet", "provider", true)
	e.node("sick", "provider", true)
	e.s.DoctorReport(e.ctx, "sick", &agentv1.DoctorReport{Results: []*agentv1.DoctorResult{res("disk_space", dFail, "journald_vacuum")}})
	ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	defer cancel()
	e.s.EvaluateOnce(ctx)
	raw, err := e.st.Setting(e.ctx, nodeHealthSummarySetting)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"sick":{"no_traffic":false,"failed":0,"total":0,"doctor_fail":"disk_space"}}`; raw != want {
		t.Fatalf("stored summary = %s, want %s", raw, want)
	}
}

func TestRetiredNodeResolvesItsAlerts(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	e.report("de1", false, res("disk_space", dWarn, ""))
	e.exec(`UPDATE node SET state = 'retired', retired_at = 1 WHERE id = 'de1'`)
	e.evaluate()
	want(t, e.active())
	if h := e.history(); len(h) != 1 || h[0].Resolution != "node_retired" {
		t.Fatalf("history: %+v", h)
	}
}

// A muted alert still resolves; the badge leaves it out while it is muted and takes it back after.
func TestMuteHidesFromBadgeNotFromResolving(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	e.report("de1", false, res("disk_space", dFail, ""), res("resolver", dWarn, ""))
	if n, c := e.s.AlertCounts(e.ctx); n != 2 || c != 1 {
		t.Fatalf("badge %d/%d", n, c)
	}
	id := e.active()["doctor_fail/de1/disk_space"].ID
	if _, err := e.st.MuteAlert(e.ctx, id, e.clock.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, c := e.s.AlertCounts(e.ctx); n != 1 || c != 0 {
		t.Fatalf("badge while muted %d/%d", n, c)
	}
	e.evaluate() // evaluation goes on, the mute stays
	if al := e.active()["doctor_fail/de1/disk_space"]; al.MutedUntil.IsZero() {
		t.Fatal("mute lost")
	}
	e.clock.Advance(2 * time.Hour)
	e.report("de1", false, res("disk_space", dFail, ""), res("resolver", dWarn, ""))
	if n, _ := e.s.AlertCounts(e.ctx); n != 2 {
		t.Fatalf("badge after the mute ended: %d", n)
	}
	e.report("de1", false, res("disk_space", dOK, ""), res("resolver", dWarn, ""))
	var resolved bool
	for _, h := range e.history() {
		resolved = resolved || (h.ID == id && h.Resolution == "cleared")
	}
	if !resolved {
		t.Fatal("a muted alert did not resolve")
	}
}

// When most probed inbounds fail on nodes of three providers the panel's own network is suspect: one fleet
// alert, no per-node alerts, no NO_TRAFFIC status; it resolves when rounds pass again.
func TestBlindPanelGuard(t *testing.T) {
	e := newEnv(t)
	var ins []string
	for _, n := range []struct{ id, provider string }{{"n1", "hetzner"}, {"n2", "hostera"}, {"n3", "hosterb"}, {"n4", "hetzner"}} {
		e.node(n.id, n.provider, true)
		ins = append(ins, e.inbound(n.id, 443))
	}
	for _, in := range ins {
		e.fail(in, "timeout")
	}
	for _, in := range ins {
		e.fail(in, "timeout")
	}
	got := e.active()
	want(t, got, "check_failed//panel_egress")
	if got["check_failed//panel_egress"].WhyKey != "health.alert.check_failed.why.panel_egress" {
		t.Fatalf("guard alert: %+v", got)
	}
	if nt, _, _, _ := e.s.NodeHealth("n1"); nt {
		t.Fatal("NO_TRAFFIC status while the panel is blind")
	}
	for _, in := range ins {
		e.pass(in)
	}
	want(t, e.active())
}

func TestGuardNeedsThreeProviders(t *testing.T) {
	e := newEnv(t)
	var ins []string
	for _, n := range []struct{ id, provider string }{{"n1", "hetzner"}, {"n2", "hetzner"}, {"n3", "hostera"}} {
		e.node(n.id, n.provider, true)
		ins = append(ins, e.inbound(n.id, 443))
	}
	for range 2 {
		for _, in := range ins {
			e.fail(in, "timeout")
		}
	}
	got := e.active()
	want(t, got, "check_failed//probe_path")
}

func TestCorrelatedFreshFailuresUseFleetAlertUntilStreakFour(t *testing.T) {
	e := newEnv(t)
	e.node("node-a", "provider-a", true)
	e.node("node-b", "provider-b", true)
	e.exec(`UPDATE node SET name = ? WHERE id = ?`, "alpha", "node-a")
	e.exec(`UPDATE node SET name = ? WHERE id = ?`, "beta", "node-b")
	a, b := e.inbound("node-a", 443), e.inbound("node-b", 443)

	e.fail(a, "timeout")
	e.fail(b, "timeout")
	got := e.active()
	want(t, got, "check_failed//probe_path")
	probePath := got["check_failed//probe_path"]
	if probePath.Severity != sevWarning || probePath.WhyKey != "health.alert.check_failed.why.probe_path" ||
		probePath.Params["nodes"] != "alpha, beta" || probePath.Params["providers"] != "2" ||
		probePath.Params["failed"] != "2" || probePath.Params["total"] != "2" {
		t.Fatalf("probe path alert: %+v", probePath)
	}

	e.fail(a, "timeout")
	e.fail(b, "timeout")
	want(t, e.active(), "check_failed//probe_path")

	for range 2 {
		e.fail(a, "timeout")
		e.fail(b, "timeout")
	}
	got = e.active()
	want(t, got, "no_traffic/node-a/", "no_traffic/node-b/")
	for _, alert := range e.history() {
		if alert.ID == probePath.ID {
			if alert.Resolution != "cleared" {
				t.Fatalf("probe path resolution = %q, want cleared", alert.Resolution)
			}
			return
		}
	}
	t.Fatal("resolved probe path alert is missing from history")
}

func TestCorrelatedProbeAlertCapsNodeNames(t *testing.T) {
	e := newEnv(t)
	var ins []string
	for _, n := range []struct{ id, provider string }{
		{"node-1", "provider-a"}, {"node-2", "provider-b"}, {"node-3", "provider-a"}, {"node-4", "provider-b"},
		{"node-5", "provider-a"}, {"node-6", "provider-b"}, {"node-7", "provider-a"},
	} {
		e.node(n.id, n.provider, true)
		ins = append(ins, e.inbound(n.id, 443))
	}
	for _, in := range ins {
		e.fail(in, "timeout")
	}

	got := e.active()
	want(t, got, "check_failed//probe_path")
	if nodes := got["check_failed//probe_path"].Params["nodes"]; nodes != "node-1, node-2, node-3, node-4, node-5, +2" {
		t.Fatalf("nodes = %q", nodes)
	}
}

func TestCorrelatedFreshFailuresHoldAnOpenNodeAlert(t *testing.T) {
	e := newEnv(t)
	e.node("node-a", "provider-a", true)
	a, aPass := e.inbound("node-a", 443), e.inbound("node-a", 8443)
	e.node("node-b", "provider-b", true)
	b, bPass := e.inbound("node-b", 443), e.inbound("node-b", 8443)
	e.pass(aPass)
	e.pass(bPass)

	e.fail(a, "timeout")
	e.fail(a, "timeout")
	nodeAlert := e.active()["check_failed/node-a/"+a]
	if nodeAlert.ID == "" {
		t.Fatal("per-node check_failed alert did not open before correlation")
	}

	e.fail(b, "timeout")
	got := e.active()
	want(t, got, "check_failed/node-a/"+a, "check_failed//probe_path")
	if held := got["check_failed/node-a/"+a]; held.ID != nodeAlert.ID || !held.LastSeen.Equal(nodeAlert.LastSeen) || held.WhyKey != nodeAlert.WhyKey {
		t.Fatalf("existing per-node alert changed during correlation: before %+v, after %+v", nodeAlert, held)
	}
}

func TestCorrelatedFreshFailuresOnOneProviderStayPerNode(t *testing.T) {
	e := newEnv(t)
	e.node("node-a", "provider-a", true)
	aPass, a := e.inbound("node-a", 443), e.inbound("node-a", 8443)
	e.node("node-b", "provider-a", true)
	b, bPass := e.inbound("node-b", 443), e.inbound("node-b", 8443)
	e.pass(aPass)
	e.pass(bPass)

	for range 2 {
		e.fail(a, "timeout")
		e.fail(b, "timeout")
	}
	got := e.active()
	want(t, got, "check_failed/node-a/"+a, "check_failed/node-b/"+b)
	for _, key := range []string{"check_failed/node-a/" + a, "check_failed/node-b/" + b} {
		if got[key].WhyKey != "health.alert.check_failed.why.udp_blocked" {
			t.Fatalf("%s why = %q, want udp_blocked", key, got[key].WhyKey)
		}
	}
}

// The agent's own view of a certificate is the fallback for agents without a doctor.
func TestPanelViewOfCertificates(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a := e.inbound("de1", 443)
	e.exec(`UPDATE inbound SET cert_not_after = ? WHERE id = ?`, e.clock.Now().Add(10*24*time.Hour).Unix(), a)
	e.evaluate()
	got := e.active()
	want(t, got, "cert_expiry/de1/"+a)
	if al := got["cert_expiry/de1/"+a]; al.Severity != sevWarning || al.Params["days_left"] != "10" {
		t.Fatalf("10 days: %+v", al)
	}
	e.exec(`UPDATE inbound SET cert_not_after = ? WHERE id = ?`, e.clock.Now().Add(-time.Hour).Unix(), a)
	e.evaluate()
	if al := e.active()["cert_expiry/de1/"+a]; al.Severity != sevCritical || al.WhyKey != "health.alert.cert_expiry.why.expired" {
		t.Fatalf("expired: %+v", al)
	}
	// with a doctor report that covers certificates, the doctor is the only source
	e.report("de1", false, res("cert_expiry", dOK, ""))
	want(t, e.active())
}

func TestTransitionHook(t *testing.T) {
	var seen []Transition
	e := newEnv(t, func(c *Config) { c.OnTransition = func(tr Transition) { seen = append(seen, tr) } })
	e.node("de1", "hetzner", true)
	e.report("de1", false, res("disk_space", dWarn, ""))
	e.report("de1", false, res("disk_space", dOK, ""))
	if len(seen) != 2 || seen[0].Resolved || !seen[1].Resolved || seen[1].Alert.Resolution != "cleared" {
		t.Fatalf("transitions: %+v", seen)
	}
}

func TestReportsAreCleanedAndBounded(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	long := make([]byte, 600)
	for i := range long {
		long[i] = 'x'
	}
	r := res("disk_space", dWarn, "")
	r.Detail = string(long)
	r.Params["k"] = string(long)
	bad := []*agentv1.DoctorResult{res("Bad Id!", dWarn, ""), {Id: "ok_one", Status: 9}}
	all := append([]*agentv1.DoctorResult{r}, bad...)
	e.s.DoctorReport(e.ctx, "de1", &agentv1.DoctorReport{Results: all})
	rows, _ := e.st.DoctorResults(e.ctx, "de1")
	if len(rows) != 1 || len(rows[0].Detail) > 256 || len(rows[0].Params["k"]) > 256 || rows[0].TitleKey != "doctor.disk_space.title" {
		t.Fatalf("rows: %+v", rows)
	}
	// a report that says it did not run changes nothing
	e.s.DoctorReport(e.ctx, "de1", &agentv1.DoctorReport{Error: "busy", Results: []*agentv1.DoctorResult{res("ipv6", dFail, "")}})
	if rows, _ := e.st.DoctorResults(e.ctx, "de1"); len(rows) != 1 {
		t.Fatalf("busy report stored: %+v", rows)
	}
}

// A result from before the node was away is not an answer of now: its alert stays until a fresh round decides, and
// no alert opens from it.
func TestStaleCheckResultsHoldTheirAlerts(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a, b := e.inbound("de1", 443), e.inbound("de1", 8443)
	e.pass(b)
	e.fail(a, "tls")
	e.fail(a, "tls")
	want(t, e.active(), "check_failed/de1/"+a)

	e.clock.Advance(20 * time.Minute) // nobody probed for a while (the node was away)
	e.evaluate()
	want(t, e.active(), "check_failed/de1/"+a)
	if nt, _, _, _ := e.s.NodeHealth("de1"); nt {
		t.Fatal("stale results feed the node status")
	}
	e.pass(a)
	e.pass(b)
	want(t, e.active())
}

// Alerts that opened before the whole picture was visible (the first inbounds to fail twice) are superseded by the
// fleet alert once most probed inbounds on three providers fail.
func TestGuardSupersedesEarlierNodeAlerts(t *testing.T) {
	e := newEnv(t)
	var ins []string
	for _, n := range []struct{ id, provider string }{{"n1", "hetzner"}, {"n2", "hostera"}, {"n3", "hosterb"}} {
		e.node(n.id, n.provider, true)
		ins = append(ins, e.inbound(n.id, 443))
	}
	e.fail(ins[0], "timeout")
	e.fail(ins[0], "timeout")
	want(t, e.active(), "no_traffic/n1/")
	e.fail(ins[1], "timeout")
	e.fail(ins[2], "timeout")
	want(t, e.active(), "check_failed//panel_egress")
	var superseded bool
	for _, h := range e.history() {
		superseded = superseded || (h.Kind == kNoTraffic && h.NodeID == "n1" && h.Resolution == "superseded")
	}
	if !superseded {
		t.Fatalf("history: %+v", e.history())
	}
}

// The doctor list is shown in the order of agent.proto CHECK IDS, the L3 checks included; an id the panel does not
// know yet goes after them.
func TestDoctorRowsFollowTheCheckIDOrder(t *testing.T) {
	ids := []string{"reality_target", "warp_path", "aa_new", "awg_backend", "kernel_headers", "disk_space"}
	rows := make([]store.DoctorRow, len(ids))
	for i, id := range ids {
		rows[i].CheckID = id
	}
	sortDoctor(rows)
	var got []string
	for _, r := range rows {
		got = append(got, r.CheckID)
	}
	if want := "disk_space kernel_headers awg_backend warp_path reality_target aa_new"; strings.Join(got, " ") != want {
		t.Fatalf("order %v, want %s", got, want)
	}
}

func TestPortLossyAlertOpensForBadLatestInboundVerdict(t *testing.T) {
	for _, tc := range []struct {
		verdict string
		got     uint32
	}{{"lossy", 143}, {"broken", 100}} {
		t.Run(tc.verdict, func(t *testing.T) {
			e := newEnv(t)
			e.node("de1", "provider-a", true)
			inbound := e.inbound("de1", 8443)
			node, err := e.st.Node(e.ctx, "de1")
			if err != nil {
				t.Fatal(err)
			}
			check := store.PortCheck{NodeID: node.ID, Address: node.Address, Port: 8443, Sent: 150, Got: tc.got,
				Verdict: tc.verdict, Sender: "panel", CheckedAt: e.clock.Now()}
			if err := e.st.PutPortChecks(e.ctx, []store.PortCheck{check}); err != nil {
				t.Fatal(err)
			}
			e.evaluate()

			alert, ok := e.active()["port_lossy/de1/"+inbound]
			if !ok || alert.Severity != sevWarning || alert.WhyKey != "health.alert.port_lossy.why" ||
				alert.Params["profile"] == "" || alert.Params["port"] != "8443" || alert.Params["sent"] != "150" ||
				alert.Params["got"] != strconv.FormatUint(uint64(tc.got), 10) || alert.Params["sender"] != "panel" ||
				alert.Params["checked_unix"] != strconv.FormatInt(check.CheckedAt.Unix(), 10) {
				t.Fatalf("port_lossy alert = %+v, found %v", alert, ok)
			}
		})
	}
}

func TestPortLossyAlertUsesLatestProtocolProbeForTheInbound(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		probeAge  time.Duration
		wantAlert bool
	}{
		{name: "passed after port check", status: int(cOK), probeAge: time.Minute},
		{name: "failed after port check", status: int(cFail), probeAge: time.Minute, wantAlert: true},
		{name: "passed shortly before port check", status: int(cOK), probeAge: -5 * time.Minute},
		{name: "passed long before port check", status: int(cOK), probeAge: -30 * time.Minute, wantAlert: true},
		{name: "no stored result", wantAlert: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.node("de1", "provider-a", true)
			inbound := e.inbound("de1", 8443)
			node, err := e.st.Node(e.ctx, "de1")
			if err != nil {
				t.Fatal(err)
			}
			checkedAt := e.clock.Now()
			check := store.PortCheck{NodeID: node.ID, Address: node.Address, Port: 8443, Sent: 150, Got: 104,
				Verdict: "broken", Sender: "panel", CheckedAt: checkedAt}
			if err := e.st.PutPortChecks(e.ctx, []store.PortCheck{check}); err != nil {
				t.Fatal(err)
			}
			if tc.status != 0 {
				if err := e.st.InsertSample(e.ctx, store.CheckSample{InboundID: inbound, At: checkedAt.Add(tc.probeAge), Status: tc.status}); err != nil {
					t.Fatal(err)
				}
			}
			e.evaluate()
			_, got := e.active()["port_lossy/de1/"+inbound]
			if got != tc.wantAlert {
				t.Fatalf("port_lossy present = %v, want %v", got, tc.wantAlert)
			}
		})
	}
}

func TestPortLossyAlertUsesEnabledInboundCurrentPorts(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider-a", true)
	disabled := e.inbound("de1", 8443)
	e.exec(`UPDATE inbound SET enabled = 0 WHERE id = ?`, disabled)
	e.inbound("de1", 443)
	node, err := e.st.Node(e.ctx, "de1")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.PutPortChecks(e.ctx, []store.PortCheck{
		{NodeID: node.ID, Address: node.Address, Port: 8443, Sent: 150, Got: 100, Verdict: "broken", Sender: "panel", CheckedAt: e.clock.Now()},
		{NodeID: node.ID, Address: node.Address, Port: 2053, Sent: 150, Got: 100, Verdict: "broken", Sender: "panel", CheckedAt: e.clock.Now()},
	}); err != nil {
		t.Fatal(err)
	}
	e.evaluate()
	for key := range e.active() {
		if strings.HasPrefix(key, "port_lossy/") {
			t.Fatalf("unexpected alert for a disabled inbound or unused port: %s", key)
		}
	}
}

func TestPortLossyAlertResolvesOnCleanRecheckDespiteStickyBadAt(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider-a", true)
	inbound := e.inbound("de1", 8443)
	node, err := e.st.Node(e.ctx, "de1")
	if err != nil {
		t.Fatal(err)
	}
	bad := store.PortCheck{NodeID: node.ID, Address: node.Address, Port: 8443, Sent: 150, Got: 100,
		Verdict: "broken", Sender: "panel", CheckedAt: e.clock.Now()}
	if err := e.st.PutPortChecks(e.ctx, []store.PortCheck{bad}); err != nil {
		t.Fatal(err)
	}
	e.evaluate()
	want(t, e.active(), "port_lossy/de1/"+inbound)

	e.clock.Advance(time.Minute)
	clean := bad
	clean.Got, clean.Verdict, clean.CheckedAt = 150, "ok", e.clock.Now()
	if err := e.st.PutPortChecks(e.ctx, []store.PortCheck{clean}); err != nil {
		t.Fatal(err)
	}
	checks, err := e.st.PortChecks(e.ctx, node.ID)
	if err != nil || len(checks) != 1 || !checks[0].Bad(e.clock.Now()) {
		t.Fatalf("clean check lost sticky bad_at: %+v, %v", checks, err)
	}
	e.evaluate()
	want(t, e.active())
	if history := e.history(); len(history) != 1 || history[0].Kind != "port_lossy" || history[0].Resolution != "cleared" {
		t.Fatalf("port_lossy history = %+v", history)
	}
}

func TestPortLossyAlertResolvesWhenInboundMovesPorts(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider-a", true)
	inbound := e.inbound("de1", 8443)
	node, err := e.st.Node(e.ctx, "de1")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.PutPortChecks(e.ctx, []store.PortCheck{{NodeID: node.ID, Address: node.Address, Port: 8443,
		Sent: 150, Got: 100, Verdict: "broken", Sender: "panel", CheckedAt: e.clock.Now()}}); err != nil {
		t.Fatal(err)
	}
	e.evaluate()
	want(t, e.active(), "port_lossy/de1/"+inbound)
	e.exec(`UPDATE inbound SET port_override = 2053 WHERE id = ?`, inbound)
	e.s.invalidateSnapshot()
	e.evaluate()
	want(t, e.active())
	if history := e.history(); len(history) != 1 || history[0].Resolution != "cleared" {
		t.Fatalf("port move history = %+v", history)
	}
}

func TestPortLossyAlertResolvesAndReopensWhenNewPortIsAlsoBad(t *testing.T) {
	var transitions []Transition
	e := newEnv(t, func(cfg *Config) {
		cfg.OnTransition = func(transition Transition) { transitions = append(transitions, transition) }
	})
	e.node("de1", "provider-a", true)
	inbound := e.inbound("de1", 8443)
	node, err := e.st.Node(e.ctx, "de1")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.PutPortChecks(e.ctx, []store.PortCheck{
		{NodeID: node.ID, Address: node.Address, Port: 8443, Sent: 150, Got: 100, Verdict: "broken", Sender: "panel", CheckedAt: e.clock.Now()},
		{NodeID: node.ID, Address: node.Address, Port: 2053, Sent: 150, Got: 100, Verdict: "broken", Sender: "panel", CheckedAt: e.clock.Now()},
	}); err != nil {
		t.Fatal(err)
	}
	e.evaluate()
	transitions = nil
	e.exec(`UPDATE inbound SET port_override = 2053 WHERE id = ?`, inbound)
	e.s.invalidateSnapshot()
	e.evaluate()
	if len(transitions) != 2 || !transitions[0].Resolved || transitions[1].Resolved {
		t.Fatalf("port move transitions = %+v", transitions)
	}
	if alert := e.active()["port_lossy/de1/"+inbound]; alert.Params["port"] != "2053" {
		t.Fatalf("active port_lossy alert after move = %+v", alert)
	}
}

func TestPortLossyAlertResolvesWhenNodeIsRetired(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider-a", true)
	inbound := e.inbound("de1", 8443)
	node, err := e.st.Node(e.ctx, "de1")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.PutPortChecks(e.ctx, []store.PortCheck{{NodeID: node.ID, Address: node.Address, Port: 8443,
		Sent: 150, Got: 100, Verdict: "broken", Sender: "panel", CheckedAt: e.clock.Now()}}); err != nil {
		t.Fatal(err)
	}
	e.evaluate()
	want(t, e.active(), "port_lossy/de1/"+inbound)
	e.exec(`UPDATE node SET state = 'retired', retired_at = ? WHERE id = ?`, e.clock.Now().Unix(), node.ID)
	e.s.invalidateSnapshot()
	e.evaluate()
	want(t, e.active())
	if history := e.history(); len(history) != 1 || history[0].Resolution != "node_retired" {
		t.Fatalf("retirement history = %+v", history)
	}
}

func TestPortLossyAlertResolvesWhenInboundIsDisabledOrRemoved(t *testing.T) {
	for _, remove := range []bool{false, true} {
		name := "disabled"
		if remove {
			name = "removed"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.node("de1", "provider-a", true)
			inbound := e.inbound("de1", 8443)
			node, err := e.st.Node(e.ctx, "de1")
			if err != nil {
				t.Fatal(err)
			}
			if err := e.st.PutPortChecks(e.ctx, []store.PortCheck{{NodeID: node.ID, Address: node.Address, Port: 8443,
				Sent: 150, Got: 100, Verdict: "broken", Sender: "panel", CheckedAt: e.clock.Now()}}); err != nil {
				t.Fatal(err)
			}
			e.evaluate()
			want(t, e.active(), "port_lossy/de1/"+inbound)
			if remove {
				e.exec(`DELETE FROM inbound WHERE id = ?`, inbound)
			} else {
				e.exec(`UPDATE inbound SET enabled = 0 WHERE id = ?`, inbound)
			}
			e.s.invalidateSnapshot()
			e.evaluate()
			want(t, e.active())
			if history := e.history(); len(history) != 1 || history[0].Resolution != "cleared" {
				t.Fatalf("%s history = %+v", name, history)
			}
		})
	}
}

func TestPortLossyAlertCanCoexistWithClientEyeFailure(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "provider-a", true)
	inbound := e.inbound("de1", 8443)
	other := e.inbound("de1", 443)
	e.pass(other)
	node, err := e.st.Node(e.ctx, "de1")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.PutPortChecks(e.ctx, []store.PortCheck{{NodeID: node.ID, Address: node.Address, Port: 8443,
		Sent: 150, Got: 100, Verdict: "broken", Sender: "panel", CheckedAt: e.clock.Now()}}); err != nil {
		t.Fatal(err)
	}
	e.fail(inbound, "timeout")
	e.fail(inbound, "timeout")
	want(t, e.active(), "check_failed/de1/"+inbound, "port_lossy/de1/"+inbound)
}

func TestPortLossyAlertExplainsConfirmedRun(t *testing.T) {
	e := newEnv(t)
	e.node("alice", "provider-a", true)
	e.node("bob", "provider-b", true)
	e.node("nl1", "provider-c", true)
	inbound := e.inbound("nl1", 8443)
	node, err := e.st.Node(e.ctx, "nl1")
	if err != nil {
		t.Fatal(err)
	}
	check := store.PortCheck{NodeID: node.ID, Address: node.Address, Port: 8443, Sent: 150, Got: 140,
		Verdict: "lossy", Sender: "alice", SenderVerdict: "lossy", ConfirmSender: "bob", ConfirmSent: 150,
		ConfirmGot: 150, ConfirmVerdict: "ok", CheckedAt: e.clock.Now()}
	if err := e.st.PutPortChecks(e.ctx, []store.PortCheck{check}); err != nil {
		t.Fatal(err)
	}
	e.evaluate()
	alert, ok := e.active()["port_lossy/nl1/"+inbound]
	if !ok || alert.WhyKey != "health.alert.port_lossy.why.confirmed" || alert.Params["confirm_sender"] != "bob" ||
		alert.Params["confirm_got"] != "150" || alert.Params["confirm_sent"] != "150" {
		t.Fatalf("confirmed port alert = %+v, found=%v", alert, ok)
	}
}

func TestPathLossyAlertOpensAndResolvesFromItsStoredRow(t *testing.T) {
	for _, tc := range []struct {
		name string
		gone bool
	}{
		{name: "row removed", gone: true},
		{name: "older than 30 hours"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.node("minsk1", "provider-a", true)
			e.node("nl1", "provider-b", true)
			e.node("de1", "provider-c", true)
			senderID, targetID, otherID := "minsk1", "nl1", "de1"
			e.exec(`UPDATE node SET country_code = 'BY' WHERE id = ?`, senderID)
			e.exec(`UPDATE node SET country_code = 'NL' WHERE id = ?`, targetID)
			e.exec(`UPDATE node SET country_code = 'DE' WHERE id = ?`, otherID)
			checked := e.clock.Now()
			loss := store.UDPPathLoss{SenderID: senderID, TargetID: targetID, Ports: "2053, 2083", Sent: 150, Got: 118,
				OtherSenderID: otherID, OtherGot: 150, CheckedAt: checked}
			if err := e.st.UpdateUDPPathLosses(e.ctx, targetID, []string{senderID, otherID}, []store.UDPPathLoss{loss}); err != nil {
				t.Fatal(err)
			}
			e.evaluate()
			alert, ok := e.active()["path_lossy/"+senderID+"/"+targetID]
			if !ok || alert.Severity != sevWarning || alert.TitleKey != "health.alert.path_lossy.title" ||
				alert.WhyKey != "health.alert.path_lossy.why" || alert.Params["node"] != "minsk1" || alert.Params["target"] != "nl1" ||
				alert.Params["target_id"] != targetID || alert.Params["ports"] != "2053, 2083" || alert.Params["region"] != "cis" ||
				alert.Params["other_region"] != "other" {
				t.Fatalf("path-loss alert = %+v, found=%v", alert, ok)
			}
			response, err := (rpc{e.s}).ListAlerts(e.ctx, req(&adminv1.ListAlertsRequest{}))
			var pathAlert *adminv1.Alert
			if err == nil {
				for _, candidate := range response.Msg.Active {
					if candidate.GetKind() == adminv1.AlertKind_ALERT_KIND_PATH_LOSSY {
						pathAlert = candidate
						break
					}
				}
			}
			if err != nil || pathAlert == nil || strings.Join(pathAlert.GetActions(), ",") != "open_node,mute" {
				t.Fatalf("path-loss alert actions = %+v, %v", response, err)
			}
			if tc.gone {
				if err := e.st.UpdateUDPPathLosses(e.ctx, targetID, []string{senderID, otherID}, nil); err != nil {
					t.Fatal(err)
				}
			} else {
				loss.CheckedAt = e.clock.Now().Add(-31 * time.Hour)
				if err := e.st.UpdateUDPPathLosses(e.ctx, targetID, []string{senderID, otherID}, []store.UDPPathLoss{loss}); err != nil {
					t.Fatal(err)
				}
			}
			e.evaluate()
			if _, ok := e.active()["path_lossy/"+senderID+"/"+targetID]; ok {
				t.Fatal("path-loss alert stayed open after its row was removed or aged out")
			}
			if history := e.history(); len(history) == 0 || history[0].Resolution != "cleared" {
				t.Fatalf("path-loss alert history = %+v", history)
			}
		})
	}
}

// A profile the node could not start (state failed) is not probed, but its open check_failed alert must not end as
// "cleared": that reads as a recovery in Telegram and on the Events tab while the profile does not run.
func TestFailedInboundKeepsItsAlertOpen(t *testing.T) {
	var seen []Transition
	e := newEnv(t, func(c *Config) { c.OnTransition = func(tr Transition) { seen = append(seen, tr) } })
	e.node("de1", "hetzner", true)
	a := e.inbound("de1", 443)
	b := e.inbound("de1", 8443)
	e.pass(a)
	e.fail(b, "timeout")
	e.fail(b, "timeout")
	want(t, e.active(), "check_failed/de1/"+b)

	e.exec(`UPDATE inbound SET state = 'failed', last_error = 'listen udp :8443: bind: address already in use' WHERE id = ?`, b)
	e.evaluate()

	got, ok := e.active()["check_failed/de1/"+b]
	if !ok {
		t.Fatalf("the profile does not run, yet its alert ended: %v", alertKeys(e.active()))
	}
	if got.WhyKey != "health.alert.check_failed.why.not_started" || got.Params["error_detail"] != "listen udp :8443: bind: address already in use" || got.Params["port"] != "8443" {
		t.Errorf("alert says %q %v", got.WhyKey, got.Params)
	}
	if got.Severity != sevWarning {
		t.Errorf("severity %d: another profile of its protocol runs, want warning", got.Severity)
	}
	if last := seen[len(seen)-1]; last.Resolved {
		t.Errorf("last transition is a resolution (%q)", last.Alert.Resolution)
	}
	for _, ev := range e.events("de1") {
		if ev.Code == "check_recovered" {
			t.Errorf("the Events tab says the check recovered: %+v", ev)
		}
	}
}

// A profile that fails straight after a reboot was never probed failing: it still raises an alert, a critical one
// when it is the node's only profile of its protocol.
func TestFailedInboundNeverProbedRaisesAnAlert(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a := e.inbound("de1", 443)
	e.pass(a)
	e.exec(`UPDATE inbound SET state = 'failed', last_error = 'bind: address already in use' WHERE id = ?`, a)
	e.evaluate()
	got := e.active()
	want(t, got, "check_failed/de1/"+a)
	if got["check_failed/de1/"+a].Severity != sevCritical {
		t.Errorf("severity %d, want critical", got["check_failed/de1/"+a].Severity)
	}
}

// A WARP-exit profile that does not start while the doctor already says the node's WARP is dead is the same news.
func TestFailedWarpInboundIsLeftToTheDoctorWarpAlert(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	e.inbound("de1", 443)
	w := e.warpInbound("de1", 2053)
	e.report("de1", false, res("warp_path", dFail, ""))
	e.exec(`UPDATE inbound SET state = 'failed', last_error = 'warp is down' WHERE id = ?`, w)
	e.evaluate()
	want(t, e.active(), "doctor_fail/de1/warp_path")
}

// report puts the node's "failing" list of its statistics in front of the evaluator.
func (e *env) failing(node string, l liveState) {
	e.t.Helper()
	l.up, l.caps = true, []string{agentcap.Doctor}
	e.fl.set(node, l)
	e.evaluate()
}

// An inbound that stops while it runs keeps state active: only the statistics say so. It raises the same alert as one that
// did not start, after a minute.
func TestInboundStoppedWhileItRanRaisesNotStartedAfterAMinute(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a, b := e.inbound("de1", 443), e.inbound("de1", 8443)
	e.pass(a)
	e.pass(b)
	now := e.clock.Now().Unix()
	down := func(ago int64) liveState {
		return liveState{failing: []store.InboundFailing{{ID: a, Since: now - ago, Detail: "bind: address already in use"}}}
	}

	e.failing("de1", down(59))
	want(t, e.active())
	e.failing("de1", down(60))
	want(t, e.active(), "check_failed/de1/"+a)
	got := e.active()["check_failed/de1/"+a]
	if got.WhyKey != whyNotStarted || got.Params["error_detail"] != "bind: address already in use" || got.Params["port"] != "443" || got.Severity != sevWarning {
		t.Errorf("alert %q %v severity %d", got.WhyKey, got.Params, got.Severity)
	}
	// failing checks do not rewrite it
	e.fail(a, "timeout")
	e.fail(a, "timeout")
	if why := e.active()["check_failed/de1/"+a].WhyKey; why != whyNotStarted {
		t.Errorf("a probe round rewrote the alert: %q", why)
	}
	// running again, but not for a minute yet: it stays
	e.failing("de1", liveState{failing: []store.InboundFailing{{ID: a, Since: now - 60, Up: e.clock.Now().Unix()}}})
	want(t, e.active(), "check_failed/de1/"+a)
	// a session that has just connected knows nothing of it
	e.pass(a)
	e.failing("de1", liveState{unheard: true})
	want(t, e.active(), "check_failed/de1/"+a)
	e.failing("de1", liveState{})
	want(t, e.active())
}

func TestInboundStoppedForLessThanAMinuteKeepsItsCheckAlert(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a, b := e.inbound("de1", 443), e.inbound("de1", 8443)
	e.pass(b)
	e.fail(a, "tls")
	e.fail(a, "tls")
	want(t, e.active(), "check_failed/de1/"+a)
	e.failing("de1", liveState{failing: []store.InboundFailing{{ID: a, Since: e.clock.Now().Unix()}}})
	e.pass(a)
	if got := e.active()["check_failed/de1/"+a]; got.WhyKey != "health.alert.check_failed.why.tls" {
		t.Errorf("the open alert was judged within the minute: %+v", e.active())
	}
}

// The people of a node are told of its NO_TRAFFIC only: a server that stopped while it ran counts for it as any failing one.
func TestStoppedInboundCountsForNoTraffic(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a := e.inbound("de1", 443)
	e.pass(a)
	since := e.clock.Now().Unix()
	down := func(ago int64) liveState {
		return liveState{failing: []store.InboundFailing{{ID: a, Since: since - ago, Detail: "bind"}}}
	}
	e.failing("de1", down(0))
	e.fail(a, "timeout")
	e.fail(a, "timeout")
	want(t, e.active(), "no_traffic/de1/")
	e.failing("de1", down(60))
	want(t, e.active(), "no_traffic/de1/", "check_failed/de1/"+a)
	e.failing("de1", liveState{})
	e.pass(a)
	want(t, e.active())
}

// Another node reaches the UDP port of a server that is down: its packets are counted before any program reads them. The check
// excuses a server that runs, so the node has no traffic only when every one of its servers is down, for a minute.
func TestCleanPortCheckDoesNotExcuseAStoppedInbound(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	e.node("nl1", "ovh", true)
	a, b := e.inbound("de1", 443), e.inbound("de1", 8443)
	start := e.clock.Now().Unix()
	for range 2 {
		e.fail(a, "timeout")
		e.fail(b, "timeout")
		e.putPortCheck("de1", 443, "ok", "nl1")
		e.putPortCheck("de1", 8443, "ok", "nl1")
	}
	stopped := func(up, ago int64, ids ...string) {
		var l liveState
		for _, id := range ids {
			f := store.InboundFailing{ID: id, Since: start - ago, Detail: "bind"}
			if up > 0 {
				f.Up = up
			}
			l.failing = append(l.failing, f)
		}
		e.failing("de1", l)
	}
	keyA, keyB, none := "check_failed/de1/"+a, "check_failed/de1/"+b, "no_traffic/de1/"
	want(t, e.active(), keyA, keyB)
	stopped(0, 60, a) // the other one serves people
	want(t, e.active(), keyA, keyB)
	stopped(0, 0, a, b) // within the minute
	want(t, e.active(), keyA, keyB)
	stopped(0, 60, a, b)
	want(t, e.active(), keyA, keyB, none)
	stopped(start, 60, a, b) // both run again, for less than a minute; the checks still fail
	want(t, e.active(), keyA, keyB, none)
	e.failing("de1", liveState{unheard: true}) // a session that has just connected knows nothing of it
	want(t, e.active(), keyA, keyB, none)
	e.failing("de1", liveState{})
	want(t, e.active(), keyA, keyB)
}

// A failed check from before the server started again does not open the node's alert, nor ends it.
func TestFailedCheckFromBeforeTheStartIsOld(t *testing.T) {
	for _, open := range []bool{false, true} {
		e := newEnv(t)
		e.node("de1", "hetzner", true)
		a := e.inbound("de1", 443)
		if !open { // the stored failure keeps the checks out until the statistics end it
			e.exec(`UPDATE inbound SET state = 'failed' WHERE id = ?`, a)
			e.evaluate()
		}
		e.fail(a, "tls_handshake")
		e.fail(a, "tls_handshake")
		if !open {
			e.exec(`UPDATE inbound SET state = 'active' WHERE id = ?`, a)
		}
		now := e.clock.Now().Unix()
		e.failing("de1", liveState{failing: []store.InboundFailing{{ID: a, Since: now - 90, Up: now + 1}}})
		if _, ok := e.active()["no_traffic/de1/"]; ok != open {
			t.Fatalf("open before %v: open now %v", open, ok)
		}
	}
}

// Two servers were down and run again: the first one that passes its check ends the alert, the other need not be asked.
func TestOnePassingServerEndsNoTrafficBeforeTheOtherIsAsked(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a, b := e.inbound("de1", 443), e.inbound("de1", 8443)
	for range 2 {
		e.fail(a, "tls_handshake")
		e.fail(b, "tls_handshake")
	}
	now := e.clock.Now().Unix()
	e.failing("de1", liveState{failing: []store.InboundFailing{{ID: a, Since: now - 90, Up: now + 1}, {ID: b, Since: now - 90, Up: now + 1}}})
	if _, ok := e.active()["no_traffic/de1/"]; !ok {
		t.Fatal("no server has been asked since it started: the alert is held")
	}
	e.clock.Advance(2 * time.Second)
	e.pass(a)
	if _, ok := e.active()["no_traffic/de1/"]; ok {
		t.Fatal("a passes its check: the node has traffic")
	}
}

func TestInboundThatRunsAgainOpensNothing(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a := e.inbound("de1", 443)
	e.pass(a)
	now := e.clock.Now().Unix()
	e.failing("de1", liveState{failing: []store.InboundFailing{{ID: a, Since: now - 90, Up: now - 40}}})
	want(t, e.active())
}

func TestStoppedInboundLeftAloneWhenSwitchedOffOrWarpIsDead(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	off := e.inbound("de1", 443)
	w := e.warpInbound("de1", 2053)
	e.report("de1", false, res("warp_path", dFail, ""))
	e.exec(`UPDATE inbound SET enabled = 0 WHERE id = ?`, off)
	since := e.clock.Now().Unix() - 60
	e.failing("de1", liveState{failing: []store.InboundFailing{{ID: off, Since: since}, {ID: w, Since: since}, {ID: "inb_not_a_row", Since: since}}})
	want(t, e.active(), "doctor_fail/de1/warp_path")
}

func alertKeys(m map[string]store.HealthAlert) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// A node that keeps dropping (or whose agent keeps restarting) is never down for long enough to alert, and each blip is
// a quiet history record: three of them in an hour are one warning.
func TestFlappingNodeRaisesAWarning(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	e.node("nl1", "provider-b", true)
	blip := func(node, code string, ago time.Duration) {
		t.Helper()
		if err := e.st.InsertEvent(e.ctx, store.EventRow{Time: e.clock.Now().Add(-ago), Severity: 1, Code: code, Source: "panel", NodeID: node}); err != nil {
			t.Fatal(err)
		}
	}
	blip("de1", "node_blip", 50*time.Minute)
	blip("de1", "agent_restarted", 30*time.Minute)
	blip("nl1", "node_blip", 5*time.Minute)
	e.evaluate()
	want(t, e.active())

	blip("de1", "node_blip", 2*time.Minute)
	e.evaluate()
	got := e.active()
	want(t, got, "host_blip/de1/flapping")
	a := got["host_blip/de1/flapping"]
	if a.Severity != sevWarning || a.WhyKey != "health.alert.host_blip.why.flapping" || a.Params["count"] != "3" {
		t.Errorf("alert %+v", a)
	}

	e.clock.Advance(15 * time.Minute) // the first blip leaves the hour
	e.evaluate()
	want(t, e.active())
}

// The panel's own network goes away: every node of several providers is silent at the same moment, yet they keep
// serving people. That is one panel-side alert, not a NODE_DOWN on each node.
func TestPanelOutageIsOneAlertNotNodeDownEverywhere(t *testing.T) {
	e := newEnv(t)
	ids := []string{"n1", "n2", "n3", "n4"}
	for i, id := range ids {
		e.node(id, "provider-"+string(rune('a'+i)), true)
		e.inbound(id, 443)
	}
	silent := e.clock.Now()
	for _, id := range ids {
		e.fl.set(id, liveState{up: false, caps: []string{agentcap.Doctor}, lastSeen: silent})
	}
	e.clock.Advance(11 * time.Minute)
	e.evaluate()
	got := e.active()
	want(t, got, "node_down//panel_link")
	a := got["node_down//panel_link"]
	if a.Severity != sevCritical || a.WhyKey != "health.alert.node_down.why.panel_link" || a.Params["nodes"] != "4" || a.Params["total"] != "4" {
		t.Errorf("alert %+v", a)
	}

	// the link is back: the panel alert ends, no node was ever reported down
	for _, id := range ids {
		e.fl.set(id, liveState{up: true, caps: []string{agentcap.Doctor}, lastSeen: e.clock.Now()})
	}
	e.evaluate()
	want(t, e.active())
}

// A few nodes silent, or nodes of fewer than three providers, are still each their own NODE_DOWN.
func TestSilentNodesStayNodeDownWhenTheyAreNotMostOfTheFleet(t *testing.T) {
	e := newEnv(t)
	ids := []string{"n1", "n2", "n3", "n4", "n5"}
	for i, id := range ids {
		e.node(id, "provider-"+string(rune('a'+i)), true)
	}
	silent := e.clock.Now()
	for _, id := range ids[:3] { // 3 providers, but 3 of 5 nodes
		e.fl.set(id, liveState{up: false, caps: []string{agentcap.Doctor}, lastSeen: silent})
	}
	e.clock.Advance(11 * time.Minute)
	e.evaluate()
	want(t, e.active(), "node_down/n1/", "node_down/n2/", "node_down/n3/")
}

// One inbound of a node stops producing rounds while the node stays connected (every round is skipped by the dialer: an
// AWG or VLESS client config the probe cannot build, an unreadable probe credential). Its old result goes stale. That is
// its own question: it must not turn the node's other, passing inbound into a NO_TRAFFIC and must not freeze that
// inbound's alert once it passes.
func TestOneStaleInboundDoesNotFreezeTheNodesAlerts(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a, b := e.inbound("de1", 443), e.inbound("de1", 8443)
	e.pass(b)                         // b's last round; from now on its rounds are skipped
	e.clock.Advance(12 * time.Minute) // b's result is now older than 2*interval+1m
	e.fail(a, "tls")
	e.fail(a, "tls")
	got := e.active()
	if _, open := got["no_traffic/de1/"]; open {
		t.Errorf("b was last seen passing and is not judged: the node is not NO_TRAFFIC (%v)", alertKeys(got))
	}
	want(t, got, "check_failed/de1/"+a)
	for i := 0; i < 5; i++ {
		e.clock.Advance(time.Minute)
		e.pass(a)
	}
	if len(e.active()) != 0 {
		t.Errorf("a passed 5 rounds in a row, alerts still open: %v (held by b's stale result)", alertKeys(e.active()))
	}
}

// The stale inbound holds its own alert and the node's NO_TRAFFIC, and nothing else of the node.
func TestStaleInboundHoldsOnlyItsOwnAlerts(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	a, b := e.inbound("de1", 443), e.inbound("de1", 8443)
	e.fail(a, "tls")
	e.fail(a, "tls")
	e.fail(b, "tls")
	e.fail(b, "tls")
	want(t, e.active(), "no_traffic/de1/")
	e.clock.Advance(12 * time.Minute) // both results are stale now
	e.evaluate()
	want(t, e.active(), "no_traffic/de1/") // held, not resolved by silence
}

// After an agent start the first doctor report comes while cpu_softirq has too few samples and says SKIP (cannot judge
// yet). That must not end the WARN it raised before: the full report replaces the rows and the alert would resolve as
// "cleared", then re-open ten minutes later. Other SKIPs (the check does not apply) still clear it.
func TestDoctorSkipThatCannotJudgeYetKeepsTheAlert(t *testing.T) {
	for _, tc := range []struct {
		code string
		keep bool
	}{
		{"cpu_softirq.collecting", true},
		{"cpu_steal.collecting", true},
		{"dstate_tasks.interrupted", true},
		{"node_resolver.pending", true},
		{"skip.timeout", true},
		{"skip.internal", true},
		{"cpu_softirq.not_applicable", false},
		{"ipv6.disabled", false},
		{"node_resolver.off", false},
	} {
		t.Run(tc.code, func(t *testing.T) {
			check, _, _ := strings.Cut(tc.code, ".")
			if check == "skip" || check == "ipv6" || check == "dstate_tasks" {
				check = "cpu_softirq"
			}
			e := newEnv(t)
			e.node("de1", "hetzner", true)
			e.report("de1", false, res(check, dWarn, "", "softirq_pct", "62"), res("disk_space", dOK, ""))
			want(t, e.active(), "doctor_warn/de1/"+check)
			e.report("de1", false, withCode(res(check, dSkip, ""), tc.code), res("disk_space", dOK, ""))
			if _, open := e.active()["doctor_warn/de1/"+check]; open != tc.keep {
				t.Errorf("skip %q: alert open = %v, want %v", tc.code, open, tc.keep)
			}
		})
	}
}

// A held doctor FAIL is held the same way.
func TestDoctorSkipThatCannotJudgeYetKeepsAFail(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	e.report("de1", false, res("dstate_tasks", dFail, "", "hint", "qxl_ttm"))
	want(t, e.active(), "doctor_fail/de1/dstate_tasks")
	e.report("de1", false, withCode(res("dstate_tasks", dSkip, ""), "dstate_tasks.interrupted"))
	want(t, e.active(), "doctor_fail/de1/dstate_tasks")
}

// A muted alert that resolves and re-opens within the hour keeps its mute on the same row; the transition carries it, which
// is how the notifier knows not to announce the re-open.
func TestMutedAlertReopensWithItsMute(t *testing.T) {
	var seen []Transition
	e := newEnv(t, func(c *Config) { c.OnTransition = func(tr Transition) { seen = append(seen, tr) } })
	e.node("de1", "hetzner", true)
	a := e.inbound("de1", 443)
	b := e.inbound("de1", 8443)
	e.pass(a)
	e.fail(b, "timeout")
	e.fail(b, "timeout")
	al := e.active()["check_failed/de1/"+b]
	if _, err := e.st.MuteAlert(e.ctx, al.ID, e.clock.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	e.pass(b) // resolves
	e.fail(b, "timeout")
	e.fail(b, "timeout") // re-opens within the hour
	last := seen[len(seen)-1]
	if last.Resolved || !last.Alert.MutedUntil.After(e.clock.Now()) {
		t.Fatalf("expected a re-open that carries the mute, got %+v", last)
	}
}

// A closed alert stays closed while its condition holds: no new alert, no transition, no event. After the problem has gone
// for longer than the re-open window and comes back, it alerts again.
func TestDismissedAlertStaysClosedUntilTheProblemStops(t *testing.T) {
	var seen []Transition
	e := newEnv(t, func(c *Config) { c.OnTransition = func(tr Transition) { seen = append(seen, tr) } })
	e.node("de1", "hetzner", true)
	a := e.inbound("de1", 443)
	b := e.inbound("de1", 8443)
	e.pass(a)
	e.fail(b, "timeout")
	e.fail(b, "timeout")
	al := e.active()["check_failed/de1/"+b]
	if al.ID == "" {
		t.Fatal("no alert opened")
	}
	if _, err := e.st.DismissAlert(e.ctx, al.ID, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	seen = nil
	events := len(e.events("de1"))
	for range 4 {
		e.clock.Advance(10 * time.Minute)
		e.fail(b, "timeout")
	}
	want(t, e.active())
	if len(seen) != 0 || len(e.events("de1")) != events {
		t.Fatalf("a closed alert announced: transitions=%+v events=%d (was %d)", seen, len(e.events("de1")), events)
	}
	if h := e.history(); len(h) != 1 || h[0].ID != al.ID || h[0].Resolution != "dismissed" {
		t.Fatalf("history = %+v", h)
	}
	// the problem stops, and returns after more than the re-open window
	e.pass(b)
	e.clock.Advance(2 * time.Hour)
	e.fail(b, "timeout")
	e.fail(b, "timeout")
	now := e.active()["check_failed/de1/"+b]
	if now.ID == "" || now.ID == al.ID {
		t.Fatalf("no new alert after the problem returned: %+v", now)
	}
	if len(seen) == 0 || seen[len(seen)-1].Resolved {
		t.Fatalf("the new alert was not announced: %+v", seen)
	}
}

// A node_down alert says how busy the node was when it went silent, and keeps those numbers while the silence goes on.
func TestNodeDownAlertCarriesTheTrafficOfItsOpening(t *testing.T) {
	e := newEnv(t)
	e.node("node-a", "provider", false)
	now := e.clock.Now()
	stale := now.Add(-2 * time.Hour)
	e.exec(`UPDATE node SET last_seen_at = ?, last_connected_at = ? WHERE id = 'node-a'`, stale.Unix(), stale.Unix())
	e.fl.set("node-a", liveState{lastSeen: stale})
	hour := now.Truncate(time.Hour).Unix()
	e.exec(`INSERT INTO node_traffic_hour (node_id, protocol, hour_start, bytes_up, bytes_down) VALUES
		('node-a', 'vless', ?, 100, 200), ('node-a', 'vless', ?, 1000, 2000), ('node-a', 'vless', ?, 10000, 20000)`,
		hour-3*3600, hour-30*3600, hour-200*3600)

	e.evaluate()
	got := e.active()["node_down/node-a/"]
	if got.Kind != kNodeDown || got.Params[paramTraffic24h] != "300" || got.Params[paramTraffic7d] != "3300" {
		t.Fatalf("node_down alert params = %v, want traffic_24h_bytes 300 and traffic_7d_bytes 3300", got.Params)
	}

	// hours pass and more traffic is recorded: the alert keeps the numbers of its opening
	e.clock.Advance(30 * time.Hour)
	e.exec(`INSERT INTO node_traffic_hour (node_id, protocol, hour_start, bytes_up, bytes_down) VALUES ('node-a', 'vless', ?, 50, 50)`, hour+3600)
	e.evaluate()
	got = e.active()["node_down/node-a/"]
	if got.Params[paramTraffic24h] != "300" || got.Params[paramTraffic7d] != "3300" {
		t.Fatalf("node_down alert params after 30 hours = %v, want the numbers of its opening", got.Params)
	}
}

// Only the alerts that say a node is silent or cut off from a country get the numbers; an alert of another kind, and one
// that no node owns (the panel's own link), do not.
func TestTrafficVolumeIsOnlyForTheNodeAlertsItNames(t *testing.T) {
	e := newEnv(t)
	e.node("node-a", "provider", false)
	hour := e.clock.Now().Truncate(time.Hour).Unix()
	e.exec(`INSERT INTO node_traffic_hour (node_id, protocol, hour_start, bytes_up, bytes_down) VALUES ('node-a', 'vless', ?, 7, 8)`, hour)
	d := &derived{conds: map[key]cond{}}
	for _, k := range []key{{kCountryBlocked, "node-a", ""}, {kCountryBlocked, "node-a", "partial"}, {kCheckFailed, "node-a", "inb"}, {kNodeDown, "", panelLinkSubject}} {
		d.conds[k] = cond{key: k, params: map[string]string{"node": "de1"}}
	}
	e.s.withTrafficVolume(e.ctx, e.clock.Now(), d, nil)
	for k, c := range d.conds {
		has := c.params[paramTraffic24h] == "15" && c.params[paramTraffic7d] == "15"
		if want := k.kind == kCountryBlocked; has != want || c.params["node"] != "de1" {
			t.Errorf("%v: params %v, traffic numbers wanted %v", k, c.params, want)
		}
	}
}

// putPortCheck stores the latest UDP delivery check of a node port as of the test clock.
func (e *env) putPortCheck(node string, port uint16, verdict, sender string) {
	e.t.Helper()
	got := uint32(150)
	if verdict != "ok" {
		got = 100
	}
	check := store.PortCheck{NodeID: node, Address: node + ".example.com", Port: port, Sent: 150, Got: got, Verdict: verdict, Sender: sender, CheckedAt: e.clock.Now()}
	if err := e.st.PutPortChecks(e.ctx, []store.PortCheck{check}); err != nil {
		e.t.Fatal(err)
	}
}

// A UDP timeout is the panel's own path when a clean delivery check from another node reached the port after the series
// of failures began; an older, lossy or panel-sent check says nothing, and the old diagnosis stays.
func TestUDPTimeoutIsThePanelsPathWhenAnotherNodeReachesThePort(t *testing.T) {
	for _, tc := range []struct {
		name         string
		before       bool // the check is taken before the first failed round
		verdict, who string
		why          string
		severity     int
	}{
		{"clean check from another node after the series began", false, "ok", "nl1", "panel_udp_path", sevWarning},
		{"clean check older than the series", true, "ok", "nl1", "udp_blocked", sevCritical},
		{"lossy check after the series began", false, "lossy", "nl1", "udp_blocked", sevCritical},
		{"clean check sent by the panel", false, "ok", "panel", "udp_blocked", sevCritical},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.node("de1", "hetzner", true)
			e.node("nl1", "ovh", true)
			a, v := e.inbound("de1", 8443), e.vlessInbound("de1", 443) // a is the only hy2 inbound of the node
			e.pass(a)
			e.pass(v)
			if tc.before {
				e.putPortCheck("de1", 8443, tc.verdict, tc.who)
			}
			e.clock.Advance(time.Minute)
			e.fail(a, "timeout")
			if !tc.before {
				e.putPortCheck("de1", 8443, tc.verdict, tc.who)
			}
			e.fail(a, "timeout")
			// a lossy check also opens its own port_lossy alert; only check_failed is judged here
			al, ok := e.active()["check_failed/de1/"+a]
			if !ok || al.WhyKey != "health.alert.check_failed.why."+tc.why || al.Severity != tc.severity {
				t.Fatalf("alert (found %v): why %s severity %d, want %s %d", ok, al.WhyKey, al.Severity, tc.why, tc.severity)
			}
		})
	}
}

// Every UDP profile of a node timing out is no_traffic and udp_all_blocked until other nodes' clean checks reach all
// of its ports: then it is one warning per profile about the panel's path, and the node is not "without traffic".
func TestAllUDPTimeoutsWithCleanPortChecksAreThePanelsPath(t *testing.T) {
	for _, bothClean := range []bool{true, false} {
		e := newEnv(t)
		e.node("de1", "hetzner", true)
		e.node("nl1", "ovh", true)
		a, b := e.inbound("de1", 443), e.inbound("de1", 8443)
		e.fail(a, "timeout")
		e.fail(b, "timeout")
		e.putPortCheck("de1", 443, "ok", "nl1")
		if bothClean {
			e.putPortCheck("de1", 8443, "ok", "nl1")
		} else {
			e.putPortCheck("de1", 8443, "lossy", "nl1")
		}
		e.fail(a, "timeout")
		e.fail(b, "timeout")
		got := e.active()
		if !bothClean {
			if nt := got["no_traffic/de1/"]; nt.WhyKey != "health.alert.no_traffic.why.udp_all_blocked" || nt.Severity != sevCritical {
				t.Fatalf("one port without a clean check: %+v", nt)
			}
			continue
		}
		want(t, got, "check_failed/de1/"+a, "check_failed/de1/"+b)
		for _, in := range []string{a, b} {
			if al := got["check_failed/de1/"+in]; al.WhyKey != "health.alert.check_failed.why.panel_udp_path" || al.Severity != sevWarning {
				t.Fatalf("%s: %+v", in, al)
			}
		}
		if noTraffic, _, _, _ := e.s.NodeHealth("de1"); noTraffic {
			t.Fatal("node marked without traffic")
		}
	}
}

// A series of UDP timeouts without a fresh clean check asks for one delivery check of the node, at most once an hour.
func TestUDPTimeoutsAskForOneDeliveryCheckAnHour(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "hetzner", true)
	calls := make(chan string, 10)
	e.s.cfg.CheckPortsUDP = func(_ context.Context, node string, _ []uint16) ([]store.PortCheck, string, string) {
		calls <- node
		return nil, "", ""
	}
	a := e.inbound("de1", 8443)
	e.fail(a, "timeout")
	select {
	case node := <-calls:
		t.Fatalf("asked for a check after one failed round: %s", node)
	case <-time.After(50 * time.Millisecond):
	}
	e.fail(a, "timeout")
	select {
	case node := <-calls:
		if node != "de1" {
			t.Fatalf("check of %s", node)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no delivery check was asked for")
	}
	e.fail(a, "timeout")
	e.fail(a, "timeout")
	select {
	case node := <-calls:
		t.Fatalf("second check inside the hour: %s", node)
	case <-time.After(100 * time.Millisecond):
	}
	e.clock.Advance(61 * time.Minute)
	e.fail(a, "timeout")
	select {
	case <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("no delivery check an hour later")
	}
}
