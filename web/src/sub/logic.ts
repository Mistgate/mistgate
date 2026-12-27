import { dict, isLang, localeOf, ltr, type Dict } from "./i18n";
import type { AddPane } from "./state";
import type {
  WgKey,
  AmneziaData,
  Announcement,
  AppEntry,
  AwgConfig,
  AwgDevice,
  AwgProfile,
  CheckService,
  Device,
  DnsInfo,
  DnsPreset,
  FaqGroup,
  FaqItem,
  Kind,
  Lang,
  LinkDns,
  LinkMode,
  LoadLevel,
  MgData,
  MinClient,
  Platform,
  Release,
  ReleaseChange,
  ServerChecks,
  ServerConn,
  ServerDns,
  ServerEntry,
  ServerLink,
  ServerLoad,
  ServerPick,
  Status,
  Theme,
  Qr,
  TgInfo,
  TrustTunnelLink,
} from "./types";

// Pure functions of the page data: normalisation, platform detection, the numbers in the status card, the server cards.
// No DOM here.

export const platformOrder: Platform[] = ["ios", "android", "windows", "macos", "linux"];
const kindOrder: Kind[] = ["happ", "amnezia"];
const statuses: Status[] = ["active", "expired", "limited", "disabled"];
const levels: LoadLevel[] = ["low", "medium", "high"];
const deviceKinds: Device["kind"][] = ["link", "shared", "key", "telegram", "trusttunnel"];
const linkModes: LinkMode[] = ["track", "enforce", "strict"];
const resets = ["none", "day", "week", "month", "rolling_month"] as const;
const day = 86400;

/** "Soon" and "nearly used up": the page's own thresholds (the server sends none). */
export const soonDays = 7;
export const lowTraffic = 90;

// --- reading mg-data ---------------------------------------------------------------------------------------

const str = (v: unknown, d = "") => (typeof v === "string" ? v : d);
const num = (v: unknown) => (typeof v === "number" && Number.isFinite(v) && v > 0 ? v : 0);
const rec = (v: unknown): Record<string, unknown> => (v && typeof v === "object" ? (v as Record<string, unknown>) : {});
const list = (v: unknown): Record<string, unknown>[] => (Array.isArray(v) ? v.map(rec) : []);
const strs = (v: unknown): string[] => (Array.isArray(v) ? v.map((x) => str(x)).filter(Boolean) : []);

/**
 * A code the server drew, checked before it is drawn: a QR side (21 to 177, 4 v + 17), the bits as base64 of exactly the bytes
 * n * n bits take, a window that fits inside. Anything else is no code (null), never a half-drawn one.
 */
export function qrOf(raw: unknown): Qr | null {
  const x = rec(raw);
  const n = x.n;
  const bits = str(x.bits);
  if (typeof n !== "number" || !Number.isInteger(n) || n < 21 || n > 177 || (n - 17) % 4 !== 0) return null;
  if (!/^[A-Za-z0-9+/]*={0,2}$/.test(bits) || bits.length !== 4 * Math.ceil(Math.ceil((n * n) / 8) / 3)) return null;
  const window = typeof x.window === "number" && Number.isFinite(x.window) && x.window > 0 && x.window <= n / 2 ? x.window : 0;
  return { n, bits, window };
}

const minClients = (v: unknown): MinClient[] => list(v).map((m) => ({ client: str(m.client), app: str(m.app), min: str(m.min) })).filter((m) => m.app !== "");

/** An AmneziaWG device as the page data and the endpoints describe it; a missing field gets a safe default. */
export function awgDevice(raw: unknown): AwgDevice {
  const d = rec(raw);
  return {
    id: str(d.id),
    platform: str(d.platform),
    label: str(d.label),
    profile_id: str(d.profile_id),
    profile_name: str(d.profile_name),
    version: str(d.version) === "2.0" ? "2.0" : "3.1",
    address: str(d.address),
    last_handshake_unix: num(d.last_handshake_unix),
    online: d.online === true,
    stale: d.stale === true,
    stale_reason: d.stale_reason === "dns" || d.stale_reason === "routes" ? d.stale_reason : "profile",
    route: d.route === "ru-direct" ? "ru-direct" : "",
    min_clients: minClients(d.min_clients),
  };
}

/** One config answered by the endpoints; the strings are used as text only. The server's public name is `label` (country + place); the panel's node name is never read. */
export function awgConfig(raw: unknown): AwgConfig {
  const c = rec(raw);
  return {
    node_id: str(c.node_id),
    via_node_id: str(c.via_node_id),
    via_country: str(c.via_node_id) ? str(c.via_country).trim().toUpperCase() : "",
    ipv6: c.ipv6 === true,
    label: str(c.label),
    country_code: str(c.country_code),
    version: str(c.version),
    conf: str(c.conf),
    vpn_key: str(c.vpn_key),
    filename: str(c.filename),
    stale: c.stale === true,
    warnings: strs(c.warnings),
    min_clients: minClients(c.min_clients),
    qr: qrOf(c.qr),
  };
}

const awgProfile = (p: Record<string, unknown>): AwgProfile => ({
  id: str(p.id),
  name: str(p.name),
  version: str(p.version),
  egress: p.egress === "warp" ? "warp" : "direct",
  countries: strs(p.countries),
});

export const isHex = (v: string) => /^#[0-9a-f]{6}$/i.test(v);

const conn = (c: Record<string, unknown>): ServerConn => ({
  way: c.way === "key" ? "key" : "link",
  exit: c.exit === "warp" ? "warp" : "direct",
  app_name: str(c.app_name),
  profile_id: str(c.profile_id),
  mihomo_only: c.mihomo_only === true,
  relay: c.relay === true,
  via: c.relay === true ? str(c.via).trim().toUpperCase() : "",
  ipv6: c.ipv6 === true,
  ...(str(c.host).trim() && { host: str(c.host).trim() }),
});

/** What the Telegram and the TrustTunnel links have in common; `url` is the link the page may open, checked by the caller. */
const serverLink = (x: Record<string, unknown>, url: string): ServerLink => ({
  label: str(x.label),
  node_id: str(x.node_id),
  country_code: str(x.country_code),
  place: str(x.place),
  ipv6: x.ipv6 === true,
  relay: x.relay === true,
  via: str(x.via),
  url,
  qr: qrOf(x.qr),
  ...(str(x.node_name).trim() && { node_name: str(x.node_name).trim() }),
  ...(str(x.host).trim() && { host: str(x.host).trim() }),
});

