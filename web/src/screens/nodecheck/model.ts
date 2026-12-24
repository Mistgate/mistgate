import type { T } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { countryIn } from "@/lib/health";
import type { CheckSection } from "@/screens/node/tabs";
import type { Fmt } from "@/lib/format";
import type { Family, Head, IpRegion, Latency, LatencyGroup, Matrix, PortSummary, SiteAccess, Speed, Vantage } from "@/lib/nodecheck";

// What the node's Checks tab says, as plain data (the board's PnChk, its five tiles and the answer in words above them). Every function takes the
// words it needs (`t`, `fmt`) and the reads of the panel; a read that is null is a check the panel does not answer yet, and reads as "never run".

/** The country the panel looks from: the port check is the TSPU of Russia. */
export const REACH_COUNTRY = "RU";

export type Dot = "ok" | "warn" | "crit" | "sky" | "off" | "run";
/** The five questions of the tab, in the board's order. */
export type Section = CheckSection;

export type Ctx = {
  t: T;
  fmt: Fmt;
  nowS: number;
  family: Family;
  /** The country the panel looks from (Russia by default): "from Russia". */
  country: string;
  /** The country the node is declared in. */
  declared: string;
  name: string;
  agentVersion: string;
  /** The node has no IPv6 of its own: a read of the IPv6 family has nothing to say. */
  noIpv6?: boolean;
  /** The agent is on the line: a check can be started, and a result is not from a node that left. */
  linked: boolean;
};

export const neverRun = (check: string, family: Family | 0): Head => ({
  check,
  family,
  state: "never_run",
  error: "",
  startedUnix: 0,
  finishedUnix: 0,
  durationMs: 0,
  trigger: "",
  agentCap: "",
  retryAfterS: 0,
  progressDone: 0,
  progressTotal: 0,
});

/** The result of one family of an IP region or a site read: its head and the result itself; never run when the panel has none. */
export function ipOf(ip: IpRegion | null | undefined, family: Family) {
  const r = ip?.results.find((x) => x.head?.family === family);
  return { head: r?.head ?? neverRun("ip_region", family), r };
}
export function sitesOf(s: SiteAccess | null | undefined, family: Family) {
  const r = s?.results.find((x) => x.head?.family === family);
  return { head: r?.head ?? neverRun("site_reach", family), r };
}

export type SiteGroup = SiteAccess["results"][number]["groups"][number];
export type Site = SiteGroup["sites"][number];

/** The names of the sources are their own (a brand, a domain): not translated. */
export const sourceName: Record<string, string> = {
  cloudflare: "Cloudflare",
  ipinfo: "ipinfo",
  ipwho_is: "ipwho.is",
  country_is: "country.is",
  geojs: "geojs",
  ipquery: "ipquery",
  ip2location_io: "IP2Location.io",
  ipapi_co: "ipapi.co",
  ip_api: "ip-api",
  iptoasn: "IPtoASN",
  dbip_lite: "DB-IP Lite",
  google: "Google",
  youtube: "YouTube",
  apple: "Apple",
  steam: "Steam",
  ookla: "Ookla",
  jetbrains: "JetBrains",
  bing: "Bing",
};

/** The names of the sites are their own (a brand): not translated. An id the list does not know is shown as it came. */
const siteNames: Record<string, string> = {
  spotify: "Spotify",
  netflix: "Netflix",
  disneyplus: "Disney+",
  hulu: "Hulu",
  chatgpt: "ChatGPT",
  claude: "Claude",
  copilot: "Copilot",
  patreon: "Patreon",
  google_play: "Google Play",
  app_store: "App Store",
  twitch: "Twitch",
  mongodb: "MongoDB",
  youtube: "YouTube",
  discord: "Discord",
  instagram: "Instagram",
  facebook: "Facebook",
  x: "X",
  linkedin: "LinkedIn",
  telegram_web: "Telegram Web",
  whatsapp_web: "WhatsApp Web",
  signal: "Signal",
  rutracker: "RuTracker",
  amnezia: "Amnezia",
  outline: "Outline",
};
export const siteName = (id: string) => siteNames[id] ?? id;

