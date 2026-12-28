import { describe, expect, it } from "vitest";
import { fill } from "@/i18n";
import { en } from "@/i18n/en";
import { ru } from "@/i18n/ru";
import { actorLabel, describeAudit, resultText } from "./audit";

const tIn = (d: Record<string, string>) =>
  Object.assign((key: string, vars?: Record<string, string | number>) => fill(d[key]!, vars), { n: () => "" }) as never;
const tEn = tIn(en);
const tRu = tIn(ru);

// Every action string the panel writes (internal/panel/*: auth, access, dns, fleet, health, update, warp, subs, mcp, the
// command line) with the params and the result it writes, so the dictionary and the server stay in step.
const written: [string, Record<string, unknown>, string?][] = [
  ["setup", { method: "password" }],
  ["login", { method: "passkey" }],
  ["login", { method: "password" }],
  ["login", { method: "password", login: "admin" }, "fail"],
  ["login", { method: "password", login: "?" }, "fail"],
  ["login", {}, "fail"],
  ["login_password", {}, "locked"],
  ["logout", {}],
  ["lockout", { login: "x", until: 1 }, "locked"],
  ["lockout", { source: "203.0.113.0", until: 1 }, "locked"],
  ["stepup", { method: "totp" }],
  ["stepup", { reason: "wrong or used code" }, "fail"],
  ["captcha", { for: "login", reason: "bad" }, "fail"],
  ["turnstile_off", {}],
  ["security_update", { turnstile_enabled: true }],
  ["security_update", { turnstile_enabled: true, reason: "turnstile_secret_rejected" }, "rejected"],
  ["passkey_add", { passkey: "pk_1" }],
  ["passkey_remove", { passkey: "pk_1" }],
  ["password_change", { login: "admin", sessions_ended: 2 }],
  ["password_change", { reason: "wrong current password" }, "fail"],
  ["password_add", { login: "admin" }],
  ["totp_rebind", { login: "admin", sessions_ended: 1 }],
  ["reset_login", { admin: "adm_1", login: "admin", created: false }],
  ["reset_login", { admin: "adm_1", login: "owner", created: true }],
  ["session_end", {}],
  ["sessions_end_others", { count: 2 }],
  ["instance_update", {}],
  ["subscription_settings_update", {}],
  // the desktop client API (internal/panel/clientapi/service.go, internal/panel/access/client_api.go)
  ["client_api_update", { enabled: true }],
  // the owner's own rules of the node resolver (internal/panel/dns/rules.go)
  ["resolver_rules", { block_added: 1, block_removed: 0, allow_added: 2, allow_removed: 1 }],
  ["adblock_retry", {}],
  ["client_api_update", { enabled: false }],
  ["client_device_enrolled", { user: "usr_1", device: "dev_1" }],
  ["client_device_reenrolled", { user: "usr_1", device: "dev_1" }],
  ["client_device_left", { user: "usr_1", device: "dev_1" }],
  // logs for support (internal/panel/ops/client_debug.go, internal/panel/clientdebug/service.go)
  ["client_debug_requested", { user: "usr_1", device: "dev_1", id: "dbr_1", level: "debug", expires: "1763337600" }],
  ["client_debug_cancelled", { user: "usr_1", device: "dev_1", id: "dbr_1" }],
  ["client_debug_received", { user: "usr_1", device: "dev_1", id: "dbr_1", lines: "18" }],
  ["client_debug_received", { user: "usr_1", device: "dev_1", id: "dbr_1", lines: "18", unasked: "true" }],
  ["client_debug_declined", { user: "usr_1", device: "dev_1", id: "dbr_1" }],
  ["client_debug_read", { user: "usr_1", device: "dev_1", id: "dbr_1" }],
  ["client_debug_downloaded", { user: "usr_1", device: "dev_1", id: "dbr_1", records: "18" }],
  ["client_debug_deleted", { user: "usr_1", device: "dev_1", id: "dbr_1", state: "received", records: "18" }],
  ["page_unlock_lockout", { user: "usr_1", scope: "token" }, "locked"],
  ["node.create_enrollment", { node_id: "nod_1", name: "de1" }],
  ["node.update", { node_id: "nod_1" }],
  ["node.restart_inbounds", { node_id: "nod_1" }],
  ["node.retire", { node_id: "nod_1", name: "de1" }],
  ["panel.ssh_key_rotate_start", { old_fingerprint: "SHA256:a", fingerprint: "SHA256:b", nodes: "3" }],
  ["panel.ssh_key_rotate_retry", { old_fingerprint: "SHA256:a", fingerprint: "SHA256:b" }],
  ["panel.ssh_key_rotate_finish", { old_fingerprint: "SHA256:a", fingerprint: "SHA256:b", without_nodes: "nod_1" }],
  ["node.ssh_key_replace", { node_id: "nod_1", node: "de1", old_fingerprint: "SHA256:a", fingerprint: "SHA256:b" }],
  ["node.ssh_key_replace_failed", { node_id: "nod_1", node: "de1", old_fingerprint: "SHA256:a", fingerprint: "SHA256:b", code: "ssh_connection_timeout" }],
  ["node.awg_prepare", { node_id: "nod_1", node: "de1" }],
  ["node.bandwidth_measure", { node_id: "nod_1", node: "de1", down_mbps: "940", up_mbps: "870", server: "speed.cloudflare.com" }],
  ["node.bandwidth_auto", { down_mbps: "940", up_mbps: "870", server: "speed.cloudflare.com", auto: "1" }],
  ["user_create", { user: "usr_1", name: "Марина" }],
  ["user_update", { user: "usr_1", name: "Марина", fields: "quota" }],
  ["user_delete", { count: 1, names: "Марина" }],
  ["user_delete", { count: 3, names: "Марина, Олег, Лена" }],
  ["users_disable", { count: 1, names: "Марина" }],
  ["users_disable", { count: 2, names: "Марина, Олег" }],
  ["users_enable", { count: 1, names: "Марина" }],
  ["users_enable", { count: 2, names: "Марина, Олег" }],
  ["users_extend", { count: 1, names: "Марина", days: 30 }],
  ["users_extend", { count: 2, names: "Марина, Олег", days: 30 }],
  ["group_create", { group: "grp_1", name: "друзья" }],
  ["group_update", { group: "grp_1", name: "друзья" }],
  ["group_delete", { group: "grp_1", name: "друзья" }],
  ["profile_create", { profile: "prf_1", name: "hy2 · 443", protocol: "hysteria2" }],
  ["profile_update", { profile: "prf_1", name: "hy2 · 443", settings_changed: true, reissue: false }],
  ["profile_delete", { profile: "prf_1", name: "hy2 · 443", protocol: "hysteria2" }],
  ["inbound_add", { inbound: "inb_1", profile: "hy2 · 443", node: "de1", port: 443 }],
  ["inbound_update", { inbound: "inb_1", profile: "hy2 · 443", node: "de1", port: 8443, enabled: true }],
  ["inbound_update", { inbound: "inb_1", profile: "hy2 · 443", node: "de1", port: 443, enabled: false }],
  ["inbound_remove", { inbound: "inb_1", profile: "hy2 · 443", node: "de1" }],
  ["inbounds_remove", { profile: "hy2 · 443", count: 3, nodes: "de1, nl1, fi1" }],
  ["inbounds_remove", { profile: "hy2 · 443", count: 1, nodes: "de1" }],
  ["preset_create", { preset: "dns_1", name: "Дом" }],
  ["preset_update", { preset: "dns_1", name: "Дом" }],
  ["preset_delete", { preset: "dns_1", name: "Дом" }],
  ["preset_default", { preset: "dns_1", name: "Дом" }],
  ["preset_default", { preset: "", name: "" }],
  ["node_dns_options", { node: "nod_1", node_name: "de1", presets: 2, default: "dns_builtin_adblock" }],
  ["node_dns_options", { node: "nod_1", node_name: "de1", presets: 0, default: "" }],
  ["page_dns_choice", { user: "Марина", node: "de1", preset: "dns_builtin_family", preset_name: "AdGuard Family" }],
  ["page_dns_choice", { user: "Марина", node: "de1", preset: "" }],
  ["user_dns_choices_reset", { user: "usr_1", name: "Марина", removed: 2 }],
  ["device_create", { user: "usr_1", device: "dev_1", profile: "prf_1" }],
  ["device_configs", {}],
  ["device_rotate", {}],
  ["device_revoke", {}],
  ["router_command_sent", { device: "dev_1", id: "rcm_1", act: "subs.refresh" }],
  ["router_command_cancelled", { device: "dev_1", id: "rcm_1" }],
  ["router_gate_set", { node_id: "nod_1", domain: "r.example.com" }],
  ["router_gate_removed", {}],
  ["router_login_opened", { device: "dev_1", id: "rln_1" }],
  ["router_login_closed", { device: "dev_1", id: "rln_1" }],
  ["user_reset_traffic", { user: "usr_1", was_bytes: 5 }],
  ["health.mute_alert", { alert_id: "alr_1" }],
  ["health.dismiss_alert", { alert_id: "alr_1" }],
  ["health.reopen_alert", { alert_id: "alr_1" }],
  ["health.fix_plan", { node_id: "nod_1" }],
  ["health.apply_fix", { node_id: "nod_1" }],
  ["update_rollout_start", { rollout_id: "rol_1", version: "v1.2", nodes: "3", batch_size: "1" }],
  ["update_rollout_pause", {}],
  ["update_rollout_resume", {}],
  ["update_rollout_cancel", {}],
  ["update_rollback_node", { node_id: "nod_1", node: "de1" }],
  ["update_rescan", { status: "ok" }],
  ["os_rollout_start", { rollout_id: "osr_1", node_id: "nod_1", node: "de1", mode: "security", reboot: "if_required" }],
  ["os_rollout_start", { rollout_id: "osr_1", node_id: "nod_1", node: "de1", mode: "reboot_only", reboot: "always" }],
  ["os_rollout_cancel", { rollout_id: "osr_1" }],
  ["os_refresh", { nodes: "2" }],
  ["update_download_sources", { sources: "github" }],
  ["update_download_sources", { sources: "" }],
  ["warp_params", {}],
  ["warp_register", { node: "de1" }],
  ["warp_import", { node: "de1" }],
  ["warp_enable", { node_id: "nod_1" }],
  ["warp_disable", { node_id: "nod_1" }],
  ["warp_refresh", { node_id: "nod_1" }],
  ["warp_delete", { node: "de1" }],
  ["warp_reregister", { node: "de1" }],
  ["warp_license", { node: "de1" }],
  ["node.debug_capture", { node_id: "nod_1", node: "de1", capture_id: "req_1", level: "debug", sources: "xray", duration_s: "300" }],
  ["node.debug_capture_stop", { node_id: "nod_1", node: "de1", capture_id: "req_1" }],
  ["log_level_set", { from: "info", to: "debug", req: "abc12345" }],
  ["retention_set", { audit_days: "100", req: "abc12345" }],
  ["metrics_set", { state: "on", token_rotated: "true" }],
  ["warp_reach_settings", { customised: "true", domains: "example.com,example.org" }],
  ["export_data", { since: "2026-11-06T00:00:00Z", until: "2026-11-07T00:00:00Z", rows: "12" }],
  ["token_create", { token_id: "tok_1", name: "ci", profile: "operator", ttl_days: 30 }],
  ["token_revoke", { token_id: "tok_1" }],
  ["api_token_node_addresses", { id: "tok_1", name: "claude-ops", allow: true }],
  ["api_token_node_addresses", { id: "tok_1", name: "claude-ops", allow: false }],
  ["assistant_node_addresses", { allow: true }],
  ["assistant_node_addresses", { allow: false }],
  ["approval_approve", { plan_id: "pln_1", tool: "node_fix", token_id: "tok_1" }],
  ["approval_reject", { plan_id: "pln_1", tool: "node_fix", token_id: "tok_1" }],
  ["mcp_plan", { plan_id: "pln_1", tool: "user_enable", needs_approval: false }],
  ["mcp_apply", { plan_id: "pln_1", tool: "user_enable", result: "applied" }],
  ["mcp_apply", { plan_id: "pln_1", tool: "user_enable", result: "failed: x" }, "fail"],
  ["call", { procedure: "/mistgate.admin.v1.UserService/ListUsers", status: 200 }],
  // relays (internal/panel/access/relay_rpc.go, relay_check.go; fleet/admin_node.go on retire)
  ["relay.create", { relay: "rly_1", via: "msk1", exit: "de1", inbound: "inb_1", network: "tcp", port: 8443 }],
  ["relay.update", { relay: "rly_1", via: "msk1", exit: "de1", enabled: true }],
  ["relay.update", { relay: "rly_1", via: "msk1", exit: "de1", enabled: false }],
  ["relay.update", { relay: "rly_1", via: "msk1", exit: "de1", port: 9443 }],
  ["relay.update", { relay: "rly_1", via: "msk1", exit: "de1", enabled: false, reason: "check_failed", stage: "path", code: "timeout" }],
  ["mirror.set", { node_id: "nod_1", name: "m1.example.net" }],
  ["mirror.remove", { node_id: "nod_1", name: "m1.example.net" }],
  ["relay.delete", { relay: "rly_1", via: "msk1", exit: "de1", reason: "admin" }],
  ["relay.delete", { relay: "rly_1", via: "msk1", exit: "de1", reason: "node_retired" }],
  ["relay.delete", { relay: "rly_1", via: "msk1", exit: "de1", reason: "inbound_removed" }],
  ["relay.check", { relay: "rly_1", via: "msk1", exit: "de1", ok: true, verified: false, stage: "", leg: "ok", leg_code: "", path: "skipped", path_code: "off" }],
  ["relay.check", { relay: "rly_1", via: "msk1", exit: "de1", ok: true, verified: true, stage: "", leg: "ok", leg_code: "", path: "ok", path_code: "" }],
  ["relay.check", { relay: "rly_1", via: "msk1", exit: "de1", ok: false, verified: false, stage: "leg", leg: "fail", leg_code: "timeout", path: "skipped", path_code: "leg_failed" }],
];

