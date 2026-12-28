package telegram

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/countryreach"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The words of the messages. The admin screen words alerts in the browser from keys; a chat cannot, so the few sentences a
// message needs live here, in the panel language (instance.Language: "ru", "zh", or "en"). A message is HTML
// (<b>, <a>) and nothing else; every value that came from data (a node, profile or token name, an agent's detail, a login)
// goes through esc() and clip(): it may hold "<" or a newline, and it is never trusted to be short.
//
// Never in a message: a token, a subscription link, a password. A message is built only from the fields named below.

// L is a language: en, ru, or zh.
type L string

type localizedText struct{ en, ru, zh string }

func (t localizedText) forLanguage(l L) string {
	switch l {
	case "ru":
		if t.ru != "" {
			return t.ru
		}
	case "zh":
		if t.zh != "" {
			return t.zh
		}
	}
	return t.en
}

func (l L) pick(en, ru, zh string) string { return localizedText{en, ru, zh}.forLanguage(l) }

// stop ends a sentence and gap is the space after it; list and comma separate items. Chinese has a full-width stop, no
// space after it and its own separators.
func (l L) stop() string { return l.pick(".", ".", "。") }
func (l L) gap() string {
	if l == "zh" {
		return "" // pick would fall back to English on an empty text
	}
	return " "
}
func (l L) list() string  { return l.pick(", ", ", ", "、") }
func (l L) comma() string { return l.pick(", ", ", ", "，") }

// esc makes untrusted text safe in Telegram HTML (only & < > matter there; quotes matter inside an attribute).
var htmlEsc = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

func esc(s string) string { return htmlEsc.Replace(s) }

// clip makes data a short single line: control characters and line breaks become spaces, at most n runes.
func clip(s string, n int) string {
	var b strings.Builder
	runes := 0
	space := false
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			runes++
			space = false
		}
		if runes >= n {
			b.WriteString("…")
			break
		}
		b.WriteRune(r)
		runes++
	}
	return b.String()
}

// data is clip + esc, for a value from data.
func data(s string, n int) string { return esc(clip(s, n)) }

// duration is "14 min", "2 h 5 min", "1 d 3 h" (ru: мин, ч, д): the coarse length of an alert.
func (l L) duration(d time.Duration) string {
	if d < time.Minute {
		return l.pick("under a minute", "меньше минуты", "不到 1 分钟")
	}
	m := int(d.Minutes())
	min, h, day := l.pick("min", "мин", "分钟"), l.pick("h", "ч", "小时"), l.pick("d", "д", "天")
	switch {
	case m < 60:
		return strconv.Itoa(m) + " " + min
	case m < 24*60:
		if m%60 == 0 {
			return strconv.Itoa(m/60) + " " + h
		}
		return strconv.Itoa(m/60) + " " + h + " " + strconv.Itoa(m%60) + " " + min
	}
	d2, h2 := m/(24*60), (m%(24*60))/60
	if h2 == 0 {
		return strconv.Itoa(d2) + " " + day
	}
	return strconv.Itoa(d2) + " " + day + " " + strconv.Itoa(h2) + " " + h
}

// link is an <a> to a page of the admin, or "" when the panel does not know its public address.
func link(adminURL, page string, text string) string {
	if adminURL == "" {
		return ""
	}
	return `<a href="` + esc(strings.TrimRight(adminURL, "/")+"/"+page) + `">` + esc(text) + `</a>`
}