/** The DNS part of one server; null when the server has no choice. */
export function serverDns(raw: unknown): ServerDns | null {
  if (!raw || typeof raw !== "object") return null;
  const x = rec(raw);
  return { choice: str(x.choice), effective: str(x.effective), options: strs(x.options), default: str(x.default), keys_to_refresh: strs(x.keys_to_refresh) };
}

const oneOf = <T extends string>(v: unknown, all: readonly T[], d: T): T => all.find((x) => x === v) ?? d;

/**
 * What the checks say of a server (subs/page_checks.go). Only the fields the page draws are read, so nothing else the server may
 * carry (an address, a node's name) gets as far as the DOM. null when there is nothing to tell.
 */
export function serverChecks(raw: unknown): ServerChecks | null {
  if (!raw || typeof raw !== "object") return null;
  const x = rec(raw);
  const services = list(x.services).flatMap((s): CheckService[] =>
    str(s.id) ? [{ id: str(s.id), name: str(s.name) || str(s.id), state: oneOf(s.state, ["open", "partial", "closed", "unknown"], "unknown"), detail: oneOf(s.detail, ["originals_only", "captcha"], ""), text: str(s.text) }] : [],
  );
  if (services.length === 0) return null;
  const sum = rec(x.summary);
  const ru = rec(x.ru);
  const speed = rec(x.speed);
  const cc = str(x.seen_country).trim().toUpperCase();
  return {
    checked_unix: num(x.checked_unix),
    seen_country: validCc(cc) ? cc : "",
    services,
    summary: { kind: str(sum.kind), tone: oneOf(sum.tone, ["ok", "warn", "ru", "unknown"], "unknown"), text: str(sum.text), missing: strs(sum.missing) },
    ru: { state: oneOf(ru.state, ["ok", "part", "bad", "unknown"], "unknown"), text: str(ru.text) },
    speed: speed.state === "ok" && num(speed.mbit_s) > 0 ? { state: "ok", mbit_s: num(speed.mbit_s), at_unix: num(speed.at_unix) } : { state: "none", mbit_s: 0, at_unix: 0 },
  };
}

/** One element of `servers[]`, as the page data and the DNS answer carry it. */
export function serverEntry(raw: unknown): ServerEntry {
  const s = rec(raw);
  return {
    id: str(s.id),
    country_code: str(s.country_code).trim().toUpperCase(),
    place: str(s.place),
    label: str(s.label),
    app_names: strs(s.app_names),
    connections: list(s.connections).map(conn),
    online: s.online === true,
    load: levels.includes(s.load as LoadLevel) ? (s.load as LoadLevel) : null,
    dns: serverDns(s.dns),
    checks: serverChecks(s.checks),
    ...(str(s.node_name).trim() && { node_name: str(s.node_name).trim() }),
    ...(str(s.host).trim() && { host: str(s.host).trim() }),
  };
}

/** A text in the page's languages: only the strings of the languages the page has. */
function inLangs(raw: unknown): Partial<Record<Lang, string>> | undefined {
  if (!raw || typeof raw !== "object") return undefined;
  const out: Partial<Record<Lang, string>> = {};
  for (const [k, v] of Object.entries(raw)) if (isLang(k) && typeof v === "string" && v.trim()) out[k] = v;
  return Object.keys(out).length > 0 ? out : undefined;
}

const dnsPreset = (p: Record<string, unknown>): DnsPreset => {
  const out: DnsPreset = { id: str(p.id), name: str(p.name), description: str(p.description), category: str(p.category) };
  const names = inLangs(p.names);
  const descriptions = inLangs(p.descriptions);
  if (names) out.names = names;
  if (descriptions) out.descriptions = descriptions;
  return out;
};

/** The DNS of the apps that use the link, as the page data and the DNS answer carry it. */
export function linkDns(raw: unknown): LinkDns {
  const x = rec(raw);
  return { effective: str(x.effective), choice: str(x.choice), default: str(x.default), options: strs(x.options) };
}

function dnsInfo(raw: unknown): DnsInfo | null {
  if (!raw || typeof raw !== "object") return null;
  const x = rec(raw);
  return { enabled: x.enabled === true, endpoint: str(x.endpoint), refresh_hours: num(x.refresh_hours) || 12, link: linkDns(x.link) };
}

/** What the notifications endpoint answers (subs/notify_tg.go); a link is kept only when it is a t.me one. */
export function tgInfo(raw: unknown): TgInfo {
  const x = rec(raw);
  const url = str(x.url);
  return {
    bot: str(x.bot),
    limit: num(x.limit),
    chats: list(x.chats).flatMap((c) => (str(c.id) ? [{ id: str(c.id), lang: str(c.lang), muted: c.muted === true, linked_unix: num(c.linked_unix) }] : [])),
    expires_in: Math.floor(num(x.expires_in)),
    url: /^https:\/\/t\.me\//.test(url) ? url : "",
  };
}

/** The feed of the page: the owner's announcements, the release notes, the questions, the picker. Rows that miss what they are drawn from are left out. */
const announcementsOf = (raw: unknown): Announcement[] =>
  list(raw).flatMap((a) => (str(a.title).trim() ? [{ id: str(a.id), date_unix: num(a.date_unix), tag: str(a.tag), pinned: a.pinned === true, title: str(a.title).trim(), text: str(a.text).trim() }] : []));
const releasesOf = (raw: unknown): Release[] =>
  list(raw).flatMap((r) => {
    const changes = list(r.changes).flatMap((c): ReleaseChange[] => (str(c.text).trim() ? [{ kind: oneOf(c.kind, ["new", "chg", "fix"], "chg"), text: str(c.text).trim() }] : []));
    return str(r.version).trim() && changes.length > 0 ? [{ version: str(r.version).trim(), published_unix: num(r.published_unix), title: str(r.title).trim(), changes }] : [];
  });
const faqOf = (raw: unknown): FaqGroup[] =>
  list(raw).flatMap((g) => {
    const items = list(g.items).flatMap((i): FaqItem[] => (str(i.q).trim() && str(i.a).trim() ? [{ id: str(i.id) || str(i.q), q: str(i.q).trim(), a: str(i.a).trim() }] : []));
    return items.length > 0 ? [{ id: str(g.id), title: str(g.title).trim(), items }] : [];
  });
