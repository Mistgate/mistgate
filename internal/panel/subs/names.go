package subs

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

const happRemarkMaxUTF16 = 30

// flagEmoji turns a two-letter country code into its flag (two regional indicator symbols); anything else
// gives "". Happ shows a flag as the server icon only when the remark starts with one.
func flagEmoji(cc string) string {
	cc = strings.ToUpper(strings.TrimSpace(cc))
	if len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z' {
		return ""
	}
	return string([]rune{0x1F1E6 + rune(cc[0]-'A'), 0x1F1E6 + rune(cc[1]-'A')})
}

// remarks renders the server name of every server of one user from the template, then makes them unique: a name that
// is already taken gets a number, from 2 on ("🇩🇪 DE · Hysteria2", "🇩🇪 DE · Hysteria2 2"). The profile
// name can distinguish protocols and WARP exits. {country} is the two-letter code (a localised name only for a code
// that is not one). These are the Mihomo names: no load percentage, because a select group remembers the chosen server
// by its name and a name that follows the load would reset the choice on every refresh.
// web/src/screens/subscriptions/model.ts serverNames draws the admin's (Happ) preview by the same rules.
func remarks(servers []access.SubServer, template, lang string) []string {
	return renderRemarks(servers, template, lang, false, false)
}

// happRemarks keeps URI-list names within Happ's 30-character title limit. Happ counts supplementary
// Unicode characters as two UTF-16 units, so use that stricter limit and compact protocol labels when needed.
// load adds the node's load percentage (" · 64%"): only for Happ, every other app of the list keeps stable names.
func happRemarks(servers []access.SubServer, template, lang string, load bool) []string {
	return renderRemarks(servers, template, lang, true, load)
}

func renderRemarks(servers []access.SubServer, template, lang string, limitHapp, load bool) []string {
	if template == "" {
		template = subsettings.DefaultNameTemplate
	}
	names := make([]string, len(servers))
	taken := map[string]bool{}
	made := make([]int, len(servers)) // numbers go out in creation order (SubServer.Made), not in list order
	for i := range made {
		made[i] = i
	}
	slices.SortStableFunc(made, func(a, b int) int { return servers[a].Made - servers[b].Made })
	for _, i := range made {
		s := servers[i]
		country := access.CountryName(s.CountryCode, lang)
		if flagEmoji(s.CountryCode) != "" {
			country = strings.ToUpper(strings.TrimSpace(s.CountryCode))
		}
		n := clean(renderRemarkTemplate(template, flagEmoji(s.CountryCode), country, s.Node, s.Profile))
		if n == "" {
			n = clean(s.Node)
		}
		if n == "" {
			n = "server"
		}
		if limitHapp {
			n = strings.ReplaceAll(n, "%", "％") // U+FF05, see the load suffix below
		}
		suffix := markText(s.Mark, lang) // a twin through a relay: " · via RU"
		if load && s.LoadPercent != nil {
			// U+FF05, not "%": Happ decodes the name a second time, and a bare "%" makes that fail, so Happ drops the
			// whole name and lists the server by its address. The fullwidth sign looks the same and survives it.
			pct := " · " + strconv.Itoa(*s.LoadPercent) + "％"
			if s.Mark == "" || fitsHapp(n, suffix+pct, s.Profile) { // the label outranks the load where both do not fit
				suffix += pct
			}
		}
		name := namedRemark(n, suffix, s.Profile, limitHapp)
		for k := 2; taken[name]; k++ {
			name = namedRemark(n, suffix+" "+strconv.Itoa(k), s.Profile, limitHapp)
		}
		taken[name] = true
		names[i] = name
	}
	return names
}