// join puts non-empty lines one under another.
func join(lines ...string) string {
	var out []string
	for _, s := range lines {
		if s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n")
}

// ---- health alerts

// checkTitles are the titles of the doctor's checks (agent.proto "CHECK IDS").
var checkTitles = map[string]localizedText{
	"disk_space":      {en: "Disk space", ru: "Место на диске", zh: "磁盘空间"},
	"journald_size":   {en: "System journal size", ru: "Размер журнала systemd", zh: "系统日志大小"},
	"dstate_tasks":    {en: "Hung processes", ru: "Зависшие процессы", zh: "挂起的进程"},
	"time_sync":       {en: "Clock", ru: "Часы", zh: "时钟"},
	"resolver":        {en: "Server resolver", ru: "Резолвер сервера", zh: "服务器 DNS 解析"},
	"ipv6":            {en: "IPv6", ru: "IPv6", zh: "IPv6"},
	"foreign_vpn":     {en: "Leftovers of other VPNs", ru: "Следы других VPN", zh: "其他 VPN 的残留"},
	"foreign_nft":     {en: "Foreign firewall rules", ru: "Чужие правила файрвола", zh: "非 Mistgate 防火墙规则"},
	"port_conflicts":  {en: "Ports in use", ru: "Занятые порты", zh: "端口占用"},
	"net_baseline":    {en: "Base network settings", ru: "Базовая настройка сети", zh: "网络基线设置"},
	"cert_expiry":     {en: "Certificates", ru: "Сертификаты", zh: "证书"},
	"memory_pressure": {en: "Memory", ru: "Память", zh: "内存"},
	"cpu_softirq":     {en: "CPU softirq", ru: "CPU softirq", zh: "CPU softirq"},
	"cpu_steal":       {en: "CPU steal", ru: "CPU steal", zh: "CPU 窃取时间"},
	"conntrack_fill":  {en: "Connection tracking", ru: "Таблица соединений", zh: "连接跟踪表"},
	"agent_fds":       {en: "Agent's open files", ru: "Открытые файлы агента", zh: "Agent 打开的文件"},
	"reality_target":  {en: "REALITY target site", ru: "Сайт-цель REALITY", zh: "REALITY 目标站点"},
	"host_firewall":   {en: "Server firewall", ru: "Firewall сервера", zh: "服务器防火墙"},
	"ssh_guard":       {en: "SSH guard", ru: "SSH Guard", zh: "SSH 防护"},
	"node_resolver":   {en: "Mistgate resolver", ru: "Резолвер Mistgate", zh: "Mistgate 解析器"},
	"kernel_headers":  {en: "Kernel headers", ru: "Заголовки ядра", zh: "内核头文件"},
	"awg_backend":     {en: "AmneziaWG module", ru: "Модуль AmneziaWG", zh: "AmneziaWG 模块"},
	"warp_path":       {en: "WARP is down", ru: "WARP не работает", zh: "WARP 异常"},
}

// whyVariants say in a few words why a check failed (the "variant" of health.alert.<kind>.why.<variant>).
var whyVariants = map[string]localizedText{
	"via_cdn":          {en: "the check goes through the CDN; check the CDN and the origin", ru: "проверка идёт через CDN; проверьте CDN и источник", zh: "检测请求经过 CDN，请检查 CDN 和源站"},
	"udp_blocked":      {en: "the hoster seems to block UDP on this port", ru: "хостер, похоже, режет UDP на этом порту", zh: "服务商似乎封锁了这个端口的 UDP"},
	"udp_all_blocked":  {en: "the hoster seems to block UDP on the whole node", ru: "хостер, похоже, режет весь UDP на ноде", zh: "服务商似乎封锁了整个节点的 UDP"},
	"panel_udp_path":   {en: "the panel's path to this UDP port loses packets; other nodes reach it", ru: "UDP теряется на пути от панели; другие ноды порт достают", zh: "面板到此 UDP 端口的链路丢包，其他节点可以连通"},
	"timeout":          {en: "the handshake does not complete", ru: "рукопожатие не завершается", zh: "握手无法完成"},
	"auth":             {en: "the panel’s check account is refused", ru: "проверочная учётка панели отклонена", zh: "面板的检测账户被拒绝"},
	"tls":              {en: "the certificate does not match", ru: "сертификат не подходит", zh: "证书不匹配"},
	"refused":          {en: "nothing listens on the port", ru: "на порту никто не слушает", zh: "端口上没有程序在监听"},
	"exit_unreachable": {en: "the node cannot reach the internet through the tunnel", ru: "нода не выходит в интернет через туннель", zh: "节点无法通过隧道访问互联网"},
	"http_status":      {en: "the test sites answer with errors", ru: "тестовые сайты отвечают ошибками", zh: "测试网站返回错误"},
	"warp_path":        {en: "the WARP exit is dead", ru: "выход через WARP не работает", zh: "WARP 出口已失效"},
	"not_started":      {en: "the profile did not start on the node", ru: "профиль не запустился на ноде", zh: "协议配置未能在节点上启动"},
	"mixed":            {en: "the profiles fail in different ways", ru: "профили падают по-разному", zh: "各协议配置的失败原因不同"},
}

// updateReasons say why a rollout paused (the step error code in update_failed's "reason"), as the admin's updates.pause.why.*.
var updateReasons = map[string]localizedText{
	"not_committed":        {en: "the new build did not confirm the update", ru: "новая сборка не подтвердила обновление", zh: "新构建未确认此次更新"},
	"state_not_applied":    {en: "the node did not apply its configuration", ru: "нода не применила настройки", zh: "节点没有应用其配置"},
	"inbounds_unreadable":  {en: "the panel could not read the node’s profiles", ru: "панель не смогла прочитать профили ноды", zh: "面板未能读取此节点的协议配置"},
	"warp_down":            {en: "WARP did not come up after the update", ru: "WARP не поднялся после обновления", zh: "更新后 WARP 未能启动"},
	"inbound_failed":       {en: "a profile that worked before broke", ru: "сломался профиль, который работал до обновления", zh: "之前正常的协议配置出了故障"},
	"probe_failed":         {en: "the client-eye check failed", ru: "не прошла проверка глазами клиента", zh: "客户端视角检测失败"},
	"not_reconnected":      {en: "the node did not come back within 3 minutes", ru: "нода не вернулась на связь за 3 минуты", zh: "节点未在 3 分钟内重新连接"},
	"no_answer":            {en: "the node did not answer within its download window", ru: "нода не ответила в отведённое для загрузки время", zh: "节点未在其下载窗口内响应"},
	"rolled_back_by_agent": {en: "the node went back to the previous version by itself", ru: "нода сама вернулась на прошлую версию", zh: "节点自行回到了上一个版本"},
	"agent_failed":         {en: "the node reported that the update failed", ru: "нода сообщила, что обновление не удалось", zh: "节点报告更新失败"},
}

func variantOf(whyKey, kind string) string {
	_, v, _ := strings.Cut(whyKey, "health.alert."+kind+".why.")
	return v
}

// alertTitle is the headline of an alert.
func alertTitle(l L, a store.HealthAlert) string {
	p := a.Params
	switch a.Kind {
	case "node_down":
		if a.Subject == "panel_link" {
			return l.pick("The panel lost contact with most nodes", "Панель потеряла связь с большинством нод", "面板与大多数节点失去联系")
		}
		return l.pick("Node is unreachable", "Нода недоступна", "节点无法连接")
	case "host_blip":
		return l.pick("The node keeps dropping", "Нода то и дело пропадает", "节点反复掉线")
	case "no_traffic":
		return l.pick("Alive, but no traffic", "Жива, но трафик не идёт", "在线但无流量")
	case "check_failed":
		if a.Subject == "panel_egress" {
			return l.pick("The panel cannot reach many nodes", "Панель не достаёт до многих нод", "面板无法连接多个节点")
		}
		if a.Subject == "probe_path" {
			return l.pick("Panel probes fail across several nodes", "Проверки панели не проходят на нескольких нодах", "多个节点同时检测失败")
		}
		if p["profile"] == "" {
			return l.pick("A profile fails the check", "Профиль не проходит проверку", "协议配置未通过客户端视角检测")
		}
		return l.pick("Profile “"+data(p["profile"], 40)+"” fails the check", "Профиль «"+data(p["profile"], 40)+"» не проходит проверку", "「"+data(p["profile"], 40)+"」未通过客户端视角检测")
	case "relay_down":
		return l.pick("Relay via “"+data(p["relay"], 40)+"” is down", "Ретрансляция через «"+data(p["relay"], 40)+"» не работает", "通过「"+data(p["relay"], 40)+"」的中继不可用")
	case "doctor_warn", "doctor_fail":
		return doctorTitle(l, p["check"])
	case "state_drift":
		return l.pick("Node state differs from the panel", "Состояние ноды разошлось с панелью", "节点状态与面板不一致")
	case "cert_expiry":
		return l.pick("Certificate is about to expire", "Сертификат скоро истечёт", "证书即将到期")
	case "update_failed":
		return l.pick("The update is paused", "Обновление остановилось", "更新已暂停")
	case "os_update_failed":
		return osUpdateTitle.forLanguage(l)
	case "quota":
		return l.pick("A user reached the quota", "Пользователь выбрал квоту", "有用户已达流量配额")
	case "subscription_shared_suspect":
		return l.pick("A subscription looks shared", "Подписка похожа на общую", "疑似共享订阅")
	case "access_ended":
		return l.pick("Access ended while the user is still trying", "Доступ закончился, но пользователь продолжает подключаться", "访问已到期，但用户仍在尝试连接")
	case "user_connection":
		return l.pick("A user may have a connection problem", "У пользователя может быть проблема с подключением", "可能有人无法连接")
	case "users_impacted":
		return l.pick("Connections dropped for some users", "У части пользователей пропало подключение", "部分用户的连接已中断")
	case "torrent":
		return l.pick("Torrent attempts", "Попытки качать торренты", "BT 下载尝试")
	case "port_lossy":
		return l.pick("UDP packets are being lost", "Теряются UDP-пакеты", "UDP 正在丢包")
	case "silent_port":
		return silentPortTitle(l, a)
	case "agent_crash_loop":
		return l.pick("The node agent keeps crashing", "Агент ноды постоянно падает", "节点 Agent 反复崩溃")
	case "warp_reach":
		return warpReachTitle(l)
	case "scheduled_check":
		return l.pick("Scheduled check found a problem", "Задача по расписанию нашла проблему", "计划任务发现了问题")
	case "scheduled_task_failing":
		return l.pick("Scheduled task keeps failing", "Задача по расписанию не выполняется", "计划任务持续失败")
	case "path_lossy":
		return l.pick("UDP packets are lost on the way to a node", "UDP-пакеты потеряны по пути к ноде", "UDP 测试包在到达节点的路上丢失")
	case "device_limit":
		return l.pick("An app was turned away at the device limit", "Приложению отказали: лимит устройств", "有应用因设备数上限被拒绝")
	case "country_blocked":
		c := data(access.CountryName(p["country"], string(l)), 60)
		v6 := ""
		if p["family"] == "6" { // the alert of the node's IPv6 entry: see health.countryFamilyAlerts
			v6 = " (IPv6)"
		}
		if countryPartial(a) {
			ru := "Нода недоступна из части сетей страны: " + c
			if g, ok := ruFromCountry[p["country"]]; ok {
				ru = "Нода недоступна из части сетей " + g
			}
			return l.pick("Node is unreachable from some networks in "+c, ru, "节点在"+c+"的部分网络中无法连接") + v6
		}
		ru := "Нода, похоже, недоступна из страны: " + c // the names are nominative; the countries on offer have their genitive
		if g, ok := ruFromCountry[p["country"]]; ok {
			ru = "Нода, похоже, недоступна из " + g
		}
		// "looks": the verdict comes from probes outside our control, some of them not in the country itself
		return l.pick("Node looks unreachable from "+c, ru, "节点从"+c+"似乎无法连接") + v6
	}
	if title, ok := nodeCheckTitle(l, a.Kind); ok {
		return title
	}
	return data(strings.ReplaceAll(a.Kind, "_", " "), 40)
}

// alertReason is one short line of why, "" when the headline says it all.
func alertReason(l L, a store.HealthAlert) string {
	p := a.Params
	switch a.Kind {
	case "node_down":
		if a.Subject == "panel_link" {
			return l.pick(data(p["nodes"], 4)+" of "+data(p["total"], 4)+" nodes went silent at once, at several hosters: likely the panel’s own connection. Per-node alerts are held.",
				data(p["nodes"], 4)+" из "+data(p["total"], 4)+" нод замолчали одновременно у нескольких хостеров: скорее всего, виновата связь самой панели. Алерты по нодам на паузе.",
				data(p["total"], 4)+" 个节点中有 "+data(p["nodes"], 4)+" 个同时失去响应，涉及多个服务商：多半是面板自身的连接问题。按节点的告警已暂停。")
		}
		if m := p["minutes"]; m != "" {
			return l.pick("No contact for "+data(m, 6)+" min.", "Нет связи уже "+data(m, 6)+" мин.", "已失联 "+data(m, 6)+" 分钟。")
		}
	case "host_blip":
		return l.pick(data(p["count"], 4)+" link drops or agent restarts in the last hour.", "За последний час обрывов связи и перезапусков агента: "+data(p["count"], 4)+".",
			"最近一小时内连接中断或 Agent 重启 "+data(p["count"], 4)+" 次。")
	case "no_traffic":
		line := l.pick(data(p["failed"], 4)+" of "+data(p["total"], 4)+" profiles fail the check.", data(p["failed"], 4)+" из "+data(p["total"], 4)+" профилей не проходят проверку.", data(p["total"], 4)+" 个协议配置中有 "+data(p["failed"], 4)+" 个未通过检测。")
		if v, ok := whyVariants[variantOf(a.WhyKey, "no_traffic")]; ok {
			line += l.gap() + upperFirst(v.forLanguage(l)) + l.stop()
		}
		return line
	case "check_failed":
		if a.WhyKey == "health.alert.check_failed.why.probe_path" {
			return l.pick("Probes from the panel failed on several nodes at once ("+data(p["nodes"], 200)+"), at "+data(p["providers"], 3)+
				" different hosters. Most likely the panel's own network, not the nodes. No per-node alerts and no port advice unless it lasts 20 minutes.",
				"Проверки с панели провалились сразу на нескольких нодах ("+data(p["nodes"], 200)+") у "+data(p["providers"], 3)+
					" разных хостеров. Скорее всего, сбой в сети самой панели, а не на нодах. Отдельных тревог по нодам и советов сменить порт не будет, если сбой не продлится 20 минут.",
				"面板的检测在 "+data(p["nodes"], 200)+" 上同时失败，涉及 "+data(p["providers"], 3)+" 个不同的服务商。这更可能是面板自身的网络问题，而不是节点：除非持续 20 分钟，否则不发出按节点的告警，也不建议更换端口。")
		}
		if a.Subject == "panel_egress" {
			return l.pick(data(p["failed"], 4)+" of "+data(p["total"], 4)+" checks fail across "+data(p["providers"], 3)+" providers: likely the panel’s own network.",
				data(p["failed"], 4)+" из "+data(p["total"], 4)+" проверок не проходят у "+data(p["providers"], 3)+" провайдеров: скорее всего, виновата сеть самой панели.",
				data(p["providers"], 3)+" 个服务商的 "+data(p["total"], 4)+" 次检测中有 "+data(p["failed"], 4)+" 次失败：多半是面板自身的网络问题。")
		}
		var parts []string
		if v, ok := whyVariants[variantOf(a.WhyKey, "check_failed")]; ok {
			parts = append(parts, upperFirst(v.forLanguage(l)))
		}
		if p["port"] != "" {
			parts = append(parts, l.pick("port ", "порт ", "端口 ")+data(p["port"], 6))
		}
		return strings.Join(parts, " · ")
	case "relay_down":
		var reason string
		switch p["stage"] {
		case "leg":
			reason = l.pick("the entry cannot reach the exit server", "входная нода не достаёт до сервера выхода", "入口节点无法连接出口服务器")
		case "entry":
			reason = l.pick("the forwarded port is not reachable through the entry", "через входную ноду не удаётся достичь проброшенного порта", "无法通过入口节点连接转发端口")
		case "freeze":
			reason = l.pick("the 64 KB transfer through the relay stalls", "передача 64 КБ через ретрансляцию замирает", "经中继传输 64 KB 数据时停滞")
		default:
			reason = l.pick("the full path through the relay fails", "полный путь через ретрансляцию не работает", "经中继的完整链路检测失败")
		}
		to := data(p["exit"], 40)
		if p["exit_profile"] != "" {
			to += " · " + data(p["exit_profile"], 40)
		}
		if p["port"] != "" {
			to += l.pick(" · port ", " · порт ", " · 端口 ") + data(p["port"], 6)
		}
		if to != "" {
			reason += l.gap() + l.pick("Exit: ", "Выход: ", "出口：") + to
		}
		return upperFirst(reason) + l.stop()
	case "doctor_warn", "doctor_fail":
		if text, ok := doctorDetail(l, p); ok {
			return text
		}
		return l.pick("Node check: "+doctorTitle(l, p["check"]), "Проверка узла: "+doctorTitle(l, p["check"]), "节点检查："+doctorTitle(l, p["check"]))
	case "cert_expiry":
		who := data(p["profile"], 40)
		switch {
		case strings.HasSuffix(a.WhyKey, ".san_mismatch"):
			return l.pick("“"+who+"” does not match its domain "+data(p["server_name"], 80)+".", "«"+who+"» не подходит к домену "+data(p["server_name"], 80)+".", "「"+who+"」与域名 "+data(p["server_name"], 80)+" 不匹配。")
		case strings.HasSuffix(a.WhyKey, ".expired"):
			return l.pick("“"+who+"” has expired.", "«"+who+"» истёк.", "「"+who+"」的证书已过期。")
		case p["days_left"] != "":
			return l.pick("“"+who+"”: "+data(p["days_left"], 4)+" days left.", "«"+who+"»: осталось "+data(p["days_left"], 4)+" дн.", "「"+who+"」：剩余 "+data(p["days_left"], 4)+" 天。")
		}
	case "os_update_failed":
		return osUpdateReason(l, p)
	case "update_failed":
		if v, ok := updateReasons[p["reason"]]; ok {
			return upperFirst(v.forLanguage(l)) + l.stop()
		}
		return data(p["reason"], 160)
	case "access_ended":
		name := data(p["user_name"], 60)
		since, err := strconv.ParseInt(p["since"], 10, 64)
		if err != nil || since <= 0 {
			return l.pick(name+" keeps trying to connect, but the subscription has ended.", name+" продолжает подключаться, хотя подписка закончилась.", name+" 仍在尝试连接，但订阅已到期。")
		}
		opened := a.OpenedAt
		if opened.IsZero() {
			opened = a.FirstSeen
		}
		ago := l.duration(opened.Sub(time.Unix(since, 0)))
		if strings.HasSuffix(a.WhyKey, ".quota") {
			return l.pick(name+" keeps trying to connect, but the quota ran out "+ago+" ago.",
				name+" продолжает подключаться, хотя квота закончилась "+ago+" назад.",
				name+" 仍在尝试连接，但流量配额已在 "+ago+"前用完。")
		}
		return l.pick(name+" keeps trying to connect, but the subscription ended "+ago+" ago.",
			name+" продолжает подключаться, хотя подписка закончилась "+ago+" назад.",
			name+" 仍在尝试连接，但订阅已在 "+ago+"前到期。")
	case "torrent":
		return torrentReason(l, p)
	case "device_limit":
		return deviceLimitReason(l, p)
	case "port_lossy":
		return portLossReason(l, p)
	case "silent_port":
		return silentPortReason(l, a)
	case "scheduled_check":
		task, summary := data(p["task"], 80), data(p["summary"], 300)
		return l.pick("Task "+task+": "+summary, "Задача "+task+": "+summary, "任务 "+task+"："+summary)
	case "scheduled_task_failing":
		task, n, reason := data(p["task"], 80), data(p["count"], 4), data(p["reason"], 40)
		return l.pick("Task "+task+" failed "+n+" runs in a row ("+reason+").", "Задача "+task+" не выполнилась "+n+" раз подряд ("+reason+").",
			"任务 "+task+" 连续 "+n+" 次运行失败（"+reason+"）。")
	case "warp_reach":
		return warpReachReason(l, p)
	case "agent_crash_loop":
		n, w := data(p["count"], 4), data(p["window_min"], 4)
		return l.pick("The agent crashed and restarted "+n+" times in "+w+" minutes.", "Агент упал и перезапустился "+n+" раз за "+w+" минут.", "Agent 在 "+w+" 分钟内崩溃并重启了 "+n+" 次。")
	case "path_lossy":
		return pathLossReason(l, p)
	case "country_blocked":
		reason := countryBlockedReason(l, p)
		if countryPartial(a) {
			reason = countryPartialReason(l, p)
		}
		switch p["ipv6"] { // the IPv4 alert of a node the IPv6 rounds reach: a hint, not a message of its own
		case "open":
			reason += "\n" + l.pick("Reachable over IPv6.", "По IPv6 доступна.", "通过 IPv6 可以访问。")
		case "entry": // it has the IPv6 entry and the IPv6 rounds reach it
			reason += "\n" + l.pick("People with IPv6 connect through the IPv6 entry.", "Люди с IPv6 подключаются через вход по IPv6.", "有 IPv6 的人通过 IPv6 入口连接。")
		}
		return reason
	case "users_impacted":
		protocol := a.Subject
		switch protocol {
		case "awg":
			protocol = "AmneziaWG"
		case "wg":
			protocol = "WireGuard"
		case "hysteria2":
			protocol = "Hysteria2"
		case "vless":
			protocol = "VLESS"
		default:
			protocol = data(protocol, 32)
		}
		return l.pick("People on "+protocol+": now "+data(p["now"], 8)+", usually about "+data(p["usual"], 8)+
			" at this hour, while the node is online. This looks like a block on the users' side.",
			"Людей на "+protocol+": сейчас "+data(p["now"], 8)+", обычно около "+data(p["usual"], 8)+
				" в этот час, а нода на связи. Похоже на блокировку на стороне пользователей.",
			protocol+" 的在线用户：现在 "+data(p["now"], 8)+" 人，此时段通常约 "+data(p["usual"], 8)+" 人，而节点在线。这看起来是用户侧网络封锁。")
	}
	if reason, ok := nodeCheckReason(l, a); ok {
		return reason
	}
	return ""
}

// networksText is the alert's network list ("MTS (AS30881, Республика Саха (Якутия), cheburcheck), Beeline") cut to whole
// networks within n runes, "…" for the rest: a plain cut would end inside a bracket. One network longer than that keeps its name.
func networksText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return data(s, n)
	}
	depth, end, open := 0, 0, 0
	for i, c := range r[:n] {
		switch {
		case c == '(':
			if depth == 0 && open == 0 {
				open = i
			}
			depth++
		case c == ')' && depth > 0:
			depth--
		case c == ',' && depth == 0:
			end = i
		}
	}
	if end == 0 {
		end = open
	}
	if end == 0 {
		return data(s, n)
	}
	return data(strings.TrimSpace(string(r[:end]))+"…", n)
}

