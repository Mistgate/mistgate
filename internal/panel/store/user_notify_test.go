//go:build !js

package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// userNotifyNow is the clock of these tests.
var userNotifyNow = time.Unix(1_800_000_000, 0).UTC()

// openUserNotify opens a store with a group and the given people.
func openUserNotify(t *testing.T, users ...string) *Store {
	t.Helper()
	s := openTemp(t)
	execT(t, s, `INSERT INTO user_group (id, name, created_at) VALUES ('grp_a', 'a', 1)`)
	for i, id := range users {
		execT(t, s, `INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES (?, ?, 'grp_a', 1, ?, x'02', 1)`,
			id, "name-"+id, []byte{byte(i + 1)})
	}
	return s
}

// testNotice is a notice for both channels that is due now and needs no approval.
func testNotice(id, user string) UserNotice {
	return UserNotice{ID: id, UserID: user, Kind: "expired", Dedupe: "dedupe-" + id, ParamsJSON: "{}", Channels: UserNoticeTelegram | UserNoticeApp,
		CreatedAt: userNotifyNow, DueAt: userNotifyNow}
}

func enqueue(t *testing.T, s *Store, n UserNotice) {
	t.Helper()
	if ok, err := s.EnqueueUserNotice(context.Background(), n); err != nil || !ok {
		t.Fatalf("enqueue %s: %v %v", n.ID, ok, err)
	}
}

// noticeRow reads one notice back.
func noticeRow(t *testing.T, s *Store, id string) UserNotice {
	t.Helper()
	n, err := scanUserNotice(s.R.QueryRowContext(context.Background(), `SELECT `+userNoticeColumns+` FROM user_notice WHERE id = ?`, id))
	if err != nil {
		t.Fatalf("notice %s: %v", id, err)
	}
	return n
}

func leaseIDs(t *testing.T, s *Store, now time.Time, limit int) []string {
	t.Helper()
	got, err := s.LeaseDueUserNotices(context.Background(), now, time.Minute, limit)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, n := range got {
		ids = append(ids, n.ID)
	}
	return ids
}

func sameIDs(got []string, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestLinkUserTelegramChat(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u", "usr_v")
	calls := 0
	link := func(user, mac string, limit int) error {
		calls++ // every link is a second later, so "oldest first" has an order
		return s.LinkUserTelegramChat(ctx, user, []byte(mac), []byte("sealed"), "en", limit, userNotifyNow.Add(time.Duration(calls)*time.Second))
	}
	steps := []struct {
		name  string
		user  string
		mac   string
		limit int
		want  error
	}{
		{"first", "usr_u", "a", 2, nil},
		{"same chat again is no change", "usr_u", "a", 2, nil},
		{"second", "usr_u", "b", 2, nil},
		{"over the limit", "usr_u", "c", 2, ErrUserTelegramChatLimit},
		{"a linked chat passes at the limit", "usr_u", "b", 2, nil},
		{"another person's chat", "usr_v", "a", 2, ErrUserTelegramChatTaken},
		{"taken wins over the limit", "usr_v", "a", 0, ErrUserTelegramChatTaken},
		{"limit zero", "usr_v", "z", 0, ErrUserTelegramChatLimit},
		{"unknown person", "usr_nobody", "n", 2, ErrNotFound},
		{"the other person has room", "usr_v", "d", 2, nil},
	}
	for _, step := range steps {
		if err := link(step.user, step.mac, step.limit); !errors.Is(err, step.want) {
			t.Fatalf("%s: got %v, want %v", step.name, err, step.want)
		}
	}
	if n, err := s.CountUserTelegramChats(ctx, "usr_u"); err != nil || n != 2 {
		t.Fatalf("count: %d %v", n, err)
	}
	chats, err := s.UserTelegramChats(ctx, "usr_u")
	if err != nil || len(chats) != 2 || string(chats[0].ChatMAC) != "a" || chats[0].Lang != "en" || chats[0].Muted || !chats[0].LastSentAt.IsZero() || !chats[0].LinkedAt.After(userNotifyNow) {
		t.Fatalf("chats: %+v %v", chats, err)
	}
	if c, err := s.UserTelegramChatByMAC(ctx, []byte("b")); err != nil || c.UserID != "usr_u" || c.ID != chats[1].ID {
		t.Fatalf("by mac: %+v %v", c, err)
	}
	if _, err := s.UserTelegramChatByMAC(ctx, []byte("none")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("by mac, none: %v", err)
	}

	// muted, language and the last send change the person's own chat only
	id := chats[0].ID
	edits := []struct {
		name string
		do   func() error
		want error
	}{
		{"mute", func() error { return s.SetUserTelegramChatMuted(ctx, "usr_u", id, true) }, nil},
		{"lang", func() error { return s.SetUserTelegramChatLang(ctx, "usr_u", id, "ru") }, nil},
		{"last sent", func() error { return s.SetUserTelegramChatLastSent(ctx, "usr_u", id, userNotifyNow.Add(time.Hour)) }, nil},
		{"mute of another person's chat", func() error { return s.SetUserTelegramChatMuted(ctx, "usr_v", id, true) }, ErrNotFound},
		{"lang of no chat", func() error { return s.SetUserTelegramChatLang(ctx, "usr_u", "utc_none", "ru") }, ErrNotFound},
	}
	for _, e := range edits {
		if err := e.do(); !errors.Is(err, e.want) {
			t.Fatalf("%s: got %v, want %v", e.name, err, e.want)
		}
	}
	if c, _ := s.UserTelegramChatByMAC(ctx, []byte("a")); !c.Muted || c.Lang != "ru" || !c.LastSentAt.Equal(userNotifyNow.Add(time.Hour)) {
		t.Fatalf("edited chat: %+v", c)
	}

	// unlink by id (the person's own) and by MAC
	if ok, err := s.UnlinkUserTelegramChat(ctx, "usr_v", id); err != nil || ok {
		t.Fatalf("unlink of another person's chat: %v %v", ok, err)
	}
	if ok, err := s.UnlinkUserTelegramChat(ctx, "usr_u", id); err != nil || !ok {
		t.Fatalf("unlink: %v %v", ok, err)
	}
	if ok, err := s.UnlinkUserTelegramChatByMAC(ctx, []byte("b")); err != nil || !ok {
		t.Fatalf("unlink by mac: %v %v", ok, err)
	}
	if ok, err := s.UnlinkUserTelegramChatByMAC(ctx, []byte("b")); err != nil || ok {
		t.Fatalf("unlink by mac again: %v %v", ok, err)
	}
	if n, _ := s.CountUserTelegramChats(ctx, "usr_u"); n != 0 {
		t.Fatalf("chats left: %d", n)
	}
	// a freed slot and a freed chat are usable again
	if err := link("usr_v", "a", 2); err != nil {
		t.Fatalf("relink after unlink: %v", err)
	}
}

// Two links at once for the last slot: one wins, the other gets the limit. The same chat linked by two people at once belongs to
// one of them.
func TestLinkUserTelegramChatRace(t *testing.T) {
	ctx := context.Background()
	var users []string
	for i := range 20 {
		users = append(users, fmt.Sprintf("usr_%d", i))
	}
	s := openUserNotify(t, users...)
	race := func(calls ...func() error) (nils int, errs []error) {
		var wg sync.WaitGroup
		results := make([]error, len(calls))
		start := make(chan struct{})
		for i, call := range calls {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				results[i] = call()
			}()
		}
		close(start)
		wg.Wait()
		for _, err := range results {
			if err == nil {
				nils++
			} else {
				errs = append(errs, err)
			}
		}
		return nils, errs
	}
	for i, user := range users[:10] {
		link := func(mac string) func() error {
			return func() error {
				return s.LinkUserTelegramChat(ctx, user, []byte(fmt.Sprintf("%d-%s", i, mac)), []byte("sealed"), "en", 1, userNotifyNow)
			}
		}
		nils, errs := race(link("a"), link("b"))
		if nils != 1 || len(errs) != 1 || !errors.Is(errs[0], ErrUserTelegramChatLimit) {
			t.Fatalf("last slot of %s: %d winners, errors %v", user, nils, errs)
		}
		if n, _ := s.CountUserTelegramChats(ctx, user); n != 1 {
			t.Fatalf("%s has %d chats", user, n)
		}
	}
	for i := range 5 {
		mac := []byte(fmt.Sprintf("shared-%d", i))
		link := func(user string) func() error {
			return func() error {
				return s.LinkUserTelegramChat(ctx, user, mac, []byte("sealed"), "en", 3, userNotifyNow)
			}
		}
		nils, errs := race(link(users[10+2*i]), link(users[11+2*i]))
		if nils != 1 || len(errs) != 1 || !errors.Is(errs[0], ErrUserTelegramChatTaken) {
			t.Fatalf("shared chat %d: %d winners, errors %v", i, nils, errs)
		}
	}
}

