package subs_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/panel/userapp"
)

// The app channel in sync: "events=1; notify=on|off; lang=ru" in X-Mistgate-Caps. A client that did not announce events has the
// same body and ETag as before; one that did gets "events" and a stable ETag, and the panel writes only what is new.

type eventsEnv struct {
	*syncEnv
	user, key, tok string
	device         string
	writes         func() int
}

func newEventsEnv(t *testing.T) *eventsEnv {
	t.Helper()
	e := newSyncEnvWith(t, func(c *subs.Config, st *store.Store) {
		c.ClientEvents = func(ctx context.Context, dev store.AccessDevice, now time.Time, n access.ClientNotify) ([]access.ClientEvent, error) {
			return userapp.Sync(ctx, st, now, dev, n)
		}
	})
	uid, tok := e.person("alice", nil)
	a := e.enrolDevice(tok, hwidA)
	for _, q := range []string{
		`CREATE TABLE zz_writes (what TEXT NOT NULL)`,
		`CREATE TRIGGER zz_switch AFTER UPDATE OF app_notify ON device BEGIN INSERT INTO zz_writes VALUES ('switch'); END`,
		`CREATE TRIGGER zz_taken AFTER INSERT ON user_notice_taken BEGIN INSERT INTO zz_writes VALUES ('taken'); END`,
		`CREATE TRIGGER zz_notice AFTER UPDATE ON user_notice BEGIN INSERT INTO zz_writes VALUES ('notice'); END`,
	} {
		if _, err := e.st.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	x := &eventsEnv{syncEnv: e, user: uid, key: a.Key, tok: tok, device: a.DeviceID}
	x.writes = func() (n int) {
		t.Helper()
		if err := e.st.R.QueryRow(`SELECT count(*) FROM zz_writes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	return x
}

// notice enqueues a notice of the person's that the app may pull, an hour ago.
func (x *eventsEnv) notice(id, kind string, edit func(*store.UserNotice)) {
	x.t.Helper()
	at := time.Now().Add(-time.Hour)
	n := store.UserNotice{ID: id, UserID: x.user, Kind: kind, Dedupe: id, ParamsJSON: "{}", Channels: store.UserNoticeApp, CreatedAt: at, DueAt: at}
	if edit != nil {
		edit(&n)
	}
	if ok, err := x.st.EnqueueUserNotice(context.Background(), n); err != nil || !ok {
		x.t.Fatalf("enqueue %s: %v %v", id, ok, err)
	}
}

func (x *eventsEnv) taken(id string) (n int) {
	x.t.Helper()
	if err := x.st.R.QueryRow(`SELECT app_taken_count FROM user_notice WHERE id = ?`, id).Scan(&n); err != nil {
		x.t.Fatal(err)
	}
	return n
}

func (x *eventsEnv) notify() (v string) {
	x.t.Helper()
	if err := x.st.R.QueryRow(`SELECT app_notify FROM device WHERE id = ?`, x.device).Scan(&v); err != nil {
		x.t.Fatal(err)
	}
	return v
}

const eventsCaps = syncCaps + "; events=1; notify=on; lang=ru"

type syncEvents struct {
	Events []struct {
		ID         string
		Kind       string
		At         int64
		Loud       bool
		Text       string
		ResolvedAt int64 `json:"resolved_at"`
	}
}

func (x *eventsEnv) events(caps string, hdr ...string) (syncEvents, syncBody) {
	x.t.Helper()
	b := x.mustSync(x.key, append([]string{"X-Mistgate-Caps", caps}, hdr...)...)
	var ev syncEvents
	if err := json.Unmarshal([]byte(b.raw), &ev); err != nil {
		x.t.Fatal(err)
	}
	return ev, b
}

func TestSyncEventsOldClientIsUnchanged(t *testing.T) {
	x := newEventsEnv(t)
	before := x.sync(x.key)
	x.notice("unn_b", "broadcast", func(n *store.UserNotice) {
		n.ApprovalText, n.Approval = "Works on Saturday", store.UserNoticeApprovalApproved
	})
	for _, caps := range []string{syncCaps, syncCaps + "; notify=on"} { // notify alone is not a request for events
		after := x.sync(x.key, "X-Mistgate-Caps", caps)
		if after.Code != 200 || after.Body.String() != before.Body.String() || after.Header().Get("ETag") != before.Header().Get("ETag") {
			t.Fatalf("caps %q: the body or the ETag changed for a client that did not ask for events:\n%s\n%s", caps, before.Body.String(), after.Body.String())
		}
	}
	if strings.Contains(before.Body.String(), `"events"`) {
		t.Error("an old client's body holds events")
	}
	if n := x.taken("unn_b"); n != 0 {
		t.Errorf("an old client took the notice (%d)", n)
	}
}

func TestSyncEventsNewClientGetsThemAndAStableETag(t *testing.T) {
	x := newEventsEnv(t)
	plain := x.sync(x.key)
	// Nothing to tell: the body of a client that asked is the one that did not.
	if rec := x.sync(x.key, "X-Mistgate-Caps", eventsCaps); rec.Body.String() != plain.Body.String() || rec.Header().Get("ETag") != plain.Header().Get("ETag") {
		t.Fatal("with no events the body or the ETag differs")
	}
	x.notice("unn_b", "broadcast", func(n *store.UserNotice) {
		n.ApprovalText, n.Approval, n.Loud = "Работы в субботу", store.UserNoticeApprovalApproved, true
	})
	x.notice("unn_i", "incident_all_down", func(n *store.UserNotice) {
		n.IncidentID, n.Channels = "ui_1", store.UserNoticeApp|store.UserNoticeTelegram
		n.CreatedAt = n.CreatedAt.Add(-time.Minute)
	})
	if _, err := x.st.W.Exec(`INSERT INTO user_incident (id, user_id, opened_at, resolved_at, nodes_json) VALUES ('ui_1', ?, ?, ?, '[]')`,
		x.user, time.Now().Add(-90*time.Minute).Unix(), time.Now().Add(-30*time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	// What the app must not get: a status notice, a draft that waits, one the owner dropped, a notice for Telegram alone, the
	// "restored" edit of an incident (its time is the incident's resolved_at), another person's.
	x.notice("x_status", "expired", nil)
	x.notice("x_pending", "broadcast", func(n *store.UserNotice) { n.Approval = store.UserNoticeApprovalPending })
	x.notice("x_tg", "broadcast", func(n *store.UserNotice) { n.Channels = store.UserNoticeTelegram })
	x.notice("x_edit", "incident_all_down", func(n *store.UserNotice) { n.ParamsJSON = `{"edit":{"c":1},"resolved":1}`; n.IncidentID = "ui_1" })

	ev, first := x.events(eventsCaps)
	if len(ev.Events) != 2 || ev.Events[0].ID != "unn_b" || ev.Events[1].ID != "unn_i" {
		t.Fatalf("events = %+v\n%s", ev.Events, first.raw)
	}
	b, i := ev.Events[0], ev.Events[1]
	if b.Kind != "broadcast" || b.Text != "Работы в субботу" || !b.Loud || b.ResolvedAt != 0 || b.At == 0 {
		t.Errorf("broadcast = %+v", b)
	}
	if i.Kind != "incident_all_down" || i.Text != "Есть проблемы с доступом. Уже чиним, напишем, когда заработает" || i.Loud || i.ResolvedAt == 0 {
		t.Errorf("incident = %+v", i)
	}
	if strings.Contains(first.raw, `"resolved_at":0`) {
		t.Error("an open event has resolved_at 0 on the wire")
	}
	// The same twice: the same body and ETag, 304 for the validator, one receipt per notice however many syncs.
	for range 3 {
		_, again := x.events(eventsCaps)
		if again.raw != first.raw || again.etg != first.etg {
			t.Fatalf("the answer moved with nothing changed:\n%s\n%s", first.raw, again.raw)
		}
	}
	if rec := x.sync(x.key, "X-Mistgate-Caps", eventsCaps, "If-None-Match", first.etg); rec.Code != 304 {
		t.Errorf("the validator got %d", rec.Code)
	}
	if first.etg == plain.Header().Get("ETag") {
		t.Error("the events are not in the ETag")
	}
	for _, id := range []string{"unn_b", "unn_i"} {
		if n := x.taken(id); n != 1 {
			t.Errorf("%s was taken %d times by one device, want 1", id, n)
		}
	}
	for _, id := range []string{"x_status", "x_pending", "x_tg", "x_edit"} {
		if n := x.taken(id); n != 0 {
			t.Errorf("%s was taken", id)
		}
	}
	// The language is the client's (a region is cut), else the panel's; text of the owner's is as it is.
	en, _ := x.events(syncCaps + "; events=1; lang=en-GB")
	if got := en.Events[1].Text; got != "There are problems with access. We’re fixing it and will let you know when it works" || en.Events[0].Text != "Работы в субботу" {
		t.Errorf("en: %q", got)
	}
	if odd, _ := x.events(syncCaps + "; events=1; lang=xx"); odd.Events[1].Text == "" {
		t.Error("an unknown language has no text")
	}
	if n := x.taken("unn_b"); n != 1 {
		t.Errorf("the second language took the notice again (%d)", n)
	}
}

func TestSyncEventsAreTakenOnceByEachDeviceAndOnlyWhenNew(t *testing.T) {
	x := newEventsEnv(t)
	x.notice("unn_1", "broadcast", func(n *store.UserNotice) { n.ApprovalText, n.Approval = "one", store.UserNoticeApprovalApproved })
	x.events(eventsCaps)
	x.events(eventsCaps)
	if n, w := x.taken("unn_1"), x.writes(); n != 1 || w != 3 { // the switch, the receipt, the count
		t.Fatalf("taken %d, writes %d; want 1 and 3 (the switch, the receipt and the count, once)", n, w)
	}
	// A second device of the same person takes it as well, once.
	b := x.enrolDevice(x.tok, hwidB2)
	for range 2 {
		x.mustSync(b.Key, "X-Mistgate-Caps", syncCaps+"; events=1")
	}
	if n := x.taken("unn_1"); n != 2 {
		t.Errorf("two devices took it %d times", n)
	}
	// A new event: one more receipt per device, and a plain sync in between writes nothing at all.
	before := x.writes()
	x.sync(x.key)
	x.sync(x.key, "X-Mistgate-Caps", syncCaps+"; notify=on")
	x.events(eventsCaps)
	if x.writes() != before {
		t.Errorf("syncs with nothing new wrote %d times", x.writes()-before)
	}
	x.notice("unn_2", "broadcast", func(n *store.UserNotice) { n.ApprovalText, n.Approval = "two", store.UserNoticeApprovalApproved })
	x.events(eventsCaps)
	if got := x.writes() - before; got != 2 { // the receipt and the count of the new notice only
		t.Errorf("a new event cost %d writes, want 2", got)
	}
	if x.taken("unn_1") != 2 || x.taken("unn_2") != 1 {
		t.Errorf("counts %d %d", x.taken("unn_1"), x.taken("unn_2"))
	}
}

func TestSyncNotifySwitchIsWrittenOnlyWhenItChanges(t *testing.T) {
	x := newEventsEnv(t)
	step := func(caps string, want string, writes int) {
		t.Helper()
		before := x.writes()
		if rec := x.sync(x.key, "X-Mistgate-Caps", caps); rec.Code != 200 {
			t.Fatalf("sync = %d", rec.Code)
		}
		if got := x.notify(); got != want || x.writes()-before != writes {
			t.Fatalf("caps %q: switch %q after %d writes; want %q after %d", caps, got, x.writes()-before, want, writes)
		}
	}
	step(syncCaps, "", 0) // the client did not say
	step(syncCaps+"; notify=on", "on", 1)
	step(syncCaps+"; notify=on", "on", 0) // the same
	step(syncCaps+"; events=1; notify=on", "on", 0)
	step(syncCaps, "on", 0) // silence keeps it
	step(syncCaps+"; notify=off", "off", 1)
	step(syncCaps+"; notify=1", "on", 1) // the other spellings
	step(syncCaps+"; notify=0", "off", 1)
	step(syncCaps+"; notify=maybe", "off", 0)
}

// A panel with no wiring (the field is nil) answers as before whatever the client announces.
func TestSyncEventsWithoutTheWiringAreIgnored(t *testing.T) {
	e := newSyncEnv(t, nil)
	_, tok := e.person("alice", nil)
	a := e.enrolDevice(tok, hwidA)
	plain, asked := e.sync(a.Key), e.sync(a.Key, "X-Mistgate-Caps", eventsCaps)
	if asked.Code != 200 || asked.Body.String() != plain.Body.String() {
		t.Error("a panel without the app channel answers an events client differently")
	}
}