// countryPartial: the alert is about some networks only. The IPv4 subject is "partial", the IPv6 one "ipv6/partial".
func countryPartial(a store.HealthAlert) bool {
	return a.Subject == "partial" || strings.HasSuffix(a.Subject, "/partial")
}

// ruFromCountry is a country after Russian "из" (genitive), for the countries the check offers (web/src/i18n/country.ts).
var ruFromCountry = map[string]string{"RU": "России", "BY": "Беларуси", "KZ": "Казахстана", "CN": "Китая", "IR": "Ирана", "TR": "Турции"}

// countryBlockedReason is the sentence of a COUNTRY_BLOCKED alert: what fails and from where, then which sources saw it. The
// source names and confidence come from the alert; an older alert has none and gets the Globalping wording.
func countryBlockedReason(l L, p map[string]string) string {
	sources := strings.Split(p["sources"], ",")
	has := func(name string) bool { return slices.Contains(sources, name) }
	where := ""
	if nets := networksText(p["networks"], 160); nets != "" {
		where = l.pick(" ("+nets+")", " ("+nets+")", "（"+nets+"）")
	}
	var line string
	switch {
	case p["sources"] == "tspu":
		// the probe node alone: it sees only TCP, and only from a data centre
		ports := ""
		if v := data(p["ports"], 60); v != "" {
			ports = l.pick(" to port "+v, " на порт "+v, "（端口 "+v+"）")
		}
		line = l.pick("TCP"+ports+" is being cut, seen from your probe node in the country (a data-centre view).",
			"TCP"+ports+" режут, это видно с вашей ноды-зонда в стране (взгляд из дата-центра).",
			"TCP"+ports+" 被阻断，由您在该国的探测节点发现（机房视角）。")
	case p["verdict"] == "tcp_blocked" && (has("globalping") || p["sources"] == ""): // only Globalping tells ICMP from TCP
		line = l.pick("TCP is being cut"+where+". ICMP passes.", "TCP режут"+where+". ICMP проходит.", "TCP 被阻断"+where+"，ICMP 仍可通过。")
	case p["verdict"] == "tcp_blocked":
		line = l.pick("TCP is being cut"+where+".", "TCP режут"+where+".", "TCP 被阻断"+where+"。")
	default:
		line = l.pick("Neither ICMP nor TCP gets through"+where+". This looks like a ban of the node’s address: it is usually lifted within 4 days to 2 weeks. Move people to other nodes or a relay and leave the address without traffic; if you cannot wait, change the IP at your host.",
			"Не проходят ни ICMP, ни TCP"+where+". Похоже на бан адреса ноды: обычно его снимают через 4 дня – 2 недели. Переведите людей на другие ноды или через реле и оставьте адрес без трафика; если ждать нельзя, смените IP у хостера.",
			"ICMP 和 TCP 都无法通过"+where+"。这看起来像是节点地址被封：通常会在 4 天到 2 周内解除。请把用户转到其他节点或中继，让该地址保持无流量；如果等不了，请在主机商处更换 IP。")
	}
	return countrySeenBy(l, p, line)
}

