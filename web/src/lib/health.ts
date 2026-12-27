import { queryOptions, useQuery } from "@tanstack/react-query";
import type { StatusKind } from "@/components/ui/status";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import {
  AlertKind,
  AlertSeverity,
  CheckStatus,
  CountryVerdict,
  DoctorStatus,
  type Alert as AlertMsg,
  type CheckBucket as BucketMsg,
  type CheckCell as CellMsg,
  type CountryCheck as CountryCheckMsg,
  type DoctorItem as DoctorItemMsg,
  type NodeDoctor as NodeDoctorMsg,
} from "@/gen/mistgate/admin/v1/health_pb";
import { dirOf, type T } from "@/i18n";
import { en, type MessageKey } from "@/i18n/en";
import { health } from "./api";
import { itemParams } from "./doctor-detail";
import type { Fmt } from "./format";
import { plain, type Plain } from "./plain";
import { pollMs } from "./queries";
import { protocolName } from "./series";
import { osAlertReason, osAlertWhyKey } from "./os-run";
import { meQuery } from "./session";
import { lossPct, regionWord, senderLabel } from "./port-check";
import { torrentEvidenceText } from "./torrent";
import { pauseReasonText } from "./updates";
import { reveal } from "./private";

// Everything the Health screens read and the small pure helpers they share (alert wording, matrix cells, bars,
// doctor grouping). The server sends keys and params, never prose (health.proto); the wording is in i18n/health.ts.

export type Alert = Plain<AlertMsg>;
export type CheckCell = Plain<CellMsg>;
export type CheckBucket = Plain<BucketMsg>;
export type DoctorItem = Plain<DoctorItemMsg>;
export type NodeDoctor = Plain<NodeDoctorMsg>;
type Params = Record<string, string | number>;

// ---------------------------------------------------------------------------------------------------
// Queries. Alerts, checks and the doctor poll like the rest of the admin (10 s); the server does the heavy work.

export const alertsQuery = queryOptions({
  queryKey: ["health", "alerts"],
  queryFn: async ({ signal }) => plain(await health.listAlerts({}, { signal })),
  refetchInterval: pollMs,
});

/** How often the checks are read while a country round asked by hand runs (a round takes up to a few minutes). */
const runningPollMs = 3_000;

/** Empty nodeId = every node (the Checks tab); a node id = only that node (the pills of its Overview). */
export const checksQuery = (nodeId = "") =>
  queryOptions({
    queryKey: ["health", "checks", nodeId],
    queryFn: async ({ signal }) => plain(await health.getChecks({ nodeId }, { signal })),
    // a country round asked by hand is running: its result is picked up as soon as it is there
    refetchInterval: (q) => (q.state.data?.countryNow?.some((c) => c.running) ? runningPollMs : pollMs),
  });

/** The stored doctor reports, never a call to a node. Empty nodeId = the whole fleet. */
export const doctorQuery = (nodeId = "") =>
  queryOptions({
    queryKey: ["health", "doctor", nodeId],
    queryFn: async ({ signal }) => plain(await health.getDoctor({ nodeId }, { signal })),
    refetchInterval: pollMs,
  });

/** What the signed-in role may do here (policy.go: mute, check now and run doctor need owner or helper; a fix needs the owner). */
export function useCan() {
  const role = useQuery(meQuery).data?.admin?.role;
  return { run: role === Role.OWNER || role === Role.HELPER, fix: role === Role.OWNER };
}

// ---------------------------------------------------------------------------------------------------
// Keys from the server

export const hasKey = (k: string): k is MessageKey => Object.hasOwn(en, k);

/**
 * Wording for a server key. A key with a variant the SPA does not know ("...why.some_new_code") falls back to
 * "...why.unknown", then to the key without the variant; null when nothing fits, so the caller decides what to show.
 */
export function lookup(t: T, key: string, params: Params = {}): string | null {
  if (!key) return null;
  const i = key.lastIndexOf(".");
  const tries = i > 0 ? [key, `${key.slice(0, i)}.unknown`, key.slice(0, i)] : [key];
  for (const k of tries) if (hasKey(k)) return t(k, params);
  return null;
}

// ---------------------------------------------------------------------------------------------------
// Alerts

export const severityWord = (s: AlertSeverity): MessageKey =>
  s === AlertSeverity.CRITICAL ? "hl.sev.critical" : s === AlertSeverity.WARNING ? "hl.sev.warning" : "hl.sev.info";

export function checkTitle(t: T, id: string): string {
  return lookup(t, `doctor.${id}.title`) ?? id;
}

export function alertTitle(t: T, a: Alert): string {
  const params: Record<string, string> = { ...a.params };
  let key = a.titleKey;
  const subject = reveal(a.subject);
  // the blind-panel alerts are fleet-wide and have no profile to name
  if (a.kind === AlertKind.CHECK_FAILED && (subject === "panel_egress" || subject === "probe_path")) key += "." + subject;
  if (a.kind === AlertKind.NODE_DOWN && subject === "panel_link") key += ".panel_link"; // fleet-wide, no node to name
  if (a.kind === AlertKind.HOST_BLIP && subject === "flapping") key += ".flapping"; // the quiet blip records keep "Host blip"
  if (a.kind === AlertKind.SILENT_PORT && subject === "address") key += ".address"; // the node's whole address, not one port
  if (a.kind === AlertKind.PATH_LOSSY && params.open) key += ".filtered"; // a filter on the way, not a lossy line (its why is .filtered too)
  if ((a.kind === AlertKind.DOCTOR_WARN || a.kind === AlertKind.DOCTOR_FAIL) && params.check) params.check_title = checkTitle(t, params.check);
  if (a.kind === AlertKind.COUNTRY_BLOCKED) {
    params.country = countryIn(t, params.country ?? "");
    // some networks only: its own key next to the full block's (subject ""). The IPv6 alert's subjects are "ipv6" and "ipv6/partial".
    if (subject === "partial" || subject.endsWith("/partial")) key += ".partial";
  }
  return lookup(t, key, params) ?? a.titleKey;
}

/**
 * The plain-language reason; empty when the SPA has no wording for it. A doctor or certificate alert carries the doctor
 * row's params, worded like the row itself (doctor-detail.ts: "down" as "not working", profiles by name); node_down
 * says how long in the coarsest unit.
 */
