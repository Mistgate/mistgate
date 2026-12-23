// Mistgate docs site generator: docs/<lang>/**/*.md -> dist/ (static HTML, no runtime dependencies).
// Usage: node build.mjs        Pages missing from the index list or links to unwritten pages are warnings, not errors.
import { readFileSync, writeFileSync, mkdirSync, rmSync, readdirSync, copyFileSync, existsSync, statSync } from "node:fs";
import { join, dirname, relative, posix } from "node:path";
import { createHash } from "node:crypto";
import { fileURLToPath } from "node:url";
import YAML from "yaml";
import { createHl, createRenderer, parseNav } from "./src/markdown.mjs";
import { T, renderDoc, render404, THEME_INIT, formatStars } from "./src/layout.mjs";
import { SITE, GITHUB, LANGS, COMPLETE, pageUrl, landingUrl } from "./src/urls.mjs";
import { gitDates } from "./src/jsonld.mjs";

const ROOT = dirname(fileURLToPath(import.meta.url));
// MG_DOCS / MG_DIST point the build at another docs tree / output (the test builds a fixture that way)
const DOCS = process.env.MG_DOCS ?? join(ROOT, "..", "docs");
const DIST = process.env.MG_DIST ?? join(ROOT, "dist");
const INSTALLER = join(ROOT, "..", "scripts", "install.sh");
const SRC = join(ROOT, "src");
const BRAND = join(ROOT, "..", "web", "src");
const dates = gitDates(DOCS); // <lang>/<key>.md -> date of its last commit; empty without git history
const warnings = [];
const warn = (m) => warnings.push(m);

const out = (path, data) => { const f = join(DIST, path); mkdirSync(dirname(f), { recursive: true }); writeFileSync(f, data); };
const hashed = (name, ext, data) => `/assets/${name}.${createHash("sha256").update(data).digest("hex").slice(0, 8)}.${ext}`;

rmSync(DIST, { recursive: true, force: true });
mkdirSync(DIST, { recursive: true });

// ---- static assets ----
// one stylesheet: the shell and the tokens, the blocks of an article, the status page, the widgets
const css = ["style", "blocks", "status", "widgets"].map((n) => readFileSync(join(SRC, "assets", `${n}.css`), "utf8")).join("\n");
const find = readFileSync(join(SRC, "assets", "find.js"), "utf8").replace(/^\/\/.*\n/gm, "").trimEnd(); // the matcher, without its comments
const js = readFileSync(join(SRC, "assets", "app.js"), "utf8").replace("/*@find*/", () => find).replace("/*@formatStars*/", () => `const formatStars = ${formatStars};`);
const assets = { css: hashed("style", "css", css), js: hashed("app", "js", js) };
out(assets.css, css);
out(assets.js, js);
// a page's own assets: src/assets/<name>.js and/or <name>.css, hashed like the others and loaded only by the pages whose
// rendering asked for them (a rule of markdown.mjs adds the name to env.scripts; layout.mjs writes the tags)
const LAZY = ["page", "tours"]; // tours: a stylesheet alone (the walks through the admin and the flows need no script)
assets.lazy = {};
for (const n of LAZY) {
  assets.lazy[n] = {};
  for (const ext of ["js", "css"]) {
    const p = join(SRC, "assets", `${n}.${ext}`);
    if (existsSync(p)) { const data = readFileSync(p, "utf8"); out((assets.lazy[n][ext] = hashed(n, ext, data)), data); }
  }
}
for (const f of readdirSync(join(BRAND, "fonts"))) if (/\.(woff2|txt)$/.test(f)) { mkdirSync(join(DIST, "fonts"), { recursive: true }); copyFileSync(join(BRAND, "fonts", f), join(DIST, "fonts", f)); }
// the product videos (docs/images/video): the MP4s and their posters, played by the docs pages
const VIDEOS = join(ROOT, "..", "docs", "images", "video");
for (const f of readdirSync(VIDEOS)) if (/^[a-z]+-(poster-)?[a-z]+\.(mp4|webp)$/.test(f) && (f.endsWith(".mp4") || f.includes("-poster-"))) { mkdirSync(join(DIST, "video"), { recursive: true }); copyFileSync(join(VIDEOS, f), join(DIST, "video", f)); }
out("install.sh", readFileSync(INSTALLER));
// the loops of the admin (docs/images/readme), shown on the docs pages: one file, or an older pair for the reader's theme
const CLIPS = join(ROOT, "..", "docs", "images", "readme");
for (const f of readdirSync(CLIPS)) if (/^[a-z0-9-]+\.webp$/.test(f)) { mkdirSync(join(DIST, "img", "readme"), { recursive: true }); copyFileSync(join(CLIPS, f), join(DIST, "img", "readme", f)); }
// the QR pictures (docs/images/qr), the same file for every language
const QRS = join(ROOT, "..", "docs", "images", "qr");
for (const f of readdirSync(QRS)) if (/^[a-z0-9-]+\.svg$/.test(f)) { mkdirSync(join(DIST, "img", "qr"), { recursive: true }); copyFileSync(join(QRS, f), join(DIST, "img", "qr", f)); }
const badge = readFileSync(join(BRAND, "assets", "mistgate-badge.svg"));
out("mistgate-badge.svg", badge);
out("favicon.svg", badge);
for (const [file, dest, key] of [["og.png", "og.png", "og"], ["favicon-32.png", "favicon-32.png", "favicon32"], ["apple-touch-icon.png", "apple-touch-icon.png", "touch"]]) {
  const p = join(SRC, "assets", file);
  if (existsSync(p)) { out(dest, readFileSync(p)); assets[key] = "/" + dest; }
}

