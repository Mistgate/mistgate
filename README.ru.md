<div align="center">

<img src="web/public/favicon.svg" width="96" height="96" alt="Логотип Mistgate">

<h1>Mistgate</h1>

<p>Панель для своего небольшого VPN: несколько твоих серверов и люди, которым ты даёшь к ним доступ.</p>

<p>
<a href="#насколько-это-стабильно"><img alt="Статус: бета" src="https://img.shields.io/badge/%D1%81%D1%82%D0%B0%D1%82%D1%83%D1%81-%D0%B1%D0%B5%D1%82%D0%B0-f2c46b"></a>
<a href="https://github.com/Mistgate/mistgate/releases/latest"><img alt="Последний релиз" src="https://img.shields.io/github/v/release/Mistgate/mistgate?sort=semver&color=b8acf2"></a>
<a href="https://github.com/Mistgate/mistgate/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Mistgate/mistgate/actions/workflows/ci.yml/badge.svg?branch=main"></a>
<a href="LICENSE"><img alt="Лицензия: AGPL-3.0" src="https://img.shields.io/github/license/Mistgate/mistgate?color=b8acf2"></a>
<a href="https://x.com/mistgateapp"><img alt="Mistgate в X" src="https://img.shields.io/badge/X-%40mistgateapp-000000?logo=x&logoColor=white"></a>
</p>

<p><a href="https://mistgate.app/ru/docs/"><b>Документация</b></a> · <a href="#быстрый-старт"><b>Установка</b></a> · <a href="#протоколы"><b>Протоколы</b></a> · <a href="#что-умеет"><b>Возможности</b></a> · <a href="#насколько-это-стабильно"><b>Стабильность</b></a> · <a href="#сравнение-с-другими-панелями"><b>Сравнение</b></a></p>

<p><a href="README.md">English</a> · <a href="README.zh.md">简体中文</a> · <a href="README.fa.md">فارسی</a> · <a href="README.tr.md">Türkçe</a></p>

</div>

<img alt="Демо Mistgate: нода добавляется по SSH из браузера, получает профиль, выходит на связь и появляется на странице человека" src="docs/images/video/hero-ru.webp" width="100%">

Панель ставится на один сервер, а VPN-серверы подключаются к ней как ноды. Всё остальное делается в браузере.

- **Каждому человеку одна ссылка.** Приложение берёт из неё все серверы, которые ему положены. В браузере та же ссылка открывает страницу с инструкцией.
- **Серверы настраивает панель.** Она заходит по SSH, ставит свой агент и применяет настройки протоколов.
- **Она же их проверяет.** Каждые 5 минут панель подключается к каждому серверу так же, как приложение, и поднимает алерт, если не вышло.
- **VPN-трафик идёт мимо панели.** Приложение подключается прямо к ноде, и ноды работают, даже когда панель лежит.

Docker и сервер базы данных не нужны: панель и агент ноды это два бинарника на Go, рядом SQLite и systemd.

## Быстрый старт

Понадобятся:

- сервер для панели: Linux на amd64 или arm64 с systemd, свободные TCP-порты 80 и 443;
- домен, который указывает прямо на этот сервер, без CDN (здесь `panel.example.com`);
- ещё хотя бы один сервер, уже для самого VPN: Ubuntu 22.04 и новее или Debian 12 и новее.

На сервере панели выполни:

```sh
curl -fsSL https://mistgate.app/install.sh | sudo bash -s -- --public-url https://panel.example.com
```

Установщик проверит подпись релиза, запустит панель под systemd и напечатает одноразовую ссылку для настройки, она действует 30 минут. Файрвол он не меняет. Для проверки подписи нужен `openssh-client` с поддержкой `ssh-keygen -Y verify` или OpenSSL 3.2 и новее. Параметры и ручная установка описаны на странице [Установка панели](docs/ru/getting-started/install-panel.md).

Дальше:

1. Открой ссылку и создай аккаунт владельца: с passkey или с паролем и кодом из приложения-аутентификатора.
2. Добавь VPN-сервер: **Ноды → Добавить ноду** ([Добавление ноды](docs/ru/getting-started/add-node.md)).
3. Создай профиль: **Профили → Новый профиль**, и поставь его на ноду. Профиль хранит настройки одного протокола.
4. Добавь человека в разделе **Пользователи** и отправь ему ссылку ([Первые пользователи](docs/ru/getting-started/first-users.md)).