const picksOf = (raw: unknown): ServerPick[] => list(raw).flatMap((p) => (str(p.need) ? [{ need: str(p.need), node_ids: strs(p.node_ids) }] : []));

/** Turns whatever the server embedded into a complete MgData: a missing or malformed field gets a safe default. */
export function normalize(raw: unknown): MgData {
  const r = rec(raw);
  const brand = rec(r.brand);
  const parts = Array.isArray(brand.parts) ? brand.parts.map((p) => str(p)) : [];
  const u = rec(r.user);
  const o = rec(r.options);
  const acc = rec(r.access);
  const am = r.amnezia && typeof r.amnezia === "object" ? rec(r.amnezia) : null;
  const amnezia: AmneziaData | null = am
    ? {
        devices: list(am.devices).map(awgDevice).filter((x) => x.id !== ""),
        profiles: list(am.profiles).map(awgProfile).filter((p) => p.id !== ""),
        can_add: am.can_add === true,
        ru_direct: am.ru_direct === true,
        self_service: am.self_service === true,
        endpoints: str(am.endpoints),
      }
    : null;
  const tg = r.telegram && typeof r.telegram === "object" ? rec(r.telegram) : null;
  const telegram = tg
    ? {
        links: list(tg.links).flatMap((x): ServerLink[] => (/^tg:/i.test(str(x.url)) ? [serverLink(x, str(x.url))] : [])),
      }
    : null;
  const tt = r.trust_tunnel && typeof r.trust_tunnel === "object" ? rec(r.trust_tunnel) : null;
  const trust_tunnel = tt
    ? {
        links: list(tt.links).flatMap((x): TrustTunnelLink[] => {
          const url = safeTtUrl(str(x.url));
          const note = str(x.note);
          // a link the page cannot open (not tt://) and says nothing about is not a row
          return url || note ? [{ ...serverLink(x, url), note }] : [];
        }),
      }
    : null;
  return {
    v: num(r.v) || 1,
    lang: isLang(r.lang) ? r.lang : "ru",
    brand: {
      parts: [parts[0] ?? "", parts[1] ?? ""],
      logo_svg: str(brand.logo_svg),
      accent: isHex(str(brand.accent)) ? str(brand.accent) : "",
    },
    title: str(r.title),
    subscription_url: str(r.subscription_url),
    qr: qrOf(r.qr),
    server_count: num(r.server_count),
    server_loads: list(r.server_loads).flatMap((s): ServerLoad[] =>
      typeof s.name === "string" && s.name.trim() && levels.includes(s.level as LoadLevel) ? [{ name: s.name, level: s.level as LoadLevel }] : [],
    ),
    servers: list(r.servers).map(serverEntry).filter((s) => s.country_code !== "" || s.label !== ""),
    dns: dnsInfo(r.dns),
    tg_notify: r.tg_notify && typeof r.tg_notify === "object" && str(rec(r.tg_notify).endpoint) ? { endpoint: str(rec(r.tg_notify).endpoint) } : null,
    dns_presets: list(r.dns_presets).map(dnsPreset).filter((p) => p.id !== "" && p.name !== ""),
    user: {
      name: str(u.name),
      status: statuses.includes(u.status as Status) ? (u.status as Status) : "active",
      expires_unix: num(u.expires_unix),
      used_bytes: num(u.used_bytes),
      quota_bytes: num(u.quota_bytes),
      quota_reset: resets.find((x) => x === u.quota_reset) ?? "none",
      next_reset_unix: num(u.next_reset_unix),
      device_limit: num(u.device_limit),
      devices_used: num(u.devices_used),
    },
    announcement: str(r.announcement).trim(),
    announcements: announcementsOf(r.announcements),
    whats_new: releasesOf(r.whats_new),
    faq: faqOf(r.faq),
    server_picker: picksOf(r.server_picker),
    support_url: str(r.support_url),
    options: { show_announcement: o.show_announcement !== false, show_support: o.show_support !== false, show_qr: o.show_qr !== false },
    apps: list(r.apps).flatMap((a): AppEntry[] =>
      platformOrder.includes(a.platform as Platform) && kindOrder.includes(a.kind as Kind)
        ? [{ platform: a.platform as Platform, kind: a.kind as Kind, name: str(a.name), download_url: str(a.download_url), add_url: str(a.add_url), description: str(a.description).trim(), recommended: a.recommended === true }]
        : [],
    ),
    access: { happ: acc.happ === true, amnezia: acc.amnezia === true, telegram: acc.telegram === true, trust_tunnel: acc.trust_tunnel === true },
    telegram,
    trust_tunnel,
    devices: list(r.devices).map(
      (d): Device => ({
        id: str(d.id),
        platform: str(d.platform),
        model: str(d.model),
        app: str(d.app),
        last_seen_unix: num(d.last_seen_unix),
        online: d.online === true,
        // without a kind (an older panel), the shared place is the device with neither platform nor model
        kind: deviceKinds.find((k) => k === d.kind) ?? (d.app === "amnezia" ? "key" : !d.platform && !d.model ? "shared" : "link"),
        can_remove: d.can_remove === true,
        can_rename: d.can_rename === true,
        os_version: str(d.os_version).trim(),
        client: str(d.client).trim(),
      }),
    ),
    devices_endpoint: str(r.devices_endpoint),
    link_device_limit: linkModes.find((m) => m === r.link_device_limit) ?? "track",
    amnezia,
    wireguard: list(r.wireguard).flatMap((k): WgKey[] =>
      str(k.id) ? [{ id: str(k.id), platform: str(k.platform), label: str(k.label).trim(), last_handshake_unix: num(k.last_handshake_unix), online: k.online === true, stale: k.stale === true }] : [],
    ),
    locked: r.locked === true,
    unlock_url: str(r.unlock_url),
  };
}

/** Links the page may open: http(s), tg and mailto. Anything else (javascript:, data:, ...) becomes "". */
export function safeUrl(u: string): string {
  return /^(https?|tg|mailto):/i.test(u.trim()) && canParse(u) ? u.trim() : "";
}
/** The link of the official TrustTunnel apps: tt:// only ("" for anything else, a link too long to parse included). */
export function safeTtUrl(u: string): string {
  return /^tt:\/\//i.test(u.trim()) && canParse(u) ? u.trim() : "";
}
/** Add links are app deep links (happ://add/...), so any scheme goes except the script-carrying ones. */
export function safeAddUrl(u: string): string {
  try {
    const p = new URL(u.trim());
    return ["javascript:", "data:", "vbscript:", "file:", "blob:", "about:"].includes(p.protocol) ? "" : u.trim();
  } catch {
    return "";
  }
}
function canParse(u: string) {
  try {
    return !!new URL(u.trim());
  } catch {
    return false;
  }
}

