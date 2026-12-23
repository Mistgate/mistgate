package telegram

import (
	"context"
	"errors"
	"time"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The notices of what the owner did to a person's access (spec 6): link_rotated, device_removed, tg_key_changed, and awg_reconfig
// (an AmneziaWG key a change of the profile left stale: the producer is the status one, user_status.go). The rows are made by the
// store in the batch of the action (user_owner.go); here is how they read and whether they are still true. None has a link, a key,
// an address or the person's name: the device is told by its type, and by its label only when the owner switched that on.

func userOwnerKinds() map[string]userKind {
	return map[string]userKind{
		// the old address stays dead, so this is worth hearing for a week; a removed device for three days
		"link_rotated":   {text: linkRotatedText, maxAge: 7 * 24 * time.Hour},
		"device_removed": {text: deviceRemovedText, maxAge: 3 * 24 * time.Hour},
		"awg_reconfig":   {text: awgReconfigText, fresh: freshAWGReconfig},
		"tg_key_changed": {text: tgKeyChangedText, fresh: freshTGKeyChanged},
	}
}

// ---- is it still true

// freshAWGReconfig: the person's access works and one of their keys of that profile is still stale (a key they downloaded again, or
// removed, takes the notice back).
func freshAWGReconfig(ctx context.Context, s *Service, n store.UserNotice) (bool, error) {
	v, ok, err := s.userViewOf(ctx, n)
	if err != nil || !ok || v.status != access.StatusActive {
		return false, err
	}
	devs, err := s.st.Access().AWGDevices(ctx, n.UserID)
	if err != nil {
		return false, err
	}
	profile := parseUserParams(n.ParamsJSON).str("profile")
	for _, d := range devs {
		if d.ProfileID == profile && d.Stale() {
			return true, nil
		}
	}
	return false, nil
}

// freshTGKeyChanged: "the new key is on your page" is true only while the person has one (the owner revoked it and did not make
// a new one: nothing to tell).
func freshTGKeyChanged(ctx context.Context, s *Service, n store.UserNotice) (bool, error) {
	_, _, err := s.st.Access().TelegramKey(ctx, n.UserID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// ---- how it reads

func linkRotatedText(lang string, _ userParams) string {
	return userText{
		ru: "Адрес вашего доступа сменился, старый больше не работает. Новый пришлёт тот, кто вас подключил: этот бот ссылок не присылает",
		en: "The address of your access has changed and the old one no longer works. The person who set it up will send you the new one: this bot never sends links",
		zh: "您的访问地址已更换，旧地址已失效。为您开通的人会发给您新地址：本机器人从不发送链接",
		tr: "Erişiminizin adresi değişti, eski adres artık çalışmıyor. Yenisini sizi bağlayan kişi gönderecek: bu bot hiçbir zaman bağlantı göndermez",
		fa: "نشانی دسترسی شما تغییر کرد و نشانی قبلی دیگر کار نمی‌کند. نشانی تازه را کسی که شما را متصل کرده است برایتان می‌فرستد: این ربات هرگز پیوند نمی‌فرستد",
	}.in(lang)
}

// deviceRemovedText names the device by its label when the producer put one in (the owner's switch), else by its type, and says
// when it was last seen; either part is left out when it is not known.
func deviceRemovedText(lang string, p userParams) string {
	what := userDeviceType(lang, p)
	if name := p.str("name"); name != "" {
		open, shut := "“", "”"
		if lang == "ru" || lang == "fa" {
			open, shut = "«", "»"
		}
		what = open + name + shut
	}
	seen := ""
	if last := p.num("last"); last > 0 {
		seen = userText{
			ru: "был в сети " + userDate(lang, last),
			en: "last online on " + userDate(lang, last),
			zh: "最后在线时间 " + userDate(lang, last),
			tr: "son çevrimiçi: " + userDate(lang, last),
			fa: "آخرین حضور آنلاین " + userDate(lang, last),
		}.in(lang)
	}
	sep, comma, stop := ": ", ", ", ". "
	switch lang {
	case "zh":
		sep, comma, stop = "：", "，", "。"
	case "fa":
		comma = "، "
	}
	detail := what
	if what != "" && seen != "" {
		detail += comma
	}
	detail += seen
	if detail != "" {
		detail = sep + detail
	}
	return userText{
		ru: "Устройство отключено" + detail + stop + "Если это ошибка, напишите тому, кто вас подключил",
		en: "A device was disconnected" + detail + stop + "If this is a mistake, contact the person who set it up for you",
		zh: "一台设备已被断开" + detail + stop + "如有误，请联系为您开通的人",
		tr: "Bir cihazın bağlantısı kesildi" + detail + stop + "Bir hata varsa sizi bağlayan kişiyle iletişime geçin",
		fa: "اتصال یک دستگاه قطع شد" + detail + stop + "اگر اشتباه است، با کسی که شما را متصل کرده است تماس بگیرید",
	}.in(lang)
}

// userDeviceType is the type of the device from its platform ("" when the panel does not know it: "other", or none).
func userDeviceType(lang string, p userParams) string {
	switch p.str("platform") {
	case "ios":
		if p.num("pad") == 1 {
			return "iPad"
		}
		return "iPhone"
	case "android":
		return "Android"
	case "windows":
		return "Windows"
	case "macos":
		return "macOS"
	case "linux":
		return "Linux"
	case "router":
		return userText{ru: "роутер, NAS или приставка", en: "router, NAS or TV box", zh: "路由器、NAS 或电视盒子", tr: "yönlendirici, NAS veya TV kutusu", fa: "روتر، NAS یا تی‌وی باکس"}.in(lang)
	case "computer":
		return userText{ru: "компьютер", en: "computer", zh: "电脑", tr: "bilgisayar", fa: "رایانه"}.in(lang)
	case "phone":
		return userText{ru: "телефон", en: "phone", zh: "手机", tr: "telefon", fa: "تلفن"}.in(lang)
	}
	return ""
}

func awgReconfigText(lang string, _ userParams) string {
	return userText{
		ru: "Ключ для AmneziaWG устарел. Скачайте его заново на своей странице, иначе это устройство не подключится",
		en: "Your AmneziaWG key is out of date. Download it again on your page, or this device won’t connect",
		zh: "您的 AmneziaWG 密钥已过期。请在您的页面上重新下载，否则该设备将无法连接",
		tr: "AmneziaWG anahtarınızın süresi geçti. Kendi sayfanızdan yeniden indirin, aksi halde bu cihaz bağlanamaz",
		fa: "کلید AmneziaWG شما منسوخ شده است. آن را دوباره در صفحهٔ خودتان دانلود کنید، وگرنه این دستگاه متصل نمی‌شود",
	}.in(lang)
}

func tgKeyChangedText(lang string, _ userParams) string {
	return userText{
		ru: "Ключ для Telegram сменился. Новый есть на вашей странице",
		en: "Your Telegram key has changed. The new one is on your page",
		zh: "您的 Telegram 密钥已更换。新密钥在您的页面上",
		tr: "Telegram anahtarınız değişti. Yenisi sayfanızda",
		fa: "کلید تلگرام شما تغییر کرد. کلید تازه در صفحهٔ خودتان است",
	}.in(lang)
}
