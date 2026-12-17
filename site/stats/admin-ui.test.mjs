import test from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { daysBetween, fillDays, total, shares, percent, isUpdateCheck, groupReleases, label } from "./admin-ui/model.js";

test("days without hits are filled with zero, in order", () => {
  const days = daysBetween("2026-12-29", "2027-01-02");
  assert.deepEqual(days, ["2026-12-29", "2026-12-30", "2026-12-31", "2027-01-01", "2027-01-02"]);
  assert.deepEqual(fillDays([{ key: "2026-12-31", n: 4 }, { key: "2027-01-02", n: "2" }], days).map((d) => d.n), [0, 0, 4, 0, 2]);
});

test("summary figures sum the rows and tolerate empty and odd values", () => {
  assert.equal(total([]), 0);
  assert.equal(total([{ n: 3 }, { n: "4" }, { n: null }]), 7);
});

test("shares: top rows, the rest behind a toggle, percent never rounds a real share to 0", () => {
  const rows = Array.from({ length: 10 }, (_, i) => ({ key: `k${i}`, n: i === 9 ? 1 : 100 }));
  const s = shares(rows, 8);
  assert.equal(s.total, 901); assert.equal(s.top.length, 8); assert.equal(s.rest.length, 2);
  assert.ok(Math.abs(s.top.reduce((a, r) => a + r.share, 0) + s.rest.reduce((a, r) => a + r.share, 0) - 1) < 1e-9);
  assert.deepEqual(shares([{ key: "a", n: 0 }]).top, []);
  assert.equal(percent(0.004), "<1%"); assert.equal(percent(0.376), "38%"); assert.equal(percent(0), "0%");
});

test("manifest and signature files are update checks, release files are downloads", () => {
  for (const name of ["manifest.json", "manifest.sig", "panel-manifest.json", "panel-manifest.sshsig", "edge-manifest.sig"]) assert.ok(isUpdateCheck(name), name);
  for (const name of ["mistgate_linux_amd64.tar.gz", "mistgate-node_linux_arm64.tar.gz", "SHA256SUMS"]) assert.ok(!isUpdateCheck(name), name);
});

test("releases are grouped by version with downloads and update checks apart", () => {
  const groups = groupReleases([
    { tag: "v2", published: "2026-12-12T09:10:00Z", assets: [{ name: "a.tar.gz", downloads: 5 }, { name: "b.tar.gz", downloads: 9 }, { name: "manifest.json", downloads: 100 }, { name: "manifest.sig", downloads: 99 }] },
    { tag: "v1", published: null, assets: [] },
  ]);
  assert.equal(groups[0].tag, "v2"); assert.equal(groups[0].published, "2026-12-12");
  assert.equal(groups[0].downloads, 14); assert.equal(groups[0].updateChecks, 199);
  assert.deepEqual(groups[0].files.map((f) => f.name), ["b.tar.gz", "a.tar.gz"]);
  assert.deepEqual(groups[1], { tag: "v1", published: "", files: [], checks: [], downloads: 0, updateChecks: 0 });
});

test("labels turn raw keys into words and leave unknown ones alone", () => {
  assert.equal(label("src", ""), "Direct"); assert.equal(label("src", "@landing"), "Landing page"); assert.equal(label("src", "t.me"), "t.me");
  assert.equal(label("drop", "fetch-site"), "Cross-site request"); assert.equal(label("drop", "new-reason"), "new-reason");
  assert.equal(label("os", "mac"), "macOS"); assert.equal(label("out", "repo"), "Repository");
  const names = { country: new Intl.DisplayNames(["en"], { type: "region" }), lang: new Intl.DisplayNames(["en"], { type: "language" }) };
  assert.equal(label("country", "DE", names), "Germany (DE)"); assert.equal(label("country", "XX", names), "Unknown");
  assert.equal(label("lang", "ru", names), "Russian (ru)"); assert.equal(label("lang", "", names), "Unknown");
});

test("the page needs nothing outside 'self' and no inline style or script (the Worker's CSP is default-src 'self')", async () => {
  const dir = new URL("./admin-ui/", import.meta.url);
  const html = await readFile(new URL("index.html", dir), "utf8"), css = await readFile(new URL("admin.css", dir), "utf8"), js = await readFile(new URL("admin.js", dir), "utf8");
  assert.ok(!/<style|\sstyle=|\son\w+=|https?:\/\//i.test(html));
  assert.ok(!/https?:\/\/|@import/i.test(css));
  assert.ok(!/setAttribute\(\s*["']style|innerHTML|https?:\/\//.test(js));
  assert.ok(!/<script(?![^>]*\ssrc=)/.test(html));
});