// --- platform and apps -------------------------------------------------------------------------------------

export function detectPlatform(ua: string, touchPoints = 0): Platform | null {
  if (/iPhone|iPad|iPod/i.test(ua)) return "ios";
  if (/Android/i.test(ua)) return "android";
  if (/Windows/i.test(ua)) return "windows";
  // iPadOS 13+ presents itself as a Mac; a Mac has no multi-touch screen
  if (/Macintosh|Mac OS X/i.test(ua)) return touchPoints > 1 ? "ios" : "macos";
  if (/Linux|X11|CrOS/i.test(ua)) return "linux";
  return null;
}

/** A value read back from storage: a platform of the page or nothing. */
export const asPlatform = (v: string | null | undefined): Platform | null => (platformOrder.includes(v as Platform) ? (v as Platform) : null);
export const asTheme = (v: string | null | undefined): Theme => (v === "light" || v === "dark" ? v : "auto");

/** The apps the user may use, in the settings' order. */
export const usableApps = (d: MgData): AppEntry[] => d.apps.filter((a) => d.access[a.kind]);

/** Platforms that have at least one app the user may use, in display order. */
export function platformsOf(d: MgData): Platform[] {
  const apps = usableApps(d);
  return platformOrder.filter((p) => apps.some((a) => a.platform === p));
}

/** Every app for a platform, in the settings' order. */
export const appsOn = (d: MgData, platform: Platform): AppEntry[] => usableApps(d).filter((a) => a.platform === platform);

/** The platform to start on: the person's remembered one, else the detected one, else the first that has an app, else the first. */
export function pickPlatform(d: MgData, remembered: Platform | null, detected: Platform | null): Platform {
  return remembered ?? detected ?? platformsOf(d)[0] ?? platformOrder[0]!;
}

/** The two ways to connect: the subscription link (every server, it updates itself) and the AmneziaVPN key (one per device). */
export type Way = "link" | "key";

/** The ways the user has: the link (a link app usable on some platform) and the key (AmneziaVPN with its data). */
export function ways(d: MgData): Way[] {
  const out: Way[] = [];
  if (d.access.happ) out.push("link");
  if (d.access.amnezia && d.amnezia) out.push("key");
  return out;
}

/** What "Add a device" opens: with both ways the choice, with one of them that way (a link: the link branch; keys: the key form). */
export function defaultPane(d: MgData): AddPane {
  const w = ways(d);
  return w.length > 1 ? "pick" : w[0] === "link" ? "link" : "key";
}

/**
 * The apps of a platform as the app step lists them: the recommended ones first (the settings' order inside each group),
 * whatever their kind (or only those of `kind`). The first is the big card, the rest sit under "Other apps".
 */
export function appList(d: MgData, platform: Platform, kind?: Kind): AppEntry[] {
  const here = appsOn(d, platform).filter((a) => (!kind || a.kind === kind) && (a.kind === "happ" || d.amnezia !== null));
  return [...here.filter((a) => a.recommended), ...here.filter((a) => !a.recommended)];
}

/** The key that tells one app from another on a platform ("happ|Happ"). */
export const appKey = (a: AppEntry) => `${a.kind}|${a.name}`;

/** The chosen app of a platform: the one picked when it is still there, else the first. */
export function chosenApp(d: MgData, platform: Platform, key: string, kind?: Kind): AppEntry | undefined {
  const all = appList(d, platform, kind);
  return all.find((a) => appKey(a) === key) ?? all[0];
}

/** The apps of one kind on a platform: the recommended one first, the rest in the settings' order. */
export function appsFor(d: MgData, platform: Platform | null, kind: Kind): AppEntry[] {
  return platform ? appList(d, platform).filter((a) => a.kind === kind) : [];
}

/** The key app's name: the platform's, else any in the settings; AmneziaVPN when the settings name none. */
export function keyAppName(d: MgData, platform: Platform | null): string {
  return appsFor(d, platform, "amnezia")[0]?.name || d.apps.find((a) => a.kind === "amnezia")?.name || "AmneziaVPN";
}

/** The subscription link is shown as a QR code when the page has the option on and some link app is usable. */
export const hasLinkApp = (d: MgData) => usableApps(d).some((a) => a.kind === "happ");

/** TrustTunnel is all this person has to connect with: the page opens on its key. */
export const ttOnly = (d: MgData) => d.access.trust_tunnel === true && !d.access.happ && !d.access.amnezia;

/** Plain WireGuard keys are all there is: nothing on the page's other tab is for this person. */
export const wgOnly = (d: MgData) => d.wireguard.length > 0 && !d.access.happ && !d.access.amnezia && d.access.trust_tunnel !== true;

export function storeLabel(url: string, t: Dict): string {
  let host = "";
  try {
    host = new URL(url).hostname;
  } catch {
    // not a URL: treated as a plain website link
  }
  if (host === "apps.apple.com" || host === "itunes.apple.com") return t.store.appStore;
  if (host === "play.google.com") return t.store.play;
  return t.store.site;
}

/** What a device row draws: a phone, a Mac (laptop), a computer, or a plain device. */
export function deviceIcon(platform: string): "phone" | "android" | "monitor" | "laptop" | "terminal" | "other" {
  if (platform === "ios") return "phone";
  if (platform === "android") return "android";
  if (platform === "windows") return "monitor";
  if (platform === "macos") return "laptop";
  if (platform === "linux") return "terminal";
  return "other";
}

/** The platform as a word ("iPhone", "Android"); "" for none or one the page does not know. */
export const platformWord = (platform: string, t: Dict) => (platform && platform !== "other" ? (t.platforms[platform as keyof Dict["platforms"]] ?? "") : "");

// --- countries and servers ---------------------------------------------------------------------------------

const validCc = (cc: string) => /^[A-Z]{2}$/.test(cc.trim().toUpperCase());

