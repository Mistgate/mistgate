package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// The sender of the notices to people: the other half of the people's bot (user_bot.go listens, this speaks). It drains the outbox
// user_notice for the Telegram channel. A pass takes the notices that are due (LeaseDueUserNotices), gathers the ones of one person
// into one message per chat of theirs, sends them at the pace Telegram allows and writes down how each notice ended. At-least-once:
// a crash between Telegram's answer and the write sends that message again, never loses it.
//
// The VPS runs passes in a loop (userSendLoop); the edge runs one bounded pass per tick (SendUserNotices), after one read that says
// whether anything is due. How a send ends, per notice:
//   - sent: the chats it was meant for got it (the message ids are kept in tg_message_refs, by row id of the chat, never by chat id);
//   - 429: the whole pass stops and the notices come back at retry_after, no attempt spent (the limit is the bot's, not the notice's);
//   - 401 or 404 (the token is refused): the same, and the card of the bot says "unauthorized" until a send works again;
//   - 5xx or no answer: a later attempt after 1, 2, 4 ... 64 minutes, "dropped" when the eighth fails;
//   - 403 or "chat not found": the chat is forgotten; a person left with no chat gets "unlinked";
//   - any other 4xx: Telegram will not take it, "dropped".

const (
	userSendBatch     = 50 // notices leased by one pass
	userSendEdgeBatch = 20
	userSendLease     = 2 * time.Minute // how long a pass may hold its notices: a crash frees them after this
	userSendIdle      = 5 * time.Second // the VPS loop looks at the outbox this often when it is empty
	userSendTimeout   = 20 * time.Second
	userStoreTimeout  = 10 * time.Second
	userMaxAttempts   = 8
	userBotGap        = time.Second / 20 // at most 20 messages a second from the bot ...
	userChatGap       = time.Second      // ... and one a second to a chat
	userHoldPause     = time.Minute      // a refused token or a failed read: the queue waits this long, no attempt spent
)

// userSendLoop is the VPS sender: a pass, then another at once while the outbox is full, else after a short rest.
func (s *Service) userSendLoop(ctx context.Context) {
	for ctx.Err() == nil {
		if err := s.RenderUserAppNotices(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("telegram: people's app texts failed", "code", "user_app_render_failed", "err", err)
		}
		n, err := s.sendUserNotices(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			s.log.Warn("telegram: people's notices pass failed", "code", "user_telegram_send_pass_failed", "err", err)
			s.wait(ctx, userSendIdle, nil)
		case n < userSendBatch:
			s.wait(ctx, userSendIdle, nil)
		}
	}
}

// SendUserNotices is the edge tick's pass: one read says whether anything is due (nothing due, no call to Telegram and no write),
// then a bounded batch is sent. What is left waits for the next tick.
func (s *Service) SendUserNotices(ctx context.Context) error {
	_, err := s.sendUserNotices(ctx)
	return err
}

// userRow is a leased notice on its way through a pass.
type userRow struct {
	n    store.UserNotice
	kind userKind
	refs map[string]int64 // row id of a chat -> id of the message it got
	done bool             // finished in the store
	// retry: a send failed in a way that may pass. dead: Telegram refuses it for good. holdUntil: it was fine but cannot be sent now
	// (a read failed); it goes back to the queue then, no attempt spent.
	retry, dead bool
	holdUntil   time.Time
	// snap: what the text of an incident alert was made from (the template and the owner's own words of the settings of this pass),
	// written with the result so that the history shows what the person got. nil for any other text.
	snap map[string]any
}

// sendable: the row still has a send in front of it in this pass.
func (r *userRow) sendable() bool { return !r.done && !r.dead && r.holdUntil.IsZero() }

// userHold is why a pass stopped before it was done.
type userHold struct{ until time.Time }

// userPass is the state of one pass.
type userPass struct {
	s       *Service
	ctx     context.Context
	tok     vault.Redacted
	gotTok  bool
	lang    string
	hold    *userHold
	sentAny bool
	inc     store.UserIncidentSettings // the incident settings (the owner's own text and the template), read once per pass (incRead)
	incRead bool
}

