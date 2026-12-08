// The walks through the admin (```tour and the list under it) and the flows (```flow): what the renderer writes, what
// stays when the convention is not met, which pages have them, and that the buttons of a sketch are the admin's own words.
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import MarkdownIt from "markdown-it";
import { createHl, createRenderer } from "../src/markdown.mjs";
import { parseTour, parseFlow } from "../src/tours.mjs";
import { T } from "../src/layout.mjs";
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

const TOUR = "```tour\nHealth [Check now] (2)\n[Alerts]* [Checks]\n\n(1) de1 · <down> | {22}\n```\n";
test("a tour block with a list under it is a walk: the items are radios, the sketch carries the marks of the steps", () => {
  const { html: out, env } = html(`## Health\n\n${TOUR}\n1. **Alert row.** what is [wrong](b.md)\n2. **Check now**: starts a round\n\nAfter.\n`);
  assert.equal(count(out, /<input type="radio" name="tour1"/g), 2);
  assert.equal(count(out, / checked/g), 1, "the first step is the chosen one before any click");
  assert.match(out, /<ol class="tour__steps"><li><label><input type="radio" name="tour1" checked aria-label="1\. Alert row">/);
  assert.match(out, /<b>Alert row<\/b><span>What is <a href="\/guide\/b\/">wrong<\/a><\/span>/, "the name loses its full stop, the text keeps its links");
  assert.match(out, /<b>Check now<\/b><span>Starts a round<\/span>/);
  assert.match(out, /<div class="tw" aria-hidden="true"><div class="tw__bar"><span class="tw__text">Health<\/span><span class="tw__btn" data-s="2">Check now<i class="tw__n">2<\/i><\/span><\/div>/);
  assert.match(out, /<span class="tw__btn on">Alerts<\/span><span class="tw__btn">Checks<\/span>/);
  assert.match(out, /<div class="tw__r tw__r--cells" data-s="1"><i class="tw__n">1<\/i><span class="tw__c"><span class="tw__text">de1 · &lt;down&gt;<\/span><\/span><span class="tw__c"><span class="tw__field">22<\/span><\/span><\/div>/);
  assert.ok(!out.includes("<pre"), "the block is not shown as code");
  assert.match(out, /<p>After\.<\/p>/);
  assert.deepEqual([...env.scripts], ["tours"], "the page asks for the tours stylesheet and for no script");
});

test("a tour keeps a bulleted list bulleted, takes items without a name, and says $ for a terminal", () => {
  const { html: out } = html("```tour\n$ mistgate edge deploy\n(1) bundle\n```\n\n- Downloads the bundle.\n- Writes the **key file**.\n");
  assert.match(out, /<ul class="tour__steps"><li><label><input type="radio" name="tour1" checked aria-label="1"><span class="tour__n" aria-hidden="true">01<\/span><span class="tour__t"><span>Downloads the bundle\.<\/span>/);
  assert.match(out, /<div class="tw tw--term"/);
  assert.match(out, /Writes the <strong>key file<\/strong>\./);
});

test("without a plain list under it a tour block is the sketch alone, and the list stays a list", () => {
  const alone = html(`${TOUR}\nText.\n`).html;
  assert.match(alone, /<div class="tour tour--still"><div class="tw"/);
  assert.ok(!alone.includes("<input"));
  const nested = html(`${TOUR}\n1. One\n   - inside\n2. Two\n`).html;
  assert.match(nested, /<div class="tour tour--still">/);
  assert.match(nested, /<ol>\s*<li>/);
});

test("steps that are paragraphs keep the text's width: the walk is marked long", () => {
  const long = "word ".repeat(40);
  assert.match(html(`${TOUR}\n1. **A.** ${long}\n2. **B.** ${long}\n`).html, /<div class="tour tour--long">/);
  assert.match(html(`${TOUR}\n1. **A.** short\n2. **B.** short\n`).html, /<div class="tour">/);
});