/** The country's name in the page language; the code when the browser has no region names. "" for no country. */
export function countryName(cc: string, lang: Lang): string {
  const code = cc.trim().toUpperCase();
  if (!validCc(code)) return "";
  try {
    return new Intl.DisplayNames([locale(lang)], { type: "region" }).of(code) ?? code;
  } catch {
    return code;
  }
}

/** A server's name split the way the card writes it: the country, and the owner's place after a dot ("Германия" "Франкфурт"). */
export function serverName(s: Pick<ServerEntry, "country_code" | "place" | "label">, lang: Lang): { country: string; place: string } {
  const country = countryName(s.country_code, lang);
  if (country) return { country, place: s.place };
  const [head, ...rest] = s.label.split(" · ");
  return { country: head ?? s.label, place: rest.join(" · ") };
}

/** One text for a server ("Германия · Франкфурт"). */
export function serverText(s: Pick<ServerEntry, "country_code" | "place" | "label">, lang: Lang): string {
  const n = serverName(s, lang);
  return n.place ? `${n.country} · ${n.place}` : n.country;
}

/**
 * The servers the page lists: `servers[]` with the working ones first (the order of the subscription kept inside each
 * group), or, from a panel that does not send it, one card per `server_loads` row.
 */
export function serversOf(d: MgData): ServerEntry[] {
  if (d.servers.length > 0) return [...d.servers.filter((s) => s.online), ...d.servers.filter((s) => !s.online)];
  return d.server_loads.map((s) => ({ id: "", country_code: "", place: "", label: s.name, app_names: [], connections: [], online: true, load: s.level, dns: null, checks: null }));
}

// --- what opens on a server ------------------------------------------------------------------------------------

/** The page draws the checks (the column, the picker, the unfolding rows) when the checks know something of at least one server; else the table is the old one. */
export const hasChecks = (d: MgData): boolean => d.servers.some((s) => s.checks !== null);

/** The needs of the picker, in the server's order. Empty while the server sent none. */
export const pickNeeds = (d: MgData): string[] => d.server_picker.map((p) => p.need);

/** The need the picker is on: the person's pick if the server offers it, else "any". */
export const needOf = (d: MgData, need: string): string => (need !== "any" && pickNeeds(d).includes(need) ? need : "any");

/** Does the server fit the need ("any" fits all)? The server tells which ones do (a server that is down or reached from Russia is never among them). */
export const fitsNeed = (d: MgData, need: string, s: ServerEntry): boolean => need === "any" || (s.id !== "" && !!d.server_picker.find((p) => p.need === need)?.node_ids.includes(s.id));

/** What the numbers of the twins are counted from: a server's id, country, place and the label the panel gave it. */
type Named = Pick<ServerEntry, "id" | "country_code" | "place" | "label" | "node_name">;

/** What a link of the Telegram proxy or of TrustTunnel says of its server (`node_id`: its id in `servers[]`, "" when the panel did not say). */
type LinkOf = Pick<ServerLink, "node_id" | "country_code" | "place" | "label" | "node_name">;

const asServer = (l: LinkOf): ServerEntry => ({ id: l.node_id, country_code: l.country_code.trim().toUpperCase(), place: l.place, label: l.label, app_names: [], connections: [], online: true, load: null, dns: null, checks: null, ...(l.node_name && { node_name: l.node_name }) });

/**
 * Every server the page names: those of `servers[]`, then the ones only a Telegram or TrustTunnel link is for (the panel numbers them
 * after the others). The one list the numbers of the twins are counted over, wherever a server is named.
 */
export function namedServers(d: MgData): ServerEntry[] {
  const all = serversOf(d);
  const known = new Set(all.map((x) => x.id));
  const more: ServerEntry[] = [];
  for (const l of [...(d.telegram?.links ?? []), ...(d.trust_tunnel?.links ?? [])]) {
    if (l.node_id === "" || known.has(l.node_id)) continue;
    known.add(l.node_id);
    more.push(asServer(l));
  }
  return [...all, ...more];
}

/** The server a link is for: its entry of the list the numbers are counted over (a link that names none stands for itself). */
export const linkServer = (d: MgData, l: LinkOf): ServerEntry => (l.node_id === "" ? undefined : namedServers(d).find((x) => x.id === l.node_id)) ?? asServer(l);

/**
 * The numbers of the twins of one country (servers with no place of their own), one for each, never two the same. The panel numbers
 * them itself ("Germany", "Germany 2", ...; the one with no number is the first), and a server keeps that number whatever the page's
 * order; one with no number of its own, or one whose number is taken, gets the lowest that is free.
 */
function twinNumbers(group: Named[]): number[] {
  const out: number[] = group.map(() => 0);
  const used = new Set<number>();
  group.forEach((x, i) => {
    const n = Number(/\s(\d{1,2})(?: · .*)?$/.exec(x.label.trim())?.[1]);
    if (n >= 1 && !used.has(n)) used.add((out[i] = n));
  });
  group.forEach((_, i) => {
    if (out[i]) return;
    let n = 1;
    while (used.has(n)) n++;
    used.add((out[i] = n));
  });
  return out;
}

/** The short code of a node the owner shows: its name in capitals, a hyphen before the digits it ends in ("de1" is "DE-1", "msk1" is "MSK-1", "edge" is "EDGE"). */
export const nodeCode = (name: string): string => name.trim().toUpperCase().replace(/(\p{L})(\d+)$/u, "$1-$2");

/**
 * The short code of a server: the node's own ("DE-1") when the owner shows the node names; else the number it has among the ones of
 * its country ("DE-2"), when it has twins and no place of its own to tell it apart. "" otherwise.
 */
export function serverNum(d: MgData, x: Named): string {
  if (x.node_name) return nodeCode(x.node_name);
  const cc = x.country_code.trim().toUpperCase();
  if (!cc || x.place) return "";
  // the ones with a code of their own are out: a number is counted among the servers that have none
  const group: Named[] = namedServers(d).filter((y) => y.country_code.trim().toUpperCase() === cc && !y.place && !y.node_name);
  let at = group.findIndex((y) => y === x || (x.id !== "" && y.id === x.id));
  if (at < 0) at = group.push(x) - 1;
  return group.length < 2 ? "" : `${cc}-${twinNumbers(group)[at]}`;
}

/** What tells a server from the others of its country: the node's code when the owner shows it, else the owner's place, else its number among the twins, else "". */
export const serverMark = (d: MgData, x: Named): string => (x.node_name ? nodeCode(x.node_name) : x.place || serverNum(d, x));

