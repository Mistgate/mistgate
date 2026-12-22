package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The status notices to people (spec 6): expiry_soon, expired, quota_warn, quota_over and restored. The producer here only decides
// what to ask of the store (one read of the settings, then ProduceUserStatusNotices does the work in SQL: who, which event, once);
// the kinds below say how a row reads and whether it is still true when its turn to be sent comes.

const (
	userStatusEvery     = time.Minute // the producers look at the state this often
	userStatusPage      = 100         // rows of one kind made by one call: the rest waits for the next
	userStatusRounds    = 10          // calls in a row of the VPS loop while pages come back full
	userAWGEveryMinutes = 5           // awg_reconfig is looked for in every fifth minute
)

// userStatusLoop is the VPS producer: a pass a minute, and more at once while a pass finds a full page.
func (s *Service) userStatusLoop(ctx context.Context) {
	for ctx.Err() == nil {
		for range userStatusRounds {
			more, err := s.produceUserStatus(ctx)
			if err != nil && ctx.Err() == nil {
				s.log.Warn("telegram: people's status notices pass failed", "code", "user_telegram_status_pass_failed", "err", err)
			}
			if err != nil || !more {
				break
			}
		}
		for range userStatusRounds {
			more, err := s.produceUserIncidents(ctx)
			if err != nil && ctx.Err() == nil {
				s.log.Warn("telegram: people's incidents pass failed", "code", "user_telegram_incidents_pass_failed", "err", err)
			}
			if err != nil || !more {
				break
			}
		}
		s.wait(ctx, userStatusEvery, nil)
	}
}

// ProduceUserStatus is the edge tick's pass: with no chat of a person it is one read; else the settings are read and one batch
// inserts what is missing. What does not fit in the page is made by the next tick.
func (s *Service) ProduceUserStatus(ctx context.Context) error {
	_, err := s.produceUserStatus(ctx)
	return err
}

// produceUserStatus is one pass; more says a page came back full.
func (s *Service) produceUserStatus(ctx context.Context) (more bool, err error) {
	has, err := s.st.HasUserTelegramChats(ctx)
	if err != nil || !has {
		return false, err
	}
	global, err := s.st.UserNotifySettings(ctx)
	if err != nil {
		return false, err
	}
	now := s.now()
	plan := map[string]store.UserNoticeKindSettings{}
	for _, kind := range store.UserStatusKinds {
		// the check of the AmneziaWG keys is every 5 minutes, fixed (spec 6): the minute of the wall clock, so the edge, which keeps
		// no state between ticks, and the VPS loop agree. A pass that skips that minute waits for the next one; the 24 hours of look-back absorb it.
		if kind == "awg_reconfig" && now.Unix()/60%userAWGEveryMinutes != 0 {
			continue
		}
		if set, ok := store.ResolveUserNoticeKind(kind, global, nil); ok {
			plan[kind] = set
		}
	}
	made, err := s.st.ProduceUserStatusNotices(ctx, now, userStatusPage, plan)
	if err != nil {
		return false, err
	}
	for kind, n := range made {
		if n > 0 {
			s.log.Info("telegram: people's status notices queued", "code", "user_telegram_status_queued", "kind", kind, "count", n)
		}
		more = more || n >= userStatusPage
	}
	return more, nil
}

// userStatusKinds are the kinds of notice that tell a person about the term and the traffic of their access.
func userStatusKinds() map[string]userKind {
	return map[string]userKind{
		"expiry_soon": {text: expirySoonText, fresh: freshExpirySoon},
		"expired":     {text: expiredText, fresh: freshExpired},
		"quota_warn":  {text: quotaWarnText, fresh: freshQuotaWarn},
		"quota_over":  {text: quotaOverText, fresh: freshQuotaOver},
		"restored":    {text: restoredText, fresh: freshRestored, maxAge: 24 * time.Hour}, // "works again" is news for a day
	}
}

