package telegram

import (
	"context"
	"errors"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The app channel of the people's notices (spec 6a). The app pulls its events in sync, which runs in the public Worker; so the text
// of each event is made here, by the people tick, when the notice is final (approved or needing no approval, due), in the language of
// the person (their Telegram chat's, else the panel's), by the same renderers as the Telegram text, and stored in the row
// (user_notice.app_text). Sync only copies it. A notice that has nothing to show gets "" and is not an event.

const (
	userAppRenderBatch = 50   // notices one pass renders; the rest waits for the next tick
	appTextMaxRunes    = 1000 // the longest text of an event (spec 6a)
)

// RenderUserAppNotices is one pass: with nothing to render it is one read.
func (s *Service) RenderUserAppNotices(ctx context.Context) error {
	rows, err := s.st.UserNoticesToRender(ctx, s.now(), userAppRenderBatch)
	if err != nil || len(rows) == 0 {
		return err
	}
	var errs []error
	var panelLang string
	var inc store.UserIncidentSettings
	var incRead bool
	langs := map[string]string{} // person -> language
	kinds := s.userKinds()
	for _, n := range rows {
		params := parseUserParams(n.ParamsJSON)
		if params == nil {
			params = userParams{}
		}
		soft := isSoftIncident(n)
		text := n.ApprovalText
		if soft {
			text = "" // the owner's words are for the people hit
		}
		k, known := kinds[n.Kind]
		// The sender's own rule, for every row, the owner's own text or not (an approval can come after the incident ended): what is
		// no longer true (an incident that is over) is nothing to show, and "" says so for good. A failed check leaves the row
		// unrendered, for the next tick. A row with no Telegram bit is never leased by the sender, so it is ended here.
		if known && k.fresh != nil {
			fresh, err := k.fresh(ctx, s, n)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if !fresh {
				text, known = "", false
				if n.Channels&store.UserNoticeTelegram == 0 {
					wctx, cancel := s.writeCtx(ctx)
					err := s.st.SkipAppOnlyUserNotice(wctx, n.ID, s.now())
					cancel()
					if err != nil {
						errs = append(errs, err)
						continue
					}
				}
			}
		}
		if known && text == "" && params["edit"] == nil { // the edit of an incident's message is not an event
			lang, known := langs[n.UserID]
			if !known {
				// A failed read of the chats is not "no chat": the language would be the panel's for good. Retry next tick.
				chats, err := s.st.UserTelegramChats(ctx, n.UserID)
				if err != nil {
					errs = append(errs, err)
					continue
				}
				if panelLang == "" {
					l, _ := s.panel(ctx)
					panelLang = string(l)
				}
				lang = userLang("", panelLang)
				if len(chats) > 0 {
					lang = userLang(chats[0].Lang, panelLang)
				}
				langs[n.UserID] = lang
			}
			if n.Kind == userKindIncident && !soft {
				if !incRead { // the owner's own words and the template of the settings, as the sender writes them
					global, err := s.st.UserNotifySettings(ctx)
					if err != nil {
						errs = append(errs, err)
						continue
					}
					inc, incRead = store.ResolveUserIncidentSettings(global), true
				}
				params["incident_own"], params["incident_template"] = inc.Own, float64(inc.Template)
			}
			text = k.text(lang, params)
		}
		if r := []rune(text); len(r) > appTextMaxRunes {
			text = string(r[:appTextMaxRunes])
		}
		wctx, cancel := s.writeCtx(ctx)
		_, err := s.st.SetUserNoticeAppText(wctx, n.ID, text)
		cancel()
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