// sendUserNotices is one pass; n is how many notices it took (userSendBatch: there may be more).
func (s *Service) sendUserNotices(ctx context.Context) (n int, err error) {
	now := s.now()
	due, err := s.st.HasDueUserNotices(ctx, now)
	if err != nil || !due {
		return 0, err
	}
	limit := userSendBatch
	if s.cfg.Edge {
		limit = userSendEdgeBatch
	}
	notices, err := s.st.LeaseDueUserNotices(ctx, now, userSendLease, limit)
	if err != nil || len(notices) == 0 {
		return 0, err
	}
	// The pass ends well inside the lease: a slow Telegram must not let the next pass take the same notices and send them twice.
	// What is not sent by then goes back to the queue with its attempts kept.
	ctx, cancel := context.WithTimeout(ctx, userSendLease/2)
	defer cancel()
	var order []string
	byUser := map[string][]store.UserNotice{}
	for _, n := range notices {
		if _, seen := byUser[n.UserID]; !seen {
			order = append(order, n.UserID)
		}
		byUser[n.UserID] = append(byUser[n.UserID], n)
	}
	p := &userPass{s: s, ctx: ctx}
	for _, user := range order {
		p.sendUser(user, byUser[user])
	}
	if p.sentAny { // one write for the pass: the card shows that sending works
		wctx, cancel := s.writeCtx(ctx)
		if _, err := s.st.SetUserTelegramBotSendState(wctx, "", s.now()); err != nil {
			s.log.Warn("telegram: save people's bot send state", "code", "user_telegram_state_store_failed", "err", err)
		}
		cancel()
	}
	return len(notices), nil
}

// writeCtx is a context for a write that must happen even when the pass was cut short: what a send did is recorded either way.
func (s *Service) writeCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), userStoreTimeout)
}

// halted says whether the pass has stopped; a pass whose context ended stops with its notices due at once.
func (p *userPass) halted() bool {
	if p.hold == nil && p.ctx.Err() != nil {
		p.hold = &userHold{until: p.s.now()}
	}
	return p.hold != nil
}

// stop ends the pass: what is not sent yet goes back to the queue at until, no attempt spent. The first reason stays.
func (p *userPass) stop(until time.Time) {
	if p.hold == nil {
		p.hold = &userHold{until: until}
	}
}

func (p *userPass) panelLang() string {
	if p.lang == "" {
		l, _ := p.s.panel(p.ctx)
		p.lang = string(l)
	}
	return p.lang
}

// token opens the token of the people's bot once per pass; false (and the pass stops) when there is none to use.
func (p *userPass) token() bool {
	if p.gotTok {
		return true
	}
	s := p.s
	b, err := s.st.UserTelegramBot(p.ctx)
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.log.Warn("telegram: people's notices wait: no bot is set", "code", "user_telegram_no_bot")
	case err != nil:
		s.log.Warn("telegram: read people's bot", "code", "user_telegram_bot_read_failed", "err", err)
	case s.userBotIsOwners(p.ctx, b.BotID):
		s.log.Warn("telegram: people's notices wait: the bot is the owner's own", "code", "user_telegram_same_as_owner")
	default:
		if tok, ok := s.userToken(b); ok {
			p.tok, p.gotTok = tok, true
			return true
		}
	}
	p.stop(s.now().Add(userHoldPause))
	return false
}

// sendUser sends the notices of one person: each chat of theirs gets one message that gathers what it is to receive.
func (p *userPass) sendUser(user string, notices []store.UserNotice) {
	s := p.s
	rows := make([]*userRow, 0, len(notices))
	for _, n := range notices {
		rows = append(rows, &userRow{n: n, refs: s.parseRefs(n)})
	}
	defer func() { p.settle(rows) }()
	if p.halted() {
		return
	}

	var live []*userRow
	for _, r := range rows {
		k, known := s.userKinds()[r.n.Kind]
		if !known {
			s.log.Warn("telegram: a notice of a kind the sender does not know is dropped", "code", "user_telegram_kind_unknown", "kind", clip(r.n.Kind, 40))
			p.end(r, store.UserNoticeDropped)
			continue
		}
		r.kind = k
		if k.maxAge > 0 && s.now().Sub(r.n.CreatedAt) > k.maxAge {
			switch {
			case len(r.refs) > 0:
				p.end(r, store.UserNoticeSent)
			case r.n.Kind == userKindBroadcast:
				p.end(r, store.UserNoticeDropped) // not "stale": the app of the person still shows it
			default:
				p.end(r, store.UserNoticeSkippedStale)
			}
			continue
		}
		if k.fresh != nil {
			fresh, err := k.fresh(p.ctx, s, r.n)
			switch {
			case err != nil:
				s.log.Warn("telegram: check whether a notice is still true", "code", "user_telegram_fresh_check_failed", "kind", r.n.Kind, "err", err)
				r.holdUntil = s.now().Add(userHoldPause)
			case !fresh:
				// A retry whose notice already reached a chat is not stale for the store: the message is out there, and "sent" is
				// what lets an incident's edit row ("restored") rewrite it. Nothing went anywhere yet: it is skipped.
				if len(r.refs) > 0 {
					p.end(r, store.UserNoticeSent)
				} else {
					p.end(r, store.UserNoticeSkippedStale)
				}
				continue
			}
		}
		live = append(live, r)
	}
	if len(live) == 0 {
		return
	}
	chats, err := s.st.UserTelegramChats(p.ctx, user)
	if err != nil {
		s.log.Warn("telegram: read people's chats", "code", "user_telegram_chat_read_failed", "err", err)
		for _, r := range live {
			r.holdUntil = s.now().Add(userHoldPause)
		}
		return
	}
	if len(chats) > 0 && !p.token() {
		return
	}
	for _, c := range chats {
		if p.halted() {
			return
		}
		p.sendChat(c, live)
	}
}

