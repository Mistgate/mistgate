---
title: API админки
description: Connect-RPC API, на котором работает админка, как звать его через curl и сгенерированный клиент, API-токены и их профили и что токену можно, а что нельзя.
meta:
  Протокол: "Connect-RPC"
  Доступ: "API-токен"
  Проверки: "роли, валидация, аудит"
---

- **Тот же API.** Скрипты пользуются тем же API, что и админка, с теми же проверками ролей, валидацией и журналом аудита.
- **Токен вместо cookie.** Вместо cookie сессии скрипт присылает API-токен.
- **Агентам через MCP.** ИИ-агенты используют те же токены через MCP-сервер.

Админка общается с панелью через Connect-RPC API. Скрипты пользуются тем же API — с теми же проверками ролей, валидацией и журналом аудита, — только вместо cookie сессии присылают API-токен. ИИ-агенты используют те же токены через [MCP-сервер](mcp.md).

*Адрес*

## Где находится API

Каждая процедура — POST на адрес админки плюс `api/` и путь процедуры:

```text
<адрес админки>api/mistgate.admin.v1.<Service>/<Method>
https://panel.example.com/<prefix>/api/mistgate.admin.v1.UserService/ListUsers
```

Адрес админки — тот, что напечатал `mistgate setup` (владельцу его показывает **Настройки → Домены**): с секретным префиксом, на секретном хосте или на отдельном адресе. API доступен только там; на публичной стороне тот же путь отдаёт сайт-ширму.

Обработчики — это обработчики connect-go, поэтому работают протоколы Connect (JSON или бинарный protobuf), gRPC и gRPC-Web. Примеры здесь используют Connect с JSON.

*Состав*

## Сервисы

API описан в `proto/mistgate/admin/v1/`. Сгенерированный код лежит в репозитории: Go в `gen/mistgate/admin/v1` (пакеты `adminv1` и `adminv1connect`), TypeScript в `web/src/gen`.

| Сервис | Файл | Что охватывает |
|---|---|---|
| `AuthService` | `auth.proto` | Вход, passkey, пароль, сессии, повторное подтверждение, журнал аудита, настройки капчи |
| `InstanceService` | `instance.proto` | Оформление, адреса админки и подписок |
| `FleetService` | `fleet.proto` | Обзор и лента событий |
| `NodeService` | `node.proto` | Ноды: список, подробности, настройки, команды установки, перезапуски, логи, вывод из флота |
| `ProfileService` | `profile.proto` | Протоколы, профили и профили на нодах |
| `GroupService` | `group.proto` | Группы |
| `UserService` | `user.proto` | Пользователи, их трафик, устройства и ссылка подписки |
| `DeviceService` | `device.proto` | Устройства AmneziaWG и их ключи |
| `RouterService` | `router.proto` | Роутеры с Mistgate: что они сообщили о себе в последний раз, и их команды |
| `SubscriptionService` | `subscription.proto` | Настройки подписок и правила для приложений |
| `DnsService` | `dns.proto` | DNS-пресеты, пресеты, которые нода предлагает на странице пользователя, и выборы людей |
| `HealthService` | `health.proto` | Алерты, проверки глазами клиента, доктор и его исправления |
| `UpdateService` | `update.proto` | Пакет релиза, обновления нод, расписания и раскатки, обновления панели |
| `ProvisioningService` | `provisioning.proto` | Установка нод по SSH и сохранённый SSH-доступ к нодам |
| `WarpService` | `warp.proto` | Аккаунты WARP нод |
| `AwgService` | `awg.proto` | Помощники редактора профиля AmneziaWG |
| `BackupService` | `backup.proto` | Зашифрованные бэкапы панели |
| `TrustTunnelService` | `trusttunnel.proto` | Ключ TrustTunnel человека и ссылки `tt://` (пакет `mistgate.trusttunnel.v1`; уровень записи админа, закрыт для токенов API и MCP) |
| `TelegramService` | `telegram.proto` | Telegram-бот и чат каждого админа (только владелец и вошедшие админы; закрыт для токенов API и MCP) |
| `UserNotifyService` | `usernotify.proto` (пакет `mistgate.usernotify.v1`) | Отдельный Telegram-бот, который пишет людям об их доступе, и чаты каждого человека: коды привязки, отключение уведомлений, отвязка, лимит чатов (вошедшие админы; бот и лимит — только у владельца, смена и сброс бота требуют повторного подтверждения; закрыт для токенов API и MCP) |
| `FirewallService` | `firewall.proto` (пакет `mistgate.firewall.v1`) | Firewall сервера узла через UFW: план, включение с взведённым откатом, подтверждение, исключения, выключение, проверка (только владелец, закрыт для токенов API и MCP; включение, выключение и смена исключений требуют повторного подтверждения) |
| `SubscriptionMirrorService` | `submirror.proto` (пакет `mistgate.submirror.v1`) | Узлы, которые отдают подписки, пока панель недоступна: список с состоянием, проверка узла и имени, выбор, выключение (только владелец; выбор и выключение требуют повторного подтверждения). Токен с профилем «Админ» читает список без адресов зеркал; инструменты MCP меняют зеркало по плану, который одобрил владелец |
| `RouterGateService` | `routergate.proto` (пакет `mistgate.routergate.v1`) | Удалённый вход на роутеры: нода и домен, записи CAA, открытие и завершение входа (только владелец; сохранение, выключение и открытие требуют повторного подтверждения). Токенам и MCP он недоступен |
| `ApiTokenService`, `ApprovalService` | `integrations.proto` | API-токены и одобрения владельца |
| `CheburcheckService`, `BsbordService` | `cheburcheck.proto`, `bsbord.proto` | Источники cheburcheck и bsbord [проверки из страны](../operations/reachability.md): настройки, статус и проверка, а у bsbord ещё список единиц и запрос цены (только владелец; изменение и отключение источника и запрос цены требуют повторного подтверждения; закрыт для токенов API и MCP) |

