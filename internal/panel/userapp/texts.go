package userapp

import "strings"

// The words of an incident, in ru, en, zh, tr, fa. Neutral words: no link, no question, no command.
var (
	// IncidentSoft is for a person who is not hit but whose group or fleet is (store.UserIncidentSoftParams): the same for every one
	// of them, the owner's own text reaches only the people hit.
	IncidentSoft = [5]string{"Возможны перебои с доступом. Уже чиним, напишем, когда заработает", "Access may be interrupted. We are fixing it and will write when it works again", "访问可能会出现中断。我们正在修复，恢复后会通知您", "Erişimde kesintiler olabilir. Düzeltiyoruz, çalışınca yazacağız", "ممکن است در دسترسی وقفه پیش بیاید. در حال رفع آن هستیم و وقتی کار کرد خبر می‌دهیم"}
	// IncidentTemplates are the three built-in alerts of the settings, in the order of "template": as is, short, calming.
	IncidentTemplates = [3][5]string{
		{"Есть проблемы с доступом. Уже чиним, напишем, когда заработает", "There are problems with access. We’re fixing it and will let you know when it works", "访问出现问题，正在修复，恢复后会通知您", "Erişimde sorun var. Düzeltiyoruz, çalışınca yazacağız", "در دسترسی مشکل وجود دارد. در حال رفع آن هستیم و وقتی کار کرد خبر می‌دهیم"},
		{"Доступ временно не работает. Чиним, скоро вернём", "Access is temporarily down. We are fixing it and will bring it back soon", "访问暂时不可用。我们正在修复，很快恢复", "Erişim geçici olarak çalışmıyor. Düzeltiyoruz, yakında geri getireceğiz", "دسترسی موقتاً کار نمی‌کند. در حال رفع آن هستیم و به‌زودی برمی‌گردد"},
		{"Сбой на нашей стороне, с вашим устройством всё в порядке, ничего менять не нужно. Напишем, когда доступ вернётся", "The failure is on our side. Your device is fine and you do not need to change anything. We will write when access is back", "故障出在我们这边，您的设备一切正常，无需做任何更改。访问恢复后我们会通知您", "Arıza bizim tarafımızda, cihazınız sorunsuz, hiçbir şeyi değiştirmeniz gerekmiyor. Erişim geri geldiğinde yazacağız", "مشکل از سمت ماست، دستگاه شما سالم است و لازم نیست چیزی را تغییر دهید. وقتی دسترسی برگشت خبر می‌دهیم"},
	}
)

// Lang picks the language of a message from a language code ("ru", "pt-BR", "zh-hans" ...): the part before the dash when it is one
// of the five of the panel, else fallback when that is, else English.
func Lang(code, fallback string) string {
	if i := strings.IndexAny(code, "-_"); i >= 0 {
		code = code[:i]
	}
	if code = strings.ToLower(code); known(code) {
		return code
	}
	if known(fallback) {
		return fallback
	}
	return "en"
}

func known(lang string) bool {
	switch lang {
	case "ru", "en", "zh", "tr", "fa":
		return true
	}
	return false
}

// pick is the word of lang (English for any other); not inlined, as the sender's own is: the switch would be at every call.
//
//go:noinline
func pick(t [5]string, lang string) string {
	switch lang {
	case "ru":
		return t[0]
	case "zh":
		return t[2]
	case "tr":
		return t[3]
	case "fa":
		return t[4]
	}
	return t[1]
}

// IncidentAlert is the alert of an incident that is still on: the soft one (a person whose group or fleet is hit), else the owner's
// own text, else the template of the settings (1 as is, 2 short, 3 calming; none or one out of range reads as 1).
func IncidentAlert(lang string, soft bool, own string, template int64) string {
	if soft {
		return pick(IncidentSoft, lang)
	}
	if own != "" {
		return own
	}
	if template < 1 || template > int64(len(IncidentTemplates)) {
		template = 1
	}
	return pick(IncidentTemplates[template-1], lang)
}