// /favicon.ico: browsers and crawlers ask for it without reading <head>; an .ico may hold a PNG (6-byte header, one 16-byte entry, the PNG)
if (assets.favicon32) {
  const png = readFileSync(join(SRC, "assets", "favicon-32.png")), ico = Buffer.alloc(22);
  ico.writeUInt16LE(1, 2); ico.writeUInt16LE(1, 4); // type icon, one image
  ico[6] = png.readUInt32BE(16); ico[7] = png.readUInt32BE(20); // width, height (as bytes; 0 would mean 256)
  ico.writeUInt16LE(1, 10); ico.writeUInt16LE(32, 12); ico.writeUInt32LE(png.length, 14); ico.writeUInt32LE(22, 18);
  out("favicon.ico", Buffer.concat([ico, png]));
}
// /.well-known/security.txt (RFC 9116): how to report a vulnerability is what SECURITY.md in the repository says (privately, through the Security tab)
out(".well-known/security.txt", [
  "Contact: https://github.com/Mistgate/mistgate/security",
  "Expires: " + new Date(Date.now() + 365 * 864e5).toISOString(), // a year from this build
  "Preferred-Languages: en, ru",
  "Policy: https://github.com/Mistgate/mistgate/blob/main/SECURITY.md",
  "Canonical: " + SITE + "/.well-known/security.txt",
].join("\n") + "\n");