const describe2 = (t: never, action: string, params: Record<string, unknown>, result = "ok") => describeAudit(t, { action, paramsJson: JSON.stringify(params), result });

describe("audit dictionary", () => {
  it("words every action the panel writes, in both languages, without a hole left by a missing param or an English result", () => {
    for (const [action, params, result] of written) {
      for (const [lang, t] of [["en", tEn], ["ru", tRu]] as const) {
        const s = describe2(t, action, params, result);
        expect(s, `${lang} ${action}`).not.toBe(action);
        expect(s, `${lang} ${action}`).not.toMatch(/[{}]|\(\s*\)|:\s*$|«»|“”|\s{2}/); // an empty {param} leaves "( )", empty quotes or a dangling colon
        if (lang === "ru") expect(s, `ru ${action} ${result ?? ""}`).not.toMatch(/\b(fail|locked|rejected|denied|limited|error)\b/);
      }
    }
  });
  it("tells a mirror that was turned on from one that got another name", () => {
    expect(describe2(tRu, "mirror.set", { name: "m1.example.net" })).toBe("включил(а) зеркало подписок m1.example.net");
    expect(describe2(tRu, "mirror.set", { name: "m2.example.net", was: "m1.example.net" })).toBe("сменил(а) имя зеркала подписок: было m1.example.net, стало m2.example.net");
    expect(describe2(tEn, "mirror.remove", { name: "m2.example.net" })).toBe("turned off the subscription mirror m2.example.net");
  });
  it("says whether a token or the assistant was given node addresses or had them taken away", () => {
    expect(describe2(tRu, "api_token_node_addresses", { id: "tok_1", name: "claude-ops", allow: false })).toBe("разрешение на адреса нод: выключено для токена «claude-ops»");
    expect(describe2(tRu, "api_token_node_addresses", { id: "tok_2", name: "inventory-sync", allow: true })).toBe("разрешение на адреса нод: включено для токена «inventory-sync»");
    expect(describe2(tEn, "api_token_node_addresses", { id: "tok_2", name: "inventory-sync", allow: true })).toBe("node address permission: on for the token “inventory-sync”");
    expect(describe2(tRu, "assistant_node_addresses", { allow: true })).toBe("разрешение на адреса нод: включено для ассистента");
    expect(describe2(tEn, "assistant_node_addresses", { allow: false })).toBe("node address permission: off for the assistant");
  });
  it("tells an OS update of a node from its reboot, and names the node", () => {
    expect(describe2(tEn, "os_rollout_start", { node: "de1", mode: "security", reboot: "never" })).toBe("started an OS update of de1");
    expect(describe2(tEn, "os_rollout_start", { node: "de1", mode: "reboot_only", reboot: "always" })).toBe("started a reboot of de1");
    expect(describe2(tRu, "os_rollout_start", { node: "de1", mode: "reboot_only", reboot: "always" })).toBe("запустил(а) перезагрузку de1");
    expect(describe2(tRu, "os_rollout_cancel", { rollout_id: "osr_1" })).toBe("закрыл(а) обновление ОС");
  });
  it("says GitHub was turned on or off as the fallback download of node updates", () => {
    expect(describe2(tRu, "update_download_sources", { sources: "github" })).toBe("включил(а) запасную загрузку обновлений нод с GitHub");
    expect(describe2(tRu, "update_download_sources", { sources: "" })).toBe("выключил(а) запасную загрузку обновлений нод с GitHub");
    expect(describe2(tEn, "update_download_sources", { sources: "" })).toBe("turned off the GitHub fallback for node update downloads");
  });
  it("tells a sign-in by its method and a failed one by what was tried, never as a passkey sign-in", () => {
    expect(describe2(tRu, "login", { method: "passkey" })).toBe("вошёл(а) по passkey");
    expect(describe2(tRu, "login", { method: "password" })).toBe("вошёл(а) по паролю");
    expect(describe2(tRu, "login", { method: "password", login: "admin" }, "fail")).toBe("неудачная попытка входа (пароль, логин «admin»)");
    expect(describe2(tRu, "login", { method: "password", login: "?" }, "fail")).toBe("неудачная попытка входа (пароль, такого логина нет)");
    expect(describe2(tRu, "login", {}, "fail")).toBe("неудачная попытка входа по passkey");
    expect(describe2(tRu, "lockout", { login: "admin", until: 1 }, "locked")).toBe("вход под логином «admin» заблокирован на 15 мин после неудачных попыток");
    expect(describe2(tRu, "lockout", { source: "203.0.113.0", until: 1 }, "locked")).toBe("вход с этого адреса заблокирован на 15 мин после неудачных попыток");
    expect(describe2(tRu, "page_unlock_lockout", { user: "usr_1" }, "locked")).toBe("страница подписки заблокирована после неверных паролей");
    expect(describe2(tRu, "node.awg_prepare", { node: "de1" })).toBe("запустил(а) сборку модуля AmneziaWG на de1");
    expect(describe2(tRu, "stepup", { method: "totp" })).toBe("повторно подтвердил(а) вход");
  });
  it("names the people and the things a change touched", () => {
    expect(describe2(tRu, "user_delete", { count: 1, names: "Марина" })).toBe("удалил(а) пользователя Марина");
    expect(describe2(tRu, "users_disable", { count: 2, names: "Марина, Олег" })).toBe("отключил(а) пользователей (2): Марина, Олег");
    expect(describe2(tRu, "inbound_add", { profile: "hy2 · 443", node: "de1", port: 443 })).toBe("поставил(а) профиль hy2 · 443 на ноду de1, порт 443");
    expect(describe2(tRu, "inbound_update", { profile: "hy2", node: "de1", port: 443, enabled: false })).toBe("выключил(а) профиль hy2 на ноде de1");
    expect(describe2(tRu, "preset_default", { preset: "", name: "" })).toBe("вернул(а) встроенный основной DNS-пресет");
    expect(describe2(tRu, "page_dns_choice", { user: "Марина", node: "de1", preset: "dns_builtin_family", preset_name: "AdGuard Family" })).toBe("Марина выбрал(а) DNS AdGuard Family для сервера de1");
    expect(describe2(tEn, "page_dns_choice", { user: "Marina", node: "de1", preset: "" })).toBe("Marina went back to the default DNS for the server de1");
    expect(describe2(tEn, "node_dns_options", { node_name: "de1", presets: 0 })).toBe("stopped offering a choice of DNS on the node de1");
    expect(describe2(tEn, "reset_login", { login: "owner", created: true })).toBe("gave an admin the password login “owner” on the panel server");
  });
  it("tells a relay switched on, off, moved, switched off by its own check, removed by hand or with its node, and how a check went", () => {
    const r = { relay: "rly_1", via: "msk1", exit: "de1" };
    expect(describe2(tRu, "relay.create", { ...r, port: 8443 })).toBe("добавил(а) ретрансляцию msk1 → de1 на порту 8443");
    expect(describe2(tRu, "relay.update", { ...r, enabled: true })).toBe("включил(а) ретрансляцию msk1 → de1");
    expect(describe2(tRu, "relay.update", { ...r, enabled: false })).toBe("выключил(а) ретрансляцию msk1 → de1");
    expect(describe2(tRu, "relay.update", { ...r, enabled: false, reason: "check_failed" })).toBe("ретрансляция msk1 → de1 выключилась: проверка не прошла");
    expect(describe2(tEn, "relay.update", { ...r, port: 9443 })).toBe("moved the relay msk1 → de1 to port 9443");
    expect(describe2(tRu, "relay.delete", { ...r, reason: "admin" })).toBe("удалил(а) ретрансляцию msk1 → de1");
    expect(describe2(tRu, "relay.delete", { ...r, reason: "node_retired" })).toBe("ретрансляция msk1 → de1 удалена вместе с сервером или нодой");
    expect(describe2(tEn, "relay.check", { ...r, ok: true, verified: true })).toBe("checked the relay msk1 → de1: it works");
    expect(describe2(tEn, "relay.check", { ...r, ok: true, verified: false })).toBe("checked the relay msk1 → de1");
    expect(describe2(tRu, "relay.check", { ...r, ok: false, verified: false })).toBe("проверил(а) ретрансляцию msk1 → de1: проверка не прошла");
  });
  it("tells the client API switched on or off, and a device of the Mistgate app coming, getting a new key and leaving", () => {
    expect(describe2(tEn, "client_api_update", { enabled: true })).toBe("turned the client API on: the Mistgate app can connect to the panel directly");
    expect(describe2(tRu, "client_api_update", { enabled: false })).toBe("выключил(а) API клиента: новые устройства через приложение Mistgate подключаться не смогут");
    expect(describe2(tRu, "client_api_update", {})).toBe("изменил(а) настройку API клиента");
    expect(describe2(tRu, "client_device_enrolled", { user: "usr_1", device: "dev_1" })).toBe("подключил(а) устройство через приложение Mistgate");
    expect(describe2(tEn, "client_device_reenrolled", { user: "usr_1", device: "dev_1" })).toBe("got a new key for a device in the Mistgate app");
    expect(describe2(tEn, "client_device_left", { user: "usr_1", device: "dev_1" })).toBe("removed a device through the Mistgate app");
  });
  it("tells the logs for support opened, downloaded and deleted", () => {
    const p = { user: "usr_1", device: "dev_1", id: "dbr_1" };
    expect(describe2(tEn, "client_debug_read", p)).toBe("opened the logs from a device");
    expect(describe2(tRu, "client_debug_read", p)).toBe("открыл(а) журналы с устройства");
    expect(describe2(tEn, "client_debug_downloaded", { ...p, records: "18" })).toBe("downloaded the logs from a device");
    expect(describe2(tRu, "client_debug_downloaded", { ...p, records: "18" })).toBe("скачал(а) журналы с устройства");
    expect(describe2(tRu, "client_debug_deleted", { ...p, state: "received", records: "18" })).toBe("удалил(а) журналы с устройства");
  });
  it("tells the logs for support asked for, withdrawn, sent and refused", () => {
    const p = { user: "usr_1", device: "dev_1", id: "dbr_1" };
    expect(describe2(tEn, "client_debug_requested", { ...p, level: "debug", expires: "1763337600" })).toBe("asked for the logs of a device");
    expect(describe2(tRu, "client_debug_cancelled", p)).toBe("отозвал(а) запрос журналов устройства");
    expect(describe2(tEn, "client_debug_received", { ...p, lines: "18" })).toBe("sent logs from the Mistgate app");
    expect(describe2(tRu, "client_debug_received", { ...p, unasked: "true" })).toBe("отправил(а) журналы из приложения Mistgate");
    expect(describe2(tRu, "client_debug_declined", p)).toBe("отказался(-лась) отправлять журналы из приложения Mistgate");
  });
  it("says what failed in the UI language, after the sentence, when the sentence itself does not", () => {
    expect(describe2(tRu, "mcp_apply", { tool: "user_enable" }, "fail")).toBe("выполнил(а) запланированное изменение: Включить пользователей — не удалось");
    expect(describe2(tRu, "security_update", { turnstile_enabled: true }, "rejected")).toBe("не включил(а) проверку Cloudflare: ключи не прошли проверку");
    expect(describe2(tRu, "brand_new", {}, "denied")).toBe("brand_new — отказано");
    expect(resultText(tRu, "locked")).toBe("заблокировано");
    expect(resultText(tRu, "weird")).toBe("weird");
  });
  it("puts the params and the tool's own title into the sentence", () => {
    expect(describeAudit(tEn, { action: "token_create", paramsJson: JSON.stringify({ name: "ci", profile: "operator" }) })).toBe("made the API token ci (operator)");
    expect(describeAudit(tEn, { action: "approval_approve", paramsJson: JSON.stringify({ tool: "user_disable" }) })).toBe("approved the change: Disable users");
    expect(describeAudit(tRu, { action: "mcp_apply", paramsJson: JSON.stringify({ tool: "user_enable" }) })).toBe("выполнил(а) запланированное изменение: Включить пользователей");
    expect(describeAudit(tEn, { action: "call", paramsJson: JSON.stringify({ procedure: "/mistgate.admin.v1.UserService/ListUsers" }) })).toBe("called UserService/ListUsers");
  });
  it("says when a plan waits for the owner, and shows an unknown tool or action as it came", () => {
    const plan = (needs: boolean, tool = "node_fix") => describeAudit(tEn, { action: "mcp_plan", paramsJson: JSON.stringify({ tool, needs_approval: needs }) });
    expect(plan(true)).toBe("planned a change that needs the owner: Fix a node");
    expect(plan(false)).toBe("planned a change: Fix a node");
    expect(plan(false, "brand_new_tool")).toBe("planned a change: brand_new_tool");
    expect(describeAudit(tEn, { action: "brand_new", paramsJson: "{}" })).toBe("brand_new");
  });
});

