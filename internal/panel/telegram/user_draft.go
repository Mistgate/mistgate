package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// The drafts of the notices to people, for the owner (spec 1, 7 and 15). A kind in mode ask makes rows with approval pending; this
// file puts them in front of the owner in his admin bot as one card per draft, with the buttons "Send" and "Don't send", and carries
// out the press. It also ends what nobody answered: after the time the setting "drafts" gives (30 minutes) the draft burns, or goes
// out by itself when the owner switched that on, and the card shows how it ended either way.
//
// The card is a user_draft row (store/user_draft.go). The rows of a draft are the truth: a card is closed when none of them waits any
// more, whoever decided it (a button, the clock, a second owner), and then every copy of the card is edited to say how it ended.
// A draft is shown once: the row of the card exists before anything is sent, so a restart or a second isolate finds it, and a pass
// that was cut short sends only the copies that are still missing. At-least-once like the other senders: a crash between Telegram's
// answer and the write of the message id sends that one card again.
//
// The card names no person, link, chat or address: the number of people, the kind, and the text as one of them reads it (the label
// of a device, which may be a person's name, is left out). The VPS runs the pass in a loop (userDraftLoop); the edge runs it once a
// tick (UserDrafts), where the long poll of the owner's bot goes on while a card is open, so a press is heard within a minute.
//
// A press is believed only when it comes from the private chat of an admin who is linked to the panel as its owner, on the very
// message that was sent to that admin for that draft; the draft is found by its id, not trusted from the button, and answered
// once: a second press finds it closed and changes nothing.

const (
	userDraftEvery   = 15 * time.Second // the VPS loop looks at the drafts this often
	userDraftSettle  = 20 * time.Second // rows made less than this ago may still be joined by more of the same kind: they wait
	userDraftShowMax = 5                // cards sent by one pass: the rest waits for the next
	userDraftLease   = "user-draft"
	userDraftGiveUp  = 6 * time.Hour // a decided card whose edit keeps failing is closed this long after it was decided

	draftData = "ud" // callback_data is "ud:<action code>:<draft id>", at most 64 bytes
)

// draftAction is a button of the card. A new button is one more line here and its words. "e" decides nothing: it only tells the owner
// to reply to the card with the text (handleDraftReply).
type draftAction struct {
	code     string   // the part of callback_data that names the button
	label    userText // the words on the button
	approval string   // what pressing it does to the rows of the draft
	audit    string   // the audit action of the press
}

var draftActions = []draftAction{
	{"s", draftSend, store.UserNoticeApprovalApproved, "user_draft_send"},
	{"n", draftSkip, store.UserNoticeApprovalDismissed, "user_draft_dismiss"},
	{"e", draftEdit, "", ""},
}

// userDraftHold is how long a pass holds its lease (a crash frees it after this). The pass itself stops userStoreTimeout sooner, so
// that the writes of what it did (the id of a card that went out) still end inside the lease. A variable for the tests.
var userDraftHold = 45 * time.Second

// userDraftLoop is the VPS pass: the drafts are looked at every few seconds (one read when there is nothing to do).
func (s *Service) userDraftLoop(ctx context.Context) {
	var purgeAt time.Time // the retention of the journal runs once an hour, again in a minute while a run left some to remove
	for ctx.Err() == nil {
		if now := s.now(); !now.Before(purgeAt) {
			purgeAt = now.Add(userJournalEvery)
			if more, err := s.PurgeUserJournal(ctx); err != nil && ctx.Err() == nil {
				s.draftWarn("user_journal_purge_failed", err)
			} else if more {
				purgeAt = now.Add(time.Minute)
			}
		}
		if err := s.userDraftPass(ctx); err != nil && ctx.Err() == nil {
			s.draftWarn("user_draft_pass_failed", err)
		}
		s.wait(ctx, userDraftEvery, nil)
	}
}

// The retention of the journal runs once an hour. The VPS loop keeps the time of its next run in itself; the edge tick calls it only
// in minute UserJournalMinute of the hour (as the health retention does in minute 17), so a tick of any other minute costs nothing,
// and a run is the read of the setting, one read of what is due (store.PurgeUserJournal) and the deletes when there is something.
// A second isolate in the same minute only deletes what is gone already.
const (
	userJournalEvery  = time.Hour
	UserJournalMinute = 23
)

