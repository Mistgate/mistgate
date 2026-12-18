import "./feed.css";
import { h, type Kid } from "./dom";
import { icon } from "./icons";
import { fmtDate } from "./logic";
import type { Ctx } from "./state";
import type { Announcement, FaqGroup, FaqItem, MgData, Release } from "./types";

// What the server writes for the person, drawn after the boards ("Анонсы", "Что нового", "Вопросы и ответы"): the owner's announcements
// with the newest on top of the page, the panel's release notes, the questions as an accordion with a search. Every text is the server's, in
// the page's language, and only ever goes in as text; the page's own words around them are in i18n-feed.ts. A block with nothing to say is not
// drawn. None of it holds an address: the server never sends one here (the tests of feed.test.ts look).

/** The text the closed banner is remembered under: the first announcement (its id too, so an edited one shows again), else the owner's one text. */
export const bannerText = (d: MgData): string => {
  const a = d.announcements[0];
  return a ? `${a.id}\n${a.title}\n${a.text}` : d.announcement;
};

/** The chip of a tag: the owner's tags are fixed (new, work, important, servers, update); a tag the page does not know has no chip. */
const tagClass: Record<string, string> = { new: "new", work: "work", important: "imp", servers: "dir", update: "" };

function tagChip(c: Pick<Ctx, "t">, tag: string): HTMLElement | null {
  const label = c.t.fdTags[tag];
  return label ? h("span", { class: `u-tag${tagClass[tag] ? ` ${tagClass[tag]}` : ""}` }, label) : null;
}

const calm = () => typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;

/** The way from the banner to the list: scrolls to "Анонсы" and puts the keyboard there. */
function toNews() {
  const el = document.getElementById("u-news");
  if (!el) return;
  el.scrollIntoView({ block: "start", behavior: calm() ? "auto" : "smooth" });
  el.focus({ preventScroll: true });
}

/** The banner on top (the board's .u-ann): the first announcement, its tag and date, the way to the list, a cross. null when closed or none. */
export function announcementBanner(c: Ctx): HTMLElement | null {
  const { d, s, a, t } = c;
  const x = d.announcements[0];
  if (!x || s.annClosed || !d.options.show_announcement) return null;
  const first = x.text.split("\n").find((l) => l.trim()) ?? "";
  return h(
    "section",
    { class: "u-ann", role: "status", "aria-label": t.annAria },
    h("span", { class: "tl", "aria-hidden": "true" }, icon("megaphone", 20)),
    h(
      "div",
      { class: "tx" },
      h("p", { class: "t" }, h("b", null, x.title), tagChip(c, x.tag)),
      h("p", { class: "m" }, x.date_unix > 0 && h("span", null, icon("clock"), fmtDate(x.date_unix, s.lang)), first && h("span", { class: "cl" }, first)),
    ),
    h("button", { class: "u-btn only-w", type: "button", "data-k": "ann-more", on: { click: toNews } }, t.fdMore),
    h("button", { class: "u-ic", type: "button", "data-k": "ann-x", "aria-label": t.hideAnn, on: { click: () => a.closeAnn() } }, icon("close", 16)),
  );
}

function announcementRow(c: Ctx, x: Announcement): HTMLElement {
  const { s, t } = c;
  return h(
    "article",
    { class: `u-nw${x.pinned ? " pin" : ""}` },
    h(
      "p",
      { class: "dt" },
      x.pinned && h("span", { class: "u-pin" }, icon("pin"), t.fdPinned),
      x.date_unix > 0 && h("span", null, fmtDate(x.date_unix, s.lang)),
      tagChip(c, x.tag),
    ),
    h("div", null, h("h3", null, x.title), x.text && h("p", { class: "tx2" }, x.text)),
  );
}

/** "Анонсы": a card with a row for each announcement, the pinned ones first (the server's order). */
function announcementsBlock(c: Ctx): HTMLElement | null {
  const { d, t } = c;
  if (d.announcements.length === 0 || !d.options.show_announcement) return null;
  return h(
    "div",
    { class: "col" },
    h("h2", { class: "u-h2s", id: "u-news", tabindex: "-1" }, t.fdAnnT),
    h("section", { class: "u-card u-news", "aria-labelledby": "u-news" }, ...d.announcements.map((x) => announcementRow(c, x)), h("p", { class: "u-foot2" }, t.fdAnnFoot)),
  );
}

function releaseRow(c: Ctx, r: Release): HTMLElement {
  const { s, t } = c;
  return h(
    "article",
    { class: "u-nw" },
    h("p", { class: "dt" }, h("span", { class: "ver" }, r.version), r.published_unix > 0 && h("span", null, fmtDate(r.published_unix, s.lang))),
    h(
      "div",
      null,
      r.title && h("h3", null, r.title),
      h("ul", { class: "u-chg" }, ...r.changes.map((x) => h("li", null, h("span", { class: `u-tag${x.kind === "chg" ? "" : ` ${x.kind}`}` }, t.fdKinds[x.kind] ?? x.kind), h("span", null, x.text)))),
    ),
  );
}