/** A server named in one line, wherever the page needs it as text: "Германия · Франкфурт", or "Германия DE-2" for a twin with no place or a node with its code. */
export function serverTitle(d: MgData, x: Named, lang: Lang): string {
  const mark = serverNum(d, x);
  return mark ? `${serverName(x, lang).country} ${mark}` : serverText(x, lang);
}

// ---- a server or a link with no address to show ----

/** "вход через узел в России": the only way in is through a relay of a node in one of these countries (codes, "" for a node with none). */
function onlyVia(vias: string[], lang: Lang): string {
  const all = [...new Set(vias.map((cc) => cc.trim().toUpperCase()))];
  const names = all.map((cc) => countryName(cc, lang) || cc).filter(Boolean);
  return all.length === 1 && all[0] === "RU" ? dict[lang].srvOnlyRu : dict[lang].srvOnlyVia(names.join(", "));
}

/**
 * Why a server has no address while the owner shows the addresses: nothing of the person's goes straight to it, only through a relay
 * or to its IPv6 entry. "" when it has one, when the owner shows none, and when the data does not say (a key without an address does
 * not tell which of the two it is).
 */
export function serverNote(x: ServerEntry, lang: Lang): string {
  if (!x.node_name || x.host || x.connections.some((k) => (k.way === "key" ? k.host : !k.relay && !k.ipv6))) return "";
  const vias = x.connections.filter((k) => k.relay).map((k) => k.via ?? "");
  return vias.length > 0 ? onlyVia(vias, lang) : x.connections.some((k) => k.ipv6) ? dict[lang].srvOnly6 : "";
}

/** How a link, or a config of a key, gets to its server: straight, through a relay of a node in the country `via`, or to the node's IPv6 entry. */
export type ServerPath = Pick<ServerLink, "node_id" | "ipv6" | "relay" | "via">;
/** The line under the name of a server reached another way: `tag` is the mark of a twin ("IPv6", "через RU"). */
export type PathNote = { tag: string; relay: boolean; text: string };

/**
 * What to say of a path that is not the straight one, in a list of paths `all`: "the same server" with its mark when the list has the
 * server itself too, else that this is the only way in. null for the straight path.
 */
export function pathNote(l: ServerPath, all: readonly ServerPath[], lang: Lang): PathNote | null {
  if (!l.relay && !l.ipv6) return null;
  const others = all.filter((x) => x !== l && x.node_id !== "" && x.node_id === l.node_id);
  if (l.relay && !others.some((x) => !x.relay)) return { tag: "", relay: true, text: onlyVia([l.via], lang) };
  if (others.length === 0) return { tag: "", relay: false, text: dict[lang].srvOnly6 };
  return { tag: l.relay ? dict[lang].chipVia(l.via) : "IPv6", relay: l.relay, text: dict[lang].srvTwin };
}

const profileRank = (p: AwgProfile) => (p.version === "2.0" ? 2 : p.egress === "warp" ? 1 : 0);

/** A server of a key as the window lists it: the country, what tells it from the others of its country, the address the key connects to ("" = not shown) and, with none, why (serverNote). */
export type KeyServer = { cc: string; country: string; mark: string; host: string; note: string };
/** One profile the person can make a key on: the owner's name for it, whether it leaves through the spare exit (WARP), the servers the key holds. */
export type KeySet = { id: string; name: string; warp: boolean; servers: KeyServer[]; countries: string[] };
/** The profiles of one app version: "new" (5.0.1.5 and newer, AWG 3.x) or "old" (AWG 2.0); `awg` is the protocol version the badge names. */
export type KeyVersion = { kind: "new" | "old"; awg: string; sets: KeySet[] };

/**
 * What "New device → key" offers, by what a person can choose between: the app's version first (the new one, then the old one),
 * and inside a version, when the owner made several, the profiles, each with the servers its key holds (the servers that carry
 * the profile, in the order of the Servers table, marked as the table marks them). A profile no server says it is on (an older
 * panel sends no `servers[]`) lists the countries the panel names for it instead, and no server count.
 */
export function keyVersions(d: MgData, lang: Lang): KeyVersion[] {
  const all = serversOf(d);
  const out: KeyVersion[] = [];
  for (const p of [...(d.amnezia?.profiles ?? [])].sort((a, b) => profileRank(a) - profileRank(b))) {
    const kind = p.version === "2.0" ? "old" : "new";
    // the address is the key's own: the server's may be the one of its link (a key that goes only through a relay has none)
    const servers = all.flatMap((x) => {
      const key = x.connections.find((k) => k.way === "key" && k.profile_id === p.id);
      return key ? [{ cc: x.country_code, country: serverName(x, lang).country, mark: serverMark(d, x), host: key.host ?? "", note: key.host ? "" : serverNote(x, lang) }] : [];
    });
    let v = out.find((x) => x.kind === kind);
    if (!v) out.push((v = { kind, awg: p.version, sets: [] }));
    v.sets.push({ id: p.id, name: p.name.trim(), warp: p.egress === "warp", servers, countries: servers.length > 0 ? [...new Set(servers.map((x) => x.cc))] : p.countries });
  }
  return out;
}

/** The profile "add a device" starts on: the main one. */
export const mainProfile = (profiles: AwgProfile[]): string => [...profiles].sort((a, b) => profileRank(a) - profileRank(b))[0]?.id ?? "";

/** The name of a device whose field was left empty: the platform's word, numbered when it is taken ("iPhone 2"). */
export function defaultLabel(platform: string, taken: string[], t: Dict): string {
  const base = platformWord(platform, t) || t.devGeneric;
  const used = new Set(taken.map((s) => s.trim().toLowerCase()));
  let name = base;
  for (let n = 2; used.has(name.toLowerCase()); n++) name = `${base} ${n}`;
  return name;
}

// --- DNS ---------------------------------------------------------------------------------------------------

export const dnsPresetOf = (d: MgData, id: string): DnsPreset | undefined => d.dns_presets.find((p) => p.id === id);
/** A preset's name in the language of the page (which the visitor may have switched from the browser's one). */
export const presetName = (p: DnsPreset, lang: Lang): string => p.names?.[lang] || p.name;
/** A preset's description in the language of the page. */
export const presetDescription = (p: DnsPreset, lang: Lang): string => p.descriptions?.[lang] ?? describePreset(p.description, lang);

