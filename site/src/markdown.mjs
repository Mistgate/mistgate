// Markdown -> HTML for one language: anchors, callouts, .md link rewriting, highlighted code, scrollable tables.
import MarkdownIt from "markdown-it";
import anchor from "markdown-it-anchor";
import { createHighlighter } from "shiki";
import { existsSync } from "node:fs";
import { posix, join, dirname } from "node:path";
import { pageUrl } from "./urls.mjs";
import { icon } from "./icons.mjs";
import { inlineSvg, mermaidSvg } from "./diagrams.mjs";
import { parseRoadmap, roadmapTokens } from "./roadmap.mjs";
import { STAGED, stagesHtml } from "./stages.mjs";
import { tourHtml, flowHtml } from "./tours.mjs";

const LANGS = ["sh", "yaml", "json", "ini", "toml", "javascript", "typescript", "go", "sql", "diff"];
const ALIAS = { bash: "sh", shell: "sh", shellscript: "sh", zsh: "sh", console: "sh", yml: "yaml", js: "javascript", ts: "typescript", conf: "ini", text: "text", txt: "text", plain: "text", plaintext: "text", "": "text" };

// the poster of a product video in the docs: images/video/<name>-poster-<lang>.webp
const VIDEO_POSTER = /images\/video\/([a-z]+)-poster-([a-z]+)\.webp$/;
// a loop of the admin (docs/images/readme): <name>.webp, one file on a ground of its own for both themes; or an older
// <name>-dark-en.webp with its -light- twin, shown in the theme the reader has
const CLIP = /images\/readme\/([a-z0-9]+(?:-[a-z0-9]+)*?)(?:-dark-([a-z]+))?\.webp$/;
// a QR code drawn once (docs/images/qr/<name>.svg): a small picture on its light tile, the alt text is its caption
const QR = /images\/qr\/([a-z0-9]+(?:-[a-z0-9]+)*)\.svg$/;