func countryPartialReason(l L, p map[string]string) string {
	nets := networksText(p["networks"], 160)
	line := l.pick("Probes on "+nets+" get nothing from it while they reach your other nodes.",
		"Зонды в сетях "+nets+" не получают от неё ответов, хотя доходят до других ваших нод.",
		"位于"+nets+"的探测点收不到它的响应，但能到达您的其他节点。")
	return countrySeenBy(l, p, line)
}

// countrySourceNames is how the alert names each source that can raise it: English, Russian, Chinese. A source of
// countryreach.Sources that raises an alert and is missing here is left out of "Seen by" (a test holds the two together).
var countrySourceNames = map[string][3]string{
	countryreach.SourceGlobalping:     {"Globalping", "Globalping", "Globalping"},
	countryreach.SourceTSPU:           {"the TSPU probe on your node", "зонд ТСПУ на вашей ноде", "您节点上的 TSPU 探测"},
	countryreach.SourceCheburcheck:    {"cheburcheck", "cheburcheck", "cheburcheck"},
	countryreach.SourceCheburcheckOwn: {"your cheburcheck probe", "ваш зонд cheburcheck", "您的 cheburcheck 探测点"},
	countryreach.SourceBsbord:         {"bsbord", "bsbord", "bsbord"},
	countryreach.SourceBsbordTunnel:   {"bsbord tunnel checks", "проверки туннелей bsbord", "bsbord 隧道检查"},
	countryreach.SourceBsbordGeo:      {"bsbord GEO", "bsbord GEO", "bsbord GEO"},
	countryreach.SourceProbes:         {"your own probes", "ваши зонды", "您自己的探测点"},
}

func countrySeenBy(l L, p map[string]string, line string) string {
	sources := strings.Split(p["sources"], ",")
	var seen []string
	for _, src := range countryreach.Sources {
		if names, ok := countrySourceNames[src.ID]; ok && slices.Contains(sources, src.ID) {
			seen = append(seen, l.pick(names[0], names[1], names[2]))
		}
	}
	if len(seen) == 0 {
		return line
	}
	line += l.gap() + l.pick("Seen by: ", "Видели: ", "发现方：") + strings.Join(seen, l.list()) + l.stop()
	if p["confidence"] == "conflict" {
		line += l.gap() + l.pick("The sources disagree; the worse result is shown.", "Источники расходятся; показан худший результат.", "各来源的结果不一致，此处显示较差的一项。")
	}
	return line
}

func portLossReason(l L, p map[string]string) string {
	profile, port := data(p["profile"], 40), data(p["port"], 6)
	percent := "?"
	sent, sentErr := strconv.ParseUint(p["sent"], 10, 32)
	got, gotErr := strconv.ParseUint(p["got"], 10, 32)
	if sentErr == nil && gotErr == nil && sent > 0 && got <= sent {
		lost := sent - got
		percent = strconv.FormatUint((lost*100+sent/2)/sent, 10)
	}
	return l.pick("Profile “"+profile+"” on port "+port+" lost "+percent+"% of UDP packets in the latest check.",
		"Профиль «"+profile+"» на порту "+port+" потерял "+percent+"% UDP-пакетов при последней проверке.",
		"发往「"+profile+"」端口 "+port+" 的 UDP 测试包在最近一次检测中丢失了 "+percent+"%。")
}

