import { checksPanel, dimmed, isOpen, moreButton, needBar, panelId, phoneLine, summaryCell, summaryText } from "./checks";
import { h, type Kid } from "./dom";
import { flag } from "./flag";
import { icon } from "./icons";
import {
  canChooseDns,
  canChooseLinkDns,
  showsLinkDns,
  dnsDefault,
  dnsPresetOf,
  hasChecks,
  hasKeys,
  hasLink,
  keyAppName,
  LINK,
  linkAppName,
  countryName,
  presetName,
  serverName,
  serverNote,
  serverNum,
  serversOf,
  serverTitle,
  showsKeyDns,
  usesKeys,
} from "./logic";
import type { Ctx } from "./state";
import type { LoadLevel, Platform, ServerEntry } from "./types";

// The servers of the person, as the board draws them: a card with a table (a computer) or a list of rows (a phone). The bar over it
// says whether the servers work, how busy they are, and (for the apps that use the link) which DNS they get, with the way to
// change it. A row: the flag and the name, how busy the server is, the route (through a node in another country, the spare
// WARP exit, or direct), the DNS of its AmneziaVPN keys with a pencil. The legend under the table says what the marks mean.
// The page does not switch servers: the apps do. Two DNS choices, never mixed up: the apps that use the link have one DNS for all
// servers (the bar), the keys have one per server (a row); both are chosen in a window (dlg-dns.ts), where what happens next is said.

const fills: Record<LoadLevel, number> = { low: 1, medium: 2, high: 3 };
const rank: Record<LoadLevel, number> = { low: 0, medium: 1, high: 2 };

export { flag };

/** "In the app": the names the apps show this server under, without repeats. */
const appNamesOf = (s: ServerEntry): string[] => [...new Set((s.connections.some((x) => x.way === "link" && x.app_name) ? s.connections.filter((x) => x.way === "link").map((x) => x.app_name) : s.app_names).filter(Boolean))];

/** How a server is reached, besides the plain way: the countries of the nodes it is entered through, the spare WARP exit. */
function routeOf(x: ServerEntry) {
  const vias = [...new Set(x.connections.filter((k) => k.relay).map((k) => (k.via ?? "").toUpperCase()))];
  return { vias, warp: x.connections.some((k) => k.exit === "warp"), plain: x.connections.length > 0 && !x.connections.some((k) => k.relay || k.exit === "warp") };
}

/** The route marks of a row (the board's .u-tag): "through RU", WARP and, when there is nothing else, "direct" (a phone has no such mark). */
function tags(c: Ctx, x: ServerEntry, phone: boolean): HTMLElement[] {
  const { t } = c;
  const r = routeOf(x);
  return [
    ...r.vias.map((cc) => h("span", { class: "u-tag ru", title: t.viaHint(cc) }, t.chipVia(cc))),
    r.warp && h("span", { class: "u-tag warp", title: t.exitHint }, t.chipExit),
    !phone && r.plain && h("span", { class: "u-tag dir" }, t.dirTag),
  ].filter((k): k is HTMLElement => !!k);
}

/** What the DNS cell of a row says: the preset the server's keys get, or that it is one for all. "" for a server that does not answer. */
function dnsText(c: Ctx, x: ServerEntry): string {
  const { d, s, t } = c;
  if (!x.online) return "";
  const preset = x.dns && showsKeyDns(d, x) ? dnsPresetOf(d, x.dns.effective || dnsDefault(x.dns)) : undefined;
  return preset ? presetName(preset, s.lang) : t.dnsShared;
}

const meter = (level: LoadLevel) => h("span", { class: `u-meter${level === "high" ? " hi" : ""}`, "aria-hidden": "true" }, ...[1, 2, 3].map((n) => h("i", { class: n <= fills[level] ? "f" : "" })));

/**
 * The name cell of a row: the flag, then the country and what tells the server from the others, under them the address (when the
 * owner shows it; a server with none to show says why), and, on a phone, the line under it.
 * With the checks on, the cell of a computer's row is the button that unfolds it (`toggle`), and a phone's name carries the line under it (`under`).
 */
