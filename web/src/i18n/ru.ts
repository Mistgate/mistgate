import type { CoreMessages, Messages } from "./en";
import { ru as opsRu } from "./ops";
import { ru as profilesRu } from "./profiles";
import { ru as usersRu } from "./users";
import { ru as securityRu } from "./security";
import { ru as subsRu } from "./subs";
import { ru as healthRu } from "./health";
import { ru as updatesRu } from "./updates";
import { ru as awgRu } from "./awg";
import { ru as warpRu } from "./warp";
import { ru as integrationsRu } from "./integrations";
import { ru as telegramRu } from "./telegram";
import { ru as portsRu } from "./ports";
import { ru as editionRu } from "./edition";
import { ru as checksRu } from "./checks";
import { ru as decoyRu } from "./decoy";
import { ru as bulkRu } from "./bulk";
import { ru as countryRu } from "./country";
import { ru as probesRu } from "./probes";
import { ru as connectionsRu } from "./connections";
import { ru as journalRu } from "./journal";
import { ru as relayRu } from "./relay";
import { ru as waysRu } from "./ways";
import { ru as tgproxyRu } from "./tgproxy";
import { ru as clientcompatRu } from "./clientcompat";
import { ru as protocolsRu } from "./protocols";
import { ru as aiRu } from "./ai";
import { ru as graphRu } from "./graph";
import { ru as waysgraphRu } from "./waysgraph";
import { ru as fleetmapRu } from "./fleetmap";
import { ru as observabilityRu } from "./observability";
import { ru as debugRu } from "./debug";
import { ru as resourcesRu } from "./resources";
import { ru as tasksRu } from "./tasks";
import { ru as followupRu } from "./followup";
import { ru as osupdatesRu } from "./osupdates";
import { ru as fleetuiRu } from "./fleetui";
import { ru as clientlogsRu } from "./clientlogs";
import { ru as trusttunnelRu } from "./trusttunnel";
import { ru as dnstunnelRu } from "./dnstunnel";
import { ru as mistRu } from "./mist";
import { ru as tcpshareRu } from "./tcpshare";
import { ru as subhostRu } from "./subhost";
import { ru as submirrorRu } from "./submirror";
import { ru as shellRu } from "./shell";
import { ru as hideRu } from "./hide";
import { ru as nodesviewRu } from "./nodesview";
import { ru as nodeswaysRu } from "./nodesways";
import { ru as userslistRu } from "./userslist";
import { ru as userspageRu } from "./userspage";
import { ru as profilenewRu } from "./profilenew";
import { ru as settingspageRu } from "./settingspage";
import { ru as aipageRu } from "./aipage";
import { ru as igpageRu } from "./igpage";
import { ru as igregRu } from "./igreg";
import { ru as aspageRu } from "./aspage";
import { ru as nodeshareRu } from "./nodeshare";
import { ru as channelRu } from "./channel";
import { ru as countrynowRu } from "./countrynow";
import { ru as dnspageRu } from "./dnspage";
import { ru as sniRu } from "./sni";
import { ru as peoplenotifyRu } from "./peoplenotify";
import { ru as guardRu } from "./guard";
import { ru as nodepresetRu } from "./nodepreset";
import { ru as resolverRu } from "./resolver";
import { ru as adblockRu } from "./adblock";
import { ru as routerpageRu } from "./routerpage";
import { ru as routerloginRu } from "./routerlogin";
import { ru as overviewRu } from "./overview";
import { ru as windowsRu } from "./windows";
import { ru as nodepageRu } from "./nodepage";
import { ru as nodewaysRu } from "./nodeways";
import { ru as subspnRu } from "./subspn";
import { ru as subshxRu } from "./subshx";
import { ru as subsrtRu } from "./subsrt";
import { ru as subsdnsRu } from "./subsdns";
import { ru as usersgroupRu } from "./usersgroup";
import { ru as usersextraRu } from "./usersextra";
import { ru as decoysitesRu } from "./decoysites";
import { ru as planwordsRu } from "./planwords";
import { ru as profilespageRu } from "./profilespage";
import { ru as profileversionsRu } from "./profileversions";
import { ru as healthpageRu } from "./healthpage";
import { ru as reachpageRu } from "./reachpage";
import { ru as updatespageRu } from "./updatespage";
import { ru as profilesrvRu } from "./profilesrv";

