import assert from "node:assert/strict";
import { existsSync, readFileSync, readdirSync, statSync } from "node:fs";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createHl, createRenderer } from "../src/markdown.mjs";
import { T } from "../src/layout.mjs";
import { roadmapBlocks } from "../src/roadmap.mjs";
import { LANGS } from "../src/urls.mjs";

const siteRoot = dirname(dirname(fileURLToPath(import.meta.url)));
const repositoryRoot = dirname(siteRoot);
const dist = join(siteRoot, "dist");

function page(lang, key) {
  const prefix = lang === "en" ? "" : `${lang}/`;
  const path = `${prefix}${key === "index" ? "docs" : key}/index.html`;
  return readFileSync(join(dist, path), "utf8");
}

test("the docs home is /docs/ in each language: the logo leads to the landing, Home and the crumbs to the docs home", () => {
  for (const [lang, base] of [["en", ""], ["ru", "/ru"], ["zh", "/zh"], ["fa", "/fa"], ["tr", "/tr"]]) {
    const home = page(lang, "index"), inner = page(lang, "getting-started/overview");
    assert.ok(home.includes(`<link rel="canonical" href="https://mistgate.app${base}/docs/">`), `${lang}: canonical`);
    assert.ok(home.includes(`<link rel="alternate" hreflang="x-default" href="https://mistgate.app/docs/">`), `${lang}: x-default`);
    assert.ok(!home.includes('class="crumbs"') && !home.includes('class="pns"'), `${lang}: no crumbs and no previous/next on the home`);
    for (const html of [home, inner]) {
      assert.equal(html.match(new RegExp(`<a class="brand" href="${base}/"`, "g"))?.length, 2, `${lang}: the logo of the header and of the sidebar lead to the landing`);
      assert.ok(html.includes(`<a class="nav-link" href="${base}/docs/"`), `${lang}: Home in the sidebar`);
    }
    assert.ok(inner.includes(`<nav class="crumbs"`) && inner.includes(`<a href="${base}/docs/">`), `${lang}: the first crumb`);
    assert.ok(!existsSync(join(dist, base.slice(1), "index.html")), `${lang}: the docs write no landing page`);
    assert.ok(JSON.parse(readFileSync(join(dist, base.slice(1), "search-index.json"), "utf8")).some((p) => p.u === `${base}/docs/`), `${lang}: the search finds the docs home`);
  }
  assert.ok(readFileSync(join(dist, "404.html"), "utf8").includes('<a class="btn btn--primary" href="/docs/">'));
});

test("the install script is published at the stable URL as plain text", () => {
  const published = readFileSync(join(dist, "install.sh"));
  const source = readFileSync(join(repositoryRoot, "scripts", "install.sh"));
  const headers = readFileSync(join(dist, "_headers"), "utf8");
  assert.deepEqual(published, source);
  assert.ok(headers.includes("/install.sh\n  Content-Type: text/plain; charset=utf-8"));
});

test("the status page replaces the M2 roadmap page in both languages", () => {
  const en = page("en", "roadmap/status");
  const ru = page("ru", "roadmap/status");
  assert.ok(en.includes("Status and roadmap"));
  assert.ok(en.includes("Known limits"));
  assert.ok(en.includes('href="/getting-started/ssh-install/"'));
  assert.ok(ru.includes("Статус и план развития"));
  assert.ok(ru.includes("Известные ограничения"));
  assert.ok(ru.includes('href="/ru/getting-started/ssh-install/"'));
  assert.ok(en.includes("github.com/Mistgate/mistgate/edit/main/docs/en/roadmap/status.md"));
  assert.ok(ru.includes("github.com/Mistgate/mistgate/edit/main/docs/ru/roadmap/status.md"));
});