const FLOW = "```flow\nApp → Node\nNone: [QUIC] Plain QUIC\nGecko (experimental): [x9] [$k] In <fragments>\n```\n";
test("a flow block is a wire with its variants: radios to choose one, every variant's name and caption in the page", () => {
  const { html: out, env, warnings } = html(FLOW);
  assert.deepEqual(warnings, []);
  assert.equal(count(out, /<input type="radio" name="flow1"/g), 2);
  assert.match(out, /<div class="flow__opts" role="radiogroup" aria-label="Options"><label><input type="radio" name="flow1" checked><span>None<\/span>/);
  assert.match(out, /<p class="flow__t"><b>Gecko \(experimental\)<\/b> <span>In &lt;fragments&gt;<\/span><\/p>/);
  assert.match(out, /<div class="flow__w" aria-hidden="true"><span class="flow__e">App<\/span><span class="flow__l"><span class="flow__p"><span>QUIC<\/span><\/span>/);
  assert.equal(count(out, /<span class="flow__p"><span>x9<\/span><span>\$k<\/span><\/span>/g), 4, "four trains: three on the wire and the one that enters");
  assert.deepEqual([...env.scripts], ["tours"]);
  assert.deepEqual(parseFlow("App -> Node\nA: [x] y").variants, [{ name: "A", packets: ["x"], text: "y" }]);
});

test("a flow says what it cannot show", () => {
  const { warnings } = html("```flow\nApp, Node\nNone: plain\n```\n");
  assert.equal(warnings.length, 2);
  assert.match(warnings[0], /two ends/);
  assert.match(warnings[1], /cannot show "None: plain"/);
});

// ---- the pages ----
// Which page has which walk: the number of its steps (the list under the block). The same in every language that has
// the page; parity.test.mjs already counts the blocks themselves.
const TOURS = {
  index: [4, 4], "getting-started/first-users": [4], "getting-started/install-panel": [3], "getting-started/ssh-install": [4], "getting-started/install-edge": [8],
  "guide/hysteria2": [4], "guide/nodes": [3], "guide/profiles": [3], "guide/users-and-groups": [2],
  "operations/health/alerts": [4], "operations/health/checks": [4], "operations/health/doctor": [4], "operations/reachability": [4], "operations/updates": [4],
};
const FLOWS = { "guide/hysteria2": [3] };
/** The tours of a page: [{src, steps}], steps counted the way the renderer does (a list right under the block). */
function toursOf(src) {
  const tk = md.parse(body(src), {}), out = [];
  tk.forEach((t, i) => {
    if (t.type !== "fence" || t.info.trim() !== "tour") return;
    let steps = 0;
    if (/_list_open$/.test(tk[i + 1]?.type)) for (let j = i + 2; tk[j].type === "list_item_open"; j += 5) steps++;
    out.push({ src: t.content, steps });
  });
  return out;
}
const flowsOf = (src) => md.parse(body(src), {}).filter((t) => t.type === "fence" && t.info.trim() === "flow").map((t) => parseFlow(t.content));