// PurgeUserJournal removes what the journal keeps past its retention (the setting "journal", 30 days unless the owner set it); more
// says a page limit stopped it.
func (s *Service) PurgeUserJournal(ctx context.Context) (more bool, err error) {
	settings, err := s.st.UserNotifySettings(ctx)
	if err != nil {
		return false, err
	}
	days := store.ResolveUserJournalSettings(settings).Days
	return s.st.PurgeUserJournal(ctx, s.now(), days)
}

// UserDrafts is the edge tick's pass: with no draft waiting and no card open it is one read. While a card is open the queue of the
// owner's bot is read first, without waiting, and the presses in it are carried out before anything is burned or sent, so a press
// that came in time is not lost to the clock; the long poll of the tick stays last.
func (s *Service) UserDrafts(ctx context.Context) error {
	pending, open, err := s.st.UserDraftWork(ctx)
	if err != nil {
		return err
	}
	settle := true
	if open {
		if err := s.pollAdminLinkTimeout(ctx, 0); err != nil {
			// The queue was not read (the poll is held by another isolate, Telegram or the database failed, a press has to be
			// heard again): a press in it may be in time, so nothing is burned in this tick. What is overdue goes in the next.
			s.draftWarn("user_draft_poll_failed", err)
			settle = false
		}
	}
	return s.draftPass(ctx, pending, open, settle)
}

func (s *Service) draftWarn(code string, err error) {
	s.log.Warn("telegram: drafts of the notices to people", "code", code, "err", err)
}

// settleDrafts ends the drafts that waited ttl: they burn, or go out when auto_send is on.
func (s *Service) settleDrafts(ctx context.Context, set store.UserDraftSettings, now time.Time) error {
	action, n, err := "user_draft_expire", int64(0), error(nil)
	if set.AutoSend {
		action = "user_draft_auto_send"
		n, err = s.st.ApproveOverdueUserNotices(ctx, now, set.TTL)
	} else {
		n, err = s.st.ExpireUserNoticeApprovals(ctx, now, set.TTL)
	}
	if err == nil && n > 0 {
		s.auditAs(ctx, "system", action, map[string]any{"count": n}, "")
	}
	return err
}

// userDraftPass ends the drafts that waited too long, shows the new ones to the owner and closes the cards that are decided.
func (s *Service) userDraftPass(ctx context.Context) error {
	pending, open, err := s.st.UserDraftWork(ctx)
	if err != nil {
		return err
	}
	return s.draftPass(ctx, pending, open, true)
}

