import { QueryClientProvider, useQuery, type QueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { AddNodeProvider } from "@/components/add-node";
import { ChatButton } from "@/components/assistant/chat";
import { LangToggle, ThemeToggle } from "@/components/prefs";
import { PageTitle } from "@/components/ui/bits";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { InboundState, NodeStatus, WarpState } from "@/gen/mistgate/admin/v1/common_pb";
import { AlertKind, AlertSeverity, CheckStatus, DoctorStatus } from "@/gen/mistgate/admin/v1/health_pb";
import { useLang } from "@/i18n";
import { setEffectsEnabled } from "@/lib/effects";
import { applyScene, SceneKeep } from "./dev-kit-scene";
import { alertsQuery, checksQuery, doctorQuery } from "@/lib/health";
import { mirrorsQuery, nodeQuery, nodesQuery, overviewQuery } from "@/lib/queries";
import { relaysQuery } from "@/lib/relay";
import { meQuery } from "@/lib/session";
import { useTheme } from "@/lib/theme";
import { seeded } from "./dev-kit-overview";
import { cardKindOf, cardKinds, cards, installUpdateNode, readiness, type CardKind } from "./dev-kit-resolver-data";
import { nowKindOf, nowKinds, nowRoundOf, ruChecksOf, ruKindOf, ruKinds, type NowKind, type RuKind } from "./dev-kit-node-ru";
import { seedWays, waysFrames, waysSceneOf } from "./dev-kit-node-ways";
import { runningMirrors } from "./dev-kit-mirrors";
import { Shot } from "./dev-kit-redesign";
import { ShellLayout } from "./shell";
import { NodeDetail } from "./node";
import { hostHistoryQuery } from "./node/load-history";
import { nodeAlertsQuery } from "./node/overview-parts";
import { OverviewRange } from "@/gen/mistgate/admin/v1/fleet_pb";
import { OsUpdateState } from "@/gen/mistgate/admin/v1/update_pb";
import { WarpSource } from "@/gen/mistgate/admin/v1/common_pb";
import { EventSeverity } from "@/gen/mistgate/admin/v1/fleet_pb";
import { LogLevel } from "@/gen/mistgate/admin/v1/node_pb";
import { fleet as fleetApi, health, nodes as nodesApi, warp as warpApi } from "@/lib/api";
import { sitesQuery } from "@/lib/decoysites";
import { cardDemo } from "./node/decoy";
import { installLibrary } from "./dev-kit-decoys";
import { checkKindOf, installChecks, type CheckKind } from "./dev-kit-checks";
import { channelScene, channelStateOf, channelStates } from "./dev-kit-channel";
import { sniScene, sniStateOf, sniStates } from "./dev-kit-sni";
import { channelDemo } from "./node/channel-measure";
import { sniDemo } from "./node/sni-scan";
import { warpQuery } from "./node/warp-model";
import { nodeDnsOptionsQuery } from "./node/dns-options";
import { dnsPresetsQuery } from "./subscriptions/queries";
import { debugListQuery } from "@/lib/debug-capture";
import { osUpdatesQuery } from "@/lib/os-updates";

// Development only. /dev-kit?only=nodepage: the node page of the redesign, a tab at a time (?tab=overview|profiles|server|doctor|...),
// in every state of the board's switch (load low / high / at the limit, alerts none / a few / many, the node answering / silent / new)
// and the states of the product the board does not draw (retired, read-only role, the Cloudflare edition, the agent behind an entry),
// each in a frame of its own width (an iframe, so the window's breakpoints answer to the frame), inside the real shell. Each frame is
// a page of its own: /dev-kit?only=nodepage-frame&tab=<tab>&state=<state>
//   calm | alerts | many | high | limit | down | new | retired | viewer | edge | via | entry
// The Channel card (?tab=server&sv=ch) takes `cm=confirm|none|old|offline|soon|busy|running|done|same|partial|capped|failed|canceled|last` for "Measure the channel" (dev-kit-channel.ts).
// `fx=1` turns the reveal animation on. `wg=1` puts a plain WireGuard profile that did not start in place of AmneziaWG. `crash=1` has two servers the agent crashed on and a TrustTunnel without its HTTP/3. `long=1` gives the node, its profiles, people and devices the long names of live data. `ru=<kind>` seeds what the checks card says from Russia (dev-kit-node-ru.ts: ok | partial | tcp | bad | listed | unknown | none | probe | points | conflict | old | long). The Exit tab takes `wp=ok|pause|bad|none|revoked` (the WARP card) and `rc=ok|mixed|wait|old|off|stale` (the sites it is
// checked against: all reachable, a mix, waiting for the first answer, an agent without the check, the check off, a result hours old). The decoy site card (?tab=server&sv=site) takes `ds=panel|own|pending|offline|failed|old|none|pick|warn|
// empty` for the states of its choice and its delivery. The resolver on the Exit tab takes `rsv=<kind>` (dev-kit-resolver-data.ts cards; "ru" is msk1, whose switch asks first); its switch works, and `tab=doctor&rsv=old` has the line of an old agent. Made-up data: nodes de1, nl1, fi1, msk1, people alice, dave, bob, a panel called owner.

const NOW = Math.floor(Date.now() / 1000);
const H = 3600;
const D = 86_400;
const GB = 1e9;

export type NState = "calm" | "alerts" | "many" | "high" | "limit" | "down" | "new" | "retired" | "viewer" | "edge" | "via" | "entry";
type Spec = { load: 0 | 1 | 2; alerts: number; down?: boolean; fresh?: boolean; retired?: boolean; role?: Role; edge?: boolean; via?: boolean; entry?: boolean };
const specs: Record<NState, Spec> = {
  calm: { load: 0, alerts: 0 },
  alerts: { load: 0, alerts: 3 },
  many: { load: 1, alerts: 6 },
  high: { load: 1, alerts: 1 },
  limit: { load: 2, alerts: 2 },
  down: { load: 0, alerts: 1, down: true },
  new: { load: 0, alerts: 0, fresh: true },
  retired: { load: 0, alerts: 0, retired: true },
  viewer: { load: 0, alerts: 3, role: Role.READONLY },
  edge: { load: 0, alerts: 1, edge: true },
  via: { load: 0, alerts: 1, via: true },
  entry: { load: 0, alerts: 0, entry: true },
};
export const nodeStates = Object.keys(specs) as NState[];

const rnd = (k: number) => {
  const x = Math.sin(k * 127.1 + 311.7) * 43758.5453;
  return x - Math.floor(x);
};
const day = (hr: number) => 0.16 + 0.55 * Math.max(0, Math.cos(((hr - 21) / 24) * 2 * Math.PI)) ** 2 + 0.3 * Math.max(0, Math.cos(((hr - 13) / 24) * 2 * Math.PI)) ** 3;

const alertOf = (over: Record<string, unknown>) => ({
  id: `alt_${Math.random().toString(36).slice(2, 8)}`,
  severity: AlertSeverity.WARNING,
  kind: AlertKind.DOCTOR_WARN,
  nodeId: "nod_de1",
  nodeName: "de1",
  subject: "",
  titleKey: "health.alert.doctor_warn.title",
  params: {},
  whyKey: "",
  firstSeenUnix: NOW - 1800,
  openedUnix: NOW - 1800,
  lastSeenUnix: NOW,
  resolvedAtUnix: 0,
  resolution: "",
  mutedUntilUnix: 0,
  actions: ["open_node", "mute"],
  ...over,
});

/** The open alerts of the board's pool for this many warnings. */
function alertPool(n: number) {
  const pool = [
    alertOf({ subject: "journald_size", whyKey: "health.doctor.journald_size.why", params: { check: "journald_size", journal_mb: "3891", cap_mb: "500" }, actions: ["apply_fix:journald_vacuum", "open_node", "accept", "mute"], openedUnix: NOW - 4 * H }),
    alertOf({ kind: AlertKind.CERT_EXPIRY, subject: "inb_1", titleKey: "health.alert.cert_expiry.title", whyKey: "health.alert.cert_expiry.why", params: { profile: "hy2 · 443", days_left: "9", server_part: "" }, actions: ["open_profiles", "mute"], openedUnix: NOW - 2 * D }),
    alertOf({ kind: AlertKind.CHECK_FAILED, severity: AlertSeverity.CRITICAL, subject: "inb_2", titleKey: "health.alert.check_failed.title", params: { profile: "vless · 443", inbound: "inb_2", port: "443" }, actions: ["restart_inbound", "open_node", "mute"], openedUnix: NOW - 25 * 60 }),
    alertOf({ subject: "unit_generation", params: { check: "unit_generation" }, actions: ["apply_fix:refresh_unit", "open_node", "mute"], openedUnix: NOW - 5 * H }),
    alertOf({ kind: AlertKind.CERT_EXPIRY, subject: "inb_3", titleKey: "health.alert.cert_expiry.title", whyKey: "health.alert.cert_expiry.why", params: { profile: "awg · 51820", days_left: "12", server_part: "" }, actions: ["open_profiles", "mute"], openedUnix: NOW - 3 * D }),
    alertOf({ subject: "time_sync", params: { check: "time_sync" }, actions: ["open_node", "accept", "mute"], openedUnix: NOW - 9 * H }),
  ];
  return pool.slice(0, n);
}


// the doctor's report of the board: fourteen checks of the host; a state decides which of them are not fine
const checkIds = ["disk_space", "journald_size", "dstate_tasks", "memory_pressure", "cpu_softirq", "cpu_steal", "agent_fds", "time_sync", "resolver", "ipv6", "port_conflicts", "conntrack_fill", "cert_expiry", "unit_generation"];
const details: Record<string, string> = { disk_space: "used 10% of 40 GB", journald_size: "journal 48 MB", time_sync: "chrony, offset 3 ms", resolver: "1.1.1.1, 4 ms", cert_expiry: "70 days left", conntrack_fill: "1.2% of 262144" };
function doctorItems(state: NState) {
  const bad = (id: string) => (state === "limit" ? ["disk_space", "journald_size", "time_sync"].includes(id) : state === "alerts" || state === "many" || state === "viewer" || state === "high" ? ["journald_size", "time_sync"].includes(id) : state === "down" ? id === "time_sync" : false);
  const crit = (id: string) => state === "limit" && id === "disk_space";
  return checkIds.map((id) => ({
    id,
    status: crit(id) ? DoctorStatus.FAIL : bad(id) || (state === "calm" && id === "cpu_steal") ? DoctorStatus.WARN : id === "dstate_tasks" && state === "down" ? DoctorStatus.SKIP : DoctorStatus.OK,
    titleKey: `doctor.${id}.title`,
    detail: details[id] ?? "",
    detailCode: "",
    params: id === "journald_size" ? { journal_mb: "3891", cap_mb: "500" } : id === "disk_space" ? { used_pct: "88", free_gb: "4.8" } : {},
    whyKey: `health.doctor.${id}.why`,
    fixId: id === "journald_size" && bad(id) ? "journald_vacuum" : "",
    measuredUnix: NOW - 300,
    acceptedUnix: state === "calm" && id === "cpu_steal" ? NOW - 2 * D : 0,
    acceptedBy: "adm_1",
    acceptedByName: "owner",
  }));
}

const closed = [
  { ...alertOf({ resolvedAtUnix: NOW - 3 * H, openedUnix: NOW - 3 * H - 2 * 60, firstSeenUnix: NOW - 3 * H - 2 * 60, resolution: "cleared", kind: AlertKind.NODE_DOWN, titleKey: "health.alert.node_down.title", params: { minutes: "2" } }) },
  { ...alertOf({ resolvedAtUnix: NOW - 5 * H, openedUnix: NOW - 5 * H - 60, firstSeenUnix: NOW - 5 * H - 60, resolution: "cleared", kind: AlertKind.NODE_DOWN, titleKey: "health.alert.node_down.title", params: { minutes: "1" } }) },
  { ...alertOf({ resolvedAtUnix: NOW - 6 * D, openedUnix: NOW - 6 * D - 60, firstSeenUnix: NOW - 6 * D - 60, resolution: "cleared", kind: AlertKind.NODE_DOWN, titleKey: "health.alert.node_down.title", params: { minutes: "1" } }) },
];

const history48 = (fail: (i: number) => boolean) => Array.from({ length: 48 }, (_, i) => ({ startUnix: NOW - (47 - i) * 1800, ok: fail(i) ? 0 : 6, failed: fail(i) ? 6 : 0, latencyMs: 28 + Math.round(rnd(i) * 20) }));
const cell = (id: string, ms: number, fail: (i: number) => boolean = () => false, status = CheckStatus.OK) => ({
  deployed: true,
  inboundId: id,
  failStreak: status === CheckStatus.FAILED ? 3 : 0,
  history: history48(fail),
  latencyHourMs: ms,
  responseHourMs: ms,
  connectHourMs: ms,
  last: { status, atUnix: NOW - 120, latencyMs: ms, responseMs: ms, connectMs: ms, exitIp: "", exitCountry: "", errorCode: status === CheckStatus.FAILED ? "timeout" : "", errorDetail: "" },
});

const columns = [
  { profileId: "prf_hy", profileName: "Hysteria2 · 443", protocol: "hysteria2" },
  { profileId: "prf_vl", profileName: "VLESS · Reality", protocol: "vless" },
  { profileId: "prf_aw", profileName: "AmneziaWG 3.1", protocol: "amneziawg" },
];

/** What the Server tab's system card reads: fine, security updates waiting, or a reboot due (?os=ok|upd|boot; by default a state's own). */
export type OsKind = "ok" | "upd" | "boot";
const osOf: Record<NState, OsKind> = { calm: "ok", alerts: "upd", many: "boot", high: "ok", limit: "boot", down: "ok", new: "ok", retired: "ok", viewer: "upd", edge: "ok", via: "ok", entry: "ok" };

/** The node page's data (what GetNode says) and the query cache around it, for a state. */
/**
 * The History tab's calls, answered here: the node's events (the board's list: an outage, a blip, a certificate, an update, a restart),
 * the journal of warnings, and an agent log that grows a line every second or so. The state decides what the node has been through.
 */
function fakeHistory(state: NState) {
  const fresh = state === "new";
  const down = state === "down";
  const e = (id: number, ago: number, code: string, params: Record<string, string> = {}, over: Record<string, unknown> = {}) => ({
    id: BigInt(id), timeUnix: BigInt(NOW - ago), severity: EventSeverity.INFO, code, params, nodeId: "nod_de1", nodeName: "de1", userId: "", userName: "", inboundId: "", profileName: "", protocol: "", source: "agent", ...over,
  });
  const warn = { severity: EventSeverity.WARNING };
  const events = fresh
    ? [e(1, 600, "node_enrolled", {}, { source: "panel" })]
    : [
        ...(down ? [e(30, 14 * 60, "node_down", { minutes: "14" }, { ...warn, source: "panel" })] : []),
        e(20, 7 * H, "config_applied", { revision: "418" }),
        e(19, 9 * H + 600, "node_down", { minutes: "2" }, { ...warn, source: "panel" }),
        e(18, 9 * H + 480, "node_recovered", {}, { source: "panel" }),
        e(17, 10 * H, "node_blip", {}, { ...warn, source: "panel" }),
        e(16, 11 * H, "cert_renewed", { domain: "de1.example.com" }),
        e(15, 26 * H, "agent_started", { version: "0.1.71", prev_version: "0.1.70", reason: "update" }),
        e(14, 30 * H, "engine_restarted", { protocol: "hysteria2", reason: "restart_command" }, { source: "admin", profileName: "Hysteria2 · 443", inboundId: "inb_1", protocol: "hysteria2" }),
        e(13, 32 * H, "profile_added", { protocol: "awg" }, { source: "admin", profileName: "AmneziaWG 3.1", inboundId: "inb_3", protocol: "awg" }),
        e(12, 6 * D, "node_blip", {}, { ...warn, source: "panel" }),
      ];
  (fleetApi as unknown as Record<string, unknown>).listEvents = async (req: { family?: string; minSeverity?: number; limit?: number }) => ({
    events: events.filter((x) => (!req.minSeverity || x.severity >= req.minSeverity) && (req.family !== "agent" || !x.code.startsWith("engine_") && !x.code.startsWith("profile_"))).slice(0, req.limit ?? 50),
    hasMore: false,
  });
  const entry = (ago: number, level: number, source: string, message: string, count: number, attrs: Record<string, string> = {}) => ({ nodeId: "nod_de1", hourStartUnix: BigInt(NOW - (NOW % H) - ago), lastUnix: BigInt(NOW - ago), level, source, message, inboundId: "", profileName: "", count, attrs });
  (nodesApi as unknown as Record<string, unknown>).getNodeJournal = async () => ({
    entries: fresh ? [] : [entry(1200, EventSeverity.ERROR, "xray", "failed to dial upstream: i/o timeout", 6, { code: "dial_timeout" }), entry(3 * H, EventSeverity.WARNING, "agent", "journald size above the limit", 1, { journal_mb: "3891", cap_mb: "500" }), entry(5 * H, EventSeverity.WARNING, "hysteria", "client rate limited", 14, { user: "bob" })],
    truncated: false,
    nodesWithoutJournal: [],
  });
  const lines = [
    [LogLevel.INFO, "agent", "heartbeat sent seq=48211 rtt=31ms"], [LogLevel.INFO, "agent", "probe hysteria2 ok 31ms"], [LogLevel.INFO, "xray", "accepted tcp reality from 203.0.113.50"],
    [LogLevel.WARNING, "agent", "journald size above limit 3870MB > 500MB"], [LogLevel.INFO, "agent", "probe awg-3.1 ok 34ms"], [LogLevel.ERROR, "agent", "port check tcp/80 refused from panel"],
    [LogLevel.INFO, "hysteria", "client connected id=alice addr=203.0.113.50"], [LogLevel.WARNING, "hysteria", "client rate limited id=bob"], [LogLevel.INFO, "agent", "stats pushed online=3 rx=64Mbit tx=67Mbit"],
  ] as const;
  const line = (i: number, ago: number) => ({ timeUnixMs: BigInt(Date.now() - ago), level: lines[i % lines.length]![0], source: lines[i % lines.length]![1], message: lines[i % lines.length]![2] });
  (nodesApi as unknown as Record<string, unknown>).streamLogs = async function* (_req: unknown, opts?: { signal?: AbortSignal }) {
    yield { lines: Array.from({ length: 12 }, (_, i) => line(i, (12 - i) * 3000)), eof: false, error: "" };
    for (let i = 12; !opts?.signal?.aborted; i++) {
      await new Promise((r) => setTimeout(r, 1100));
      yield { lines: [line(i, 0)], eof: false, error: "" };
    }
  };
}

export type WarpKind = "ok" | "pause" | "bad" | "none" | "revoked";
/** What the reach card under the WARP card says (?rc=): every site reachable, a mix (a block page, a bare 403, no answer), nothing yet, an agent without the check, the check off, an old result. */
export type ReachKind = "ok" | "mixed" | "wait" | "old" | "off" | "stale" | "running" | "early" | "busy" | "silent";
const reachKinds: readonly string[] = ["ok", "mixed", "wait", "old", "off", "stale", "running", "early", "busy", "silent"];
export const reachKindOf = (s: string | null): ReachKind | undefined => (reachKinds.includes(s ?? "") ? (s as ReachKind) : undefined);

/** The state of the check of the sites that "Check now" asks for (WarpReachCheck): running (the list stays as it was), a press that came too early, a check that ended badly, a node that could not be asked. */
const reachCheckOf = (kind: ReachKind) =>
  kind === "running"
    ? { running: true, asked: "started", retryAfterS: 0, last: "ok", lastUnix: NOW - 240 }
    : kind === "early"
      ? { running: false, asked: "too_soon", retryAfterS: 95, last: "ok", lastUnix: NOW - 25 }
      : kind === "busy"
        ? { running: false, asked: "", retryAfterS: 0, last: "busy", lastUnix: NOW - 20 }
        : kind === "silent"
          ? { running: false, asked: "node_offline", retryAfterS: 0, last: "", lastUnix: 0 }
          : undefined;

/** One site's answer, as the panel stores it (WarpReachDomain). */
const site = (domain: string, verdict: string, httpStatus: number, latencyMs: number, blockedStreak = 0) => ({ domain, verdict, httpStatus, latencyMs, blockedStreak });

/** GetWarpResponse.reach and reach_state for a scene: the four default sites of the panel, made-up answers. A node whose tunnel is down has none yet. */
function reachOf(kind: ReachKind, wp: WarpKind) {
  const ago = kind === "stale" ? 5 * H : 240;
  const domains =
    kind === "mixed"
      ? [site("notion.com", "ok", 200, 240), site("discord.com", "blocked", 403, 180, 3), site("chatgpt.com", "error", 403, 310), site("claude.ai", "unreachable", 0, 12000)]
      : [site("notion.com", "ok", 200, 240), site("discord.com", "ok", 200, 180), site("chatgpt.com", "ok", 200, 310), site("claude.ai", "ok", 200, 150)];
  if (kind === "old") return { reach: undefined, reachState: "agent_too_old" };
  if (kind === "off") return { reach: undefined, reachState: "disabled" };
  if (kind === "wait" || wp === "bad" || wp === "revoked") return { reach: undefined, reachState: "waiting" };
  return { reach: { checkedUnix: NOW - ago, colo: "FRA", domains }, reachState: "ready", reachCheck: reachCheckOf(kind) };
}

/** The WARP card of the board's states: working, paused, not answering, none connected (the registration then plays on a press), revoked. */
function warpOf(kind: WarpKind, rc: ReachKind = "ok") {
  const shake = kind === "ok" ? NOW - 20 : NOW - 3 * H;
  return {
    ...reachOf(rc, kind),
    account: kind === "none" ? undefined : { enabled: kind !== "pause", source: WarpSource.REGISTERED, accountType: "free", hasToken: true, useReserved: true, endpointV4: "198.51.100.1" },
    health:
      kind === "none"
        ? undefined
        : {
            state: kind === "ok" ? WarpState.UP : kind === "pause" ? WarpState.DISABLED : WarpState.DOWN,
            backend: "wireguard-go", endpoint: "198.51.100.1:2408", lastHandshakeUnix: shake, warpFlag: "on", colo: "FRA", exitCountry: "DE", probeCloudflareOk: kind === "ok", probeOtherOk: kind === "ok",
            probeCloudflare: kind === "ok" ? { ok: true, latencyMs: 70, atUnix: NOW - 40 } : { ok: false, latencyMs: 0, atUnix: NOW - 40, errorCode: "timeout" },
            probeOther: kind === "ok" ? { ok: true, latencyMs: 90, atUnix: NOW - 40 } : { ok: false, latencyMs: 0, atUnix: NOW - 40, errorCode: "timeout" },
            consecutiveFailures: kind === "bad" || kind === "revoked" ? 12 : 0, rxBytes: 19.8 * GB, txBytes: 3.1 * GB, lastError: kind === "bad" ? "handshake_stale" : kind === "revoked" ? "warp_flag_off" : "", reportedUnix: NOW - 5, checkedUnix: NOW - 40,
          },
    pendingApply: false, applyError: "", agentSupports: true, tosUrl: "https://www.cloudflare.com/application/terms/", needsAttention: kind === "revoked", attentionReason: kind === "revoked" ? "revoked" : "",
    inbounds: kind === "none" ? [] : [{ inboundId: "inb_3", profileName: "AmneziaWG 3.1", online: 1 }],
  };
}

/** Where WARP comes out (wo=yes|no|diff|long): in the node's own country, in a country nobody named (an old node), in another one, in one with a long name. */
const exits = { yes: { colo: "FRA", country: "DE" }, no: { colo: "FRA", country: "" }, diff: { colo: "AMS", country: "NL" }, long: { colo: "LAX", country: "US" } };
function withExit(qc: QueryClient, wo: keyof typeof exits) {
  const { colo, country } = exits[wo];
  qc.setQueryData(warpQuery("nod_de1").queryKey, (d) => d && { ...d, health: d.health && { ...d.health, colo, exitCountry: country } });
  const row = { id: "warp_path", titleKey: "doctor.warp_path.title", detail: ["up via wireguard-go", colo, country].filter(Boolean).join(", "), detailCode: "warp_path.up", params: { state: "up", backend: "wireguard-go", colo, ...(country && { country }) } };
  qc.setQueryData(doctorQuery("nod_de1").queryKey, (d) => d && { ...d, nodes: d.nodes.map((n) => ({ ...n, items: [...n.items, { ...n.items[0]!, ...row, status: DoctorStatus.OK, fixId: "", acceptedUnix: 0 }] })) });
}

/** What the node runs each protocol with. A new node has not run AmneziaWG yet; the silent one is of the time before Mist said its number. */
const enginesOf = (state: NState) =>
  [
    ["hysteria2", "2.14.1"], ["vless", "26.11.9"], ["awg", state === "new" ? "" : "3.1.20261116"], ["trusttunnel"], ["mtproto"], ["dnstunnel", "", "b996849"], ["mist", state === "down" ? "" : "1.0.0-rc.1", state === "down" ? "" : "2026-12-22"], ["resolver", "0.1.7"],
  ].map(([protocol = "", version = "", build = ""]) => ({ protocol, version, build, kernel: state === "via" && protocol === "awg" }));

export function nodePageData(state: NState, extra: { os?: OsKind; dbg?: "rec" | "done"; wp?: WarpKind; rc?: ReachKind; ru?: RuKind; cn?: NowKind; long?: boolean; wg?: boolean; crash?: boolean } = {}) {
  const sp = specs[state];
  const lo = sp.load;
  const status = sp.retired ? NodeStatus.RETIRED : sp.down ? NodeStatus.DOWN : sp.fresh ? NodeStatus.ONLINE : NodeStatus.ONLINE;
  const people = sp.down || sp.fresh ? 0 : 2;
  const cpu = [9, 64, 93][lo]!;
  const ram = [23, 71, 92][lo]!;
  const disk = [10, 58, 88][lo]!;
  const rx = [64, 318, 466][lo]! * 1e6;
  const tx = [67, 322, 474][lo]! * 1e6;
  const metrics = {
    cpuPct: cpu,
    softirqPct: [4.1, 41, 58][lo]!,
    load1: [0.31, 1.42, 3.87][lo]!,
    stealPct: [0.1, 1.8, 9][lo]!,
    iowaitPct: 0.2,
    ramUsedBytes: (ram / 100) * 4 * 2 ** 30,
    ramTotalBytes: 4 * 2 ** 30,
    swapUsedBytes: [0, 48, 410][lo]! * 2 ** 20,
    swapTotalBytes: 512 * 2 ** 20,
    diskUsedBytes: (disk / 100) * 40 * 2 ** 30,
    diskTotalBytes: 40 * 2 ** 30,
    netRxBps: rx,
    netTxBps: tx,
    nicSpeedMbps: 1000,
    conntrackCount: [3120, 48200, 231000][lo]!,
    conntrackMax: 262144,
    tcpSockets: [9, 96, 310][lo]!,
    udpSockets: [7, 41, 122][lo]!,
    agent: { cpuPct: [0.6, 6.2, 9.4][lo]!, rssBytes: [75, 212, 340][lo]! * 1e6, goTotalBytes: 90e6, goHeapBytes: 4.9e6, goroutines: 42, threads: 13, openFds: [215, 1840, 4100][lo]!, fdLimit: 65536 },
    atUnix: sp.down ? NOW - 14 * 60 : NOW - 5,
  };
  const node = {
    id: "nod_de1",
    name: "de1",
    countryCode: "DE",
    location: "Frankfurt",
    publicLabel: "Fast route",
    provider: "Example Cloud",
    address: "203.0.113.7",
    status,
    protocols: ["hysteria2", "vless", "amneziawg"],
    online: sp.down || sp.fresh ? [] : [{ protocol: "hysteria2", users: 1 }, { protocol: "amneziawg", users: 1 }],
    agentVersion: "0.1.71",
    lastSeenUnix: sp.down ? NOW - 14 * 60 : NOW - 5,
    awgBackend: "auto",
    bandwidthMbps: 1000,
    decoyMode: "builtin",
    decoySupported: true,
    decoyReasonCode: "",
    decoyBundleSha256: "",
    decoyPanelAvailable: true,
    decoyOwnAvailable: true,
    decoyAgentMode: "builtin",
    decoyAgentSha256: "",
    warp: { state: WarpState.UP, source: 1, colo: "FRA", accountType: "free" },
    linkViaNodeId: sp.via ? "nod_msk1" : "",
    reason: sp.down ? { code: "agent_silent", params: { minutes: "14" } } : undefined,
  };
  const inbound = (id: string, protocol: string, name: string, port: number, istate = InboundState.ACTIVE) => ({
    id, profileId: `prf_${id}`, profileName: name, protocol, nodeId: "nod_de1", nodeName: "de1", state: istate, port, tlsServerName: "de1.example.com", certNotAfterUnix: NOW + 70 * D, certPinSha256: "", lastError: "", egress: "direct", enabled: true, portOverride: 0, directInSubscriptions: true, cdn: false,
  });
  const broken = state === "many";
  const inbounds = sp.fresh
    ? []
    : [
        inbound("inb_1", "hysteria2", "Hysteria2 · 443", 443),
        { ...inbound("inb_2", "vless", "VLESS · Reality", 443, broken ? InboundState.FAILED : InboundState.ACTIVE), lastError: broken ? "listen tcp :443: bind: address already in use" : "", certNotAfterUnix: 0 },
        { ...inbound("inb_3", "amneziawg", "AmneziaWG 3.1", 51820), certNotAfterUnix: 0, tlsServerName: "", egress: "warp", awg: { backend: "kernel", backendVersion: "amneziawg kernel module", ifaceUp: true, peers: 3, peersOnline: 1, peersHandshaken: 2, newestHandshakeUnix: NOW - 70, udpRxPackets: 900 } },
      ];
  if (extra.wg) Object.assign(inbounds.at(-1) ?? {}, { protocol: "awg", awgVersion: "wg", profileName: "Routers and NAS", port: 51842, egress: "direct", state: InboundState.FAILED, lastError: "awgnl: the amneziawg kernel module is not loaded" });
  if (extra.crash) {
    const crashed = ["crash_stopped: the agent crashed twice while applying it; change the profile or restart it", "crash_held: skipped after a crash while applying it"];
    crashed.forEach((lastError, i) => Object.assign(inbounds[i] ?? {}, { state: InboundState.FAILED, certNotAfterUnix: 0, lastError }));
    Object.assign(inbounds[2] ?? {}, { protocol: "trusttunnel", profileName: "TrustTunnel · 8443", port: 8443, tlsServerName: "de1.example.com", certNotAfterUnix: NOW + 70 * D, egress: "direct", awg: undefined, http3Error: "listen udp :8443: bind: address already in use" });
    Object.assign(node, { protocols: ["hysteria2", "vless", "trusttunnel"], reason: { code: "inbound_failed", params: { inbound: "inb_1", profile: "Hysteria2 · 443", error: crashed[0], failed: "2", total: "3" } } });
  }
  if (extra.long) {
    // live names: a node, profiles, devices and people with long names
    node.name = "frankfurt-primary-edge-node-eu-central-1";
    node.location = "Frankfurt am Main, Hesse, Germany";
    node.provider = "Example Cloud International Hosting Limited";
    for (const i of inbounds) i.profileName = i.protocol === "hysteria2" ? "Hysteria2 · 443 · salamander obfuscation, port hopping 20000-50000" : i.protocol === "vless" ? "VLESS · Reality · www.example-long-domain-name.com" : "AmneziaWG 3.1 · junk packets, magic headers";
  }
  const data = {
    node,
    metrics: sp.fresh ? undefined : metrics,
    facts: { hostname: "de1", os: "Ubuntu 24.04", kernel: "6.8.0-45", arch: "amd64", cpuCount: 2, ramTotalBytes: 4 * 2 ** 30, diskTotalBytes: 40 * 2 ** 30, virt: "kvm", hasIpv6: true, bootUnix: NOW - 31 * D, engines: [], engineVersions: enginesOf(state) },
    inbounds,
    onlineUsers: people ? [{ userId: "usr_alice", userName: extra.long ? "alice-with-a-very-long-account-name" : "alice", protocol: "hysteria2", deviceModel: extra.long ? "Desktop-Alice-Workstation-Living-Room-Model-2024" : "Desktop-Alice", connectedAtUnix: NOW - 3600, downBps: 31e6 }, { userId: "usr_alice", userName: "alice", protocol: "hysteria2", deviceModel: "iPad", connectedAtUnix: NOW - 3000, downBps: 31e6 }, { userId: "usr_dave", userName: "dave", protocol: "amneziawg", deviceModel: "Pixel 9", connectedAtUnix: NOW - 900, downBps: 2e6 }] : [],
    topToday: sp.fresh ? [] : [{ userId: "usr_alice", userName: "alice", bytes: 5.0 * GB }, { userId: "usr_dave", userName: "dave", bytes: 1.2 * GB }, { userId: "usr_bob", userName: "bob", bytes: 322e6 }],
    notes: "",
    dnsResolvers: [],
    createdUnix: NOW - 40 * D,
    enrollmentExpiresUnix: 0,
    portChecks: [],
    tcpChecks: [],
  };

  const qc = seeded("calm");
  const hostHours = (n: number) =>
    Array.from({ length: n }, (_, i) => {
      const hrOf = new Date((NOW - (n - 1 - i) * H) * 1000).getHours();
      const d = day(hrOf) * (0.85 + rnd(i) * 0.3);
      const base = [0.3, 1, 1.4][lo]!;
      return { hourStartUnix: NOW - (NOW % H) - (n - 1 - i) * H, samples: 360, cpuAvgPct: Math.min(99, Math.max(2, d * 22 * base + 4)), cpuMaxPct: Math.min(100, d * 30 * base + 12), sessionsAvg: d * 2.4, sessionsMax: Math.ceil(d * 3.2), extSamples: 360, stealAvgPct: [0.1, 1.8, 6][lo]!, stealMaxPct: [0.4, 3, 9][lo]!, agentCpuAvgPct: [0.5, 5, 8][lo]!, agentCpuMaxPct: [1, 8, 12][lo]! };
    });
  const live = !sp.retired;
  const failing = state === "many" || state === "limit" || state === "alerts" || !!extra.crash;
  qc.setQueryData(nodeQuery("nod_de1").queryKey, data as never);
  qc.setQueryData(nodeAlertsQuery("nod_de1").queryKey, { nowUnix: NOW, active: sp.fresh ? [] : alertPool(sp.alerts), history: sp.fresh ? [] : closed } as never);
  qc.setQueryData(
    checksQuery("nod_de1").queryKey,
    {
      nowUnix: NOW,
      intervalS: 300,
      columns: sp.fresh ? [] : extra.long ? columns.map((c, i) => ({ ...c, profileName: ["Hysteria2 · 443 · salamander obfuscation, port hopping 20000-50000", "VLESS · Reality · www.example-long-domain-name.com", "AmneziaWG 3.1 · junk packets, magic headers"][i]! })) : columns,
      rows: sp.fresh
        ? []
        : [
            {
              nodeId: "nod_de1",
              nodeName: extra.long ? "frankfurt-primary-edge-node-eu-central-1" : "de1",
              countryCode: "DE",
              nodeStatus: status,
              cells: [extra.crash ? cell("inb_1", 31, (i) => i > 38, CheckStatus.FAILED) : cell("inb_1", 31), cell("inb_2", 29, (i) => (failing ? i > 38 : false), failing ? CheckStatus.FAILED : CheckStatus.OK), cell("inb_3", 34)],
            },
          ],
      countryChecks: extra.ru ? ruChecksOf(extra.ru, NOW) : [],
      countryNow: extra.cn ? nowRoundOf(extra.cn, NOW) : [],
    } as never,
  );
  qc.setQueryData(checksQuery("").queryKey, { nowUnix: NOW, intervalS: 300, columns, rows: [], countryChecks: extra.ru ? ruChecksOf(extra.ru, NOW) : [], countryNow: extra.cn ? nowRoundOf(extra.cn, NOW) : [] } as never);
  qc.setQueryData(doctorQuery("nod_de1").queryKey, { nowUnix: NOW, nodes: [{ nodeId: "nod_de1", nodeName: "de1", nodeStatus: status, agentSupported: true, hasReport: !sp.fresh, receivedUnix: sp.down ? NOW - 14 * 60 : NOW - 5 * 60, ageS: sp.down ? 14 * 60 : 5 * 60, stale: false, items: sp.fresh ? [] : doctorItems(state) }] } as never);
  qc.setQueryData(overviewQuery().queryKey, { nowUnix: NOW, nodes: [{ id: "nod_de1", name: "de1", sparkBytes: Array.from({ length: 24 }, (_, i) => Math.round((0.4 + Math.sin(i / 3.2) * 0.3 + (i > 17 ? 0.5 : 0)) * 2.1e9)) }], traffic: [], online: [], events: [], topConsumers: [] } as never);
  qc.setQueryData(overviewQuery(OverviewRange.OVERVIEW_RANGE_24H).queryKey, qc.getQueryData(overviewQuery().queryKey) as never);
  if (live && !sp.fresh && !sp.edge) {
    qc.setQueryData(hostHistoryQuery("nod_de1", 24).queryKey, { nodeId: "nod_de1", nodeName: "de1", nowUnix: NOW, sinceUnix: NOW - 31 * D, hours: hostHours(24) } as never);
    qc.setQueryData(hostHistoryQuery("nod_de1", 168).queryKey, { nodeId: "nod_de1", nodeName: "de1", nowUnix: NOW, sinceUnix: NOW - 31 * D, hours: hostHours(168) } as never);
  }
  if (sp.fresh) qc.setQueryData(hostHistoryQuery("nod_de1", 24).queryKey, { nodeId: "nod_de1", nodeName: "de1", nowUnix: NOW, sinceUnix: NOW - 300, hours: [] } as never);
  qc.setQueryData(relaysQuery("nod_de1").queryKey, (sp.entry ? [] : []) as never);
  // the Exit tab: the WARP account, the DNS presets of the people's page
  const wp = extra.wp ?? "ok";
  qc.setQueryData(warpQuery("nod_de1").queryKey, warpOf(wp, extra.rc) as never);
  const dnsPreset = (id: string, name: string, over: object = {}) => ({ id, name, servers: [], split: [], splitDirect: false, isDefault: false, blockAds: false, ...over });
  qc.setQueryData(dnsPresetsQuery.queryKey, { presets: [dnsPreset("dns_cf", "Cloudflare"), dnsPreset("dns_q9", "Quad9"), dnsPreset("dns_ag", "AdGuard", { blockAds: true }), dnsPreset("dns_fm", "Family"), dnsPreset("dns_ru", "Russia: Yandex + split")], providers: [], clientSupport: [] } as never);
  qc.setQueryData(nodeDnsOptionsQuery.queryKey, [{ nodeId: "nod_de1", presetIds: ["dns_cf", "dns_q9", "dns_ag"], defaultPresetId: "dns_cf" }] as never);
  // the Server tab: the SSH access and its keys, the system of the node and a debug recording
  const osKind = extra.os ?? osOf[state];
  const fp = "SHA256:Qm4Vw7dJ1xN8cR2tY5pL0sW9hD4gF6aJ8NvK2Ws";
  qc.setQueryData(["node-server-access", "nod_de1"], {
    nodeId: "nod_de1", nodeName: "de1", host: "203.0.113.7", port: 22, username: "root", fingerprint: fp, configuredUnix: NOW - 12 * D, passwordSaved: true, passwordLogin: true, passwordGenerated: true,
    panelKeyFingerprint: "SHA256:Zp8Lr1NvTc5KJd3Fq7YwB2mXa9RbE1c", nodeRetired: !!sp.retired, rotationPending: false,
  } as never);
  const key = (type: string, bits: number, f: string, comment: string, over: object = {}) => ({ type, bits, fingerprint: f, comment, panelKey: false, restricted: false, lines: 1, ...over });
  qc.setQueryData(["node-server-keys", "nod_de1"], { keys: [key("ssh-ed25519", 256, "SHA256:Zp8Lr1NvTc5KJd3Fq7YwB2mXa9RbE1c", "mistgate-panel", { panelKey: true }), key("ssh-ed25519", 256, "SHA256:Hb3Jk7QwXn1TrPz5Lm8Vc2Ys6DfGa9KtN2e", "owner@laptop", { lines: 2 }), key("ssh-rsa", 4096, "SHA256:Dv6Cx2MbPq8NhZr4Wt7Ly1Ks3FgJa5BrE8g", "backup-key", { restricted: true })], otherLines: 0 } as never);
  const osStatus = { measuredUnix: NOW - 3600, distroId: "debian", distroVersion: "13", pending: osKind === "upd" ? 12 : 0, security: osKind === "upd" ? 6 : 0, notable: [], kernelRunning: "6.12.48+deb13-amd64", kernelNewest: osKind === "boot" ? "6.12.57+deb13-amd64" : "6.12.48+deb13-amd64", rebootRequired: osKind === "boot", rebootReasons: osKind === "boot" ? ["kernel"] : [], held: [], apt: "ok", halfConfigured: [], listsUnix: NOW - 3600, dpkgUnix: NOW - 7200, autoUpdates: "on", autoReboot: false, awgModuleNext: "", container: "", bootIdHash: "", error: "" };
  qc.setQueryData(osUpdatesQuery.queryKey, {
    nowUnix: NOW, scheduleTimezoneOffsetMinutes: 0, panelHost: { ...osStatus, pending: 0, security: 0, rebootRequired: false, rebootReasons: [] },
    nodes: [{ nodeId: "nod_de1", name: "de1", connected: !sp.down, supported: true, onlineUsers: people, onPanelServer: false, state: osKind === "boot" ? OsUpdateState.REBOOT_REQUIRED : osKind === "upd" ? OsUpdateState.UPDATES : OsUpdateState.UP_TO_DATE, status: osStatus, updateCapable: true, updateBlock: "", updateBlockAll: "", inbounds: 3, rebootBlock: "" }],
  } as never);
  qc.setQueryData(debugListQuery("nod_de1").queryKey, {
    captures: extra.dbg === "rec" ? [{ captureId: "req_1", nodeId: "nod_de1", nodeName: "de1", state: "running", level: "debug", sources: ["xray", "hysteria"], minutes: 5, startedUnix: NOW - 100, endsUnix: NOW + 200, records: 0, dropped: 0, actor: "owner" }] : [],
  } as never);
  const nodes = (qc.getQueryData(nodesQuery.queryKey) as { nodes: Record<string, unknown>[] }).nodes;
  qc.setQueryData(nodesQuery.queryKey, { ...(qc.getQueryData(nodesQuery.queryKey) as object), nodes: [...nodes, { ...nodes[0], id: "nod_msk1", name: "msk1", countryCode: "RU", location: "Moscow" }] } as never);
  qc.setQueryData(meQuery.queryKey, {
    admin: { id: "adm_1", displayName: "owner", role: sp.role ?? Role.OWNER },
    version: "0.1.71",
    sourceUrl: "https://github.com/example/mistgate",
    sourceStars: 298,
    stepUpUntilUnix: 0,
    edition: sp.edge ? "edge" : "vps",
    unavailable: sp.edge ? ["health_checks", "decoy_own", "sni_scan"] : [],
  } as never);
  return { qc, data };
}

/**
 * The states of the decoy site card: what the node says (`node`), what the card starts with as if a click had brought it there
 * (`demo`), and whether the library has no ready site. The node stands on the bakery, which stands on two nodes of two domains.
 */
function decoyScene(ds: string): { node: Record<string, unknown>; demo?: { mode?: "builtin" | "panel" | "own"; site?: string }; empty?: boolean } {
  const own = { decoyMode: "own", decoySiteId: "dsi_bk", decoyAgentMode: "own" };
  switch (ds) {
    case "panel":
      return { node: { decoyMode: "panel", decoyAgentMode: "panel" } };
    case "own":
      return { node: own };
    case "pending":
      return { node: { ...own, decoyAgentMode: "builtin", decoyReasonCode: "pending" } };
    case "offline":
      return { node: { ...own, decoyAgentMode: "builtin", decoyReasonCode: "node_offline" } };
    case "failed":
      return { node: { ...own, decoyAgentMode: "builtin", decoyReasonCode: "apply_failed" } };
    case "old":
      return { node: { ...own, decoyAgentMode: "builtin", decoyReasonCode: "agent_too_old", decoySupported: false } };
    case "none":
      return { node: { decoyMode: "own", decoySiteId: "", decoyAgentMode: "builtin", decoyReasonCode: "own_bundle_missing" } };
    case "pick":
      return { node: {}, demo: { mode: "own", site: "dsi_boat" } };
    case "warn":
      return { node: {}, demo: { mode: "own", site: "dsi_bk" } };
    case "empty":
      return { node: {}, demo: { mode: "own" }, empty: true };
  }
  return { node: {} };
}

/** The page over what the scene's cache holds of the node: a change made in it (the resolver's switch) shows. */
function SceneNode({ data }: { data: Parameters<typeof NodeDetail>[0]["data"] }) {
  return <NodeDetail data={useQuery({ ...nodeQuery(data.node!.id), enabled: false }).data ?? data} />;
}

/** One whole page of the scene, for a frame or a screenshot at the window's own width. */
export function NodePageFrame() {
  const params = new URLSearchParams(location.search);
  const state = (params.get("state") ?? "calm") as NState;
  const [scene] = useState(() => {
    applyScene(params);
    setEffectsEnabled(params.get("fx") === "1", false);
    const os = params.get("os");
    const dbg = params.get("dbg");
    const wp = params.get("wp");
    const kind = wp === "ok" || wp === "pause" || wp === "bad" || wp === "none" || wp === "revoked" ? wp : undefined;
    if (params.get("tab") === "history") fakeHistory(state);
    const rc = reachKindOf(params.get("rc"));
    const made = nodePageData(state, { long: params.get("long") === "1", wg: params.get("wg") === "1", crash: params.get("crash") === "1", os: os === "ok" || os === "upd" || os === "boot" ? os : undefined, dbg: dbg === "rec" || dbg === "done" ? dbg : undefined, wp: kind, rc, ru: ruKindOf(params.get("ru")), cn: nowKindOf(params.get("cn")) });
    // "Check now": the round is scheduled, and the cells do not change (the card keeps looking until the panel gives up waiting)
    (health as unknown as Record<string, unknown>).runChecksNow = async () => ({ scheduled: 3, skipped: 0, countryNow: params.get("cn") === "early" ? nowRoundOf("early", Math.floor(Date.now() / 1000))[0] : nowRoundOf("running", Math.floor(Date.now() / 1000))[0] });
    const wo = params.get("wo");
    if (wo === "yes" || wo === "no" || wo === "diff" || wo === "long") withExit(made.qc, wo);
    // mr=1: the node is a subscription mirror
    made.qc.setQueryData(mirrorsQuery.queryKey, runningMirrors(params.get("mr") === "1" ? 1 : 0));
    // the Ways in tab: the scene's relays, checks and ports (w=1 and the switches of dev-kit-node-ways.tsx)
    if (params.get("w")) made.data = seedWays(made.qc, made.data as never, waysSceneOf(params), (made.data.node as { status: NodeStatus }).status) as never;
    // no WARP yet: the registration the scene plays takes nine seconds (four steps), then the account is there
    if (kind === "none") {
      (warpApi as unknown as Record<string, unknown>).registerWarp = async () => {
        await new Promise((r) => setTimeout(r, 9000));
        made.qc.setQueryData(warpQuery("nod_de1").queryKey, warpOf("ok") as never);
        return {};
      };
    }
    // "Check now" of the sites card: the panel answers that the node was asked, and the check is running
    if (rc) (warpApi as unknown as Record<string, unknown>).getWarp = async () => warpOf(kind ?? "ok", "running");
    // the Checks tab (tab=checks&cq=<kind>): the panel's answers for it (dev-kit-checks.ts); a node in Russia is msk1, one without IPv6 says so
    const cq = checkKindOf(params.get("cq")) ?? "now";
    installChecks(cq);
    // the databases name another country than the node is declared in (every scene but the quiet ones): the alert is open, "This is normal" closes it
    if (cq !== "ok" && cq !== "fleet" && cq !== "ru") {
      made.qc.setQueryData(alertsQuery.queryKey, { nowUnix: NOW, active: [alertOf({ kind: AlertKind.IP_COUNTRY_MISMATCH, subject: "v4", titleKey: "health.alert.ip_country_mismatch.title", params: { family: "IPv4" } })], history: [] } as never);
      (health as unknown as Record<string, unknown>).dismissAlert = async () => ({ alert: {} });
    }
    if (cq === "ru") Object.assign(made.data.node, { id: "nod_msk1", name: "msk1", countryCode: "RU", location: "Moscow", address: "203.0.113.21" });
    if (cq === "noip") Object.assign(made.data.node, { ipv6: { entry: "", entrySupported: false, unavailableReason: "no_ipv6", addresses: [], src: "" } });
    // the node resolver (tab=exit&rsv=<kind>): the card's states; a switch turned in the scene stays turned
    const rsv = cardKindOf(params.get("rsv"));
    if (rsv) {
      const { on, r } = cards[rsv];
      const old = rsv === "old" || rsv === "old-on";
      const ru = rsv === "ru" || rsv === "old";
      if (ru) Object.assign(made.data.node, { id: "nod_msk1", name: "msk1", countryCode: "RU", location: "Moscow", address: "203.0.113.21" });
      Object.assign(made.data.node, { nodeResolverEnabled: on, nodeResolverSupported: !old, resolver: r, agentVersion: old ? "0.1.71" : "0.1.86" });
      const id = (made.data.node as { id: string }).id;
      made.qc.setQueryData(nodeQuery(id).queryKey, made.data as never);
      const doctor = made.qc.getQueryData(doctorQuery("nod_de1").queryKey);
      made.qc.setQueryData(doctorQuery(id).queryKey, doctor && { ...doctor, nodes: doctor.nodes.map((n) => ({ ...n, nodeId: id })) });
      for (const q of [warpQuery, nodeAlertsQuery]) made.qc.setQueryData<unknown>(q(id).queryKey, made.qc.getQueryData(q("nod_de1").queryKey));
      made.qc.setQueryData(dnsPresetsQuery.queryKey, (d) => d && { ...d, resolverReadiness: readiness as never, presets: [{ id: "dns_builtin_node", name: "Mistgate resolver", servers: [], split: [], userCount: rsv === "unused" ? 0 : 3 } as never, ...d.presets] });
      installUpdateNode(params.get("refuse") === "1", () => ru, () => {});
    }
    // the decoy site card: its library, and the state of the node it opens with
    const decoy = decoyScene(params.get("ds") ?? "");
    const library = installLibrary();
    made.qc.setQueryData(sitesQuery.queryKey, (decoy.empty ? { ...library, sites: [] } : library) as never);
    Object.assign(made.data.node, decoy.node, state === "edge" ? { decoyOwnAvailable: false } : {});
    cardDemo.current = decoy.demo;
    // "Measure the channel" (sv=ch&cm=<state>): the window and the run in the state a click would bring it to
    const cm = channelStateOf(params.get("cm"));
    channelDemo.current = undefined;
    if (cm) {
      const sc = channelScene(cm);
      if (sc.configured) Object.assign(made.data.node, { bandwidthMbps: sc.configured });
    }
    // "Sites near the node" (tab=profiles&sni=<state>): the card in the state the panel's answer (or a click) leaves it in
    const sn = sniStateOf(params.get("sni"));
    sniDemo.current = undefined;
    if (sn) sniScene(sn, made.data.inbounds as never);
    return made;
  });
  return (
    <QueryClientProvider client={scene.qc}>
      <ToastProvider>
        <AddNodeProvider>
          <SceneKeep>
            <ShellLayout current="nodes" fab={<ChatButton onClick={() => {}} running={false} unread={0} />}>
              <SceneNode data={scene.data as never} />
            </ShellLayout>
          </SceneKeep>
        </AddNodeProvider>
      </ToastProvider>
    </QueryClientProvider>
  );
}

const frames: { id: string; state: NState; tab: string; title: string; w: number; h: number; /** More of the frame own params (?sv=, ?os=, ...). */ q?: string }[] = [
  { id: "node-overview-calm", state: "calm", tab: "overview", title: "Overview: load low, no alerts", w: 1440, h: 1700 },
  { id: "node-overview-alerts", state: "alerts", tab: "overview", title: "Overview: three alerts, one of them failing a check", w: 1440, h: 1800 },
  { id: "node-overview-many", state: "many", tab: "overview", title: "Overview: six alerts fold into 'show more', load high", w: 1440, h: 1900 },
  { id: "node-overview-limit", state: "limit", tab: "overview", title: "Overview: load at the limit, the meters turn red", w: 1440, h: 1800 },
  { id: "node-overview-down", state: "down", tab: "overview", title: "Overview: the node is silent, the last readings are dimmed", w: 1440, h: 1700 },
  { id: "node-overview-new", state: "new", tab: "overview", title: "Overview: a node just added, no history yet", w: 1440, h: 1500 },
  { id: "node-overview-retired", state: "retired", tab: "overview", title: "Overview: a retired node", w: 1440, h: 1200 },
  { id: "node-overview-viewer", state: "viewer", tab: "overview", title: "Overview: a read-only role, no fix buttons", w: 1440, h: 1800 },
  { id: "node-overview-via", state: "via", tab: "overview", title: "Overview: the agent reaches the panel through msk1", w: 1440, h: 1800 },
  { id: "node-overview-edge", state: "edge", tab: "overview", title: "Overview: the Cloudflare edition, no checks, no load hours", w: 1440, h: 1500 },
  { id: "node-profiles-calm", state: "calm", tab: "profiles", title: "Profiles: three servers running, a day of checks each", w: 1440, h: 1100 },
  { id: "node-profiles-many", state: "many", tab: "profiles", title: "Profiles: one did not start (the port is taken), its fix and the error", w: 1440, h: 1300 },
  { id: "node-profiles-wg", state: "calm", tab: "profiles", q: "wg=1", title: "Profiles: plain WireGuard under its own name, it did not start", w: 1440, h: 1200 },
  { id: "node-profiles-crash", state: "calm", tab: "profiles", q: "crash=1", title: "Profiles: the agent crashed on two of them, and TrustTunnel runs without HTTP/3", w: 1440, h: 1400 },
  { id: "node-profiles-crash-phone", state: "calm", tab: "profiles", q: "crash=1", title: "The same on a phone, 400 wide", w: 400, h: 2300 },
  { id: "node-profiles-down", state: "down", tab: "profiles", title: "Profiles: the node is silent, the day of checks is dimmed", w: 1440, h: 1100 },
  { id: "node-profiles-new", state: "new", tab: "profiles", title: "Profiles: none on the node yet", w: 1440, h: 700 },
  { id: "node-profiles-viewer", state: "viewer", tab: "profiles", title: "Profiles: a read-only role, no buttons", w: 1440, h: 1100 },
  ...sniStates.map((sni) => ({ id: `node-profiles-sni-${sni}`, state: (sni === "offline" ? "down" : "calm") as NState, tab: "profiles", q: `sni=${sni}`, title: `Profiles: sites near the node, ${sni}`, w: 1440, h: 1500 })),
  ...(["apply", "apply-pick", "apply-same", "apply-old", "edit", "edit-own"] as const).flatMap((sni) => [
    { id: `node-profiles-sni-${sni}-phone`, state: "calm" as NState, tab: "profiles", q: `sni=${sni}`, title: `Profiles: sites near the node, ${sni}, on a phone, 400 wide`, w: 400, h: 1500 },
  ]),
  { id: "node-profiles-sni-viewer", state: "viewer", tab: "profiles", q: "sni=result", title: "Profiles: sites near the node, a read-only role has no card", w: 1440, h: 1100 },
  { id: "node-profiles-sni-edge", state: "edge", tab: "profiles", q: "sni=result", title: "Profiles: sites near the node, the Cloudflare edition has no card", w: 1440, h: 1100 },
  { id: "node-profiles-sni-phone", state: "calm", tab: "profiles", q: "sni=result", title: "Profiles: sites near the node on a phone, 400 wide", w: 400, h: 2600 },
  { id: "node-profiles-sni-phone-warn", state: "calm", tab: "profiles", q: "sni=warn", title: "Profiles: the warning before a scan on a phone, 400 wide", w: 400, h: 1700 },
  { id: "node-profiles-1100", state: "calm", tab: "profiles", title: "Profiles at 1100 wide: the cells take a row of their own", w: 1100, h: 1300 },
  { id: "node-profiles-phone", state: "calm", tab: "profiles", title: "Profiles on a phone, 400 wide", w: 400, h: 1900 },
  { id: "node-doctor-calm", state: "calm", tab: "doctor", title: "Doctor: the node is healthy, one warning accepted as normal", w: 1440, h: 1500 },
  { id: "node-doctor-alerts", state: "alerts", tab: "doctor", title: "Doctor: two checks need attention", w: 1440, h: 1700 },
  { id: "node-doctor-limit", state: "limit", tab: "doctor", title: "Doctor: a check failed, the card is red", w: 1440, h: 1700 },
  { id: "node-doctor-new", state: "new", tab: "doctor", title: "Doctor: the node has no report yet", w: 1440, h: 800 },
  { id: "node-doctor-down", state: "down", tab: "doctor", title: "Doctor: the node does not answer, the last report", w: 1440, h: 1500 },
  { id: "node-doctor-viewer", state: "viewer", tab: "doctor", title: "Doctor: a read-only role, no buttons", w: 1440, h: 1700 },
  { id: "node-doctor-phone", state: "alerts", tab: "doctor", title: "Doctor on a phone, 400 wide", w: 400, h: 2600 },
  { id: "node-server-node", state: "calm", tab: "server", title: "Server: the node", w: 1440, h: 1000 },
  { id: "node-server-ch", state: "calm", tab: "server", q: "sv=ch", title: "Server: bandwidth", w: 1440, h: 700 },
  ...channelStates.map((cm) => ({ id: `node-server-ch-${cm}`, state: "calm" as NState, tab: "server", q: `sv=ch&cm=${cm}`, title: `Server: measure the channel, ${cm}`, w: 1440, h: 900 })),
  { id: "node-server-ag", state: "calm", tab: "server", q: "sv=ag", title: "Server: the agent and the link", w: 1440, h: 900 },
  { id: "node-server-eng", state: "calm", tab: "server", q: "sv=sys", title: "Server: the system, the host and the engines with their versions", w: 1440, h: 1200 },
  { id: "node-server-eng-phone", state: "calm", tab: "server", q: "sv=sys", title: "The same on a phone, 390 wide", w: 390, h: 1900 },
  { id: "node-server-eng-new", state: "new", tab: "server", q: "sv=sys", title: "Engines: AmneziaWG has not run on a new node", w: 1440, h: 1200 },
  { id: "node-server-eng-old", state: "down", tab: "server", q: "sv=sys", title: "Engines: an old node that has not said the number of its Mist", w: 1440, h: 1200 },
  { id: "node-server-ssh", state: "calm", tab: "server", q: "sv=ssh", title: "Server: SSH access and the keys on the server", w: 1440, h: 1400 },
  { id: "node-server-site", state: "calm", tab: "server", q: "sv=site", title: "Server: the decoy site, the built-in page applied", w: 1440, h: 900 },
  { id: "node-server-site-panel", state: "calm", tab: "server", q: "sv=site&ds=panel", title: "Server: the decoy site, the panel's site applied", w: 1440, h: 900 },
  { id: "node-server-site-own", state: "calm", tab: "server", q: "sv=site&ds=own", title: "Server: the decoy site, a site of the library applied", w: 1440, h: 1500 },
  { id: "node-server-site-pick", state: "calm", tab: "server", q: "sv=site&ds=pick", title: "Server: a site of the library chosen, not applied yet", w: 1440, h: 1500 },
  { id: "node-server-site-warn", state: "calm", tab: "server", q: "sv=site&ds=warn", title: "Server: the dry run warns (nodes of different domains, notes of the site)", w: 1440, h: 1700 },
  { id: "node-server-site-none", state: "calm", tab: "server", q: "sv=site&ds=none", title: "Server: own site, none chosen yet", w: 1440, h: 1500 },
  { id: "node-server-site-empty", state: "calm", tab: "server", q: "sv=site&ds=empty", title: "Server: own site, the library has no ready site", w: 1440, h: 900 },
  { id: "node-server-site-pending", state: "calm", tab: "server", q: "sv=site&ds=pending", title: "Server: the site is on its way to the node", w: 1440, h: 1500 },
  { id: "node-server-site-offline", state: "calm", tab: "server", q: "sv=site&ds=offline", title: "Server: the node is offline, it gets the site when it is back", w: 1440, h: 1500 },
  { id: "node-server-site-failed", state: "calm", tab: "server", q: "sv=site&ds=failed", title: "Server: the last delivery failed", w: 1440, h: 1500 },
  { id: "node-server-site-old", state: "calm", tab: "server", q: "sv=site&ds=old", title: "Server: the agent is too old for decoy sites", w: 1440, h: 1500 },
  { id: "node-server-site-viewer", state: "viewer", tab: "server", q: "sv=site&ds=own", title: "Server: the decoy site, a read-only role", w: 1440, h: 1500 },
  { id: "node-server-site-edge", state: "edge", tab: "server", q: "sv=site", title: "Server: the decoy site in the Cloudflare edition, no own site", w: 1440, h: 900 },
  { id: "node-server-site-phone", state: "calm", tab: "server", q: "sv=site&ds=own", title: "Server: the decoy site on a phone, 400 wide", w: 400, h: 2000 },
  { id: "node-server-awg", state: "calm", tab: "server", q: "sv=awg", title: "Server: the AmneziaWG backend", w: 1440, h: 800 },
  { id: "node-server-sys-ok", state: "calm", tab: "server", q: "sv=sys&os=ok", title: "Server: the system is up to date, and the host", w: 1440, h: 1200 },
  { id: "node-server-sys-upd", state: "alerts", tab: "server", q: "sv=sys&os=upd", title: "Server: updates wait", w: 1440, h: 1200 },
  { id: "node-server-sys-boot", state: "many", tab: "server", q: "sv=sys&os=boot", title: "Server: a reboot is due", w: 1440, h: 1200 },
  { id: "node-server-dbg", state: "calm", tab: "server", q: "sv=dbg", title: "Server: the debug recording, idle", w: 1440, h: 800 },
  { id: "node-server-dbg-rec", state: "calm", tab: "server", q: "sv=dbg&dbg=rec", title: "Server: the debug recording runs", w: 1440, h: 700 },
  { id: "node-server-del", state: "calm", tab: "server", q: "sv=del", title: "Server: retiring the node", w: 1440, h: 500 },
  { id: "node-server-retired", state: "retired", tab: "server", q: "sv=ssh", title: "Server: a retired node keeps four sections", w: 1440, h: 800 },
  { id: "node-server-viewer", state: "viewer", tab: "server", title: "Server: a read-only role", w: 1440, h: 1000 },
  { id: "node-server-edge", state: "edge", tab: "server", q: "sv=sys", title: "Server: the Cloudflare edition has no system card", w: 1440, h: 700 },
  { id: "node-server-phone", state: "calm", tab: "server", title: "Server on a phone, 400 wide", w: 400, h: 2000 },
  { id: "node-server-phone-ssh", state: "calm", tab: "server", q: "sv=ssh", title: "Server: SSH access on a phone, 400 wide", w: 400, h: 2400 },
  { id: "node-exit-ok", state: "calm", tab: "exit", q: "wp=ok", title: "Exit: WARP works, three rows, the traffic and the DNS cards", w: 1440, h: 1500 },
  { id: "node-exit-pause", state: "calm", tab: "exit", q: "wp=pause", title: "Exit: WARP is paused", w: 1440, h: 1500 },
  { id: "node-exit-bad", state: "alerts", tab: "exit", q: "wp=bad", title: "Exit: WARP does not answer, the tunnel is down", w: 1440, h: 1600 },
  { id: "node-exit-revoked", state: "calm", tab: "exit", q: "wp=revoked", title: "Exit: Cloudflare revoked the account, Register again leads", w: 1440, h: 1600 },
  { id: "node-exit-dead", state: "down", tab: "exit", q: "wp=ok", title: "Exit: the node is silent, WARP is unknown", w: 1440, h: 1500 },
  { id: "node-exit-none", state: "calm", tab: "exit", q: "wp=none", title: "Exit: no WARP yet (Enable WARP plays the registration, nine seconds)", w: 1440, h: 1300 },
  { id: "node-exit-viewer", state: "viewer", tab: "exit", q: "wp=ok", title: "Exit: a read-only role", w: 1440, h: 1500 },
  { id: "node-exit-reach-mixed", state: "calm", tab: "exit", q: "wp=ok&rc=mixed", title: "Exit, the sites: a block page, a bare 403 (an error, not a block), no answer", w: 1440, h: 1600 },
  { id: "node-exit-reach-running", state: "calm", tab: "exit", q: "wp=ok&rc=running", title: "Exit, the sites, Check now: the node is opening the sites, the list stays as it was", w: 1440, h: 1600 },
  { id: "node-exit-reach-early", state: "calm", tab: "exit", q: "wp=ok&rc=early", title: "Exit, the sites, Check now: pressed too early, the next one in 2 min", w: 1440, h: 1500 },
  { id: "node-exit-reach-busy", state: "calm", tab: "exit", q: "wp=ok&rc=busy", title: "Exit, the sites, Check now: the node was busy with a check of its own", w: 1440, h: 1500 },
  { id: "node-exit-reach-silent", state: "calm", tab: "exit", q: "wp=ok&rc=silent", title: "Exit, the sites, Check now: the node could not be asked", w: 1440, h: 1500 },
  { id: "node-exit-reach-running-phone", state: "calm", tab: "exit", q: "wp=ok&rc=running", title: "Exit, the sites, Check now: the node is opening the sites, on a phone, 400 wide", w: 400, h: 3400 },
  { id: "node-exit-reach-wait", state: "calm", tab: "exit", q: "wp=ok&rc=wait", title: "Exit, the sites: the tunnel is up, the first answer is on its way", w: 1440, h: 1500 },
  { id: "node-exit-reach-nodata", state: "alerts", tab: "exit", q: "wp=bad", title: "Exit, the sites: the tunnel is down, nothing to show", w: 1440, h: 1600 },
  { id: "node-exit-reach-old", state: "calm", tab: "exit", q: "wp=ok&rc=old", title: "Exit, the sites: the node's agent has no such check", w: 1440, h: 1500 },
  { id: "node-exit-reach-off", state: "calm", tab: "exit", q: "wp=ok&rc=off", title: "Exit, the sites: the check is off (the list is empty)", w: 1440, h: 1500 },
  { id: "node-exit-reach-stale", state: "calm", tab: "exit", q: "wp=ok&rc=stale", title: "Exit, the sites: the result is hours old", w: 1440, h: 1500 },
  { id: "node-exit-reach-pause", state: "calm", tab: "exit", q: "wp=pause&rc=mixed", title: "Exit, the sites: WARP is paused, the last result is dimmed", w: 1440, h: 1500 },
  { id: "node-exit-reach-dead", state: "down", tab: "exit", q: "wp=ok&rc=mixed", title: "Exit, the sites: the node is silent, the last result is dimmed", w: 1440, h: 1500 },
  { id: "node-exit-reach-phone", state: "calm", tab: "exit", q: "wp=ok&rc=mixed", title: "Exit, the sites, on a phone, 400 wide", w: 400, h: 3600 },
  { id: "node-exit-1100", state: "calm", tab: "exit", q: "wp=ok", title: "Exit at 1100 wide: one column", w: 1100, h: 1900 },
  { id: "node-exit-phone", state: "calm", tab: "exit", q: "wp=ok", title: "Exit on a phone, 400 wide", w: 400, h: 3000 },
  { id: "node-history-events", state: "calm", tab: "history", title: "History: the week at a glance and the timeline of events", w: 1440, h: 1200 },
  { id: "node-history-down", state: "down", tab: "history", title: "History: the node is down, the last cell is red", w: 1440, h: 1200 },
  { id: "node-history-new", state: "new", tab: "history", title: "History: a node added today, one event", w: 1440, h: 700 },
  { id: "node-history-journal", state: "calm", tab: "history", q: "view=journal", title: "History: the journal of warnings and errors", w: 1440, h: 800 },
  { id: "node-history-logs", state: "calm", tab: "history", q: "view=logs", title: "History: the log of the agent, a line comes every second", w: 1440, h: 900 },
  { id: "node-history-phone", state: "calm", tab: "history", title: "History on a phone, 400 wide", w: 400, h: 2000 },
  { id: "node-history-logs-phone", state: "calm", tab: "history", q: "view=logs", title: "History: the log on a phone, 400 wide", w: 400, h: 900 },
  { id: "node-overview-1100", state: "alerts", tab: "overview", title: "Overview at 1100 wide: one column", w: 1100, h: 2600 },
  { id: "node-overview-phone", state: "alerts", tab: "overview", title: "Overview on a phone, 400 wide", w: 400, h: 3400 },
];

// the last row of the checks card, from Russia, in each state of its own; the long data of live networks, on a phone and with the node silent
const ruTitles: Record<RuKind, string> = {
  ok: "reachable, four networks",
  partial: "not visible from all networks: the breakdown under the row",
  tcp: "TCP blocked, ICMP passes",
  bad: "unreachable",
  listed: "in a block list, not checked live",
  unknown: "no data: too few probes answered",
  none: "not checked yet (the column has other nodes)",
  probe: "the networks, the probe node, the registry, when",
  points: "own probes: one reaches, one has no clear answer",
  conflict: "the sources disagree",
  old: "a result three days old",
  long: "live data: twelve networks, long names, four ports, three own probes",
};
frames.push(...ruKinds.map((k) => ({ id: `node-overview-ru-${k}`, state: "calm" as NState, tab: "overview", title: `Overview, from Russia: ${ruTitles[k]}`, w: 1440, h: 2000, q: `ru=${k}` })));
// "Check now" has the country check run out of turn: the radar only while it runs, the lines under "From Russia" for every state of the round
const nowTitles: Record<NowKind, string> = {
  running: "the round runs: the radar, what is asked and what is not, Globalping's tests",
  done: "the round has ended: what was rechecked, the own probes' job waits, when the next one may be asked",
  early: "pressed too early: every source skipped, the next recheck in 7 min",
  nobudget: "Globalping is skipped (too few tests left after the planned rounds), the others went on",
  failed: "two sources did not work, one is on hold, the probes are silent",
  off: "nothing could be asked: why, source by source, and no time of a round",
  partial: "one source is still running, two have answered",
};
frames.push(...nowKinds.map((k) => ({ id: `node-overview-now-${k}`, state: "calm" as NState, tab: "overview", title: `Overview, Check now: ${nowTitles[k]}`, w: 1440, h: 2000, q: `ru=ok&cn=${k}&fx=1` })));
frames.push(
  { id: "node-overview-now-running-phone", state: "calm", tab: "overview", title: "Overview, Check now: the round runs, on a phone, 400 wide", w: 400, h: 3400, q: "ru=ok&cn=running&fx=1" },
  { id: "node-overview-now-failed-phone", state: "calm", tab: "overview", title: "Overview, Check now: sources that failed, on a phone, 400 wide", w: 400, h: 3400, q: "ru=ok&cn=failed" },
  { id: "node-overview-now-down", state: "down", tab: "overview", title: "Overview, Check now: the node is silent, the sources say so", w: 1440, h: 1800, q: "ru=ok&cn=off" },
);
frames.push(
  { id: "node-overview-ru-down", state: "down", tab: "overview", title: "Overview, from Russia: the node is silent", w: 1440, h: 1800, q: "ru=ok" },
  { id: "node-overview-ru-long-phone", state: "calm", tab: "overview", title: "Overview, from Russia: the long data on a phone, 400 wide", w: 400, h: 3600, q: "ru=long" },
  { id: "node-overview-ru-points-phone", state: "calm", tab: "overview", title: "Overview, from Russia: own probes on a phone, 400 wide", w: 400, h: 3400, q: "ru=points" },
);
const resolverTitles: Record<CardKind, string> = {
  off: "off",
  standby: "off, but a subscription may carry its address",
  on: "on, it answers",
  servers: "on, through the node's own servers",
  unused: "on, the preset is not chosen for anyone",
  first: "on, the first check still runs",
  down: "on, does not answer",
  "down-off": "off, and the forwarding does not answer",
  awg: "trouble in AmneziaWG tunnels",
  fallback: "the fallback path",
  unknown: "no fresh report",
  old: "an old agent",
  "old-on": "an old agent that already runs it",
  ru: "a node in Russia: the switch asks first",
  none: "on, a panel that does not send the state",
  "none-off": "off, a panel that does not send the state",
};
for (const wo of ["yes", "no", "diff", "long"]) {
  const title = `WARP comes out in ${wo === "yes" ? "the node's country" : wo === "no" ? "a country nobody named" : wo === "long" ? "a country with a long name" : "another country"}`;
  for (const tab of ["exit", "doctor"]) for (const w of [1440, 400]) frames.push({ id: `node-${tab}-wo-${wo}${w === 400 ? "-phone" : ""}`, state: "calm", tab, title: `${title}, ${tab}`, w, h: 1700, q: `wp=ok&wo=${wo}` });
}
frames.push(...cardKinds.map((k) => ({ id: `node-exit-rsv-${k}`, state: "calm" as NState, tab: "exit", title: `Exit, the resolver: ${resolverTitles[k]}`, w: 1440, h: 1300, q: `wp=none&rsv=${k}` })));
frames.push(
  { id: "node-exit-rsv-viewer", state: "viewer", tab: "exit", title: "Exit, the resolver: an observer", w: 1440, h: 1300, q: "wp=none&rsv=off" },
  { id: "node-exit-rsv-phone", state: "calm", tab: "exit", title: "Exit, the resolver on a phone, 390 wide", w: 390, h: 2600, q: "wp=none&rsv=on" },
  { id: "node-exit-rsv-fa", state: "calm", tab: "exit", title: "Exit, the resolver right to left (fa)", w: 1440, h: 1300, q: "wp=none&rsv=on&lang=fa" },
);
const checkTitles: Record<string, string> = {
  now: "Checks as the panel serves them today: the country and the sites are not built, the port is partly cut, losses in Russia (two remarks)",
  full: "Checks with everything built: the databases disagree on the country (three remarks)",
  ok: "Checks, every answer good (no remarks)",
  never: "Checks that have never run",
  queued: "Checks queued",
  running: "Checks running, with progress",
  partial: "Checks done partly",
  stale: "Checks out of date",
  error: "Checks with errors (the control did not pass, no network)",
  unsupported: "Checks: the agent is too old",
  retry: "Checks: asked too early, the next in 9 minutes",
  dc: "Checks: only data centres answered",
};
const checkFrames = (kinds: CheckKind[]) => kinds.map((k) => ({ id: `node-checks-${k}`, state: "calm" as NState, tab: "checks", title: `Checks: ${checkTitles[k] ?? k}`, w: 1440, h: 1500, q: `cq=${k}${k === "never" || k === "retry" ? "&ck=port" : ""}` }));
frames.push(...checkFrames(["now", "full", "ok", "never", "queued", "running", "partial", "stale", "error", "unsupported", "retry", "dc"]));
frames.push(
  { id: "node-checks-port-ok", state: "calm", tab: "checks", title: "Checks: the port from Russia, the strip, the sites table", w: 1440, h: 1700, q: "cq=ok&ck=port" },
  { id: "node-checks-country", state: "calm", tab: "checks", title: "Checks: the country of the address, the databases disagree", w: 1440, h: 1500, q: "cq=full&ck=country" },
  { id: "node-checks-sites", state: "calm", tab: "checks", title: "Checks: the sites that open", w: 1440, h: 1500, q: "cq=full&ck=sites" },
  { id: "node-checks-speed", state: "calm", tab: "checks", title: "Checks: the speed, not built yet", w: 1440, h: 1300, q: "cq=now&ck=speed" },
  { id: "node-checks-loss", state: "calm", tab: "checks", title: "Checks: latency and loss, every group", w: 1440, h: 1500, q: "cq=now&ck=loss" },
  { id: "node-checks-ru", state: "calm", tab: "checks", title: "Checks of a node in Russia: what is cut on the way out", w: 1440, h: 1700, q: "cq=ru" },
  { id: "node-checks-ipv6", state: "calm", tab: "checks", title: "Checks: IPv6 of a node that has none", w: 1440, h: 1300, q: "cq=noip&ip=6" },
  { id: "node-checks-offline", state: "down", tab: "checks", title: "Checks: the node is offline", w: 1440, h: 1500, q: "cq=now" },
  { id: "node-checks-viewer", state: "viewer", tab: "checks", title: "Checks: an observer, no Check button", w: 1440, h: 1500, q: "cq=full&ck=country" },
  { id: "node-checks-phone", state: "calm", tab: "checks", title: "Checks on a phone, 390 wide", w: 390, h: 2600, q: "cq=now" },
  { id: "node-checks-phone-port", state: "calm", tab: "checks", title: "Checks, the port, on a phone, 390 wide", w: 390, h: 2800, q: "cq=ok&ck=port" },
  { id: "node-checks-fa", state: "calm", tab: "checks", title: "Checks right to left (fa)", w: 1440, h: 1500, q: "cq=now&lang=fa" },
);
frames.push(...waysFrames.map((f) => ({ id: f.id, state: (f.state ?? "calm") as NState, tab: "ways", title: f.title, w: f.w, h: f.h, q: f.q })));

export function NodePageKit() {
  // the frames read the theme and the language when they load: a change at the top reloads them
  const key = `${useTheme()}-${useLang()}`;
  const path = location.pathname;
  const only = new URLSearchParams(location.search).get("tab");
  return (
    <div className="flex flex-col gap-8">
      <div className="flex items-center gap-3">
        <PageTitle>Node page</PageTitle>
        <div className="flex-1" />
        <LangToggle />
        <ThemeToggle />
      </div>
      {frames
        .filter((f) => !only || f.tab === only)
        .map((f) => (
          <Shot key={f.id} id={f.id} title={`${f.title} · ${f.w} px`}>
            <div className="max-w-full overflow-x-auto rounded-card border border-line">
              {/* the frame is this same app (a made-up page of it), so a sandbox would only break it */}
              {/* oxlint-disable-next-line react/iframe-missing-sandbox */}
              <iframe key={key} title={f.title} src={`${path}?only=nodepage-frame&tab=${f.tab}&state=${f.state}${f.q ? `&${f.q}` : ""}`} width={f.w} height={f.h} className="block max-w-none border-0" />
            </div>
          </Shot>
        ))}
    </div>
  );
}
