package telegram

import (
	"context"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The incident notice to people (spec 8): one message when every server of a person is down, and the edit of that same message
// when access is back. The detector and the rows are in the store (store/user_incident.go); here is how they read, when the alert
// is still true, and the pass that asks the store for them.

const userKindIncident = "incident_all_down"
const userKindKeyDown = "incident_key_down"

// Key-down alert parameters are {"device": id, "since": unix, "nodes": [node IDs],
// "alt": bool, "name": label}. Recovery rows add "edit", "resolved", and "tz".
func userIncidentKinds() map[string]userKind {
	return map[string]userKind{
		userKindIncident: {text: incidentText, fresh: freshIncident},
		userKindKeyDown:  {text: incidentKeyDownText, fresh: freshKeyDown},
	}
}

func freshKeyDown(ctx context.Context, s *Service, n store.UserNotice) (bool, error) {
	if strings.HasSuffix(n.Dedupe, ":resolved") {
		return true, nil
	}
	return s.st.KeyDownStill(ctx, n)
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
var incidentSoft = userText{
	ru: "Возможны перебои с доступом. Уже чиним, напишем, когда заработает",
	en: "Access may be interrupted. We are fixing it and will write when it works again",
	zh: "访问可能会出现中断。我们正在修复，恢复后会通知您",
	tr: "Erişimde kesintiler olabilir. Düzeltiyoruz, çalışınca yazacağız",
	fa: "ممکن است در دسترسی وقفه پیش بیاید. در حال رفع آن هستیم و وقتی کار کرد خبر می‌دهیم",
}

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
	if p["soft"] != nil { // the person is not hit, their group or fleet is: no words of the owner's, and no word of "problems"
		return incidentSoft.in(lang)
	}
	if own := p.str("incident_own"); own != "" {
		return own
	}
	t := p.num("incident_template")
	if t < 1 || t > int64(len(incidentTemplates)) {
		t = 1
	}
	return incidentTemplates[t-1].in(lang)
}

// incidentTemplates are the three built-in alerts of the settings, in the order of "template". Neutral words: no link, no question, no command.
var incidentTemplates = [3]userText{
	{
		ru: "Есть проблемы с доступом. Уже чиним, напишем, когда заработает",
		en: "There are problems with access. We’re fixing it and will let you know when it works",
		zh: "访问出现问题，正在修复，恢复后会通知您",
		tr: "Erişimde sorun var. Düzeltiyoruz, çalışınca yazacağız",
		fa: "در دسترسی مشکل وجود دارد. در حال رفع آن هستیم و وقتی کار کرد خبر می‌دهیم",
	},
	{
		ru: "Доступ временно не работает. Чиним, скоро вернём",
		en: "Access is temporarily down. We are fixing it and will bring it back soon",
		zh: "访问暂时不可用。我们正在修复，很快恢复",
		tr: "Erişim geçici olarak çalışmıyor. Düzeltiyoruz, yakında geri getireceğiz",
		fa: "دسترسی موقتاً کار نمی‌کند. در حال رفع آن هستیم و به‌زودی برمی‌گردد",
	},
	{
		ru: "Сбой на нашей стороне, с вашим устройством всё в порядке, ничего менять не нужно. Напишем, когда доступ вернётся",
		en: "The failure is on our side. Your device is fine and you do not need to change anything. We will write when access is back",
		zh: "故障出在我们这边，您的设备一切正常，无需做任何更改。访问恢复后我们会通知您",
		tr: "Arıza bizim tarafımızda, cihazınız sorunsuz, hiçbir şeyi değiştirmeniz gerekmiyor. Erişim geri geldiğinde yazacağız",
		fa: "مشکل از سمت ماست، دستگاه شما سالم است و لازم نیست چیزی را تغییر دهید. وقتی دسترسی برگشت خبر می‌دهیم",
	},
}

// ProduceUserIncidents is the edge tick's pass: with no person who can be told and nothing open or lately closed it is one read.
func (s *Service) ProduceUserIncidents(ctx context.Context) error {
	_, err := s.produceUserIncidents(ctx)
	return err
}

// produceUserIncidents is one pass; more says a page came back full.
func (s *Service) produceUserIncidents(ctx context.Context) (more bool, err error) {
	now := s.now()
	work, keyWork, err := s.st.UserNoticeWork(ctx, now)
	if err != nil || !work && !keyWork {
		return false, err
	}
	global, err := s.st.UserNotifySettings(ctx)
	if err != nil {
		return false, err
	}
	kind, _ := store.ResolveUserNoticeKind(userKindIncident, global, nil)
	if work {
		opened, resolved, edits, e := s.st.ProduceUserIncidents(ctx, now, userStatusPage, kind, store.ResolveUserIncidentSettings(global))
		if e != nil {
			return false, e
		}
		if opened+resolved+edits > 0 {
			s.log.Info("telegram: people's incidents processed", "code", "user_telegram_incidents_processed", "opened", opened, "resolved", resolved, "edits", edits)
		}
		more = opened >= userStatusPage || resolved >= userStatusPage || edits >= userStatusPage
	}
	keyKind, _ := store.ResolveUserNoticeKind(userKindKeyDown, global, nil)
	if keyWork && keyKind.Mode != "off" {
		opened, resolved, e := s.st.ProduceUserKeyDown(ctx, now, keyKind)
		if e != nil {
			return more, e
		}
		if opened+resolved > 0 {
			s.log.Info("telegram: people's key incidents processed", "code", "user_telegram_key_incidents_processed", "opened", opened, "resolved", resolved)
		}
	}
	return more, nil
}
