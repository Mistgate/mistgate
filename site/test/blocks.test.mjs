// The blocks of an article that Markdown spells by convention (src/markdown.mjs findBlocks): a kicker over an H2, the key
// points that open a page, cards of pages, an H4 as a spoiler, the caption of an admin clip. Each is shown to fire on its
// spelling and on nothing that only looks like it, and the pages nobody has dressed yet must not trip one by accident.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import MarkdownIt from "markdown-it";
import { createHl, createRenderer, findBlocks } from "../src/markdown.mjs";
import { T, renderDoc } from "../src/layout.mjs";
import { loadDocs } from "../wiki.mjs";

const site = dirname(dirname(fileURLToPath(import.meta.url)));
const docs = loadDocs(join(site, "..", "docs"));
const md = new MarkdownIt();
const body = (src) => src.replace(/^﻿?---\r?\n[\s\S]*?\r?\n---\r?\n/, "");
const render = createRenderer("en", T.en, await createHl());
const pages = new Map(["guide/a", "guide/b", "guide/c", "index"].map((k) => [k, {}]));
function html(src, key = "guide/a") {
  const env = { lang: "en", key, dir: site, dirEn: site, pages, warn: () => {}, headings: [], codes: new Map() };
  return { html: render(src, env), env };
}

// The pages that use the conventions on purpose. Add a page here in the change that dresses it (steps 5 and 6 of the
// redesign); a page outside the list that starts matching one was caught by accident: reword it or tighten the rule.
const DRESSED = new Set([
  "guide/nodes", "guide/nodes/list", "guide/nodes/page", "guide/nodes/entries", "guide/nodes/server", "guide/nodes/agent",
  "guide/subscriptions", "guide/subscriptions/link", "guide/subscriptions/apps", "guide/subscriptions/templates",
  "guide/mtproto", "guide/warp", "guide/relays", "guide/dns", "guide/torrent-protection", "guide/decoy-site", "guide/shared-port", "guide/notifications",
  "operations/health",
  "operations/health/checks",
  "operations/health/doctor",
  "operations/health/alerts",
  "operations/updates",
  "operations/updates/trust",
  "operations/updates/nodes",
  "operations/updates/panel",
  "operations/updates/channels",
  "operations/updates/os",
  "reference/mcp", "reference/mcp/read", "reference/mcp/write", "reference/mcp/plan", "reference/mcp/checks", "reference/cli", "reference/cli/panel", "reference/cli/node",
  "reference/benchmarks", "reference/benchmarks/results", "reference/benchmarks/method",
  "guide/hysteria2", "guide/vless", "guide/vless-and-hysteria2", "guide/trusttunnel", "guide/dns-tunnel", "guide/client-apps", "guide/assistant", "guide/subscription-host",
  "operations/backups", "operations/security", "operations/telegram-alerts", "operations/panel-watcher", "operations/probes", "operations/releases",
  "reference/configuration", "reference/api", "reference/architecture", "reference/comparison",
  "operations/troubleshooting", "operations/reachability", "reference/faq",
  "index", "getting-started/overview", "getting-started/requirements", "getting-started/first-users", "getting-started/install-panel",
  "guide/profiles", "guide/users-and-groups", "guide/amneziawg", "guide/wireguard", "guide/user-page",
  "getting-started/ssh-install", "getting-started/add-node", "getting-started/install-edge", "getting-started/ai-agents",
]);

test("no page of docs/en trips a kicker, key points or cards by accident; every H4 is a spoiler", () => {
  const hits = [];
  for (const [key, src] of Object.entries(docs.en)) {
    const tk = md.parse(body(src), {}), found = findBlocks(tk, { cards: key !== "index" });
    assert.equal(found.spoilers.length, tk.filter((t) => t.type === "heading_open" && t.tag === "h4" && t.level === 0).length, key);
    if (DRESSED.has(key)) continue;
    if (found.kickers.length) hits.push(`${key}: ${found.kickers.length} kicker(s)`);
    if (found.kp >= 0) hits.push(`${key}: key points`);
    if (found.cards.length) hits.push(`${key}: ${found.cards.length} card list(s)`);
  }
  assert.deepEqual(hits, []);
});