// sendChat sends one chat what is due to it from rows: one message (more when it is too long for one). An incident alert is a
// message of its own, so that its refs name nothing else and its edit ("restored") rewrites only it; the edit of one goes to the
// message that was sent, not as a new one.
func (p *userPass) sendChat(c store.UserTelegramChat, rows []*userRow) {
	var rest []*userRow
	for _, r := range rows {
		switch {
		case r.n.Kind == userKindBroadcast:
			p.sendChatLines(c, []*userRow{r})
		case r.n.Kind != userKindIncident && r.n.Kind != userKindKeyDown:
			rest = append(rest, r)
		case parseUserParams(r.n.ParamsJSON)["edit"] != nil:
			p.editIncident(c, r)
		default:
			p.sendChatLines(c, []*userRow{r})
		}
		if p.halted() {
			return
		}
	}
	p.sendChatLines(c, rest)
}

// sendChatLines is the gluing: what rows holds for the chat goes in as few messages as fit.
func (p *userPass) sendChatLines(c store.UserTelegramChat, rows []*userRow) {
	s := p.s
	var lines []string
	var lineRows []*userRow
	for _, r := range rows {
		if !r.sendable() {
			continue
		}
		if _, got := r.refs[c.ID]; got {
			continue // a retry: this chat has it already
		}
		if c.Muted && r.n.Kind == userKindBroadcast {
			continue // a chat that holds announcements: no message, and a row with no other chat ends as "unlinked", not "sent"
		}
		soft := isSoftIncident(r.n)
		text := r.n.ApprovalText
		if soft {
			text = "" // the owner's words (approval_text, incident_own) are for the people hit
		}
		if text == "" {
			params := parseUserParams(r.n.ParamsJSON)
			if params == nil {
				params = userParams{}
			}
			if r.n.Kind == userKindIncident && !soft {
				inc, ok := p.incidentSettings()
				if !ok {
					r.holdUntil = s.now().Add(userHoldPause)
					continue
				}
				params["incident_own"] = inc.Own
				params["incident_template"] = float64(inc.Template) // as parsed JSON numbers are
				r.snap = map[string]any{"incident_template": inc.Template, "incident_own": inc.Own}
			}
			text = r.kind.text(userLang(c.Lang, p.panelLang()), params)
		}
		if text == "" {
			r.dead = true
			continue
		}
		lines = append(lines, escapeUserText(text))
		lineRows = append(lineRows, r)
	}
	if len(lines) == 0 {
		return
	}
	chat, err := s.openChatID(c)
	if err != nil {
		s.log.Warn("telegram: open people's chat", "code", "user_telegram_chat_open_failed", "err", err)
		for _, r := range lineRows {
			r.dead = true
		}
		return
	}
	for _, msg := range chunk(lines) {
		var in []*userRow
		loud := false
		for _, i := range msg.lineIndexes {
			in = append(in, lineRows[i])
			loud = loud || (lineRows[i].n.Loud && !isSoftIncident(lineRows[i].n)) // a soft incident never makes a sound
		}
		if !s.userPace(p.ctx, c.ID) {
			p.halted()
			return
		}
		sctx, cancel := context.WithTimeout(p.ctx, userSendTimeout)
		id, err := s.uapi.sendNotice(sctx, p.tok, chat, msg.text, !loud)
		cancel()
		if err == nil {
			p.sentAny = true
			for _, r := range in {
				r.refs[c.ID] = id
			}
			wctx, cancel := s.writeCtx(p.ctx)
			if err := s.st.SetUserTelegramChatLastSent(wctx, c.UserID, c.ID, s.now()); err != nil && !errors.Is(err, store.ErrNotFound) {
				s.log.Warn("telegram: save people's chat delivery", "code", "user_telegram_last_sent_failed", "err", err)
			}
			cancel()
			continue
		}
		if !p.sendFailed(err, c, in, lineRows) {
			return
		}
	}
}