func TestUserTelegramCode(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u", "usr_v")
	code := func(c string) string { return fmt.Sprintf("%064s", c) } // a sha256 hex is 64 characters
	if _, err := s.W.ExecContext(ctx, `INSERT INTO user_telegram_code (hash, user_id, expires_at) VALUES ('short', 'usr_u', 1)`); err == nil {
		t.Fatal("a hash of the wrong length was stored")
	}
	if pending, err := s.HasPendingUserTelegramCode(ctx, userNotifyNow); err != nil || pending {
		t.Fatalf("pending with no code: %v %v", pending, err)
	}
	for user, c := range map[string]string{"usr_u": "a", "usr_v": "b"} {
		if err := s.SetUserTelegramCode(ctx, code(c), user, userNotifyNow.Add(15*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetUserTelegramCode(ctx, code("a2"), "usr_u", userNotifyNow.Add(15*time.Minute)); err != nil { // replaces a
		t.Fatal(err)
	}
	if err := s.SetUserTelegramCode(ctx, code("gone"), "usr_nobody", userNotifyNow.Add(15*time.Minute)); err == nil {
		t.Fatal("a code for no person was stored")
	}
	if n := countT(t, s, `SELECT count(*) FROM user_telegram_code`); n != 2 {
		t.Fatalf("one code per person: %d rows", n)
	}
	steps := []struct {
		name string
		hash string
		at   time.Time
		user string
		want error
	}{
		{"the replaced code is dead", code("a"), userNotifyNow, "", ErrNotFound},
		{"unknown", code("x"), userNotifyNow, "", ErrNotFound},
		{"expired", code("b"), userNotifyNow.Add(15 * time.Minute), "", ErrNotFound},
		{"take", code("a2"), userNotifyNow.Add(time.Minute), "usr_u", nil},
		{"single use", code("a2"), userNotifyNow.Add(time.Minute), "", ErrNotFound},
		{"take of the other person's", code("b"), userNotifyNow.Add(14 * time.Minute), "usr_v", nil},
	}
	for _, step := range steps {
		if got, err := s.TakeUserTelegramCode(ctx, step.hash, step.at); !errors.Is(err, step.want) || got != step.user {
			t.Fatalf("%s: %q %v, want %q %v", step.name, got, err, step.user, step.want)
		}
	}
	if err := s.SetUserTelegramCode(ctx, code("c"), "usr_u", userNotifyNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		at   time.Time
		want bool
	}{{userNotifyNow, true}, {userNotifyNow.Add(time.Minute), false}} {
		if pending, err := s.HasPendingUserTelegramCode(ctx, step.at); err != nil || pending != step.want {
			t.Fatalf("pending at +%v: %v %v", step.at.Sub(userNotifyNow), pending, err)
		}
	}
	// only one of two takes at once gets the person
	if err := s.SetUserTelegramCode(ctx, code("d"), "usr_v", userNotifyNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var won sync.Map
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if user, err := s.TakeUserTelegramCode(ctx, code("d"), userNotifyNow); err == nil {
				won.Store(i, user)
			}
		}()
	}
	wg.Wait()
	n := 0
	won.Range(func(_, _ any) bool { n++; return true })
	if n != 1 {
		t.Fatalf("%d takes of one code won", n)
	}
}

// A different bot takes the chats, the pending codes and the Telegram channel of the unfinished notices with it; the same bot
// pasted again changes nothing but its token. The app channel survives both.
func TestUserTelegramBotChange(t *testing.T) {
	ctx := context.Background()
	if _, err := openUserNotify(t).UserTelegramBot(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no bot: %v", err)
	}
	type outcome struct {
		chats, codes int
		notices      map[string]int // id -> channels, the notices that remain
	}
	// the state before the change: a chat, a code, and unfinished notices for Telegram, for both, for the app, and a finished one
	prepare := func(t *testing.T) *Store {
		s := openUserNotify(t, "usr_u")
		if _, err := s.SetUserTelegramBot(ctx, UserTelegramBot{Token: []byte("sealed"), BotID: 7, Username: "bot"}, userNotifyNow); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.SaveUserTelegramBotPoll(ctx, 42, "boom", userNotifyNow.Add(time.Minute)); err != nil || !ok {
			t.Fatalf("poll state: %v %v", ok, err)
		}
		if err := s.LinkUserTelegramChat(ctx, "usr_u", []byte("mac"), []byte("sealed"), "en", 3, userNotifyNow); err != nil {
			t.Fatal(err)
		}
		if err := s.SetUserTelegramCode(ctx, fmt.Sprintf("%064s", "c"), "usr_u", userNotifyNow.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		for id, channels := range map[string]int{"tg": 1, "both": 3, "app": 2} {
			n := testNotice(id, "usr_u")
			n.Channels = channels
			enqueue(t, s, n)
		}
		done := testNotice("done", "usr_u")
		enqueue(t, s, done)
		execT(t, s, `UPDATE user_notice SET done_at = 5, result = 'sent' WHERE id = 'done'`)
		return s
	}
	tests := []struct {
		name string
		do   func(s *Store) (int, error)
		want outcome
		bot  bool // a bot remains
		poll bool // and keeps its poller state
	}{
		{"same bot, new token", func(s *Store) (int, error) {
			return s.SetUserTelegramBot(ctx, UserTelegramBot{Token: []byte("sealed 2"), BotID: 7, Username: "bot2"}, userNotifyNow.Add(time.Hour))
		}, outcome{1, 1, map[string]int{"tg": 1, "both": 3, "app": 2, "done": 3}}, true, true},
		{"another bot", func(s *Store) (int, error) {
			return s.SetUserTelegramBot(ctx, UserTelegramBot{Token: []byte("sealed 2"), BotID: 8, Username: "bot2"}, userNotifyNow.Add(time.Hour))
		}, outcome{0, 0, map[string]int{"both": 2, "app": 2, "done": 3}}, true, false},
		{"clear", func(s *Store) (int, error) { return s.ClearUserTelegramBot(ctx) },
			outcome{0, 0, map[string]int{"both": 2, "app": 2, "done": 3}}, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := prepare(t)
			dropped, err := tc.do(s)
			if err != nil {
				t.Fatal(err)
			}
			if wantDropped := 1 - tc.want.chats; dropped != wantDropped {
				t.Fatalf("dropped %d chats, want %d", dropped, wantDropped)
			}
			if n := countT(t, s, `SELECT count(*) FROM user_telegram_chat`); n != tc.want.chats {
				t.Fatalf("%d chats", n)
			}
			if n := countT(t, s, `SELECT count(*) FROM user_telegram_code`); n != tc.want.codes {
				t.Fatalf("%d codes", n)
			}
			got := map[string]int{}
			rows, err := s.R.QueryContext(ctx, `SELECT id, channels FROM user_notice`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			for rows.Next() {
				var id string
				var channels int
				if err := rows.Scan(&id, &channels); err != nil {
					t.Fatal(err)
				}
				got[id] = channels
			}
			if fmt.Sprint(got) != fmt.Sprint(tc.want.notices) {
				t.Fatalf("notices %v, want %v", got, tc.want.notices)
			}
			bot, err := s.UserTelegramBot(ctx)
			if !tc.bot {
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("bot after clear: %+v %v", bot, err)
				}
				return
			}
			if err != nil || bot.BotID == 0 || string(bot.Token) != "sealed 2" || bot.Username != "bot2" || !bot.UpdatedAt.Equal(userNotifyNow.Add(time.Hour)) {
				t.Fatalf("bot: %+v %v", bot, err)
			}
			if kept := bot.Offset == 42 && bot.LastError == "boom" && bot.LastOK.Equal(userNotifyNow.Add(time.Minute)); kept != tc.poll {
				t.Fatalf("poller state kept = %v, want %v: %+v", kept, tc.poll, bot)
			}
		})
	}
}

func TestEnqueueAndLeaseUserNotices(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u")
	now := userNotifyNow

	n := testNotice("n1", "usr_u")
	n.DraftID, n.IncidentID = "dr", "inc"
	enqueue(t, s, n)
	dup := testNotice("n1-again", "usr_u")
	dup.Dedupe = n.Dedupe
	if ok, err := s.EnqueueUserNotice(ctx, dup); err != nil || ok {
		t.Fatalf("dedupe: %v %v", ok, err)
	}
	if c := countT(t, s, `SELECT count(*) FROM user_notice`); c != 1 {
		t.Fatalf("%d rows after a duplicate", c)
	}
	if got := noticeRow(t, s, "n1"); got.DraftID != "dr" || got.IncidentID != "inc" || got.TGMessageRefs != "{}" {
		t.Fatalf("stored: %+v", got)
	}
	plain := testNotice("plain", "usr_u")
	enqueue(t, s, plain)
	if c := countT(t, s, `SELECT count(*) FROM user_notice WHERE draft_id IS NULL AND incident_id IS NULL`); c != 1 {
		t.Fatalf("a notice with no references stores NULL, not '': %d", c)
	}
	execT(t, s, `DELETE FROM user_notice`)

	// which rows a lease takes: due, unfinished, approved or needing no approval, not held, most overdue first
	later := testNotice("later", "usr_u")
	later.DueAt = now.Add(time.Hour)
	pending := testNotice("pending", "usr_u")
	pending.Approval = UserNoticeApprovalPending
	approved := testNotice("approved", "usr_u")
	approved.Approval = UserNoticeApprovalApproved
	old := testNotice("old", "usr_u")
	old.DueAt = now.Add(-time.Hour)
	for _, n := range []UserNotice{later, pending, approved, old, testNotice("plain", "usr_u"), testNotice("finished", "usr_u")} {
		enqueue(t, s, n)
	}
	execT(t, s, `UPDATE user_notice SET done_at = 5, result = 'sent' WHERE id = 'finished'`)
	first, err := s.LeaseDueUserNotices(ctx, now, time.Minute, 10)
	if err != nil || len(first) != 3 || first[0].ID != "old" || first[1].ID != "approved" || first[2].ID != "plain" {
		t.Fatalf("first lease: %+v %v", first, err)
	}
	for _, n := range first {
		if n.LeaseID == "" || n.LeaseID != first[0].LeaseID || !n.LeaseUntil.Equal(now.Add(time.Minute)) {
			t.Fatalf("lease of %s: %q until %v", n.ID, n.LeaseID, n.LeaseUntil)
		}
	}
	if ids := leaseIDs(t, s, now, 10); len(ids) != 0 {
		t.Fatalf("rows leased twice: %v", ids)
	}
	if ids := leaseIDs(t, s, now, 0); ids != nil {
		t.Fatalf("limit 0: %v", ids)
	}
	// the lease ran out: the rows come back with a new lease id, and the old holder is stale
	again, err := s.LeaseDueUserNotices(ctx, now.Add(time.Minute), time.Minute, 10)
	if err != nil || len(again) != 3 || again[0].LeaseID == first[0].LeaseID {
		t.Fatalf("expired lease: %+v %v", again, err)
	}
	if ok, err := s.FinishUserNotice(ctx, "old", first[0].LeaseID, now, UserNoticeSent, 1, "{}"); err != nil || ok {
		t.Fatalf("finish with a stale lease: %v %v", ok, err)
	}
	if ok, err := s.RetryUserNotice(ctx, "old", first[0].LeaseID, now, 1, "{}"); err != nil || ok {
		t.Fatalf("retry with a stale lease: %v %v", ok, err)
	}
	if ok, err := s.FinishUserNotice(ctx, "old", "", now, UserNoticeSent, 1, "{}"); err != nil || ok {
		t.Fatalf("finish with no lease id: %v %v", ok, err)
	}
	if _, err := s.FinishUserNotice(ctx, "old", again[0].LeaseID, now, "", 0, ""); !errors.Is(err, ErrUserNoticeResult) {
		t.Fatalf("finish with no result: %v", err)
	}

	// finish keeps the result and the message ids; a finished row is not leased again
	if ok, err := s.FinishUserNotice(ctx, "old", again[0].LeaseID, now.Add(time.Minute), UserNoticeSent, 2, `{"utc_1":5}`); err != nil || !ok {
		t.Fatalf("finish: %v %v", ok, err)
	}
	if ok, _ := s.FinishUserNotice(ctx, "old", again[0].LeaseID, now, UserNoticeSent, 2, "{}"); ok {
		t.Fatal("a finished notice finished twice")
	}
	if got := noticeRow(t, s, "old"); got.Result != UserNoticeSent || got.TGSent != 2 || got.TGMessageRefs != `{"utc_1":5}` || got.LeaseID != "" ||
		!got.DoneAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("finished: %+v", got)
	}
	// retry gives the lease back, later, with the attempts and the message ids so far
	retryAt := now.Add(10 * time.Minute)
	if ok, err := s.RetryUserNotice(ctx, "approved", again[1].LeaseID, retryAt, 1, `{"utc_1":6}`); err != nil || !ok {
		t.Fatalf("retry: %v %v", ok, err)
	}
	if got := noticeRow(t, s, "approved"); got.Attempts != 1 || !got.DueAt.Equal(retryAt) || got.LeaseID != "" || got.TGMessageRefs != `{"utc_1":6}` || !got.DoneAt.IsZero() {
		t.Fatalf("retried: %+v", got)
	}
	if ids := leaseIDs(t, s, now.Add(90*time.Second), 10); len(ids) != 0 { // the others are held or finished
		t.Fatalf("a retry is due early: %v", ids)
	}
	if ids := leaseIDs(t, s, retryAt, 10); !sameIDs(ids, "plain", "approved") { // plain: its lease ran out
		t.Fatalf("lease of the retry: %v", ids)
	}
}

// Four workers lease one queue: every row goes to exactly one of them.
func TestLeaseDueUserNoticesConcurrent(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u")
	const total = 60
	for i := range total {
		enqueue(t, s, testNotice(fmt.Sprintf("n%02d", i), "usr_u"))
	}
	var mu sync.Mutex
	taken := map[string]int{}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				got, err := s.LeaseDueUserNotices(ctx, userNotifyNow, time.Hour, 7)
				if err != nil {
					t.Error(err)
					return
				}
				if len(got) == 0 {
					return
				}
				mu.Lock()
				for _, n := range got {
					taken[n.ID]++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(taken) != total {
		t.Fatalf("%d of %d rows leased", len(taken), total)
	}
	for id, n := range taken {
		if n != 1 {
			t.Fatalf("%s leased %d times", id, n)
		}
	}
}

// The owner's answer to a draft: one row, or every row of the draft; a dismissed or an expired draft is finished, so retention
// takes it, and what is decided cannot be decided again.
func TestUserNoticeApproval(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u", "usr_v", "usr_w")
	now := userNotifyNow
	draftRow := func(id, user, draft string, created time.Time) {
		n := testNotice(id, user)
		n.DraftID, n.Approval, n.CreatedAt = draft, UserNoticeApprovalPending, created
		enqueue(t, s, n)
	}
	// one draft of an incident reaches three people; another draft reaches one; one more row has no draft
	draftRow("a1", "usr_u", "dr_a", now)
	draftRow("a2", "usr_v", "dr_a", now.Add(time.Minute))
	draftRow("a3", "usr_w", "dr_a", now.Add(2*time.Minute))
	draftRow("b1", "usr_u", "dr_b", now)
	draftRow("solo", "usr_u", "", now)
	approval := func(id string) string { return noticeRow(t, s, id).Approval }

	if n, err := s.SetUserNoticeApprovalByDraft(ctx, "dr_a", UserNoticeApprovalPending, "", now); !errors.Is(err, ErrUserNoticeApproval) || n != 0 {
		t.Fatalf("a decision that is neither approve nor dismiss: %d %v", n, err)
	}
	if ids := leaseIDs(t, s, now, 10); len(ids) != 0 {
		t.Fatalf("a draft that waits was leased: %v", ids)
	}

	// approve the whole draft with the owner's text; the other draft and the row with no draft wait on
	if n, err := s.SetUserNoticeApprovalByDraft(ctx, "dr_a", UserNoticeApprovalApproved, "own words", now); err != nil || n != 3 {
		t.Fatalf("approve draft: %d %v", n, err)
	}
	for _, id := range []string{"a1", "a2", "a3"} {
		if got := noticeRow(t, s, id); got.Approval != UserNoticeApprovalApproved || got.ApprovalText != "own words" || !got.DoneAt.IsZero() {
			t.Fatalf("%s: %+v", id, got)
		}
	}
	if approval("b1") != UserNoticeApprovalPending || approval("solo") != UserNoticeApprovalPending {
		t.Fatal("the approval of one draft reached another")
	}
	if ids := leaseIDs(t, s, now.Add(time.Minute), 10); !sameIDs(ids, "a1", "a2", "a3") {
		t.Fatalf("leased after approval: %v", ids)
	}
	if n, err := s.SetUserNoticeApprovalByDraft(ctx, "dr_a", UserNoticeApprovalDismissed, "", now); err != nil || n != 0 {
		t.Fatalf("dismiss of a decided draft: %d %v", n, err)
	}

	// dismiss one row, then the other draft
	if ok, err := s.SetUserNoticeApproval(ctx, "solo", UserNoticeApprovalDismissed, "", now.Add(time.Minute)); err != nil || !ok {
		t.Fatalf("dismiss: %v %v", ok, err)
	}
	if ok, _ := s.SetUserNoticeApproval(ctx, "solo", UserNoticeApprovalApproved, "", now); ok {
		t.Fatal("a dismissed notice was approved")
	}
	if _, err := s.SetUserNoticeApproval(ctx, "b1", "maybe", "", now); !errors.Is(err, ErrUserNoticeApproval) {
		t.Fatalf("unknown decision: %v", err)
	}
	if got := noticeRow(t, s, "solo"); got.Approval != UserNoticeApprovalDismissed || got.Result != UserNoticeDismissed || !got.DoneAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("dismissed: %+v", got)
	}
	if n, err := s.SetUserNoticeApprovalByDraft(ctx, "dr_b", UserNoticeApprovalDismissed, "", now); err != nil || n != 1 {
		t.Fatalf("dismiss draft: %d %v", n, err)
	}
	if ids := leaseIDs(t, s, now.Add(90*time.Second), 10); len(ids) != 0 { // a1 to a3 are still held
		t.Fatalf("dismissed rows leased: %v", ids)
	}
	// a dismissed row is finished, so retention removes it
	if n, err := s.PurgeUserNotices(ctx, now.Add(time.Hour)); err != nil || n != 2 {
		t.Fatalf("purge dismissed: %d %v", n, err)
	}
	if left := countT(t, s, `SELECT count(*) FROM user_notice WHERE approval IN ('dismissed', 'expired')`); left != 0 {
		t.Fatalf("%d dismissed rows survived the purge", left)
	}
}

// A draft the owner left unanswered burns whole, from the creation of its rows.
func TestExpireUserNoticeApprovals(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u", "usr_v")
	now := userNotifyNow
	const ttl = 30 * time.Minute
	pending := func(id, user, draft string, created time.Time) {
		n := testNotice(id, user)
		n.DraftID, n.Approval, n.CreatedAt = draft, UserNoticeApprovalPending, created
		enqueue(t, s, n)
	}
	pending("old-1", "usr_u", "dr_old", now.Add(-time.Hour))
	pending("old-2", "usr_v", "dr_old", now.Add(-10*time.Minute)) // enqueued later, but its draft is past the time
	pending("fresh", "usr_u", "dr_fresh", now.Add(-10*time.Minute))
	pending("solo-old", "usr_v", "", now.Add(-time.Hour))
	pending("solo-fresh", "usr_v", "", now)
	if n, err := s.ExpireUserNoticeApprovals(ctx, now, ttl); err != nil || n != 3 {
		t.Fatalf("expire: %d %v", n, err)
	}
	for id, want := range map[string]string{"old-1": UserNoticeApprovalExpired, "old-2": UserNoticeApprovalExpired, "solo-old": UserNoticeApprovalExpired,
		"fresh": UserNoticeApprovalPending, "solo-fresh": UserNoticeApprovalPending} {
		got := noticeRow(t, s, id)
		if got.Approval != want || (want == UserNoticeApprovalExpired) != (got.Result == UserNoticeExpired && got.DoneAt.Equal(now)) {
			t.Fatalf("%s: %+v", id, got)
		}
	}
	if n, err := s.ExpireUserNoticeApprovals(ctx, now, ttl); err != nil || n != 0 {
		t.Fatalf("expire twice: %d %v", n, err)
	}
	if ok, _ := s.SetUserNoticeApproval(ctx, "old-1", UserNoticeApprovalApproved, "", now); ok {
		t.Fatal("an expired draft was approved")
	}
	if n, err := s.SetUserNoticeApprovalByDraft(ctx, "dr_old", UserNoticeApprovalApproved, "", now); err != nil || n != 0 {
		t.Fatalf("approve of an expired draft: %d %v", n, err)
	}
	// finished rows leave with the retention purge; the waiting ones stay
	if n, err := s.PurgeUserNotices(ctx, now.Add(time.Second)); err != nil || n != 3 {
		t.Fatalf("purge expired: %d %v", n, err)
	}
	if left := countT(t, s, `SELECT count(*) FROM user_notice`); left != 2 {
		t.Fatalf("%d rows left, want the two that wait", left)
	}
}

func TestPurgeUserNotices(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u")
	for id, done := range map[string]int64{"unfinished": 0, "old": 100, "edge": 200, "new": 300} {
		enqueue(t, s, testNotice(id, "usr_u"))
		if done > 0 {
			execT(t, s, `UPDATE user_notice SET done_at = ?, result = 'sent' WHERE id = ?`, done, id)
		}
	}
	if n, err := s.PurgeUserNotices(ctx, time.Unix(200, 0)); err != nil || n != 1 {
		t.Fatalf("purge: %d %v", n, err)
	}
	if n, err := s.PurgeUserNotices(ctx, time.Unix(1000, 0)); err != nil || n != 2 {
		t.Fatalf("purge the rest: %d %v", n, err)
	}
	if left := countT(t, s, `SELECT count(*) FROM user_notice WHERE id = 'unfinished'`); left != 1 {
		t.Fatal("an unfinished notice was purged")
	}
}

func TestUserNoticesToRender(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u", "usr_v")
	now := userNotifyNow
	add := func(id, user string, edit func(*UserNotice)) {
		n := testNotice(id, user)
		n.Kind = "broadcast"
		edit(&n)
		enqueue(t, s, n)
	}
	app := func(n *UserNotice) { n.Channels = UserNoticeApp }
	add("visible", "usr_u", func(n *UserNotice) { app(n); n.CreatedAt = now.Add(-time.Hour) })
	add("both channels", "usr_u", func(n *UserNotice) { n.CreatedAt = now.Add(-2 * time.Hour) })
	add("approved", "usr_u", func(n *UserNotice) {
		app(n)
		n.Approval = UserNoticeApprovalApproved
		n.CreatedAt = now.Add(-3 * time.Hour)
	})
	add("telegram only", "usr_u", func(n *UserNotice) { n.Channels = UserNoticeTelegram })
	add("pending", "usr_u", func(n *UserNotice) { app(n); n.Approval = UserNoticeApprovalPending })
	add("dismissed", "usr_u", func(n *UserNotice) { app(n); n.Approval = UserNoticeApprovalPending })
	add("not due", "usr_u", func(n *UserNotice) { app(n); n.DueAt = now.Add(time.Minute) })
	add("too old", "usr_u", func(n *UserNotice) { app(n); n.CreatedAt = now.Add(-7*24*time.Hour - time.Second) })
	add("stale", "usr_u", func(n *UserNotice) { app(n) })
	add("someone else's", "usr_v", func(n *UserNotice) { app(n) })
	if ok, err := s.SetUserNoticeApproval(ctx, "dismissed", UserNoticeApprovalDismissed, "", now); err != nil || !ok {
		t.Fatalf("dismiss: %v %v", ok, err)
	}
	execT(t, s, `UPDATE user_notice SET done_at = 5, result = 'skipped_stale' WHERE id = 'stale'`)
	got, err := s.UserNoticesToRender(ctx, now, 100)
	var ids []string
	for _, n := range got {
		ids = append(ids, n.ID)
	}
	if err != nil || !sameIDs(ids, "approved", "both channels", "visible", "someone else's") {
		t.Fatalf("to render: %v %v", ids, err)
	}
	// oldest first, at most the page
	got, err = s.UserNoticesToRender(ctx, now, 2)
	if err != nil || len(got) != 2 || got[0].ID != "approved" || got[1].ID != "both channels" {
		t.Fatalf("page: %v %v", got, err)
	}
}

func TestUserIncidents(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u", "usr_v")
	now := userNotifyNow
	incident := func(id, user string) UserIncident {
		return UserIncident{ID: id, UserID: user, OpenedAt: now, NodesJSON: `["nod_a"]`}
	}
	if _, err := s.UserOpenIncident(ctx, "usr_u"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no incident: %v", err)
	}
	opened, err := s.OpenUserIncident(ctx, incident("inc_1", "usr_u"))
	if err != nil || opened.ID != "inc_1" || !opened.OpenedAt.Equal(now) || !opened.ResolvedAt.IsZero() || opened.NoticeID != "" || opened.NodesJSON != `["nod_a"]` {
		t.Fatalf("open: %+v %v", opened, err)
	}
	// a second one for the person is refused and the open one comes back, in the same call
	again, err := s.OpenUserIncident(ctx, UserIncident{ID: "inc_2", UserID: "usr_u", OpenedAt: now.Add(time.Hour), NodesJSON: "[]", NoticeID: "not_x"})
	if !errors.Is(err, ErrUserIncidentOpen) || again.ID != "inc_1" {
		t.Fatalf("second open: %+v %v", again, err)
	}
	if c := countT(t, s, `SELECT count(*) FROM user_incident`); c != 1 {
		t.Fatalf("%d incidents", c)
	}
	if other, err := s.OpenUserIncident(ctx, UserIncident{ID: "inc_v", UserID: "usr_v", OpenedAt: now, NodesJSON: "[]", NoticeID: "not_v"}); err != nil || other.NoticeID != "not_v" {
		t.Fatalf("another person: %+v %v", other, err)
	}
	if got, err := s.UserOpenIncident(ctx, "usr_u"); err != nil || got.ID != "inc_1" {
		t.Fatalf("open incident: %+v %v", got, err)
	}
	// resolved: the slot is free again, and a resolved incident resolves once
	if ok, err := s.ResolveUserIncident(ctx, "inc_1", now.Add(20*time.Minute)); err != nil || !ok {
		t.Fatalf("resolve: %v %v", ok, err)
	}
	if ok, _ := s.ResolveUserIncident(ctx, "inc_1", now.Add(time.Hour)); ok {
		t.Fatal("resolved twice")
	}
	if ok, _ := s.ResolveUserIncident(ctx, "inc_none", now); ok {
		t.Fatal("resolved an unknown incident")
	}
	if _, err := s.UserOpenIncident(ctx, "usr_u"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("open after resolve: %v", err)
	}
	if next, err := s.OpenUserIncident(ctx, incident("inc_3", "usr_u")); err != nil || next.ID != "inc_3" {
		t.Fatalf("open after resolve: %+v %v", next, err)
	}
	// retention takes the resolved ones only
	if n, err := s.PurgeUserIncidents(ctx, now.Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("purge: %d %v", n, err)
	}
	if c := countT(t, s, `SELECT count(*) FROM user_incident`); c != 2 {
		t.Fatalf("%d incidents left, want the two open ones", c)
	}
}

func TestUserNotifySettings(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u", "usr_v")
	for _, key := range []string{"chat_limit", "retention_days"} {
		if err := s.SetUserNotifySetting(ctx, key, "3"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetUserNotifySetting(ctx, "chat_limit", "5"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUserNotifySetting(ctx, "retention_days"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.UserNotifySettings(ctx); err != nil || fmt.Sprint(got) != "map[chat_limit:5]" {
		t.Fatalf("settings: %v %v", got, err)
	}
	for _, o := range []struct{ user, key, value string }{{"usr_u", "chat_limit", "1"}, {"usr_u", "off", `["torrent"]`}, {"usr_v", "chat_limit", "9"}, {"usr_u", "chat_limit", "2"}} {
		if err := s.SetUserNotifyOverride(ctx, o.user, o.key, o.value); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetUserNotifyOverride(ctx, "usr_nobody", "chat_limit", "1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("override of no person: %v", err)
	}
	if err := s.DeleteUserNotifyOverride(ctx, "usr_u", "off"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.UserNotifyOverrides(ctx, "usr_u"); err != nil || fmt.Sprint(got) != "map[chat_limit:2]" {
		t.Fatalf("overrides: %v %v", got, err)
	}
	if got, err := s.UserNotifyOverrides(ctx, "usr_v"); err != nil || fmt.Sprint(got) != "map[chat_limit:9]" {
		t.Fatalf("overrides of the other person: %v %v", got, err)
	}
	// the defaults live in the code
	if kinds := DefaultUserNoticeKinds(); len(kinds) != 14 || kinds["incident_all_down"].Mode != "ask" || kinds["incident_key_down"].Mode != "ask" || kinds["expired"].Mode != "auto" || !kinds["expired"].Loud {
		t.Fatalf("default kinds: %+v", kinds)
	}
}

// The default mode of a key-down notice is "ask", and applies only where the owner saved no mode: a saved one, "auto" included, wins.
func TestKeyDownDefaultModeKeepsSavedChoice(t *testing.T) {
	const key = UserNoticeSettingPrefix + "incident_key_down"
	for _, c := range []struct{ name, saved, want string }{
		{"no row", "", "ask"},
		{"saved auto", `{"mode":"auto"}`, "auto"},
		{"saved off", `{"mode":"off"}`, "off"},
		{"row without a mode", `{"loud":true}`, "ask"},
		{"invalid mode", `{"mode":"bogus"}`, "ask"},
	} {
		global := map[string]string{}
		if c.saved != "" {
			global[key] = c.saved
		}
		if k, ok := ResolveUserNoticeKind("incident_key_down", global, nil); !ok || k.Mode != c.want {
			t.Errorf("%s: mode %q, want %q", c.name, k.Mode, c.want)
		}
	}
}

// Deleting a person deletes everything about the person.
func TestUserNotifyCascade(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u", "usr_v")
	if _, err := s.SetUserTelegramBot(ctx, UserTelegramBot{Token: []byte("sealed"), BotID: 1, Username: "bot"}, userNotifyNow); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"usr_u", "usr_v"} {
		if err := s.LinkUserTelegramChat(ctx, user, []byte(user), []byte("sealed"), "en", 3, userNotifyNow); err != nil {
			t.Fatal(err)
		}
		if err := s.SetUserTelegramCode(ctx, fmt.Sprintf("%064s", user), user, userNotifyNow.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		enqueue(t, s, testNotice("n-"+user, user))
		if _, err := s.OpenUserIncident(ctx, UserIncident{ID: "inc-" + user, UserID: user, OpenedAt: userNotifyNow, NodesJSON: "[]"}); err != nil {
			t.Fatal(err)
		}
		if err := s.SetUserNotifyOverride(ctx, user, "chat_limit", "1"); err != nil {
			t.Fatal(err)
		}
	}
	execT(t, s, `DELETE FROM user WHERE id = 'usr_u'`)
	for _, table := range []string{"user_telegram_chat", "user_telegram_code", "user_notice", "user_incident", "user_notify_override"} {
		if n := countT(t, s, `SELECT count(*) FROM `+table+` WHERE user_id = 'usr_u'`); n != 0 {
			t.Errorf("%s: %d rows of the deleted person", table, n)
		}
		if n := countT(t, s, `SELECT count(*) FROM `+table+` WHERE user_id = 'usr_v'`); n != 1 {
			t.Errorf("%s: %d rows of the other person", table, n)
		}
	}
	if _, err := s.UserTelegramBot(ctx); err != nil {
		t.Fatalf("the bot went with a person: %v", err)
	}
}

// Migration 00165 goes up and down, and down removes every table it made.
func TestUserNotifyMigrationUpDown(t *testing.T) {
	ctx := context.Background()
	s, p := openProvider(t)
	if _, err := p.UpTo(ctx, 164); err != nil {
		t.Fatal(err)
	}
	tables := []string{"user_telegram_bot", "user_telegram_chat", "user_telegram_code", "user_notice", "user_incident", "user_notify_setting", "user_notify_override"}
	present := func(want int) {
		t.Helper()
		for _, name := range tables {
			if n := countT(t, s, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name); n != want {
				t.Fatalf("table %s: %d, want %d", name, n, want)
			}
		}
	}
	present(0)
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	present(1)
	if _, err := p.DownTo(ctx, 164); err != nil {
		t.Fatal(err)
	}
	present(0)
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	present(1)
}

// The sender takes Telegram's notices only: one for the app alone is never leased (the app pulls it), and HasDueUserNotices agrees
// with the lease on what is there to take.
func TestLeaseTakesTelegramNoticesOnly(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u")
	now := userNotifyNow
	has := func(at time.Time) bool {
		t.Helper()
		ok, err := s.HasDueUserNotices(ctx, at)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if has(now) {
		t.Fatal("an empty outbox has something due")
	}
	app := testNotice("app", "usr_u")
	app.Channels = UserNoticeApp
	enqueue(t, s, app)
	if has(now) || len(leaseIDs(t, s, now, 10)) != 0 {
		t.Fatal("a notice for the app alone is due for the sender")
	}
	tg := testNotice("tg", "usr_u")
	tg.Channels = UserNoticeTelegram
	tg.DueAt = now.Add(time.Minute)
	both := testNotice("both", "usr_u")
	enqueue(t, s, tg)
	enqueue(t, s, both)
	if !has(now) || has(now.Add(-time.Second)) {
		t.Error("due is about the due time")
	}
	if ids := leaseIDs(t, s, now, 10); !sameIDs(ids, "both") {
		t.Fatalf("lease = %v", ids)
	}
	if has(now) { // held
		t.Error("a held notice is due")
	}
	if !has(now.Add(time.Minute)) { // the lease ran out, and "tg" is due
		t.Error("nothing due after the lease ran out")
	}
	if ids := leaseIDs(t, s, now.Add(time.Minute), 10); !sameIDs(ids, "both", "tg") {
		t.Fatalf("lease = %v", ids)
	}
	if st := noticeRow(t, s, "app"); st.LeaseID != "" || !st.DoneAt.IsZero() {
		t.Errorf("the app's notice was touched: %+v", st)
	}
}

// The sender's state on the card: a refused token, and a success that clears it (but not the poller's conflict) and moves last_ok
// forward only.
func TestUserTelegramBotSendState(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u")
	if ok, err := s.SetUserTelegramBotSendState(ctx, "unauthorized", time.Time{}); err != nil || ok {
		t.Fatalf("without a bot: %v %v", ok, err)
	}
	if _, err := s.SetUserTelegramBot(ctx, UserTelegramBot{Token: []byte("sealed"), BotID: 7, Username: "bot"}, userNotifyNow); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SaveUserTelegramBotPoll(ctx, 42, "", userNotifyNow.Add(time.Hour)); err != nil || !ok {
		t.Fatal(ok, err)
	}
	bot := func() UserTelegramBot {
		t.Helper()
		b, err := s.UserTelegramBot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if ok, err := s.SetUserTelegramBotSendState(ctx, "unauthorized", time.Time{}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if b := bot(); b.LastError != "unauthorized" || b.Offset != 42 || !b.LastOK.Equal(userNotifyNow.Add(time.Hour)) {
		t.Fatalf("after a refusal: %+v", b)
	}
	if _, err := s.SetUserTelegramBotSendState(ctx, "", userNotifyNow); err != nil { // an older success: last_ok stays
		t.Fatal(err)
	}
	if b := bot(); b.LastError != "" || !b.LastOK.Equal(userNotifyNow.Add(time.Hour)) || b.Offset != 42 {
		t.Fatalf("after a success: %+v", b)
	}
	if _, err := s.SaveUserTelegramBotPoll(ctx, 43, "conflict", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetUserTelegramBotSendState(ctx, "", userNotifyNow.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if b := bot(); b.LastError != "conflict" || !b.LastOK.Equal(userNotifyNow.Add(2*time.Hour)) {
		t.Fatalf("a send cleared the poller's conflict: %+v", b)
	}
}

func TestUserNoticeWeekCountsSQLite(t *testing.T) { userNoticeWeekProof(t, openTemp(t)) }

func TestAppNoticeReceiptsAndPreference(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u", "usr_v")
	execT(t, s, `INSERT INTO device (id, user_id, first_seen_at, last_seen_at, created_at) VALUES ('dev_u', 'usr_u', 1, 1, 1)`)
	n := testNotice("event", "usr_u")
	n.Kind = "broadcast"
	enqueue(t, s, n)
	if err := s.SetDeviceAppNotify(ctx, "usr_u", "dev_u", "on", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeviceAppNotify(ctx, "usr_u", "dev_u", "on", time.Now()); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.SetUserNoticeAppText(ctx, "event", "text", "", time.Time{}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	for range 2 {
		if _, err := s.TakeUserAppEvents(ctx, "usr_u", "dev_u", userNotifyNow); err != nil {
			t.Fatal(err)
		}
	}
	if n := noticeRow(t, s, "event"); n.AppTakenCount != 1 {
		t.Fatalf("receipt count = %d, want 1", n.AppTakenCount)
	}
	execT(t, s, `DELETE FROM device WHERE id = 'dev_u'`)
	var count int
	if err := s.R.QueryRowContext(ctx, `SELECT count(*) FROM user_notice_taken`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("device cascade: %d, %v", count, err)
	}
}