/** The look of a site's verdict (the board's `.ck-v` and its dot). A challenge is not a block and not counted; an unclear site is neither. */
export const siteLook: Record<string, { dot: Dot; tone: "" | "warn" | "crit" | "mu"; word: MessageKey }> = {
  available: { dot: "ok", tone: "", word: "ck.sites.v.ok" },
  geo_blocked: { dot: "warn", tone: "warn", word: "ck.sites.v.geo" },
  blocked_network: { dot: "crit", tone: "crit", word: "ck.sites.v.net" },
  challenge: { dot: "sky", tone: "mu", word: "ck.sites.v.chal" },
  unknown: { dot: "off", tone: "mu", word: "ck.sites.v.unk" },
  disabled: { dot: "off", tone: "mu", word: "ck.sites.v.off" },
};
export const siteLookOf = (verdict: string) => siteLook[verdict] ?? siteLook.unknown!;

const layerWords: Record<string, MessageKey> = {
  dns_fail: "ck.sites.l.dns_fail",
  dns_stub: "ck.sites.l.dns_stub",
  tcp_refused: "ck.sites.l.tcp_refused",
  tcp_timeout: "ck.sites.l.tcp_timeout",
  tls_reset: "ck.sites.l.tls_reset",
  tls_cert: "ck.sites.l.tls_cert",
  body_marker: "ck.sites.l.body_marker",
  redirect_region: "ck.sites.l.redirect_region",
};
/** Where a site stopped, in words: the layer (DNS, TCP, TLS, HTTP) that gave the verdict; "" for a site that opened. */
export function siteLayer(t: T, s: Site): string {
  if (s.verdict === "available") return "";
  if (s.verdict === "disabled") return "";
  if (s.verdict === "challenge") return t("ck.sites.l.chal");
  if (s.layer === "http_status") return s.http > 0 ? t("ck.sites.l.http_status", { code: s.http }) : t("ck.sites.l.none");
  const key = layerWords[s.layer];
  return key ? t(key) : t("ck.sites.l.none");
}

/** The sites that open over IPv4 and are shut over IPv6 (a known block, not a doubt): the ids, in the order of the list. */
export function worseOnV6(s: SiteAccess | null | undefined): string[] {
  const sites = (family: Family) => (sitesOf(s, family).r?.groups ?? []).flatMap((g) => g.sites);
  const v6 = sites(6);
  const open4 = new Set(sites(4).filter((x) => x.verdict === "available").map((x) => x.id));
  return v6.filter((x) => (x.verdict === "geo_blocked" || x.verdict === "blocked_network") && open4.has(x.id)).map((x) => x.id);
}

/** The port the tile speaks of: 443 when the node serves it, else the lowest TCP port, else the first. */
export function mainPort(summary: readonly PortSummary[]): PortSummary | undefined {
  const tcp = summary.filter((p) => p.proto === "tcp");
  return tcp.find((p) => p.port === 443) ?? [...tcp].sort((a, b) => a.port - b.port)[0] ?? summary[0];
}

const roles: Record<string, string> = {
  reality: "REALITY",
  vless: "VLESS",
  trojan: "Trojan",
  vmess: "VMess",
  shadowsocks: "Shadowsocks",
  hysteria2: "Hysteria2",
  hy2: "Hysteria2",
  awg: "AmneziaWG",
  wg: "WireGuard",
  amneziawg: "AmneziaWG",
  tuic: "TUIC",
  trusttunnel: "TrustTunnel",
};
/** The protocol a port serves, as people write it; a role the list does not know is shown as it came. */
export const roleName = (role: string) => roles[role.toLowerCase()] ?? role;

/** "443/tcp". */
export const portKey = (p: { port: number; proto: string }) => `${p.port}/${p.proto}`;

