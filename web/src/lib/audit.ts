import type { AuditEntry } from "@/gen/mistgate/admin/v1/auth_pb";
import type { T } from "@/i18n";
import { en, type MessageKey } from "@/i18n/en";
import { reveal } from "./private";

// Audit actions are open-ended strings written by the panel ("login", "node.retire", ...). Known ones get a
// sentence in the UI language; an unknown one is shown as it is, so a new module never leaves a blank row.
const keys: Record<string, MessageKey> = {
  setup: "audit.setup",
  login: "audit.login",
  login_password: "audit.login_password",
  logout: "audit.logout",
  lockout: "audit.lockout",
  passkey_add: "audit.passkey_add",
  passkey_remove: "audit.passkey_remove",
  password_change: "audit.password_change",
  password_add: "audit.password_add",
  totp_rebind: "audit.totp_rebind",
  reset_login: "audit.reset_login",
  session_end: "audit.session_end",
  sessions_end_others: "audit.sessions_end_others",
  instance_update: "audit.instance_update",
  "node.create_enrollment": "audit.node.create_enrollment",
  "node.update": "audit.node.update",
  "node.restart_inbounds": "audit.node.restart_inbounds",
  "node.retire": "audit.node.retire",
  "node.awg_prepare": "audit.node.awg_prepare",
  "panel.ssh_key_rotate_start": "audit.panel.ssh_key_rotate_start",
  "panel.ssh_key_rotate_retry": "audit.panel.ssh_key_rotate_retry",
  "panel.ssh_key_rotate_finish": "audit.panel.ssh_key_rotate_finish",
  "node.ssh_key_replace": "audit.node.ssh_key_replace",
  "node.ssh_key_replace_failed": "audit.node.ssh_key_replace_failed",
  "node.bandwidth_measure": "audit.node.bandwidth_measure",
  "node.bandwidth_auto": "audit.node.bandwidth_auto",
  "node.debug_capture": "audit.node.debug_capture",
  "node.debug_capture_stop": "audit.node.debug_capture_stop",
  "node.ports_check": "audit.node.ports_check",
  "node.ipv6_check": "audit.node.ipv6_check",
  "node.ipv6_entry": "audit.node.ipv6_entry",
  port_lossy_override: "audit.port_lossy_override",
  stepup: "audit.stepup",
  captcha: "audit.captcha",
  turnstile_off: "audit.turnstile_off",
  security_update: "audit.security_update",
  page_unlock_lockout: "audit.page_unlock_lockout",
  subscription_settings_update: "audit.subscription_settings_update",
  client_api_update: "audit.client_api_update",
  client_device_enrolled: "audit.client_device_enrolled",
  client_device_reenrolled: "audit.client_device_reenrolled",
  client_device_left: "audit.client_device_left",
  client_debug_requested: "audit.client_debug_requested",
  client_debug_cancelled: "audit.client_debug_cancelled",
  client_debug_received: "audit.client_debug_received",
  client_debug_declined: "audit.client_debug_declined",
  client_debug_read: "audit.client_debug_read",
  client_debug_downloaded: "audit.client_debug_downloaded",
  client_debug_deleted: "audit.client_debug_deleted",
  user_create: "audit.user_create",
  user_update: "audit.user_update",
  user_delete: "audit.user_delete",
  user_link_rotate: "audit.user_link_rotate",
  users_disable: "audit.users_disable",
  users_enable: "audit.users_enable",
  users_extend: "audit.users_extend",
  group_create: "audit.group_create",
  group_update: "audit.group_update",
  group_delete: "audit.group_delete",
  profile_create: "audit.profile_create",
  profile_update: "audit.profile_update",
  profile_delete: "audit.profile_delete",
  inbound_add: "audit.inbound_add",
  inbound_update: "audit.inbound_update",
  inbound_remove: "audit.inbound_remove",
  inbounds_remove: "audit.inbounds_remove",
  "mirror.set": "audit.mirror.set",
  "mirror.remove": "audit.mirror.remove",
  "relay.create": "audit.relay.create",
  "relay.update": "audit.relay.update",
  "relay.delete": "audit.relay.delete",
  "relay.check": "audit.relay.check",
  preset_create: "audit.preset_create",
  preset_update: "audit.preset_update",
  preset_delete: "audit.preset_delete",
  preset_default: "audit.preset_default",
  node_dns_options: "audit.node_dns_options",
  page_dns_choice: "audit.page_dns_choice",
  user_dns_choices_reset: "audit.user_dns_choices_reset",
  resolver_rules: "audit.resolver_rules",
  adblock_retry: "audit.adblock_retry",
  device_create: "audit.device_create",
  device_configs: "audit.device_configs",
  device_rotate: "audit.device_rotate",
  device_revoke: "audit.device_revoke",
  router_command_sent: "audit.router_command_sent",
  router_command_cancelled: "audit.router_command_cancelled",
  router_gate_set: "audit.router_gate_set",
  router_gate_removed: "audit.router_gate_removed",
  router_login_opened: "audit.router_login_opened",
  router_login_closed: "audit.router_login_closed",
  user_reset_traffic: "audit.user_reset_traffic",
  "health.mute_alert": "audit.health.mute_alert",
  "health.dismiss_alert": "audit.health.dismiss_alert",
  "health.reopen_alert": "audit.health.reopen_alert",
  "health.fix_plan": "audit.health.fix_plan",
  "health.apply_fix": "audit.health.apply_fix",
  update_rollout_start: "audit.update_rollout_start",
  update_rollout_pause: "audit.update_rollout_pause",
  update_rollout_resume: "audit.update_rollout_resume",
  update_rollout_cancel: "audit.update_rollout_cancel",
  update_rollback_node: "audit.update_rollback_node",
  update_rescan: "audit.update_rescan",
  os_rollout_start: "audit.os_rollout_start",
  os_rollout_cancel: "audit.os_rollout_cancel",
  os_refresh: "audit.os_refresh",
  update_download_sources: "audit.update_download_sources",
  warp_params: "audit.warp_params",
  warp_register: "audit.warp_register",
  warp_import: "audit.warp_import",
  warp_enable: "audit.warp_enable",
  warp_disable: "audit.warp_disable",
  warp_refresh: "audit.warp_refresh",
  warp_delete: "audit.warp_delete",
  warp_reregister: "audit.warp_reregister",
  warp_license: "audit.warp_license",
  warp_reach_settings: "audit.warp_reach_settings",
  log_level_set: "audit.log_level_set",
  retention_set: "audit.retention_set",
  metrics_set: "audit.metrics_set",
  export_data: "audit.export_data",
  token_create: "audit.token_create",
  token_revoke: "audit.token_revoke",
  api_token_bulk: "audit.api_token_bulk",
  api_token_node_addresses: "audit.api_token_node_addresses",
  assistant_node_addresses: "audit.assistant_node_addresses",
  user_change_limit: "audit.user_change_limit",
  approval_approve: "audit.approval_approve",
  approval_reject: "audit.approval_reject",
  mcp_plan: "audit.mcp_plan",
  mcp_apply: "audit.mcp_apply",
  call: "audit.call",
};