export function alertWhy(t: T, fmt: Fmt, a: Alert): string {
  const doctor = a.kind === AlertKind.DOCTOR_WARN || a.kind === AlertKind.DOCTOR_FAIL || a.kind === AlertKind.CERT_EXPIRY;
  const params: Params = doctor ? itemParams(t, fmt, a) : { ...a.params };
  // a paused rollout names the step error code of its node: say it in words, the short form of the pause
  if (a.kind === AlertKind.UPDATE_FAILED && a.params.reason) params.reason = pauseReasonText(t, a.params.reason);
  // a stopped OS update names the step's error key (and the node's job code): say it in words
  if (a.kind === AlertKind.OS_UPDATE_FAILED) params.reason = osAlertReason(t, a.params);
  // a run whose trace failed has no colo ("exit ."): say so in a word
  if (a.kind === AlertKind.WARP_REACH && !params.colo) params.colo = t("warp.reach.coloNone");
  Object.assign(params, nodeCheckAlertParams(t, fmt.locale, a));
  if (a.kind === AlertKind.NODE_DOWN && a.params.minutes) params.duration = fmt.duration(Number(a.params.minutes) * 60);
  if (a.kind === AlertKind.ACCESS_ENDED && Number(a.params.since) > 0) params.date = fmt.stamp(Number(a.params.since));
  if (a.kind === AlertKind.USERS_IMPACTED) params.protocol = protocolName(reveal(a.subject));
  // a scheduled task that keeps failing names its last reason as a code (tasks.proto RUN REASONS)
  if (a.kind === AlertKind.SCHEDULED_TASK_FAILING && a.params.reason) params.reason = lookup(t, `task.reason.${a.params.reason}`) ?? a.params.reason;
  if (a.kind === AlertKind.TORRENT) return lookup(t, a.whyKey, torrentParams(t, params)) ?? "";
  if (a.kind === AlertKind.COUNTRY_BLOCKED) {
    // "RU" and "443, 8443" as the sentence needs them: "from Russia", "ports 443 and 8443"
    params.country = countryIn(t, a.params.country ?? "");
    params.networks = networksShort(t, a.params.networks ?? "");
    const ports = (a.params.ports ?? "").split(",").map((p) => p.trim()).filter(Boolean);
    params.ports = ports.length ? t.n("cr.alert.ports", ports.length, { ports: listOf(fmt.locale, ports) }) : "";
    // the TSPU probe alone, and sources that disagree, have their own keys
    const sources = (a.params.sources ?? "").split(",");
    // whose probes got nothing, "cheburcheck, Globalping and bsbord": the sources of the networks, else the alert's live ones
    const dark = networkSources(alertNetworks(a.params.networks ?? "")).map((s) => s.value);
    // in Persian each name is an isolate of its own, so the list keeps the right-to-left order of the sentence around it
    const isolate = (s: string) => (dirOf(fmt.lang) === "rtl" ? `⁨${s}⁩` : s);
    params.probes = listOf(fmt.locale, (dark.length ? dark : sources.filter((s) => s && s !== "tspu")).map((s) => isolate(sourceName(t, s))));
    // people reach the node through relays (info): that sentence is the alert's own, whoever saw the block
    // own probes alone: one narrow point, so only "some networks", worded as a hint
    const probesAlone = sources.length > 0 && sources.every((s) => s === "probes");
    const own =
      a.params.why === "reached_through_relays"
        ? ""
        : probesAlone && /(^|\/)partial$/.test(reveal(a.subject))
          ? "health.alert.country_blocked.why.partial.probes"
          : sources.includes("tspu") && !sources.includes("globalping")
            ? "health.alert.country_blocked.why.tspu"
            : reveal(a.params.confidence ?? "") === "conflict"
              ? `health.alert.country_blocked.why.conflict.${a.params.verdict ?? ""}`
              : "";
    if (own && hasKey(own)) return t(own, params);
  }
  if (a.kind === AlertKind.SILENT_PORT) {
    // the hour it went quiet, and the sentences that apply: what the server saw, what a probe or check from the people's country says
    const since = Number(reveal(a.params.since_unix ?? ""));
    if (since > 0) params.since = fmt.stamp(since);
    params.extra = silentPortExtra(t, a.params);
  }
  if (a.kind === AlertKind.PORT_LOSSY) {
    params.lost = String(lossPct(Number(a.params.sent), Number(a.params.got)));
    params.sender = senderLabel(t, a.params.sender ?? "");
    // confirmed from a second sender (why.confirmed): its share too
    params.confirm_lost = String(lossPct(Number(a.params.confirm_sent), Number(a.params.confirm_got)));
    params.confirm_sender = senderLabel(t, a.params.confirm_sender ?? "");
  }
  if (a.kind === AlertKind.PATH_LOSSY) {
    // one value for "299/300", so a right-to-left sentence keeps it in one piece
    params.lost = String(lossPct(Number(a.params.sent), Number(a.params.got)));
    params.arrived = `${a.params.other_got ?? ""}/${a.params.sent ?? ""}`;
    params.region = regionWord(t, a.params.region ?? "");
    params.other_region = regionWord(t, a.params.other_region ?? "");
  }
  // a refused reboot with nothing installed, and a node lost during the check, have their own sentences
  return lookup(t, a.kind === AlertKind.OS_UPDATE_FAILED ? osAlertWhyKey(a.whyKey, a.params) : a.whyKey, params) ?? "";
}

/** The flags of the IP region check that are a name and need no translation (the others are health.alert.ip_service_flag_lost.flag.*). */
const flagBrands: Record<string, string> = { youtube_premium: "YouTube Premium", youtube_music: "YouTube Music", netflix: "Netflix", chatgpt: "ChatGPT" };

/** A country by its code in the language of the page; a code the platform does not know stays a code. */
function regionName(locale: string, code: string): string {
  try {
    return new Intl.DisplayNames([locale], { type: "region" }).of(code) ?? code;
  } catch {
    return code;
  }
}

/**
 * The params of the alerts of the node checks and the integrations status, worded: "IPv4", the countries by name, the flag and the
 * reason by their sentences. A code the SPA has no wording for stays a code.
 */
function nodeCheckAlertParams(t: T, locale: string, a: Alert): Record<string, string> {
  const p = a.params;
  const word = (key: string, code: string | undefined) => (code ? (lookup(t, key) ?? code) : "");
  switch (a.kind) {
    case AlertKind.IP_COUNTRY_MISMATCH:
      return { family: `IPv${p.family === "6" ? 6 : 4}`, seen: regionName(locale, reveal(p.seen ?? "")), declared: regionName(locale, p.declared ?? "") };
    case AlertKind.IP_SERVICE_FLAG_LOST:
      return { family: `IPv${p.family === "6" ? 6 : 4}`, flag: flagBrands[p.flag ?? ""] ?? word(`health.alert.ip_service_flag_lost.flag.${p.flag}`, p.flag) };
    case AlertKind.ADMIN_BOT_DOWN:
    case AlertKind.PEOPLE_BOT_DOWN:
      return { reason: word(`health.alert.bot.reason.${p.reason}`, p.reason) };
    case AlertKind.SUB_HOST_DOWN:
      return { reason: word(`health.alert.sub_host_down.reason.${p.reason}`, p.reason) };
    case AlertKind.REACH_SOURCE_DOWN:
      return { reason: word(`health.alert.reach_source_down.reason.${p.reason}`, p.reason) };
    default:
      return {};
  }
}

/** The closing sentences of a SILENT_PORT alert, each with a space before it; "" when none applies. */
function silentPortExtra(t: T, p: Record<string, string>): string {
  const parts = [
    reveal(p.variant ?? "") === "nothing_arrives" ? t("health.alert.silent_port.extra.nothing_arrives") : "",
    reveal(p.variant ?? "") === "handshakes_fail" ? t("health.alert.silent_port.extra.handshakes_fail") : "",
    reveal(p.confirm ?? "") === "confirmed" ? t("health.alert.silent_port.extra.confirmed") : "",
    reveal(p.confirm ?? "") === "refuted" ? t("health.alert.silent_port.extra.refuted") : "",
    p.ipv6_entry === "1" ? t("health.alert.silent_port.extra.ipv6") : "",
    Number(p.relays) > 0 ? t.n("health.alert.silent_port.extra.relays", Number(p.relays)) : "",
  ].filter(Boolean);
  return parts.length ? ` ${parts.join(" ")}` : "";
}

/** The sentence of a TORRENT alert: "N attempts", then the evidence of the last one and the ports, when the agent said so. */
function torrentParams(t: T, params: Params): Params {
  const count = Number(params.count) || 1;
  const evidence = String(params.evidence ?? "");
  const ports = String(params.ports ?? "");
  const nPorts = ports ? ports.split(",").length : 0;
  const proof = !evidence
    ? ""
    : nPorts
      ? t.n("health.alert.torrent.proofPorts", nPorts, { evidence: torrentEvidenceText(t, evidence), ports })
      : t("health.alert.torrent.proof", { evidence: torrentEvidenceText(t, evidence) });
  return { ...params, attempts: t.n("health.alert.torrent.attempts", count), proof };
}

export type FixRequest = { fixId: string; params: Record<string, string> };

/** The "apply_fix:<id>" action of an alert, with the parameters the fix takes (restart_inbound names its inbound). */
export function alertFix(a: Alert): FixRequest | null {
  const act = a.actions.find((x) => x.startsWith("apply_fix:"));
  if (!act) return null;
  const fixId = act.slice("apply_fix:".length);
  // a doctor row names it inbound_id, a check alert inbound
  const inbound = a.params.inbound_id || a.params.inbound;
  return { fixId, params: fixId === "restart_inbound" && inbound ? { inbound_id: inbound } : {} };
}

/** The fix's button; a restart says which profile it restarts when the name is known. */
export const fixLabel = (t: T, fixId: string, profile = "") =>
  fixId === "restart_inbound" && profile ? t("hl.fix.restartNamed", { profile }) : (lookup(t, `health.fix.${fixId}.label`) ?? fixId);

/**
 * What a restart does to the people on it, said before the click: one profile, several named ones or every profile of
 * the node, with the connections open now (params.online). Null when the panel did not count them (an older panel).
 */