const css = readFileSync(join(siteRoot, "src", "assets", "status.css"), "utf8");
test("the status page draws its roadmap block as a rail of phases, a filter and rows, listed and searchable", () => {
  for (const [lang, base, phases, card] of [["en", "", ["Released", "Now", "Next", "Later", "Road to 1.0"], "A shared map of blocks"], ["ru", "/ru", ["Выпущено", "Сейчас", "Дальше", "Позже", "Путь к 1.0"], "Общая карта блокировок"]]) {
    const html = page(lang, "roadmap/status");
    assert.ok(!html.includes("language-roadmap") && !html.includes("status: released"), `${lang}: the block is drawn, not shown as code`);
    assert.deepEqual([...html.matchAll(/<section class="st-ph" data-status="(\w+)">/g)].map((m) => m[1]), ["released", "now", "next", "later", "goal"]);
    const h2 = [...html.matchAll(/<h2 id="([^"]+)"[^>]*>([^<]+)/g)].map((m) => [m[1], m[2]]);
    assert.deepEqual(h2.slice(0, 5).map((x) => x[1]), phases);
    const rail = /<nav class="st-rail"[\s\S]*?<\/nav>/.exec(html)[0];
    for (const [id] of h2.slice(0, 5)) assert.ok(rail.includes(` href="#${id}">`), `${lang}: the rail links to #${id}`);
    // the rail counts the cards of a phase in the language's plural; what is released has no count
    const counts = [...rail.matchAll(/<em>([^<]*)<\/em>/g)].map((m) => m[1]);
    const cards = roadmapBlocks(readFileSync(join(repositoryRoot, "docs", lang, "roadmap", "status.md"), "utf8"))[0].map((p) => p.cards);
    assert.deepEqual(counts.map((c) => c.match(/\d+/)?.[0]), [undefined, ...cards.slice(1).map((c) => String(c.length))], `${lang}: counts`);
    assert.deepEqual([...html.matchAll(/<p class="st-k">([^<]+)/g)].map((m) => m[1]), lang === "ru" ? ["Этап 1", "Этап 2", "Этап 3", "Этап 4", "Условия"] : ["Phase 1", "Phase 2", "Phase 3", "Phase 4", "Conditions"]);
    // the filter: a radio button per admin section the cards name, "all" chosen; every row of a section carries it
    const radios = [...html.matchAll(/<input type="radio" name="stf" value="(\w+)"( checked)?>/g)].map((m) => m[1] + (m[2] ?? ""));
    assert.deepEqual(radios, ["all checked", "nodes", "users", "profiles", "subscriptions", "health", "reachability", "updates", "integrations", "settings"], `${lang}: the filter`);
    const rows = [...html.matchAll(/<div class="st-row"(?: data-s="([\w-]+)")?>/g)].map((m) => m[1]);
    assert.equal(rows.length, cards.flat().length, `${lang}: a row per card`);
    assert.deepEqual([...new Set(rows.filter((s) => s && s !== "-"))].sort(), radios.slice(1).sort(), `${lang}: rows and filter name the same sections`);
    assert.equal(rows.filter((s) => !s).length, cards[4].length, `${lang}: the conditions for 1.0 stay under any filter`);
    for (const s of radios.slice(1)) assert.ok(css.includes(`.st:has(input[value="${s}"]:checked) .st-row[data-s]:not([data-s="${s}"])`), `the stylesheet filters ${s}`);
    // a list shows five points and keeps the rest under "N more"; a long text is folded
    assert.ok((lang === "ru" ? /<details class="st-more"><summary><span>Ещё \d+<\/span>/ : /<details class="st-more"><summary><span>\d+ more<\/span>/).test(html), `${lang}: long lists keep the rest under "N more"`);
    assert.ok(html.includes('<details class="st-i"><summary><span>'), `${lang}: long items fold`);
    // the table of contents: under the page in the sidebar, and the strip that sticks to the top at 1100 px and below
    for (const toc of [/<div class="toc"[\s\S]*?<\/div>/.exec(html)[0], /<nav class="tocm"[\s\S]*?<\/nav>/.exec(html)[0]]) {
      assert.ok(toc.includes(phases[2]) && !toc.includes(card), `${lang}: the table of contents lists phases, not cards`);
    }
    assert.ok(html.includes(`<h3 id=`) && html.includes(card));
    assert.ok(html.includes(`href="${base}/getting-started/install-edge/"`), `${lang}: card links point to site pages`);
    assert.ok(/<span class="st-t st-now">v0\.\d+\.\d+<\/span>/.test(html), `${lang}: the current release card carries its version`);
    const index = JSON.parse(readFileSync(join(dist, lang === "en" ? "search-index.json" : "ru/search-index.json"), "utf8")).find((p) => p.u === `${base}/roadmap/status/`);
    assert.ok(index.h.some(([t]) => t === card), `${lang}: cards are in the search index`);
    assert.ok(index.k.some(([c]) => c === "mistgate edge deploy"), `${lang}: names in cards are searchable`);
    assert.ok(page(lang, "index").includes(`href="${base}/roadmap/status/"`), `${lang}: the home page links to the status page`);
  }
});