Справочник по каждому полю — комментарии в proto-файлах. Соглашения (`common.proto`):

- Идентификаторы — непрозрачные строки с префиксом: `nod_…`, `usr_…`, `prf_…`, `grp_…`, `dev_…`, `inb_…` (профиль на ноде).
- Время — Unix-секунды в полях с окончанием `_unix`; 0 — не задано. Счётчики байтов — беззнаковые 64-битные.
- В JSON имена полей в lowerCamelCase (`pageSize`), перечисления — по именам (`USER_FILTER_ONLINE`), 64-битные целые — строками (на входе числа тоже принимаются).
- Изменения используют optional-поля: отсутствующее поле не меняется.
- Ошибки — коды Connect с короткими сообщениями: `not_found`, `already_exists`, `invalid_argument`, `failed_precondition`, `aborted` (кто-то изменил раньше), `permission_denied`, `unauthenticated`, `resource_exhausted`.

*Доступ*

## API-токены

Владелец создаёт токены в **ИИ → MCP и токены → Новый токен** (нужно свежее повторное подтверждение входа):

| Поле | Правило |
|---|---|
| Название | От 1 до 64 символов, без повторов среди действующих токенов без учёта регистра. Именно его показывает журнал аудита. |
| Доступ | Профиль: **Только чтение**, **Оператор** или **Админ**. |
| Срок жизни | По умолчанию 90 дней, не больше 365. Токен всегда истекает; чтобы продлить, создайте новый и отзовите старый. |
| Запросов в минуту | По умолчанию 120, от 1 до 600. |

Секрет выглядит как `tk1_` и 43 символа, безопасных для URL. Его показывают один раз; панель хранит только его SHA-256 и последние четыре символа (чтобы различать токены в списке). Одновременно может быть не больше 50 действующих токенов. Список показывает, когда и откуда каждый токен использовался последний раз и через что (API или MCP).

**Отозвать** останавливает токен сразу: следующий его запрос отклоняется, а изменения, которые он запланировал через MCP и ещё не применил, отменяются. Отзыв требует повторного подтверждения.

### Аутентификация

Передавайте токен в одном заголовке `Authorization` со схемой Bearer:

```text
Authorization: Bearer tk1_...
```