export function restartConsequence(t: T, scope: "one" | "many" | "all", online: string | undefined): string | null {
  const n = Number(online);
  if (online === undefined || online === "" || !Number.isFinite(n)) return null;
  return t(`hl.restart.${scope}${n > 0 ? "" : "Idle"}` as MessageKey, { online: n });
}

/** The mute choices of an alert: an hour, until 08:00 local time, a day, a week (the panel's longest). */
export function muteChoices(now: Date): { key: MessageKey; seconds: number }[] {
  const morning = new Date(now);
  morning.setHours(8, 0, 0, 0);
  if (morning.getTime() <= now.getTime()) morning.setDate(morning.getDate() + 1);
  return [
    { key: "hl.mute.hour", seconds: 3600 },
    { key: "hl.mute.morning", seconds: Math.round((morning.getTime() - now.getTime()) / 1000) },
    { key: "hl.mute.day", seconds: 86_400 },
    { key: "hl.mute.week", seconds: 7 * 86_400 },
  ];
}

/** A node's doctor item as a fix request; restart_inbound names its inbound when the check does. */
export function itemFix(item: DoctorItem): FixRequest | null {
  if (!item.fixId) return null;
  const inbound = item.params.inbound_id;
  return { fixId: item.fixId, params: item.fixId === "restart_inbound" && inbound ? { inbound_id: inbound } : {} };
}

/** Text of the agent's short error code from a failed ApplyFix ("busy", "failed: <message>", ...). */
export function fixErrorText(t: T, error: string): string {
  const code = error.split(":")[0]!.trim();
  const key = `hl.fix.err.${code}`;
  if (hasKey(key)) return t(key);
  if (code === "failed") return error.replace(/^failed:\s*/, "") || t("hl.fix.err.generic");
  return error || t("hl.fix.err.generic");
}

export const resolutionWord = (r: string): MessageKey => {
  const k = `hl.res.${r}`;
  return hasKey(k) ? k : "hl.res.unknown";
};

/**
 * An alert about a person (the panel derives it from its own database), not about a node: it has its own list (Health ▸
 * People) and the user's page, and stays out of the node alerts, their counts and the strip. USERS_IMPACTED is about a
 * node and is not one of these.
 */
export const isPeopleAlert = (a: Pick<Alert, "kind">) =>
  a.kind === AlertKind.ACCESS_ENDED || a.kind === AlertKind.USER_CONNECTION || a.kind === AlertKind.TORRENT || a.kind === AlertKind.DEVICE_LIMIT;

/** Whether an alert about a person is about this user: params.user_id, or the subject for the alerts keyed by user (a device alert's subject is the device). */
export const alertIsAbout = (a: Alert, userId: string) => isPeopleAlert(a) && (a.params.user_id === userId || a.subject === userId);

/** Warnings first, then info; each group keeps the server's order (newest first). */
export const peopleOrder = (alerts: readonly Alert[]): Alert[] => alerts.filter(isPeopleAlert).sort((a, b) => b.severity - a.severity);

/** Alerts that count for the badge and the strip: not muted, not info. */
export function isLoud(a: Alert, now: number): boolean {
  return a.severity >= AlertSeverity.WARNING && a.mutedUntilUnix <= now;
}

// ---------------------------------------------------------------------------------------------------
// Alert groups: the Alerts tab shows one card per problem and one history row per event

/** Kinds that come one per profile of a node (the subject is the inbound): their alerts on one node read as one problem. */
const perProfile = new Set<AlertKind>([AlertKind.PORT_LOSSY, AlertKind.CHECK_FAILED]);
const opened = (a: Alert) => a.openedUnix || a.firstSeenUnix;
/** What tells two alerts of a kind apart beyond the node: the subject, except for the per-profile kinds (and their fleet-wide forms keep it). */
const sameKey = (a: Alert) => `${a.kind}|${a.titleKey}|${perProfile.has(a.kind) && a.nodeId ? "" : a.subject}`;

/** Live alerts, in the server's order: the per-profile ones of one node and kind become one group, every other alert is its own. */
export function groupAlerts(alerts: readonly Alert[]): Alert[][] {
  const groups = new Map<string, Alert[]>();
  for (const a of alerts) {
    const k = a.nodeId && perProfile.has(a.kind) ? `${a.nodeId}|${sameKey(a)}` : a.id;
    const g = groups.get(k);
    if (g) g.push(a);
    else groups.set(k, [a]);
  }
  return [...groups.values()];
}

/**
 * Closed episodes (newest first) by event: the same kind and title opened within a minute of the group's first, on any node
 * or profile. Overlap alone does not join them, so two long unrelated episodes stay apart.
 */
export function groupHistory(rows: readonly Alert[]): Alert[][] {
  const out: Alert[][] = [];
  const last = new Map<string, Alert[]>();
  for (const h of rows) {
    const k = sameKey(h);
    const g = last.get(k);
    if (g && Math.abs(opened(h) - opened(g[0]!)) <= 60) g.push(h);
    else {
      const next = [h];
      out.push(next);
      last.set(k, next);
    }
  }
  return out;
}

/** The worst severity of a group. */
export const groupSeverity = (g: readonly Alert[]) => g.reduce((s, a) => Math.max(s, a.severity), AlertSeverity.UNSPECIFIED) as AlertSeverity;

/** A group's title: its alerts' own when they all say the same, else the count (ports that lose packets, profiles that fail). */
export function groupTitle(t: T, g: readonly Alert[]): string {
  const titles = new Set(g.map((a) => alertTitle(t, a)));
  const a = g[0]!;
  if (titles.size === 1) return alertTitle(t, a);
  if (a.kind === AlertKind.PORT_LOSSY) return t.n("hl.alerts.group.port_lossy", new Set(g.map((x) => x.params.port)).size);
  if (a.kind === AlertKind.CHECK_FAILED) return t.n("hl.alerts.group.check_failed", titles.size);
  return alertTitle(t, a);
}

/** The number a folded card shows by its title: the loss of the ports (or of a lossy path), how many networks get nothing. Empty for the rest. */
export function groupFact(t: T, g: readonly Alert[]): string {
  const a = g[0]!;
  if (a.kind === AlertKind.PORT_LOSSY) {
    const lost = Math.max(...g.map((x) => lossPct(Number(x.params.sent), Number(x.params.got))));
    return t(g.length > 1 ? "hl.alerts.fact.lossUpTo" : "hl.alerts.fact.loss", { lost });
  }
  // the worst port of the lossy sender's run; a filtered path names the ports that got through instead of "100 % lost"
  if (a.kind === AlertKind.PATH_LOSSY)
    return a.params.open ? t("hl.alerts.fact.filtered", { open: a.params.open }) : t("hl.alerts.fact.loss", { lost: lossPct(Number(a.params.sent), Number(a.params.got)) });
  if (a.kind === AlertKind.COUNTRY_BLOCKED) {
    const n = alertNetworks(a.params.networks ?? "").length;
    return n > 1 ? t.n("hl.alerts.fact.nets", n) : "";
  }
  return "";
}

/**
 * A network of a country alert that gets nothing from the node: the operator, its AS number and region when the source
 * named them, and the source that saw it ("globalping" when the panel wrote none; "" for a network cut off at the end).
 */
export type AlertNet = { name: string; asn: string; region: string; source: string };

/** The sources the panel writes after a network's region (health/country.go countryVantageName); Globalping's carry none. */
const netSources = new Set(["tspu", "cheburcheck", "cheburcheck_own", "bsbord", "bsbord_tunnel", "bsbord_geo", "probes"]);

/** s split at its commas outside brackets: "MTS (AS1, Sakha (Yakutia)), Tele2" is two parts. */
function topLevel(s: string): string[] {
  const parts: string[] = [];
  let depth = 0;
  let from = 0;
  for (let i = 0; i <= s.length; i++) {
    if (s[i] === "(") depth++;
    else if (s[i] === ")") depth = Math.max(0, depth - 1);
    else if (i === s.length || (s[i] === "," && depth === 0)) {
      parts.push(s.slice(from, i).trim());
      from = i + 1;
    }
  }
  return parts.filter(Boolean);
}

/**
 * One network as the panel writes it: "MTS (AS30881, Республика Саха (Якутия), cheburcheck)", or a bare "MTS". Its last
 * bracket at the outer level holds the details, so a region with brackets or commas stays whole. A network cut off at the end
 * of a long list ("MTS (AS8359, Mosc…", an unclosed bracket) keeps its name and the details that arrived whole.
 */