test("the rail counts cards in the plural of the language, and a list of seven points or more keeps five in sight", async () => {
  const card = (n, points) => `    - title: C${n}\n${points ? `      points: [${Array.from({ length: points }, (_, i) => `p${i}`).join(", ")}]\n` : ""}`;
  const phase = (status, n, points = 0) => `- status: ${status}\n  title: ${status}\n  cards:\n${Array.from({ length: n }, (_, i) => card(i, points)).join("")}`;
  const highlight = await createHl();
  const render = (lang, src) => createRenderer(lang, T[lang], highlight)("```roadmap\n" + src + "```\n", { lang, key: "x", dir: ".", dirEn: ".", pages: new Map(), warn: () => {}, headings: [], codes: new Map() });
  const counts = (html) => [...html.matchAll(/<em>([^<]*)<\/em>/g)].map((m) => m[1]);
  const src = phase("now", 1) + phase("next", 3) + phase("later", 5) + phase("goal", 21);
  assert.deepEqual(counts(render("ru", src)), ["1 пункт проверяется", "3 пункта на очереди", "5 пунктов в плане", "21 пункт, условия выхода"]);
  assert.deepEqual(counts(render("en", src)), ["1 item in testing", "3 items queued", "5 items planned", "21 items for 1.0"]);
  const six = render("en", phase("now", 1, 6)), seven = render("en", phase("now", 1, 7));
  assert.ok(six.match(/<li>/g).length === 6 && !six.includes("st-more"), "one point is not worth a fold");
  assert.ok(seven.indexOf("p4") < seven.indexOf('<details class="st-more"><summary><span>2 more</span>') && seven.indexOf("2 more") < seven.indexOf("p5"));
});

test("the old M2 address redirects to the status page", () => {
  const redirects = readFileSync(join(dist, "_redirects"), "utf8");
  assert.ok(redirects.includes("/roadmap/m2-ssh-provisioning/ /roadmap/status/ 301"));
  assert.ok(redirects.includes("/ru/roadmap/m2-ssh-provisioning/ /ru/roadmap/status/ 301"));
});

test("encrypted panel backup guides are published in both languages", () => {
  const en = page("en", "operations/backups");
  const ru = page("ru", "operations/backups");
  assert.ok(en.includes("Cloudflare R2"));
  assert.ok(en.includes("age identity"));
  assert.ok(en.includes("Restore into a "));
  assert.ok(ru.includes("Cloudflare R2"));
  assert.ok(ru.includes("закрытый age-ключ"));
  assert.ok(ru.includes("каталог данных"));
});

test("the AI agent guide carries the three prompts in both languages, and llms.txt points to it", () => {
  const en = page("en", "getting-started/ai-agents");
  const ru = page("ru", "getting-started/ai-agents");
  const llms = readFileSync(join(dist, "llms.txt"), "utf8");
  assert.ok(en.includes("Install Mistgate with an AI agent"));
  assert.ok(en.includes("mistgate setup --public-url"));
  assert.ok(en.includes("node_install_plan"));
  assert.ok(!en.includes("confirmed_fingerprint")); // the owner confirms the host key on the approval screen
  assert.ok(en.includes("approval card"));
  assert.ok(en.includes("AGENTS.md"));
  assert.ok(ru.includes("Установка Mistgate с AI-агентом"));
  assert.ok(ru.includes("node_server_password_rotate_apply"));
  assert.ok(ru.includes("Ты устанавливаешь VPN-панель Mistgate"));
  assert.ok(llms.includes("AI agent guide"));
  assert.ok(llms.includes("/ru/getting-started/ai-agents/"));
});

test("the new pages appear in both documentation sidebars", () => {
  for (const [lang, base] of [["en", ""], ["ru", "/ru"]]) {
    const index = page(lang, "index");
    for (const key of ["getting-started/ai-agents", "getting-started/ssh-install", "guide/torrent-protection", "operations/releases", "operations/panel-watcher", "roadmap/status"]) {
      assert.ok(index.includes(`${base}/${key}/`), `${lang} sidebar lists ${key}`);
    }
    assert.ok(!index.includes("m2-ssh-provisioning"), `${lang} sidebar has no M2 page`);
  }
});