/** The look of a site's cell in the strip: the board's classes of `.ck-cl i`; "" is a site that sees the port; null is a site that was not asked about it. */
export type Cell = "" | "dpi" | "to" | "ref" | "pu" | "unc";
export function cellOf(state: string | undefined): Cell | null {
  switch (state) {
    case "open":
      return "";
    case "open_no_handshake":
      return "unc";
    case "dpi_cut":
      return "dpi";
    case "refused":
      return "ref";
    case "timeout":
    case "unreach":
      return "to";
    case "probe_unusable":
    case "error":
      return "pu";
    default:
      return null; // unsupported, not_tested, or the site has no row for this port
  }
}

/** The sites asked about a port, each with the state it saw. */
export function strip(sites: readonly Vantage[], port: { port: number; proto: string }) {
  const out: { v: Vantage; state: string; cell: Cell }[] = [];
  for (const v of sites) {
    const p = v.ports.find((x) => x.port === port.port && x.proto === port.proto);
    const cell = cellOf(p?.state);
    if (p && cell !== null) out.push({ v, state: p.state, cell });
  }
  return out;
}

export const countCells = (cells: readonly { cell: Cell }[], kind: Cell) => cells.filter((c) => c.cell === kind).length;

/** The word of a port's verdict as a pill: the kind of the pill and the key of its word. */
export const verdictLook: Record<string, { kind: "ok" | "warn" | "bad" | "off"; word: MessageKey; tile: MessageKey; dot: Dot; tone: "" | "warn" | "crit" | "mu" }> = {
  ok: { kind: "ok", word: "ck.port.pill.ok", tile: "ck.tv.yes", dot: "ok", tone: "" },
  partial: { kind: "warn", word: "ck.port.pill.partial", tile: "ck.tv.part", dot: "warn", tone: "warn" },
  bad: { kind: "bad", word: "ck.port.pill.bad", tile: "ck.tv.no", dot: "crit", tone: "crit" },
  unknown: { kind: "off", word: "ck.port.pill.unknown", tile: "ck.tv.nodata", dot: "off", tone: "mu" },
};
export const verdictOf = (v: string) => verdictLook[v] ?? verdictLook.unknown!;

/** How people say a vantage's kind and where its answer came from. */
export const kindWord: Record<string, MessageKey> = { home: "ck.kind.home", mobile: "ck.kind.mobile", dc: "ck.kind.dc", unknown: "ck.kind.unknown" };
const sourceNames: Record<string, string> = { globalping: "Globalping", cheburcheck: "cheburcheck", bsbord: "bsbord" };
export function sourceWord(t: T, source: string) {
  if (source === "tspuprobe") return t("ck.src.tspu");
  if (source === "ownprobe") return t("ck.src.own");
  return sourceNames[source] ?? source;
}

/** The scale of the latency rows: 160 ms, wider when a point is slower, in steps of 40 and always four of them. */
export function scaleOf(groups: readonly LatencyGroup[]) {
  const top = Math.max(0, ...groups.filter((g) => !g.noPoints).map((g) => g.rttMaxMs));
  const max = Math.max(160, Math.ceil(top / 40) * 40);
  return { max, ticks: [0, 1, 2, 3, 4].map((i) => (max / 4) * i) };
}

const groupIds = ["ru", "neighbors", "europe", "world"] as const;
export const isGroup = (id: string): id is (typeof groupIds)[number] => groupIds.includes(id as never);
export const groupIn = (id: string): MessageKey => (isGroup(id) ? (`ck.in.${id}` as const) : "ck.in.world");
export const groupTo = (id: string): MessageKey => (isGroup(id) ? (`ck.to.${id}` as const) : "ck.to.world");

/** Groups with points, the worst loss first. */
export const lossyGroups = (l: Latency | null | undefined) =>
  (l?.groups ?? []).filter((g) => !g.noPoints && (g.lossyPoints > 0 || g.lossPct > 0)).sort((a, b) => b.lossPct - a.lossPct);

/** The words of a UDP loss: the nodes of the fleet that send datagrams to this one, and what they lost. */
export function udpLosses(l: Latency | null | undefined) {
  const out = new Map<string, number>();
  for (const g of l?.groups ?? [])
    for (const p of g.items) if (p.metric === "udp_loss") out.set(p.name, Math.max(out.get(p.name) ?? 0, p.lossPct));
  return [...out].map(([name, loss]) => ({ name, loss }));
}

