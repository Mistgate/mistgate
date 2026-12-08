// The roadmap of roadmap/status: a ```roadmap block of YAML inside the page, so the English and Russian pages stay ordinary
// Markdown pages and the parity test can compare their roadmaps (roadmapShape). The site turns the block into a rail of
// phases, a filter by admin section and a row per card (roadmapTokens, a core rule of markdown.mjs); the wiki and
// anything else that reads Markdown get the same content as plain headings and lists (expandRoadmap).
//
// - status: released | now | next | later | goal     one per phase, in order; the phase's h2 is its title
//   title: Next
//   meta: v0.1.0 – v0.1.36                            optional, a short line under the title in the rail
//   lead: One paragraph.                              optional, inline Markdown
//   cards:
//     - title: Card title                             an h3 (in search, not in the table of contents)
//       section: nodes                                the admin section it belongs to (named in the row, what the filter reads), or
//       icon: globe                                   a card of no section (the site draws no icon; any filter hides the row)
//       release: v0.1.36                              optional version, in the accent
//       tag: Preview                                  optional word
//       current: true                                 optional, the card of the current release
//       text: One paragraph.                          optional, inline Markdown
//       points: [Inline Markdown, ...]                optional bullet list
import YAML from "yaml";
import { icon, NAV } from "./icons.mjs";

// the statuses a phase may have
const MARK = { released: 1, now: 1, next: 1, later: 1, goal: 1 };
const FENCE = /^(`{3,})roadmap[ \t]*\n([\s\S]*?)\n\1[ \t]*$/gm;
const esc = (s) => String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

/** The phases of one block, checked; throws with the reason when the block is not a roadmap. */
export function parseRoadmap(src) {
  let data;
  try { data = YAML.parse(src); } catch (e) { throw new Error(`roadmap block: ${e.message}`); }
  const bad = (m) => { throw new Error(`roadmap block: ${m}`); };
  if (!Array.isArray(data) || !data.length) bad("expected a list of phases");
  for (const p of data) {
    if (!MARK[p?.status]) bad(`phase "${p?.title}": status must be one of ${Object.keys(MARK).join(", ")}`);
    if (!p.title) bad(`a ${p.status} phase has no title`);
    if (!Array.isArray(p.cards) || !p.cards.length) bad(`phase "${p.title}" has no cards`);
    for (const c of p.cards) {
      if (!c?.title) bad(`phase "${p.title}": a card has no title`);
      if (c.section && !NAV[c.section]) bad(`card "${c.title}": unknown admin section "${c.section}"`);
      if (c.section && c.icon) bad(`card "${c.title}": section or icon, not both`);
      if (c.points && !(Array.isArray(c.points) && c.points.every((x) => typeof x === "string"))) bad(`card "${c.title}": points must be a list of strings`);
    }
  }
  return data;
}

/** The roadmap blocks of a page body. */
export const roadmapBlocks = (body) => [...body.replace(/\r\n?/g, "\n").matchAll(FENCE)].map((m) => parseRoadmap(m[2]));

/** What must match between languages: phases, cards, their chips and the pages they link to; the words may differ. */
export function roadmapShape(phases) {
  const links = (c) => [...[c.text ?? "", ...(c.points ?? [])].join("\n").matchAll(/\]\(([^)#\s]+)/g)].map((m) => m[1]).sort();
  return phases.map((p) => ({
    status: p.status, meta: Boolean(p.meta), lead: Boolean(p.lead),
    cards: p.cards.map((c) => ({ section: c.section ?? null, icon: c.icon ?? null, release: c.release ?? null, tag: Boolean(c.tag), current: Boolean(c.current), text: Boolean(c.text), points: c.points?.length ?? 0, links: links(c) })),
  }));
}

/** The block as plain Markdown, for readers that do not run this generator (the GitHub wiki). */
export function roadmapMarkdown(phases) {
  const out = [];
  for (const p of phases) {
    out.push(`## ${p.title}`, "");
    if (p.meta) out.push(`*${p.meta}*`, "");
    if (p.lead) out.push(p.lead, "");
    for (const c of p.cards) {
      out.push(`### ${c.title}`, "");
      const chips = [c.release && `\`${c.release}\``, c.tag && `*${c.tag}*`].filter(Boolean);
      if (chips.length) out.push(chips.join(" · "), "");
      if (c.text) out.push(c.text, "");
      if (c.points?.length) out.push(...c.points.map((x) => `- ${x}`), "");
    }
  }
  return out.join("\n").trim();
}

/** A page body with every roadmap block replaced by its Markdown. */
export const expandRoadmap = (body) => body.replace(/\r\n?/g, "\n").replace(FENCE, (_m, _f, src) => roadmapMarkdown(parseRoadmap(src)));