// deviceLimitReason is the sentence of a DEVICE_LIMIT alert: who is at the limit and what they can do about it. The owner is
// the reader, so it says what the person can do too. Values from data go through data().
func pathLossReason(l L, p map[string]string) string {
	sender, target := data(p["node"], 60), data(p["target"], 60)
	other, ports := data(p["other"], 60), data(p["ports"], 100)
	region := udpRegionWord(l, p["region"])
	otherRegion := udpRegionWord(l, p["other_region"])
	sent, sentErr := strconv.ParseUint(p["sent"], 10, 32)
	got, gotErr := strconv.ParseUint(p["got"], 10, 32)
	percent := "?"
	if sentErr == nil && gotErr == nil && sent > 0 && got <= sent {
		percent = strconv.FormatUint(((sent-got)*100+sent/2)/sent, 10)
	}
	arrived := data(p["other_got"], 6) + "/" + data(p["sent"], 6)
	if open := data(p["open"], 100); open != "" {
		// A filter, not a lossy line: some ports arrive whole, the rest not at all (health.alert.path_lossy.why.filtered).
		return l.pick("UDP from "+sender+" ("+region+") reaches "+target+" only on "+open+"; ports "+ports+" get nothing, "+
			"while from "+other+" ("+otherRegion+") everything arrives. A filter on the way, often the hoster's DDoS protection against "+
			"data-centre traffic: "+target+" itself is fine and people on home networks usually connect, but port checks (and a relay) from "+
			sender+" cannot pass.",
			"UDP от "+sender+" ("+region+") доходит до "+target+" только на "+open+"; на порты "+ports+" — ничего, "+
				"а от "+other+" ("+otherRegion+") доходит всё. Это фильтр по пути, часто защита хостера от DDoS из датацентров: сам "+
				target+" в порядке и люди из домашних сетей обычно подключаются, но проверки портов (и ретрансляция) от "+sender+" не пройдут.",
			"从"+sender+"（"+region+"）到"+target+"的 UDP 只在 "+open+" 上能到达；端口 "+ports+" 完全收不到，"+
				"而从"+other+"（"+otherRegion+"）全部到达。这是路径上的过滤，常见于服务商针对数据中心流量的 DDoS 防护："+target+
				"本身正常，家庭网络的用户通常能连接，但来自"+sender+"的端口检测（以及中转）无法通过。")
	}
	return l.pick("UDP from "+sender+" ("+region+") to "+target+" loses "+percent+"% on ports "+ports+
		"; from "+other+" ("+otherRegion+") it arrives "+arrived+". The loss is on the way from "+sender+", not on "+target+".",
		"UDP от "+sender+" ("+region+") к "+target+" теряет "+percent+"% пакетов на портах "+ports+
			"; от "+other+" ("+otherRegion+") доходит "+arrived+". Потери на пути от "+sender+", а не на "+target+".",
		"UDP 流量从"+sender+"（"+region+"）到"+target+"时在端口 "+ports+" 丢失 "+percent+"%；从"+
			other+"（"+otherRegion+"）到达 "+arrived+"。问题在"+sender+"前往"+target+"的路上，不在"+target+"上。")
}

func udpRegionWord(l L, region string) string {
	if region == "cis" {
		return l.pick("CIS", "СНГ", "CIS")
	}
	return l.pick("other region", "другой регион", "其他地区")
}

func deviceLimitReason(l L, p map[string]string) string {
	name, used, limit := data(p["user_name"], 60), data(p["used"], 6), data(p["limit"], 6)
	return l.pick(name+" is at the device limit ("+used+" of "+limit+"): an app asking for a new place was turned away. "+
		"They can remove an old device on their subscription page, or you can raise the limit.",
		"У "+name+" заняты все места для устройств ("+used+" из "+limit+"): приложению, которое просило новое место, отказали. "+
			"Можно удалить старое устройство на странице подписки или поднять лимит.",
		name+" 的设备数已达上限（"+used+" / "+limit+"）：有应用申请新名额，被拒绝了。"+
			"可以在订阅页面删除旧设备，或提高上限。")
}

// torrentEvidence say in a few words what the node's torrent guard matched (the "evidence" of a torrent_attempt event).
var torrentEvidence = map[string]localizedText{
	"tracker_connect": {en: "tracker connect request (the protocol’s magic number)", ru: "запрос подключения к трекеру (магическое число протокола)", zh: "Tracker 连接请求（协议的魔数）"},
	"dht_query":       {en: "DHT query", ru: "запрос DHT", zh: "DHT 查询"},
	"utp_syn":         {en: "uTP connection start", ru: "начало соединения uTP", zh: "uTP 连接开始"},
	"tcp_handshake":   {en: "BitTorrent handshake over TCP", ru: "рукопожатие BitTorrent по TCP", zh: "基于 TCP 的 BitTorrent 握手"},
}

// torrentReason is the sentence of a TORRENT alert: who, where, how many attempts, and the evidence and port of them when
// the node said so (an older agent does not). Values from data go through data().
func torrentReason(l L, p map[string]string) string {
	name, nodes := data(p["user_name"], 60), data(p["nodes"], 120)
	count, _ := strconv.Atoi(p["count"])
	where := ""
	if nodes != "" {
		where = l.pick(" on "+nodes, " на "+nodes, " "+nodes+" 上")
	}
	var attempts string
	switch l {
	case "ru":
		attempts = strconv.Itoa(count) + " " + ruPlural(count, "попытка", "попытки", "попыток")
	case "zh":
		attempts = strconv.Itoa(count) + " 次尝试"
	default:
		attempts = strconv.Itoa(count) + " attempt"
		if count != 1 {
			attempts += "s"
		}
	}
	line := l.pick(name+" is trying to use torrents"+where+": "+attempts+" in a day, blocked.",
		name+" пытается качать торренты"+where+": "+attempts+" за сутки, торренты заблокированы.",
		name+" 正在"+where+"尝试使用 BT 下载：一天内 "+attempts+"，均已被拦截。")
	var proof []string
	if text, ok := torrentEvidence[p["evidence"]]; ok {
		proof = append(proof, text.forLanguage(l))
	} else if p["evidence"] != "" {
		proof = append(proof, data(p["evidence"], 40))
	}
	if ports := data(p["ports"], 60); ports != "" {
		word := l.pick("port ", "порт ", "端口 ")
		if strings.Contains(ports, ",") {
			word = l.pick("ports ", "порты ", "端口 ")
		}
		proof = append(proof, word+ports)
	}
	if len(proof) == 0 {
		return line
	}
	lead := l.pick("Evidence: ", "Доказательство: ", "判定依据：")
	if p["evidence"] == "" {
		lead = ""
	}
	return line + l.gap() + upperFirst(lead+strings.Join(proof, l.comma())) + l.stop()
}

// ruPlural picks the Russian form after a number: 1 попытка, 2 попытки, 5 попыток.
func ruPlural(n int, one, few, many string) string {
	switch {
	case n%100 >= 11 && n%100 <= 14:
		return many
	case n%10 == 1:
		return one
	case n%10 >= 2 && n%10 <= 4:
		return few
	}
	return many
}

func doctorTitle(l L, check string) string {
	if title, ok := checkTitles[check]; ok {
		return title.forLanguage(l)
	}
	return l.pick("Node check", "Проверка узла", "节点检查")
}