/** The preset a server falls back to when nothing was chosen: what the server says, else what applies now when nothing is chosen, else the first allowed. */
export function dnsDefault(s: ServerDns): string {
  return s.default || (s.choice === "" ? s.effective : "") || s.options[0] || "";
}

/** Server "key" connections: it carries AmneziaVPN keys. */
export const hasKeys = (s: ServerEntry) => s.connections.some((c) => c.way === "key");
export const hasLink = (s: ServerEntry) => s.connections.some((c) => c.way === "link");

/** The person uses the AmneziaVPN keys: the app is on for them, or they hold a key. */
export const usesKeys = (d: MgData) => d.access.amnezia || (d.amnezia?.devices.length ?? 0) > 0;

/**
 * The DNS of a server is about its AmneziaVPN keys (the link apps have one DNS for all servers): the card shows it to a person
 * who uses the keys, on a server that has them.
 */
export const showsKeyDns = (d: MgData, s: ServerEntry) => s.dns !== null && hasKeys(s) && usesKeys(d);

/** The choice may be made on this card: the row is shown, the owner turned it on, the page has an address to post to and there is something to choose from. */
export function canChooseDns(d: MgData, s: ServerEntry): boolean {
  if (!d.dns || !d.dns.enabled || d.dns.endpoint === "" || !s.dns || s.id === "" || !showsKeyDns(d, s)) return false;
  return dnsChoices(d, s, "ru").length > 1;
}

export type DnsChoice = { id: string; name: string; description: string; isDefault: boolean };

/** The choices of a picker: the default first, then the other offered presets that the page knows. */
function choicesOf(d: MgData, def: string, options: string[], lang: Lang): DnsChoice[] {
  const ids = [...new Set([def, ...options].filter(Boolean))];
  return ids.flatMap((id) => {
    const p = dnsPresetOf(d, id);
    return p ? [{ id, name: presetName(p, lang), description: presetDescription(p, lang), isDefault: id === def }] : [];
  });
}

/** What the picker of a server lists: the server's default first, then the other allowed presets that the page knows. */
export function dnsChoices(d: MgData, s: ServerEntry, lang: Lang): DnsChoice[] {
  return s.dns ? choicesOf(d, dnsDefault(s.dns), s.dns.options, lang) : [];
}

/** The picker of the link apps is open (DnsState.open): no server id can be it. */
export const LINK = "@link";

/** What the picker of the link apps lists: what they get without a pick first, then what the owner offers. */
export const linkChoices = (d: MgData, lang: Lang): DnsChoice[] => (d.dns ? choicesOf(d, d.dns.link.default, d.dns.link.options, lang) : []);

/** The page shows the DNS of the link apps as a choice: the person uses them and the owner offers more than one way. */
export function showsLinkDns(d: MgData): boolean {
  if (!d.dns || !d.dns.enabled || d.dns.link.options.length === 0 || !d.access.happ) return false;
  return linkChoices(d, "ru").length > 1;
}

/** ...and the page can post the pick (not in the owner's preview). */
export const canChooseLinkDns = (d: MgData): boolean => showsLinkDns(d) && d.dns!.endpoint !== "";

/** The link app the page names first for this platform (the recommended one), else any; "" when the settings name none. */
export function linkAppName(d: MgData, platform: Platform | null): string {
  return appsFor(d, platform, "happ")[0]?.name || d.apps.find((a) => a.kind === "happ")?.name || "";
}

/** A preset description: the built-in ones hold "ru text\nen text" in one field. */
export function describePreset(text: string, lang: Lang): string {
  const at = text.indexOf("\n");
  if (at < 0) return text.trim();
  // the built-ins carry two texts, ru and en; any other language reads the English one
  return lang === "ru" ? text.slice(0, at).trim() : text.slice(at + 1).trim();
}

// --- setup and visits --------------------------------------------------------------------------------------

/** When an app on the link last fetched the subscription (its own device or the shared place); 0 = never. */
export const fetchedUnix = (d: MgData): number => Math.max(0, ...d.devices.filter((x) => x.kind !== "key").map((x) => x.last_seen_unix));

/** A returning visitor: an app fetched the subscription, there are keys, or this device pressed "add" before (`marked`). */
export const isReturning = (d: MgData, marked: boolean): boolean => fetchedUnix(d) > 0 || (d.amnezia?.devices.length ?? 0) > 0 || d.wireguard.length > 0 || marked;

// --- numbers and dates -------------------------------------------------------------------------------------

const locale = localeOf;
const latinUnits = ["B", "KB", "MB", "GB", "TB"];
// Persian keeps the Latin units the apps show (and the Latin digits, localeOf), as one left-to-right piece: "100 GB" (qty)
const units: Record<Lang, string[]> = { ru: ["Б", "КБ", "МБ", "ГБ", "ТБ"], en: latinUnits, zh: latinUnits, fa: latinUnits, tr: latinUnits };

/** "100 GB": a number with its unit, kept in one left-to-right piece inside Persian text. */
const qty = (n: string, unit: string, lang: Lang) => (lang === "fa" ? ltr(`${n} ${unit}`) : `${n} ${unit}`);

export function fmtNum(n: number, lang: Lang): string {
  return new Intl.NumberFormat(locale(lang), { maximumFractionDigits: n < 1 ? 2 : n < 10 ? 1 : 0 }).format(n);
}

export function fmtDate(unix: number, lang: Lang, now = Date.now() / 1000): string {
  const d = new Date(unix * 1000);
  // the year of the page's calendar (the Persian one starts in March)
  const year = new Intl.DateTimeFormat(locale(lang), { year: "numeric" });
  const sameYear = year.format(d) === year.format(new Date(now * 1000));
  return new Intl.DateTimeFormat(locale(lang), { day: "numeric", month: "long", ...(sameYear ? {} : { year: "numeric" }) }).format(d);
}

/** "3 days ago", "yesterday", "now": relative up to a month, a date after that. */
export function fmtAgo(unix: number, lang: Lang, now = Date.now() / 1000): string {
  const s = Math.max(0, now - unix);
  const rtf = new Intl.RelativeTimeFormat(locale(lang), { numeric: "auto" });
  if (s < 60) return rtf.format(0, "second");
  if (s < 3600) return rtf.format(-Math.floor(s / 60), "minute");
  if (s < day) return rtf.format(-Math.floor(s / 3600), "hour");
  if (s < 30 * day) return rtf.format(-Math.floor(s / day), "day");
  return fmtDate(unix, lang, now);
}