Запрос с заголовком Bearer оценивается только по токену; cookie не смотрятся. Отказы:

| Статус | `code` в ответе | Сообщение |
|---|---|---|
| 401 | `unauthenticated` | `not signed in` (токена нет, он искажён или неизвестен), `token revoked`, `token expired` |
| 403 | `permission_denied` | `this call is not available to API tokens`, `this token's profile cannot do this`, `this needs the owner's approval; it is not available over the API`, `this is used only while the MCP server makes a plan; it is not available over the API` |
| 429 | `resource_exhausted` | `too many requests for this token, slow down`, с `Retry-After` |

*Примеры*

## Вызов API

### Через curl

```sh
TOKEN=$(head -n1 ~/.config/mistgate/token)
ADMIN=https://panel.example.com/<prefix>/

curl -sS "${ADMIN}api/mistgate.admin.v1.UserService/ListUsers" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"filter": "USER_FILTER_ONLINE", "pageSize": 20}'
```

Изменение выглядит так же. Продлить двух пользователей на 30 дней (профиль «Оператор» и выше):

```sh
curl -sS "${ADMIN}api/mistgate.admin.v1.UserService/ExtendUsers" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"userIds": ["usr_...", "usr_..."], "days": 30}'
```

Ошибка приходит в JSON с HTTP-статусом ошибки:

```json
{"code": "permission_denied", "message": "this token's profile cannot do this"}
```

### Через сгенерированный клиент

Пакеты Go импортируются из модуля `github.com/mistgate/mistgate`; закрепите тег релиза или коммит, потому что до 1.0 API ещё может меняться. Базовый адрес клиента — адрес админки плюс `api`:

```go
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
)

// bearer adds the API token to every request.
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func main() {
	raw, err := os.ReadFile(os.Getenv("MISTGATE_TOKEN_FILE"))
	if err != nil {
		log.Fatal(err)
	}
	token := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
	hc := &http.Client{Transport: bearer{token}}

	// The admin URL that `mistgate setup` printed, plus "api".
	base := "https://panel.example.com/<prefix>/api"
	users := adminv1connect.NewUserServiceClient(hc, base)

	resp, err := users.ListUsers(context.Background(), connect.NewRequest(&adminv1.ListUsersRequest{PageSize: 10}))
	if err != nil {
		log.Fatal(connect.CodeOf(err), err)
	}
	for _, u := range resp.Msg.GetUsers() {
		fmt.Println(u.GetId(), u.GetName(), u.GetStatus())
	}
}
```

Для другого языка сгенерируйте клиент из `proto/` командой `buf generate` с плагином Connect или gRPC для этого языка.

*Пример*

## Telegram-прокси

Профили [MTProto](../guide/mtproto.md) и Telegram-ключ человека используют эти части `ProfileService` и `UserService`:

- `ProtocolInfo.experimental` (из `ProfileService.ListProtocols`): true для нового протокола, ещё не проверенного на практике. У MTProto он выставлен.
- `AppToggles.telegram` в `CreateUser` и `UpdateUser` — переключатель Telegram у человека. Включение создаёт ключ человека, выключение отзывает его. Хотя бы один из `happ` и `amnezia` должен остаться включённым.
- `ListUsers` принимает фильтр `USER_FILTER_TELEGRAM`: люди с включённым переключателем Telegram, независимо от ключа и профилей MTProto. Каждый пользователь в списке несёт `access_telegram` (переключатель включён и для человека пригоден сервер MTProto) и `telegram_issued` (ключ создан).
- `GetTelegramLinks` читает прокси человека: `has_key`, `key_device_id`, `key_issued_unix` и ссылки `tg://proxy`, по одной на ноду и профиль; `ipv6`, `relay` и `via` отмечают IPv6-двойник ноды и двойник ретрансляции. Ничего не пишет. Ссылка несёт секрет человека, поэтому обращайтесь с ответом как с паролем.
- `IssueTelegramKey` создаёт ключ, если его нет (нужны включённый переключатель и человек, который не отключён; лимит устройств не действует), `RotateTelegramKey` даёт ему новый секрет, и все прежние ссылки перестают работать (`not_found` «key», если ключа нет), а `RevokeTelegramKey` отзывает ключ и оставляет переключатель включённым. Каждый отвечает прокси человека, как `GetTelegramLinks`. Ключ — устройство человека вида `DEVICE_KIND_TELEGRAM_KEY`, и `RevokeDevice` тоже его удаляет.