func renderRemarkTemplate(template, flag, country, node, profile string) string {
	if !strings.Contains(template, "{flag}") && !strings.Contains(template, "{country}") &&
		!strings.Contains(template, "{node}") && !strings.Contains(template, "{profile}") {
		return template
	}

	var out strings.Builder
	out.Grow(len(template))
	for len(template) > 0 {
		i := strings.IndexByte(template, '{')
		if i < 0 {
			out.WriteString(template)
			break
		}
		out.WriteString(template[:i])
		template = template[i:]
		var value string
		switch {
		case strings.HasPrefix(template, "{flag}"):
			value, template = flag, template[len("{flag}"):]
		case strings.HasPrefix(template, "{country}"):
			value, template = country, template[len("{country}"):]
		case strings.HasPrefix(template, "{node}"):
			value, template = node, template[len("{node}"):]
		case strings.HasPrefix(template, "{profile}"):
			value, template = profile, template[len("{profile}"):]
		default:
			out.WriteByte(template[0])
			template = template[1:]
			continue
		}
		out.WriteString(value)
	}
	return out.String()
}

func namedRemark(base, suffix, profile string, limitHapp bool) string {
	if !limitHapp {
		return base + suffix
	}
	return fitHappRemark(base, suffix, profile)
}

// markText is the label a server carries after its name, in the subscription's language: " · via RU" (ru "через", zh "经",
// fa "از طریق", tr "RU üzerinden"); "" for a server without a mark. A mark that is not a known one is left out.
func markText(mark, lang string) string {
	if mark == access.MarkIPv6 {
		return " · IPv6" // the same in every language
	}
	cc, ok := strings.CutPrefix(mark, access.MarkVia)
	if !ok {
		return ""
	}
	word := "via"
	switch lang {
	case "ru":
		word = "через"
	case "zh":
		word = "经"
	case "fa":
		word = "از طریق"
	case "tr":
		if cc == "" {
			return " · aktarma üzerinden"
		}
		return " · " + cc + " üzerinden" // Turkish puts the postposition after the country
	}
	if cc == "" {
		return " · " + word
	}
	return " · " + word + " " + cc
}

// fitsHapp: base and suffix go into Happ's title as they are, or once the profile name is shortened.
func fitsHapp(base, suffix, profile string) bool {
	if utf16Length(base)+utf16Length(suffix) <= happRemarkMaxUTF16 {
		return true
	}
	compact := compactProfile(profile)
	return compact != profile && utf16Length(strings.ReplaceAll(base, profile, compact))+utf16Length(suffix) <= happRemarkMaxUTF16
}

func fitHappRemark(base, suffix, profile string) string {
	if utf16Length(suffix) > happRemarkMaxUTF16 {
		suffix = truncateUTF16(suffix, happRemarkMaxUTF16)
	}
	if utf16Length(base)+utf16Length(suffix) <= happRemarkMaxUTF16 {
		return base + suffix
	}
	if compact := compactProfile(profile); compact != profile {
		base = strings.ReplaceAll(base, profile, compact)
		if utf16Length(base)+utf16Length(suffix) <= happRemarkMaxUTF16 {
			return base + suffix
		}
	}
	room := max(0, happRemarkMaxUTF16-utf16Length(suffix))
	base = truncateUTF16(base, room)
	if base == "" {
		base = truncateUTF16("server", room)
	}
	return base + suffix
}

func compactProfile(profile string) string {
	for _, item := range []struct{ full, short string }{
		{"Hysteria2", "HY2"}, {"AmneziaWG", "AWG"}, {"WireGuard", "WG"},
	} {
		if len(profile) >= len(item.full) && strings.EqualFold(profile[:len(item.full)], item.full) {
			return item.short + profile[len(item.full):]
		}
	}
	return profile
}

func utf16Length(s string) int { return len(utf16.Encode([]rune(s))) }

func truncateUTF16(s string, maxUnits int) string {
	var out strings.Builder
	units := 0
	for _, r := range s {
		width := utf16.RuneLen(r)
		if width < 0 || units+width > maxUnits {
			break
		}
		out.WriteRune(r)
		units += width
	}
	return strings.TrimRight(out.String(), " ·")
}

// clean drops control characters and collapses runs of whitespace, so a node name cannot break the line.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	// A template often puts separators between optional pieces. If {country} or {profile} is empty, remove a
	// dangling middle dot as well as the surrounding space.
	return strings.Trim(strings.Join(strings.Fields(s), " "), " ·")
}