// doctorDetail words the WARP and node resolver doctor rows that can open alerts. The agent's free-form detail is deliberately never a
// fallback: it can contain English, inbound ids or other node-local identifiers. Unknown codes use the check title.
func doctorDetail(l L, p map[string]string) (string, bool) {
	switch p["detail_code"] {
	case "warp_path.not_configured":
		profiles := quotedProfiles(l, p["profiles"])
		if profiles == "" {
			return l.pick("Profiles with WARP egress cannot start: the node has no WARP account",
				"Профили с выходом через WARP не стартуют: у ноды нет аккаунта WARP",
				"使用 WARP 出口的协议配置无法启动：节点没有 WARP 账户"), true
		}
		return l.pick("Profiles with WARP egress ("+profiles+") cannot start: the node has no WARP account",
			"Профили с выходом через WARP ("+profiles+") не стартуют: у ноды нет аккаунта WARP",
			"使用 WARP 出口的协议配置（"+profiles+"）无法启动：节点没有 WARP 账户"), true
	case "warp_path.host_clash":
		return l.pick("WARP cannot use this host", "WARP не может работать на этом хосте", "WARP 无法在此主机上运行"), true
	case "warp_path.check_failed":
		state := warpStateWord(l, p["state"])
		if state == "" {
			return l.pick("The latest WARP check failed", "Последняя проверка WARP не прошла", "WARP 最近一次检测失败"), true
		}
		return l.pick("WARP is "+state+", but its latest check failed", "WARP "+state+", но последняя проверка не прошла", "WARP 状态为"+state+"，但最近一次检测失败"), true
	case "warp_path.no_backend":
		return l.pick("No working WireGuard backend", "Нет рабочего бэкенда WireGuard", "没有可用的 WireGuard 后端"), true
	case "warp_path.paused_used":
		profiles := quotedProfiles(l, p["profiles"])
		if profiles == "" {
			return l.pick("WARP is paused and dependent profiles fail closed", "WARP на паузе, профили с ним не пропускают трафик", "WARP 已暂停，依赖它的协议配置会停止转发"), true
		}
		return l.pick("WARP is paused; profiles that use it fail closed: "+profiles,
			"WARP на паузе; профили с ним не пропускают трафик: "+profiles,
			"WARP 已暂停；使用它的协议配置会停止转发："+profiles), true
	case "warp_path.down":
		return l.pick("WARP is down", "WARP не работает", "WARP 异常"), true
	case "node_resolver.down":
		return l.pick("It does not answer. For those who use this node's resolver, sites may not open",
			"Не отвечает. У тех, кто пользуется резолвером этой ноды, сайты могут не открываться",
			"没有回应。使用此节点解析器的用户可能无法打开网站"), true
	case "node_resolver.tunnels_down":
		return l.pick("It does not answer in some of the AmneziaWG tunnels. With AmneziaWG keys sites may not open",
			"Отвечает не во всех туннелях AmneziaWG. По ключам AmneziaWG сайты могут не открываться",
			"在部分 AmneziaWG 隧道中没有回应。使用 AmneziaWG 密钥时网站可能打不开"), true
	case "warp_path.unknown_state":
		return l.pick("Unknown WARP state", "Неизвестное состояние WARP", "未知的 WARP 状态"), true
	default:
		return "", false
	}
}

func warpStateWord(l L, state string) string {
	switch state {
	case "up":
		return l.pick("up", "работает", "正常")
	case "starting":
		return l.pick("starting", "запускается", "启动中")
	case "unavailable":
		return l.pick("unavailable", "недоступен", "不可用")
	case "disabled":
		return l.pick("paused", "на паузе", "已暂停")
	case "down":
		return l.pick("down", "не работает", "异常")
	default:
		return ""
	}
}

func quotedProfiles(l L, profiles string) string {
	var names []string
	for _, name := range strings.Split(profiles, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		switch l {
		case "ru":
			names = append(names, "«"+data(name, 60)+"»")
		case "zh":
			names = append(names, "「"+data(name, 60)+"」")
		default:
			names = append(names, "“"+data(name, 60)+"”")
		}
	}
	return strings.Join(names, l.list())
}

func upperFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

// alertOpened is the message of an alert that began. node is the node's name ("" for a panel-wide alert).
func alertOpened(l L, a store.HealthAlert, node, adminURL string) string {
	sev := ""
	if a.Severity >= 3 {
		sev = l.pick(" · critical", " · критично", " · 严重")
	}
	return join(
		"<b>"+alertTitle(l, a)+"</b>"+sev,
		nodeLine(l, node),
		againLine(l, a),
		alertReason(l, a),
		link(adminURL, "health", l.pick("Open Health", "Открыть «Здоровье»", "打开「运行状况」")),
	)
}

// againLine marks an alert that fired again within the re-open window: its row is kept, so first_seen is the first
// episode and opened_at the current one. UTC like lockoutText; the date is added when the first episode was not today.
func againLine(l L, a store.HealthAlert) string {
	if !a.OpenedAt.After(a.FirstSeen) {
		return ""
	}
	first, layout := a.FirstSeen.UTC(), "15:04"
	if a.OpenedAt.UTC().Format(time.DateOnly) != first.Format(time.DateOnly) {
		layout = "02.01 15:04"
	}
	return l.pick("Again, first at ", "Снова, впервые в ", "再次出现，首次于 ") + first.Format(layout) + " UTC"
}

// alertResolved is the message of an alert that ended, with how long its current episode lasted: counted from
// opened_at, because a re-opened alert keeps first_seen and would include the gap between its episodes.
func alertResolved(l L, a store.HealthAlert, node string) string {
	tail := ""
	if !a.OpenedAt.IsZero() && a.ResolvedAt.After(a.OpenedAt) {
		tail = l.pick("lasted ", "длилось ", "持续了 ") + l.duration(a.ResolvedAt.Sub(a.OpenedAt))
	}
	line := nodeLine(l, node)
	switch {
	case line != "" && tail != "":
		line += " · " + tail
	case tail != "":
		line = upperFirst(tail)
	}
	reason := ""
	if a.Kind == "port_lossy" || a.Kind == "path_lossy" {
		reason = alertReason(l, a)
	}
	if a.Kind == "silent_port" {
		reason = silentPortResolved(l, a)
	}
	return join("<b>"+l.pick("Resolved: ", "Решено: ", "已解决：")+alertTitle(l, a)+"</b>", line, reason, againLine(l, a))
}

func nodeLine(l L, node string) string {
	if node == "" {
		return ""
	}
	return l.pick("Node: ", "Нода: ", "节点：") + "<b>" + data(node, 60) + "</b>"
}

// ---- the rest

func releaseText(l L, version, adminURL string) string {
	return join(
		"<b>"+l.pick("A new panel release is available: ", "Вышла новая версия панели: ", "面板有新版本：")+data(version, 30)+"</b>",
		l.pick("It is signed; install it from the Updates page.", "Она подписана; установить можно на странице «Обновления».", "此版本已签名，可在「更新」页面安装。"),
		link(adminURL, "updates", l.pick("Open Updates", "Открыть «Обновления»", "打开「更新」")),
	)
}

func agentsOutdatedText(l L, version string, nodes []string, adminURL string) string {
	names := make([]string, 0, 5)
	for i, n := range nodes {
		if i == 5 {
			names = append(names, l.pick("and "+strconv.Itoa(len(nodes)-5)+" more", "и ещё "+strconv.Itoa(len(nodes)-5), "另外 "+strconv.Itoa(len(nodes)-5)+" 个"))
			break
		}
		names = append(names, data(n, 40))
	}
	return join(
		"<b>"+l.pick("Node agents are behind the release ", "Агенты нод отстают от релиза ", "节点 Agent 落后于新版本 ")+data(version, 30)+"</b>",
		l.pick("Not updated: ", "Не обновлены: ", "尚未更新：")+strings.Join(names, l.list())+l.stop(),
		link(adminURL, "updates", l.pick("Open Updates", "Открыть «Обновления»", "打开「更新」")),
	)
}