function nameCell(c: Ctx, x: ServerEntry, phone: boolean, o: { toggle?: boolean; under?: Kid } = {}): HTMLElement {
  const { t, a } = c;
  const names = appNamesOf(x);
  const open = isOpen(c, x);
  const note = serverNote(x, c.s.lang);
  return h(
    o.toggle ? "button" : phone ? "span" : "div",
    {
      class: "u-name",
      title: names.length > 0 ? `${t.inApp}: ${names.join(", ")}` : false,
      ...(o.toggle ? { type: "button", "aria-expanded": open, "aria-controls": open ? panelId(x) : false, "data-k": `ck-${x.id}`, on: { click: () => a.server(x.id) } } : {}),
    },
    flag(c, x, phone),
    h(
      "span",
      { class: "nx" },
      h("span", { class: "l1" }, ...serverLine(c, x)),
      x.host && h("span", { class: "dom", title: x.host }, x.host),
      note && h("span", { class: "dom no" }, note),
      o.under,
    ),
  );
}

/**
 * The name of a server as every list of the page writes it: the country, then the owner's place, or, with no place, the number among
 * the twins of its country ("DE-2": the same in every list, it is counted over all the person's servers); the node's own code
 * ("DE-1") instead of both when the owner shows the node names. Kids of a line, not a node.
 */
export function serverLine(c: Pick<Ctx, "d" | "s">, x: ServerEntry): Kid[] {
  const n = serverName(x, c.s.lang);
  const num = serverNum(c.d, x);
  return [h("span", null, h("bdi", null, n.country)), n.place && !x.node_name && h("small", null, h("bdi", null, n.place)), num && h("span", { class: "id" }, num)];
}

/** How busy the server is: three bars and a word, a dash when its level is unknown, "not answering" for a server that is down. */
function loadCell(c: Ctx, x: ServerEntry, extra = ""): HTMLElement {
  const { t } = c;
  return x.online
    ? h("div", { class: `u-load${x.load === "high" ? " hi" : ""}${extra}` }, ...(x.load ? [meter(x.load), t.loadLevel[x.load]] : [h("span", { class: "u-dim" }, "—")]))
    : h("div", { class: `u-load${extra}` }, h("i", { class: "u-dot off" }), t.down);
}

/** The pencil of a row (and the whole row of a phone) opens the DNS window for this server: its keys' DNS can be chosen. */
const editable = (c: Ctx, x: ServerEntry) => x.online && canChooseDns(c.d, x);

function deskRow(c: Ctx, x: ServerEntry, dnsCol: boolean, ck = false): HTMLElement {
  const { t, a } = c;
  const label = serverTitle(c.d, x, c.s.lang);
  const pencil = editable(c, x) && h("button", { class: "u-ic", type: "button", "data-k": `dns-${x.id}`, "aria-label": t.dnsEditAria(label), on: { click: () => a.dns.open(x.id) } }, icon("pencil"));
  const route = h("div", null, ...(x.online ? tags(c, x, false) : [h("span", { class: "u-dim" }, t.downS)]));
  const dns = dnsCol && h("span", { class: `u-dns${ck ? " c-dns" : ""}` }, h("bdi", null, dnsText(c, x)));
  // the checks add the column "what opens" after the name, and one more cell at the end: the pencil and the button that unfolds the row
  if (ck) return h("div", { class: `u-tr u-ck only-w${x.online ? "" : " off"}` }, nameCell(c, x, false, { toggle: true }), summaryCell(c, x), loadCell(c, x, " c-load"), route, dns, h("span", { class: "c-act" }, pencil, moreButton(c, x, label)));
  return h("div", { class: `u-tr only-w${x.online ? "" : " off"}` }, nameCell(c, x, false), loadCell(c, x), route, dns, dnsCol && h("span", null, pencil));
}