function netOf(x: string): AlertNet {
  const body = x.replace(/\s*…$/, "");
  let depth = 0;
  let open = -1;
  for (let i = 0; i < body.length; i++) {
    if (body[i] === "(" && depth++ === 0) open = i;
    else if (body[i] === ")" && depth > 0) depth--;
  }
  const cut = body !== x || depth > 0;
  if (open < 0 || (depth === 0 && !body.endsWith(")"))) return { name: x, asn: "", region: "", source: cut ? "" : "globalping" };
  const inner = depth > 0 ? body.slice(open + 1) : body.slice(open + 1, -1);
  const parts = topLevel(inner);
  if (depth > 0 && !/,\s*$/.test(inner)) parts.pop(); // the part the cut went through
  const source = netSources.has(parts.at(-1) ?? "") ? parts.pop()! : cut ? "" : "globalping";
  const asn = /^AS\d+$/.test(parts[0] ?? "") ? parts.shift()!.slice(2) : "";
  return { name: body.slice(0, open).trim() || inner, asn, region: parts.join(", "), source };
}

/** The networks of a country alert as the panel joins them ("MTS (AS8359, Moscow, bsbord), Tele2"), split at the commas outside brackets. */
export function alertNetworks(s: string): AlertNet[] {
  return topLevel(s)
    .filter((x) => x !== "…")
    .map(netOf);
}

/** The values by how often they come, the most first; equal counts keep their first order. */
function byCount(values: readonly string[]): { value: string; n: number }[] {
  const seen = new Map<string, number>();
  for (const v of values) seen.set(v, (seen.get(v) ?? 0) + 1);
  return [...seen].map(([value, n]) => ({ value, n })).sort((a, b) => b.n - a.n);
}

/** Whose probes the networks come from, the source with most of them first: cheburcheck 34, Globalping 2, bsbord 2. */
export const networkSources = (nets: readonly AlertNet[]) =>
  byCount(nets.map((n) => n.source).filter(Boolean)).sort((a, b) => b.n - a.n || sourceRank(a.value) - sourceRank(b.value));

/**
 * An operator of a country alert: how many of its networks get nothing, its AS numbers (the most used first), its regions by
 * source. A group names its source (`marked`) when the operator's networks come from several sources, or from one that is not
 * the list's main source, which the list says once above.
 */
export type AlertOperator = { name: string; n: number; asns: string[]; groups: { source: string; regions: string[]; marked: boolean }[] };

/** The networks by operator, the one with most networks first: "Rostelecom" with its ten. */
export function networksByOperator(nets: readonly AlertNet[], locale = "en"): AlertOperator[] {
  const main = networkSources(nets)[0]?.value ?? "";
  const cmp = (a: string, b: string) => a.localeCompare(b, locale);
  const by = new Map<string, AlertNet[]>();
  for (const n of nets) by.set(n.name, [...(by.get(n.name) ?? []), n]);
  return [...by]
    .map(([name, list]) => {
      const sources = byCount(list.map((n) => n.source)).sort((a, b) => b.n - a.n || sourceRank(a.value) - sourceRank(b.value));
      const several = sources.length > 1;
      return {
        name,
        n: list.length,
        asns: byCount(list.map((n) => n.asn).filter(Boolean)).map((a) => a.value),
        groups: sources.map(({ value: source }) => ({
          source,
          regions: [...new Set(list.filter((n) => n.source === source && n.region).map((n) => n.region))].sort(cmp),
          marked: source !== "" && (several || source !== main),
        })),
      };
    })
    .sort((a, b) => b.n - a.n || cmp(a.name, b.name));
}

/** More networks than a sentence holds: the list is cut to the three operators with most of them, "and N more" networks (the card lists them all). */
export const NETS_INLINE = 4;
export function networksShort(t: T, s: string): string {
  const nets = alertNetworks(s);
  if (nets.length <= NETS_INLINE) return s;
  const top = networksByOperator(nets).slice(0, 3);
  const rest = nets.length - top.reduce((n, o) => n + o.n, 0);
  const names = top.map((o) => o.name).join(", ");
  return rest > 0 ? t("hl.nets.short", { names, n: rest }) : names;
}

// ---------------------------------------------------------------------------------------------------
// Synthetic checks

export type CellLook = {
  kind: StatusKind | "none";
  /** What the 44 px cell says: "42 ms", "✕ failed", "upd.", "—". */
  label: string;
  /** Longer form for the screen reader: the cell's numbers or its state. */
  state: string;
  /** The hour's connect median ("2.6 s") when it is slow, for the cell's second line; empty otherwise. */
  slow: string;
  /** The tooltip, one line each. */
  tip: string[];
};

/**
 * A connect median at or over this is a handshake that waited for a retry (QUIC about 2.5 s, WireGuard 5 s): the same
 * line as udpRetryMS of the server's UDP-loss notice (internal/panel/health/rpc.go).
 */
export const SLOW_CONNECT_MS = 2000;

/**
 * The cell's number and where it comes from: the hour's median of the response through an open tunnel, else the last
 * round's response, else the old cold time (rounds from before the panel measured the response have only that).
 */
export function cellMs(cell: CheckCell): { ms: number; from: "hour" | "last" | "cold" } {
  if (cell.responseHourMs > 0) return { ms: cell.responseHourMs, from: "hour" };
  const last = cell.last?.responseMs ?? 0;
  if (last > 0) return { ms: last, from: "last" };
  return { ms: cell.latencyHourMs || (cell.last?.latencyMs ?? 0), from: "cold" };
}

/** "48 ms" under a second, "2.6 s" from there on. */
export const msText = (t: T, fmt: Fmt, ms: number) => (ms < 1000 ? `${ms} ${t("hl.ms")}` : `${fmt.num(ms / 1000, 1)} ${t("unit.s")}`);

const tipFrom = { hour: "hl.tip.response", last: "hl.tip.responseLast", cold: "hl.tip.cold" } as const;

export function cellLook(t: T, fmt: Fmt, cell: CheckCell, nodeStatus: NodeStatus): CellLook {
  const only = (kind: CellLook["kind"], label: string, state: string): CellLook => ({ kind, label, state, slow: "", tip: [state] });
  if (!cell.deployed) return only("none", t("hl.cell.none"), t("hl.cell.notDeployed"));
  const last = cell.last;
  if (!last || last.status === CheckStatus.UNSPECIFIED) return only("off", t("hl.cell.wait"), t("hl.cell.noResult"));
  const err = checkError(t, last.errorCode);
  const ok = cell.history.reduce((n, b) => n + b.ok, 0);
  const failed = cell.history.reduce((n, b) => n + b.failed, 0);
  const day = t("hl.tip.day", { ok, failed });
  const where = t("hl.tip.where");
  switch (last.status) {
    case CheckStatus.OK:
    case CheckStatus.DEGRADED: {
      const { ms, from } = cellMs(cell);
      const main = t(tipFrom[from], { ms: `${ms} ${t("hl.ms")}` });
      const connect = cell.connectHourMs > 0 ? t("hl.tip.connect", { time: msText(t, fmt, cell.connectHourMs) }) : "";
      const slow = cell.connectHourMs >= SLOW_CONNECT_MS ? msText(t, fmt, cell.connectHourMs) : "";
      const dash = t("hl.cell.none");
      const round = t("hl.tip.last", {
        time: fmt.clock(last.atUnix),
        response: last.responseMs > 0 ? msText(t, fmt, last.responseMs) : dash,
        connect: last.connectMs > 0 ? msText(t, fmt, last.connectMs) : dash,
      });
      return {
        kind: last.status === CheckStatus.OK ? "ok" : "warn",
        label: `${ms} ${t("hl.ms")}`,
        state: [main, slow && connect, err].filter(Boolean).join(" · "),
        slow,
        tip: [main, connect, round, err, day, where].filter(Boolean),
      };
    }
    case CheckStatus.FAILED:
      return { ...only("bad", t("hl.cell.fail"), err || t("hl.cell.fail")), tip: [err || t("hl.cell.fail"), day, where] };
    default: // skipped on purpose: a profile that failed to start must not look like one switched off
      if (nodeStatus === NodeStatus.UPDATING) return only("busy", t("hl.cell.upd"), err);
      switch (last.errorCode) {
        case "inbound_failed":
          return only("bad", t("hl.cell.failed"), err);
        case "inbound_pending":
          return only("busy", t("hl.cell.starting"), err);
        case "node_offline":
          return only("blip", t("hl.cell.offline"), err);
        case "client_unsupported":
          return only("off", t("hl.cell.na"), err);
        default: // inbound_disabled, and inbound_not_active of an older panel
          return only("off", t("hl.cell.off"), err);
      }
  }
}