// toolTitles are the plan tools of the registry (by the name of the change, without _plan), worded as the admin screen's
// "approval.tool.*", for the message that a plan waits for the owner. TestToolTitlesCoverEveryPlanTool fails for a plan tool
// that has none.
var toolTitles = map[string]localizedText{
	"user_create":                      {en: "Create a user", ru: "Создать пользователя", zh: "创建用户"},
	"user_update":                      {en: "Change a user", ru: "Изменить пользователя", zh: "更改用户"},
	"users_nodes_set":                  {en: "Choose nodes for people", ru: "Выбрать ноды людям", zh: "为用户选择节点"},
	"user_disable":                     {en: "Disable users", ru: "Отключить пользователей", zh: "停用用户"},
	"user_enable":                      {en: "Enable users", ru: "Включить пользователей", zh: "启用用户"},
	"user_reset_traffic":               {en: "Reset users’ traffic", ru: "Сбросить трафик пользователей", zh: "重置用户流量"},
	"device_revoke":                    {en: "Remove a device", ru: "Удалить устройство", zh: "移除设备"},
	"router_refresh":                   {en: "Update a router’s subscription", ru: "Обновить подписку роутера", zh: "更新路由器的订阅"},
	"alert_mute":                       {en: "Mute an alert", ru: "Заглушить алерт", zh: "静默告警"},
	"alert_close":                      {en: "Close an alert", ru: "Закрыть алерт", zh: "关闭告警"},
	"node_fix":                         {en: "Fix a node", ru: "Исправить ноду", zh: "修复节点"},
	"rollout_start":                    {en: "Update a node now", ru: "Обновить ноду сейчас", zh: "立即更新节点"},
	"os_rollout_start":                 {en: "Update the operating system of a node", ru: "Обновить операционную систему ноды", zh: "更新节点的操作系统"},
	"os_rollout_cancel":                {en: "Close the OS update of a node", ru: "Закрыть обновление ОС ноды", zh: "关闭节点的系统更新"},
	"rollout_pause":                    {en: "Pause the rollout", ru: "Поставить раскатку на паузу", zh: "暂停滚动更新"},
	"rollout_resume":                   {en: "Resume the rollout", ru: "Продолжить раскатку", zh: "继续滚动更新"},
	"rollout_cancel":                   {en: "Cancel the rollout", ru: "Отменить раскатку", zh: "取消滚动更新"},
	"node_update_schedule":             {en: "Schedule a node update", ru: "Запланировать обновление ноды", zh: "定时更新节点"},
	"node_update_schedule_cancel":      {en: "Cancel a scheduled node update", ru: "Отменить запланированное обновление ноды", zh: "取消节点的定时更新"},
	"update_timezone":                  {en: "Change the time zone of update schedules", ru: "Сменить часовой пояс расписания обновлений", zh: "更改更新计划的时区"},
	"update_download_timeout":          {en: "Change the update download timeout", ru: "Изменить тайм-аут загрузки обновлений", zh: "更改更新下载超时"},
	"node_check_source":                {en: "Switch a node check service on or off", ru: "Включить или выключить сервис проверок нод", zh: "开启或关闭节点检测所用的服务"},
	"retention":                        {en: "Change how long the panel keeps its data", ru: "Изменить сроки хранения данных панели", zh: "更改面板的数据保留时间"},
	"user_notify_settings_set":         {en: "Change what the panel tells people", ru: "Изменить, о чём панель сообщает людям", zh: "更改面板向用户发送的通知"},
	"user_broadcast":                   {en: "Send a message to people", ru: "Разослать сообщение людям", zh: "向用户群发消息"},
	"node_rollback":                    {en: "Roll a node back", ru: "Откатить ноду", zh: "回滚节点"},
	"node_install":                     {en: "Install a node over SSH", ru: "Установить ноду по SSH", zh: "通过 SSH 安装节点"},
	"node_server_password_rotate":      {en: "Change a node’s SSH password", ru: "Сменить SSH-пароль ноды", zh: "更改节点的 SSH 密码"},
	"node_server_key_add":              {en: "Add a node SSH key", ru: "Добавить SSH-ключ ноды", zh: "添加节点 SSH 密钥"},
	"node_server_key_remove":           {en: "Remove a node SSH key", ru: "Удалить SSH-ключ ноды", zh: "移除节点 SSH 密钥"},
	"panel_ssh_key_rotate":             {en: "Replace the panel’s SSH key", ru: "Заменить SSH-ключ панели", zh: "更换面板的 SSH 密钥"},
	"panel_ssh_key_rotate_finish":      {en: "Finish the key replacement without some nodes", ru: "Завершить замену ключа без части нод", zh: "不等部分节点，结束密钥更换"},
	"subscription_app_upsert":          {en: "Add or change an app on the user page", ru: "Добавить или изменить приложение на странице пользователя", zh: "添加或更改用户页面上的应用"},
	"subscription_app_remove":          {en: "Remove an app from the user page", ru: "Убрать приложение со страницы пользователя", zh: "移除用户页面上的应用"},
	"channel_measure":                  {en: "Measure a node’s channel", ru: "Измерить канал ноды", zh: "测量节点的通道"},
	"decoy_site_assign":                {en: "Put a decoy site on nodes or the panel", ru: "Поставить сайт-ширму на ноды или на панель", zh: "将伪装站点放到节点或面板上"},
	"decoy_site_delete":                {en: "Delete a decoy site", ru: "Удалить сайт-ширму", zh: "删除伪装站点"},
	"decoy_site_ready":                 {en: "Mark a decoy site ready", ru: "Пометить сайт-ширму готовым", zh: "将伪装站点标记为就绪"},
	"decoy_site_revert":                {en: "Return a decoy site to an earlier version", ru: "Вернуть сайт-ширму к прежней версии", zh: "将伪装站点恢复到早期版本"},
	"decoy_site_unassign":              {en: "Take a decoy site off nodes or the panel", ru: "Снять сайт-ширму с нод или с панели", zh: "将伪装站点从节点或面板上撤下"},
	"decoy_site_version":               {en: "Save a new version of a decoy site", ru: "Сохранить новую версию сайта-ширмы", zh: "保存伪装站点的新版本"},
	"dns_preset_create":                {en: "Create a DNS preset", ru: "Создать набор DNS", zh: "创建 DNS 预设"},
	"dns_preset_delete":                {en: "Delete a DNS preset", ru: "Удалить набор DNS", zh: "删除 DNS 预设"},
	"announcement_upsert":              {en: "Add or replace an announcement", ru: "Добавить или заменить объявление", zh: "添加或替换公告"},
	"announcement_delete":              {en: "Delete an announcement", ru: "Удалить объявление", zh: "删除公告"},
	"dns_preset_update":                {en: "Change a DNS preset", ru: "Изменить набор DNS", zh: "更改 DNS 预设"},
	"dns_settings_set":                 {en: "Change the DNS settings", ru: "Изменить настройки DNS", zh: "更改 DNS 设置"},
	"resolver_rules_set":               {en: "Change your own rules for the resolver", ru: "Изменить свои правила для резолвера", zh: "更改您为解析器设置的规则"},
	"group_create":                     {en: "Create a group", ru: "Создать группу", zh: "创建分组"},
	"group_delete":                     {en: "Delete a group", ru: "Удалить группу", zh: "删除分组"},
	"group_update":                     {en: "Change a group", ru: "Изменить группу", zh: "更改分组"},
	"log_level":                        {en: "Change the panel’s log level", ru: "Изменить уровень журнала панели", zh: "更改面板的日志级别"},
	"node_awg_backend":                 {en: "Change how a node runs AmneziaWG", ru: "Изменить, как нода запускает AmneziaWG", zh: "更改节点运行 AmneziaWG 的方式"},
	"node_debug_capture":               {en: "Capture a node’s debug log", ru: "Снять отладочный журнал ноды", zh: "抓取节点的调试日志"},
	"node_decoy":                       {en: "Change a node’s decoy site", ru: "Изменить сайт-ширму ноды", zh: "更改节点的伪装站点"},
	"node_ipv6":                        {en: "Turn a node’s IPv6 entry on or off", ru: "Включить или выключить IPv6-вход ноды", zh: "开启或关闭节点的 IPv6 入口"},
	"node_server_keys_add":             {en: "Add an SSH key to several nodes", ru: "Добавить SSH-ключ на несколько нод", zh: "向多个节点添加 SSH 密钥"},
	"node_sharing_set":                 {en: "Change who gets a node", ru: "Изменить, кому выдаётся нода", zh: "更改谁能获得该节点"},
	"node_update":                      {en: "Change a node’s settings", ru: "Изменить настройки ноды", zh: "更改节点设置"},
	"os_rollout_pause":                 {en: "Pause the system update", ru: "Поставить обновление системы на паузу", zh: "暂停系统更新"},
	"os_rollout_resume":                {en: "Resume the system update", ru: "Продолжить обновление системы", zh: "继续系统更新"},
	"path_speed":                       {en: "Test the speed between two nodes", ru: "Проверить скорость между двумя нодами", zh: "测试两个节点之间的速度"},
	"profile_create":                   {en: "Create a profile", ru: "Создать профиль", zh: "创建协议配置"},
	"profile_deploy":                   {en: "Change a profile’s nodes and groups", ru: "Изменить ноды и группы профиля", zh: "更改协议配置的节点和分组"},
	"profile_update":                   {en: "Change a profile", ru: "Изменить профиль", zh: "更改协议配置"},
	"relay":                            {en: "Change a relay", ru: "Изменить ретрансляцию", zh: "更改中转"},
	"subscription_link_limits_set":     {en: "Change the limits of subscription links", ru: "Изменить ограничения ссылок подписки", zh: "更改订阅链接的限制"},
	"subscription_mihomo_template_set": {en: "Change a Mihomo template", ru: "Изменить шаблон Mihomo", zh: "更改 Mihomo 模板"},
	"subscription_page_set":            {en: "Change the user page", ru: "Изменить страницу пользователя", zh: "更改用户页面"},
	"subscription_routing_set":         {en: "Change a routing profile", ru: "Изменить профиль маршрутизации", zh: "更改路由配置"},
	"subscription_rules_set":           {en: "Change the subscription rules", ru: "Изменить правила подписки", zh: "更改订阅规则"},
	"subscription_texts_set":           {en: "Change the subscription texts", ru: "Изменить тексты подписки", zh: "更改订阅文字"},
	"task_create":                      {en: "Create a scheduled task", ru: "Создать задачу по расписанию", zh: "创建计划任务"},
	"task_delete":                      {en: "Delete a scheduled task", ru: "Удалить задачу по расписанию", zh: "删除计划任务"},
	"task_update":                      {en: "Change a scheduled task", ru: "Изменить задачу по расписанию", zh: "修改计划任务"},
	"warp_reregister":                  {en: "Register a new WARP device", ru: "Зарегистрировать новое устройство WARP", zh: "注册新的 WARP 设备"},
	"warp_restart":                     {en: "Restart WARP on a node", ru: "Перезапустить WARP на ноде", zh: "重启节点上的 WARP"},
	"subscription_host_set":            {en: "Move the panel address onto a node subdomain", ru: "Перенести адрес панели на поддомен ноды", zh: "将面板地址迁移到节点子域名"},
	"subscription_host_move":           {en: "Change the subscription host’s node", ru: "Сменить ноду хоста подписок", zh: "更换订阅主机的节点"},
	"subscription_mirror_set":          {en: "Make a node a subscription mirror", ru: "Сделать ноду зеркалом подписок", zh: "将节点设为订阅镜像"},
	"subscription_mirror_remove":       {en: "Remove a subscription mirror", ru: "Убрать зеркало подписок", zh: "移除订阅镜像"},
	"subscription_host_disable":        {en: "Turn the subscription host off", ru: "Отключить хост подписок", zh: "关闭订阅主机"},
	"subscription_host_caa_waive":      {en: "Let the subscription host go without its CAA record", ru: "Разрешить хосту подписок обойтись без CAA-записи", zh: "允许订阅主机在没有 CAA 记录时就绪"},
}