// ---- content ----
const walk = (dir) => readdirSync(dir).flatMap((n) => { const p = join(dir, n); return statSync(p).isDirectory() ? walk(p) : p.endsWith(".md") ? [p] : []; });
function readPage(lang, file) {
  const raw = readFileSync(file, "utf8").replace(/^﻿/, "").replace(/\r\n?/g, "\n");
  const m = /^---\n([\s\S]*?)\n---\n?/.exec(raw);
  const key = relative(join(DOCS, lang), file).replace(/\\/g, "/").replace(/\.md$/, "");
  let fm = {};
  try { fm = m ? YAML.parse(m[1]) ?? {} : {}; } catch {
    // an unquoted ": " inside a value is not valid YAML (GitHub shows it as an error too); read "key: rest of line" instead
    warn(`${lang}/${key}.md: front matter is not valid YAML (quote the value); read line by line`);
    fm = Object.fromEntries(m[1].split("\n").map((l) => /^(\w+):\s*(.*)$/.exec(l)).filter(Boolean).map((x) => [x[1], x[2].replace(/^(["'])(.*)\1$/, "$2")]));
  }
  if (!fm.title) warn(`${lang}/${key}.md: no title in front matter`);
  if (!fm.description) warn(`${lang}/${key}.md: no description in front matter`);
  return { lang, key, url: pageUrl(lang, key), date: dates.get(`${lang}/${key}.md`), title: String(fm.title ?? key), seoTitle: fm.seoTitle ? String(fm.seoTitle) : undefined, description: String(fm.description ?? ""),
    // meta: a map in the front matter, the chips under the lead ("Who: the owner")
    meta: fm.meta && typeof fm.meta === "object" && !Array.isArray(fm.meta) ? Object.entries(fm.meta).map(([k, v]) => [k, String(v)]) : [], body: m ? raw.slice(m[0].length) : raw };
}

// the star count on the GitHub button, if GitHub answers within 5 s (an offline build has none; app.js refreshes it anyway).
// MG_STARS sets it instead, "" for none: the tests build without the network.
const stars = "MG_STARS" in process.env ? Number(process.env.MG_STARS) || null
  : await fetch(GITHUB.replace("//github.com/", "//api.github.com/repos/"), { headers: { "user-agent": "mistgate-docs-build" }, signal: AbortSignal.timeout(5000) })
    .then((r) => (r.ok ? r.json() : {})).then((j) => (Number.isInteger(j.stargazers_count) ? j.stargazers_count : null)).catch(() => null);

const highlight = await createHl();
const site = {}; // lang -> {pages: Map, nav: [...], seq: [...]}
const flat = (g) => g.items.flatMap((x) => [x, ...(x.kids ?? [])]); // the pages of a sidebar group, children after their hub

for (const lang of LANGS) {
  const dir = join(DOCS, lang);
  if (!existsSync(dir)) { if (COMPLETE[lang]) warn(`docs/${lang} does not exist`); continue; } // a language still being translated may not have started
  const pages = new Map(walk(dir).map((f) => readPage(lang, f)).map((p) => [p.key, p]));
  if (!pages.has("index")) { warn(`docs/${lang}/index.md is missing: no home page, no sidebar order`); continue; }

  // sidebar order: the H3 groups and bullet links of index.md, and nothing else. A language still being translated lists
  // every English page: one it lacks is the English page (en: true, the EN mark) under the name its index.md gives it.
  const english = lang !== "en" && !COMPLETE[lang] ? site.en?.pages : null;
  const item = (key, name) => pages.has(key) ? { key, title: pages.get(key).title, url: pageUrl(lang, key) }
    : { key, title: name || english.get(key).title, titleLang: name ? null : "en", url: pageUrl("en", key), en: true };
  const keyOf = (href) => posix.normalize(href.replace(/\.md(#.*)?$/, ""));
  const listed = new Set(["index"]);
  const nav = [];
  parseNav(pages.get("index").body).forEach((g) => {
    const items = [];
    for (const l of g.links) {
      if (!/\.md(#.*)?$/.test(l.href) || /^[a-z]+:/i.test(l.href)) continue;
      const key = keyOf(l.href);
      if (!pages.has(key) && !english?.has(key)) { warn(`${lang}/index.md lists ${key}.md, which does not exist yet (left out of the sidebar)`); continue; }
      if (listed.has(key)) continue;
      listed.add(key);
      const it = { ...item(key, l.text), sub: l.sub };
      // a link nested under a bullet is a child of that bullet's page (a hub)
      if (l.depth === 2 && items.length) (items.at(-1).kids ??= []).push(it); else items.push(it);
    }
    if (items.length) nav.push({ title: g.title, items });
  });
  // English pages its index.md does not list (yet) join the group in the same place as in English
  if (english) site.en.nav.forEach((g, n) => {
    for (const x of g.items) {
      if (!listed.has(x.key)) { listed.add(x.key); (nav[n] ?? nav[nav.push({ title: g.title, items: [] }) - 1]).items.push(item(x.key)); }
      const hub = x.kids && nav.flatMap((y) => y.items).find((y) => y.key === x.key);
      for (const k of x.kids ?? []) if (!listed.has(k.key)) { listed.add(k.key); (hub ? (hub.kids ??= []) : nav[n].items).push(item(k.key)); }
    }
  });
  const orphans = [...pages.keys()].filter((k) => !listed.has(k));
  if (orphans.length) {
    orphans.forEach((k) => warn(`${lang}/${k}.md exists but is not listed in ${lang}/index.md (put into "${T[lang].other}")`));
    nav.push({ title: T[lang].other, items: orphans.map((key) => ({ key, title: pages.get(key).title, url: pageUrl(lang, key) })) });
  }
  const seq = [{ key: "index", title: pages.get("index").title, url: pageUrl(lang, "index") }, ...nav.flatMap(flat)];
  site[lang] = { pages, nav, seq };
}

// ---- render ----
const written = new Map(); // url -> Set of ids, for the link check
const searchIdx = {};
for (const lang of Object.keys(site)) {
  const { pages, nav, seq } = site[lang];
  const t = T[lang];
  const render = createRenderer(lang, t, highlight);
  searchIdx[lang] = [];
  // a hub is rendered after its children: it needs their headings (the sections that moved out of it)
  const hubs = new Map(nav.flatMap((g) => g.items).filter((x) => x.kids).map((x) => [x.key, x]));
  for (const page of [...pages.values()].sort((a, b) => hubs.has(a.key) - hubs.has(b.key))) {
    page.headings = [];
    page.codes = new Map();
    const w = (m) => warn(`${lang}/${page.key}.md: ${m}`);
    const env = { lang, key: page.key, dir: dirname(join(DOCS, lang, page.key)), dirEn: dirname(join(DOCS, "en", page.key)), pages, warn: w, headings: page.headings, codes: page.codes, answersFrom: lang === "en" ? null : site.en?.pages.get(page.key)?.answers,
      // English is written first: the ids of an English page this language links to but has not translated
      english: !COMPLETE[lang] && lang !== "en" ? (key) => (site.en?.pages.has(key) ? written.get(pageUrl("en", key)) : null) : null };
    page.html = render(page.body, env);
    page.scripts = [...(env.scripts ?? [])].filter((n) => assets.lazy[n] || w(`no page asset "${n}" (build.mjs LAZY)`));
    page.answers = env.answers;
    page.kp = env.kp; // the page opens with key points: "In short" leads its contents
    const i = seq.findIndex((s) => s.key === page.key);
    const others = LANGS.filter((l) => l !== lang && site[l]?.pages.has(page.key));
    // the language menu: every language that has docs; the same page where it exists there, else that language's home
    const langLinks = LANGS.filter((l) => site[l]).map((l) => ({ lang: l, url: pageUrl(l, site[l].pages.has(page.key) ? page.key : "index") }));
    const alternates = [lang, ...others].map((l) => ({ lang: T[l].hreflang, url: pageUrl(l, page.key) }));
    if (site.en?.pages.has(page.key)) alternates.push({ lang: "x-default", url: pageUrl("en", page.key) });
    const crumbGroup = nav.find((g) => flat(g).some((x) => x.key === page.key))?.title;
    const parent = [...hubs.values()].find((x) => x.kids.some((k) => k.key === page.key));
    // a section that moved from a hub to a child keeps its address: id -> the child's url, app.js sends the reader on
    const own = new Set(page.headings.map((h) => h.id)), moved = {};
    for (const k of hubs.get(page.key)?.kids ?? []) for (const h of (k.en ? site.en.pages.get(k.key) : pages.get(k.key)).headings) if (!own.has(h.id)) moved[h.id] ??= k.url;
    const html = renderDoc({
      lang, t, page, nav, assets, prev: seq[i - 1], next: seq[i + 1], crumbGroup, parent, moved, alternates, langLinks, stars,
    });
    out(page.url.slice(1) + "index.html", html);
    written.set(page.url, new Set([...html.matchAll(/\sid="([^"]+)"/g)].map((m) => m[1])));
    page.alternates = alternates;
    searchIdx[lang].push({ t: page.title, d: page.description, g: crumbGroup ?? "", u: page.url, h: page.key === "index" ? [] : page.headings.filter((h) => h.level <= 4).map((h) => [h.title, h.id]), k: page.key === "index" ? [] : [...page.codes].map(([c, x]) => (x.def ? [c, x.id, 1] : [c, x.id])) });
  }
  // the English pages its sidebar lists are found by the name the sidebar gives them, under its group
  for (const g of nav) for (const x of flat(g)) {
    const en = x.en && searchIdx.en?.find((p) => p.u === x.url);
    if (en) searchIdx[lang].push({ ...en, t: x.title, g: g.title });
  }
  out(pageUrl(lang, "search-index.json").slice(1).replace(/\/$/, ""), JSON.stringify(searchIdx[lang]));
}
out("404.html", render404({ assets, others: LANGS.filter((l) => l !== "en" && site[l]) }));

// ---- sitemap, robots, headers ----
const urls = Object.values(site).flatMap((s) => [...s.pages.values()]);
const llmsPages = [...urls].sort((a, b) => a.url.localeCompare(b.url)).map((p) => `- [${p.title}](${SITE}${p.url}): ${p.description}`).join("\n");
out("llms.txt", `# Mistgate documentation\n\n> Self-hosted VPN fleet panel and Go node agent. The panel and node agent are static Go binaries; no Docker runtime is required.\n\n## AI and installation\n\n- [AI agent guide](${SITE}/getting-started/ai-agents/): ready prompts to install the panel over SSH, run the fleet through owner-approved MCP tools, and contribute to the code.\n- [Install the panel](${SITE}/getting-started/install-panel/): the official release binaries, mistgate setup and the systemd unit.\n- [Install a node over SSH](${SITE}/getting-started/ssh-install/)\n- [Repository agent instructions](https://github.com/Mistgate/mistgate/blob/main/AGENTS.md)\n- [MCP tool reference](${SITE}/reference/mcp/)\n\n## All pages\n\n${llmsPages}\n`);
out("sitemap.xml", `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">
${urls.map((p) => `<url><loc>${SITE}${p.url}</loc>${p.date ? `<lastmod>${p.date}</lastmod>` : ""}${p.alternates.length > 1 ? "\n" + p.alternates.map((a) => `  <xhtml:link rel="alternate" hreflang="${a.lang}" href="${SITE}${a.url}"/>`).join("\n") + "\n" : ""}</url>`).join("\n")}
</urlset>
`);
// the functions of site/functions (the visit counter and the install count) run only here; every other request goes straight to the assets
out("_routes.json", JSON.stringify({ version: 1, include: ["/api/p", "/install.sh"], exclude: [] }) + "\n");
out("robots.txt", `User-agent: *\nAllow: /\n\nSitemap: ${SITE}/sitemap.xml\n`);
// pages that moved: old address -> new page key (Cloudflare Pages reads _redirects)
const MOVED = { "roadmap/m2-ssh-provisioning": "roadmap/status" };
// only in the languages that have the new page (a language added later has no old addresses, and a redirect must not lead nowhere)
out("_redirects", Object.entries(MOVED).flatMap(([from, to]) => LANGS.filter((l) => site[l]?.pages.has(to)).flatMap((l) => {
  const src = pageUrl(l, from), dst = pageUrl(l, to);
  return [`${src} ${dst} 301`, `${src.slice(0, -1)} ${dst} 301`];
})).join("\n") + "\n");
const initHash = createHash("sha256").update(THEME_INIT).digest("base64");
out("_headers", `/*
  X-Content-Type-Options: nosniff
  Strict-Transport-Security: max-age=31536000
  Referrer-Policy: strict-origin-when-cross-origin
  X-Frame-Options: DENY
  Permissions-Policy: camera=(), microphone=(), geolocation=(), interest-cohort=()
  Content-Security-Policy: default-src 'self'; script-src 'self' 'sha256-${initHash}'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self' https://api.github.com; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'

/assets/*
  Cache-Control: public, max-age=31536000, immutable

/fonts/*
  Cache-Control: public, max-age=2592000

/install.sh
  Content-Type: text/plain; charset=utf-8
  Cache-Control: public, max-age=300

https://mistgate-docs.pages.dev/*
  X-Robots-Tag: noindex
`);

// ---- link check: every internal href/src must land on a written page, asset or anchor ----
const files = new Set(walk2(DIST).map((f) => "/" + relative(DIST, f).replace(/\\/g, "/")));
function walk2(d) { return readdirSync(d).flatMap((n) => { const p = join(d, n); return statSync(p).isDirectory() ? walk2(p) : [p]; }); }
const broken = [];
const landings = new Set(LANGS.map(landingUrl));
for (const f of files) {
  if (!f.endsWith(".html")) continue;
  const html = readFileSync(join(DIST, f), "utf8");
  const self = f.replace(/index\.html$/, "");
  for (const m of html.matchAll(/(?:href|src)="([^"]+)"/g)) {
    const h = m[1];
    if (/^(https?:|mailto:|data:)/.test(h)) continue;
    if (landings.has(h)) continue; // the landing (/, /ru/ ...) is built by landing/ and checked by merge.mjs
    const [path, rawFrag] = h.split("#");
    const frag = rawFrag && decodeURIComponent(rawFrag); // markdown-it percent-encodes a Cyrillic anchor; the id is raw
    const target = path === "" ? self : path;
    const ok = written.has(target) ? (!frag || written.get(target).has(frag) || (frag === "content" || frag === "nav")) : files.has(target);
    if (!ok) broken.push(`${f}: ${h}`);
  }
}

// ---- report ----
const nPages = urls.length;
console.log(`built ${nPages} pages (${Object.entries(site).map(([l, s]) => `${l}: ${s.pages.size}`).join(", ")}) -> dist/ , ${files.size} files, GitHub stars: ${stars ?? "none"}`);
const uniq = [...new Set(warnings)];
if (uniq.length) console.log(`\n${uniq.length} warning(s):\n` + uniq.map((w) => "  - " + w).join("\n"));
if (broken.length) { console.log(`\n${broken.length} BROKEN internal link(s):\n` + [...new Set(broken)].map((b) => "  ! " + b).join("\n")); process.exitCode = 1; }
else console.log("\nno broken internal links");