// ---------------------------------------------------------------------------------------------------
// Reachability from a country (GetChecksResponse.country_checks): what Globalping's probes inside one country saw of each node,
// what the TSPU probe (one of the owner's nodes in the country) saw, and what the block lists say of its address, combined by
// the server into one verdict. The server sends only codes and numbers; empty while every source is off.

export type CountryCheck = Plain<CountryCheckMsg>;
type CountryProbe = CountryCheck["probes"][number];
export type Vantage = CountryCheck["vantages"][number];

/** The live sources in the server's order (CountryCheck.sources); the breakdown, the tooltip and the summary keep it. */
const sourceOrder = ["globalping", "tspu", "cheburcheck", "cheburcheck_own", "bsbord", "probes"];
export const sourceRank = (s: string) => sourceOrder.indexOf(s) + 1 || sourceOrder.length + 1;
/** The sources that are not Globalping, the TSPU probe or the lists: their rows name themselves in the tooltip. */
const externalSources = ["cheburcheck", "cheburcheck_own", "bsbord", "probes"];

/** A source by its name ("TSPU probe"); a source this page does not know stays its code. */
export function sourceName(t: T, source: string): string {
  const key = `cr.src.${source}`;
  return hasKey(key) ? t(key) : source;
}

/** A vantage as the alerts name it: "MTS (AS8359, Novosibirsk)", "MTS (КРЫМ)". The names come from the sources: text, never markup. */
export function vantageName(v: Pick<Vantage, "network" | "key" | "asn" | "region">): string {
  const tag = [v.asn ? `AS${v.asn}` : "", v.region].filter(Boolean).join(", ");
  const name = v.network || v.key || "?";
  return tag ? `${name} (${tag})` : name;
}

/** Why a point of an own probe is dark or unsure, in words; a code this page does not know says that the answer is not clear. */
export function probeWhy(t: T, why: string): string {
  const key = `pr.why.${why}`;
  return why && hasKey(key) ? t(key) : t("pr.why.unknown");
}

/** Why a point of an own probe is dark or unsure, with the port of the target it comes from: "TLS is reset (443)". */
export function probeReason(t: T, v: Pick<Vantage, "why" | "port">): string {
  const why = probeWhy(t, v.why);
  return v.why && v.port > 0 ? `${why} (${v.port})` : why;
}

/** The name of a point of an own probe, in the admin's words: "Operator · City — probe “name”"; a point with no probe name (none sent) is its network. */
export function probePointName(t: T, v: Pick<Vantage, "network" | "key" | "probeName">): string {
  const where = v.network || v.key || "?";
  return v.probeName ? t("pr.vantage", { where, name: v.probeName }) : where;
}

/** A row with a Globalping round (it has probes, or a reason why it has none); a row of the TSPU probe or the lists alone has neither. */
export const isLive = (c: Pick<CountryCheck, "probes" | "reason">) => c.probes.length > 0 || c.reason !== "";

const portOrder = ["blocked", "open", "refused", "timeout"];

/**
 * What the TSPU probe saw on a node's TCP ports, the ports of a verdict together: "TCP 443, 8443: blocked · 2053: open". A
 * verdict this page does not know is shown as sent. Empty without ports.
 */
export function tspuPortsText(t: T, ports: readonly { port: number; verdict: string }[]): string {
  if (!ports.length) return "";
  const verdicts = [...new Set(ports.map((p) => p.verdict))].sort((a, b) => (portOrder.indexOf(a) + 1 || 9) - (portOrder.indexOf(b) + 1 || 9));
  const groups = verdicts.map((v) => {
    const key = `cr.port.${v}`;
    return t("cr.port.group", { ports: ports.filter((p) => p.verdict === v).map((p) => p.port).join(", "), word: hasKey(key) ? t(key) : v });
  });
  return `TCP ${groups.join(" · ")}`;
}

/** A block list by its name ("RKN registry (antifilter ipsum)"); a code the dictionary does not know stays a code. */
export function listName(t: T, code: string): string {
  const key = `cr.list.${code}`;
  return hasKey(key) ? t(key) : code;
}

/** The CDN or hosting range of the node's address, "Hetzner subnet, DE"; empty when the lists know none. */
export function cdnOf(t: T, c: Pick<CountryCheck, "cdnProvider" | "cdnRegion">): string {
  if (!c.cdnProvider) return "";
  return c.cdnRegion ? t("cr.cdn.region", { provider: c.cdnProvider, region: c.cdnRegion }) : t("cr.cdn", { provider: c.cdnProvider });
}

const capital = (s: string) => s.charAt(0).toLocaleUpperCase() + s.slice(1);

/** A country as it stands after "from" ("from Russia", "из России"); a code the dictionary does not know stays a code. */
export function countryIn(t: T, code: string): string {
  const key = `cr.in.${code}`;
  return hasKey(key) ? t(key) : t("cr.in", { code });
}

/** Why a round has no verdict ("too few probes answered"); empty for a code the SPA does not know. `country`: for the IPv6 "no_probes". */
export function countryReason(t: T, code: string, country = ""): string {
  const key = `cr.reason.${code}`;
  return code && hasKey(key) ? t(key, { country: countryIn(t, country) }) : "";
}

/** Why a node has no IPv6 verdict, as a line of its own: "The server has no IPv6". */
export const ipv6Why = (t: T, c: Pick<CountryCheck, "reason" | "country">) => capital(countryReason(t, c.reason || "not_checked", c.country) || c.reason);

/**
 * The IPv6 side of a COUNTRY_BLOCKED alert: "alert" for the IPv6 alert itself (family=6), "open" for an IPv4 one whose node the
 * IPv6 rounds reach (ipv6=open), "entry" for an IPv4 one whose node has its IPv6 entry on (ipv6=entry: people with IPv6 get
 * through it). Null for anything else.
 */
export function alertIpv6(a: Pick<Alert, "kind" | "params">): "alert" | "open" | "entry" | null {
  if (a.kind !== AlertKind.COUNTRY_BLOCKED) return null;
  if (a.params.family === "6") return "alert";
  const ipv6 = reveal(a.params.ipv6 ?? "");
  return ipv6 === "open" || ipv6 === "entry" ? ipv6 : null;
}

