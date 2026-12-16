import "./checks.css";
import { h, type Kid } from "./dom";
import { flag } from "./flag";
import { icon } from "./icons";
import { countryName, fitsNeed, fmtAgo, fmtNum, needOf, pickNeeds } from "./logic";
import type { Ctx } from "./state";
import type { CheckService, ServerChecks, ServerEntry } from "./types";
import { gap } from "./ui";

// "What opens on a server" (the boards V2DeskChk, V2DeskChkGpt, V2PhoneChk): the picker "what is the server for", the one line each row of
// the table folds to, the button that unfolds the row, and the unfolded part: the country the sites see, "from Russia", the speed to
// Moscow and a tile for each service. What the checks found is the server's, worded in the page's language; the page's own words around it
// are in i18n-feed.ts. A server nothing fresh is known of says "not checked". No address is drawn here: the checks carry none and this file
// reads none (the table's own name cell shows the server's domain, as it did before; nothing in this file does).

const brands: Record<string, string> = { youtube: "YouTube", discord: "Discord", telegram: "Telegram", chatgpt: "ChatGPT", netflix: "Netflix", instagram: "Instagram", spotify: "Spotify" };

/** The word on a chip of the picker: the page's own for "any" and "ru", the brand for a service, the need itself for one the page has not heard of. */
const needLabel = (c: Pick<Ctx, "t">, need: string) => c.t.ckNeed[need] ?? brands[need] ?? need;

/** The picker over the table: a chip for each need, and under it what fits ("3 of 11 fit, the rest are dimmed"). null while the server offers no picks. */
export function needBar(c: Ctx, all: ServerEntry[]): HTMLElement | null {
  const { d, s, a, t } = c;
  const offered = pickNeeds(d);
  if (offered.length === 0) return null;
  const needs = ["any", ...offered.filter((n) => n !== "any")];
  const cur = needOf(d, s.need);
  const fit = all.filter((x) => fitsNeed(d, cur, x)).length;
  return h(
    "div",
    { class: "u-need" },
    h("span", { class: "u-nl", id: "ck-need" }, t.ckNeedL),
    h(
      "div",
      { class: "u-nc", role: "group", "aria-labelledby": "ck-need" },
      ...needs.map((n) => h("button", { type: "button", "aria-pressed": n === cur, "data-k": `need-${n}`, on: { click: () => a.need(n) } }, needLabel(c, n))),
    ),
    h("span", { class: "u-nt", role: "status" }, cur === "any" ? t.ckHint : fit > 0 ? t.ckFit(fit, all.length) : t.ckFitNone),
  );
}

/** Does the row stand back? Only while the picker is on a need the server does not fit. */
export const dimmed = (c: Ctx, x: ServerEntry): boolean => !fitsNeed(c.d, needOf(c.d, c.s.need), x);

/** Is this server's row unfolded? */
export const isOpen = (c: Pick<Ctx, "s">, x: ServerEntry): boolean => x.id !== "" && c.s.open === x.id;

/** The class of the dot of a summary: the server's tone; a server with no checks is quiet. */
const dotOf = (x: ServerEntry): string => (x.checks ? ({ ok: "", warn: "warn", ru: "ru", unknown: "unk" } as const)[x.checks.summary.tone] : "unk");

/** The text of the summary: the server's; "not checked" for a server it knows nothing of (or one it sent no words for). */
export const summaryText = (c: Pick<Ctx, "t">, x: ServerEntry): string => x.checks?.summary.text || c.t.ckNone;

/** The one line a row folds to, with its dot. */
export const summaryCell = (c: Ctx, x: ServerEntry): HTMLElement => h("span", { class: `u-ckt ${dotOf(x)}`.trim() }, h("i", { "aria-hidden": "true" }), h("span", null, summaryText(c, x)));

export const panelId = (x: ServerEntry) => `ck-${x.id}`;

/** The button of the computer's row that unfolds it ("Details" / "Collapse"). */
export function moreButton(c: Ctx, x: ServerEntry, label: string): HTMLElement {
  const { a, t } = c;
  const open = isOpen(c, x);
  const word = open ? t.ckLess : t.ckMore;
  return h(
    "button",
    { class: "u-more", type: "button", "aria-expanded": open, "aria-controls": open ? panelId(x) : false, "aria-label": `${word}: ${label}`, "data-k": `ckm-${x.id}`, on: { click: () => a.server(x.id) } },
    word,
    icon("chev"),
  );
}