// ---------------------------------------------------------------------------------------------------------------------------------
// The tiles

export type Tile = {
  id: Section;
  label: string;
  word: string;
  flag?: string;
  sub: string;
  dot: Dot;
  tone: "" | "warn" | "crit" | "mu";
  subTone: "" | "warn" | "crit";
};
type Look = Pick<Tile, "word" | "sub" | "dot" | "tone" | "subTone" | "flag">;

const quiet: Look["tone"] = "mu";

/** A check of the IPv6 family of a node that has none is "no IPv6", not "never run". */
export const seen = (c: Ctx, head: Head): Head => (c.noIpv6 && c.family === 6 && head.state === "never_run" ? { ...head, state: "no_ipv6" } : head);

/** What a head says when there is no result to draw, as a tile's value and line; null for a head with a result (done, partial, stale). */
export function bare(c: Ctx, head0: Head, hasData: boolean): Look | null {
  const { t } = c;
  const head = seen(c, head0);
  switch (head.state) {
    case "queued":
      return { word: t("ck.tv.queued"), sub: t("ck.ts.queued"), dot: "sky", tone: "", subTone: "" };
    case "running": {
      const s = head.startedUnix > 0 ? Math.max(0, c.nowS - head.startedUnix) : 0;
      const sub = head.progressTotal > 0 ? t("ck.ts.run", { done: head.progressDone, total: head.progressTotal, s }) : s > 0 ? t("ck.ts.runS", { s }) : "";
      return { word: t("ck.tv.run"), sub, dot: "run", tone: "", subTone: "" };
    }
    case "error":
      return { word: t("ck.tv.error"), sub: t(errorShort(head.error)), dot: "crit", tone: "crit", subTone: "" };
    case "unsupported":
      return { word: t("ck.tv.noagent"), sub: t("ck.ts.agent"), dot: "off", tone: quiet, subTone: "" };
    case "node_offline":
      return hasData ? null : { word: t("ck.tv.offline"), sub: head.finishedUnix > 0 ? t("ck.ts.offline", { ago: c.fmt.ago(head.finishedUnix, c.nowS * 1000) }) : "", dot: "off", tone: quiet, subTone: "" };
    case "no_ipv6":
      return { word: t("ck.tv.noip"), sub: t("ck.ts.noip"), dot: "off", tone: quiet, subTone: "" };
    case "never_run":
      return { word: t("ck.tv.none"), sub: t("ck.ts.never"), dot: "off", tone: quiet, subTone: "" };
    case "sources_off":
      return { word: t("ck.tv.off"), sub: t("ck.ts.off"), dot: "off", tone: quiet, subTone: "" };
    default:
      return null;
  }
}

const errorShort = (code: string): MessageKey => (code === "no_network" ? "ck.ts.err.net" : code === "control_failed" ? "ck.ts.err.control" : "ck.ts.err.failed");

/** A result that is old: the tile's dot goes amber and the line says how old. */
function aged(c: Ctx, head: Head, look: Look): Look {
  if (head.state !== "stale") return look;
  const ago = c.fmt.ago(head.finishedUnix, c.nowS * 1000);
  return { ...look, dot: look.dot === "ok" || look.dot === "off" ? "warn" : look.dot, subTone: look.subTone || "warn", sub: [look.sub, c.t("ck.ts.stale", { ago })].filter(Boolean).join(", ") };
}

export type Reads = { ip?: IpRegion | null; sites?: SiteAccess | null; matrix?: Matrix | null; latency?: Latency | null; speed?: Speed | null };

