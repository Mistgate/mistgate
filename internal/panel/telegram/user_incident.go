package telegram

import (
	"context"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/userapp"
)

// The incident notice to people (spec 8): one message when every server of a person is down, and the edit of that same message
// when access is back. The detector and the rows are in the store (store/user_incident.go); here is how they read, when the alert
// is still true, and the pass that asks the store for them.

const userKindIncident = "incident_all_down"

func userIncidentKinds() map[string]userKind {
	return map[string]userKind{userKindIncident: {text: incidentText, fresh: freshIncident}}
}

// freshIncident: the alert goes only while its incident is open ("we are fixing it" after the fix is a lie; ask mode can approve it
// late). The edit is what says it is over, so it is always fresh.
func freshIncident(ctx context.Context, s *Service, n store.UserNotice) (bool, error) {
	if parseUserParams(n.ParamsJSON)["edit"] != nil {
		return true, nil
	}
	return s.st.UserIncidentOpen(ctx, n.IncidentID, n.UserID)
}

// incidentSoft is the notice to a person who is not hit but whose group or fleet is (store.UserIncidentSoftParams). It is the same
// for every one of them: the owner's own text and "Изменить текст" reach only the people hit.
var incidentSoft = textOf(userapp.IncidentSoft)

// isSoftIncident says whether a notice is the soft incident: it gets no words of the owner's and goes out silently.
func isSoftIncident(n store.UserNotice) bool {
	return n.Kind == userKindIncident && parseUserParams(n.ParamsJSON)["soft"] != nil
}

// incidentText is the alert, or for a row with "edit" the line that replaces it. The alert is the owner's own text when the sender
// put one in params (incident_own), else the template of the settings (incident_template: 1 as is, 2 short, 3 calming; no template, or one out of range, reads as 1).
func incidentText(lang string, p userParams) string {
	if p["edit"] != nil {
		at := time.Unix(p.num("resolved")+p.num("tz")*60, 0).UTC().Format("15:04") // tz: minutes east of UTC
		return userText{
			ru: "Доступ восстановлен в " + at + ". Если устройство не подключилось само, переподключите его",
			en: "Access was restored at " + at + ". If a device didn’t reconnect on its own, reconnect it",
			zh: "访问已于 " + at + " 恢复。如果设备没有自动重连，请手动重新连接",
			tr: "Erişim " + at + " itibarıyla geri geldi. Cihazınız kendiliğinden bağlanmadıysa yeniden bağlayın",
			fa: "دسترسی ساعت " + at + " برگشت. اگر دستگاه خودش وصل نشد، آن را دوباره وصل کنید",
		}.in(lang)
	}
	return userapp.IncidentAlert(lang, p["soft"] != nil, p.str("incident_own"), p.num("incident_template"))
}

// incidentTemplates are the three built-in alerts of the settings, in the order of "template". Neutral words: no link, no question, no command.
var incidentTemplates = [3]userText{textOf(userapp.IncidentTemplates[0]), textOf(userapp.IncidentTemplates[1]), textOf(userapp.IncidentTemplates[2])}

// textOf is the five words of the userapp package (ru, en, zh, tr, fa) as the sender's userText.
func textOf(a [5]string) userText { return userText{ru: a[0], en: a[1], zh: a[2], tr: a[3], fa: a[4]} }

// ProduceUserIncidents is the edge tick's pass: with no person who can be told and nothing open or lately closed it is one read.
func (s *Service) ProduceUserIncidents(ctx context.Context) error {
	_, err := s.produceUserIncidents(ctx)
	return err
}

// produceUserIncidents is one pass; more says a page came back full.
func (s *Service) produceUserIncidents(ctx context.Context) (more bool, err error) {
	now := s.now()
	work, err := s.st.UserIncidentWork(ctx, now)
	if err != nil || !work {
		return false, err
	}
	global, err := s.st.UserNotifySettings(ctx)
	if err != nil {
		return false, err
	}
	kind, _ := store.ResolveUserNoticeKind(userKindIncident, global, nil)
	opened, resolved, edits, err := s.st.ProduceUserIncidents(ctx, now, userStatusPage, kind, store.ResolveUserIncidentSettings(global))
	if err != nil {
		return false, err
	}
	if opened+resolved+edits > 0 {
		s.log.Info("telegram: people's incidents processed", "code", "user_telegram_incidents_processed", "opened", opened, "resolved", resolved, "edits", edits)
	}
	return opened >= userStatusPage || resolved >= userStatusPage || edits >= userStatusPage, nil
}