function phoneRow(c: Ctx, x: ServerEntry, ck = false): HTMLElement {
  const { t, a } = c;
  const label = serverTitle(c.d, x, c.s.lang);
  const state = x.online ? [t.up, x.load ? t.srvLoad(t.loadLevel[x.load]) : ""].filter(Boolean).join(t.listSep) : t.down;
  const marks = x.online ? tags(c, x, true) : [];
  const kids: Kid[] = [nameCell(c, x, true, ck ? { under: phoneLine(c, x) } : {}), marks.length > 0 && h("span", { class: "tgs" }, ...marks), x.online ? x.load && meter(x.load) : h("span", { class: "u-dim" }, t.down)];
  const edit = editable(c, x);
  // the row is named by its label, so the address (or why there is none) is said there; .adr: it has a line of its own (sub-b.css)
  const line = x.host || serverNote(x, c.s.lang);
  const aria = `${[label, line].filter(Boolean).join(", ")}: ${state}`;
  const cls = `u-sr only-m${line ? " adr" : ""}${x.online ? "" : " off"}`;
  // with the checks the row is the button that unfolds it; the DNS is asked for in the unfolded part
  if (ck) {
    const chev = icon("chev");
    chev.classList.add("chv");
    const open = isOpen(c, x);
    return h("button", { class: cls, type: "button", "aria-expanded": open, "aria-controls": open ? panelId(x) : false, "aria-label": `${aria}. ${summaryText(c, x)}`, "data-k": `ckp-${x.id}`, on: { click: () => a.server(x.id) } }, ...kids, chev);
  }
  if (!edit) return h("div", { class: cls, role: "group", "aria-label": aria }, ...kids);
  const chev = icon("next");
  chev.classList.add("chv");
  return h("button", { class: cls, type: "button", "data-k": `dns-m-${x.id}`, "aria-label": `${aria}. ${t.dnsEditAria(label)}`, on: { click: () => a.dns.open(x.id) } }, ...kids, chev);
}

/** The servers whose row has a DNS for the keys. */
const keyDnsServers = (c: Ctx) => serversOf(c.d).filter((x) => x.online && showsKeyDns(c.d, x));

/** The link app the titles name: the one the page puts first on this device. */
const linkApp = (c: Ctx) => linkAppName(c.d, (c.s.amz.here || null) as Platform | null);

/**
 * The DNS of the apps that use the link, one for all servers (the bar's right side: the board's "DNS for all" with "Change for
 * all"). Shown to a person who uses the link apps when the owner offers a choice, or when the keys have DNS of their own on
 * the rows, so the two are told apart. The button is there only when the choice can be made (not in the owner's preview).
 */
function linkDns(c: Ctx): { name: string; can: boolean } | null {
  const { d, s } = c;
  if (!d.dns || !d.access.happ) return null;
  if (!showsLinkDns(d) && keyDnsServers(c).length === 0) return null;
  const preset = dnsPresetOf(d, d.dns.link.effective || d.dns.link.default);
  return preset ? { name: presetName(preset, s.lang), can: canChooseLinkDns(d) } : null;
}

/** The bar over the table: how many servers work and how busy they are; the DNS of the link apps. */
function bar(c: Ctx, all: ServerEntry[]): HTMLElement {
  const { t, a } = c;
  const up = all.filter((x) => x.online);
  const busiest = up.reduce<LoadLevel | null>((m, x) => (x.load && (m === null || rank[x.load] > rank[m]) ? x.load : m), null);
  const tone = up.length === 0 ? " off" : up.length < all.length ? " warn" : "";
  const link = linkDns(c);
  const app = linkApp(c);
  const aria = `${t.dnsChange}: ${t.dnsLinkT(app)}`;
  return h(
    "div",
    { class: "u-bar" },
    h("p", { class: "l" }, h("span", { class: `u-dot${tone}` }), up.length === all.length ? t.srvAllUp : up.length === 0 ? t.srvNoneUp : t.srvSomeUp(up.length, all.length), busiest && h("span", null, `· ${t.srvLoad(t.loadLevel[busiest])}`)),
    link &&
      h(
        "p",
        { class: "r" },
        h("span", { class: "only-w" }, `${t.barLink}: `, h("b", null, h("bdi", null, link.name))),
        h("span", { class: "only-m" }, `${t.barLinkShort}: `, h("b", null, h("bdi", null, link.name))),
        link.can && h("button", { class: "u-btn only-w", type: "button", "data-k": "dns-link", "aria-label": aria, on: { click: () => a.dns.open(LINK) } }, t.dnsAll),
        link.can && h("button", { class: "u-btn quiet only-m", type: "button", "data-k": "dns-link-m", "aria-label": aria, on: { click: () => a.dns.open(LINK) } }, t.dnsChange),
      ),
  );
}

/** Under the list: a server that is very busy suggests the calmest other one, if there is one. */
function busyNote(c: Ctx, all: ServerEntry[]): HTMLElement | null {
  const { t, s } = c;
  const up = all.filter((x) => x.online);
  const busy = up.find((x) => x.load === "high");
  if (!busy) return null;
  const calm = up.find((x) => x.load === "low") ?? up.find((x) => x.load === "medium");
  const text = calm ? t.busyTry(serverTitle(c.d, busy, s.lang), serverTitle(c.d, calm, s.lang)) : t.busyAll(serverTitle(c.d, busy, s.lang));
  return h("p", { class: "u-busy", role: "status" }, icon("warn"), text);
}