test("the walks and the flows stand on the pages that were given them, with the same shape in every language", () => {
  const bad = [];
  for (const [lang, set] of Object.entries(docs)) for (const [key, src] of Object.entries(set)) {
    const tours = toursOf(src), flows = flowsOf(src);
    if (JSON.stringify(tours.map((t) => t.steps)) !== JSON.stringify(TOURS[key] ?? [])) bad.push(`${lang}/${key}: tours with steps ${JSON.stringify(tours.map((t) => t.steps))}, expected ${JSON.stringify(TOURS[key] ?? [])}`);
    if (JSON.stringify(flows.map((f) => f.variants.length)) !== JSON.stringify(FLOWS[key] ?? [])) bad.push(`${lang}/${key}: flows ${JSON.stringify(flows.map((f) => f.variants.length))}, expected ${JSON.stringify(FLOWS[key] ?? [])}`);
    // a sketch marks only steps that exist, and is drawn alike in every language: the same lines, buttons and marks
    const shape = (t) => { const d = parseTour(t.src); return JSON.stringify([d.term, d.blocks.map((b) => b.map((r) => r.cells.length)), d.names.length, d.steps]); };
    tours.forEach((t, n) => {
      const over = parseTour(t.src).steps.filter((s) => s > t.steps);
      if (over.length) bad.push(`${lang}/${key}: tour ${n + 1} marks step ${over} of ${t.steps}`);
      const en = toursOf(docs.en[key] ?? "")[n];
      if (en && shape(t) !== shape(en)) bad.push(`${lang}/${key}: tour ${n + 1} is drawn differently from English`);
    });
    flows.forEach((f, n) => { const en = flowsOf(docs.en[key] ?? "")[n]; if (en && JSON.stringify(f.variants.map((v) => v.packets)) !== JSON.stringify(en.variants.map((v) => v.packets))) bad.push(`${lang}/${key}: flow ${n + 1} has other packets than English`); });
  }
  assert.deepEqual(bad, []);
});

// A [button] of a sketch is a name the reader will look for in the admin: it must be one of the admin's own strings in
// that language (web/src/i18n). A placeholder of the admin's string ("Update {n} nodes") stands for any text.
function adminStrings() {
  const dir = join(site, "..", "web", "src", "i18n"), out = {};
  for (const f of readdirSync(dir)) {
    if (!f.endsWith(".ts") || f.includes(".test.")) continue;
    const own = /^(en|ru|zh|fa|tr)\.ts$/.exec(f)?.[1], text = readFileSync(join(dir, f), "utf8");
    const parts = own ? ["", own, text] : text.split(/^export const (en|ru|zh|fa|tr)\b[^\n]*$/m);
    for (let i = 1; i < parts.length; i += 2) for (const m of parts[i + 1].matchAll(/^\s*"[^"]+":\s*"((?:[^"\\]|\\.)*)"/gm)) for (const form of m[1].replace(/\\(.)/g, "$1").split("|")) {
      const o = (out[parts[i]] ??= { plain: new Set(), shaped: [] });
      if (form.includes("{")) o.shaped.push(new RegExp("^" + form.split(/\{\w+\}/).map((s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join(".+") + "$"));
      else o.plain.add(form);
    }
  }
  return out;
}

test("every button of a sketch of the admin is one of the admin's own strings in that language", () => {
  const ui = adminStrings(), bad = [];
  assert.ok(ui.en.plain.has("Sign in with passkey") && ui.fa.plain.size > 1000, "the admin's dictionaries were read");
  for (const [lang, set] of Object.entries(docs)) for (const [key, src] of Object.entries(set)) for (const t of toursOf(src)) {
    const d = parseTour(t.src);
    if (d.term) continue; // a terminal has no buttons of the admin
    for (const name of d.names) if (!ui[lang].plain.has(name) && !ui[lang].shaped.some((re) => re.test(name))) bad.push(`${lang}/${key}: [${name}]`);
  }
  assert.deepEqual(bad, []);
});

test("the tours stylesheet is loaded by the pages with a walk or a flow, and only by them", () => {
  const built = (p) => readFileSync(join(site, "dist", p, "index.html"), "utf8");
  const href = /<link rel="stylesheet" href="(\/assets\/tours\.[0-9a-f]{8}\.css)">/.exec(built("guide/hysteria2"))?.[1];
  assert.ok(href && readFileSync(join(site, "dist", href), "utf8").includes(".tour__steps"));
  assert.match(built("fa/getting-started/install-panel"), /assets\/tours\./);
  assert.ok(!built("getting-started/requirements").includes("/assets/tours."));
  assert.ok(!/<script src="\/assets\/tours\./.test(built("guide/hysteria2")), "no script of its own");
});