// withRemark replaces the #fragment of a share link with the given remark, percent-encoded (UTF-8 included).
func withRemark(uri, remark string) string {
	if i := strings.IndexByte(uri, '#'); i >= 0 {
		uri = uri[:i]
	}
	return uri + "#" + (&url.URL{Fragment: remark}).EscapedFragment()
}

// ---- a subscription that does not work: the reason, right in the app ----

// The one entry a person without access gets instead of the servers, named after the reason: nothing listens on 0.0.0.0
// port 1, so it never connects, and the list says why. Mihomo gets the same entry as a proxy (writeMihomo renames it).
const (
	placeholderURI   = "hysteria2://off@0.0.0.0:1/"
	placeholderProxy = "- name: \"off\"\n  type: hysteria2\n  server: \"0.0.0.0\"\n  port: 1\n  password: \"off\"\n"
)

var (
	ruMonths = [...]string{"января", "февраля", "марта", "апреля", "мая", "июня", "июля", "августа", "сентября", "октября", "ноября", "декабря"}
	trMonths = [...]string{"Ocak", "Şubat", "Mart", "Nisan", "Mayıs", "Haziran", "Temmuz", "Ağustos", "Eylül", "Ekim", "Kasım", "Aralık"}
	// the months of the Persian (Solar Hijri) calendar, as the page's Intl writes them
	faMonths = [...]string{"فروردین", "اردیبهشت", "خرداد", "تیر", "مرداد", "شهریور", "مهر", "آبان", "آذر", "دی", "بهمن", "اسفند"}
)

// dayText is a date the way the user page writes it: "29 сентября", "29 September", "9月29日", "29 Eylül", and in Persian the
// Persian calendar with Latin digits, "7 مهر"; the year only when it is not this one (of that calendar).
func dayText(t, now time.Time, lang string) string {
	if lang == "zh" {
		s := strconv.Itoa(int(t.Month())) + "月" + strconv.Itoa(t.Day()) + "日"
		if t.Year() != now.Year() {
			s = strconv.Itoa(t.Year()) + "年" + s
		}
		return s
	}
	if lang == "fa" {
		y, m, d := persianDate(t)
		s := strconv.Itoa(d) + " " + faMonths[m-1]
		if thisYear, _, _ := persianDate(now); y != thisYear {
			s += " " + strconv.Itoa(y)
		}
		return s
	}
	m := t.Month().String()
	switch lang {
	case "ru":
		m = ruMonths[t.Month()-1]
	case "tr":
		m = trMonths[t.Month()-1]
	}
	s := strconv.Itoa(t.Day()) + " " + m
	if t.Year() != now.Year() {
		s += " " + strconv.Itoa(t.Year())
	}
	return s
}

// stateNote is what the subscription apps show a person whose subscription does not work, in the words of the user page and
// the instance language; "" while it works.
func stateNote(v access.SubView, lang string, now time.Time) string {
	pick := func(ru, en, zh, fa, tr string) string {
		switch lang {
		case "ru":
			return ru
		case "zh":
			return zh
		case "fa":
			return fa
		case "tr":
			return tr
		}
		return en
	}
	if v.Refusal != "" { // an active person whom this app is not given servers: the words of the reason
		return refusalNote(v, pick)
	}
	switch v.Status {
	case access.StatusExpired:
		if v.Expires.IsZero() {
			return pick("Подписка закончилась. Напишите — продлим", "Subscription ended. Message us to renew", "订阅已到期。联系我们即可续期",
				"اشتراک تمام شده. پیام بدهید تا تمدیدش کنیم", "Abonelik sona erdi. Uzatmak için bize yazın")
		}
		return fmt.Sprintf(pick("Подписка закончилась %s. Напишите — продлим", "Subscription ended on %s. Message us to renew", "订阅已于%s到期。联系我们即可续期",
			"اشتراک در %s تمام شد. پیام بدهید تا تمدیدش کنیم", "Abonelik %s tarihinde sona erdi. Uzatmak için bize yazın"), dayText(v.Expires, now, lang))
	case access.StatusLimited:
		if v.NextReset.IsZero() || v.QuotaReset == "" || v.QuotaReset == access.ResetNone {
			return pick("Трафик закончился. Напишите — увеличим", "Traffic used up. Message us to raise the limit", "流量已用完。联系我们提高额度",
				"حجم تمام شده. پیام بدهید تا بیشترش کنیم", "Trafik bitti. Sınırı artırmak için bize yazın")
		}
		return fmt.Sprintf(pick("Трафик закончился, обнулится %s", "Traffic used up, resets on %s", "流量已用完，%s重置",
			"حجم تمام شده، %s دوباره شارژ می‌شود", "Trafik bitti, %s tarihinde sıfırlanır"), dayText(v.NextReset, now, lang))
	case access.StatusDisabled:
		return pick("Доступ приостановлен", "Access paused", "访问已暂停", "دسترسی موقتاً قطع شده", "Erişim durduruldu")
	}
	return ""
}