const hasKey = (k: string): k is MessageKey => Object.hasOwn(en, k);

/** An MCP tool code ("user_enable") as the Integrations page names it; unknown codes stay as they are. */
function toolTitle(t: T, tool = ""): string {
  const key = `approval.tool.${tool}`;
  return hasKey(key) ? t(key) : tool;
}

function parseParams(json: string): Record<string, string> {
  try {
    const v: unknown = JSON.parse(json);
    if (!v || typeof v !== "object") return {};
    return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, typeof x === "string" ? x : JSON.stringify(x)]));
  } catch {
    return {};
  }
}

/** Results other than "ok" are worth a second look in the list. */
export const isFailure = (result: string) => result !== "" && result !== "ok";

/** A result word in the UI language ("не удалось", "заблокировано"); an unknown one stays as it came. */
export function resultText(t: T, result: string): string {
  const key = `audit.result.${result}`;
  return hasKey(key) ? t(key) : result;
}

/**
 * The key of the sentence for a row, which may depend on its params and result: a sign-in names how it went and whether
 * it failed, a bulk change of one person reads in the singular, a variant of an action has a key of its own
 * ("<key>.<variant>"). `worded` says the sentence already tells that the action failed (no result word needed).
 */
function sentenceKey(e: Pick<AuditEntry, "action" | "result">, p: Record<string, string>): { key: MessageKey; worded: boolean } | null {
  const base = keys[e.action];
  if (!base) return null;
  const variant = (v: string, worded = false) => (hasKey(`${base}.${v}`) ? { key: `${base}.${v}` as MessageKey, worded } : { key: base, worded: false });
  const failed = isFailure(e.result);
  switch (e.action) {
    case "login":
      if (!failed) return variant(reveal(p.method ?? "") === "password" ? "password" : "passkey");
      if (reveal(p.method ?? "") !== "password") return variant("failPasskey", true);
      return variant(p.login && reveal(p.login) !== "?" ? "failPassword" : "failPasswordUnknown", true);
    case "lockout":
      return variant(p.login && reveal(p.login) !== "?" ? "login" : "source", true);
    case "login_password":
    case "captcha":
    case "page_unlock_lockout":
      return { key: base, worded: true };
    case "stepup":
    case "password_change":
      return failed ? variant("fail", true) : { key: base, worded: false };
    case "security_update":
      return e.result === "rejected" ? variant("rejected", true) : { key: base, worded: false };
    case "user_delete":
    case "users_disable":
    case "users_enable":
    case "users_extend":
    case "inbounds_remove":
      return p.count === "1" ? variant("one") : { key: base, worded: false };
    case "inbound_update":
      return p.enabled === "false" ? variant("off") : { key: base, worded: false };
    case "mirror.set":
      return p.was ? variant("renamed") : { key: base, worded: false };
    case "relay.update":
      // switched off by its own failed check (relay_check.go relaySettle), by the owner, switched on, or moved
      if (p.reason === "check_failed") return variant("auto");
      if (p.enabled !== undefined) return variant(p.enabled === "true" ? "on" : "off");
      return p.port ? variant("port") : { key: base, worded: false };
    case "relay.delete":
      return p.reason && p.reason !== "admin" ? variant("gone") : { key: base, worded: false };
    case "relay.check":
      return p.ok === "false" ? variant("fail") : p.verified === "true" ? variant("verified") : { key: base, worded: false };
    case "node.ipv6_check":
      return p.pass === "false" ? variant("fail") : { key: base, worded: false };
    case "node.ipv6_entry":
      return p.action === "off" ? variant("off") : { key: base, worded: false };
    case "preset_default":
      return p.name ? { key: base, worded: false } : variant("builtin");
    case "node_dns_options":
      return p.presets === "0" ? variant("off") : { key: base, worded: false };
    case "page_dns_choice":
      return p.preset ? { key: base, worded: false } : variant("default");
    case "reset_login":
      return p.created === "true" ? variant("added") : { key: base, worded: false };
    case "os_rollout_start":
      return p.mode === "reboot_only" ? variant("reboot") : { key: base, worded: false };
    case "update_download_sources":
      return p.sources ? { key: base, worded: false } : variant("off");
    case "client_api_update":
      return p.enabled === "true" || p.enabled === "false" ? variant(p.enabled === "true" ? "on" : "off") : { key: base, worded: false };
    case "api_token_bulk":
    case "api_token_node_addresses":
    case "assistant_node_addresses":
      return variant(p.allow === "true" ? "on" : "off");
    case "user_change_limit":
      // the limiter itself failed: there is no count to show
      return p.reason === "limiter_unavailable" ? variant("unavailable", true) : { key: base, worded: true };
    case "mcp_plan":
      return p.needs_approval === "true" ? { key: "audit.mcp_plan_owner", worded: false } : { key: base, worded: false };
  }
  return { key: base, worded: false };
}