// editIncident rewrites the alert in a chat that got it. Telegram refusing the edit (the message was deleted, is too old, did not
// change) leaves nothing to do for that chat: it counts as done and the other chats go on. 429, a refused token, a gone chat and
// 5xx take the way of every send.
func (p *userPass) editIncident(c store.UserTelegramChat, r *userRow) {
	params := parseUserParams(r.n.ParamsJSON)
	edits, _ := params["edit"].(map[string]any)
	id, _ := edits[c.ID].(float64) // only the chats that got the original
	if _, done := r.refs[c.ID]; done || !r.sendable() || id <= 0 {
		return
	}
	s := p.s
	chat, err := s.openChatID(c)
	if err != nil {
		s.log.Warn("telegram: open people's chat", "code", "user_telegram_chat_open_failed", "err", err)
		r.dead = true
		return
	}
	if !s.userPace(p.ctx, c.ID) {
		p.halted()
		return
	}
	_, err = s.uapi.card(p.ctx, p.tok, chat, int64(id), escapeUserText(r.kind.text(userLang(c.Lang, p.panelLang()), params)), nil)
	var ae *apiError
	switch {
	case err == nil:
		p.sentAny = true
	case errors.As(err, &ae) && !ae.Transport && ae.Status < 500 && ae.Status != http.StatusTooManyRequests && ae.code() != "unauthorized" && !ae.chatGone():
	default:
		p.sendFailed(err, c, []*userRow{r}, []*userRow{r})
		return
	}
	r.refs[c.ID] = int64(id)
}

// sendFailed handles a failed send of one message (the rows in) to a chat and says whether the chat's next message may still be
// tried; all are the rows the chat was to get.
func (p *userPass) sendFailed(err error, c store.UserTelegramChat, in, all []*userRow) (goOn bool) {
	s := p.s
	var ae *apiError
	errors.As(err, &ae)
	switch {
	case p.ctx.Err() != nil:
		p.halted()
		return false
	case ae != nil && !ae.Transport && ae.Status == http.StatusTooManyRequests:
		wait := retryAfterWait(ae.RetryAfter)
		s.log.Warn("telegram: people's bot is rate limited", "code", "user_telegram_rate_limited", "retry_in", wait.String())
		p.stop(s.now().Add(wait))
		return false
	case ae != nil && !ae.Transport && ae.code() == "unauthorized":
		s.log.Warn("telegram: the people's bot token is refused", "code", "user_telegram_unauthorized")
		wctx, cancel := s.writeCtx(p.ctx)
		if _, err := s.st.SetUserTelegramBotSendState(wctx, "unauthorized", time.Time{}); err != nil {
			s.log.Warn("telegram: save people's bot send state", "code", "user_telegram_state_store_failed", "err", err)
		}
		cancel()
		p.stop(s.now().Add(userHoldPause))
		return false
	case ae != nil && ae.chatGone():
		s.log.Info("telegram: a people's chat cannot be written to, it is forgotten", "code", "user_telegram_chat_gone")
		wctx, cancel := s.writeCtx(p.ctx)
		s.unlinkBlocked(wctx, c.ChatMAC)
		cancel()
		return false
	case ae != nil && !ae.Transport && ae.Status >= 400 && ae.Status < 500:
		s.log.Warn("telegram: a people's message is refused", "code", "user_telegram_message_refused", "status", ae.Status)
		for _, r := range in {
			r.dead = true
		}
		return true
	}
	s.log.Warn("telegram: a people's message did not go, it will be tried again", "code", "user_telegram_send_failed", "reason", errCode(err))
	for _, r := range all { // the rest of this chat's messages are not tried now: it would fail the same way
		if _, got := r.refs[c.ID]; !got {
			r.retry = true
		}
	}
	return false
}

