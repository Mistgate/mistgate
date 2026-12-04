package telegram

import (
	"strings"
	"testing"
)

// mockupTexts are the message texts of the owner's mockup (design/notifications-mockups, PnNt.dc.html, the MSG object), word for
// word: key, ru, en, zh. The mockup is the owner's wording; a text of the sender that drifts from it fails here. The incident templates
// 2 and 3 are not here: they come from the owner's decision of 2026-12-04 (#114), not from the mockup.
var mockupTexts = []struct{ key, ru, en, zh string }{
	{"welcome", "Готово, уведомления подключены. Этот бот никогда не присылает ссылок и ничего не спрашивает. /stop — отключить этот чат, /mute — без объявлений", "Done, notifications are on. This bot never sends links and never asks you for anything. /stop turns off this chat, /mute turns off announcements", "已完成，通知已开启。本机器人从不发送链接，也不会向您索取任何信息。/stop 关闭此聊天，/mute 关闭公告"},
	{"new_chat", "К этому доступу подключили ещё один Telegram. Если это были не вы, отключите его на своей странице", "Another Telegram account was connected to this access. If it wasn’t you, disconnect it on your page", "有另一个 Telegram 账号连接到了此访问。如果不是您本人，请在您的页面上将其断开"},
	{"expiry_soon", "Доступ закончится через 3 дня, 14 декабря. Чтобы продлить, напишите тому, кто вас подключил", "Your access ends in 3 days, on December 14. To extend it, contact the person who set it up for you", "您的访问将在 3 天后（12 月 14 日）到期。如需续期，请联系为您开通的人"},
	{"expired", "Доступ закончился 14 декабря. Устройства не подключатся, пока его не продлят", "Your access ended on December 14. Devices won’t connect until it’s extended", "您的访问已于 12 月 14 日到期。续期之前设备将无法连接"},
	{"quota_warn", "Потрачено 80% трафика: 80 ГБ из 100 ГБ. Новый период начнётся 1 января", "You’ve used 80% of your data: 80 GB of 100 GB. A new period starts on January 1", "流量已使用 80%：100 GB 中的 80 GB。新周期将于 1 月 1 日开始"},
	{"quota_over", "Трафик на этот период закончился. Доступ вернётся 1 января или раньше, если лимит увеличат", "Your data for this period has run out. Access returns on January 1, or sooner if the limit is raised", "本周期流量已用完。访问将于 1 月 1 日恢复，若提高限额则会更早恢复"},
	{"restored", "Доступ снова работает. Если устройство не подключается, откройте приложение и обновите его", "Your access works again. If a device doesn’t connect, open the app and refresh it", "您的访问已恢复。如果设备无法连接，请打开应用并刷新"},
	{"link_rotated", "Адрес вашего доступа сменился, старый больше не работает. Новый пришлёт тот, кто вас подключил: этот бот ссылок не присылает", "The address of your access has changed and the old one no longer works. The person who set it up will send you the new one: this bot never sends links", "您的访问地址已更换，旧地址已失效。为您开通的人会发给您新地址：本机器人从不发送链接"},
	{"device_removed", "Устройство отключено: iPhone, был в сети 2 декабря. Если это ошибка, напишите тому, кто вас подключил", "A device was disconnected: iPhone, last online on December 2. If this is a mistake, contact the person who set it up for you", "一台设备已被断开：iPhone，最后在线时间 12 月 2 日。如有误，请联系为您开通的人"},
	{"device_removed_name", "Устройство отключено: «iPhone Alice», был в сети 2 декабря. Если это ошибка, напишите тому, кто вас подключил", "A device was disconnected: “iPhone Alice”, last online on December 2. If this is a mistake, contact the person who set it up for you", "一台设备已被断开：“iPhone Alice”，最后在线时间 12 月 2 日。如有误，请联系为您开通的人"},
	{"awg_reconfig", "Ключ для AmneziaWG устарел. Скачайте его заново на своей странице, иначе это устройство не подключится", "Your AmneziaWG key is out of date. Download it again on your page, or this device won’t connect", "您的 AmneziaWG 密钥已过期。请在您的页面上重新下载，否则该设备将无法连接"},
	{"tg_key_changed", "Ключ для Telegram сменился. Новый есть на вашей странице", "Your Telegram key has changed. The new one is on your page", "您的 Telegram 密钥已更换。新密钥在您的页面上"},
	{"device_limit", "Подключено максимум устройств: 5 из 5. Чтобы добавить новое, отключите одно из старых на своей странице", "You’ve reached the device limit: 5 of 5. To add a new one, remove an old device on your page", "已达到设备上限：5 台中的 5 台。如需添加新设备，请在您的页面上移除一台旧设备"},
	{"incident_all_down", "Есть проблемы с доступом. Уже чиним, напишем, когда заработает", "There are problems with access. We’re fixing it and will let you know when it works", "访问出现问题，正在修复，恢复后会通知您"},
	{"incident_fixed", "Доступ восстановлен в 14:32. Если устройство не подключилось само, переподключите его", "Access was restored at 14:32. If a device didn’t reconnect on its own, reconnect it", "访问已于 14:32 恢复。如果设备没有自动重连，请手动重新连接"},
	{"incident_primary_down", "Основной сервер сейчас недоступен, работают остальные. Приложение переключится само", "Your main server is unavailable right now, the others work. The app will switch on its own", "您的主服务器暂时不可用，其他服务器正常。应用会自动切换"},
	{"torrent", "С вашего доступа скачивали торренты. Правила это запрещают, при повторе доступ могут отключить", "Torrents were downloaded through your access. The rules forbid this, and access may be turned off if it happens again", "有人通过您的访问下载了种子。规则禁止这样做，如再次发生，访问可能会被停用"},
}