export type CountryLook = {
  /** OK and UNKNOWN stay quiet: only the blocks (on some networks, of TCP, of everything) and a node in a block list take the problem colours. */
  kind: "ok" | "partial" | "warn" | "bad" | "listed" | "unknown";
  /** What the cell says: "reachable", "some networks", "TCP blocked", "unreachable", "listed", "no data". */
  label: string;
  /**
   * The cell's small second line: "ICMP passes" (Globalping saw TCP blocked), "sources disagree", the networks a partial block
   * cuts off, or the TSPU probe's name for a block it alone saw.
   */
  note: string;
  /** The verdict in a sentence: the tooltip's first line. */
  head: string;
  /** What a screen reader says: the verdict, the disagreement or the source, and that a live verdict's address is in the registry too. */
  state: string;
  /** A live verdict whose address is in a block list as well: the cell and the row carry the list mark beside the verdict. */
  alsoListed: boolean;
  /** The quiet line of a row, where a phone has no tooltip: who saw it, the lists, and when, or why there is no verdict. */
  line: string;
  /**
   * The same line in its pieces, the networks as the node page's row says them ("4 networks: A, B, C and D": a partial block's
   * dark ones are under the row, not here), the last one the time; the row keeps the node of the probe and the time as units.
   */
  row: string[];
  /** Two live sources that disagree: what each said ("Globalping: reachable · probe: TCP blocked"); empty when they do not. */
  conflict: string;
  /** What each live source said on its own, with its reason and age: "bsbord: no data, the node has no TCP port to test · 3 h ago". */
  said: string[];
  /** A partial block: "Blocked on some networks: MTS (AS8359, Novosibirsk)". Empty on any other verdict: a full block marks every probe dark. */
  dark: string;
  /** Named operators the round found no home or mobile probe for: "No home/mobile probe this round: MegaFon, T2". */
  noProbe: string;
  /**
   * The tooltip under the verdict: each Globalping probe (where it is, what it got, whether it counted, whether it is one of the
   * networks a partial block cuts off) and the round's time; empty without a round.
   */
  probes: { where: string; result: string; counted: boolean; dark: boolean }[];
  at: string;
  /** A Globalping round without a verdict while the TSPU probe decided: why the round said nothing. */
  gpNone: string;
  /** What the TSPU probe saw: the probe node and the hop of the box, the ports, the time of the run; null without a run for the node. */
  tspu: { where: string; ports: string; at: string } | null;
  /** What the block lists add: why the live round said nothing, the lists, the CDN range, when the lists were compared. */
  lists: string[];
  /** Where the verdict comes from: Globalping from home and mobile networks or data centers, the TSPU probe, both, or the block lists only. */
  via: string;
  /**
   * Every source's networks, units and probes in full, for the lines under a verdict that has dark ones, where there is room
   * and no hover (a node's card, the phone, the Reachability row): those that do not see the node, those that do, those under a
   * white list, those without a clear answer; the operators Globalping had no probe for; each source's age. Null without a dark one.
   */
  breakdown: { dark: BreakdownNet[]; seen: BreakdownNet[]; white: BreakdownNet[]; unsure: BreakdownNet[]; noProbe: string; at: string } | null;
  /**
   * The points of the owner's own probes, each on its own line wherever there is room (and in the tooltip): "Operator · City —
   * probe “dacha”: TLS is reset · 5 min ago". They are in the breakdown as well when it has a dark one; the row of a node
   * shows this list only when there is no breakdown.
   */
  ownPoints: OwnPoint[];
};

/** One point of an own probe: its name without an address, what it saw, when. */
export type OwnPoint = { key: string; kind: "ok" | "dark" | "unsure"; name: string; what: string; at: string };

/** A network of the breakdown: "MTS" and "AS8359 · Novosibirsk · Globalping"; "×3" when several probes of a source share it. */
export type BreakdownNet = { name: string; tag: string };

/**
 * A probe for the tooltip: "Rostelecom, Moscow" and "ICMP 42 ms · TCP 443, 8443 ✕" (ports that differ get a mark each). On a
 * partial block a dark probe says that it reaches the other nodes and not this one.
 */
function probeOf(t: T, p: CountryProbe, partial: boolean): CountryLook["probes"][number] {
  const icmp = `ICMP ${p.icmpOk ? (p.icmpMs > 0 ? `${p.icmpMs} ${t("hl.ms")}` : "✓") : "✕"}`;
  const mark = (ok: boolean) => (ok ? "✓" : "✕");
  const same = p.tcp.every((x) => x.ok === p.tcp[0]?.ok);
  const ports = same ? `${p.tcp.map((x) => x.port).join(", ")} ${mark(!!p.tcp[0]?.ok)}` : p.tcp.map((x) => `${x.port} ${mark(x.ok)}`).join(", ");
  const where = [p.network, p.city].filter(Boolean).join(", ") || "?";
  const dark = partial && p.valid && p.dark;
  return {
    where: !p.valid ? t("cr.tip.skipped", { line: where }) : dark ? t("cr.tip.darkProbe", { line: where }) : where,
    result: p.tcp.length ? `${icmp} · TCP ${ports}` : icmp,
    counted: p.valid,
    dark,
  };
}

/**
 * The vantages of one state as lines: by source (the server's order), then region, then network; the same network of one
 * source once, "×3" when several probes share it. "MTS" and "AS8359 · Novosibirsk · mobile · bsbord".
 */
function breakdownNets(t: T, vs: readonly Vantage[], locale: string): BreakdownNet[] {
  const lines = new Map<string, { v: Vantage; net: BreakdownNet; n: number }>();
  for (const v of vs) {
    const kind = v.kind && hasKey(`cr.kind.${v.kind}`) ? t(`cr.kind.${v.kind}` as MessageKey) : "";
    // an own probe is named after itself (its name has the city in it) and says why its point is dark or unsure instead of its source
    const net =
      v.source === "probes"
        ? { name: probePointName(t, v), tag: [v.asn ? `AS${v.asn}` : "", kind, v.state === "reach" ? "" : probeReason(t, v)].filter(Boolean).join(" · ") }
        : { name: v.network || v.key || "?", tag: [v.asn ? `AS${v.asn}` : "", v.region, kind, sourceName(t, v.source)].filter(Boolean).join(" · ") };
    const k = `${net.name}|${net.tag}`;
    const seen = lines.get(k);
    if (seen) seen.n++;
    else lines.set(k, { v, net, n: 1 });
  }
  const cmp = (a: string, b: string) => a.localeCompare(b, locale);
  return [...lines.values()]
    .sort((a, b) => sourceRank(a.v.source) - sourceRank(b.v.source) || cmp(a.v.region, b.v.region) || cmp(a.net.name, b.net.name))
    .map(({ net, n }) => (n > 1 ? { ...net, tag: `${net.tag} · ×${n}` } : net));
}

const viaKeys: Record<string, MessageKey> = { eyeball: "cr.tip.eyeball", dc_only: "cr.tip.dc", listed: "cr.tip.listsOnly" };

/** A verdict of one source in a word, for "Globalping: reachable · probe: TCP blocked". */
const verdictWord = (t: T, v: CountryVerdict) =>
  v === CountryVerdict.OK
    ? t("cr.v.ok")
    : v === CountryVerdict.PARTIAL
      ? t("cr.v.partialLong")
      : v === CountryVerdict.TCP_BLOCKED
        ? t("cr.v.tcp")
        : v === CountryVerdict.BLOCKED
          ? t("cr.v.blocked")
          : t("cr.v.unknown");