Все четыре вызова — для владельца и помощников и закрыты для API-токенов, как и другие вызовы, возвращающие учётные данные.

*Пример*

## Человек в нескольких группах

У человека одна основная группа (`User.group_id`, с `group_name` и `group_color`) и сколько угодно дополнительных: `User.extra_group_ids` и согласованные с ними по порядку `extra_group_names` и `extra_group_colors` (по названию). Только основная группа решает DNS-пресет, шаблон Mihomo, заголовки ответа и цвет; дополнительная только добавляет доступ по правилу из [Человек в нескольких группах](../guide/users-and-groups.md#человек-в-нескольких-группах).

- `UpdateUserRequest.add_group_ids` и `remove_group_ids` меняют дополнительные группы дельтами: две одновременные правки не затирают друг друга, а повтор ничего не делает. `group_id` по-прежнему основная группа; с `group_id` = B и `add_group_ids` = [A] человек получает B основной и сохраняет A дополнительной, а без A прежняя основная остаётся. Отказы — `INVALID_ARGUMENT` с `group_in_both`, `main_group` (основную группу убрать нельзя) и `too_many_groups` (не больше 16 групп, основная в счёте), а для несуществующей группы `NOT_FOUND`.
- `UpdateUserResponse.impact` (и с `dry_run`) говорит, что сделает новый набор групп: какие профили человек получит и потеряет, а `AccessImpact.gained_node_ids` и `lost_node_ids` — на каких нодах он начнёт что-то получать и перестанет получать что-либо. Изменение считается одним изменением человека для [лимита](#ограничения) токена.
- `ListUsersRequest.group_id` находит людей, у которых группа основная или дополнительная, каждого один раз.
- `Group.user_count` — люди, у которых она основная, `Group.extra_user_count` — у кого дополнительная. `DeleteGroup` отказывает (`group_not_empty`) только пока она у кого-то основная; дополнительные участники просто выходят. Запись аудита `user_update` содержит `groups_added` и `groups_removed`, `group_delete` — число вышедших дополнительных участников (`extra_left`).
- `SetUsersNodes` выбирает ноды 1–500 людям одним вызовом и одной транзакцией: ровно одно из `all` (люди используют все ноды), `add_node_ids` (положить ноды в собственный список всех, кто не использует все ноды) или `remove_node_ids` (убрать их). Добавление и удаление не трогают людей, которые используют все ноды, и не пишут тем, у кого уже есть то, что просили; и те и другие приходят в `skipped` с причиной (`all_nodes`, `unchanged` и при удалении `last_node` — человек остался бы без нод). Неизвестная нода или человек — `NOT_FOUND`; выведенную из работы ноду добавить нельзя (`FAILED_PRECONDITION` `node_retired`). В [лимит](#ограничения) токена считаются только действительно изменённые люди; запись аудита — `users_nodes_set`. Включение `all`, здесь или в `UpdateUser`, сохраняет собственный список нод человека, поэтому при выключении список вернётся. Человек получает ноду, когда её даёт одна из его групп и (он использует все ноды или нода есть в его списке); `Node.sharing.people_receiving` и `SetNodeSharingResponse.people_receiving` считают только таких людей, а `people_held_by_list` — людей из получающих групп, у которых в собственном списке ноды нет.
- Старые клиенты работают: клиент, знающий только `group_id`, меняет основную группу, как раньше. Скрипт, который обходит `ListUsers(group_id=X)` и всем ставит `group_id=Y`, теперь затронет и дополнительных участников и сделает Y их основной группой: в таком скрипте фильтруйте по `User.group_id`.

*Пример*

## TrustTunnel

Профили [TrustTunnel](../guide/trusttunnel.md) и ключ человека используют `ProfileService`, `UserService` и собственный сервис `mistgate.trusttunnel.v1.TrustTunnelService`:

- `ProtocolInfo.experimental` у TrustTunnel равен true, как у MTProto.
- `AppToggles.trust_tunnel` в `CreateUser` и `UpdateUser` — переключатель TrustTunnel у человека. Включение создаёт ключ человека, если он активен, выключение отзывает его. Хотя бы один из `happ` и `amnezia` должен остаться включённым.
- `GetTrustTunnelLinks` читает ссылки человека: `has_key`, `key_device_id`, `key_issued_unix` и ссылки `tt://`, по одной на ноду и профиль, где `ipv6`, `relay` и `via` помечают двойников. У ссылки, которую нельзя составить (самоподписанный сервер), пустой `url` и есть `note`. Не создаёт устройство или ключ и не записывает обновление подписки. Первое чтение может пометить ноду, и тогда она всегда отвечает по адресу своего резолвера.
- `IssueTrustTunnelKey` создаёт ключ, если его нет (переключатель должен быть включён, а человек активен; ключ занимает место в лимите устройств, на лимите вызов падает с `device_limit`), а `RevokeTrustTunnelKey` отзывает его и оставляет переключатель включённым. Каждый отвечает так же, как `GetTrustTunnelLinks`.

Ссылка `tt://` несёт секрет человека, поэтому все три вызова — уровень записи админа и закрыты для токенов API и MCP, как и другие вызовы, возвращающие учётные данные. В редакции Cloudflare они отвечают `unavailable_in_edition`.

*Права*

## Профили токенов

Профиль работает как роль админа: **Только чтение** — как «Только чтение», **Оператор** — как «Помощник», **Админ** — как «Владелец». Сверх роли токену доступны только процедуры из фиксированного списка разрешений (`internal/panel/auth/policy_tokens.go`); всё остальное отклоняется при любом профиле. Ни одна процедура из списка не возвращает учётных данных.

| Процедура | Только чтение | Оператор | Админ |
|---|---|---|---|
| `FleetService.Overview`, `FleetService.ListEvents` | да | да | да |
| `NodeService.ListNodes`, `NodeService.GetNode` | да | да | да |
| `NodeService.CheckPorts` | нет | да | да |
| `HealthService.ListAlerts`, `GetChecks`, `GetDoctor` | да | да | да |
| `RouterService.GetRouter` | да | да | да |
| `UserService.ListUsers`, `UserService.GetUser` | да | да | да |
| `GroupService.ListGroups` | да | да | да |
| `ProfileService.ListProfiles`, `ProfileService.GetProfile` (секреты скрыты) | да | да | да |
| `ProfileService.ListProtocols`, `ProfileService.PreviewProfile` | да | да | да |
| `SubscriptionService.GetSubscriptionSettings`, `ListClients`, `TestUserAgent` | да | да | да |
| `UpdateService.GetUpdates`, `GetOsUpdates` | да | да | да |
| `UserService.CreateUser`, `UpdateUser`, `SetUsersEnabled`, `ExtendUsers`, `ResetUserTraffic`, `RevokeDevice` | нет | да | да |
| `HealthService.MuteAlert`, `DismissAlert`, `RunChecksNow`, `RunDoctor` | нет | да | да |
| `RouterService.SendRouterCommand` | нет | да | да |
| `AuthService.ListAudit` | нет | нет | да |
| `HealthService.ApplyFix` | нет | нет | только через одобренный план MCP |
| `UpdateService.StartRollout`, `PauseRollout`, `ResumeRollout`, `CancelRollout`, `RollbackNode` | нет | нет | только через одобренный план MCP |
| `UpdateService.StartOsRollout`, `CancelOsRollout` | нет | нет | только через одобренный план MCP |
| `UpdateService.RefreshOsUpdates` | нет | нет | нет (нажатие владельца в админке) |
| `UpdateService.ScheduleNodeUpdate`, `CancelNodeUpdateSchedule`, `SetUpdateTimezone`, `SetUpdateDownloadTimeout` | нет | нет | только через одобренный план MCP |
| `ProvisioningService.ListNodeServerAccess` (данные подключения, без пароля) | нет | нет | да |
| `ProvisioningService.GetSSHFingerprint` | нет | нет | только пока MCP-сервер составляет план `node_install` |
| `ProvisioningService.StartNodeProvision`, `RotateNodeServerPassword` | нет | нет | только через одобренный план MCP |
| `ProvisioningService.GetPanelSSHKeyRotation` (состояния и отпечатки, без ключей) | нет | нет | да |
| `ProvisioningService.StartPanelSSHKeyRotation`, `RetryPanelSSHKeyRotation`, `FinishPanelSSHKeyRotation` | нет | нет | только через одобренный план MCP |
| `SubscriptionService.UpdateSubscriptionSettings` (общие настройки: приложение на странице пользователя, тексты, свои заголовки ответа, свои шаблоны Mihomo, свои профили маршрутизации для Happ и INCY; сохранение, меняющее шаблон или профиль маршрутизации, — дело владельца: помощник получает `PERMISSION_DENIED` `mihomo_templates_owner_only` или `routing_profiles_owner_only`, токен — только через одобрение владельцем плана `subscription_mihomo_template_set` или `subscription_routing_set`) | нет | только через одобренный план MCP | только через одобренный план MCP |
| `SubscriptionService.PreviewRoutingProfile` | нет | нет | нет (чтение вставленного профиля в админке; агент видит профили в `subscription_settings_get`, а какой профиль получает человек — в `subscription_preview`) |
| `SubscriptionService.PreviewMihomoTemplate` | нет | нет | нет (превью в админке; агент читает шаблон через `subscription_mihomo_template_get`, а какой шаблон получает человек, видит в `subscription_preview`) |
| `ProfileService.CreateProfile`, `UpdateProfile`, `DeleteProfile`, `CreateInbound`, `DeleteInbound`; `GroupService.UpdateGroup` | нет | нет | только через одобренный план MCP |

Закрыто для любого токена: удаление пользователей, ссылка подписки, ключи и ссылки Telegram-прокси и TrustTunnel, устройства и их ключи, снятие блокировки с устройства (`UserService.UnblockDevice`; токен может заблокировать устройство через `RevokeDevice` с `block`, но блокировку снимает только админ), подключение нод, их настройки, перезапуски, логи и вывод из флота, подготовка модуля ядра AmneziaWG, снятие профиля сразу с нескольких нод вместе с удалением или без него (`ProfileService.RemoveProfileFromNodes`), шаги установки по SSH из админки (проверка сервера, повтор задания, показ и удаление сохранённого доступа), создание групп, DNS-пресеты и настройки подписок (кроме списка приложений на странице пользователя через одобренный план), WARP, бэкапы, обновления панели и пересмотр пакета, оформление, токены, одобрения, собственный аккаунт админа (passkey, пароль, сессии, повторное подтверждение) и настройки капчи.

*Одобрение*

## Изменения, которым нужен владелец

Токен никогда не проходит повторное подтверждение. Процедуры, которым оно нужно или которые меняют то, что работает на нодах, напрямую токену недоступны; через обычный API они отвечают 403 «this needs the owner's approval; it is not available over the API».

Добраться до них можно только через [MCP-сервер](mcp.md) с токеном профиля «Админ» (до списка приложений на странице пользователя — начиная с профиля «Оператор»): агент планирует изменение, владелец читает план в **ИИ → Ждут тебя** и одобряет его (со своим повторным подтверждением), после чего применение выполняет одобренный план. Одобрение проверяется в базе при каждом вызове, а разрешение охватывает только процедуры, перечисленные в этом плане. План истекает через 10 минут после создания.

*Пределы*

## Ограничения

- **Запросов в минуту на токен**: сколько задано у токена (от 1 до 600, по умолчанию 120), подряд — до 30. Сверх лимита — 429 с `Retry-After`.
- **Изменений пользователей на токен**: за час, считая от первого такого изменения, токен может отнять доступ или переписать не больше 10 человек: отключить, сбросить трафик, отозвать или заблокировать устройство, изменить человека или выбрать ему ноды, перенести людей группы или изменить группу так, что меняется выдача её людям. Считается каждый человек в каждом вызове; вызов, который ничего не меняет, бесплатен, а создание, продление и включение людей не считаются. Вызов сверх лимита отклоняется целиком: 429 с кодом `token_user_change_limit` и полями `limit`, `used`, `asked` и `retry_after_seconds` (если один вызов просит больше всего лимита, оно равно 0, а в сообщении есть ещё `reason=over_hourly_limit`: разбейте вызов или обратитесь к владельцу). Владелец может снять лимит с одного токена в **ИИ → MCP и токены** (**Лимит** в строке токена или переключатель при создании); нужно свежее подтверждение входа. Через MCP план сверх лимита не отклоняется, а ждёт одобрения владельца. После обновления существующие токены ограничены.
- **На сеть клиента** на стороне админки: 30 запросов в секунду, подряд до 200 — одинаково для cookie и токенов.
- **Размер запроса**: от 64 КиБ до 1 МиБ в зависимости от сервиса.
- **Срок жизни**: каждый токен истекает (не позже чем через 365 дней).

*Следы*

## Аудит

Каждый вызов токеном пишет строку в журнал аудита: «вызвал(а) <процедура>», HTTP-статус, адрес клиента и автор «API-токен <имя>» (или «токен MCP <имя>» через MCP). Удачные чтения пишутся не чаще раза в минуту на процедуру; изменения и отказы — всегда. Строки самой процедуры (например, «создал(а) пользователя …») пишутся так же, как для админа.

*Секреты*

## Чего никогда нет в ответах

- `CreateUser`, вызванный токеном, возвращает пользователя без ссылки подписки и пароля страницы. `GetSubscriptionLink` для токенов закрыт. `UpdateUser` принимает `page_password_action` (`CHANGE`, `REMOVE` или `RESTORE`) для пароля страницы человека: новый пароль для той же ссылки, страница открывается по одной ссылке, пароль снова спрашивают, уже новый. Это одно изменение человека в часовом лимите токена, повтор, который ничего не меняет, бесплатен, а пароль не приходит ни в одном ответе (владелец читает его через `GetSubscriptionLink`). `User.page_open` говорит, что пароль убран.
- Секреты профилей приходят скрытыми (`••••`) для любого вызывающего.
- Адреса нод и отпечатки сертификатов (`Node.address`, IPv6-адреса ноды, `Inbound.cert_pin_sha256`, внешний адрес проверки и адреса в событиях, алертах и журнале аудита) приходят пустыми токену, которому владелец этого не разрешил; в ответе об этом говорит `address_hidden`. Владелец разрешает это для токена через `ApiTokenService.SetApiTokenNodeAddresses` (из своей сессии, со step-up). Это касается и SSH-адреса в `ListNodeServerAccess`, и адреса в A-записи `GetDnsTunnelRecords`; если адрес ноды — доменное имя, оно вырезается и из текстов ошибок и параметров. Последним шагом из каждой строки ответа такому токену (и из текста ошибки) вырезаются адреса нод: адреса нод и IPv6, SSH-адреса, имена, которыми серверы называют себя, отпечатки сертификатов. Имя режется там, где стоит отдельно или заканчивает более длинное имя хоста (`sub.example.com` уходит вместе с `example.com`, `example.community` остаётся). Однословные имена серверов (`ubuntu`, `node`) и ключи JSON не режутся. Токен без разрешения работает по Connect с JSON или proto; вызовы gRPC и gRPC-web получают 500, потому что их ответы не фильтруются.
- Ключи и конфигурации устройств (`DeviceService`) и аккаунты WARP для токенов закрыты.
- ID устройства (HWID) никогда не хранится и не возвращается: `Device.fingerprint` — первые шесть символов его хеша, чтобы отличить два одинаковых телефона.
- Секрет токена после создания не возвращается никогда, даже владельцу.
- В параметрах аудита нет секретов.

Что читать дальше:

- [MCP](mcp.md): Те же токены для ИИ-агентов.
- [Безопасность](../operations/security.md): Роли и журнал аудита.
- [CLI](cli.md): Команды панели.
