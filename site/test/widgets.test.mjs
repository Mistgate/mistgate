// The widgets of an article (src/markdown.mjs, src/stages.mjs, assets/widgets.css, assets/page.js): tabs, the domain
// field, a checklist, a sequence by stages, a QR picture. Each is shown to render from its spelling, to stay plain
// content where the spelling is not met, and to ask for the page script only when it needs one. The last tests name the
// pages that use each one: a page outside the lists that starts matching was caught by accident.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import MarkdownIt from "markdown-it";
import { createHl, createRenderer, findBlocks } from "../src/markdown.mjs";
import { STAGED, parseStages } from "../src/stages.mjs";
import { T, renderDoc } from "../src/layout.mjs";
import { loadDocs } from "../wiki.mjs";

const site = dirname(dirname(fileURLToPath(import.meta.url)));
const docs = loadDocs(join(site, "..", "docs"));
const md = new MarkdownIt();
const body = (src) => src.replace(/^﻿?---\r?\n[\s\S]*?\r?\n---\r?\n/, "");
const render = createRenderer("en", T.en, await createHl());
const pages = new Map(["guide/a", "guide/b"].map((k) => [k, {}]));
function html(src) {
  const warnings = [], env = { lang: "en", key: "guide/a", dir: site, dirEn: site, pages, warn: (m) => warnings.push(m), headings: [], codes: new Map() };
  return { html: render(src, env), env, warnings };
}
const count = (s, re) => (s.match(re) ?? []).length;

test("h5 sections in a row are tabs: a tablist written for the script, the first panel open, a --- closes the last", () => {
  const r = html("## A\n\nBefore.\n\n##### One\n\nFirst.\n\n```sh\necho 1\n```\n\n##### Two `x`\n\nSecond.\n\n---\n\nAfter.\n\n## VLESS\n");
  assert.equal(count(r.html, /role="tab"/g), 2);
  assert.match(r.html, /<div class="tabs"><div class="tabs__list" role="tablist" aria-label="Options"><button type="button" role="tab" id="tab1-0" aria-controls="tabp1-0" aria-selected="true">One<\/button><button type="button" role="tab" id="tab1-1" aria-controls="tabp1-1" aria-selected="false" tabindex="-1">Two x<\/button><\/div>/);
  assert.match(r.html, /<div class="tabs__p on" role="tabpanel" id="tabp1-0" aria-labelledby="tab1-0">\s*<h5>One<\/h5>\s*<p>First\.<\/p>/);
  assert.match(r.html, /<div class="tabs__p" role="tabpanel" id="tabp1-1" aria-labelledby="tab1-1">\s*<h5>Two <code>x<\/code><\/h5>\s*<p>Second\.<\/p>\s*<\/div><\/div>\s*<p>After\.<\/p>/, "the text after --- is outside the tabs");
  assert.ok(!r.html.includes("<hr"), "the --- is not drawn");
  assert.equal(count(r.html, /<div/g), count(r.html, /<\/div>/g));
  assert.deepEqual([...r.env.scripts], ["page"]);
  for (const l of Object.keys(T)) assert.ok(T[l].tabs, `${l}: tabs`);
});

test("a tab's name takes no address: a chapter of the same name keeps its id", () => {
  const r = html("## A\n\n##### VLESS\n\nx\n\n##### Other\n\ny\n\n## VLESS\n\nText.\n");
  assert.match(r.html, /<h5>VLESS<\/h5>/);
  assert.match(r.html, /<h2 id="vless"/);
  assert.deepEqual(r.env.headings.map((h) => h.id), ["a", "vless"]);
});

test("an h5 on its own, or apart from the next, stays a heading; tabs and spoilers side by side nest cleanly", () => {
  for (const not of ["## A\n\n##### Alone\n\nText.\n", "## A\n\n##### One\n\nx\n\n---\n\nBetween.\n\n##### Two\n\ny\n"]) {
    const r = html(not);
    assert.ok(!r.html.includes("tabs") && !r.env.scripts, not);
  }
  const r = html("## A\n\n#### Q\n\nAnswer.\n\n##### One\n\nx\n\n##### Two\n\ny\n\n#### Q2\n\nAnswer.\n\n## B\n");
  assert.equal(count(r.html, /<div/g), count(r.html, /<\/div>/g));
  assert.match(r.html, /<\/div><\/details><\/div>\s*<div class="tabs">/, "the spoiler closes before the tabs open");
  assert.match(r.html, /<p>y<\/p>\s*<\/div><\/div>\s*<div class="dx-ds">/, "the tabs close before the next spoiler opens");
});

