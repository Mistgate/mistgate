package telegram

import (
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The texts of the alerts the node checks and the integrations status raise: ip_country_mismatch, ip_service_flag_lost,
// backup_failed, admin_bot_down, people_bot_down, sub_host_down and reach_source_down. Their params are fixed in
// notes/backend-checks-plan.md (section PR0, 0.3 point 7); the web wording is web/src/i18n/health.ts.

// backupReasons words the error codes of the backup service; any other code is named as it is.
var backupReasons = map[string]localizedText{
	"backup_storage_failed":        {en: "the storage did not answer", ru: "хранилище не отвечает", zh: "存储未响应"},
	"backup_storage_delete_failed": {en: "the storage refused to delete an old backup", ru: "хранилище не дало удалить старую копию", zh: "存储拒绝删除旧备份"},
	"backup_create_failed":         {en: "the archive could not be made", ru: "не удалось собрать архив", zh: "无法创建备份归档"},
	"backup_settings_invalid":      {en: "the backup settings are not valid", ru: "настройки бэкапа неверны", zh: "备份设置无效"},
	"backup_not_configured":        {en: "the backup settings are not valid", ru: "настройки бэкапа неверны", zh: "备份设置无效"}, // on, with settings that do not do
}

// nodeCheckTitle is the headline of one of those kinds; ok is false for any other kind.
func nodeCheckTitle(l L, kind string) (string, bool) {
	switch kind {
	case "ip_country_mismatch":
		return l.pick("The node's IP looks like another country", "IP ноды определяется в другой стране", "节点 IP 显示在其他国家"), true
	case "ip_service_flag_lost":
		return l.pick("A service stopped working from the node's IP", "Сервис перестал работать с IP ноды", "有服务无法再通过节点 IP 使用"), true
	case "backup_failed":
		return l.pick("The backup failed", "Резервная копия не создана", "备份失败"), true
	case "admin_bot_down":
		return l.pick("The admin Telegram bot is not working", "Telegram-бот администратора не работает", "管理员 Telegram 机器人无法工作"), true
	case "people_bot_down":
		return l.pick("The Telegram bot for users is not working", "Telegram-бот для пользователей не работает", "面向用户的 Telegram 机器人无法工作"), true
	case "sub_host_down":
		return l.pick("The subscription host is not working", "Хост подписок не работает", "订阅主机无法工作"), true
	case "reach_source_down":
		return l.pick("A source of node checks stopped working", "Источник проверок ноды перестал работать", "节点检测的数据源已失效"), true
	}
	return "", false
}

// nodeCheckReason is the one line of why of one of those kinds; ok is false for any other kind.
func nodeCheckReason(l L, a store.HealthAlert) (string, bool) {
	p := a.Params
	switch a.Kind {
	case "ip_country_mismatch":
		fam, seen, declared := ipFamily(p["family"]), data(access.CountryName(p["seen"], string(l)), 40), data(access.CountryName(p["declared"], string(l)), 40)
		votes, answered := data(p["votes"], 4), data(p["answered"], 4)
		return l.pick(fam+": "+votes+" of "+answered+" databases put the address in "+seen+", the node is set to "+declared+".",
			fam+": "+votes+" из "+answered+" баз относят адрес к стране «"+seen+"», а у ноды указана «"+declared+"».",
			fam+"："+answered+" 个数据库中有 "+votes+" 个将该地址归属到"+seen+"，而节点设置的国家是"+declared+"。"), true
	case "ip_service_flag_lost":
		flag, fam := serviceFlag(l, p["flag"]), ipFamily(p["family"])
		return l.pick(flag+" ("+fam+") worked from this address before, now it does not.",
			flag+" ("+fam+") раньше работал с этого адреса, теперь нет.",
			flag+"（"+fam+"）此前可通过该地址使用，现在不行了。"), true
	case "backup_failed":
		if r, ok := backupReasons[p["error_code"]]; ok {
			return upperFirst(r.forLanguage(l)) + l.stop(), true
		}
		code := data(p["error_code"], 40)
		return l.pick("The last backup did not finish (code "+code+").", "Последняя резервная копия не завершилась (код "+code+").", "最近一次备份未完成（代码 "+code+"）。"), true
	case "admin_bot_down", "people_bot_down":
		return botReason(l, p["reason"]), true
	case "sub_host_down":
		switch p["reason"] {
		case "bridge_down":
			return l.pick("The bridge to the host node is down.", "Мост к ноде-хосту не работает.", "通往主机节点的桥已中断。"), true
		case "caa_lost":
			return l.pick("The CAA record that limits the subdomain's certificates to this panel is gone.", "Пропала CAA-запись, которая ограничивает сертификаты поддомена этой панелью.", "将子域名证书限定为此面板的 CAA 记录已丢失。"), true
		case "cert":
			return l.pick("The subdomain's certificate is missing or invalid.", "Сертификат поддомена отсутствует или недействителен.", "子域名证书缺失或无效。"), true
		}
		return data(p["reason"], 40), true
	case "reach_source_down":
		src := data(p["source"], 40)
		var why string
		switch p["reason"] {
		case "parser_broken":
			why = l.pick("its answer no longer parses", "его ответ больше не разбирается", "其返回内容已无法解析")
		case "no_answer":
			why = l.pick("it does not answer", "он не отвечает", "它没有响应")
		case "limited":
			why = l.pick("it limits our requests", "он ограничивает наши запросы", "它限制了我们的请求")
		case "needs_key":
			why = l.pick("it now asks for a key", "теперь он требует ключ", "它现在要求提供密钥")
		default:
			why = data(p["reason"], 40)
		}
		return l.pick("Source "+src+": "+why+".", "Источник "+src+": "+why+".", "数据源 "+src+"："+why+"。"), true
	}
	return "", false
}

func botReason(l L, reason string) string {
	switch reason {
	case "revoked":
		return l.pick("Telegram rejected the bot's token: it was revoked or replaced.", "Telegram отклонил токен бота: его отозвали или заменили.", "Telegram 拒绝了机器人令牌：它已被撤销或更换。")
	case "unreachable":
		return l.pick("The panel cannot reach the Telegram API.", "Панель не достаёт до Telegram API.", "面板无法连接 Telegram API。")
	case "conflict":
		return l.pick("Another program is reading the same bot's updates.", "Другая программа читает обновления того же бота.", "另一个程序正在读取同一机器人的更新。")
	}
	return data(reason, 40)
}

// ipFamily is "IPv4" or "IPv6" for the alert's family param.
func ipFamily(f string) string {
	if f == "6" {
		return "IPv6"
	}
	return "IPv4"
}

// serviceFlag names a flag of the IP region check (the ids of nodecheck.proto RegionFlag); an unknown id stays as it is.
func serviceFlag(l L, id string) string {
	switch id {
	case "youtube_premium":
		return "YouTube Premium"
	case "youtube_music":
		return "YouTube Music"
	case "netflix":
		return "Netflix"
	case "chatgpt":
		return "ChatGPT"
	case "spotify_signup":
		return l.pick("Spotify sign-up", "Регистрация в Spotify", "Spotify 注册")
	case "reddit_guest":
		return l.pick("Reddit for guests", "Reddit для гостей", "访客访问 Reddit")
	case "search_captcha":
		return l.pick("Search without a captcha", "Поиск без капчи", "无验证码搜索")
	}
	return data(id, 40)
}
