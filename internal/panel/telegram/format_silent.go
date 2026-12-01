package telegram

import (
	"strconv"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The words of a SILENT_PORT alert (health/silent_eval.go): people stopped reaching one port of a node while the same devices
// still connect through other servers, or the whole address of the node. The alert's params carry the profile name and ports
// only, never an address; values from them go through data().

// silentPortTitle is the headline: one port by its profile, or the node's whole address.
func silentPortTitle(l L, a store.HealthAlert) string {
	if a.Subject == "address" {
		return l.pick("The node takes no connections on any port", "Нода не принимает подключения ни на один порт", "节点所有端口都无人连入")
	}
	if profile := data(a.Params["profile"], 40); profile != "" {
		return l.pick("Port “"+profile+"” is silent", "Порт «"+profile+"» молчит", "端口「"+profile+"」无人连入")
	}
	return l.pick("A port is silent", "Порт молчит", "有端口无人连入")
}

// silentPortReason is the why of the open alert: how many of the devices went elsewhere and since when (a port), or which ports
// are silent and that the agent is online (the address), then what a probe or a check from the people's country says, and for
// the address whether the node has an IPv6 entry.
func silentPortReason(l L, a store.HealthAlert) string {
	p := a.Params
	var lines []string
	if a.Subject == "address" {
		lines = append(lines, l.pick("Ports "+data(p["ports"], 100)+" are silent; the agent is online",
			"Молчат порты "+data(p["ports"], 100)+"; агент на связи",
			"端口 "+data(p["ports"], 100)+" 无人连入；Agent 在线"))
		if p["ipv6_entry"] == "1" {
			lines = append(lines, l.pick("The IPv6 entry is on", "IPv6-вход включён", "IPv6 入口已启用"))
		}
	} else {
		line := l.pick(data(p["moved"], 6)+" of "+data(p["baseline"], 6)+" devices reach other servers, but not this one",
			data(p["moved"], 6)+" из "+data(p["baseline"], 6)+" устройств доходят до других серверов, но не до этого",
			data(p["baseline"], 6)+" 台设备中有 "+data(p["moved"], 6)+" 台能连到其他服务器，但连不到这一台")
		if since, err := strconv.ParseInt(p["since_unix"], 10, 64); err == nil && since > 0 {
			line += l.pick(" · since ", " · с ", " · 自 ") + time.Unix(since, 0).UTC().Format("15:04") + " UTC"
		}
		lines = append(lines, line)
	}
	switch p["confirm"] {
	case "confirmed":
		lines = append(lines, l.pick("Confirmed by a probe or a check from the people’s country.",
			"Подтверждено зондом или проверкой из страны, где находятся люди.", "已被用户所在国家的探测点或检测证实。"))
	case "refuted":
		lines = append(lines, l.pick("A probe or a check from the people’s country sees it open.",
			"Зонд или проверка из страны, где находятся люди, видят порт открытым.", "用户所在国家的探测点或检测发现它是开放的。"))
	}
	return strings.Join(lines, "\n")
}

// silentPortResolved is the line under "Resolved": people are back (the alert ended as cleared; a superseded one sends nothing).
func silentPortResolved(l L, a store.HealthAlert) string {
	if a.Subject == "address" {
		return l.pick("The node takes connections again.", "Нода снова принимает подключения.", "节点已恢复接受连接。")
	}
	return l.pick("The port answers again.", "Порт снова отвечает.", "端口已恢复响应。")
}