export function countryLook(t: T, fmt: Fmt, c: CountryCheck): CountryLook {
  const live = isLive(c);
  const probed = c.tspuAtUnix > 0; // the TSPU probe has a run for this node, whatever it decided
  // the sources the verdict rests on; a row from before the server named them is Globalping's when it has a round
  const fromGp = c.sources.includes("globalping") || (c.sources.length === 0 && live);
  const fromTspu = c.sources.includes("tspu");
  const said1 = (s: CountryCheck["sourceVerdicts"][number]) => t("cr.tip.src", { source: sourceName(t, s.source), verdict: verdictWord(t, s.verdict) });
  // two sources that disagree say what each saw; a row from before the server sent every source's verdict has Globalping and the probe only
  const conflict =
    c.confidence !== "conflict"
      ? ""
      : c.sourceVerdicts.length
        ? c.sourceVerdicts.filter((s) => s.verdict !== CountryVerdict.UNKNOWN).map(said1).join(" · ")
        : t("cr.tip.said", { gp: verdictWord(t, c.globalpingVerdict), tspu: verdictWord(t, c.tspuVerdict) });
  // what each live source said on its own, why it had no verdict, and when
  const said = c.sourceVerdicts.map((s) => {
    const why = s.reason ? countryReason(t, s.reason) || s.reason : "";
    const head = why ? t("cr.tip.srcWhy", { source: sourceName(t, s.source), verdict: verdictWord(t, s.verdict), reason: why }) : said1(s);
    return s.atUnix ? `${head} · ${fmt.ago(s.atUnix)}` : head;
  });
  const reason = live ? countryReason(t, c.reason, c.country) : probed ? t("cr.reason.tspu") : "";
  const listed = c.listedBy.length > 0;
  const cdn = cdnOf(t, c);
  const names = c.listedBy.map((l) => listName(t, l));
  // a partial block names the networks that get nothing from the node; a full block makes every vantage dark, so only PARTIAL does
  const partial = c.verdict === CountryVerdict.PARTIAL;
  const darkAll = c.vantages.filter((v) => v.state === "dark");
  const darkNamed = partial ? darkAll : [];
  // the points of own probes are named after their probe, in the admin's words
  const named = (v: Vantage) => (v.source === "probes" ? { ...v, network: probePointName(t, v) } : v);
  const dark = darkNamed.length ? t("cr.tip.dark", { networks: [...new Set(darkNamed.map((v) => vantageName(named(v))))].join(t("cr.tip.sep")) }) : "";
  const darkNames = [...new Set(darkNamed.map((v) => named(v).network).filter(Boolean))].join(", ");
  const of = (state: string) => breakdownNets(t, c.vantages.filter((v) => v.state === state), fmt.locale);
  const ownPoints: OwnPoint[] = c.vantages
    .filter((v) => v.source === "probes")
    .map((v): OwnPoint => ({
      key: v.key,
      kind: v.state === "reach" ? "ok" : v.state === "dark" ? "dark" : "unsure",
      name: probePointName(t, v),
      what: v.state === "reach" ? t("pr.ok") : probeReason(t, v),
      at: fmt.ago(v.atUnix),
    }))
    .sort((a, b) => a.name.localeCompare(b.name, fmt.locale));
  // each source's age once: its vantages come from one row
  const ages = new Map<string, number>();
  for (const v of c.vantages) ages.set(v.source, Math.max(ages.get(v.source) ?? 0, v.atUnix));
  const checked = [...ages]
    .sort(([a], [b]) => sourceRank(a) - sourceRank(b))
    .map(([s, at]) => t("cr.part.when", { source: sourceName(t, s), ago: fmt.ago(at) }))
    .join(" · ");
  const nets = fromGp ? [...new Set(c.probes.filter((p) => p.valid && p.network).map((p) => p.network))] : [];
  const networks = dark || nets.join(", ");
  const ports = tspuPortsText(t, c.tspuPorts);
  const vantage = c.tspuVantageName || c.tspuVantageId;
  const ago = fmt.ago(c.atUnix);
  // only Globalping looks at ICMP: "ICMP passes" is its word for a TCP block, never the probe node's
  const icmp = c.verdict === CountryVerdict.TCP_BLOCKED && fromGp && (c.globalpingVerdict === CountryVerdict.TCP_BLOCKED || c.sources.length === 0);
  const tspuOnly = fromTspu && !fromGp;
  // the phone's line: what the sources saw (or that they disagree), then what the lists add, then when
  const seen = conflict
    ? [t("cr.note.conflict"), conflict]
    : [icmp ? t("cr.icmpPasses") : "", networks, tspuOnly ? ports : "", fromTspu ? t("cr.line.probe", { node: vantage }) : ""];
  const lineOf = (...first: string[]) => [...first, cdn, ago].filter(Boolean).join(" · ");
  // the row of the node page: the networks counted and named (more than five: the first four and "and N more"), the lists, the time
  const netsRow = nets.length ? t.n("cr.nets", nets.length, { list: nets.length > 5 ? t("hl.nets.short", { names: nets.slice(0, 4).join(", "), n: nets.length - 4 }) : listOf(fmt.locale, nets) }) : "";
  const seenRow = conflict ? seen : [icmp ? t("cr.icmpPasses") : "", netsRow, tspuOnly ? ports : "", fromTspu ? t("cr.line.probe", { node: vantage }) : ""];
  const rowOf = (...first: string[]) => [...first, cdn, ago].filter(Boolean);
  const look = (kind: CountryLook["kind"], label: string, head: string, line: string, row: string[]): CountryLook => {
    const note = conflict ? t("cr.note.conflict") : icmp ? t("cr.icmpPasses") : partial ? darkNames : tspuOnly && kind !== "ok" ? t("tp.title") : "";
    return {
      kind,
      label,
      note,
      head,
      // a partial block reads its networks out in full, where the cell shows only their names
      state: [head, conflict ? `${t("cr.tip.conflict")} · ${conflict}` : icmp ? "" : dark || note, listed && kind !== "listed" ? t("cr.line.listed") : ""].filter(Boolean).join(" · "),
      alsoListed: listed && kind !== "listed",
      line,
      row,
      conflict,
      dark,
      noProbe: c.noProbe.length ? t("cr.tip.noProbe", { networks: c.noProbe.join(t("cr.tip.sep")) }) : "",
      said,
      breakdown: darkAll.length
        ? {
            dark: of("dark"),
            seen: of("reach"),
            white: of("whitelist"),
            unsure: of("uncertain"),
            noProbe: c.noProbe.length ? t("cr.part.noProbe", { networks: c.noProbe.join(t("cr.tip.sep")) }) : "",
            at: t("cr.part.at", { list: checked }),
          }
        : null,
      probes: c.probes.map((p) => probeOf(t, p, partial)),
      ownPoints,
      at: live ? t("cr.tip.at", { time: fmt.stamp(c.atUnix) }) : "",
      gpNone: live && !fromGp && fromTspu && c.reason ? t("cr.tip.gpNone", { reason: countryReason(t, c.reason) || c.reason }) : "",
      tspu: probed
        ? {
            where: c.dpiHop > 0 ? t("cr.tip.tspuWhere", { node: vantage, hop: c.dpiHop }) : t("cr.tip.tspuNode", { node: vantage }),
            ports,
            at: t("cr.tip.tspuAt", { time: fmt.stamp(c.tspuAtUnix) }),
          }
        : null,
      lists: [
        kind === "listed" && reason ? t("cr.tip.liveNone", { reason }) : "",
        listed ? t("cr.tip.listedBy", { lists: names.join(t("cr.tip.sep")) }) : "",
        capital(cdn),
        live || probed ? "" : t("cr.tip.listsAt", { time: fmt.stamp(c.atUnix) }),
      ].filter(Boolean),
      via: c.sources.some((s) => externalSources.includes(s))
        ? t("cr.tip.via", { sources: listOf(fmt.locale, c.sources.filter((s) => s !== "lists").map((s) => sourceName(t, s))) })
        : fromGp && fromTspu
          ? t("cr.tip.both", { gp: t(c.eyeball ? "cr.tip.gpHome" : "cr.tip.gpDc") })
          : fromTspu
            ? t("cr.tip.tspu")
            : viaKeys[c.confidence]
              ? t(viaKeys[c.confidence]!)
              : // an unknown round has no confidence of its own: its probes still say where it looked from
                c.probes.length
                ? t(c.eyeball ? "cr.tip.eyeball" : "cr.tip.dc")
                : "",
    };
  };
  const inList = listed ? t("cr.line.listed") : "";
  switch (c.verdict) {
    case CountryVerdict.OK:
      return look("ok", t("cr.v.ok"), t("cr.tip.ok", { country: countryIn(t, c.country) }), lineOf(...seen, inList), rowOf(...seenRow, inList));
    case CountryVerdict.PARTIAL:
      return look("partial", t("cr.v.partial"), t("cr.tip.partial", { country: countryIn(t, c.country) }), lineOf(...seen, inList), rowOf(...seenRow, inList));
    case CountryVerdict.TCP_BLOCKED:
      return look("warn", t("cr.v.tcp"), t(icmp ? "cr.tip.tcp" : "cr.tip.tcpOnly"), lineOf(...seen, inList), rowOf(...seenRow, inList));
    case CountryVerdict.BLOCKED:
      return look("bad", t("cr.v.blocked"), t("cr.tip.blocked"), lineOf(...seen, inList), rowOf(...seenRow, inList));
    case CountryVerdict.LISTED:
      return look("listed", t("cr.v.listed"), t("cr.tip.listed"), lineOf(names.join(t("cr.tip.sep"))), rowOf(names.join(t("cr.tip.sep"))));
    default:
      // with neither a round nor a run the row is the lists' alone, and they do not hold the address
      if (!live && !probed) return look("unknown", t("cr.v.unknown"), t("cr.tip.notListed"), lineOf(t("cr.line.notListed")), rowOf(t("cr.line.notListed")));
      return look("unknown", t("cr.v.unknown"), reason ? t("cr.tip.unknown", { reason }) : t("cr.tip.unknownBare"), lineOf(reason), rowOf(reason));
  }
}

export type CountryColumn = { code: string; byNode: ReadonlyMap<string, CountryCheck> };

/**
 * The country column of the checks: the country of the newest round (it names the column) and each node's latest check.
 * Null when there is nothing to show: the integration is off (the server then sends no checks) or no round has run yet.
 */
export function countryColumn(checks: readonly CountryCheck[] | undefined): CountryColumn | null {
  if (!checks?.length) return null;
  const newest = checks.reduce((a, c) => (c.atUnix > a.atUnix ? c : a));
  return { code: newest.country, byNode: new Map(checks.map((c) => [c.nodeId, c])) };
}