describe("audit actors", () => {
  const who = (t: never, actorId: string, actorName = "", action = "x", result = "ok") => actorLabel(t, { actorId, actorName, action, result });
  it("shows the token's name when the server gives it, the id when it does not", () => {
    expect(who(tEn, "token:tok_ab", "CI script")).toBe("API token CI script");
    expect(who(tEn, "mcp:tok_ab", "claude")).toBe("MCP token claude");
    expect(who(tEn, "mcp:tok_ab")).toBe("MCP token tok_ab");
    expect(who(tRu, "token:tok_ab", "CI")).toBe("API-токен CI");
  });
  it("keeps admins, anonymous, the command line and the panel itself readable", () => {
    expect(who(tEn, "adm_1", "Alice")).toBe("Alice");
    expect(who(tEn, "adm_1")).toBe("adm_1");
    expect(who(tEn, "anonymous")).toBe("anonymous");
    expect(who(tRu, "cli")).toBe("командная строка");
    expect(who(tEn, "system")).toBe("the panel itself");
    expect(who(tRu, "user:usr_1")).toBe("пользователь на своей странице");
  });
  it("does not pass a failed sign-in against an admin's login off as that admin, and a lockout is the panel's", () => {
    expect(who(tRu, "adm_1", "Эннан", "login", "fail")).toBe("аноним");
    expect(who(tRu, "adm_1", "Эннан", "login", "ok")).toBe("Эннан");
    expect(who(tRu, "adm_1", "Эннан", "lockout", "locked")).toBe("сама панель");
  });
});