// planWaitingText says an agent's plan waits for the owner. It never says what the plan contains beyond the tool's title:
// the owner reads the rest on the approval screen, behind a step-up.
func planWaitingText(l L, tool, token, adminURL string) string {
	title := data(tool, 40)
	if t, ok := toolTitles[tool]; ok {
		title = t.forLanguage(l)
	}
	return join(
		"<b>"+l.pick("An agent’s plan waits for your approval", "План агента ждёт твоего решения", "AI 智能体的计划正在等待你审批")+"</b>",
		l.pick("“"+data(token, 40)+"” wants to: "+title+".", "«"+data(token, 40)+"» хочет: "+title+".", "「"+data(token, 40)+"」请求："+title+"。"),
		l.pick("It expires in 10 minutes.", "Он истечёт через 10 минут.", "10 分钟后过期。"),
		link(adminURL, "integrations", l.pick("Open Integrations → Waiting for you", "Открыть «Интеграции» → «Ждут тебя»", "打开「集成 → 待你审批」")),
	)
}

func followUpProblemText(l L, summary, adminURL string) string {
	return join(
		"<b>"+l.pick("The assistant came back with a problem", "Ассистент вернулся с проблемой", "AI 助手回来报告了一个问题")+"</b>",
		data(summary, 300),
		link(adminURL, "ai?tab=memory", l.pick("Open the conversation in AI → Memory", "Открыть разговор в «ИИ» → «Память»", "在「AI → 记忆」中打开对话")),
	)
}

func awgPrepareFailedText(l L, node, code, adminURL string) string {
	return join(
		"<b>"+l.pick("The AmneziaWG kernel module could not be built", "Не удалось собрать модуль ядра AmneziaWG", "无法构建 AmneziaWG 内核模块")+"</b>",
		nodeLine(l, node),
		l.pick("The node keeps running the userspace version. Reason code: ", "Нода продолжает работать на userspace-версии. Код причины: ", "节点继续使用用户态版本运行。原因代码：")+data(code, 32)+l.stop(),
		link(adminURL, "health", l.pick("Open Health", "Открыть «Здоровье»", "打开「运行状况」")),
	)
}

// ClientLogsNews is the owner's news about the logs of a person's app (clientdebug.Notice, which the app wiring turns into this): the
// kind is "received" (the owner asked and they came), "unasked" (the person sent them on their own) or "declined" (the person refused
// the request). Only metadata: who, from which device, how many lines.
type ClientLogsNews struct {
	Kind   string
	UserID string
	Person string
	Device string
	Lines  int
}

func clientLogsText(l L, n ClientLogsNews, adminURL string) string {
	var title string
	switch n.Kind {
	case "unasked":
		title = l.pick("A person sent the logs of the Mistgate app on their own", "Человек сам прислал журналы приложения Mistgate", "有用户主动发来了 Mistgate 应用的日志")
	case "declined":
		title = l.pick("A person declined to send the logs of the Mistgate app", "Человек отказался присылать журналы приложения Mistgate", "有用户拒绝发送 Mistgate 应用的日志")
	default:
		title = l.pick("The logs of the Mistgate app came", "Пришли журналы приложения Mistgate", "收到了 Mistgate 应用的日志")
	}
	lines := ""
	if n.Kind != "declined" {
		lines = l.pick("Lines: ", "Строк: ", "行数：") + strconv.Itoa(n.Lines)
	}
	person, device := "", ""
	if n.Person != "" {
		person = l.pick("Person: ", "Человек: ", "用户：") + "<b>" + data(n.Person, 60) + "</b>"
	}
	if n.Device != "" {
		device = l.pick("Device: ", "Устройство: ", "设备：") + data(n.Device, 60)
	}
	page := ""
	if n.UserID != "" {
		page = link(adminURL, "users/"+n.UserID+"#client-logs", l.pick("Open the person’s page", "Открыть страницу человека", "打开用户页面"))
	}
	return join("<b>"+title+"</b>", person, device, lines, page)
}

func testText(l L, brand string) string {
	return "<b>" + l.pick("Test message", "Проверка связи", "测试消息") + "</b>\n" +
		l.pick("Alerts from "+data(brand, 40)+" will arrive in this chat.", "Алерты от «"+data(brand, 40)+"» будут приходить в этот чат.", "来自 "+data(brand, 40)+" 的告警会发送到此聊天。")
}

func linkedText(l L, name, brand string) string {
	return l.pick("Linked to "+data(brand, 40)+" as "+data(name, 60)+". Alerts are on; switch them off or unlink in the panel.",
		"Чат привязан к «"+data(brand, 40)+"» как "+data(name, 60)+". Алерты включены; выключить или отвязать можно в панели.",
		"已绑定到 "+data(brand, 40)+"，对应用户 "+data(name, 60)+"。告警已开启，可在面板中关闭或解绑。")
}

func alreadyLinkedText(l L, name, brand string) string {
	return l.pick("This chat gets alerts from "+data(brand, 40)+" for "+data(name, 60)+". Manage it in the panel.",
		"Этот чат получает алерты «"+data(brand, 40)+"» для "+data(name, 60)+". Управлять можно в панели.",
		"此聊天正在接收来自 "+data(brand, 40)+" 的告警（用户 "+data(name, 60)+"）。可在面板中管理。")
}