/**
 * The sentence for an audit row, without who did it. A failed row says so in its own words, or ends with the result in
 * the UI language ("— отклонено"); the server's English never shows.
 */
export function describeAudit(t: T, e: Pick<AuditEntry, "action" | "paramsJson"> & Partial<Pick<AuditEntry, "result">>): string {
  const result = e.result ?? "";
  const p = parseParams(e.paramsJson);
  const k = sentenceKey({ action: e.action, result }, p);
  if (!k) return isFailure(result) ? `${e.action} — ${resultText(t, result)}` : e.action;
  if (p.tool !== undefined) p.tool = toolTitle(t, p.tool);
  if (p.procedure !== undefined) p.procedure = reveal(p.procedure).replace(/^\/mistgate\.admin\.v1\./, "");
  const text = t(k.key, p).replace(/\s+/g, " ").trim();
  return isFailure(result) && !k.worded ? `${text} — ${resultText(t, result)}` : text;
}

/**
 * Who did it. Tokens write as "token:<id>" (API) or "mcp:<id>" (agent); the server joins the token's name into
 * actorName, which is shown when it is there and the bare id when it is not (a deleted token). A failed sign-in names
 * the admin whose login was tried, but nobody knows who tried it, and a lockout is the panel's own doing: those rows
 * name no admin.
 */
export function actorLabel(t: T, e: Pick<AuditEntry, "actorId" | "actorName"> & Partial<Pick<AuditEntry, "action" | "result">>): string {
  if (e.actorId === "anonymous") return t("audit.anonymous");
  if ((e.action === "login" || e.action === "login_password") && isFailure(e.result ?? "")) return t("audit.anonymous");
  if (e.action === "lockout") return t("audit.actor.system");
  const [kind, ...rest] = e.actorId.split(":");
  if (kind === "token" || kind === "mcp") return t(`audit.actor.${kind}`, { name: e.actorName || rest.join(":") });
  if (kind === "user") return t("audit.actor.user");
  if (e.actorId === "cli" || e.actorId === "system") return t(`audit.actor.${e.actorId}`);
  return e.actorName || e.actorId;
}