test("a domain block is the field of the page script; its label is the block's own words", () => {
  const r = html("## A\n\n```domain\nYour panel domain: panel.example.com\n```\n\n```sh\ncurl https://panel.example.com\n```\n");
  assert.match(r.html, /<p class="domf"><label for="dom1">Your panel domain<\/label><span class="domf__in"><span aria-hidden="true">https:\/\/<\/span><input id="dom1" type="text" data-domain value="panel\.example\.com"/);
  assert.deepEqual([...r.env.scripts], ["page"]);
  assert.match(html("```domain\n面板域名：panel.example.com\n```\n").html, /<label for="dom1">面板域名<\/label>.*value="panel\.example\.com"/);
  const bad = html("```domain\npanel.example.com\n```\n");
  assert.ok(!bad.html.includes("domf") && bad.warnings.length === 1);
});

test("a list of questions over options with verdicts is a checklist: radios and the verdicts, no script", () => {
  const src = "## A\n\n- **System**\n  - Ubuntu: **Fits.** Has `nft`.\n  - Other: **No.** See [B](b.md).\n- **Address**\n  - A domain: **Yes.** Fine.\n  - An IP: **Pinned.** Fine too.\n\nAfter.\n";
  const r = html(src);
  assert.equal(count(r.html, /<fieldset class="ck__q">/g), 2);
  assert.match(r.html, /<legend>System<\/legend><div class="ck__g"><label><input type="radio" name="ck1-0" checked><span>Ubuntu<\/span><\/label><label><input type="radio" name="ck1-0"><span>Other<\/span><\/label><\/div>/);
  assert.match(r.html, /<ul class="ck__r" aria-live="polite"><li><span class="ck__o">Ubuntu<\/span><strong>Fits\.<\/strong> Has <code>nft<\/code>\.<\/li><li><span class="ck__o">Other<\/span><strong>No\.<\/strong> See <a href="\/guide\/b\/">B<\/a>\.<\/li><\/ul>/, "the verdict keeps its marks, and its link is a site link");
  assert.match(r.html, /name="ck1-1" checked/);
  assert.match(r.html, /<\/div>\s*<p>After\.<\/p>/);
  assert.equal(r.env.scripts, undefined);
  for (const not of ["- **System**\n  - Ubuntu: fits\n  - Other: no\n", "- **System**\n  - Ubuntu: **Fits.** x\n", "- System\n  - Ubuntu: **Fits.** x\n  - Other: **No.** y\n", "- **System** and more\n  - Ubuntu: **Fits.** x\n  - Other: **No.** y\n", "- **System**\n  - Ubuntu: **Fits.** x\n  - Other: **No.** y\n- plain\n"]) {
    assert.ok(!html(not).html.includes("ck__"), not);
  }
});

const SEQ = "sequenceDiagram\n  accTitle: Installing\n  accDescr: You, the panel and the server.\n  participant Y as You\n  participant P as Panel\n  participant S as Server\n  %% stage: Server\n  Y->>P: address\n  P->>S: read the key\n  P-->>Y: fingerprint\n  %% stage: Install\n  P->>S: send the agent\n  S->>P: the agent connects\n";
test("a sequence diagram with stage comments is shown by stages: lanes, radios, every message of every stage in the page", () => {
  assert.ok(STAGED.test(SEQ) && !STAGED.test(SEQ.replace(/%% stage/g, "%% note")));
  const d = parseStages(SEQ);
  assert.deepEqual(d.who.map((w) => w[1]), ["You", "Panel", "Server"]);
  assert.deepEqual(d.stages.map((s) => [s.name, s.msgs.length]), [["Server", 3], ["Install", 2]]);
  assert.deepEqual(d.stages[0].msgs[2], { from: 1, to: 0, reply: true, text: "fingerprint" });
  const r = html("## A\n\n```mermaid\n" + SEQ + "```\n");
  assert.match(r.html, /<figure class="sx" style="--n:3">\s*<div class="sx__steps" role="radiogroup" aria-label="Installing"><label><input type="radio" name="sx1" checked><span><b>1<\/b>Server<\/span><\/label><label><input type="radio" name="sx1"><span><b>2<\/b>Install<\/span>/);
  assert.equal(count(r.html, /<section class="sx__st">/g), 2);
  assert.match(r.html, /<li class="sx__m sx__m--back sx__m--reply" style="--s:0;--e:1;--w:1;--i:2"><span class="sr">Panel → You: <\/span><span class="sx__l">fingerprint<\/span>/);
  assert.match(r.html, /<li class="sx__m sx__m--back" style="--s:1;--e:0;--w:1;--i:1"><span class="sr">Server → Panel: <\/span>/);
  assert.match(r.html, /<figcaption class="sr">You, the panel and the server\.<\/figcaption>/);
  assert.ok(!r.html.includes("<svg") && r.env.scripts === undefined && r.warnings.length === 0);
});