export function countryTile(c: Ctx, ip: IpRegion | null | undefined): Tile {
  const { t, fmt } = c;
  const { head, r } = ipOf(ip, c.family);
  const geo = r?.geoDb;
  const has = !!geo && geo.answered > 0;
  let look = bare(c, head, has);
  if (!look) {
    if (!has) look = { word: t("ck.tv.nodata"), sub: "", dot: "off", tone: quiet, subTone: "" };
    else if (!geo.consensus) look = { word: t("ck.tv.tie"), sub: t("ck.ts.tie", { n: geo.answered }), dot: "warn", tone: "warn", subTone: "warn" };
    else {
      const same = !c.declared || geo.consensus.toUpperCase() === c.declared.toUpperCase();
      const votes = t("ck.ts.votes", { votes: geo.votes, answered: geo.answered });
      look = same
        ? { word: fmt.country(geo.consensus), flag: geo.consensus, sub: c.declared ? `${t("ck.ts.asDeclared")}, ${votes}` : votes, dot: "ok", tone: "", subTone: "" }
        : { word: fmt.country(geo.consensus), flag: geo.consensus, sub: t("ck.ts.butDeclared", { country: fmt.country(c.declared) }), dot: "warn", tone: "warn", subTone: "warn" };
    }
    look = aged(c, head, look);
  }
  return { id: "country", label: t("ck.tile.country"), ...look };
}

export function sitesTile(c: Ctx, s: SiteAccess | null | undefined): Tile {
  const { t } = c;
  const { head, r } = sitesOf(s, c.family);
  const groups = r?.groups ?? [];
  const answered = groups.reduce((n, g) => n + g.answered, 0);
  const has = answered > 0 && !!r?.controlOk;
  let look = bare(c, head, has);
  if (!look) {
    if (!has) look = { word: t("ck.tv.nodata"), sub: r && !r.controlOk ? t("ck.ts.noControl") : "", dot: "off", tone: quiet, subTone: "" };
    else {
      const open = groups.reduce((n, g) => n + g.available, 0);
      const geo = groups.reduce((n, g) => n + g.geoBlocked, 0);
      const share = open / answered;
      const worse = c.family === 6 && worseOnV6(s).length > 0;
      const base = geo > 0 ? t("ck.ts.sitesGeo", { a: open, n: answered, g: geo }) : t("ck.ts.sites", { a: open, n: answered });
      const sub = worse ? `${base}, ${t("ck.ts.sitesWorse")}` : base;
      look =
        share === 1
          ? { word: t("ck.tv.all"), sub, dot: "ok", tone: "", subTone: "" }
          : share >= 0.8
            ? { word: t("ck.tv.most"), sub, dot: "ok", tone: "", subTone: "" }
            : share >= 0.5
              ? { word: t("ck.tv.some"), sub, dot: "warn", tone: "warn", subTone: "warn" }
              : { word: t("ck.tv.few"), sub, dot: "crit", tone: "crit", subTone: "crit" };
    }
    look = aged(c, head, look);
  }
  return { id: "sites", label: t("ck.tile.sites"), ...look };
}

/** The targets a node in the country cuts or opens: the numbers of the fleet's view. */
export function outboundOf(m: Matrix | null | undefined) {
  const targets = m?.outbound?.targets ?? [];
  const tcp = targets.filter((x) => x.verdict !== "unknown");
  const cut = tcp.filter((x) => x.verdict === "blocked");
  return { targets, known: tcp, cut, open: tcp.filter((x) => x.verdict === "open"), nodes: new Set(targets.map((x) => x.nodeName)).size, ports: new Set(targets.map((x) => `${x.port}/${x.proto}`)).size };
}