// ---- is it still true

// userView is what a person's access is at now: the status the panel computes (the sweep may not have run yet), the start of
// the quota period and what was used in it.
type userView struct {
	status      string
	periodStart int64
	used        uint64
	st          store.AccessUserState
}

func viewUser(st store.AccessUserState, now time.Time) userView {
	ps, reset := access.AdvancePeriod(st.QuotaReset, st.PeriodStart, now)
	used := st.UsedBytes
	if reset {
		used = 0
	}
	return userView{status: access.ComputeStatus(st.Disabled, st.ExpiresAt, st.QuotaBytes, used, now), periodStart: ps.Unix(), used: used, st: st}
}

// userViewOf reads the person of a notice; ok is false when there is none any more (the notice is stale).
func (s *Service) userViewOf(ctx context.Context, n store.UserNotice) (v userView, ok bool, err error) {
	states, err := s.st.Access().UserStates(ctx, []string{n.UserID})
	if err != nil || len(states) == 0 {
		return userView{}, false, err
	}
	return viewUser(states[0], s.now()), true, nil
}

// freshWith runs check on the person's view of the notice.
func freshWith(check func(v userView, p userParams) bool) func(context.Context, *Service, store.UserNotice) (bool, error) {
	return func(ctx context.Context, s *Service, n store.UserNotice) (bool, error) {
		v, ok, err := s.userViewOf(ctx, n)
		if err != nil || !ok {
			return false, err
		}
		return check(v, parseUserParams(n.ParamsJSON)), nil
	}
}

// the term is still the one the notice was made for
func sameTerm(v userView, p userParams) bool {
	return !v.st.ExpiresAt.IsZero() && v.st.ExpiresAt.Unix() == p.num("expires")
}

var (
	// "ends soon" does not go after a renewal, nor once the term has ended
	freshExpirySoon = freshWith(func(v userView, p userParams) bool {
		return sameTerm(v, p) && (v.status == access.StatusActive || v.status == access.StatusLimited)
	})
	freshExpired = freshWith(func(v userView, p userParams) bool { return sameTerm(v, p) && v.status == access.StatusExpired })
	// a new period (the usage is reset) or a raised quota takes the warning back, and so does running out: that is quota_over's
	freshQuotaWarn = freshWith(func(v userView, p userParams) bool {
		return v.status == access.StatusActive && v.periodStart == p.num("period") && v.st.QuotaBytes > 0 &&
			v.used*100 >= v.st.QuotaBytes*uint64(p.num("pct"))
	})
	freshQuotaOver = freshWith(func(v userView, p userParams) bool {
		return v.status == access.StatusLimited && v.periodStart == p.num("period")
	})
	freshRestored = freshWith(func(v userView, _ userParams) bool { return v.status == access.StatusActive })
)

func parseUserParams(raw string) userParams {
	var p userParams
	_ = json.Unmarshal([]byte(raw), &p)
	return p
}

// num is a whole number of the params (JSON numbers arrive as float64, exact up to 2^53); 0 when it is missing.
func (p userParams) num(key string) int64 {
	f, _ := p[key].(float64)
	return int64(f)
}

func (p userParams) str(key string) string {
	s, _ := p[key].(string)
	return s
}

// ---- how it reads

func expirySoonText(lang string, p userParams) string {
	exp := p.num("expires")
	if exp == 0 {
		return ""
	}
	days, date := userDays(lang, int(max(p.num("days"), 1))), userDate(lang, exp)
	return userText{
		ru: "Доступ закончится через " + days + ", " + date + ". Чтобы продлить, напишите тому, кто вас подключил",
		en: "Your access ends in " + days + ", on " + date + ". To extend it, contact the person who set it up for you",
		zh: "您的访问将在 " + days + "后（" + date + "）到期。如需续期，请联系为您开通的人",
		tr: "Erişiminiz " + days + " sonra, " + date + " tarihinde sona erecek. Uzatmak için sizi bağlayan kişiyle iletişime geçin",
		fa: "دسترسی شما " + days + " دیگر، " + date + "، به پایان می‌رسد. برای تمدید با کسی که شما را متصل کرده است تماس بگیرید",
	}.in(lang)
}

func expiredText(lang string, p userParams) string {
	exp := p.num("expires")
	if exp == 0 {
		return ""
	}
	date := userDate(lang, exp)
	return userText{
		ru: "Доступ закончился " + date + ". Устройства не подключатся, пока его не продлят",
		en: "Your access ended on " + date + ". Devices won’t connect until it’s extended",
		zh: "您的访问已于 " + date + "到期。续期之前设备将无法连接",
		tr: "Erişiminiz " + date + " tarihinde sona erdi. Uzatılana kadar cihazlar bağlanamaz",
		fa: "دسترسی شما در " + date + " به پایان رسید. تا زمانی که تمدید نشود، دستگاه‌ها متصل نمی‌شوند",
	}.in(lang)
}

func quotaWarnText(lang string, p userParams) string {
	quota := p.num("quota")
	if quota <= 0 {
		return ""
	}
	pct := strconv.FormatInt(max(p.num("used")*100/quota, p.num("pct")), 10)
	used, total := userGB(lang, p.num("used")), userGB(lang, quota)
	base := userText{
		ru: "Потрачено " + pct + "% трафика: " + used + " из " + total,
		en: "You’ve used " + pct + "% of your data: " + used + " of " + total,
		zh: "流量已使用 " + pct + "%：" + total + " 中的 " + used,
		tr: "Trafiğinizin %" + pct + " kadarı kullanıldı: " + total + " içinden " + used,
		fa: faDigits(pct) + "٪ از ترافیک شما مصرف شده است: " + used + " از " + total,
	}.in(lang)
	next := userNextPeriod(p)
	if next == 0 { // a quota that never starts over has no new period to name
		return base
	}
	date := userDate(lang, next)
	tail := userText{
		ru: "Новый период начнётся " + date,
		en: "A new period starts on " + date,
		zh: "新周期将于 " + date + "开始",
		tr: "Yeni dönem " + date + " tarihinde başlayacak",
		fa: "دوره جدید در " + date + " آغاز می‌شود",
	}.in(lang)
	if lang == "zh" {
		return base + "。" + tail
	}
	return base + ". " + tail
}

func quotaOverText(lang string, p userParams) string {
	if next := userNextPeriod(p); next != 0 {
		date := userDate(lang, next)
		return userText{
			ru: "Трафик на этот период закончился. Доступ вернётся " + date + " или раньше, если лимит увеличат",
			en: "Your data for this period has run out. Access returns on " + date + ", or sooner if the limit is raised",
			zh: "本周期流量已用完。访问将于 " + date + "恢复，若提高限额则会更早恢复",
			tr: "Bu dönemlik trafiğiniz bitti. Erişim " + date + " tarihinde geri gelir, limit artırılırsa daha erken",
			fa: "ترافیک این دوره تمام شد. دسترسی در " + date + " برمی‌گردد، یا زودتر اگر محدودیت افزایش یابد",
		}.in(lang)
	}
	return userText{ // a quota that never starts over: only a higher limit brings access back
		ru: "Трафик закончился. Доступ вернётся, если лимит увеличат",
		en: "Your data has run out. Access returns if the limit is raised",
		zh: "流量已用完。若提高限额，访问将恢复",
		tr: "Trafiğiniz bitti. Limit artırılırsa erişim geri gelir",
		fa: "ترافیک شما تمام شد. اگر محدودیت افزایش یابد، دسترسی برمی‌گردد",
	}.in(lang)
}

func restoredText(lang string, _ userParams) string {
	return userText{
		ru: "Доступ снова работает. Если устройство не подключается, откройте приложение и обновите его",
		en: "Your access works again. If a device doesn’t connect, open the app and refresh it",
		zh: "您的访问已恢复。如果设备无法连接，请打开应用并刷新",
		tr: "Erişiminiz yeniden çalışıyor. Bir cihaz bağlanmazsa uygulamayı açıp yenileyin",
		fa: "دسترسی شما دوباره کار می‌کند. اگر دستگاهی متصل نشد، برنامه را باز کنید و آن را به‌روزرسانی کنید",
	}.in(lang)
}

// userNextPeriod is when the quota period of the notice ends and a new one starts (a unix time); 0 when the quota never starts over.
func userNextPeriod(p userParams) int64 {
	next := access.NextReset(p.str("reset"), time.Unix(p.num("period"), 0))
	if next.IsZero() {
		return 0
	}
	return next.Unix()
}

// ---- numbers and dates in the language of the chat

var (
	ruMonths = [12]string{"января", "февраля", "марта", "апреля", "мая", "июня", "июля", "августа", "сентября", "октября", "ноября", "декабря"}
	enMonths = [12]string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}
	trMonths = [12]string{"Ocak", "Şubat", "Mart", "Nisan", "Mayıs", "Haziran", "Temmuz", "Ağustos", "Eylül", "Ekim", "Kasım", "Aralık"}
	faMonths = [12]string{"ژانویه", "فوریه", "مارس", "آوریل", "مه", "ژوئن", "ژوئیه", "اوت", "سپتامبر", "اکتبر", "نوامبر", "دسامبر"}
)

// userDate is a day ("14 декабря", "December 14", "12 月 14 日") of the unix time, in UTC like the periods of the quota.
func userDate(lang string, unixTime int64) string {
	t := time.Unix(unixTime, 0).UTC()
	d, m := t.Day(), int(t.Month())-1
	switch lang {
	case "ru":
		return fmt.Sprintf("%d %s", d, ruMonths[m])
	case "zh":
		return fmt.Sprintf("%d 月 %d 日", m+1, d)
	case "tr":
		return fmt.Sprintf("%d %s", d, trMonths[m])
	case "fa":
		return faDigits(strconv.Itoa(d)) + " " + faMonths[m]
	}
	return fmt.Sprintf("%s %d", enMonths[m], d)
}

// userDays is a number of days with its noun ("1 день", "3 дня", "5 дней").
func userDays(lang string, n int) string {
	switch lang {
	case "ru":
		noun := "дней"
		if n%100 < 11 || n%100 > 14 {
			switch n % 10 {
			case 1:
				noun = "день"
			case 2, 3, 4:
				noun = "дня"
			}
		}
		return fmt.Sprintf("%d %s", n, noun)
	case "zh":
		return fmt.Sprintf("%d 天", n)
	case "tr":
		return fmt.Sprintf("%d gün", n)
	case "fa":
		return faDigits(strconv.Itoa(n)) + " روز"
	}
	if n == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%d days", n)
}

// userGB is an amount of traffic in gigabytes (2^30 bytes, as the quota is entered): one decimal below 10, none above, the
// decimal mark and the unit of the language.
func userGB(lang string, bytes int64) string {
	v := float64(bytes) / (1 << 30)
	if v >= 10 {
		v = math.Round(v)
	} else {
		v = math.Round(v*10) / 10
	}
	s := strconv.FormatFloat(v, 'f', -1, 64)
	switch lang {
	case "ru":
		return strings.Replace(s, ".", ",", 1) + " ГБ"
	case "tr":
		return strings.Replace(s, ".", ",", 1) + " GB"
	case "fa":
		return faDigits(strings.Replace(s, ".", "٫", 1)) + " گیگابایت"
	}
	return s + " GB"
}

// faDigits writes the digits of s the way Persian does.
func faDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return '۰' + (r - '0')
		}
		return r
	}, s)
}