// refusalNote words SubView.Refusal for the apps (at most announceMax characters, the announcement of Happ): the limit with the
// numbers the person sees on the page, a device the owner turned off, an app that sends no device ID. kl!ck is named as the
// app to take: it reports one and the page recommends it.
func refusalNote(v access.SubView, pick func(ru, en, zh, fa, tr string) string) string {
	switch v.Refusal {
	case access.RefusalDeviceLimit:
		return fmt.Sprintf(pick("Лимит устройств: %d из %d. Удалите ненужное на странице подписки", "Device limit: %d of %d. Remove one you no longer use on the subscription page", "设备已达上限：%d / %d。请在订阅页面删除不再使用的设备",
			"سقف دستگاه‌ها: %d از %d. دستگاهی را که لازم ندارید در صفحهٔ اشتراک حذف کنید", "Cihaz sınırı: %d / %d. Kullanmadığınız bir cihazı abonelik sayfasından kaldırın"), v.DevicesUsed, v.DeviceLimit)
	case access.RefusalDeviceBlocked:
		return pick("Это устройство отключено владельцем", "This device was turned off by the owner", "此设备已被所有者停用",
			"مدیر این دستگاه را خاموش کرده است", "Bu cihaz yönetici tarafından kapatıldı")
	case access.RefusalClientAPIEnrolled:
		return pick("Это устройство получает серверы в своём приложении по ключу, а не по ссылке", "This device gets its servers in its own app with its key, not through the link", "此设备在自己的应用中凭密钥获取服务器，而不是通过链接",
			"این دستگاه سرورها را در برنامهٔ خودش با کلید می‌گیرد، نه از طریق پیوند", "Bu cihaz sunucuları bağlantıdan değil, kendi uygulamasında anahtarıyla alır")
	case access.RefusalNoDeviceID:
		return pick("Приложение не сообщает ID устройства. Включите HWID в настройках Happ или возьмите kl!ck", "This app does not report a device ID. Turn on HWID in the settings of Happ, or use kl!ck", "此应用未提供设备 ID。请在 Happ 设置中开启 HWID，或改用 kl!ck",
			"این برنامه شناسهٔ دستگاه را نمی‌فرستد. HWID را در تنظیمات Happ روشن کنید یا از kl!ck استفاده کنید", "Bu uygulama cihaz kimliği göndermiyor. Happ ayarlarında HWID'yi açın ya da kl!ck kullanın")
	}
	return ""
}