export function portTile(c: Ctx, m: Matrix | null | undefined): Tile {
  const { t } = c;
  const inCountry = !!m?.outbound;
  if (inCountry) {
    const o = outboundOf(m);
    const head = m!.outbound!.head ?? neverRun("dpi_from_node", 4);
    let look = bare(c, head, o.known.length > 0);
    if (!look) {
      if (o.known.length === 0) look = { word: t("ck.tv.nodata"), sub: "", dot: "off", tone: quiet, subTone: "" };
      else if (o.cut.length > 0) {
        const first = o.cut[0]!;
        look = { word: t("ck.tv.part"), sub: t("ck.ts.cut", { what: `${first.nodeName} ${first.port}/${first.proto}` }) + (o.cut.length > 1 ? t("ck.ts.cutMore", { n: o.cut.length - 1 }) : ""), dot: "crit", tone: "crit", subTone: "crit" };
      } else look = { word: t("ck.tv.yes"), sub: t("ck.ts.fleetOpen", { open: o.open.length, n: o.known.length }), dot: "ok", tone: "", subTone: "" };
      look = aged(c, head, look);
    }
    return { id: "port", label: t("ck.tile.fleet"), ...look };
  }
  const head = m?.head ?? neverRun("tspu_reach", c.family);
  const main = mainPort(m?.summary ?? []);
  const has = !!main && main.answered > 0;
  let look = bare(c, head, (m?.sites.length ?? 0) > 0);
  if (!look) {
    if (!main) look = { word: t("ck.tv.nodata"), sub: "", dot: "off", tone: quiet, subTone: "" };
    else {
      const v = verdictOf(main.verdict);
      look = { word: t(v.tile), sub: has ? t("ck.ts.port", { open: main.open, n: main.answered }) : t("ck.ts.portFew"), dot: v.dot, tone: v.tone, subTone: v.tone === "mu" ? "" : v.tone };
    }
    look = aged(c, head, look);
  }
  return { id: "port", label: t("ck.tile.port", { country: countryIn(t, c.country) }), ...look };
}

/** The speed of a node is one number for the node, not one for each address family: the head says family 0, and IPv6 does not change it. */
export const speedHead = (s: Speed | null | undefined): Head => s?.head ?? neverRun("node_speed", 0);

/** "412 Mbit/s": the rate of a run, whole above 10 Mbit/s. */
export const mbitText = (c: Ctx, mbit: number) => c.fmt.mbit(mbit * 1e6);

/** The measuring point: the node of ours in Russia, by the name the panel gives (never its address). */
export const speedTargetName = (s: Speed | null | undefined) => s?.last?.targetName || s?.targetName || "";

/** The speed to the fleet's node in Russia: the rate of the newest run that finished well, and where to. The panel's own read of it is GetNodeSpeed. */
export function speedTile(c: Ctx, s: Speed | null | undefined): Tile {
  const { t } = c;
  const head = speedHead(s);
  const last = s?.last;
  const c4 = { ...c, family: 4 as const };
  const to = speedTargetName(s);
  let look: Look | null;
  if (!last && (head.state === "no_target" || s?.target === "no_target")) look = { word: t("ck.tv.notarget"), sub: t("ck.ts.notarget"), dot: "off", tone: quiet, subTone: "" };
  else if (!last && s?.target === "target_offline" && head.state === "never_run") look = { word: t("ck.tv.targetoff"), sub: t("ck.ts.targetoff"), dot: "warn", tone: "warn", subTone: "warn" };
  else look = bare(c4, head, !!last);
  if (!look) {
    if (!last) look = { word: t("ck.tv.nodata"), sub: "", dot: "off", tone: quiet, subTone: "" };
    else {
      const off = s?.target === "target_offline" || s?.target === "no_target";
      look = { word: mbitText(c, last.downMbitS), sub: off ? t("ck.ts.speedOff") : to ? t("ck.ts.speed", { name: to }) : "", dot: "ok", tone: "", subTone: off ? "warn" : "" };
    }
    look = aged(c, head, look);
  }
  return { id: "speed", label: t("ck.tile.speed"), ...look };
}

export function lossTile(c: Ctx, l: Latency | null | undefined): Tile {
  const { t, fmt } = c;
  const head = l?.head ?? neverRun("ping_map", c.family);
  const withPoints = (l?.groups ?? []).filter((g) => !g.noPoints);
  let look = bare(c, head, withPoints.length > 0);
  if (!look) {
    if (withPoints.length === 0) look = { word: t("ck.tv.nodata"), sub: t("ck.ts.noPoints"), dot: "off", tone: quiet, subTone: "" };
    else {
      const lossy = lossyGroups(l);
      if (lossy.length === 0) {
        // the nearest group that has points: the country for a node elsewhere, Europe for a node in it
        const near = withPoints.find((g) => g.id === (c.declared.toUpperCase() === c.country.toUpperCase() ? "europe" : "ru")) ?? withPoints[0]!;
        look = { word: t("ck.tv.lossNo"), sub: t("ck.ts.lossOk", { to: t(groupTo(near.id)), ms: near.rttAvgMs }), dot: "ok", tone: "", subTone: "" };
      } else {
        const worst = lossy[0]!;
        const lot = worst.lossPct >= LOT;
        look = {
          word: t(lot ? "ck.tv.lossLot" : "ck.tv.lossSome"),
          sub: t("ck.ts.lossOn", { n: worst.lossyPoints, m: worst.points, in: t(groupIn(worst.id)) }),
          dot: lot ? "crit" : "warn",
          tone: lot ? "crit" : "warn",
          subTone: lot ? "crit" : "warn",
        };
      }
    }
    look = aged(c, head, look);
  }
  void fmt;
  return { id: "loss", label: t("ck.tile.loss"), ...look };
}