// Typed against the English shape: a missing or extra key fails `pnpm typecheck`. The admin UI speaks «ты».
const core: CoreMessages = {
  "common.loading": "Загрузка…",
  "common.retry": "Повторить",
  "common.undo": "Откатить",
  "common.quoted": "«{name}»",
  "common.labeled": "{label}: {value}",
  "common.fromTo": "{from} → {to}",

  "pager.nav": "Страницы",
  "pager.range": "Показано {from}–{to} из {total}",
  "pager.rangeFrom": "Записи {from}–{to}",
  "pager.count": "{n} запись|{n} записи|{n} записей",
  "pager.prev": "Назад",
  "pager.next": "Вперёд",
  "pager.prevAria": "Предыдущая страница",
  "pager.nextAria": "Следующая страница",
  "pager.page": "Страница {n}",
  "pager.pageOf": "{page} из {count}",
  "pager.perPage": "{n} на странице",
  "pager.perPageLabel": "Строк на странице",
  "pager.newer": "Новее",
  "pager.older": "Старее",
  "pager.toNewest": "К новым",
  "pager.newerAria": "Более новые записи",
  "pager.olderAria": "Более старые записи",
  "pager.toNewestAria": "Назад к самым новым записям",

  "nav.overview": "Обзор",
  "nav.nodes": "Ноды",
  "nav.users": "Пользователи",
  "nav.profiles": "Профили",
  "nav.subscriptions": "Подписки",
  "nav.health": "Здоровье",
  "nav.reachability": "Доступность",
  "nav.updates": "Обновления",
  "nav.integrations": "Интеграции",
  "nav.settings": "Настройки",
  "nav.more": "Ещё",
  "nav.main": "Основная навигация",
  "nav.skip": "Перейти к содержимому",
  "nav.group.setup": "Настройка",
  "nav.group.ops": "Эксплуатация",

  "section.overview.desc": "Здоровье флота с первого взгляда: карточки нод, трафик и последние события.",
  "section.nodes.desc": "Серверы флота, их протоколы и нагрузка, а также мастер добавления новой ноды.",
  "section.users.desc": "Люди с доступом: приложения, устройства, квоты трафика и сроки.",
  "section.profiles.desc": "Готовые наборы настроек протоколов, которые выкатываются на ноды и пользователям.",
  "section.subscriptions.desc": "Форматы подписки, правила выдачи и страница, которую видит пользователь.",
  "section.health.desc": "Алерты, проверки глазами клиента и доктор флота.",
  "section.reachability.desc": "Открываются ли ноды изнутри страны: источники, вердикт каждой ноды и её неделя.",
  "section.updates.desc": "Версии панели и агентов нод, поэтапные выкатки и откат.",
  "section.integrations.desc": "Оповещения в Telegram: каждый админ привязывает свой чат.",
  "section.settings.desc": "Админы, безопасность, бэкапы и домены.",
  "section.empty": "Здесь пока пусто",

  "header.search": "Поиск нод, пользователей и разделов",
  "header.language": "Язык",
  "header.theme": "Тема",
  "header.signOut": "Выйти",
  "header.version": "Версия панели {version}",
  "stale.title": "Панель обновлена до {version}",
  "stale.msg": "Перезагрузи страницу, чтобы админка работала с новой версией.",
  "stale.reload": "Перезагрузить",
  "stale.expand": "Показать напоминание о перезагрузке",
  "header.source": "Исходный код",
  "header.star": "Поставить звезду на GitHub",

  "health.none": "Нет нод",
  "health.ok": "Флот в порядке",
  "health.okShort": "Всё ок",
  "health.problems": "{n} проблема|{n} проблемы|{n} проблем",

  "palette.title": "Командная палитра",
  "palette.placeholder": "Нода, человек, раздел или действие",
  "palette.empty": "Ничего не нашлось",
  "palette.searching": "Ищу…",
  "palette.nodes": "Ноды",
  "palette.users": "Люди",
  "palette.places": "Разделы",
  "palette.actions": "Действия",
  "palette.createUser": "Добавить человека",
  "palette.newToken": "Новый API-токен",
  "palette.newProfile": "Новый профиль",
  "palette.approvals": "Одобрения",

  "role.owner": "Владелец",
  "role.helper": "Помощник",
  "role.readonly": "Только чтение",
  "role.unknown": "Админ",

  "status.ok": "Работает",
  "status.warn": "Внимание",
  "status.bad": "Сломано",
  "status.off": "Выключено",
  "status.busy": "Обновляется",
  "status.blip": "Хостер моргнул",

  "settings.interface": "Интерфейс",
  "settings.system": "Система",
  "settings.admins": "Админы",
  "settings.security": "Безопасность",
  "settings.sessions": "Сессии",
  "settings.audit": "Аудит",
  "settings.backups": "Бэкапы",
  "settings.domains": "Домены",
  "settings.nav": "Разделы настроек",
  "settings.language": "Язык",
  "settings.theme": "Тема",
  "settings.theme.dark": "Тёмная",
  "settings.theme.light": "Светлая",
  "settings.accent": "Цвет акцента",
  "settings.accent.follow": "Как у панели",
  "settings.accent.own": "На этом устройстве свой цвет",
  "settings.accent.reset": "Сбросить",
  "settings.accent.custom": "Свой",
  "settings.accent.mint": "Мятный",
  "settings.accent.lavender": "Лаванда",
  "settings.accent.sky": "Небесный",
  "settings.accent.sand": "Песочный",
  "settings.accent.rose": "Роза",
  "settings.accent.sage": "Шалфей",
  "settings.local": "Эти настройки хранятся только на этом устройстве.",
  "settings.fx": "Анимация появления",
  "settings.device": "Только на этом устройстве",

  "auth.setup.welcomeTitle": "Привет!",
  "auth.setup.welcomeBody": "Это {brand} — панель для твоих VPN-серверов. Сначала выбери язык, его можно сменить потом.",
  "auth.next": "Дальше",
  "auth.setup.adminTitle": "Создай админа",
  "auth.setup.adminBody":
    "Лучше всего — passkey: вход отпечатком пальца или Face ID, без паролей. Ключ хранится только на твоём устройстве.",
  "auth.login": "Логин",
  "auth.password": "Пароль",
  "auth.code": "Код из приложения",
  "auth.createPasskey": "Создать passkey",
  "auth.waitingPasskey": "Жду passkey",
  "auth.setup.passkeyHint": "Браузер попросит подтвердить отпечатком, лицом или PIN-кодом",
  "auth.setup.otherWay": "пароль + код из приложения",
  "auth.setup.totpScan": "Отсканируй в Google Authenticator, 1Password или Aegis",
  "auth.setup.createAdmin": "Создать админа",
  "auth.setup.doneTitle": "Готово",
  "auth.setup.doneBody": "Админ создан. Что дальше?",
  "auth.setup.addFirst": "Добавить первую ноду",
  "auth.setup.addFirstBody": "Понадобится сервер с Ubuntu или Debian и доступом root по SSH. Панель даст команду установки.",
  "auth.setup.later": "Позже, сначала осмотрюсь",
  "auth.recover.title": "Сброс входа",
  "auth.recover.body": "Ты получишь новый пароль и новый код для приложения-аутентификатора. Все сессии этого админа завершатся, passkey останутся.",
  "auth.recover.loginHint": "Логин админа, чей вход сбрасывается. Админ только с passkey получит этот логин.",
  "auth.recover.refused": "Ничего не сброшено.",
  "auth.recover.whichAdmin": "Непонятно, чей вход сбросить. Впиши логин админа и попробуй ещё раз.",
  "auth.recover.submit": "Сбросить вход",
  "auth.recover.doneTitle": "Новые данные для входа",
  "auth.recover.doneBody": "Для {admin}. Сохрани пароль и отсканируй QR-код прямо сейчас.",
  "auth.recover.password": "Новый пароль",
  "auth.recover.onceTitle": "Показываются один раз.",
  "auth.recover.onceBody": "После перезагрузки или ухода со страницы их уже не показать.",
  "auth.recover.nextTitle": "Дальше",
  "auth.recover.nextSignIn": "Войди с этим логином, паролем и кодом из приложения.",
  "auth.recover.nextPasskey": "Добавь passkey в Настройки → Безопасность и удали там потерянный.",
  "auth.recover.sessions": "Выход на всех устройствах: завершена {n} сессия.|Выход на всех устройствах: завершены {n} сессии.|Выход на всех устройствах: завершено {n} сессий.",
  "auth.recover.linkTitle": "Ссылка не работает",
  "auth.recover.linkBody": "Она неполная, истекла или уже использована. Ссылка восстановления работает один раз и только 30 минут. Новую получишь на компьютере с файлом ключей:",
  "auth.login.title": "Вход в панель",
  "auth.login.body": "admin · {host}",
  "auth.login.passkey": "Войти по passkey",
  "auth.login.passkeyHint": "Отпечаток, Face ID или ключ безопасности",
  "auth.login.otherWay": "другим способом",
  "auth.hideOtherWay": "скрыть",
  "auth.login.submit": "Войти",
  "auth.checking": "Проверяю…",
  "auth.noPasskeyTitle": "Этот браузер не умеет passkey.",
  "auth.noPasskeyBody": "Войди паролем и кодом — или открой панель в Safari, Chrome или Firefox посвежее.",
  "auth.badCode": "Код не подошёл. Проверь, что время на телефоне выставлено автоматически.",
  "auth.attemptsLeft": "Осталась {n} попытка|Осталось {n} попытки|Осталось {n} попыток",
  "auth.lockedTitle": "Слишком много попыток",
  "auth.lockedBody":
    "Вход заблокирован на 15 минут. Блокировка записана в «Настройки → Аудит» вместе с IP-адресом и временем.",
  "auth.missingToken.title": "Ссылка настройки неполная",
  "auth.missingToken.body":
    "Открой ссылку целиком, как её напечатала `mistgate setup`, включая часть после знака #. Если срок истёк, запусти команду снова.",
  "auth.toLogin": "Перейти ко входу",
  "auth.step": "Шаг {n} из {total}",

  "err.unsupported":
    "Этот браузер не поддерживает passkey. Открой панель по HTTPS в актуальном Chrome, Safari, Firefox или Edge.",
  "err.cancelled": "Запрос passkey отменён или истекло время. Попробуй ещё раз, когда будешь готов.",
  "err.alreadyRegistered": "На этом устройстве уже есть passkey для этой панели.",
  "err.origin":
    "Браузер отклонил passkey для этого адреса. Домен панели должен совпадать с её настройками WebAuthn.",
  "err.setupLink": "Ссылка настройки недействительна или истекла. Запусти `mistgate setup`, чтобы получить новую.",
  "err.notRecognised": "Этот passkey не зарегистрирован в панели.",
  "err.rateLimited": "Слишком много попыток. Подожди минуту и попробуй снова.",
  "err.captcha": "Проверка Cloudflare не пройдена. Дождись её завершения и повтори.",
  "err.network": "Не удаётся связаться с панелью. Проверь соединение и повтори.",
  "err.generic": "Что-то пошло не так. Попробуй ещё раз.",
  "err.guard": "Не удалось загрузить панель",

  "err.name_taken": "Это имя уже занято — выбери другое.",
  "err.group_not_empty": "В группе ещё {users} чел. — перенеси их в другую группу, потом удаляй.",
  "err.page_password_removed": "У страницы этого человека сейчас нет пароля. Сначала верни его.",
  "err.group_in_both": "Одна и та же группа в обоих списках: добавь её или убери, но не то и другое.",
  "err.main_group": "Основную группу нельзя убрать: сделай основной другую группу.",
  "err.too_many_groups": "Человек может состоять не больше чем в 16 группах.",
  "err.profile_deployed": "Профиль стоит на нодах {nodes} — сначала убери его с них.",
  "err.stale_version": "Профиль изменили в другой вкладке — обнови страницу.",
  "err.stale_inbound": "Настройки сервера только что изменили в другом месте. Список обновлён — проверь его и повтори правку.",
  "err.stale_user": "Этого человека только что изменили в другом месте — выключили, продлили или поправили. Обнови страницу, проверь и повтори правку.",
  "err.router_not_linked": "Этот роутер ещё не обращался к панели за командами.",
  "err.router_untrusted": "Роутер ещё не доверяет ключу этой панели. Ключ принимают на самом роутере.",
  "err.router_level": "На роутере это панели не разрешено. Изменить это можно только на самом роутере.",
  "err.router_unsupported": "Версия Mistgate на этом роутере не знает такой команды.",
  "err.router_command_open": "Такая команда уже отправлена. Дождись её итога.",
  "err.router_command_given": "Роутер уже получил эту команду, отменить её нельзя.",
  "err.resolver_rule_invalid": "{domain} — не имя сайта. Напиши, например, example.com.",
  "err.resolver_rules_too_many": "В одном списке не больше 1000 сайтов.",
  "err.resolver_rules_stale": "Правила изменили в другом месте — обнови страницу.",
  "err.adblock_retry_too_soon": "Списки только что запрашивали повторно. Подожди минуту.",
  "err.adblock_domain_invalid": "Это не имя сайта. Напиши, например, example.com.",
  "err.adblock_list_not_ready": "Ни один список ещё не скачан.",
  "err.adblock_check_busy": "Идёт другая проверка. Повтори через несколько секунд.",
  "err.node_offline": "Нода не на связи — попробуй, когда агент вернётся.",
  "err.agent_too_old": "Агент на ноде слишком старый для этого — обнови его на странице «Обновления».",
  "err.node_retired": "Нода выведена из флота.",
  "err.node_resolver_country_unconfirmed": "Нода в России: подтверди, что хочешь включить на ней резолвер.",
  "err.sub_address_missing": "Адрес подписок ещё не готов. Проверь раздел «Настройки → Домены».",
  "err.preset_is_default": "Это пресет по умолчанию — сначала назначь другой.",
  "err.preset_builtin": "Встроенный пресет нельзя удалить.",

  "field.port.out_of_range": "Порт — от 1 до 65535",
  "field.obfuscation.jc.handshake_budget": "Сумма Jc, непустых пакетов I1–I5 и одного пакета рукопожатия не должна превышать 128.",
  "field.obfuscation.header_protection_key.rt_range_requires_hpk": "При случайных хвостах любой диапазон H1–H4 шире одного значения требует ключ защиты заголовков.",
  "field.hop.from.invalid": "Порт должен быть вне диапазона прыжков",
  "field.hop.from.out_of_range": "Начало диапазона — от 1024 до 65535, чтобы не задеть SSH и служебные порты",
  "field.hop.to.too_wide": "В диапазоне не больше 20 000 портов",
  "field.obfs.password.length": "Пароль — от 8 до 128 символов",
  "field.sni.invalid": "Это не похоже на домен",
  "field.port.reserved": "Порт 80 оставлен для Let's Encrypt — возьми другой",
  "field.reality.target.required": "Впиши адрес сайта, например www.example.org:443",
  "field.reality.target.format": "Запиши как хост:порт, например www.example.org:443",
  "field.reality.target.host": "Хост — простое имя или IP-адрес, без пробелов и слэшей",
  "field.reality.target.port_range": "Порт — от 1 до 65535",
  "field.reality.target.same_port": "Цель указывает на этот же сервер: выбери другой адрес или порт",
  "field.reality.target.unspecified": "Неопределённый адрес (0.0.0.0, ::) не сайт: укажи имя или настоящий адрес",
  "field.reality.target.same_node": "Цель — сама эта нода: выбери другой адрес или порт",
  "field.reality.server_names.required": "Цель — IP-адрес: перечисли имена из её сертификата",
  "field.reality.server_names.length": "Не больше 8 имён",
  "field.reality.server_names.invalid": "Нужно имя хоста без звёздочек, например www.example.org",
  "field.reality.server_names.duplicate": "Каждое имя — только один раз",
  "field.reality.short_ids.invalid": "Шестнадцатеричные цифры, чётное число, не больше 16",
  "field.reality.short_ids.length": "От 1 до 8 значений",
  "field.xhttp.path.invalid": "Начинается с /, дальше буквы, цифры и / _ -, не больше 64 символов",
  "field.xhttp.host.invalid": "Пусто или имя хоста, например cover.example.org",
  "field.xhttp.mode.invalid": "Авто, packet up, stream up или stream one",
  "field.xhttp.x_padding_bytes.invalid": "Запиши как мин-макс, например 100-1000: каждое от 1 до 4096, первое не больше второго",
  "field.reality.short_ids.duplicate": "Каждое значение — только один раз",
  "field.security.invalid_enum": "REALITY или TLS",
  "field.transport.invalid_enum": "XHTTP, TCP или WebSocket",
  "field.transport.requires_tls": "WebSocket работает только с TLS: переключи «Защита» на TLS",
  "field.transport.unsupported": "TCP с Vision работает только с REALITY: для TLS выбери XHTTP или WebSocket",
  "field.tls_mode.required": "Выбери сертификат ноды: Let's Encrypt или самоподписанный",
  "field.tls_mode.invalid_enum": "Let's Encrypt или самоподписанный",
  "field.tls_mode.unsupported": "Режим сертификата относится к TLS; у REALITY его нет",
  "field.sni.format": "Доменное имя вроде node.example.org (для Let's Encrypt нужен настоящий домен)",
  "field.sni.unsupported": "Имя сервера относится к TLS; у REALITY его нет",
  "field.cdn.unsupported": "CDN относится к TLS; у REALITY его нет",
  "field.cdn.host.required": "Самоподписанному сертификату нужен хост CDN: его принимает только CDN",
  "field.cdn.host.format": "Простое доменное имя вроде cdn.example.org, без схемы и пути",
  "field.cdn.port.out_of_range": "Порт CDN — от 1 до 65535",
  "field.ws.path.format": "Начинается с /, дальше буквы, цифры и / _ -, не больше 64 символов",
  "field.ws.host.format": "Пусто или имя хоста, например cover.example.org",
  "field.xhttp.host.unsupported": "Клиенты TLS берут Host из хоста CDN или имени сервера: оставь пустым",
  "field.egress.invalid_enum": "Напрямую или WARP",
  "field.reality.fingerprint.invalid_enum": "Chrome, Firefox, Safari, iOS, Edge или случайный",
  "field.reality.target_kind.invalid_enum": "Сайт этой ноды или другой сайт",
  "field.hysteria2.tls_mode.unsupported": "Сертификат Let’s Encrypt на IP-адрес пока недоступен: возьми домен или самоподписанный",
};