// persianDate is the date of the Persian (Solar Hijri) calendar on t's day: the arithmetic calendar of 33-year cycles that
// ICU, and so the page's Intl, uses (it agrees with the astronomical one for this century).
func persianDate(t time.Time) (year, month, day int) {
	gy, gm, gd := t.Date()
	before := [...]int{0, 31, 59, 90, 120, 151, 181, 212, 243, 273, 304, 334} // days of the year before each Gregorian month
	gy2 := gy
	if gm <= 2 {
		gy2-- // this year's leap day is still ahead
	}
	days := 355666 + 365*gy + (gy2+4)/4 - (gy2+100)/100 + (gy2+400)/400 + gd + before[gm-1]
	year = -1595 + 33*(days/12053)
	days %= 12053
	year += 4 * (days / 1461)
	days %= 1461
	if days > 365 {
		year += (days - 1) / 365
		days = (days - 1) % 365
	}
	if days < 186 {
		return year, 1 + days/31, 1 + days%31
	}
	return year, 7 + (days-186)/30, 1 + (days-186)%30
}

// mihomoOnlyNote is what the link-list apps (Happ and the rest) show a person who has servers, none of which they can use:
// every one is Gecko, which only the Mihomo apps speak. It is the entry that says so, instead of an empty list; "" when
// anything else is the reason the list is empty.
func mihomoOnlyNote(v access.SubView, lang string) string {
	if v.Status != access.StatusActive || len(v.Lines) > 0 || !slices.ContainsFunc(v.Nodes, func(n access.SubNode) bool {
		return slices.ContainsFunc(n.Conns, func(c access.SubConn) bool { return c.MihomoOnly })
	}) {
		return ""
	}
	switch lang {
	case "ru":
		return "Эти серверы работают только в kl!ck и других Mihomo-приложениях"
	case "zh":
		return "这些服务器仅限 kl!ck 和其他 Mihomo 应用"
	case "fa":
		return "این سرورها فقط در kl!ck و دیگر برنامه‌های Mihomo کار می‌کنند"
	case "tr":
		return "Bu sunucular yalnızca kl!ck ve diğer Mihomo uygulamalarında çalışır"
	}
	return "These servers work only in kl!ck and other Mihomo apps"
}

// noServersNote is what the Xray JSON and sing-box apps show an active person none of whose servers their format can carry (all
// XHTTP in sing-box, all AmneziaWG keys, no server at all): the one entry that says so, instead of an empty answer. Under
// announceMax characters in every language, so it goes into the announcement whole.
func noServersNote(lang string) string {
	switch lang {
	case "ru":
		return "Ваши серверы не работают в этом приложении. Какое подойдёт — на странице подписки"
	case "zh":
		return "这些服务器无法在此应用中使用。适用的应用请在订阅页面查看"
	case "fa":
		return "سرورهای شما در این برنامه کار نمی‌کنند. برنامهٔ مناسب در صفحهٔ اشتراک هست"
	case "tr":
		return "Sunucularınız bu uygulamada çalışmıyor. Hangi uygulamanın çalıştığı abonelik sayfasında"
	}
	return "Your servers do not work in this app. The subscription page shows which app does"
}

// cutAnnounce shortens an announcement to the max runes Happ shows: at the last word boundary in the second half when
// the cut lands inside a word, and with "…" at the end. web/src/screens/subscriptions/model.ts cutAnnounce draws the
// admin's counter and preview by the same rule.
func cutAnnounce(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	cut := r[:max-1]
	if !unicode.IsSpace(r[max-1]) {
		for i := len(cut) - 1; i >= max/2; i-- {
			if unicode.IsSpace(cut[i]) {
				cut = cut[:i]
				break
			}
		}
	}
	return strings.TrimRightFunc(string(cut), func(c rune) bool { return unicode.IsSpace(c) || strings.ContainsRune(",;:—–-", c) }) + "…"
}

// pageNameTemplate is the owner's name template for the links the page itself carries (TrustTunnel): without {node} unless the
// owner shows node names, since the link holds the name.
func pageNameTemplate(set *adminv1.SubscriptionSettings) string {
	t := set.GetServerNameTemplate()
	if subsettings.ShowNodeNames(set) || !strings.Contains(t, "{node}") {
		return t
	}
	if t = strings.ReplaceAll(t, "{node}", ""); !strings.Contains(t, "{") {
		return "{flag} {country}"
	}
	return t
}
