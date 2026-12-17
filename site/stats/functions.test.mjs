import test from "node:test";
import assert from "node:assert/strict";
import { readFile, readdir } from "node:fs/promises";
import { onRequestPost } from "../functions/api/p.js";
import { onRequestGet } from "../functions/install.sh.js";

const sitemap = () => new Response("<urlset><loc>https://mistgate.app/docs/</loc></urlset>");
const db = (rows, fail) => ({ prepare: () => ({ bind: (...v) => ({ run: async () => { if (fail) throw new Error("d1"); rows.push(v); } }) }) });
const beacon = (body) => new Request("https://mistgate.app/api/p", { method: "POST", body: JSON.stringify(body), headers: { Origin: "https://mistgate.app", "Sec-Fetch-Site": "same-origin", "User-Agent": "Mozilla Linux" } });

test("a beacon is counted from the sitemap of the assets and answered with 204", async () => {
  const rows = [], env = { DB: db(rows), ASSETS: { fetch: async (url) => (assert.equal(String(url), "https://mistgate.app/sitemap.xml"), sitemap()) } };
  const response = await onRequestPost({ request: beacon({ p: "/docs/", r: "https://example.com/x?q=1" }), env });
  assert.equal(response.status, 204);
  assert.deepEqual(rows.map((r) => r.slice(1, 4)), [["view", "/docs/", "example.com"]]);
});

test("a failing database or sitemap never changes the answer", async () => {
  assert.equal((await onRequestPost({ request: beacon({}), env: { DB: db([], true), ASSETS: { fetch: sitemap } } })).status, 204);
  assert.equal((await onRequestPost({ request: beacon({}), env: {} })).status, 204);
});

test("install.sh is counted only on 200 and a failed count does not break it", async () => {
  const request = new Request("https://mistgate.app/install.sh", { headers: { "User-Agent": "curl/8" } });
  for (const [status, fail, counted] of [[200, false, 1], [404, false, 0], [200, true, 0]]) {
    const rows = [], jobs = [], response = await onRequestGet({ request, env: { DB: db(rows, fail) }, next: async () => new Response("#!/bin/sh", { status }), waitUntil: (p) => jobs.push(p) });
    await Promise.all(jobs);
    assert.equal(response.status, status); assert.equal(rows.length, counted);
    if (counted) assert.deepEqual(rows[0].slice(1, 3), ["install", "/install.sh"]);
  }
  const response = await onRequestGet({ request, env: {}, next: async () => new Response("ok"), waitUntil: (p) => p });
  assert.equal(await response.text(), "ok");
});

test("_routes.json runs the functions only on the paths they serve", async () => {
  const files = [], walk = async (d) => { for (const e of await readdir(new URL(d, import.meta.url), { withFileTypes: true })) e.isDirectory() ? await walk(`${d}/${e.name}`) : files.push(`${d}/${e.name}`); };
  await walk("../functions");
  assert.deepEqual(files.map((f) => f.slice("../functions".length).replace(/\.js$/, "")).sort(), ["/api/p", "/install.sh"]);
  assert.match(await readFile(new URL("../build.mjs", import.meta.url), "utf8"), /include: \["\/api\/p", "\/install\.sh"\]/);
});