// a point or a text longer than about one line of the row is folded to that line (details.st-i); a CJK glyph counts as two
const LONG = 84;
const width = (md) => [...md.replace(/\]\([^)]*\)/g, "").replace(/[*`[\]]/g, "")].reduce((n, ch) => n + (ch.codePointAt(0) > 0x2e7f ? 2 : 1), 0);
// a list shows this many points, the rest wait under "N more" (unless only one would be left there)
const FIRST = 5;

/** Block tokens for markdown-it, inserted where the fence was (before the inline rule, so titles, text and points are
 *  parsed like any other Markdown: links rewritten, names indexed, headings anchored and listed). The wrappers are
 *  html tokens, not list tokens, so no other rule of the renderer takes a list of points for something else.
 *  `label` is the language's T.roadmap (layout.mjs): the strings, the language and the names of the admin sections. */
export function roadmapTokens(phases, { Token, slugify, label: t }) {
  const out = [];
  const html = (content) => { const x = new Token("html_block", "", 0); x.content = content; x.block = true; out.push(x); };
  const inline = (content) => { const x = new Token("inline", "", 0); x.content = String(content); x.children = []; out.push(x); };
  const heading = (tag, text, attrs = {}) => {
    const h = new Token("heading_open", tag, 1);
    h.block = true;
    for (const [k, v] of Object.entries(attrs)) h.attrSet(k, v);
    out.push(h);
    inline(text);
    const c = new Token("heading_close", tag, -1);
    c.block = true;
    out.push(c);
    return h;
  };
  const chev = icon("chevronDown", 18, "st-chv");
  // one text: as it is, or folded to its first line when it is long
  const item = (text) => {
    if (width(text) <= LONG) return inline(text);
    html(`<details class="st-i"><summary><span>`);
    inline(text);
    html(`</span>${chev}</summary></details>`);
  };
  const list = (items) => {
    html(`<ul>\n`);
    for (const it of items) { html(`<li>`); item(it); html(`</li>\n`); }
    html(`</ul>\n`);
  };
  const ids = phases.map((p) => slugify(p.title));
  const plural = new Intl.PluralRules(t.lang);
  const count = (p) => t[p.status === "goal" ? "goalCount" : p.status].replace("{items}", (t.items[plural.select(p.cards.length)] ?? t.items.other).replace("{n}", p.cards.length));
  // the filter offers the sections the cards name, in the order of the admin's sidebar
  const used = new Set(phases.flatMap((p) => p.cards.map((c) => c.section)));
  const radio = (value, text, on) => `<label><input type="radio" name="stf" value="${value}"${on ? " checked" : ""}><span>${esc(text)}</span></label>`;

  html(`<div class="st">\n<nav class="st-rail" aria-label="${esc(t.label)}">${phases.map((p, i) => `<a class="st-st" data-status="${p.status}" href="#${esc(ids[i])}"><i aria-hidden="true"></i><b>${esc(p.title)}</b>${p.meta ? `<span>${esc(p.meta)}</span>` : ""}<em>${esc(count(p))}</em></a>`).join("")}</nav>
<div class="st-f" role="radiogroup" aria-label="${esc(t.filter)}"><em aria-hidden="true">${esc(t.section)}</em>${radio("all", t.all, true)}${Object.keys(NAV).filter((s) => used.has(s)).map((s) => radio(s, t.sections[s])).join("")}</div>
<p class="st-hint">${esc(t.hint)}</p>\n`);
  let n = 0;
  for (const [i, p] of phases.entries()) {
    html(`<section class="st-ph" data-status="${p.status}">\n<p class="st-k">${esc(p.status === "goal" ? t.goal : t.stage.replace("{n}", ++n))}</p>\n`);
    heading("h2", p.title, { id: ids[i] });
    if (p.lead) { html(`<p class="st-lead">`); inline(p.lead); html(`</p>\n`); }
    html(`<div class="st-df">\n`);
    for (const c of p.cards) {
      // data-s is what the filter reads: a section, "-" for a card of no section (hidden by any filter); the conditions
      // of the goal carry none and stay under every filter
      html(`<div class="st-row"${p.status === "goal" ? "" : ` data-s="${c.section ?? "-"}"`}><div class="st-rh">\n`);
      heading("h3", c.title).meta = { toc: false };
      // under the name: the version, the section (unless the card is named after it), the tag
      const marks = [c.release && `<span class="st-t st-now">${esc(c.release)}</span>`, c.section && t.sections[c.section] !== c.title && `<span class="st-t">${esc(t.sections[c.section])}</span>`, c.tag && `<span class="st-t">${esc(c.tag)}</span>`].filter(Boolean).join("");
      html(`${marks ? `<p class="st-ts">${marks}</p>` : ""}</div><div class="st-rb">\n`);
      if (c.text) { html(`<div class="st-p">`); item(c.text); html(`</div>\n`); }
      const pts = c.points ?? [], cut = pts.length > FIRST + 1 ? FIRST : pts.length;
      if (pts.length) list(pts.slice(0, cut));
      if (cut < pts.length) {
        html(`<details class="st-more"><summary><span>${esc(t.more.replace("{n}", pts.length - cut))}</span>${chev}</summary>\n`);
        list(pts.slice(cut));
        html(`</details>\n`);
      }
      html(`</div></div>\n`);
    }
    html(`</div>\n</section>\n`);
  }
  html(`</div>\n`);
  return out;
}