Установить панель может и ИИ-агент, который умеет запускать `ssh`: вот [готовый промпт](docs/ru/getting-started/ai-agents.md#установка-mistgate-с-ai-агентом). Аккаунт владельца всё равно создаёшь ты.

## Протоколы

| Протокол | Чем открыть |
|:--|:--|
| **[Hysteria2](docs/ru/guide/hysteria2.md)**<br>UDP (QUIC), официальное ядро. Обфускация Salamander, port hopping. | Happ, приложения на ядре Mihomo, приложения sing-box |
| **[VLESS](docs/ru/guide/vless.md)**<br>TCP, ядро xray-core. REALITY или TLS, напрямую и за CDN. | Happ, приложения на ядре Mihomo, приложения sing-box |
| **[AmneziaWG](docs/ru/guide/amneziawg.md)**<br>UDP. Версии 3.1 и 2.0, у каждого устройства свой ключ. | AmneziaVPN, приложения на ядре Mihomo |
| **[TrustTunnel](docs/ru/guide/trusttunnel.md)** (эксперимент)<br>VPN внутри обычного HTTPS с настоящим сертификатом. | Официальные приложения TrustTunnel, приложение Mistgate |
| **[MTProto](docs/ru/guide/mtproto.md)** (эксперимент)<br>Прокси только для Telegram, это не VPN. | Telegram |
| **[Mist](docs/mist-v1.md)** (эксперимент)<br>Собственный протокол Mistgate. Соединение не рвётся, когда устройство переходит в другую сеть. | Приложение Mistgate с версии 0.1.11 |
| **[DNS-туннель](docs/ru/guide/dns-tunnel.md)** (эксперимент)<br>TCP внутри запросов DNS, для сетей, где больше ничего не проходит. Медленный: хватит на сообщения и лёгкие страницы. | Приложение Mistgate с версии 0.1.12 |

Экспериментальные протоколы новые и в деле ещё не проверены. Сначала дай такой одному-двум людям, а потом уже всем.

По ссылке-подписке приходят Hysteria2, VLESS и AmneziaWG, формат панель выбирает сама по приложению. Не каждое приложение понимает любой профиль, об этом страница [Что где работает](docs/ru/guide/subscriptions/link.md#что-где-работает). Ключи для AmneziaVPN, TrustTunnel и Telegram лежат на странице человека.

Есть и своё приложение, [Mistgate для Windows](https://github.com/Mistgate/mistgate-client). Оно работает и с этими панелями, и с обычными ссылками-подписками.

VMess, Trojan, Shadowsocks, TUIC и обычный WireGuard не поддерживаются. Как добавить новый протокол, описано в разделе [Контракт протокольного плагина](docs/ru/reference/architecture.md#контракт-протокольного-плагина).

## Что умеет

<img alt="Как устроен Mistgate: ты работаешь в админке, приложение берёт ссылку у панели, VPN-трафик идёт от приложения к ноде, нода держит связь с панелью" src="docs/ru/diagrams/how-it-fits.svg" width="720">

В роликах ниже настоящая админка с выдуманными данными.

### Сервер добавляется из браузера

Введи адрес сервера и сверь его SSH-ключ с тем, что показывает хостер. Панель зайдёт со своим SSH-ключом или по паролю, проверит сервер, откроет порты во включённом UFW или firewalld и поставит подписанный агент. Можно и не пускать панель по SSH, а самому выполнить на сервере одноразовую команду. [Добавление ноды](docs/ru/getting-started/add-node.md)

<p><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/addnode-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/addnode-light-en.webp"><img alt="Окно «Новая нода»: адрес сервера, вход, проверки и шаги установки, пока нода не подключится" src="docs/images/readme/addnode-dark-en.webp" width="720"></picture></p>

### У каждого человека своя ссылка и страница

На странице по ссылке есть инструкция для его телефона или компьютера, остаток дней и трафика и список его устройств. Страница есть на пяти языках. В админке ты ограничиваешь трафик, срок и число устройств, а группы определяют, какие серверы человек получит. [Страница пользователя](docs/ru/guide/user-page.md), [Пользователи и группы](docs/ru/guide/users-and-groups.md)

<p><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/link-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/link-light-en.webp"><img alt="Карточка человека в админке: трафик, ссылка-подписка и окно с её QR-кодом" src="docs/images/readme/link-dark-en.webp" width="720"></picture></p>

### Проверки глазами клиента

Бывает, что сервер на связи, а люди подключиться не могут. Поэтому панель поднимает настоящий туннель к каждому профилю на каждой ноде и открывает через него две страницы. В таблице видно время ответа или причину сбоя. После двух неудач подряд появляется алерт.

Ещё на каждой ноде идут 23 проверки самого сервера, например диска, часов и сертификатов. Для части проблем панель предлагает исправление и запускает его только после твоего подтверждения. [Здоровье](docs/ru/operations/health.md)

<p><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/health-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/health-light-en.webp"><img alt="Таблица проверок: ноды и протоколы с временем ответа, у ноды со сбоем раскрыта причина" src="docs/images/readme/health-dark-en.webp" width="720"></picture></p>

### Несколько протоколов на одном TCP 443

Во многих сетях открыт только TCP 443. На этом порту одна нода может держать сразу VLESS, TrustTunnel и MTProto. Агент читает имя, которое запрашивает клиент, и передаёт соединение нужному сервису, ничего не расшифровывая. Если поставить второй профиль на занятый порт, панель предложит разместить его рядом с первым и покажет, какую DNS-запись добавить. [Один 443 на всех](docs/ru/guide/shared-port.md)

<img alt="Один TCP 443, несколько сервисов: агент выбирает сервис по имени, которое запросил клиент" src="docs/ru/diagrams/shared-443.svg" width="720">

### Обновления с откатом

Без тебя ноды не обновляются. Когда ты запускаешь обновление, первой его получает одна нода, и у неё есть до 5 минут, чтобы пройти проверки. Остальные идут следом, по одной или по две. Если нода проверку не прошла, к ней возвращается прежняя версия, а обновление встаёт на паузу.

Панель обновляется по кнопке. Если новая версия не проработала 45 секунд без перезапуска, вернётся старая вместе с данными. Обновления безопасности и перезагрузки самих серверов тоже можно запускать из панели. [Обновления](docs/ru/operations/updates.md)

<p><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/updates-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/updates-light-en.webp"><img alt="Страница «Обновления»: первая нода обновляется и проходит проверку, потом раскатка идёт дальше" src="docs/images/readme/updates-dark-en.webp" width="720"></picture></p>

### ИИ готовит изменения, ты одобряешь

В админке есть ассистент: облачная модель, которую ты подключаешь своим API-ключом. Он отвечает на вопросы о нодах и людях и готовит изменения, но ничего не меняется, пока ты не нажмёшь **Применить**. Твои вопросы и всё, что ассистент прочитал, уходят провайдеру, которого ты выбрал.

Внешний агент подключается через MCP. Его изменения в нодах, профилях и общих настройках ждут, пока владелец одобрит их в админке. Отдельных людей он может менять и без одобрения, по умолчанию до 10 в час. [Ассистент](docs/ru/guide/assistant.md), [MCP-сервер](docs/ru/reference/mcp.md)

<p><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/assistant-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/assistant-light-en.webp"><img alt="Ассистент: вопрос, ответ с предложенными изменениями, «Одобрить и применить» и строка о том, что применено" src="docs/images/readme/assistant-dark-en.webp" width="720"></picture></p>

### И ещё

- **Обход блокировок.** [Ретрансляция](docs/ru/guide/relays.md) ведёт людей на сервер через другую твою ноду. [Доступность](docs/ru/operations/reachability.md) проверяет, открываются ли серверы изнутри страны; по умолчанию она выключена, и большинство источников работает только в России. Профиль может выходить в интернет через [WARP](docs/ru/guide/warp.md).
- **Сайты-ширмы.** Посторонний, который откроет ноду или панель, увидит обычный сайт: [собранный из шаблона](docs/ru/guide/decoy-site.md#сайт-из-шаблона) или твой собственный. Админка спрятана за секретным путём или именем хоста.
- **DNS для приложений.** [Пресеты](docs/ru/guide/dns.md) задают DNS-серверы, блокируют рекламу и пускают сайты страны мимо VPN. Пресет можно дать группе или одному человеку.
- **Telegram.** Один бот шлёт [алерты админу](docs/ru/operations/telegram-alerts.md). Другой [пишет людям](docs/ru/guide/notifications.md), когда кончается срок или трафик или не работают их серверы. Пока ты их не настроишь, оба выключены.
- **Уход за серверами.** Можно посмотреть репутацию адреса ноды и какие сайты с неё открываются (с [v0.2.3](https://github.com/Mistgate/mistgate/releases/tag/v0.2.3)), [закрыть сервер через UFW](docs/ru/guide/nodes/server.md#сервер), [блокировать BitTorrent](docs/ru/guide/torrent-protection.md).
- **Бэкапы.** [Зашифрованные копии](docs/ru/operations/backups.md) уходят в твой бакет Cloudflare R2 или в файл. Перед восстановлением панель покажет, что лежит в копии, и только потом что-то изменит.
- **Панель без публичного сервера.** Она может работать [дома за NAT](docs/ru/guide/subscription-host.md) или [на Cloudflare Workers](docs/ru/getting-started/install-edge.md), это пока предварительная версия. Оба варианта в деле ещё не проверены.

Часть настроек по умолчанию рассчитана на людей в России. Всё это можно поменять.

## Насколько это стабильно

Это бета, и проект молодой: v0.1.0 вышла 3 октября 2026 года. До 1.0 могут меняться API, хранимые настройки и протокол ноды. Обновление со старых версий пока не проверяется автоматически. Что осталось сделать до 1.0, написано на странице [Статус и план](docs/ru/roadmap/status.md).

Сам я держу на Mistgate шесть своих серверов для семьи и друзей.

- **Соединения.** Пока панель лежит, нода работает на последних настройках, а когда ты меняешь что-то у человека, сервер не перезапускается. В [бенчмарке](docs/ru/reference/benchmarks.md) добавление и удаление пользователей и перезапуск панели не оборвали ни одного соединения.
- **Тесты.** [CI](.github/workflows/ci.yml) запускается на каждый push: тесты панели, агента и админки, race-детектор, `govulncheck`, установщик на Debian и Ubuntu. [Сквозной прогон](scripts/e2e-wsl.sh) с настоящими клиентами (Hysteria2, AmneziaWG, Xray, mihomo, sing-box) запускается вручную перед каждым релизом.
- **Подписанные релизы.** GitHub Actions собирает каждый тег в черновик релиза. Я пересобираю его из тега на машине с офлайн-ключом релизов и подписываю только бинарники, совпавшие байт в байт. Панель и ноды ставят только подписанные сборки. [Релизы и подпись](docs/ru/operations/releases.md)

Mistgate пишется с помощью ИИ-агентов. Я читаю то, что они пишут, и решаю, что попадёт в main и в релиз; проверки выше для их кода те же, что для любого другого. Коммиты, написанные с агентом, помечены строкой `Co-Authored-By`, а правила для агентов лежат в [AGENTS.md](AGENTS.md).

## Сравнение с другими панелями

**Другие впереди** по числу протоколов, размеру сообщества, ролям админов и Telegram-ботам. Бери одну из них, если нужны VMess, Trojan, Shadowsocks, TUIC или обычный WireGuard, несколько админов с разными правами или управление панелью из Telegram.

**Mistgate отличается** тем, как работает с серверами: сам подключает их по SSH, проверяет через настоящий туннель и ставит только подписанные обновления. У AmneziaWG отдельный ключ на каждое устройство.

**Память.** В простое панель занимает 39-44 МиБ, а 3x-ui 73-76. Если VPN работает на том же сервере, всё наоборот: 92 МиБ против 81.

<details>
<summary>Таблица: Mistgate, 3x-ui, Remnawave, Hiddify, PasarGuard, s-ui</summary>

| | Mistgate | 3x-ui | Remnawave | Hiddify | PasarGuard | s-ui |
|:--|:--|:--|:--|:--|:--|:--|
| Работает без Docker | ✅ | ✅ | ❌ | ✅ | 🟡 частично | ✅ |
| База данных | SQLite | SQLite или PostgreSQL | PostgreSQL + Redis | MySQL + Redis | SQLite, MySQL, MariaDB или PostgreSQL | SQLite |
| Память панели в простое | 39-44 МиБ¹ | 73-76 МиБ¹ | 436-464 МиБ¹ | не измеряли | 273-277 МиБ¹ | не измеряли |
| Добавить ноду из панели (SSH) | ✅ | ❌ | ❌ | ❌ | ❌ | ? |
| Hysteria2 | ✅ нативно | ✅ | 🟡 частично | ✅ | ✅ | ✅ |
| VLESS REALITY | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| AmneziaWG | ✅ нативно, 2.0 и 3.1 | ✅ 3.1 | ❌ | ❌ | ❌ | ❌ |
| TrustTunnel | ✅ экспериментально | ❌ | ❌ | ❌ | ❌ | ❌ |
| Прокси для Telegram (MTProto) | ✅ экспериментально | ✅ | ❌ | ✅ | ✅ в исходниках | ❌ |
| WireGuard | ❌ | ✅ | 🟡 только через конфиг ядра | ✅ | ✅ | ✅ |
| TUIC | ❌ | ✅ | ❌ | ✅ | 🟡 ядро sing-box, только в исходниках | ✅ |
| VMess, Trojan, Shadowsocks | ❌ | ✅ | 🟡 частично | ✅ | ✅ | ✅ |
| Подписки Xray JSON или sing-box | ✅ обе | Xray JSON | ✅ обе | ✅ обе | ✅ обе | sing-box |
| Ретрансляция через ноду входа | ✅ | 🟡 цепочка исходящих | 🟡 мост вручную | ✅ домены-реле | ? | ? |
| Сайт-ширма | ✅ | 🟡 только Hysteria2 | ? | ✅ | ? | ? |
| Лимит устройств | ✅ | ✅ | ✅ | ? | ✅ | ? |
| Несколько админов с ролями | ❌ один админ | ? | ❌ | ✅ | ✅ | ? |
| Проверки и алерты | ✅ проверки глазами клиента, доктор, доступность из страны | ✅ монитор туннеля (включается отдельно) | ✅ статус, Prometheus | 🟡 частично | 🟡 частично | 🟡 только статус |
| Telegram-бот | 🟡 алерты админам, уведомления людям | ✅ | 🟡 частично | ✅ | ✅ | 🟡 только сторонний бот |
| Встроенный MCP-сервер для ИИ-агентов | ✅ | ❌ | ❌ | ? | ? | ? |

¹ Приватная память всей группы панели в простое, 0–200 пользователей, без подключённой ноды, на тестовом сервере с 1 vCPU и 1 ГБ (у 3x-ui в группе есть его ядро Xray и fail2ban). Методика, версии и ограничения: [Бенчмарки](docs/ru/reference/benchmarks.md). «?» значит, что в README и документации проекта об этом не сказано. «❌» у другого проекта значит, что он сам так говорит или что в его исходном коде возможность не упоминается (поиск по коду 24 ноября 2026 года). «Нативно» значит, что на ноде работает собственное ядро протокола, а не его реализация внутри Xray или sing-box.

</details>

Все источники, проверены 9 октября 2026 года и частично 24 ноября: [Сравнение с другими панелями](docs/ru/reference/comparison.md).

## Документация

Вся документация на [mistgate.app/ru](https://mistgate.app/ru/docs/) и в папке [`docs/`](docs/README.md).

- Начать: [Обзор](docs/ru/getting-started/overview.md), [Требования](docs/ru/getting-started/requirements.md), [Первые пользователи](docs/ru/getting-started/first-users.md)
- Обслуживать: [Здоровье](docs/ru/operations/health.md), [Обновления](docs/ru/operations/updates.md), [Бэкапы](docs/ru/operations/backups.md), [Решение проблем](docs/ru/operations/troubleshooting.md)
- Автоматизировать: [CLI](docs/ru/reference/cli.md), [API](docs/ru/reference/api.md), [MCP-сервер](docs/ru/reference/mcp.md), [Архитектура](docs/ru/reference/architecture.md)

## Участие в разработке

Баг-репорты, исправления и правки документации приветствуются. В [CONTRIBUTING.md](CONTRIBUTING.md) (на английском) описаны сборка, устройство кода и проверки. Для coding-агента есть [AGENTS.md](AGENTS.md) и [готовый промпт](docs/ru/getting-started/ai-agents.md#доработка-кода-с-coding-агентом).

## Безопасность

Об уязвимостях сообщай закрыто, как описано в [SECURITY.md](SECURITY.md). Делай копии каталога данных панели `/var/lib/mistgate`: там база, мастер-ключ и CA, которому доверяют ноды.

## Лицензия

[GNU Affero General Public License v3.0 only](LICENSE). Если ты запускаешь изменённую панель для других, ссылка «Исходный код» в её админке (`serve --source-url`) должна вести на твои исходники.

## История звёзд

<a href="https://www.star-history.com/?repos=mistgate%2Fmistgate&type=date&legend=top-left">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&theme=dark&legend=top-left" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&legend=top-left" />
   <img alt="График звёзд на GitHub" src="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&legend=top-left" />
 </picture>
</a>
