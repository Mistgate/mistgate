package telegram

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

func silentPortAlert(subject string, params map[string]string) store.HealthAlert {
	return store.HealthAlert{Kind: "silent_port", Severity: 2, NodeID: "de1", Subject: subject,
		TitleKey: "health.alert.silent_port.title", WhyKey: "health.alert.silent_port.why." + map[bool]string{true: "address", false: "port"}[subject == "address"], Params: params}
}

func TestSilentPortTelegramText(t *testing.T) {
	since := time.Date(2026, 11, 30, 13, 0, 0, 0, time.UTC).Unix()
	port := silentPortAlert("inb_1", map[string]string{"profile": "VLESS · 443", "port": "443", "network": "tcp", "moved": "7", "baseline": "19",
		"people": "4", "since_unix": "1796043600", "variant": "nothing_arrives", "confirm": "confirmed"})
	port.Params["since_unix"] = strconv.FormatInt(since, 10)
	want := map[L][2]string{
		"en": {"Port “VLESS · 443” is silent", "7 of 19 devices reach other servers, but not this one · since 13:00 UTC\nConfirmed by a probe or a check from the people’s country."},
		"ru": {"Порт «VLESS · 443» молчит", "7 из 19 устройств доходят до других серверов, но не до этого · с 13:00 UTC\nПодтверждено зондом или проверкой из страны, где находятся люди."},
		"zh": {"端口「VLESS · 443」无人连入", "19 台设备中有 7 台能连到其他服务器，但连不到这一台 · 自 13:00 UTC\n已被用户所在国家的探测点或检测证实。"},
	}
	for l, w := range want {
		if got := alertTitle(l, port); got != w[0] {
			t.Errorf("%s title = %q, want %q", l, got, w[0])
		}
		if got := alertReason(l, port); got != w[1] {
			t.Errorf("%s reason = %q, want %q", l, got, w[1])
		}
	}
	port.Params["confirm"] = "refuted"
	if got := alertReason("ru", port); !strings.HasSuffix(got, "\nЗонд или проверка из страны, где находятся люди, видят порт открытым.") {
		t.Errorf("refuted reason = %q", got)
	}
	port.Params["confirm"] = ""
	if got := alertReason("en", port); strings.Contains(got, "probe") {
		t.Errorf("an alert nobody confirmed names no probe: %q", got)
	}

	addr := silentPortAlert("address", map[string]string{"ports": "443, 8443", "moved": "9", "baseline": "20", "ipv6_entry": "1", "relays": "2"})
	wantAddr := map[L][2]string{
		"en": {"The node takes no connections on any port", "Ports 443, 8443 are silent; the agent is online\nThe IPv6 entry is on"},
		"ru": {"Нода не принимает подключения ни на один порт", "Молчат порты 443, 8443; агент на связи\nIPv6-вход включён"},
		"zh": {"节点所有端口都无人连入", "端口 443, 8443 无人连入；Agent 在线\nIPv6 入口已启用"},
	}
	for l, w := range wantAddr {
		if got := alertTitle(l, addr); got != w[0] {
			t.Errorf("%s address title = %q, want %q", l, got, w[0])
		}
		if got := alertReason(l, addr); got != w[1] {
			t.Errorf("%s address reason = %q, want %q", l, got, w[1])
		}
	}
	addr.Params["ipv6_entry"] = ""
	if got := alertReason("en", addr); got != "Ports 443, 8443 are silent; the agent is online" {
		t.Errorf("address without an IPv6 entry = %q", got)
	}
}

func TestSilentPortResolvedTelegramText(t *testing.T) {
	opened := time.Date(2026, 11, 30, 13, 10, 0, 0, time.UTC)
	port := silentPortAlert("inb_1", map[string]string{"profile": "VLESS · 443"})
	port.FirstSeen, port.OpenedAt, port.ResolvedAt, port.Resolution = opened, opened, opened.Add(2*time.Hour+10*time.Minute), "cleared"
	for l, want := range map[L]string{
		"en": "<b>Resolved: Port “VLESS · 443” is silent</b>\nNode: <b>de1</b> · lasted 2 h 10 min\nThe port answers again.",
		"ru": "<b>Решено: Порт «VLESS · 443» молчит</b>\nНода: <b>de1</b> · длилось 2 ч 10 мин\nПорт снова отвечает.",
		"zh": "<b>已解决：端口「VLESS · 443」无人连入</b>\n节点：<b>de1</b> · 持续了 2 小时 10 分钟\n端口已恢复响应。",
	} {
		if got := alertResolved(l, port, "de1"); got != want {
			t.Errorf("%s resolved = %q, want %q", l, got, want)
		}
	}
	addr := silentPortAlert("address", map[string]string{"ports": "443"})
	addr.FirstSeen, addr.OpenedAt, addr.ResolvedAt, addr.Resolution = opened, opened, opened.Add(time.Hour), "cleared"
	if got := alertResolved("ru", addr, "de1"); !strings.HasSuffix(got, "\nНода снова принимает подключения.") {
		t.Errorf("address resolved = %q", got)
	}
}

// An address that strays into an alert's params never reaches a message: the text names only the params it knows. (The detector
// itself puts none there: health/silent_events_test.go.)
func TestSilentPortTelegramCarriesNoAddress(t *testing.T) {
	const node, v6 = "203.0.113.7", "2001:db8::7"
	port := silentPortAlert("inb_1", map[string]string{"profile": "VLESS", "port": "443", "moved": "7", "baseline": "19", "since_unix": "1796043600", "confirm": "confirmed", "address": node, "ipv6": v6})
	addr := silentPortAlert("address", map[string]string{"ports": "443, 8443", "moved": "9", "baseline": "20", "ipv6_entry": "1", "relays": "1", "confirm": "refuted", "address": node, "ipv6": v6})
	for _, l := range []L{"en", "ru", "zh"} {
		for _, a := range []store.HealthAlert{port, addr} {
			text := alertOpened(l, a, "de1", "https://admin.example.com/") + alertResolved(l, a, "de1")
			if strings.Contains(text, node) || strings.Contains(text, v6) {
				t.Errorf("%s %s message carries an address: %q", l, a.Subject, text)
			}
		}
	}
}