test("a staged diagram says what it cannot show instead of dropping it", () => {
  const w = [];
  parseStages(SEQ + "  Note over Y,S: a note\n  X->>P: from nobody\n", (m) => w.push(m));
  assert.equal(w.length, 2);
  parseStages("sequenceDiagram\n  participant Y as You\n  participant P as Panel\n  Y->>P: before any stage\n  %% stage: One\n", (m) => w.push(m));
  assert.equal(w.length, 3);
});

test("a picture from images/qr is a QR figure with its caption", () => {
  const r = html("## A\n\n![The QR code of the link](../../images/qr/subscription-link.svg)\n");
  assert.match(r.html, /<figure class="qr"><img src="\/img\/qr\/subscription-link\.svg" alt="The QR code of the link" width="132" height="132" loading="lazy"><figcaption aria-hidden="true">The QR code of the link<\/figcaption><\/figure>/);
  const svg = readFileSync(join(site, "..", "docs", "images", "qr", "subscription-link.svg"), "utf8");
  assert.match(svg, /^<svg xmlns="http:\/\/www\.w3\.org\/2000\/svg" viewBox="-3 -3 35 35"/, "version 3: 29 modules and the quiet zone");
  assert.ok(!/<script|href=|on\w+=/.test(svg));
});

test("a page loads its own script only when its rendering asked for one", () => {
  const page = { key: "guide/a", url: "/guide/a/", title: "A", description: "About A.", meta: [], html: "", headings: [] };
  const ctx = { lang: "en", t: T.en, nav: [], assets: { css: "/a.css", js: "/a.js", lazy: { page: { js: "/assets/page.1.js" }, tours: { js: "/assets/tours.1.js", css: "/assets/tours.1.css" } } }, langLinks: [], alternates: [] };
  assert.ok(!renderDoc({ ...ctx, page }).includes("/assets/page."));
  assert.match(renderDoc({ ...ctx, page: { ...page, scripts: ["page"] } }), /<script src="\/a\.js" defer><\/script>\n<script src="\/assets\/page\.1\.js" defer><\/script>\n/);
  assert.match(renderDoc({ ...ctx, page: { ...page, scripts: ["tours"] } }), /<link rel="stylesheet" href="\/assets\/tours\.1\.css">\n<script src="\/assets\/tours\.1\.js" defer><\/script>/);
  // in the built site: the install page has tabs and the field, the requirements page (a checklist, CSS alone) does not
  const built = (p) => readFileSync(join(site, "dist", p, "index.html"), "utf8");
  const src = /<script src="(\/assets\/page\.[0-9a-f]{8}\.js)" defer>/.exec(built("getting-started/install-panel"))?.[1];
  assert.ok(src && readFileSync(join(site, "dist", src), "utf8").includes("data-domain"));
  assert.ok(!built("getting-started/requirements").includes("/assets/page."));
  assert.ok(!/\son[a-z]+="/.test(built("getting-started/install-panel").replace(/<pre[\s\S]*?<\/pre>/g, "")), "no inline handlers");
});

// Which pages use which widget, in every language that has the page. Tabs, the field and the stages are the same in
// every language (the page's structure); the checklist is new text, so a translation has it or not (parity.test.mjs).
const USES = {
  tabs: { "getting-started/install-panel": [3], "getting-started/ai-agents": [4], "operations/health/checks": [4] },
  domain: { "getting-started/install-panel": 1, index: 1 },
  stages: { "getting-started/ssh-install": 4 },
  qr: { "getting-started/first-users": 1 },
  checks: { "getting-started/requirements": 1 },
};
test("the widgets stand on the pages that were given them, the same in every language, and nowhere by accident", () => {
  const bad = [];
  for (const [lang, set] of Object.entries(docs)) for (const [key, src] of Object.entries(set)) {
    const tk = md.parse(body(src), {}), found = findBlocks(tk, { cards: key !== "index" }), fences = tk.filter((t) => t.type === "fence");
    const got = {
      tabs: found.tabs.map((g) => g.length),
      domain: fences.filter((t) => t.info.trim() === "domain").length,
      stages: fences.filter((t) => t.info.trim() === "mermaid" && STAGED.test(t.content)).flatMap((t) => parseStages(t.content).stages).length,
      qr: count(src, /\]\([^)]*images\/qr\/[a-z0-9-]+\.svg\)/g),
      checks: found.checks.length,
    };
    for (const w of Object.keys(USES)) {
      const want = USES[w][key] ?? (w === "tabs" ? [] : 0);
      if (w === "checks" && lang !== "en" && lang !== "ru" && !got.checks) continue;
      if (JSON.stringify(got[w]) !== JSON.stringify(want)) bad.push(`${lang}/${key}: ${w} ${JSON.stringify(got[w])}, expected ${JSON.stringify(want)}`);
    }
    if (tk.some((t) => t.type === "heading_open" && t.tag === "h5") && !found.tabs.length) bad.push(`${lang}/${key}: an h5 that is not a tab (it has no address and no place in the contents)`);
  }
  assert.deepEqual(bad, []);
});