/** "de1, nl1 and fi1" in the UI language; zh gets the half-width spaces of its glossary around 和 between Latin names. */
export const listOf = (locale: string, items: readonly string[]) =>
  new Intl.ListFormat(locale, { type: "conjunction" })
    .formatToParts(items)
    .map((p) => (p.type === "literal" && /^\p{Script=Han}+$/u.test(p.value) ? ` ${p.value} ` : p.value))
    .join("");

/** The sentence for a check error code; empty for none. An unknown code is shown as it is. */
export function checkError(t: T, code: string): string {
  if (!code) return "";
  return lookup(t, `health.check.err.${code}`) ?? code;
}

export type Bar = {
  /** 8..100, percent of the bar area. */
  height: number;
  tone: "ok" | "warn" | "bad" | "none";
  bucket: CheckBucket;
};

/**
 * The 24 h strip of a cell: one bar per half hour, as tall as its median latency (a failed bucket is full height in
 * red, a bucket with both results in amber, an empty one a faint stub).
 */
export function barsOf(history: readonly CheckBucket[]): Bar[] {
  const top = Math.max(1, ...history.map((b) => b.latencyMs));
  return history.map((bucket) => {
    if (bucket.ok + bucket.failed === 0) return { height: 8, tone: "none", bucket };
    if (bucket.ok === 0) return { height: 100, tone: "bad", bucket };
    const height = Math.round(20 + (bucket.latencyMs / top) * 80);
    return { height, tone: bucket.failed > 0 ? "warn" : "ok", bucket };
  });
}

// ---------------------------------------------------------------------------------------------------
// Doctor

export function doctorKind(s: DoctorStatus): StatusKind {
  switch (s) {
    case DoctorStatus.FAIL:
      return "bad";
    case DoctorStatus.WARN:
      return "warn";
    case DoctorStatus.OK:
      return "ok";
    default:
      return "off";
  }
}

export const doctorWord = (s: DoctorStatus): MessageKey =>
  s === DoctorStatus.FAIL ? "hl.doctor.status.fail" : s === DoctorStatus.WARN ? "hl.doctor.status.warn" : s === DoctorStatus.OK ? "hl.doctor.status.ok" : "hl.doctor.status.skip";

/** A warning the owner accepted as normal for this node (until its fact changes): not a problem, not counted. */
export const isAccepted = (i: { status: DoctorStatus; acceptedUnix?: number }) => i.status === DoctorStatus.WARN && (i.acceptedUnix ?? 0) > 0;

export const isIssue = (i: DoctorItem) => (i.status === DoctorStatus.FAIL || i.status === DoctorStatus.WARN) && !isAccepted(i);

/** Problems first (FAIL before WARN), each group keeping the agent's check order. */
export function sortIssues<X extends { status: DoctorStatus; acceptedUnix?: number }>(items: readonly X[]): X[] {
  const rank = (s: DoctorStatus) => (s === DoctorStatus.FAIL ? 0 : 1);
  return items.filter((i) => (i.status === DoctorStatus.FAIL || i.status === DoctorStatus.WARN) && !isAccepted(i)).sort((a, b) => rank(a.status) - rank(b.status));
}

export type DoctorGroups = { issues: DoctorItem[]; accepted: DoctorItem[]; ok: DoctorItem[]; skipped: DoctorItem[] };

export function groupDoctor(items: readonly DoctorItem[]): DoctorGroups {
  return {
    issues: sortIssues(items),
    accepted: items.filter(isAccepted),
    ok: items.filter((i) => i.status === DoctorStatus.OK),
    skipped: items.filter((i) => i.status === DoctorStatus.SKIP || i.status === DoctorStatus.UNSPECIFIED),
  };
}

export type FleetIssue = { nodeId: string; nodeName: string; item: DoctorItem; stale: boolean; ageS: number };

/** Every WARN and FAIL of the fleet, FAIL first, then by node name (the server sends nodes by name). */
export function fleetIssues(nodes: readonly NodeDoctor[]): FleetIssue[] {
  const all = nodes.flatMap((n) => n.items.filter(isIssue).map((item) => ({ nodeId: n.nodeId, nodeName: n.nodeName, item, stale: n.stale, ageS: n.ageS })));
  const rank = (i: FleetIssue) => (i.item.status === DoctorStatus.FAIL ? 0 : 1);
  return all.sort((a, b) => rank(a) - rank(b));
}

/** What the fleet doctor summary counts: items actually evaluated (not skipped) and nodes that have a report. */
export function doctorTotals(nodes: readonly NodeDoctor[]) {
  const reported = nodes.filter((n) => n.hasReport && n.items.length > 0);
  return {
    nodes: reported.length,
    items: reported.reduce((a, n) => a + n.items.filter((i) => i.status !== DoctorStatus.SKIP).length, 0),
    issues: reported.reduce((a, n) => a + n.items.filter(isIssue).length, 0),
  };
}

export function itemTitle(t: T, i: DoctorItem): string {
  return lookup(t, i.titleKey || `doctor.${i.id}.title`, i.params) ?? (i.titleKey || i.id);
}

/** `params` are the item's params as the UI words them (doctor-detail.ts itemParams); the raw ones when omitted. */
export function itemWhy(t: T, i: DoctorItem, params: Params = i.params): string {
  return lookup(t, i.whyKey, params) ?? "";
}

/**
 * The one command that fixes a problem by hand, shown with a copy button where the panel cannot do it itself:
 * installing packages is not in the agent's safe set, so kernel_headers points at the explicit owner step.
 */
export function itemCommand(i: DoctorItem): string | null {
  return i.id === "kernel_headers" && isIssue(i) ? "mistgate-node awg prepare-kernel --yes" : null;
}

/** One step of "Manual ▾": what to do, the exact command to copy, or the node's tab where it is done (with its button). */
export type ManualStep = { text: MessageKey; params?: Params; command?: string; open?: { tab: "profiles"; label: MessageKey } };

/**
 * The steps for a problem the panel cannot fix itself, by check (empty: the explanation above says it all). The
 * commands are read-only or the documented one-liner: the owner runs them as root on the node.
 */
export function manualSteps(i: DoctorItem): ManualStep[] {
  const p = i.params;
  switch (i.id) {
    case "time_sync":
      return [{ text: "hl.manual.time_sync", command: "timedatectl set-ntp true" }];
    case "security_updates":
      return [{ text: "hl.manual.security_updates", command: "apt-get install unattended-upgrades && dpkg-reconfigure -plow unattended-upgrades" }];
    case "port_conflicts": {
      const steps: ManualStep[] = [];
      const flags = p.network === "tcp" ? "-ltpn" : "-lupn";
      if (p.port) steps.push({ text: "hl.manual.port_who", params: { port: p.port }, command: `ss ${flags} 'sport = :${p.port}'` });
      else if (p.hop_from && p.hop_to)
        steps.push({ text: "hl.manual.port_who", params: { port: `${p.hop_from}-${p.hop_to}` }, command: `ss ${flags} 'sport >= :${p.hop_from} and sport <= :${p.hop_to}'` });
      steps.push({ text: "hl.manual.port_move", open: { tab: "profiles", label: "hl.manual.port_moveBtn" } });
      return steps;
    }
    case "foreign_nft":
      return [{ text: "hl.manual.foreign_nft", command: "nft list ruleset" }];
    case "nftables":
      return [{ text: "hl.manual.nftables", command: "apt-get install -y nftables" }];
    case "ssh_guard":
      return p.hint === "no_nft" ? [{ text: "hl.manual.nftables", command: "apt-get install -y nftables" }] : [];
    case "dstate_tasks":
      return [{ text: "hl.manual.reboot" }];
    case "node_resolver": // an agent that cannot restart the resolver alone
      return i.fixId || i.status !== DoctorStatus.FAIL ? [] : [{ text: "hl.manual.node_resolver", command: "systemctl restart mistgate-node" }];
    case "cert_expiry":
      return p.inbound_id ? [{ text: "hl.manual.cert", open: { tab: "profiles", label: "hl.alerts.openProfiles" } }] : [];
    case "reality_target":
      return [{ text: "hl.manual.reality_target", open: { tab: "profiles", label: "hl.alerts.openProfiles" } }];
  }
  return [];
}
