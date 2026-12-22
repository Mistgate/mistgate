package telegram

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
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

// in is not inlined: the switch it holds is at every one of the hundreds of places the five-language texts are read (-12 KB in the
// jobs Worker, which has to stay under its size limit).
//
//go:noinline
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
	// userTest is what the "Test" button of a chat sends: fixed words, in the language of the chat.
	userTest = userText{
		ru: "Проверка связи: если вы видите это сообщение, уведомления сюда доходят. Ничего делать не нужно",
		en: "Connection check: if you can see this message, notifications reach this chat. You don’t need to do anything",
		zh: "连接测试：如果您看到这条消息，说明通知可以送达此聊天。您无需进行任何操作",
		tr: "Bağlantı denemesi: bu mesajı görüyorsanız bildirimler bu sohbete ulaşıyor demektir. Hiçbir şey yapmanız gerekmiyor",
		fa: "آزمایش اتصال: اگر این پیام را می‌بینید، اعلان‌ها به این گفتگو می‌رسند. نیازی به انجام کاری نیست",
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

// ---- the kinds of notice the sender knows

// userKindBroadcast is the owner's announcement: the only kind a chat can switch off with /mute (everything else it still gets).
const userKindBroadcast = "broadcast"

// userParams is what a producer stored in user_notice.params_json, the JSON object a text is rendered from.
type userParams map[string]any

// userKind is what the sender knows about one kind of notice: how it reads, and whether it still matters when its turn comes.
type userKind struct {
	// text is the notice in a language (ru, en, zh, tr or fa) from its params. Plain text: the sender escapes it, a link is never
	// part of it. "" means there is nothing to say, and the notice is dropped.
	text func(lang string, params userParams) string
	// fresh says whether the notice is still true at the moment of sending ("expires soon" does not go after a renewal). nil: it is.
	fresh func(ctx context.Context, s *Service, n store.UserNotice) (bool, error)
	// maxAge: a notice made longer ago than this is not sent, for the kinds whose words are about a moment and that fresh cannot
	// judge (a queue can wait for weeks behind a refused token). 0: no limit, fresh alone decides.
	maxAge time.Duration
}

// defaultUserKinds is the registry of a new Service: kind -> how it is rendered and checked. The kinds arrive with the steps that
// produce them (the status kinds are in user_status.go, the owner's actions in user_owner.go; incidents and broadcast follow); a
// notice of a kind that is not here is dropped, never sent raw.
func defaultUserKinds() map[string]userKind {
	kinds := userStatusKinds()
	maps.Copy(kinds, userOwnerKinds())
	maps.Copy(kinds, userIncidentKinds())
	kinds[userKindBroadcast] = userKind{text: broadcastText, maxAge: 24 * time.Hour} // "tonight from 22 to 23"
	return kinds
}

// incidentKeyDownText renders the alert and its recovery edit.
func incidentKeyDownText(lang string, p userParams) string {
	if p["edit"] != nil {
		at := time.Unix(p.num("resolved")+p.num("tz")*60, 0).UTC().Format("15:04")
		return fmt.Sprintf(userText{ru: "Устройство с ключом AmneziaWG снова подключилось в %s", en: "The device with the AmneziaWG key reconnected at %s", zh: "使用 AmneziaWG 密钥的设备已于 %s 重新连接", tr: "AmneziaWG anahtarlı cihaz %s saatinde yeniden bağlandı", fa: "دستگاه با کلید AmneziaWG در ساعت %s دوباره وصل شد"}.in(lang), at)
	}
	subject := userText{ru: "Устройство с ключом AmneziaWG", en: "A device with an AmneziaWG key", zh: "使用 AmneziaWG 密钥的设备", tr: "AmneziaWG anahtarlı bir cihaz", fa: "دستگاهی با کلید AmneziaWG"}.in(lang)
	if name := p.str("name"); name != "" {
		subject = fmt.Sprintf(userText{ru: "Устройство «%s» (AmneziaWG)", en: "Device “%s” (AmneziaWG)", zh: "设备“%s”（AmneziaWG）", tr: "«%s» cihazı (AmneziaWG)", fa: "دستگاه «%s» (AmneziaWG)"}.in(lang), name)
	}
	base := userText{ru: " не может подключиться: его сервер сейчас недоступен. Остальной доступ работает. ", en: " can’t connect: its server is unavailable right now. The rest of your access works. ", zh: "无法连接：它的服务器目前不可用。您的其他访问正常。", tr: " bağlanamıyor: sunucusu şu anda kullanılamıyor. Diğer erişiminiz çalışıyor. ", fa: " نمی‌تواند وصل شود: سرور آن اکنون در دسترس نیست. بقیهٔ دسترسی شما کار می‌کند. "}.in(lang)
	if p["alt"] == true {
		return subject + base + userText{ru: "Скачайте на своей странице ключ для другого сервера и замените его на устройстве", en: "Download a key for another server on your page and replace it on the device", zh: "请在您的页面上下载另一台服务器的密钥，并在设备上替换它", tr: "Sayfanızdan başka bir sunucu için anahtar indirin ve cihazdaki anahtarı değiştirin", fa: "در صفحهٔ خود کلید یک سرور دیگر را دانلود کنید و آن را در دستگاه جایگزین کنید"}.in(lang)
	}
	return subject + base + userText{ru: "Чтобы получить ключ на другом сервере, напишите тому, кто вас подключил", en: "To get a key on another server, write to the person who set you up", zh: "如需另一台服务器的密钥，请联系为您开通的人", tr: "Başka bir sunucuda anahtar almak için sizi bağlayan kişiye yazın", fa: "برای گرفتن کلید روی سرور دیگر، به کسی که شما را وصل کرده پیام دهید"}.in(lang)
}
