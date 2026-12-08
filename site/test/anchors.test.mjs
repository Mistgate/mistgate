// Links from outside the docs to a section of a docs page: the admin's strings (web/src/i18n), the READMEs and
// CONTRIBUTING.md. Each https://mistgate.app/<page>/#<id> must be a page of the built site with that id, or, when the
// section moved from a hub to one of its child pages, an entry of the hub's <main data-moved> map (app.js sends the
// reader on) that leads to a page with that id. Reads dist/, as docs.test.mjs does: run `pnpm build` first.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const site = dirname(dirname(fileURLToPath(import.meta.url)));
const root = dirname(site);
const dist = join(site, "dist");

const unesc = (s) => s.replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
/** Of a page of the site (null if there is none): its ids and its map of moved sections. */
export function pageAnchors(dir, path) {
  const file = join(dir, path, "index.html");
  if (!existsSync(file)) return null;
  const html = readFileSync(file, "utf8");
  const moved = /<main[^>]* data-moved="([^"]*)"/.exec(html);
  return { ids: new Set([...html.matchAll(/\sid="([^"]+)"/g)].map((m) => unesc(m[1]))), moved: moved ? JSON.parse(unesc(moved[1])) : {} };
}
/** Why https://mistgate.app<path>#<id> does not open its section, or "" when it does. */
export function anchorProblem(dir, path, id) {
  const page = pageAnchors(dir, path);
  if (!page) return "no such page";
  if (page.ids.has(id)) return "";
  if (!Object.hasOwn(page.moved, id)) return "no such section, and the page does not say where it moved";
  return pageAnchors(dir, page.moved[id])?.ids.has(id) ? "" : `moved to ${page.moved[id]}, which has no such section`;
}

const sources = [
  ...readdirSync(join(root, "web/src/i18n")).filter((f) => f.endsWith(".ts")).map((f) => `web/src/i18n/${f}`),
  ...readdirSync(root).filter((f) => /^README.*\.md$/.test(f)), "CONTRIBUTING.md",
].filter((f) => existsSync(join(root, f)));

test("every link from the admin and the READMEs to a section of the docs opens that section", () => {
  const bad = [];
  let n = 0;
  for (const f of sources) {
    for (const m of readFileSync(join(root, f), "utf8").matchAll(/https:\/\/mistgate\.app(\/[^\s"'`)<>#]*)#([^\s"'`)<>]+)/g)) {
      n++;
      const why = anchorProblem(dist, m[1], decodeURIComponent(m[2]));
      if (why) bad.push(`${f}: ${m[0]}: ${why}`);
    }
  }
  assert.ok(n > 0, "found no links to check: the pattern or the sources are wrong");
  assert.deepEqual(bad, []);
});

test("the admin links to the manual update of old agents, on the updates page or where that section moved", () => {
  assert.match(readFileSync(join(root, "web/src/i18n/subhost.ts"), "utf8"), /mistgate\.app\/operations\/updates\/#old-agents-update-by-hand-once/);
  assert.equal(anchorProblem(dist, "/operations/updates/", "old-agents-update-by-hand-once"), "");
});

test("a section that is nowhere is reported", () => {
  assert.equal(anchorProblem(dist, "/operations/updates/", "no-such-section"), "no such section, and the page does not say where it moved");
  assert.equal(anchorProblem(dist, "/no/such/page/", "x"), "no such page");
});

// A hub and its child, built from a fixture: index.md nests the child under the hub's bullet, under a subheading. The
// section that lives in the child is reachable by the hub's address, the sidebar shows the child under the open hub, and
// a language that has not translated them (fa) gets both as English pages in the same place.
test("a hub's sidebar lists its children, and a section that moved to a child keeps the hub's address", () => {
  const tmp = mkdtempSync(join(tmpdir(), "mg-hub-")), out = join(tmp, "dist");
  const put = (p, text) => { const file = join(tmp, "docs", p); mkdirSync(dirname(file), { recursive: true }); writeFileSync(file, text); };
  const fm = (title, more = "") => `---\ntitle: ${title}\ndescription: About ${title}.\n${more}---\n\n`;
  try {
    put("en/index.md", fm("Docs") + "## All pages\n\n### Guide\n\n**Fleet**\n\n- [Hub](guide/hub.md): the hub\n  - [Part](guide/hub/part.md): a part of it\n\n**Other**\n\n- [After](guide/after.md): the next page\n");
    put("en/guide/hub.md", fm("Hub", "meta:\n  Who: the owner\n") + "## Overview\n\nSee [the part](hub/part.md).\n\n## Parts\n\nText.\n");
    put("en/guide/hub/part.md", fm("Part") + "## Overview\n\nIts own.\n\n## Old section\n\nMoved here from [the hub](../hub.md).\n");
    put("en/guide/after.md", fm("After") + "Text.\n");
    put("fa/index.md", fm("مستندات") + "## همه\n\n### راهنما\n\n- [بعد](guide/after.md): صفحهٔ بعد\n");
    const build = spawnSync(process.execPath, ["build.mjs"], { cwd: site, env: { ...process.env, MG_DOCS: join(tmp, "docs"), MG_DIST: out, MG_STARS: "" }, encoding: "utf8" });
    assert.equal(build.status, 0, build.stdout + build.stderr);
    const read = (p) => readFileSync(join(out, p, "index.html"), "utf8"), side = (html) => /<nav class="side"[\s\S]*?<\/nav>/.exec(html)[0];
    const hub = read("guide/hub"), part = read("guide/hub/part"), after = read("guide/after");

    assert.deepEqual(pageAnchors(out, "/guide/hub/").moved, { "old-section": "/guide/hub/part/" }, "only what the hub itself lacks: both have an Overview");
    assert.equal(anchorProblem(out, "/guide/hub/", "old-section"), "");
    assert.equal(anchorProblem(out, "/guide/hub/", "overview"), "");
    assert.doesNotMatch(part + after, /data-moved/);

    assert.match(side(hub), /<p class="grp__sub">Fleet<\/p><a class="nav-link" href="\/guide\/hub\/" aria-current="page">[\s\S]*?<div class="toc"[\s\S]*?<div class="nav-kids"><a class="nav-link" href="\/guide\/hub\/part\/"><span>Part<\/span><\/a><\/div><p class="grp__sub">Other<\/p>/);
    assert.match(side(part), /<div class="nav-kids"><a class="nav-link" href="\/guide\/hub\/part\/" aria-current="page"><span>Part<\/span><\/a><div class="toc"/);
    assert.doesNotMatch(side(after), /nav-kids/, "a hub that is not open keeps its children folded");
    assert.match(side(after), /<span class="grp__n">2<\/span>/, "the count of a group is its pages, children aside");
    assert.match(part, /<nav class="crumbs"[^>]*><a href="\/docs\/">Docs<\/a><span aria-hidden="true">\/<\/span><span>Guide<\/span><span aria-hidden="true">\/<\/span><a href="\/guide\/hub\/">Hub<\/a>/);
    assert.match(part, /rel="prev">[\s\S]*?Hub[\s\S]*?rel="next">[\s\S]*?After/, "the child reads between its hub and the next page");
    assert.match(hub, /<p class="meta"><span><em>Who<\/em> the owner<\/span><\/p>/);

    const fa = side(read("fa/docs"));
    assert.match(fa, /href="\/guide\/hub\/" hreflang="en">/);
    assert.match(fa, /<span class="grp__n">2<\/span>/, "fa lists the English hub; its child is under it, not a page of the group");
  } finally { rmSync(tmp, { recursive: true, force: true }); }
});