export const ru: Messages = { ...core, ...opsRu, ...usersRu, ...securityRu, ...profilesRu, ...subsRu, ...healthRu, ...updatesRu, ...awgRu, ...warpRu, ...integrationsRu, ...telegramRu, ...portsRu, ...editionRu, ...checksRu, ...decoyRu, ...bulkRu, ...countryRu, ...probesRu, ...connectionsRu, ...journalRu, ...relayRu, ...waysRu, ...tgproxyRu, ...clientcompatRu, ...protocolsRu, ...aiRu, ...graphRu, ...waysgraphRu, ...fleetmapRu, ...observabilityRu, ...debugRu, ...resourcesRu, ...tasksRu, ...followupRu, ...osupdatesRu, ...fleetuiRu, ...clientlogsRu, ...trusttunnelRu, ...dnstunnelRu, ...mistRu,...tcpshareRu, ...subhostRu, ...submirrorRu, ...shellRu, ...hideRu, ...overviewRu, ...nodesviewRu, ...windowsRu, ...nodepageRu, ...userslistRu, ...userspageRu, ...usersgroupRu, ...usersextraRu, ...decoysitesRu, ...planwordsRu, ...nodeswaysRu, ...nodewaysRu, ...profilespageRu, ...profileversionsRu, ...healthpageRu, ...reachpageRu, ...profilesrvRu, ...profilenewRu, ...subspnRu, ...subshxRu, ...subsrtRu, ...subsdnsRu, ...updatespageRu, ...settingspageRu, ...aipageRu, ...igpageRu, ...igregRu, ...aspageRu, ...nodeshareRu, ...channelRu, ...countrynowRu, ...sniRu, ...peoplenotifyRu, ...guardRu, ...dnspageRu, ...resolverRu, ...nodepresetRu, ...adblockRu, ...routerpageRu, ...routerloginRu };