/** A loss from this share of the packets is "a lot": red, not amber. The panel gives no threshold; 10 % is where a video call stops being usable. */
const LOT = 10;

export function tilesOf(c: Ctx, r: Reads): Tile[] {
  return [countryTile(c, r.ip), sitesTile(c, r.sites), portTile(c, r.matrix), speedTile(c, r.speed), lossTile(c, r.latency)];
}

// ---------------------------------------------------------------------------------------------------------------------------------
// The answer in words

export type Item = { id: string; tone: "bad" | "crit"; title: string; sub: string; go: string; section: Section; /** A node the item leads to instead of a section. */ node?: string };
export type Answer = { title: string; sub: string; items: Item[]; ok: string };

const capital = (s: string) => (s ? s[0]!.toLocaleUpperCase() + s.slice(1) : s);

export function answerOf(c: Ctx, r: Reads, tiles: readonly Tile[]): Answer {
  const { t, fmt } = c;
  const items: Item[] = [];
  const ok: string[] = [];
  const family = c.family === 6 ? "IPv6" : "IPv4";

  // the country: the databases say another one than the node is declared in
  const { head: ipHead, r: ipr } = ipOf(r.ip, c.family);
  const geo = ipr?.geoDb;
  if (geo && geo.answered > 0 && geo.consensus && c.declared && geo.consensus.toUpperCase() !== c.declared.toUpperCase() && (ipHead.state === "done" || ipHead.state === "partial" || ipHead.state === "stale")) {
    items.push({ id: "country", tone: "bad", title: t("ck.it.country.t", { seen: fmt.country(geo.consensus), declared: fmt.country(c.declared) }), sub: t("ck.it.country.s", { votes: geo.votes, answered: geo.answered }), go: t("ck.go.country"), section: "country" });
  } else if (geo && geo.consensus && geo.answered > 0) ok.push(t("ck.ok.country"));

  // the sites
  const sitesTileV = tiles.find((x) => x.id === "sites");
  // over IPv6 the people see fewer sites than over IPv4: the board's remark, with the three first by name
  const worse = c.family === 6 ? worseOnV6(r.sites) : [];
  if (sitesTileV && sitesTileV.dot === "ok" && sitesTileV.word !== t("ck.tv.none") && worse.length === 0) ok.push(t("ck.ok.sites"));
  if (worse.length > 0) {
    items.push({ id: "sites-v6", tone: "bad", title: t.n("ck.it.sites6.t", worse.length), sub: t("ck.it.sites6.s", { names: worse.slice(0, 3).map(siteName).join(", ") }), go: t("ck.go.sites"), section: "sites" });
  }

  // the port from the country, or the cut on the way out of it
  const m = r.matrix;
  if (m?.outbound) {
    const o = outboundOf(m);
    for (const x of o.cut.slice(0, 3)) {
      items.push({
        id: `cut-${x.nodeName}-${x.port}-${x.proto}`,
        tone: "crit",
        title: t("ck.it.ru.t", { node: x.nodeName, port: x.port, proto: x.proto }),
        sub: x.dpiHop > 0 ? t("ck.it.ru.s", { hop: x.dpiHop, node: x.nodeName }) : t("ck.it.ru.s0", { node: x.nodeName }),
        go: t("ck.go.open", { node: x.nodeName }),
        section: "port",
        node: x.nodeName,
      });
    }
    if (o.known.length > 0 && o.cut.length === 0) ok.push(t("ck.ok.fleet", { open: o.open.length, n: o.known.length }));
  } else {
    const main = mainPort(m?.summary ?? []);
    const head = m?.head;
    if (main && main.answered > 0 && head) {
      if (head.state === "stale") {
        items.push({ id: "port-stale", tone: "bad", title: t("ck.it.portStale.t", { country: countryIn(t, c.country), ago: fmt.ago(head.finishedUnix, c.nowS * 1000) }), sub: t("ck.it.portStale.s", { open: main.open, n: main.answered }), go: t("ck.go.port"), section: "port" });
      } else if (main.verdict === "partial") {
        items.push({ id: "port-part", tone: "bad", title: t("ck.it.portPart.t", { port: main.port }), sub: t("ck.it.portPart.s", { open: main.open, n: main.answered, dpi: main.dpiCut, to: main.timeout, from: countryIn(t, c.country) }), go: t("ck.go.port"), section: "port" });
      } else if (main.verdict === "bad") {
        items.push({ id: "port-bad", tone: "crit", title: t("ck.it.portBad.t", { port: main.port, country: countryIn(t, c.country) }), sub: t("ck.it.portBad.s", { open: main.open, n: main.answered, from: countryIn(t, c.country) }), go: t("ck.go.port"), section: "port" });
      } else if (main.verdict === "ok") ok.push(t("ck.ok.port", { country: countryIn(t, c.country) }));
    }
  }

  // the speed: a good one is a line of the answer, a slow one is not judged (the panel gives no threshold)
  if (r.speed?.last && r.speed.head?.state === "done") ok.push(t("ck.ok.speed", { speed: mbitText(c, r.speed.last.downMbitS), name: speedTargetName(r.speed) }));

  // the losses
  const l = r.latency;
  if (l?.head?.state === "unsupported") {
    items.push({ id: "loss-agent", tone: "bad", title: t("ck.it.lossOld.t"), sub: t("ck.it.lossOld.s"), go: t("ck.go.agent"), section: "loss" });
  } else {
    const lossy = lossyGroups(l);
    if (lossy.length > 0) {
      const w = lossy[0]!;
      const worst = w.worst;
      items.push({
        id: "loss",
        tone: w.lossPct >= LOT ? "crit" : "bad",
        title: t("ck.it.loss.t", { in: t(groupIn(w.id)) }),
        sub: t("ck.it.loss.s", { n: w.lossyPoints, m: w.points, name: worst?.name ?? "-", loss: `${fmt.num(worst?.lossPct ?? w.lossPct)}%` }),
        go: t("ck.go.loss"),
        section: "loss",
      });
    } else if ((l?.groups ?? []).some((g) => !g.noPoints) && l?.head?.state !== "stale") ok.push(t("ck.ok.loss"));
  }

  const n = items.length;
  const waiting = tiles.every((x) => x.dot === "off" || x.dot === "run" || x.dot === "sky");
  const running = tiles.some((x) => x.dot === "run" || x.dot === "sky");
  const title = !c.linked
    ? t("ck.ans.offline")
    : waiting && n === 0
      ? t(running ? "ck.ans.waiting" : "ck.ans.never")
      : n === 0
        ? t("ck.ans.zero")
        : n === 1
          ? t("ck.ans.one")
          : n === 2
            ? t("ck.ans.two")
            : t.n("ck.ans.n", n);
  return { title, sub: t("ck.ans.sub", { family }), items, ok: capital(ok.join(", ")) };
}

/** The section the tab opens on: the first with something wrong, else the first with a result, else the first. */
export function firstSection(tiles: readonly Tile[]): Section {
  return (tiles.find((x) => x.dot === "warn" || x.dot === "crit") ?? tiles.find((x) => x.dot === "ok") ?? tiles[0]!).id;
}

/** The count of the tab's badge: the remarks of the answer. */
export const remarks = (a: Answer) => a.items.length;