// settle writes down how each notice of a person ended, or puts it back in the queue.
func (p *userPass) settle(rows []*userRow) {
	s := p.s
	for _, r := range rows {
		if r.done {
			continue
		}
		hold := r.holdUntil
		if p.hold != nil && p.hold.until.After(hold) {
			hold = p.hold.until
		}
		switch {
		case !hold.IsZero(): // not its fault: it keeps its attempts
			p.requeue(r, r.n.Attempts, hold)
		case r.retry:
			attempts := r.n.Attempts + 1
			if attempts >= userMaxAttempts {
				s.log.Warn("telegram: a people's notice is dropped after its last attempt", "code", "user_telegram_notice_dropped", "kind", r.n.Kind)
				p.end(r, store.UserNoticeDropped)
				continue
			}
			p.requeue(r, attempts, s.now().Add(time.Duration(1<<(attempts-1))*time.Minute)) // 1, 2, 4 ... 64 minutes
		case len(r.refs) > 0:
			p.end(r, store.UserNoticeSent)
		case r.dead:
			p.end(r, store.UserNoticeDropped)
		default: // no chat is left to tell
			p.end(r, store.UserNoticeUnlinked)
		}
	}
}

// end finishes a notice with a result.
func (p *userPass) end(r *userRow, result string) {
	s := p.s
	r.done = true
	wctx, cancel := s.writeCtx(p.ctx)
	defer cancel()
	ok, err := s.st.FinishUserNoticeWith(wctx, r.n.ID, r.n.LeaseID, s.now(), result, len(r.refs), refsJSON(r.refs), r.snap)
	s.logWrite(ok, err)
}

// requeue gives a notice back to the queue to be tried at due.
func (p *userPass) requeue(r *userRow, attempts int, due time.Time) {
	s := p.s
	r.done = true
	wctx, cancel := s.writeCtx(p.ctx)
	defer cancel()
	ok, err := s.st.RetryUserNotice(wctx, r.n.ID, r.n.LeaseID, due, attempts, refsJSON(r.refs))
	s.logWrite(ok, err)
}

func (s *Service) logWrite(ok bool, err error) {
	switch {
	case err != nil:
		s.log.Warn("telegram: save a people's notice", "code", "user_telegram_notice_store_failed", "err", err)
	case !ok:
		s.log.Warn("telegram: a people's notice was taken by another worker while it was sent", "code", "user_telegram_lease_lost")
	}
}

// incidentSettings is the owner's own text of the incident alert ("" for the template) and the template, read once per pass; false when
// the read failed.
func (p *userPass) incidentSettings() (store.UserIncidentSettings, bool) {
	if !p.incRead {
		global, err := p.s.st.UserNotifySettings(p.ctx)
		if err != nil {
			p.s.log.Warn("telegram: read the settings of the incident alert", "code", "user_telegram_incident_settings_failed", "err", err)
			return store.UserIncidentSettings{}, false
		}
		p.inc, p.incRead = store.ResolveUserIncidentSettings(global), true
	}
	return p.inc, true
}

// parseRefs reads the message ids a notice has so far.
func (s *Service) parseRefs(n store.UserNotice) map[string]int64 {
	refs := map[string]int64{}
	if err := json.Unmarshal([]byte(n.TGMessageRefs), &refs); err != nil || refs == nil {
		return map[string]int64{}
	}
	return refs
}

func refsJSON(refs map[string]int64) string {
	b, err := json.Marshal(refs)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// userPace waits until the bot and the chat may send again: 20 messages a second from the bot, one a second to a chat. false when
// ctx ended while it waited.
func (s *Service) userPace(ctx context.Context, chat string) bool {
	s.userPaceMu.Lock()
	now := s.now()
	at := now
	if s.userBotNext.After(at) {
		at = s.userBotNext
	}
	if next := s.userChatNext[chat]; next.After(at) {
		at = next
	}
	s.userBotNext, s.userChatNext[chat] = at.Add(userBotGap), at.Add(userChatGap)
	if len(s.userChatNext) > 256 { // the map holds only the chats that were sent to lately
		for id, next := range s.userChatNext {
			if !next.After(now) {
				delete(s.userChatNext, id)
			}
		}
	}
	s.userPaceMu.Unlock()
	if d := at.Sub(now); d > 0 {
		return s.wait(ctx, d, nil)
	}
	return ctx.Err() == nil
}

// escapeUserText makes text safe for parse_mode HTML: the notices are plain text, whoever wrote them.
var escapeUserText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace
