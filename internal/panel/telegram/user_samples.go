package telegram

import (
	"strconv"
	"time"

	"github.com/mistgate/mistgate/internal/panel/access"
)

// The kinds the owner's mockup words that have no producer yet (spec step 9: device_limit, torrent, and incident_primary_down, the
// one server of a person that is down). Only the words are here: the producers register the kinds when they arrive.

func deviceLimitText(lang string, p userParams) string {
	n := strconv.FormatInt(max(p.num("limit"), 1), 10)
	return userText{
		ru: "Подключено максимум устройств: " + n + " из " + n + ". Чтобы добавить новое, отключите одно из старых на своей странице",
		en: "You’ve reached the device limit: " + n + " of " + n + ". To add a new one, remove an old device on your page",
		zh: "已达到设备上限：" + n + " 台中的 " + n + " 台。如需添加新设备，请在您的页面上移除一台旧设备",
		tr: "Azami cihaz sayısına ulaştınız: " + n + "/" + n + ". Yenisini eklemek için sayfanızdan eski bir cihazı kaldırın",
		fa: "به حداکثر تعداد دستگاه رسیده‌اید: " + faDigits(n) + " از " + faDigits(n) + ". برای افزودن دستگاه تازه، یکی از دستگاه‌های قبلی را در صفحهٔ خودتان حذف کنید",
	}.in(lang)
}

func incidentPrimaryDownText(lang string, _ userParams) string {
	return userText{
		ru: "Основной сервер сейчас недоступен, работают остальные. Приложение переключится само",
		en: "Your main server is unavailable right now, the others work. The app will switch on its own",
		zh: "您的主服务器暂时不可用，其他服务器正常。应用会自动切换",
		tr: "Ana sunucunuz şu anda kullanılamıyor, diğerleri çalışıyor. Uygulama kendiliğinden geçiş yapacak",
		fa: "سرور اصلی شما اکنون در دسترس نیست و بقیهٔ سرورها کار می‌کنند. برنامه خودش جابه‌جا می‌شود",
	}.in(lang)
}

func torrentText(lang string, _ userParams) string {
	return userText{
		ru: "С вашего доступа скачивали торренты. Правила это запрещают, при повторе доступ могут отключить",
		en: "Torrents were downloaded through your access. The rules forbid this, and access may be turned off if it happens again",
		zh: "有人通过您的访问下载了种子。规则禁止这样做，如再次发生，访问可能会被停用",
		tr: "Erişiminiz üzerinden torrent indirildi. Kurallar bunu yasaklıyor, tekrarlanırsa erişim kapatılabilir",
		fa: "از طریق دسترسی شما تورنت دانلود شده است. قوانین این کار را ممنوع کرده است و در صورت تکرار ممکن است دسترسی قطع شود",
	}.in(lang)
}

// userNoticeSample is one message as a person reads it: key is the kind of notice, or the kind and the variant of it
// (device_removed_name: the owner switched the device's name on; incident_template_2 and _3: the other alerts of the settings; incident_fixed: the edit that closes an incident).
type userNoticeSample struct{ key, text string }

// userNoticeSamples renders every kind the panel can say, with sample params, in a language: what the owner's settings screen shows
// as "so a person will see it". The params are fixed (December 2026, the dates of the mockup), so the texts are the same on every call.
// ponytail: fixed dates; relative to now, and the days and the percent of the owner's settings, when the screen wants them.
func userNoticeSamples(lang string) []userNoticeSample {
	day := func(d int) int64 { return time.Date(2026, time.December, d, 0, 0, 0, 0, time.UTC).Unix() }
	ends := userParams{"expires": float64(day(14)), "days": float64(3)}
	quota := userParams{"quota": float64(100 << 30), "used": float64(80 << 30), "pct": float64(80), "reset": access.ResetMonth, "period": float64(day(1))}
	gone := userParams{"platform": "ios", "last": float64(day(2))}
	named := userParams{"name": "iPhone Alice", "last": float64(day(2))}
	fixed := userParams{"edit": true, "resolved": float64(day(14) + 14*3600 + 32*60)}
	rows := []struct {
		key  string
		text func(string, userParams) string
		p    userParams
	}{
		{"expiry_soon", expirySoonText, ends},
		{"expired", expiredText, ends},
		{"quota_warn", quotaWarnText, quota},
		{"quota_over", quotaOverText, userParams{"quota": float64(100 << 30), "used": float64(100 << 30), "reset": access.ResetMonth, "period": float64(day(1))}},
		{"restored", restoredText, nil},
		{"link_rotated", linkRotatedText, nil},
		{"device_removed", deviceRemovedText, gone},
		{"device_removed_name", deviceRemovedText, named},
		{"awg_reconfig", awgReconfigText, nil},
		{"tg_key_changed", tgKeyChangedText, nil},
		{"device_limit", deviceLimitText, userParams{"limit": float64(5)}},
		{"incident_all_down", incidentText, nil},
		{"incident_template_2", incidentText, userParams{"incident_template": float64(2)}},
		{"incident_template_3", incidentText, userParams{"incident_template": float64(3)}},
		{"incident_fixed", incidentText, fixed},
		{"incident_key_down", incidentKeyDownText, userParams{"alt": true}},
		{"incident_key_down_no_alt", incidentKeyDownText, nil},
		{"incident_key_down_name", incidentKeyDownText, userParams{"alt": true, "name": "Keenetic"}},
		{"incident_key_down_fixed", incidentKeyDownText, fixed},
		{"incident_primary_down", incidentPrimaryDownText, nil},
		{"torrent", torrentText, nil},
	}
	samples := make([]userNoticeSample, len(rows))
	for i, r := range rows {
		samples[i] = userNoticeSample{r.key, r.text(lang, r.p)}
	}
	return samples
}