/** The words under a row of a phone: the summary and "Details" / "Collapse" (the whole row is the button). */
export function phoneLine(c: Ctx, x: ServerEntry): HTMLElement {
  const open = isOpen(c, x);
  return h("span", { class: "u-ckl" }, summaryCell(c, x), h("span", { class: "u-mp" }, open ? c.t.ckLess : c.t.ckMore));
}

// ---- the unfolded part ----

const glyphs: Record<string, string> = { y: "M2.5 6.2l2.3 2.3 4.7-5", n: "M3 3l6 6M9 3l-6 6", p: "M3 6h6", u: "M6 6h.01" };
const svgNs = "http://www.w3.org/2000/svg";

/** The mark of a service: a tick (opens), a dash (partly), a cross (won't open), a dot (not checked). Drawn, not coloured only: the word is beside it. */
function glyph(kind: "y" | "p" | "n" | "u"): HTMLElement {
  const svg = document.createElementNS(svgNs, "svg");
  svg.setAttribute("viewBox", "0 0 12 12");
  const path = document.createElementNS(svgNs, "path");
  path.setAttribute("d", glyphs[kind]!);
  svg.append(path);
  return h("span", { class: `ck-g ${kind}`, "aria-hidden": "true" }, svg);
}

const kindOf = (s: CheckService): "y" | "p" | "n" | "u" => (s.state === "open" ? "y" : s.state === "partial" ? "p" : s.state === "closed" ? "n" : "u");

function service(s: CheckService): HTMLElement {
  const k = kindOf(s);
  return h("div", { class: `u-sv ${k}`, role: "listitem" }, glyph(k), h("span", null, s.name), h("small", null, s.text));
}

function facts(c: Ctx, x: ServerEntry, k: ServerChecks): HTMLElement {
  const { s, t } = c;
  const own = x.country_code;
  const seen = k.seen_country;
  const seenName = seen ? countryName(seen, s.lang) || seen : "";
  const ownName = own ? countryName(own, s.lang) || own : "";
  const ru = k.ru;
  const warn = ru.state === "part" || ru.state === "bad";
  return h(
    "div",
    { class: "u-sxf" },
    h(
      "div",
      null,
      h("span", null, t.ckSeen),
      h("b", null, seen && flag(c, { country_code: seen, place: "", label: "" }, true), seenName || t.ckSeenNone),
      seen && own && seen !== own && h("em", null, t.ckSeenDiff(ownName)),
    ),
    h("div", null, h("span", null, t.ckRuL), h("b", { class: warn ? "warn" : "" }, ru.text || t.ckNone), h("em", null, t.ckRuHint[ru.state] ?? "")),
    h(
      "div",
      null,
      h("span", null, t.ckSpeedL),
      k.speed.state === "ok" ? h("b", null, h("span", { class: "mono", dir: "ltr" }, fmtNum(k.speed.mbit_s, s.lang)), " ", h("span", { dir: "ltr" }, t.ckMbit)) : h("b", { class: "u-dim" }, "—"),
      h("em", null, k.speed.state === "ok" ? t.ckWeekly : t.ckNoSpeed),
    ),
  );
}

/**
 * The unfolded part of a row: what the checks found of the server, or that nothing is known of it. `dns`: the button of the server's DNS
 * for a phone, whose row is the button that unfolds this (a computer has the pencil on its row).
 */
export function checksPanel(c: Ctx, x: ServerEntry, label: string, dns: Kid): HTMLElement {
  const { s, t, support } = c;
  const k = x.checks;
  const kids: Kid[] = [];
  if (k) {
    const lead = k.checked_unix > 0 ? t.ckChecked(fmtAgo(k.checked_unix, s.lang)) : "";
    const ask = support !== "" ? t.ckAsk : "";
    const note = lead && ask ? `${lead}${gap(lead)}${ask}` : lead || ask;
    kids.push(facts(c, x, k), h("div", { class: "u-sxs", role: "list", "aria-label": t.ckListAria }, ...k.services.map(service)), note && h("p", { class: "u-sxn" }, note));
  } else kids.push(h("p", { class: "u-sxn" }, t.ckNoData));
  kids.push(dns);
  return h("div", { class: "u-sx", id: panelId(x), role: "region", "aria-label": t.ckOf(label) }, ...kids);
}