func (s *Service) draftPass(ctx context.Context, pending, open, settle bool) error {
	if !pending && !open {
		return nil
	}
	global, err := s.st.UserNotifySettings(ctx)
	if err != nil {
		return err
	}
	set := store.ResolveUserDraftSettings(global)
	now := s.now()
	if pending && settle { // the rows of a draft that nobody answered: a single guarded statement, safe without the lease
		if err := s.settleDrafts(ctx, set, now); err != nil {
			return err
		}
	}
	holder, leaseAt := store.NewID("lease_"), s.now()
	if taken, err := s.st.TakeLease(ctx, userDraftLease, holder, userDraftHold, leaseAt); err != nil || !taken {
		return err
	}
	defer s.releaseDraftLease(ctx, holder)
	// The lease runs out userDraftHold after leaseAt, whatever the calls above took. The calls to Telegram take up to 20 seconds
	// each: the pass is cut short while the lease is still its own, with the time for the writes of what it did left.
	budget := leaseAt.Add(userDraftHold - userStoreTimeout).Sub(s.now())
	if budget <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	tok, haveTok := s.token(ctx)
	var links []store.TelegramLinkRow
	owner := false // somebody to show a card to
	if haveTok {
		if links, err = s.st.TelegramLinks(ctx); err != nil {
			return err
		}
		for _, l := range links {
			owner = owner || (l.Enabled && l.Role == store.RoleOwner)
		}
	}
	if pending && owner { // with nobody to show it to the rows stay as they are and burn in their time
		if err := s.st.GroupUserDrafts(ctx, now, now.Add(-userDraftSettle)); err != nil {
			return err
		}
	}
	// Two reads, each with its own limit: the cards that are shown and still wait are not read at all, and the decided ones that
	// cannot be closed yet do not crowd out the new ones.
	var work []store.UserDraft
	if open {
		if work, err = s.st.DecidedUserDrafts(ctx); err != nil {
			return err
		}
	}
	if pending && owner {
		fresh, err := s.st.UnshownUserDrafts(ctx, userDraftShowMax)
		if err != nil {
			return err
		}
		work = append(work, fresh...)
	}
	lang := s.draftLang(ctx)
	for _, d := range work {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.syncDraft(ctx, tok, lang, set, d, links); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) releaseDraftLease(ctx context.Context, holder string) {
	wctx, cancel := s.writeCtx(ctx)
	defer cancel()
	if err := s.st.ReleaseLease(wctx, userDraftLease, holder); err != nil {
		s.draftWarn("user_draft_lease_release_failed", err)
	}
}

// draftLang is the language of the cards: the panel's own, as the owner reads it.
func (s *Service) draftLang(ctx context.Context) string {
	l, _ := s.panel(ctx)
	return userLang(string(l), "en")
}

// ---- the card

// parseDraftMsgs reads the ids of the card's messages, admin id -> message id (0: Telegram refused that copy).
func parseDraftMsgs(raw string) map[string]int64 {
	msgs := map[string]int64{}
	if json.Unmarshal([]byte(raw), &msgs) != nil || msgs == nil {
		return map[string]int64{}
	}
	return msgs
}

// draftText is the card: the kind, the number of people, one example of the text as a person reads it and a last line (the time it
// burns while it is open, or how it ended). The label of a device is dropped from the example: it often holds a person's name, and
// the card names nobody.
func (s *Service) draftText(ctx context.Context, lang string, d store.UserDraft, people int, last string) string {
	text := "<b>" + draftHead.in(lang) + ": " + escapeUserText(draftLabel(d.Kind, lang)) + "</b>\n"
	hit := people - d.Informed // the soft incident (not hit, warned) is told apart from the people hit only while it waits
	if d.Informed > 0 {
		text += draftAffected.in(lang) + ": " + strconv.Itoa(hit) + "\n" + draftInformed.in(lang) + ": " + strconv.Itoa(d.Informed)
	} else {
		text += draftPeople.in(lang) + ": " + strconv.Itoa(people)
	}
	sample := d.Text
	var inc store.UserIncidentSettings
	if sample == "" && d.Kind == userKindIncident { // what the sender will say: the owner's own words of the incident, else the template
		global, _ := s.st.UserNotifySettings(ctx)
		inc = store.ResolveUserIncidentSettings(global)
		sample = inc.Own
	}
	if sample == "" {
		if k, known := s.userKinds()[d.Kind]; known && k.text != nil {
			p := parseUserParams(d.Sample)
			if p == nil {
				p = userParams{}
			}
			delete(p, "name")
			if d.Kind == userKindIncident {
				p["incident_template"] = float64(inc.Template)
			}
			sample = k.text(lang, p)
		}
	}
	if sample != "" && (d.Informed == 0 || hit > 0) { // a draft of the warned only has no text of the owner's to show
		text += "\n\n" + draftExample.in(lang) + "\n" + escapeUserText(sample)
	}
	if d.Informed > 0 {
		text += "\n\n" + draftOthers.in(lang) + "\n" + escapeUserText(incidentText(lang, userParams{"soft": 1}))
	}
	return text + "\n\n" + last
}

// draftEnds is the last line of an open card: when it burns, or goes out by itself.
func draftEnds(lang string, set store.UserDraftSettings, d store.UserDraft) string {
	t := draftBurns
	if set.AutoSend {
		t = draftAuto
	}
	return fmt.Sprintf(t.in(lang), d.CreatedAt.Add(set.TTL).UTC().Format("15:04"))
}

// draftButtons are the buttons of an open card.
func draftButtons(lang, id string) (row []tgButton) {
	for _, a := range draftActions {
		row = append(row, tgButton{Text: a.label.in(lang), Data: draftData + ":" + a.code + ":" + id})
	}
	return row
}

// draftLabel names a kind for the owner: its words, or its own id when it has none.
func draftLabel(kind, lang string) string {
	for _, k := range draftKinds {
		if k.kind == kind {
			return k.label.in(lang)
		}
	}
	return kind
}

// draftResult is how a draft ended, and how many people it was about.
func draftResult(d store.UserDraft) (outcome string, people int) {
	switch {
	case d.Outcome != "":
		return d.Outcome, d.People
	case d.Approved > 0:
		return store.UserDraftSent, d.Approved
	case d.Expired > 0:
		return store.UserDraftExpired, d.Expired
	}
	return store.UserDraftDismissed, 0
}

func draftStatus(lang, outcome string, people int) string {
	switch outcome {
	case store.UserDraftSent:
		return fmt.Sprintf(draftSent.in(lang), people)
	case store.UserDraftExpired:
		return draftExpired.in(lang)
	}
	return draftDismissed.in(lang)
}

// syncDraft makes every owner's copy of a card what the draft is now. An open draft is sent to the owners that have no copy; the
// draft counts as shown when each has one (or Telegram refused it for good), else the next pass sends the rest. A draft that is
// decided (nothing of it waits: a button, the clock or a second owner did it) has every copy edited to say how it ended, and the card
// is closed; when an owner's press decided it (by is that owner, recorded with the decision), the copies of the other owners also say that it was decided in another chat. A copy that cannot be reached now (Telegram is down) leaves the card as it is for the next pass; one that never can be
// (the chat or the message is gone) is let go. links is empty when there is no bot.
func (s *Service) syncDraft(ctx context.Context, tok vault.Redacted, lang string, set store.UserDraftSettings, d store.UserDraft, links []store.TelegramLinkRow) error {
	open := d.Pending > 0
	outcome, people := draftResult(d)
	last := draftStatus(lang, outcome, people)
	var row []tgButton
	if open {
		people, last, row = d.Pending, draftEnds(lang, set, d), draftButtons(lang, d.ID)
	}
	if len(d.ID) > 40 { // callback_data is 64 bytes at most: a button that does not fit cannot be answered, so no card is sent
		links = nil
	}
	text, msgs, done := s.draftText(ctx, lang, d, people, last), parseDraftMsgs(d.Msgs), true
	by := draftDecidedBy(msgs) // the admin whose press decided it, as the press recorded it in the same batch as the decision
	// The owner may press a button while this pass is busy with the copies of the other owners, and the press decides and closes the
	// draft with the copies it knew. When that is so, no more are sent: the copies there are, this pass's own included, are edited.
	// A read that fails says nothing about it, so then nothing is sent: the pass stops and the next one looks again.
	decided := func() (stop bool, err error) {
		if !open {
			return false, nil
		}
		cur, err := s.st.UserDraft(ctx, d.ID)
		if err != nil || cur.Pending > 0 {
			return err != nil, err
		}
		merged := parseDraftMsgs(cur.Msgs) // what the press recorded (who decided) stays; the copies this pass knows of are put over it
		for k, v := range msgs {
			merged[k] = v
		}
		b, _ := json.Marshal(merged)
		cur.Msgs = string(b)
		return true, s.syncDraft(ctx, tok, lang, set, cur, links)
	}
	for _, l := range links {
		id, has := msgs[l.AdminID]
		switch {
		case open && !has && l.Enabled && l.Role == store.RoleOwner:
			id = 0
		case !open && has && id != 0:
		default:
			continue
		}
		if stop, err := decided(); stop {
			return err
		}
		copyText := text
		if !open && by != "" && l.AdminID != by { // the card in the chat of another owner says where it was decided
			copyText += "\n" + draftElsewhere.in(lang)
		}
		sent, err := s.api.card(ctx, tok, l.ChatID, id, copyText, row)
		switch {
		case err == nil:
			msgs[l.AdminID] = sent
		case cardRefused(err):
			msgs[l.AdminID] = 0 // Telegram will never take this: no copy there
		default:
			s.draftWarn("user_draft_card_failed", err)
			done = false
		}
		if _, recorded := msgs[l.AdminID]; open && recorded {
			// at once, not after the other owners: a press on this card is believed only when its id is on record
			if err := s.saveDraftMsgs(ctx, d.ID, msgs, time.Time{}); err != nil {
				return err
			}
		}
	}
	if stop, err := decided(); stop {
		return err
	}
	wctx, cancel := s.writeCtx(ctx)
	defer cancel()
	var err error
	switch {
	case open:
		if done {
			err = s.saveDraftMsgs(ctx, d.ID, msgs, s.now())
		}
	case done:
		_, err = s.st.CloseUserDraft(wctx, d.ID, outcome, people, s.now())
	case d.DecidedAt.IsZero(): // the clock of giving up starts when the first try fails, not when the draft was made
		err = s.st.MarkUserDraftDecided(wctx, d.ID, s.now())
	case s.now().Sub(d.DecidedAt) >= userDraftGiveUp:
		_, err = s.st.CloseUserDraft(wctx, d.ID, outcome, people, s.now())
	}
	if err != nil {
		s.draftWarn("user_draft_store_failed", err)
	}
	return nil
}

// draftDecidedBy is the admin id the press recorded in msgs (store.UserDraftDecidedByKey), "" when the clock or no press decided it.
func draftDecidedBy(msgs map[string]int64) string {
	for k := range msgs {
		if id, ok := strings.CutPrefix(k, store.UserDraftDecidedByKey); ok {
			return id
		}
	}
	return ""
}

// cardRefused says that Telegram will never take this card (the chat or the message is gone): trying again does not help.
func cardRefused(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && !ae.Transport && ae.Status >= 400 && ae.Status < 500 && ae.Status != http.StatusTooManyRequests && ae.Status != http.StatusUnauthorized
}

// saveDraftMsgs records the ids of the card's messages (and, when every owner has one, that it is shown). It is written in a context
// of its own: the pass may have run out of time just after Telegram took a card, and the id of that card must not be lost.
func (s *Service) saveDraftMsgs(ctx context.Context, id string, msgs map[string]int64, shown time.Time) error {
	wctx, cancel := s.writeCtx(ctx)
	defer cancel()
	b, _ := json.Marshal(msgs)
	return s.st.SetUserDraftShown(wctx, id, string(b), shown)
}

// ---- the press of a button

// parseDraftData reads "ud:<code>:<draft id>"; ok is false for anything else, a data of another feature or one that is too long.
func parseDraftData(data string) (a draftAction, id string, ok bool) {
	parts := strings.SplitN(data, ":", 3)
	if len(data) > 64 || len(parts) != 3 || parts[0] != draftData || parts[2] == "" {
		return a, "", false
	}
	for _, a := range draftActions {
		if a.code == parts[1] {
			return a, parts[2], true
		}
	}
	return a, "", false
}

// handleCallback carries out the press of a button. Whatever is not a press of a draft's button from the private chat of the owner
// of this panel is ignored without an answer: a stranger learns nothing, and the data of a button proves nothing by itself, so the
// draft is looked up by its id and must have sent its card to this admin as this very message.
func (s *Service) handleCallback(ctx context.Context, tok vault.Redacted, q tgCallback) error {
	act, id, ok := parseDraftData(q.Data)
	m := q.Message
	if !ok || m == nil || m.Chat.Type != "private" || q.From.ID != m.Chat.ID {
		return nil
	}
	link, err := s.st.TelegramLinkByChat(ctx, m.Chat.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if link.Role != store.RoleOwner {
		return nil
	}
	lang := s.draftLang(ctx)
	// Answering stops the spinner of the button. A press that waited long (the edge polls once a minute) may be too old for
	// Telegram to take the answer, which changes nothing here.
	answer := func(text string) { _ = s.api.answerCallback(ctx, tok, q.ID, text, false) }
	d, err := s.st.UserDraft(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		answer(draftGone.in(lang))
		return nil
	}
	if err != nil {
		return err
	}
	msg, recorded := parseDraftMsgs(d.Msgs)[link.AdminID]
	if !recorded && s.now().Sub(time.Unix(m.Date, 0)) < userDraftHold {
		// The card may have gone out a moment before its id was written, which the pass that sent it does within its lease: the
		// press is kept in the queue and heard again. After that the card is one that was never recorded (its write failed and
		// the next pass sent another), and it is answered "gone" so that it does not hold up the queue.
		return errors.New("the id of the card is not on record yet")
	}
	if m.MessageID == 0 || msg != m.MessageID {
		answer(draftGone.in(lang))
		return nil
	}
	if act.code == "e" && d.Outcome == "" && d.Pending > 0 { // changes nothing: the text comes in a reply to this card
		_ = s.api.answerCallback(ctx, tok, q.ID, draftEditHint.in(lang), true)
		return nil
	}
	if d.Outcome == "" && d.Pending > 0 { // a draft that is decided or closed keeps what it has: a second press changes nothing
		global, err := s.st.UserNotifySettings(ctx)
		if err != nil {
			return err
		}
		set, now := store.ResolveUserDraftSettings(global), s.now()
		n, err := s.st.DecideUserDraftBy(ctx, id, act.approval, now, set.TTL, link.AdminID)
		if err == nil && n == 0 { // too late, by the time the press was heard: what the deadline does stands, not the button
			err = s.settleDrafts(ctx, set, now)
		}
		if err == nil {
			d, err = s.st.UserDraft(ctx, id)
		}
		if err != nil {
			s.draftWarn("user_draft_decide_failed", err)
			return err
		}
		if n > 0 { // this press decided it: the decision recorded who (DecideUserDraftBy), the copies of the other owners say so
			s.auditAs(ctx, link.AdminID, act.audit, map[string]any{"kind": d.Kind, "count": n}, store.AuditBot)
		}
	}
	outcome, people := draftResult(d)
	answer(draftStatus(lang, outcome, people))
	if d.Outcome == "" && d.Pending == 0 {
		links, _ := s.st.TelegramLinks(ctx)
		_ = s.syncDraft(ctx, tok, lang, store.UserDraftSettings{}, d, links) // decided: it reads nothing, and edits what it can
	}
	return nil
}

// handleDraftReply carries out a reply to a card: the text of the reply becomes the text of the draft (the people read it instead of
// the template, the card shows it), the last reply wins. It says true when the message was this, a reply of a linked owner's private
// chat to a card of a draft, open or not; anything else (a stranger, another chat, a reply to a message that is no card) is false,
// and handleMessage goes on with it. A reply that is refused (a draft that is gone, a text that is too long or has a link) is
// answered with the reason and stores nothing.
func (s *Service) handleDraftReply(ctx context.Context, tok vault.Redacted, m tgMessage) (bool, error) {
	if m.Chat.Type != "private" || m.From == nil || m.From.ID != m.Chat.ID {
		return false, nil
	}
	link, err := s.st.TelegramLinkByChat(ctx, m.Chat.ID)
	if errors.Is(err, store.ErrNotFound) || err == nil && link.Role != store.RoleOwner {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	d, err := s.st.UserDraftByCard(ctx, link.AdminID, m.ReplyTo.MessageID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	lang := s.draftLang(ctx)
	say := func(w userText) (bool, error) {
		s.reply(ctx, tok, m.Chat.ID, w.in(lang))
		return true, nil
	}
	if d.Outcome != "" || d.Pending == 0 {
		return say(draftGone)
	}
	if d.Pending == d.Informed { // only soft rows: they always read as their template, so there is nothing to save
		return say(draftSoftOnly)
	}
	global, err := s.st.UserNotifySettings(ctx)
	if err != nil {
		return true, err
	}
	set := store.ResolveUserDraftSettings(global)
	if !s.now().Before(d.CreatedAt.Add(set.TTL)) { // too late, by the time the reply was heard: what the deadline does stands
		if err := s.settleDrafts(ctx, set, s.now()); err != nil {
			return true, err
		}
		return say(draftGone)
	}
	text := strings.TrimSpace(m.Text)
	if n := utf8.RuneCountInString(text); n < 1 || n > 1000 {
		return say(draftLength)
	}
	lower := strings.ToLower(text)
	for _, bad := range []string{"http://", "https://", "www.", "t.me/", "tg://"} {
		if strings.Contains(lower, bad) {
			return say(draftNoLink)
		}
	}
	for _, e := range m.Entities {
		if e.Type == "url" || e.Type == "text_link" {
			return say(draftNoLink)
		}
	}
	if n, err := s.st.SetUserDraftText(ctx, d.ID, text, s.now(), set.TTL); err != nil || n == 0 { // 0: a press or the clock decided it first
		if err != nil {
			return true, err
		}
		return say(draftGone)
	}
	// Every owner's copy shows the new text and keeps its buttons.
	d, err = s.st.UserDraft(ctx, d.ID)
	if err != nil {
		return true, err
	}
	links, err := s.st.TelegramLinks(ctx)
	if err != nil {
		return true, err
	}
	if d.Pending > 0 {
		body, row, msgs := s.draftText(ctx, lang, d, d.Pending, draftEnds(lang, set, d)), draftButtons(lang, d.ID), parseDraftMsgs(d.Msgs)
		for _, l := range links {
			if id := msgs[l.AdminID]; id != 0 && l.Role == store.RoleOwner {
				if _, err := s.api.card(ctx, tok, l.ChatID, id, body, row); err != nil && !cardRefused(err) {
					// The reply stays in the queue and is heard again (it sets the same text and edits the copies again; a copy
					// that has it is "not modified", which is a success), so no owner is left with the old example under "Send".
					s.draftWarn("user_draft_card_failed", err)
					return true, err
				}
			}
		}
	}
	// A press that decided the draft while the copies were edited has had its own edit overwritten: the card says how it ended.
	if cur, err := s.st.UserDraft(ctx, d.ID); err == nil && cur.Pending == 0 {
		_ = s.syncDraft(ctx, tok, lang, set, cur, links)
	}
	return say(draftSaved)
}

// ---- the words, in the five languages of the panel

var (
	draftHead = userText{
		ru: "Черновик уведомления", en: "Notification draft", zh: "通知草稿", tr: "Bildirim taslağı", fa: "پیش‌نویس اعلان",
	}
	draftPeople = userText{ru: "Людей", en: "People", zh: "人数", tr: "Kişi", fa: "تعداد افراد"}
	// draftAffected, draftInformed and draftOthers: the card of an incident with soft rows (store.UserDraft.Informed) counts the people
	// hit and the people warned apart, and shows the second text under "to the others"
	draftAffected = userText{ru: "Затронуты", en: "Affected", zh: "受影响", tr: "Etkilenen", fa: "تحت تأثیر"}
	draftInformed = userText{ru: "Предупреждены", en: "Informed", zh: "已提醒", tr: "Bilgilendirilen", fa: "مطلع‌شده"}
	draftOthers   = userText{ru: "Остальным:", en: "To the others:", zh: "其他人：", tr: "Diğerlerine:", fa: "به بقیه:"}
	// draftExample: what follows is how one of them reads it (the others differ in dates and numbers)
	draftExample = userText{ru: "Пример текста:", en: "Text example:", zh: "文本示例：", tr: "Metin örneği:", fa: "نمونهٔ متن:"}
	draftBurns   = userText{
		ru: "Сгорит в %s UTC, если не ответить",
		en: "Burns at %s UTC if you don’t answer",
		zh: "若不回复，将于 %s UTC 作废",
		tr: "Yanıtlamazsanız %s UTC’de silinir",
		fa: "اگر پاسخ ندهید، ساعت %s UTC حذف می‌شود",
	}
	draftAuto = userText{
		ru: "Уйдёт само в %s UTC, если не ответить",
		en: "Goes out by itself at %s UTC if you don’t answer",
		zh: "若不回复，将于 %s UTC 自动发送",
		tr: "Yanıtlamazsanız %s UTC’de kendiliğinden gönderilir",
		fa: "اگر پاسخ ندهید، ساعت %s UTC خودکار ارسال می‌شود",
	}
	draftEdit     = userText{ru: "Изменить текст", en: "Edit text", zh: "修改文本", tr: "Metni düzenle", fa: "ویرایش متن"}
	draftEditHint = userText{
		ru: "Ответьте на эту карточку своим текстом", en: "Reply to this card with your text", zh: "请回复此卡片，写上您的文本",
		tr: "Bu karta kendi metninizle yanıt verin", fa: "با متن خودتان به این کارت پاسخ دهید",
	}
	draftLength = userText{
		ru: "Текст должен быть от 1 до 1000 символов", en: "The text must be 1 to 1000 characters", zh: "文本须为 1 至 1000 个字符",
		tr: "Metin 1 ile 1000 karakter arasında olmalı", fa: "متن باید بین 1 تا 1000 نویسه باشد",
	}
	draftNoLink   = userText{ru: "В тексте не должно быть ссылок", en: "The text must not contain links", zh: "文本中不能包含链接", tr: "Metin bağlantı içermemeli", fa: "متن نباید پیوند داشته باشد"}
	draftSoftOnly = userText{
		ru: "Этот текст не меняется: предупреждение всегда уходит шаблоном",
		en: "This text cannot be changed: the warning always goes out as the template",
		zh: "此文本无法修改：提醒始终使用模板发送",
		tr: "Bu metin değiştirilemez: uyarı her zaman şablonla gönderilir",
		fa: "این متن تغییر نمی‌کند: هشدار همیشه با الگو ارسال می‌شود",
	}
	draftSaved     = userText{ru: "Текст сохранён", en: "Text saved", zh: "文本已保存", tr: "Metin kaydedildi", fa: "متن ذخیره شد"}
	draftSend      = userText{ru: "Отправить", en: "Send", zh: "发送", tr: "Gönder", fa: "ارسال"}
	draftSkip      = userText{ru: "Не надо", en: "Don’t send", zh: "不发送", tr: "Gönderme", fa: "ارسال نکن"}
	draftSent      = userText{ru: "Отправлено: %d", en: "Sent: %d", zh: "已发送：%d", tr: "Gönderildi: %d", fa: "ارسال شد: %d"}
	draftDismissed = userText{ru: "Не отправлено", en: "Not sent", zh: "未发送", tr: "Gönderilmedi", fa: "ارسال نشد"}
	draftExpired   = userText{ru: "Сгорело, не отправлено", en: "Expired, not sent", zh: "已过期，未发送", tr: "Süresi doldu, gönderilmedi", fa: "منقضی شد، ارسال نشد"}
	draftElsewhere = userText{ru: "Решено в другом чате", en: "Decided in another chat", zh: "已在其他聊天中处理", tr: "Başka bir sohbette karara bağlandı", fa: "در گفتگوی دیگری تصمیم گرفته شد"}
	draftGone      = userText{
		ru: "Этого черновика больше нет", en: "This draft is no longer there", zh: "此草稿已不存在", tr: "Bu taslak artık yok", fa: "این پیش‌نویس دیگر وجود ندارد",
	}

	// draftKinds name the kinds for the owner; a kind that is not here is named by its own id.
	draftKinds = []struct {
		kind  string
		label userText
	}{
		{"incident_key_down", userText{ru: "Сервер ключа недоступен", en: "Key server unavailable", zh: "密钥服务器不可用", tr: "Anahtar sunucusu kullanılamıyor", fa: "سرور کلید در دسترس نیست"}},
		{"incident_all_down", userText{ru: "Проблемы с доступом", en: "Access problems", zh: "访问出现问题", tr: "Erişim sorunu", fa: "مشکل دسترسی"}},
		{"expiry_soon", userText{ru: "Скоро конец срока", en: "Term ends soon", zh: "即将到期", tr: "Süre yakında bitiyor", fa: "پایان نزدیک مدت"}},
		{"expired", userText{ru: "Срок вышел", en: "Term ended", zh: "已到期", tr: "Süre bitti", fa: "مدت تمام شد"}},
		{"quota_warn", userText{ru: "Трафик заканчивается", en: "Traffic running out", zh: "流量即将用尽", tr: "Trafik azalıyor", fa: "ترافیک رو به پایان"}},
		{"quota_over", userText{ru: "Трафик исчерпан", en: "Traffic used up", zh: "流量已用尽", tr: "Trafik bitti", fa: "ترافیک تمام شد"}},
		{"restored", userText{ru: "Доступ восстановлен", en: "Access restored", zh: "访问已恢复", tr: "Erişim geri geldi", fa: "دسترسی بازگشت"}},
		{"link_rotated", userText{ru: "Ссылка сменилась", en: "Link changed", zh: "链接已更换", tr: "Bağlantı değişti", fa: "پیوند تغییر کرد"}},
		{"device_removed", userText{ru: "Устройство отключено", en: "Device removed", zh: "设备已移除", tr: "Cihaz kaldırıldı", fa: "دستگاه حذف شد"}},
		{"awg_reconfig", userText{ru: "Нужен новый ключ AmneziaWG", en: "New AmneziaWG key needed", zh: "需要新的 AmneziaWG 密钥", tr: "Yeni AmneziaWG anahtarı gerekli", fa: "کلید جدید AmneziaWG لازم است"}},
		{"tg_key_changed", userText{ru: "Ключ Telegram сменился", en: "Telegram key changed", zh: "Telegram 密钥已更换", tr: "Telegram anahtarı değişti", fa: "کلید تلگرام تغییر کرد"}},
	}
)