test("the lists of the home page stay lists (they are the sidebar's order), though each item is a link and a description", () => {
  const tk = md.parse(body(docs.en.index), {});
  assert.ok(findBlocks(tk).cards.length > 0, "the home page's lists have the spelling of cards");
  assert.equal(findBlocks(tk, { cards: false }).cards.length, 0);
  assert.ok(!html("### Group\n\n- [B](guide/b.md): one\n- [C](guide/c.md): two\n", "index").html.includes('class="cards"'));
});

test("a kicker is a paragraph of nothing but one run of italics, right above an H2", () => {
  const out = html("Text.\n\n*No leaks*\n\n## Fail closed\n\nBody.\n").html;
  assert.match(out, /<p class="dx-k">No leaks<\/p>\s*<h2 id="fail-closed"/);
  for (const not of ["*one* and *two*\n\n## A\n", "*Italic* then text.\n\n## A\n", "*Italic*\n\n### A\n", "*Italic*\n\nText.\n\n## A\n", "**Bold**\n\n## A\n", "> *Quoted*\n\n## A\n"]) {
    assert.ok(!html(not).html.includes("dx-k"), not);
  }
});

test("the key points are the first bullet list before the first H2 when every item starts in bold", () => {
  const { html: out, env } = html("Lead.\n\n- **Exit is a profile setting.** Direct or WARP.\n- **Fail closed**: no WARP, no traffic.\n- **One account** — per node.\n\n## How\n\n- **Later.** Not this one.\n- **Nor.** This.\n");
  assert.match(out, /<ul class="da-kp" id="short">\s*<li><strong>Exit is a profile setting<\/strong><span>Direct or WARP\.<\/span><\/li>\s*<li><strong>Fail closed<\/strong><span>No WARP, no traffic\.<\/span><\/li>\s*<li><strong>One account<\/strong><span>Per node\.<\/span><\/li>/);
  assert.equal(out.match(/da-kp/g).length, 1, "a bold-led list after the first H2 is a list");
  assert.equal(env.kp, true);
  for (const not of ["- **A.** one\n- plain\n\n## H\n", "- plain\n- too\n\n- **A.** one\n- **B.** two\n\n## H\n", "- **Only one.** item\n\n## H\n", "- **A**\n- **B**\n\n## H\n", "## H\n\n- **A.** one\n- **B.** two\n"]) {
    const r = html(not);
    assert.ok(!r.html.includes("da-kp") && !r.env.kp, not);
  }
});

test("In short leads the contents of a page that opens with key points", () => {
  const page = { key: "guide/a", url: "/guide/a/", title: "A", description: "About A.", meta: [], html: "", headings: [{ level: 2, title: "One", id: "one" }, { level: 2, title: "Two", id: "two" }] };
  const ctx = { lang: "en", t: T.en, nav: [], assets: { css: "/a.css", js: "/a.js" }, langLinks: [], alternates: [] };
  assert.match(renderDoc({ ...ctx, page: { ...page, kp: true } }), /<nav class="tocm"[^>]*><a href="#short">In short<\/a><a href="#one">One<\/a>/);
  assert.ok(!renderDoc({ ...ctx, page }).includes("#short"));
  for (const l of Object.keys(T)) assert.ok(T[l].inShort, `${l}: inShort`);
});