export type Hero = {
  /** active, and the term ends within a week */
  soon: boolean;
  /** days left, at least 1 while it is soon */
  days: number;
  /** the used traffic with its unit ("17 GB"), and the quota without one ("100"; "" when unlimited): the board's figure and its line */
  usedQ: string;
  quotaN: string;
  /** "resets on 14 October" ("" = none or no quota) */
  reset: string;
  /** traffic is 90 % used or more (or all of it): the figure is a warning */
  low: boolean;
};

/** What the subscription card reads off the data: the term's days, the traffic in the unit of its quota, the warnings. */
export function hero(d: MgData, lang: Lang, now = Date.now() / 1000): Hero {
  const t = dict[lang];
  const u = d.user;
  const active = u.status === "active";
  const noExpiry = !u.expires_unix;
  const days = noExpiry ? 0 : Math.max(0, Math.ceil((u.expires_unix - now) / day));
  const soon = active && !noExpiry && u.expires_unix - now <= soonDays * day;

  // traffic, in the unit of the quota (or of the usage when there is no quota)
  const ref = u.quota_bytes || u.used_bytes;
  const i = Math.max(0, Math.min(units.ru.length - 1, Math.floor(Math.log(Math.max(ref, 1)) / Math.log(1024))));
  const unit = units[lang][i] ?? "";
  const pct = u.quota_bytes ? Math.min(100, (u.used_bytes / u.quota_bytes) * 100) : null;
  const resetDate = u.quota_reset !== "none" && u.next_reset_unix ? fmtDate(u.next_reset_unix, lang, now) : "";

  return {
    soon,
    days: soon ? Math.max(1, days) : days,
    usedQ: qty(fmtNum(u.used_bytes / 1024 ** i, lang), unit, lang),
    quotaN: u.quota_bytes ? fmtNum(u.quota_bytes / 1024 ** i, lang) : "",
    reset: !u.quota_bytes ? "" : resetDate ? t.resets(resetDate) : "",
    low: u.status === "limited" || (active && pct !== null && pct >= lowTraffic),
  };
}

/** Amnezia keys are the only thing the device limit applies to; the notice shows when it is reached. */
export const atDeviceLimit = (d: MgData) => d.user.device_limit > 0 && d.user.devices_used >= d.user.device_limit;

/** The page may call the self-service endpoints: the admin allows it and this is not the admin's preview (no address). */
export const selfServe = (d: MgData) => !!d.amnezia && d.amnezia.self_service && d.amnezia.endpoints !== "";

/** Why a key cannot be added, in the order the page checks: the owner issues the keys, the admin's preview, no profile, no free slot. "none": no key way at all. */
export type KeyAvailability = "ok" | "none" | "admin" | "preview" | "noprofile" | "limit";
export function keyAvailability(d: MgData): KeyAvailability {
  const am = d.amnezia;
  if (!am || !d.access.amnezia) return "none";
  if (!am.self_service) return "admin";
  if (am.endpoints === "") return "preview";
  if (am.profiles.length === 0) return "noprofile";
  return atDeviceLimit(d) ? "limit" : "ok";
}

/** The Amnezia-app requirements of a config ("AmneziaVPN 5.0.1.5", "AmneziaWG Android v3.1.20260814"). */
export const amneziaClients = (all: MinClient[]) => all.filter((m) => m.client === "amnezia");

const platformApp: [Platform, RegExp][] = [
  ["android", /\bandroid\b/i],
  ["ios", /\b(ios|iphone)\b/i],
  ["windows", /\bwindows\b/i],
  ["macos", /\bmac(os)?\b/i],
  ["linux", /\blinux\b/i],
];

/**
 * The app versions a key needs on one platform: the apps for every platform, plus the ones made for this platform alone
 * (AmneziaWG Android on Android), named without the platform word and without a "v" before the number.
 */
export function versionsFor(platform: string, all: MinClient[]): MinClient[] {
  return amneziaClients(all)
    .filter((m) => {
      const own = platformApp.find(([, re]) => re.test(m.app));
      return !own || own[0] === platform;
    })
    .map((m) => ({ ...m, app: m.app.replace(/\s*\b(android|ios|iphone|windows|macos|mac|linux)\b/gi, "").trim(), min: m.min.replace(/^v(?=\d)/, "") }));
}

/** The devices of the generic list that are not AmneziaWG ones (those have their own rows): what the link apps use. */
export const otherDevices = (d: MgData): Device[] => {
  const awg = new Set((d.amnezia?.devices ?? []).map((x) => x.id));
  return d.devices.filter((x) => !awg.has(x.id));
};

/** The one place the link apps that report no device ID share (the server cannot tell them apart). */
export const isShared = (x: Device) => x.kind === "shared";

const osNames: Record<string, string> = { ios: "iOS", android: "Android", windows: "Windows", macos: "macOS", linux: "Linux" };

/** What a link app said about its device, to tell two phones apart: "iOS 18.1 · Happ 3.4.2"; either part may be missing; "" when it said nothing. */
export function deviceAbout(x: Device): string {
  if (!x.os_version && !x.client) return ""; // the platform alone is what the icon already says
  const os = osNames[x.platform] ?? "";
  const sys = x.os_version && os && !x.os_version.toLowerCase().startsWith(os.toLowerCase()) ? `${os} ${x.os_version}` : x.os_version || os;
  return [sys, x.client.split("/").slice(0, 2).join(" ")].filter(Boolean).join(" · "); // "Happ/6.0.0/ios/…" reads "Happ 6.0.0"
}

/** Every place is taken and a new app on the link is refused (ENFORCE, STRICT): the list says how to free one. TRACK refuses nobody. */
export const linkFull = (d: MgData) => d.access.happ && d.link_device_limit !== "track" && d.user.device_limit > 0 && d.user.devices_used >= d.user.device_limit;

export const isDesktop = (platform: string) => platform === "windows" || platform === "macos" || platform === "linux";
export const isPhone = (platform: string) => platform === "ios" || platform === "android";

/** The platforms "add a device" offers, in display order. */
export const addPlatforms = ["ios", "android", "windows", "macos", "linux", "other"] as const;