/** "Что нового": the panel's own release notes, a card with a row for each version. */
function whatsNewBlock(c: Ctx): HTMLElement | null {
  const { d, t } = c;
  if (d.whats_new.length === 0) return null;
  return h(
    "div",
    { class: "col" },
    h("h2", { class: "u-h2s", id: "u-log" }, t.fdNewsT),
    h(
      "section",
      { class: "u-card u-news", "aria-labelledby": "u-log" },
      ...d.whats_new.map((r) => releaseRow(c, r)),
      h("p", { class: "u-foot2" }, t.fdNewsFoot, h("a", { href: "https://github.com/Mistgate/mistgate/releases", target: "_blank", rel: "noopener noreferrer" }, t.fdNewsLink)),
    ),
  );
}

// ---- the questions ----

/** An answer as the server writes it: lines, a line that starts with "- " is a bullet. Text nodes only. */
export function answerOf(text: string): HTMLElement {
  const out: HTMLElement[] = [];
  let bullets: HTMLElement[] = [];
  const flush = () => {
    if (bullets.length > 0) out.push(h("ul", { class: "u-bul" }, ...bullets));
    bullets = [];
  };
  for (const line of text.split("\n")) {
    const l = line.trim();
    if (!l) continue;
    if (l.startsWith("- ")) bullets.push(h("li", null, l.slice(2).trim()));
    else {
      flush();
      out.push(h("p", null, l));
    }
  }
  flush();
  return h("div", { class: "ans" }, ...out);
}

/** The groups that have a question with every word of the query (in the question or the answer), as the person typed it. */
export function faqFiltered(groups: FaqGroup[], query: string): FaqGroup[] {
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) return groups;
  const hit = (i: FaqItem) => {
    const hay = `${i.q}\n${i.a}`.toLowerCase();
    return words.every((w) => hay.includes(w));
  };
  return groups.flatMap((g) => {
    const items = g.items.filter(hit);
    return items.length > 0 ? [{ ...g, items }] : [];
  });
}

/**
 * "Вопросы и ответы": a search and the groups as cards, a question opens its answer (one open at a time). Opening and typing draw this
 * block only (the page is not drawn again: it would drop the cursor); what is open and typed is kept in the page's state, so a change of
 * language or theme keeps it.
 */
function faqBlock(c: Ctx): HTMLElement | null {
  const { d, s, t, support } = c;
  if (d.faq.length === 0) return null;
  const box = h("div", { class: "u-faqbox" });
  const draw = (focus = "") => {
    const groups = faqFiltered(d.faq, s.faqQ);
    box.replaceChildren(
      groups.length === 0
        ? h("p", { class: "u-card u-empty", role: "status" }, t.fdFaqNone(support !== ""))
        : h(
            "div",
            { class: "u-faq" },
            ...groups.map((g) =>
              h(
                "section",
                { class: "u-card", "aria-label": g.title || false },
                g.title && h("p", { class: "u-qh" }, g.title),
                ...g.items.map((i) => {
                  const open = s.faq === i.id;
                  return h(
                    "div",
                    { class: `u-q${open ? " on" : ""}` },
                    h(
                      "button",
                      { type: "button", "aria-expanded": open, "aria-controls": open ? `faq-${i.id}` : false,"data-k": `faq-${i.id}`, on: { click: () => ((s.faq = open ? "" : i.id), draw(`faq-${i.id}`)) } },
                      h("span", null, i.q),
                      icon("chev"),
                    ),
                    open && (() => {
                      const a = answerOf(i.a);
                      a.id = `faq-${i.id}`;
                      a.setAttribute("role", "region");
                      a.setAttribute("aria-label", i.q);
                      return a;
                    })(),
                  );
                }),
              ),
            ),
          ),
    );
    if (focus) box.querySelector<HTMLElement>(`[data-k="${focus}"]`)?.focus({ preventScroll: true });
  };
  const input = h("input", { type: "search", placeholder: t.fdFaqSearch, "aria-label": t.fdFaqSearch, "data-k": "faq-q", autocomplete: "off", enterkeyhint: "search", spellcheck: "false" });
  input.value = s.faqQ;
  input.addEventListener("input", () => {
    s.faqQ = input.value;
    draw();
  });
  draw();
  return h("div", { class: "col" }, h("div", { class: "u-hrow" }, h("h2", { class: "u-h2s" }, t.fdFaqT), h("label", { class: "u-search" }, icon("search"), input)), box);
}

/**
 * What stands under the tabs: the announcements and the release notes side by side, the questions, and the help card "Не нашли ответ" of the page
 * (`help`, null: none) last. null when there is nothing.
 */
export function belowTabs(c: Ctx, help: HTMLElement | null): HTMLElement | null {
  const news = announcementsBlock(c);
  const log = whatsNewBlock(c);
  const kids: Kid[] = [(news || log) && h("div", { class: `u-row2${news && log ? "" : " one"}` }, news, log), faqBlock(c), help];
  return kids.some(Boolean) ? h("div", { class: "u-below" }, ...kids) : null;
}