func TestUserTextsAreTheMockups(t *testing.T) {
	for _, lang := range []string{"ru", "en", "zh"} {
		got := map[string]string{"welcome": userWelcome.in(lang), "new_chat": userNewChat.in(lang)}
		for _, s := range userNoticeSamples(lang) {
			got[s.key] = s.text
		}
		for _, m := range mockupTexts {
			want := map[string]string{"ru": m.ru, "en": m.en, "zh": m.zh}[lang]
			if got[m.key] != want {
				t.Errorf("%s/%s:\n got  %q\n want %q", m.key, lang, got[m.key], want)
			}
		}
	}
}

// Every key reads on all five languages, with no link in it: the bot never sends one.
func TestUserTextsAllLanguagesNoLinks(t *testing.T) {
	first := userNoticeSamples("en")
	if len(first) != 17 { // the 13 kinds, device_removed_name, incident_template_2 and _3, incident_fixed
		t.Fatalf("%d samples", len(first))
	}
	for _, lang := range []string{"ru", "en", "zh", "tr", "fa"} {
		samples := userNoticeSamples(lang)
		if len(samples) != len(first) {
			t.Fatalf("%s: %d samples, en has %d", lang, len(samples), len(first))
		}
		texts := []string{userWelcome.in(lang), userNewChat.in(lang), userBadCode.in(lang), userTaken.in(lang), userStopped.in(lang),
			userMuted.in(lang), userUnmuted.in(lang), userTest.in(lang), userLimitText(lang, 3), incidentSoft.in(lang)}
		for n, s := range samples {
			if s.key != first[n].key {
				t.Errorf("%s: sample %d is %q, en has %q", lang, n, s.key, first[n].key)
			}
			if s.text == "" {
				t.Errorf("%s/%s: empty", s.key, lang)
			}
			texts = append(texts, s.text)
		}
		for _, text := range texts {
			low := strings.ToLower(text)
			for _, link := range []string{"http", "www.", "t.me", "tg://", "://"} {
				if strings.Contains(low, link) {
					t.Errorf("%s: a link (%q) in %q", lang, link, text)
				}
			}
		}
	}
}