export async function createHl() {
  const hl = await createHighlighter({ themes: ["github-light", "github-dark"], langs: LANGS });
  const known = new Set(LANGS);
  return (code, rawLang, warn) => {
    let lang = ALIAS[rawLang] ?? rawLang;
    if (lang !== "text" && !known.has(lang)) { warn(`unknown code language "${rawLang}", rendered as plain text`); lang = "text"; }
    let html = hl.codeToHtml(code.replace(/\n$/, ""), { lang, themes: { light: "github-light", dark: "github-dark" }, defaultColor: false });
    html = html.replace(/^<pre[^>]*>/, '<pre tabindex="0">').replace(/--shiki-dark:#6A737D/gi, "--shiki-dark:#9aa4af");
    return { html, lang };
  };
}

// letters and digits of any script survive, so Russian headings get readable ids
const slugify = (s) => s.trim().toLowerCase().replace(/[^\p{L}\p{N}\s-]/gu, "").replace(/\s+/g, "-") || "section";

// "> **Note:** ..." and friends; GitHub shows the same blockquote, the wiki turns it into an alert (wiki.mjs ALERTS)
// zh: "注意：" with the full-width colon inside the bold text is read like "Note:" (confirmed by the zh glossary)
// fa: نکته / توصیه / هشدار / خطر; tr: Not / İpucu / Uyarı / Tehlike. Keys are folded (see fold).
const CALLOUTS = { note: "note", "важно": "note", "注意": "note", "نکته": "note", not: "note", tip: "tip", "совет": "tip", "提示": "tip", "توصیه": "tip", ipucu: "tip", warning: "warning", "внимание": "warning", "警告": "warning", "هشدار": "warning", uyari: "warning", danger: "danger", "опасно": "danger", "危险": "danger", "خطر": "danger", tehlike: "danger" };
// case-insensitive for Turkish too: "İ".toLowerCase() is "i" + U+0307 and "I" lowers to "i", not "ı", so both i's fold to
// a plain i; Arabic yeh and kaf fold to the Persian letters an Arabic keyboard does not type
export const fold = (s) => s.toLowerCase().replace(/\u0307/g, "").replace(/ı/g, "i").replace(/ي/g, "ی").replace(/ك/g, "ک");
const CALLOUT_CHIP = { note: ["info", "lavender"], tip: ["bolt", "mint"], warning: ["warn", "sand"], danger: ["warn", "rose"] };
// code block bar: language name and icon; a word after the language (```ini /etc/x.service) names the file instead
const CODE_NAME = { sh: "Shell", yaml: "YAML", json: "JSON", ini: "INI", toml: "TOML", javascript: "JavaScript", typescript: "TypeScript", go: "Go", sql: "SQL", diff: "Diff" };
// a table cell that starts with a yes / no / partial answer (then the end, a colon, a full stop, a comma or a bracket)
// becomes a pill (colour + glyph + word, like the panel's status)
const ANSWER = /^(yes|no|partial|да|нет|частично|是|否|部分|بله|خیر|نه|تا حدی|evet|hayır|kısmen)(?=$|[:：.,،，。]|\s\(|（)/iu;
const ANSWER_KIND = { yes: "yes", "да": "yes", no: "no", "нет": "no", partial: "part", "частично": "part", "是": "yes", "否": "no", "部分": "part", "بله": "yes", "خیر": "no", "نه": "no", "تا حدی": "part", evet: "yes", "hayır": "no", "kısmen": "part" };
// a name worth finding: starts with a letter, a dash or an underscore, no placeholders or prose
const SEARCHABLE = /^(?=.{3,60}$)(?=.*[A-Za-z])[A-Za-z_-][\w.:=/@-]*(?: [\w.:=/@-]+){0,3}$/;
const NOISE = new Set(["true", "false", "yes", "no", "on", "off", "http", "https", "localhost"]);
const safeDecode = (s) => { try { return decodeURIComponent(s); } catch { return s; } };
const esc = (s) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

// ---- the blocks of an article that plain Markdown spells by convention (no HTML, no plugins) ----
// kicker: a paragraph that is one run of italics, right above an H2             *No leaks*\n\n## Fail closed
// key points: the first bullet list before the first H2, every item "**Name** text"   -> cards, "In short" in the contents
// cards: a bullet list where every item is "[Page](x.md): text" (or "：", "—") and has no other link -> next / hub cards
// spoiler: "#### Question" and what follows it, up to the next heading            -> <details>
// tabs: two or more "##### Name" sections in a row; each runs to the next heading, and a "---" closes the last -> a tablist
// checklist: a bullet list where every item is "**Question**" over a nested list of "Option: **Verdict.** text" -> radios
// Four more are fences (see the fence rule): ```domain (a field that fills the page's commands), a ```mermaid
// sequenceDiagram with "%% stage: Name" comment lines (stages.mjs), and ```tour and ```flow (tours.mjs): the sketch of
// an admin screen, walked through by the list that follows it, and a wire with its variants. A QR picture is an image
// from images/qr/.
const SEP = /^\s*(?:(?:[:：.]|[—–](?=\s))\s*)?/;
const solid = (inline) => inline.children.filter((c) => c.type !== "text" || c.content.trim());
/** Where the section that a heading at `i` opens stops: the next heading or kicker, for tabs a "---" too. */
const sectionEnd = (tk, i, kickers, hr) => { const j = tk.findIndex((t, n) => n > i + 2 && t.level === 0 && (t.type === "heading_open" || kickers.includes(n) || (hr && t.type === "hr"))); return j < 0 ? tk.length : j; };
/** The checklist that the bullet list at `i` spells, or null: {groups: [{q, opts: inline[]}], end: index of its closing token}. */
function checklist(tk, i) {
  const groups = [];
  let j = i + 1;
  while (tk[j].type === "list_item_open") {
    const c = tk[j + 2]?.type === "inline" ? solid(tk[j + 2]) : [], opts = tk[j + 4]?.type === "bullet_list_open" && plainItems(tk, j + 4);
    if (c.length !== 3 || c[0].type !== "strong_open" || c[2].type !== "strong_close" || !opts) return null;
    if (!opts.every((o) => { const x = solid(o); return x[0].type === "text" && /^[^:：]+[:：]\s*$/.test(x[0].content) && x[1]?.type === "strong_open"; })) return null;
    groups.push({ q: c[1].content, opts });
    j += 4 + 5 * opts.length + 3; // the nested list, its closing token and the item's
  }
  return groups.length && tk[j].type === "bullet_list_close" ? { groups, end: j } : null;
}
// the inline tokens of a list's items (bulleted or numbered) when each item is one paragraph and there are at least two; else null
function plainItems(tk, i) {
  const out = [];
  let j = i + 1;
  for (; tk[j].type === "list_item_open"; j += 5) {
    if (tk[j + 1].type !== "paragraph_open" || tk[j + 2].type !== "inline" || tk[j + 3].type !== "paragraph_close" || tk[j + 4].type !== "list_item_close") return null;
    out.push(tk[j + 2]);
  }
  return /_list_close$/.test(tk[j].type) && out.length >= 2 ? out : null;
}
const isPoint = (inline) => { const c = solid(inline), end = c.findIndex((x) => x.type === "strong_close"); return c[0].type === "strong_open" && end > 1 && end < c.length - 1; };
const isCard = (inline) => {
  const c = solid(inline), end = c.findIndex((x) => x.type === "link_close"), after = c[end + 1];
  return c[0].type === "link_open" && /^[^:#?]+\.md(#.*)?$/.test(c[0].attrGet("href") ?? "") && c.filter((x) => x.type === "link_open").length === 1
    && after?.type === "text" && /^\s*(?:[:：]|[—–]\s)\s*\S/.test(after.content);
};
/** Where the conventions above stand in a parsed page: the indices of the opening tokens. Top level only (not inside a
 *  callout or a list). The renderer applies them; the tests count them (a translation has none or as many as English).
 *  @returns {{kickers: number[], kp: number, cards: number[], spoilers: number[], tabs: number[][], checks: number[]}} kp is
 *  -1 when there is none; tabs holds, per group, the indices of its h5 */
export function findBlocks(tk, { cards = true } = {}) {
  const out = { kickers: [], kp: -1, cards: [], spoilers: [], tabs: [], checks: [] };
  const h2 = tk.findIndex((t) => t.type === "heading_open" && t.tag === "h2");
  let lists = 0;
  tk.forEach((t, i) => {
    if (t.level !== 0) return;
    if (t.type === "heading_open" && t.tag === "h4") out.spoilers.push(i);
    else if (t.type === "paragraph_open" && tk[i + 3]?.type === "heading_open" && tk[i + 3].tag === "h2") {
      const c = solid(tk[i + 1]);
      if (c.length >= 3 && c[0].type === "em_open" && c.at(-1).type === "em_close" && c.filter((x) => x.type === "em_close" && x.level === c[0].level).length === 1) out.kickers.push(i);
    } else if (t.type === "bullet_list_open") {
      const items = plainItems(tk, i);
      if (!lists++ && (h2 < 0 || i < h2) && items?.every(isPoint)) out.kp = i;
      else if (cards && items?.every(isCard)) out.cards.push(i);
      else if (checklist(tk, i)) out.checks.push(i);
    }
  });
  // h5 sections that touch are one group of tabs; an h5 on its own stays a heading
  let run = [];
  const close = () => { if (run.length > 1) out.tabs.push(run); run = []; };
  tk.forEach((t, i) => {
    if (t.level !== 0 || t.type !== "heading_open" || t.tag !== "h5") return;
    if (run.length && sectionEnd(tk, run.at(-1), out.kickers, true) !== i) close();
    run.push(i);
  });
  close();
  return out;
}

/** env.english(key), for a language still being translated: the ids of the English page `key` (a page this language lacks), or null.
 *  @returns {(src: string, env: {lang: string, key: string, dirEn: string, pages: Map<string, object>, english?: Function, warn: Function, headings: object[]}) => string} */
export function createRenderer(lang, t, highlight) {
  const md = new MarkdownIt({ html: false, linkify: false, typographer: false });

  md.use(anchor, {
    level: [2, 3, 4], // an h5 names a tab (findBlocks): no address, so "##### VLESS" never takes the id of a chapter "## VLESS"
    slugify,
    permalink: anchor.permalink.linkInsideHeader({ placement: "after", symbol: "#", class: "anchor", ariaHidden: false, assistiveText: (title) => `${t.permalink}: ${title}`, visuallyHiddenClass: "sr", space: false }),
    callback: (token, info) => { (md.__env ?? { headings: [] }).headings.push({ level: Number(token.tag.slice(1)), title: info.title, id: info.slug, toc: token.meta?.toc !== false }); },
  });

  // ```roadmap blocks become the timeline (roadmap.mjs) before inline parsing, so their text is ordinary Markdown
  md.core.ruler.after("block", "mg_roadmap", (state) => {
    const tk = state.tokens;
    for (let i = tk.length - 1; i >= 0; i--) {
      if (tk[i].type === "fence" && tk[i].info.trim() === "roadmap") tk.splice(i, 1, ...roadmapTokens(parseRoadmap(tk[i].content), { Token: state.Token, slugify, label: t.roadmap }));
    }
  });

  md.renderer.rules.fence = (tokens, idx, _o, env) => {
    const tok = tokens[idx];
    const [raw = "", ...name] = tok.info.trim().split(/\s+/);
    if (raw === "mermaid" && STAGED.test(tok.content)) return stagesHtml(tok.content, { n: (env.widgets = (env.widgets ?? 0) + 1), warn: (m) => env.warn(m) });
    if (raw === "mermaid") return `<figure class="diagram diagram--mermaid" tabindex="0">${mermaidSvg(tok.content, t.diagram, (m) => env.warn(m))}</figure>\n`;
    // ```domain "Your panel domain: panel.example.com": a field; page.js puts what is typed wherever the page's code has that name
    const own = () => { (env.scripts ??= new Set()).add("tours"); return (env.widgets = (env.widgets ?? 0) + 1); };
    if (raw === "tour") return tourHtml(tok.content, { n: own() }); // one with a list under it is a walk: see mg_tours
    if (raw === "flow") return flowHtml(tok.content, { n: own(), label: t.tabs ?? "", warn: (m) => env.warn(m) });
    if (raw === "domain") {
      const m = /^(.*?)[:：\s]\s*([^\s:：]+)$/s.exec(tok.content.trim());
      if (!m) { env.warn("a domain block is one line: a label, then the example domain"); return ""; }
      const id = `dom${(env.widgets = (env.widgets ?? 0) + 1)}`;
      (env.scripts ??= new Set()).add("page");
      return `<p class="domf"><label for="${id}">${esc(m[1].trim())}</label><span class="domf__in"><span aria-hidden="true">https://</span><input id="${id}" type="text" data-domain value="${esc(m[2])}" placeholder="${esc(m[2])}" inputmode="url" autocomplete="off" autocapitalize="off" spellcheck="false" dir="ltr"></span></p>\n`;
    }
    const { html, lang } = highlight(tok.content, raw, (m) => env.warn(m));
    const label = name.length ? name.join(" ") : CODE_NAME[lang] ?? t.plain;
    const ico = lang === "sh" ? "terminal" : lang === "text" ? "text" : "code";
    const kind = name.length && CODE_NAME[lang] ? `<span class="code__kind">${CODE_NAME[lang]}</span>` : "";
    return `<div class="code"><div class="code__bar"><span class="code__lang${name.length ? " code__lang--file" : ""}">${icon(ico, 14)}<span>${esc(label)}</span>${kind}</span></div>${html}</div>\n`;
  };
  md.renderer.rules.table_open = (tokens, idx, o, _env, self) => `<div class="table-wrap" role="region" tabindex="0" aria-label="${esc(t.table)}">${self.renderToken(tokens, idx, o)}`;
  md.renderer.rules.table_close = () => "</table></div>\n";

  // ![alt](../diagrams/x.svg) on a line of its own: the SVG is inlined (see diagrams.mjs), alt becomes its name;
  // ![alt](../../images/video/<name>-poster-<lang>.webp): the video it is the poster of, played on the page
  const image = md.renderer.rules.image;
  md.renderer.rules.image = (tokens, idx, o, env, self) => {
    const tok = tokens[idx], src = tok.attrGet("src") ?? "";
    const qr = QR.exec(src);
    if (qr) {
      const alt = self.renderInlineAsText(tok.children, o, env);
      return `<figure class="qr"><img src="/img/qr/${qr[1]}.svg" alt="${esc(alt)}" width="132" height="132" loading="lazy">${alt ? `<figcaption aria-hidden="true">${esc(alt)}</figcaption>` : ""}</figure>`;
    }
    const clip = CLIP.exec(src);
    if (clip) {
      const alt = self.renderInlineAsText(tok.children, o, env);
      const [, name, l] = clip;
      const caption = alt ? `<figcaption aria-hidden="true">${esc(alt)}</figcaption>` : "";
      if (!l) return `<figure class="shot shot--clip shot--card"><img src="/img/readme/${name}.webp" alt="${esc(alt)}" width="1200" height="750" loading="lazy">${caption}</figure>`;
      return `<figure class="shot shot--clip"><img class="shot__dark" src="/img/readme/${name}-dark-${l}.webp" alt="${esc(alt)}" width="840" loading="lazy"><img class="shot__light" src="/img/readme/${name}-light-${l}.webp" alt="${esc(alt)}" width="840" loading="lazy">${caption}</figure>`;
    }
    const video = VIDEO_POSTER.exec(src);
    if (video) {
      const alt = self.renderInlineAsText(tok.children, o, env);
      // a language without its own recording or poster yet gets the English one
      const [, name, l] = video, dir = dirname(join(env.dir, src));
      const pick = (file) => { if (existsSync(join(dir, file(l)))) return l; env.warn(`${file(l)} does not exist, showing ${file("en")}`); return "en"; };
      const vl = pick((x) => `${name}-${x}.mp4`), pl = pick((x) => `${name}-poster-${x}.webp`);
      return `<figure class="shot shot--video"><video src="/video/${name}-${vl}.mp4" poster="/video/${name}-poster-${pl}.webp" width="1280" height="720" controls muted playsinline preload="none" aria-label="${esc(alt)}"></video></figure>`;
    }
    if (!src.endsWith(".svg") || /^([a-z][a-z0-9+.-]*:|\/)/i.test(src)) return image(tokens, idx, o, env, self);
    const alt = self.renderInlineAsText(tok.children, o, env);
    if (!alt) env.warn(`diagram ${src} has no alt text`);
    let file = join(env.dir, src);
    if (!existsSync(file) && env.lang !== "en") { // a translation without its own drawing yet shows the English one
      const en = join(env.dirEn, src);
      if (existsSync(en)) { env.warn(`diagram ${src} is not translated yet, showing the English one`); file = en; }
    }
    return `<figure class="diagram diagram--svg" tabindex="0">${inlineSvg(file, alt || t.diagram)}</figure>`;
  };
  md.core.ruler.push("mg_figures", (state) => {
    state.tokens.forEach((tok, i) => {
      const ch = tok.type === "inline" && tok.children?.filter((c) => !(c.type === "text" && !c.content.trim()));
      if (ch?.length === 1 && ch[0].type === "image" && (/\.svg$/.test(ch[0].attrGet("src")) || VIDEO_POSTER.test(ch[0].attrGet("src")) || CLIP.test(ch[0].attrGet("src"))) && state.tokens[i - 1].type === "paragraph_open") {
        state.tokens[i - 1].hidden = state.tokens[i + 1].hidden = true;
      }
    });
  });

  // the conventions of findBlocks: kickers, key points, cards, spoilers (the home page's lists stay lists: they are the sidebar)
  md.core.ruler.push("mg_blocks", (state) => {
    const tk = state.tokens, found = findBlocks(tk, { cards: state.env.key !== "index" });
    const html = (content) => Object.assign(new state.Token("html_block", "", 0), { content });
    const inline = (content) => Object.assign(new state.Token("html_inline", "", 0), { content });
    // "<lead> rest" -> "<lead> <span>rest</span>", the separator after the lead dropped; the list is tight either way
    const split = (list, cls, close) => {
      tk[list].attrSet("class", cls);
      for (const item of plainItems(tk, list)) {
        const ch = item.children, end = ch.findIndex((c) => c.type === close), rest = ch[end + 1];
        if (rest?.type === "text") rest.content = rest.content.replace(SEP, "").replace(/^\p{Ll}/u, (c) => c.toLocaleUpperCase(lang)); // it starts a line of its own now
        if (ch[end - 1].type === "text") ch[end - 1].content = ch[end - 1].content.replace(/[.:：]$/, "");
        ch.splice(end + 1, 0, inline("<span>"));
        ch.push(inline("</span>"));
        const at = tk.indexOf(item);
        tk[at - 1].hidden = tk[at + 1].hidden = true;
      }
    };
    for (const i of found.kickers) {
      tk[i].attrSet("class", "dx-k");
      const ch = tk[i + 1].children;
      ch.splice(ch.findLastIndex((c) => c.type === "em_close"), 1);
      ch.splice(ch.findIndex((c) => c.type === "em_open"), 1);
    }
    if (found.kp >= 0) { split(found.kp, "da-kp", "strong_close"); tk[found.kp].attrSet("id", "short"); state.env.kp = true; }
    for (const i of found.cards) split(i, "cards", "link_close");
    // a spoiler runs to the next heading; spoilers that follow one another share a card. From the end: the splices move
    // only what is after them
    // (the kicker of the next H2 is not part of the spoiler above it)
    const anchorAt = (ch) => ch.findIndex((c) => c.type === "link_open" && c.attrGet("class") === "anchor");
    const ends = found.spoilers.map((i) => sectionEnd(tk, i, found.kickers));
    const spoiler = (n) => {
      const i = found.spoilers[n], end = ends[n], ch = tk[i + 1].children;
      const link = anchorAt(ch);
      if (link >= 0) ch.length = link; // no link inside <summary>: the row itself is the control (the id stays on the h4)
      tk.splice(end, 0, html(`</div></details>${found.spoilers[n + 1] === end ? "" : "</div>"}\n`));
      tk.splice(i + 3, 0, html(`${icon("chevronDown", 18, "dx-chv")}</summary><div class="dx-da">\n`));
      tk.splice(i, 0, html(`${ends[n - 1] === i ? "" : '<div class="dx-ds">'}<details class="dx-d"><summary>`));
    };
    // tabs: the buttons are written here and shown only with JS (page.js runs them); without it the sections stand one
    // under another, each under its own h5. The first one is open, so the page does not move when the script arrives
    const tabs = (group, last) => {
      if (tk[last]?.type === "hr") tk.splice(last, 1); // the "---" only closed the last tab
      const g = (state.env.widgets = (state.env.widgets ?? 0) + 1), title = (i) => tk[i + 1].children.map((c) => c.content).join("").trim();
      const list = `<div class="tabs__list" role="tablist" aria-label="${esc(t.tabs ?? "")}">${group.map((i, n) => `<button type="button" role="tab" id="tab${g}-${n}" aria-controls="tabp${g}-${n}" aria-selected="${n === 0}"${n ? ' tabindex="-1"' : ""}>${esc(title(i))}</button>`).join("")}</div>`;
      for (let n = group.length - 1; n >= 0; n--) {
        tk.splice(group[n + 1] ?? last, 0, html(`</div>${n === group.length - 1 ? "</div>" : ""}\n`));
        tk.splice(group[n], 0, html(`${n ? "" : `<div class="tabs">${list}`}<div class="tabs__p${n ? "" : " on"}" role="tabpanel" id="tabp${g}-${n}" aria-labelledby="tab${g}-${n}">\n`));
      }
      (state.env.scripts ??= new Set()).add("page");
    };
    // from the end: a splice moves only what is after it (a spoiler and a group of tabs never overlap: both stop at a heading)
    [...found.spoilers.map((i, n) => [i, () => spoiler(n)]), ...found.tabs.map((g) => { const last = sectionEnd(tk, g.at(-1), found.kickers, true); return [g[0], () => tabs(g, last)]; })].sort((a, b) => b[0] - a[0]).forEach(([, run]) => run());
  });

  // blockquotes starting with a bold Note/Warning (en) or Важно/Внимание (ru) become callouts
  md.core.ruler.push("mg_callouts", (state) => {
    const tk = state.tokens;
    for (let i = 0; i < tk.length - 3; i++) {
      if (tk[i].type !== "blockquote_open" || tk[i + 1].type !== "paragraph_open" || tk[i + 2].type !== "inline") continue;
      const ch = tk[i + 2].children;
      while (ch?.[0]?.type === "text" && ch[0].content === "") ch.shift();
      if (ch?.[0]?.type !== "strong_open" || ch[1]?.type !== "text" || ch[2]?.type !== "strong_close") continue;
      const kind = CALLOUTS[fold(ch[1].content.trim().replace(/[:：]$/, "").trim())];
      if (!kind || !/[:：]$/.test(ch[1].content.trim())) continue;
      const label = t.callouts?.[kind] ?? ch[1].content.trim().replace(/[:：]$/, "").trim();
      ch.splice(0, 3);
      // the label now stands on its own line, so text that ran on after "Tip:" in lower case starts a sentence (code stays as written)
      if (ch[0]?.type === "text") ch[0].content = ch[0].content.replace(/^\s+/, "").replace(/^\p{Ll}/u, (c) => c.toLocaleUpperCase(lang));
      let depth = 0, close = -1;
      for (let j = i; j < tk.length; j++) { if (tk[j].type === "blockquote_open") depth++; if (tk[j].type === "blockquote_close" && --depth === 0) { close = j; break; } }
      tk[i].tag = "div"; tk[i].attrJoin("class", `callout callout--${kind}`); tk[i].attrSet("role", "note");
      tk[close].tag = "div";
      const head = new state.Token("html_block", "", 0);
      head.content = `<div class="callout__label"><span class="id-chip" data-tone="${CALLOUT_CHIP[kind][1]}">${icon(CALLOUT_CHIP[kind][0], 14)}</span><span>${esc(label)}</span></div><div class="callout__body">\n`;
      const tail = new state.Token("html_block", "", 0);
      tail.content = "</div>\n";
      tk.splice(close, 0, tail);
      tk.splice(i + 1, 0, head);
    }
  });

  // tables: each cell carries its column name (cards below 720 px read it), roles keep the table a table for screen
  // readers when CSS turns rows into cards. In a column of answers (at least half of its cells are yes / no / partial
  // or "?") the answers become pills. English decides which columns those are (env.answers collects them) and the
  // translation follows (env.answersFrom): in Russian "нет" also means "none", which is not an answer.
  md.core.ruler.push("mg_tables", (state) => {
    const tk = state.tokens;
    let heads = [], cols = [], col = 0, table = null, n = -1;
    const out = (state.env.answers = []);
    tk.forEach((tok, i) => {
      if (tok.type === "table_open") { table = tok; heads = []; cols = []; n++; tok.attrSet("role", "table"); }
      else if (tok.type === "thead_open" || tok.type === "tbody_open") tok.attrSet("role", "rowgroup");
      else if (tok.type === "tr_open") { col = 0; tok.attrSet("role", "row"); }
      else if (tok.type === "th_open") { tok.attrSet("role", "columnheader"); heads.push(tk[i + 1].content.replace(/[`*_]/g, "").trim()); }
      else if (tok.type === "thead_close") table.attrSet("class", `cols-${heads.length}`);
      else if (tok.type === "td_open") {
        tok.attrSet("role", "cell");
        if (heads[col]) tok.attrSet("data-label", heads[col]);
        if (tk[i + 1].content.trim()) (cols[col] ??= []).push(tk[i + 1]);
        col++;
      } else if (tok.type === "table_close") {
        const from = state.env.answersFrom?.[n];
        out[n] = [];
        cols.forEach((cells, k) => {
          const hits = cells.map((c) => c.children[0]?.type === "text" && ANSWER.exec(c.children[0].content));
          const yes = from ? from.includes(k) : k > 0 && cells.filter((c, j) => hits[j] || c.content.trim() === "?").length * 2 >= cells.length;
          if (!yes) return;
          out[n].push(k);
          cells.forEach((c, j) => {
            const m = hits[j];
            if (!m) return;
            const pill = new state.Token("html_inline", "", 0);
            pill.content = `<span class="yn yn--${ANSWER_KIND[m[1].toLowerCase()]}"><span class="yn__g" aria-hidden="true"></span>${esc(m[1])}</span>`;
            c.children[0].content = c.children[0].content.slice(m[1].length).replace(/^[:：.,،，。]\s*/, " ");
            c.children.unshift(pill);
          });
        });
      }
    });
  });

  // short inline code inside table cells stays on one line (flags, variables), long ones may wrap
  md.core.ruler.push("mg_table_code", (state) => {
    state.tokens.forEach((tok, i) => {
      if (tok.type !== "inline" || !/^t[dh]_open$/.test(state.tokens[i - 1]?.type)) return;
      for (const c of tok.children) if (c.type === "code_inline" && c.content.length <= 34) c.attrSet("class", "nw");
    });
  });

  // names in inline code (flags, MISTGATE_* variables, MCP tools, commands) go to the search index with the section
  // they appear in; a table row's first cell or a heading is where a name is defined, so it wins over a mention
  md.core.ruler.push("mg_codes", (state) => {
    const codes = state.env.codes;
    if (!codes) return;
    let id = "";
    state.tokens.forEach((tok, i) => {
      if (tok.type === "heading_open") { id = tok.attrGet("id") ?? id; return; }
      if (tok.type !== "inline") return;
      const def = state.tokens[i - 1].type === "heading_open" || (state.tokens[i - 1].type === "td_open" && state.tokens[i - 2]?.type === "tr_open");
      for (const c of tok.children ?? []) {
        if (c.type !== "code_inline" || !SEARCHABLE.test(c.content) || NOISE.has(c.content.toLowerCase())) continue;
        const had = codes.get(c.content);
        if (!had || (def && !had.def)) codes.set(c.content, { id, def });
      }
    });
  });

  // .md links -> site URLs; links to pages that do not exist yet become a muted span (and a build warning)
  md.core.ruler.push("mg_links", (state) => {
    const env = state.env;
    for (const blk of state.tokens) {
      if (blk.type !== "inline") continue;
      const stack = [];
      blk.children.forEach((tok, n) => {
        if (tok.type === "link_open") {
          const href = tok.attrGet("href") ?? "";
          const m = /^([^:#?]+)\.md(#.*)?$/.exec(href);
          if (!m || /^[a-z][a-z0-9+.-]*:/i.test(href)) { stack.push(false); return; }
          const dir = posix.dirname(env.key === "index" ? "index" : env.key);
          const target = posix.normalize(posix.join(dir === "." ? "" : dir, m[1]));
          if (env.pages.has(target)) { tok.attrSet("href", pageUrl(lang, target) + (m[2] ?? "")); stack.push(false); return; }
          // a language still being translated: the English page, with the anchor when the English page has it
          const ids = env.english?.(target);
          if (ids) {
            let frag = m[2] ?? "";
            if (frag && !ids.has(safeDecode(frag.slice(1)))) { env.warn(`link ${safeDecode(href)}: the English page has no ${safeDecode(frag)}, linked without it`); frag = ""; }
            tok.attrSet("href", pageUrl("en", target) + frag); tok.attrSet("hreflang", "en"); stack.push(false); return;
          }
          env.warn(`link to a page that does not exist yet: ${href}`);
          tok.tag = "span"; tok.attrs = [["class", "pending"], ["title", t.pending]];
          stack.push(true);
        } else if (tok.type === "link_close") {
          if (stack.pop()) tok.tag = "span";
        } else if (tok.type === "strong_open" && blk.children[n + 1]?.type === "text" && /^(Planned|Планируется|计划中|برنامه\u200c?ریزی\u200c?شده|Planlanıyor)$/.test(blk.children[n + 1].content)) {
          tok.attrJoin("class", "planned");
        }
      });
    }
  });

  // a checklist (findBlocks): per question a row of radios and the verdict of the one that is chosen, with no script
  // (widgets.css picks the verdict with :has()). Last of all the rules, so its text has its links and marks already
  md.core.ruler.push("mg_checks", (state) => {
    const tk = state.tokens, inl = (ch) => md.renderer.renderInline(ch, md.options, state.env);
    for (let i = tk.length - 1; i >= 0; i--) {
      const list = tk[i].level === 0 && tk[i].type === "bullet_list_open" && checklist(tk, i);
      if (!list) continue;
      const n = (state.env.widgets = (state.env.widgets ?? 0) + 1);
      const group = ({ q, opts }, k) => {
        const o = opts.map((x) => { const lead = solid(x)[0]; return { name: lead.content.replace(/[:：]\s*$/, "").trim(), rest: inl(x.children.slice(x.children.indexOf(lead) + 1)) }; });
        return `<fieldset class="ck__q"><legend>${esc(q)}</legend><div class="ck__g">${o.map((x, j) => `<label><input type="radio" name="ck${n}-${k}"${j ? "" : " checked"}><span>${esc(x.name)}</span></label>`).join("")}</div><ul class="ck__r" aria-live="polite">${o.map((x) => `<li><span class="ck__o">${esc(x.name)}</span>${x.rest}</li>`).join("")}</ul></fieldset>`;
      };
      tk.splice(i, list.end - i + 1, Object.assign(new state.Token("html_block", "", 0), { content: `<div class="ck">${list.groups.map(group).join("")}</div>\n` }));
    }
  });

  // a ```tour block with a list right under it (tours.mjs): the list's items become the steps of the walk, the bold
  // words an item starts with are the step's name. After the links, like the checklist
  md.core.ruler.push("mg_tours", (state) => {
    const tk = state.tokens, inl = (ch) => md.renderer.renderInline(ch, md.options, state.env);
    for (let i = tk.length - 1; i >= 0; i--) {
      const items = tk[i].type === "fence" && tk[i].level === 0 && tk[i].info.trim() === "tour" && /^(bullet|ordered)_list_open$/.test(tk[i + 1]?.type) && plainItems(tk, i + 1);
      if (!items) continue;
      const steps = items.map(({ children: ch }) => {
        const end = solid({ children: ch })[0].type === "strong_open" ? ch.findIndex((c) => c.type === "strong_close") : -1;
        if (end < 0) return { title: "", name: "", body: inl(ch) };
        const lead = ch.slice(ch.findIndex((c) => c.type === "strong_open") + 1, end), rest = ch.slice(end + 1);
        if (lead.at(-1)?.type === "text") lead.at(-1).content = lead.at(-1).content.replace(/[.:：。]$/, "");
        if (rest[0]?.type === "text") rest[0].content = rest[0].content.replace(SEP, "").replace(/^\p{Ll}/u, (c) => c.toLocaleUpperCase(lang));
        return { title: inl(lead), name: lead.map((c) => c.content).join(""), body: inl(rest) };
      });
      (state.env.scripts ??= new Set()).add("tours");
      const content = tourHtml(tk[i].content, { n: (state.env.widgets = (state.env.widgets ?? 0) + 1), tag: tk[i + 1].tag, steps });
      tk.splice(i, 3 + 5 * items.length, Object.assign(new state.Token("html_block", "", 0), { content }));
    }
  });

  return (src, env) => { md.__env = env; return md.render(src, env); };
}

/** Plain parse used for index.md: [{title, links: [{href, text, sub, depth}]}] for each H3 with a bullet list below it.
 *  sub: the "**Subhead**" paragraph above the list a link stands in (the sidebar's subheading). depth 2: a link in the
 *  list nested under a bullet, a child page of that bullet's page (a hub). The links stay in reading order. */
export function parseNav(src) {
  const md = new MarkdownIt();
  const tk = md.parse(src, {});
  const groups = [];
  let cur = null, inBullets = 0, sub = "";
  for (let i = 0; i < tk.length; i++) {
    const x = tk[i];
    if (x.type === "heading_open") {
      cur = x.tag === "h3" ? { title: tk[i + 1].content, links: [] } : null;
      if (cur) groups.push(cur);
      sub = "";
    } else if (x.type === "bullet_list_open") inBullets++;
    else if (x.type === "bullet_list_close") inBullets--;
    else if (x.type === "inline" && cur && tk[i - 1].type === "paragraph_open") {
      const c = x.children.filter((k) => k.type !== "text" || k.content); // markdown-it leaves empty text tokens around emphasis
      if (inBullets === 0) { if (c.length === 3 && c[0].type === "strong_open" && c[2].type === "strong_close") sub = c[1].content; continue; }
      if (inBullets > 2) continue;
      const a = c.find((k) => k.type === "link_open");
      if (a) cur.links.push({ href: a.attrGet("href"), text: c.filter((k) => k !== a).find((k) => k.type === "text")?.content ?? "", sub, depth: inBullets });
    }
  }
  return groups.filter((g) => g.links.length);
}