test("cards are a list where every item is one link to a page, a separator and a text", () => {
  const out = html("## Next\n\n- [Profiles](b.md): the exit of a profile\n- [Health](c.md#checks) — the **WARP exit** check\n- [DNS](b.md)：the node's servers\n").html;
  assert.match(out, /<ul class="cards">\s*<li><a href="\/guide\/b\/">Profiles<\/a><span>The exit of a profile<\/span><\/li>\s*<li><a href="\/guide\/c\/#checks">Health<\/a><span>The <strong>WARP exit<\/strong> check<\/span><\/li>\s*<li><a href="\/guide\/b\/">DNS<\/a><span>The node's servers<\/span><\/li>/);
  for (const not of [
    "- [B](b.md): one\n- [C](c.md), then [B](b.md) and more.\n", // the Next list of getting-started/overview today
    "- [B](b.md) and [C](c.md): two pages in one item\n- [C](c.md): one\n",
    "- [B](b.md): see also [C](c.md)\n- [C](c.md): one\n",
    "- [B](https://example.com/b.md): outside\n- [C](c.md): one\n",
    "- [B](b.md)\n- [C](c.md)\n",
    "- [Only](b.md): one item\n",
    "- [B](b.md): one\n  - nested\n- [C](c.md): two\n",
    "1. [B](b.md): one\n2. [C](c.md): two\n",
  ]) assert.ok(!html(not).html.includes('class="cards"'), not);
});

test("an H4 and what follows it, up to the next heading, is a spoiler; neighbours share a card", () => {
  const { html: out, env } = html("## Questions\n\n#### Why no Docker?\n\nTwo binaries.\n\n- a list\n\n#### How much memory?\n\nLittle.\n\n### Other\n\nText.\n\n#### Alone\n\nLast.\n");
  assert.match(out, /<div class="dx-ds"><details class="dx-d"><summary><h4 id="why-no-docker"[^>]*>Why no Docker\?<\/h4>\s*<svg[^>]*dx-chv[\s\S]*?<\/summary><div class="dx-da">\s*<p>Two binaries\.<\/p>\s*<ul>[\s\S]*?<\/ul>\s*<\/div><\/details>\s*<details class="dx-d"><summary><h4 id="how-much-memory"/);
  assert.match(out, /<p>Little\.<\/p>\s*<\/div><\/details><\/div>\s*<h3 id="other"/, "a spoiler ends before the next heading, and so does the card");
  assert.match(out, /<p>Last\.<\/p>\s*<\/div><\/details><\/div>\s*$/, "the last one ends with the page");
  assert.equal(out.match(/<div class="dx-ds">/g).length, 2);
  assert.equal(out.match(/<details/g).length, out.match(/<\/details>/g).length);
  assert.ok(out.match(/<summary>[\s\S]*?<\/summary>/g).every((s) => !/<a[\s>]/.test(s)), "no link inside a summary: the row is the control");
  assert.deepEqual(env.headings.filter((h) => h.level === 4).map((h) => h.id), ["why-no-docker", "how-much-memory", "alone"]);
  assert.ok(!html("> #### Quoted\n>\n> Text.\n").html.includes("<details"), "only at the top level");
});

test("the kicker of the next H2 is not swallowed by the spoiler above it", () => {
  const out = html("## A\n\n#### Q\n\nText.\n\n*Next part*\n\n## B\n").html;
  assert.match(out, /<p>Text\.<\/p>\s*<\/div><\/details><\/div>\s*<p class="dx-k">Next part<\/p>\s*<h2 id="b"/);
});

test("the search finds a spoiler by its question, and its address opens it", () => {
  const index = JSON.parse(readFileSync(join(site, "dist", "search-index.json"), "utf8"));
  let n = 0;
  for (const [key, src] of Object.entries(docs.en)) {
    if (key === "index") continue;
    const page = index.find((p) => p.u === `/${key}/`), built = readFileSync(join(site, "dist", key, "index.html"), "utf8");
    for (const m of body(src).matchAll(/^#### (.+)$/gm)) {
      const id = page.h.find(([title]) => title === m[1].replace(/[`*]/g, ""))?.[1];
      assert.ok(id, `${key}: "${m[1]}" is in the search index`);
      assert.ok(built.includes(`<summary><h4 id="${id}"`), `${key}: #${id} is the summary of a spoiler`);
      n++;
    }
  }
  assert.ok(n > 0, "docs/en has H4 headings to check");
  const app = readFileSync(join(site, "src", "assets", "app.js"), "utf8");
  assert.match(app, /closest\("details"\)[\s\S]{0,120}\.open = true/, "app.js opens the <details> around the address in the hash");
});

test("an admin clip shows its alt text as a caption, hidden from a screen reader that already read the alt", () => {
  const out = html("![Adding a node](../../images/readme/add-node-dark-en.webp)\n").html;
  assert.match(out, /<figure class="shot shot--clip"><img class="shot__dark"[^>]*alt="Adding a node"[^>]*><img class="shot__light"[^>]*><figcaption aria-hidden="true">Adding a node<\/figcaption><\/figure>/);
  assert.ok(!html("![](../../images/readme/add-node-dark-en.webp)\n").html.includes("figcaption"));
  const one = html("![Adding a node](../../images/readme/add-node.webp)\n").html;
  assert.match(one, /<figure class="shot shot--clip shot--card"><img src="\/img\/readme\/add-node\.webp"[^>]*alt="Adding a node"[^>]*><figcaption aria-hidden="true">Adding a node<\/figcaption><\/figure>/);
});