/** The legend: what the ways and the marks mean, only for what this person's servers have. */
function legend(c: Ctx, all: ServerEntry[]): HTMLElement | null {
  const { d, t, s } = c;
  const live = all.filter((x) => x.online);
  const link = d.access.happ || live.some(hasLink);
  const key = usesKeys(d) && live.some(hasKeys);
  const app = keyAppName(d, null);
  const ways = link && key ? t.ntBoth(app) : link ? t.ntLink : key ? t.ntKey(app) : null;
  const vias = [...new Set(live.flatMap((x) => routeOf(x).vias))];
  const warp = live.some((x) => routeOf(x).warp);
  const mihomo = live.flatMap((x) => x.connections.filter((k) => k.way === "link"));
  const item = (head: Kid, text: string) => h("p", null, h("b", null, head), text);
  const items = [
    ways && item(ways[0], ways[1]),
    vias.length > 0 && item(h("span", { class: "u-tag ru" }, t.chipVia(vias.length === 1 ? vias[0]! : "")), vias.length === 1 && vias[0] === "RU" ? t.ntRu : t.ntVia(vias.filter(Boolean).map((cc) => countryName(cc, s.lang) || cc).join(", "))),
    warp && item(h("span", { class: "u-tag warp" }, t.chipExit), t.ntWarp),
    mihomo.some((k) => k.mihomo_only) && h("p", null, t.mihomoOnly(mihomo.every((k) => k.mihomo_only) && !live.some(hasKeys))),
  ].filter((k): k is HTMLParagraphElement => !!k);
  return items.length > 0 ? h("div", { class: "u-note" }, ...items) : null;
}

/** The servers: one card, a table on a computer and a list on a phone (both are in the tree; sub-b.css shows one). */
export function serversSection(c: Ctx): Kid[] {
  const { d, t } = c;
  const all = serversOf(d);
  if (all.length === 0) return [h("section", { class: "u-card", "aria-label": t.serversT }, h("p", { class: "u-empty" }, t.srvNone))];
  // the DNS of the keys is a column only for a person whose servers have one
  const dnsCol = all.some((x) => showsKeyDns(d, x));
  // what opens on a server: when the checks know anything of a server, the table has the column, the picker and the rows that unfold; else it is the old one
  const ck = hasChecks(d);
  const rows = ck ? all.map((x, i) => checkedRow(c, x, dnsCol, i)) : [...all.map((x) => deskRow(c, x, dnsCol)), ...all.map((x) => phoneRow(c, x))];
  return [
    h(
      "section",
      { class: `u-card u-tbl${dnsCol ? "" : " k3"}${ck ? " ck" : ""}`, "aria-label": t.serversT },
      bar(c, all),
      ck && needBar(c, all),
      h(
        "div",
        { class: `u-tr u-th only-w${ck ? " u-ck" : ""}` },
        h("span", null, t.thServer),
        ck && h("span", null, t.ckCol),
        h("span", { class: ck ? "c-load" : undefined }, t.loadK),
        h("span", null, t.thRoute),
        dnsCol && h("span", { class: ck ? "c-dns" : undefined }, t.thDns),
        (dnsCol || ck) && h("span", null),
      ),
      ...rows,
      busyNote(c, all),
      legend(c, all),
    ),
  ];
}

/** One server with the checks on: its row for a computer and for a phone, and under them the part that unfolds. */
function checkedRow(c: Ctx, x: ServerEntry, dnsCol: boolean, i: number): HTMLElement {
  const { t, a } = c;
  const label = serverTitle(c.d, x, c.s.lang);
  const open = isOpen(c, x);
  // a phone has no pencil on the row (the row unfolds): the DNS is asked for in the unfolded part
  const dns = editable(c, x) && h("button", { class: "u-btn only-m", type: "button", "data-k": `dns-x-${x.id}`, "aria-label": t.dnsEditAria(label), on: { click: () => a.dns.open(x.id) } }, icon("pencil"), t.dnsChange);
  return h(
    "div",
    { class: `u-sw${dimmed(c, x) ? " dim" : ""}${open ? " open" : ""}`, style: { "--ri": String(i) } },
    deskRow(c, x, dnsCol, true),
    phoneRow(c, x, true),
    open && checksPanel(c, x, label, dns),
  );
}
