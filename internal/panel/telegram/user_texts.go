package telegram

import (
	"strconv"
	"strings"
)

// What the bot of the people says. Neutral words (access, device, service), no link and no question: the bot never sends a link
// and never asks for anything, and says so in its first message. Five languages like the panel; every key has all five.

// userLanguages are the languages of the messages to a chat, the panel's own (instance.Languages).
var userLanguages = map[string]bool{"ru": true, "en": true, "zh": true, "tr": true, "fa": true}

// userLang picks the language of a chat from Telegram's language_code ("ru", "pt-BR", "zh-hans" ...): the part before the dash when
// the panel speaks it, else fallback (the panel's language).
func userLang(code, fallback string) string {
	for i := 0; i < len(code); i++ {
		if code[i] == '-' || code[i] == '_' {
			code = code[:i]
			break
		}
	}
	if code = strings.ToLower(code); userLanguages[code] {
		return code
	}
	if userLanguages[fallback] {
		return fallback
	}
	return "en"
}

// userText is one message in the five languages; the language of a chat that is none of them gets English.
type userText struct{ ru, en, zh, tr, fa string }

func (t userText) in(lang string) string {
	switch lang {
	case "ru":
		return t.ru
	case "zh":
		return t.zh
	case "tr":
		return t.tr
	case "fa":
		return t.fa
	}
	return t.en
}

var (
	userWelcome = userText{
		ru: "Готово, уведомления подключены. Этот бот никогда не присылает ссылок и ничего не спрашивает. /stop — отключить этот чат, /mute — без объявлений",
		en: "Done, notifications are on. This bot never sends links and never asks you for anything. /stop turns off this chat, /mute turns off announcements",
		zh: "已完成，通知已开启。本机器人从不发送链接，也不会向您索取任何信息。/stop 关闭此聊天，/mute 关闭公告",
		tr: "Tamam, bildirimler açıldı. Bu bot hiçbir zaman bağlantı göndermez ve sizden hiçbir şey istemez. /stop bu sohbeti kapatır, /mute duyuruları kapatır",
		fa: "انجام شد، اعلان‌ها روشن شد. این ربات هرگز پیوند نمی‌فرستد و هیچ چیزی از شما نمی‌خواهد. /stop این گفتگو را قطع می‌کند، /mute اطلاعیه‌ها را خاموش می‌کند",
	}
	userNewChat = userText{
		ru: "К этому доступу подключили ещё один Telegram. Если это были не вы, отключите его на своей странице",
		en: "Another Telegram account was connected to this access. If it wasn’t you, disconnect it on your page",
		zh: "有另一个 Telegram 账号连接到了此访问。如果不是您本人，请在您的页面上将其断开",
		tr: "Bu erişime bir Telegram hesabı daha bağlandı. Siz yapmadıysanız, kendi sayfanızdan bağlantısını kesin",
		fa: "یک تلگرام دیگر به این دسترسی متصل شد. اگر شما نبودید، آن را در صفحهٔ خودتان قطع کنید",
	}
	userBadCode = userText{
		ru: "Код не подошёл или устарел. Попросите новую ссылку у того, кто вас подключил",
		en: "This code did not work or has expired. Ask the person who set it up for you for a new link",
		zh: "该代码无效或已过期。请向为您开通的人索取新的链接",
		tr: "Kod geçersiz ya da süresi dolmuş. Sizi bağlayan kişiden yeni bir bağlantı isteyin",
		fa: "این کد معتبر نیست یا منقضی شده است. از کسی که شما را متصل کرده است پیوند تازه‌ای بخواهید",
	}
	userTaken = userText{
		ru: "Этот Telegram уже подключён к другому доступу. Отправьте /stop, чтобы отключить его, и запросите новую ссылку",
		en: "This Telegram is already connected to another access. Send /stop to disconnect it, then ask for a new link",
		zh: "此 Telegram 已连接到另一个访问。发送 /stop 将其断开，然后重新获取链接",
		tr: "Bu Telegram zaten başka bir erişime bağlı. Bağlantıyı kesmek için /stop gönderin, sonra yeni bir bağlantı isteyin",
		fa: "این تلگرام از قبل به دسترسی دیگری متصل است. برای قطع آن /stop را بفرستید و سپس پیوند تازه‌ای بخواهید",
	}
	userStopped = userText{
		ru: "Готово, этот чат отключён. Уведомления сюда больше не приходят",
		en: "Done, this chat is disconnected. No more notifications will arrive here",
		zh: "已完成，此聊天已断开。这里不会再收到通知",
		tr: "Tamam, bu sohbetin bağlantısı kesildi. Buraya artık bildirim gelmeyecek",
		fa: "انجام شد، این گفتگو قطع شد. دیگر اعلانی به اینجا نمی‌آید",
	}
	userMuted = userText{
		ru: "Объявления выключены, остальные уведомления приходят как раньше. Чтобы включить объявления снова, отправьте /mute ещё раз",
		en: "Announcements are off, other notifications keep coming. Send /mute again to turn announcements back on",
		zh: "公告已关闭，其他通知照常发送。再次发送 /mute 可重新开启公告",
		tr: "Duyurular kapatıldı, diğer bildirimler eskisi gibi gelir. Duyuruları yeniden açmak için /mute komutunu tekrar gönderin",
		fa: "اطلاعیه‌ها خاموش شد و اعلان‌های دیگر مثل قبل می‌آیند. برای روشن کردن دوباره اطلاعیه‌ها، /mute را دوباره بفرستید",
	}
	userUnmuted = userText{
		ru: "Объявления снова включены. /mute — выключить",
		en: "Announcements are on again. /mute turns them off",
		zh: "公告已重新开启。/mute 可关闭",
		tr: "Duyurular yeniden açıldı. /mute ile kapatabilirsiniz",
		fa: "اطلاعیه‌ها دوباره روشن شد. با /mute خاموش می‌شوند",
	}
)

// userLimitText says the person has as many chats as the limit allows.
func userLimitText(lang string, limit int) string {
	n := strconv.Itoa(limit)
	return userText{
		ru: "К этому доступу уже подключено максимум чатов: " + n + ". Отключите один из них на своей странице и запросите новую ссылку",
		en: "The maximum number of chats is already connected to this access: " + n + ". Disconnect one on your page and ask for a new link",
		zh: "此访问已连接到最大聊天数：" + n + "。请在您的页面上断开一个，然后重新获取链接",
		tr: "Bu erişime bağlanabilecek en fazla sohbet sayısına ulaşıldı: " + n + ". Sayfanızdan birinin bağlantısını kesin ve yeni bir bağlantı isteyin",
		fa: "تعداد گفتگوهای متصل به این دسترسی به حداکثر رسیده است: " + n + ". یکی را در صفحهٔ خودتان قطع کنید و پیوند تازه‌ای بخواهید",
	}.in(lang)
}