test("node guides show the SSH install choice, and updates show the published panel update path", () => {
  const addEn = page("en", "getting-started/add-node");
  const addRu = page("ru", "getting-started/add-node");
  const sshEn = page("en", "getting-started/ssh-install");
  const sshRu = page("ru", "getting-started/ssh-install");
  const updatesEn = page("en", "operations/updates/panel");
  const updatesRu = page("ru", "operations/updates/panel");

  assert.ok(addEn.includes("Over SSH"));
  assert.ok(addEn.includes('href="/getting-started/ssh-install/"'));
  assert.ok(addRu.includes("По SSH"));
  assert.ok(addRu.includes('href="/ru/getting-started/ssh-install/"'));
  assert.ok(sshEn.includes("Saved SSH access"));
  assert.ok(sshEn.includes("--token-stdin"));
  assert.ok(sshRu.includes("Сохранённый SSH-доступ"));
  assert.ok(updatesEn.includes("current stable release"));
  assert.ok(updatesEn.includes("predate the panel updater"));
  assert.ok(updatesEn.includes("Check GitHub"));
  assert.ok(updatesRu.includes("текущего стабильного релиза"));
  assert.ok(updatesRu.includes("появились до самообновления панели"));
  assert.ok(updatesRu.includes("Проверить GitHub"));
});

test("the device-ID column of the client apps is answers in every language, and the fa and tr overviews name the app for Windows", () => {
  for (const lang of LANGS) {
    const html = page(lang, "guide/client-apps");
    assert.equal(html.match(/class="yn yn--yes"/g)?.length, 3, `${lang}: three apps send an ID ("Yes." and "Yes, by default.")`);
    assert.equal(html.match(/class="yn yn--no"/g)?.length, 1, `${lang}: one row says no`);
  }
  for (const lang of ["fa", "tr"]) assert.ok(page(lang, "getting-started/overview").includes("github.com/Mistgate/mistgate-client"), `${lang}: the overview names the app for Windows`);
});

// Emphasis that CommonMark does not close (a ** next to full-width punctuation and a letter) shows up as literal asterisks:
// render every page of every language with the site's own pipeline and look for them in the text, outside code.
test("no page shows a literal ** or a stray __ after rendering", async () => {
  const walk = (d) => readdirSync(d).flatMap((n) => { const p = join(d, n); return statSync(p).isDirectory() ? walk(p) : p.endsWith(".md") ? [p] : []; });
  const highlight = await createHl();
  const entities = { "&amp;": "&", "&lt;": "<", "&gt;": ">", "&quot;": '"', "&#39;": "'" };
  const bad = [];
  for (const lang of LANGS) {
    const dir = join(repositoryRoot, "docs", lang);
    if (!existsSync(dir)) continue; // a language still being translated may not have started
    const render = createRenderer(lang, T[lang], highlight);
    for (const file of walk(dir)) {
      const raw = readFileSync(file, "utf8").replace(/^﻿/, "").replace(/\r\n?/g, "\n");
      const body = raw.replace(/^---\n[\s\S]*?\n---\n?/, "");
      const key = file.slice(dir.length + 1).replace(/\\/g, "/").replace(/\.md$/, "");
      const env = { lang, key, dir: dirname(file), dirEn: dirname(join(repositoryRoot, "docs", "en", key)), pages: new Map(), warn: () => {}, headings: [], codes: new Map() };
      const text = render(body, env)
        .replace(/<pre[\s\S]*?<\/pre>/g, " ")
        .replace(/<code[\s\S]*?<\/code>/g, " ")
        .replace(/<script[\s\S]*?<\/script>|<style[\s\S]*?<\/style>/g, " ")
        .replace(/<[^>]+>/g, "\u0001")
        .replace(/&(amp|lt|gt|quot|#39);/g, (m) => entities[m]);
      const lines = raw.split("\n");
      for (const m of text.matchAll(/\*\*|(?<![\p{L}\p{N}])__(?=\p{L})/gu)) {
        const before = text.slice(Math.max(0, m.index - 16), m.index).split("\u0001").pop();
        const at = before ? lines.findIndex((l) => l.includes(before + m[0]) || l.includes(before)) : -1;
        bad.push(`${lang}/${key}.md:${at < 0 ? "?" : at + 1}: ${(before + text.slice(m.index, m.index + 24)).replace(/\u0001/g, "")}`);
      }
    }
  }
  assert.deepEqual(bad, [], `literal emphasis marks in rendered text:\n${bad.join("\n")}`);
});
