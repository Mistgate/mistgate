import test from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { classify, installRow, parseSitemap } from "./lib.js";

const now = new Date("2026-12-16T23:59:59Z"), pages = new Set(["/docs/"]);
const request = (headers = {}, extra = {}) => ({ method: "POST", cf: { country: "US" }, headers: new Headers({ Origin: "https://mistgate.app", "Sec-Fetch-Site": "same-origin", "User-Agent": "Mozilla Windows", "Accept-Language": "en-US,en;q=0.9", ...headers }), ...extra });
const classifyBody = (body, req = request()) => classify(req, JSON.stringify(body), pages, now);

test("views retain only coarse dimensions", () => {
  assert.deepEqual(classifyBody({ p: "/docs/", r: "https://www.Example.com/private?q=secret" }), { day: "2026-12-16", kind: "view", path: "/docs/", src: "example.com", country: "US", lang: "en", os: "windows" });
  for (const path of ["/", "/ru/", "/app/", "/zh/app/"]) assert.equal(classifyBody({ r: `https://mistgate.app${path}` }).src, "@landing");
  assert.equal(classifyBody({ r: "https://mistgate.app/docs/" }).src, "@docs");
  assert.equal(classifyBody({ r: "invalid" }).src, "(bad)");
  assert.equal(classifyBody({}).path, "(other)");
  assert.equal(classifyBody({}).src, "");
});

test("rejects malformed and untrusted beacons", () => {
  const cases = [[request({}, { method: "GET" }), "{}", "method"], [request(), "[]", "body"], [request(), "x".repeat(1025), "body"], [request({ Origin: "https://example.com" }), "{}", "origin"], [request({ "Sec-Fetch-Site": "cross-site" }), "{}", "fetch-site"], [request({ "User-Agent": "curl/1" }), "{}", "bot"]];
  for (const [req, body, reason] of cases) assert.equal(classify(req, body, pages, now).path, reason);
});

test("outbound categories, platform, language and install", () => {
  for (const [t, expected] of [["https://github.com/Mistgate/mistgate/releases/tag/x", "releases"], ["https://github.com/Mistgate/mistgate", "repo"], ["https://github.com/other/repo", "other"]]) assert.equal(classifyBody({ k: "out", t }).src, expected);
  assert.equal(classifyBody({}, request({ "Sec-CH-UA-Platform": '"Android"', "Accept-Language": "123" }, { cf: { country: "zz" } })).os, "android");
  assert.equal(classifyBody({}, request({ "Accept-Language": "123" }, { cf: { country: "zz" } })).lang, "");
  assert.equal(classifyBody({}, request({}, { cf: { country: "zz" } })).country, "XX");
  assert.equal(installRow(request({ "User-Agent": "Wget/1" }), now).os, "cli");
  assert.equal(installRow(request(), now).os, "browser");
});

test("sitemap paths and beacon sources", async () => {
  assert.deepEqual([...parseSitemap("<urlset><loc>https://example.com/a/?x=1&amp;y=2</loc><loc>broken</loc></urlset>")], ["/a/"]);
  for (const file of ["../src/assets/app.js", "../landing/pipeline/runtime/boot.js"]) assert.match(await readFile(new URL(file, import.meta.url), "utf8"), /location\.hostname === "mistgate\.app"/);
});
