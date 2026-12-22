// Requests next to each other in one isolate: the real all-roles panel (cmd/mistgate-edge) under the real Worker shell
// (src/index.ts) in a local workerd, with D1 answering late, as it does from another region. One Go program serves every
// request of an isolate, so a lock in Go is shared between requests while the platform ties each I/O call to one of them.
// With D1 at its local 1-2 ms nothing here can fail, so the delay is what makes this a test.
//
//   node test/workerd-concurrency.mjs <panel.wasm> <wasm_exec.js>      (CI: the edge-store job)
import { build } from "esbuild";
import { createHash, randomBytes } from "node:crypto";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { Miniflare, convertV4MiniflareOptions } from "miniflare";

const [wasmPath, wasmExecPath] = process.argv.slice(2);
if (!wasmPath || !wasmExecPath) {
  console.error("usage: node test/workerd-concurrency.mjs <panel.wasm> <wasm_exec.js>");
  process.exit(2);
}
const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");

// The entry: the real one, with a delay on every D1 call and a way to move Go's clock forward (the caches live 5-60 s).
// The delays come from a fixed sequence, so that a run is as repeatable as the scheduling allows.
const entry = `
import real from "./src/index.ts";
export { Limiter, NodeLink, PanelLink } from "./src/index.ts";
let seed = 7;
const wait = () => new Promise((r) => setTimeout(r, (seed = (seed * 48271) % 2147483647) % 50));
const st = (s) => ({ s, bind: (...a) => st(s.bind(...a)), raw: async (o) => { await wait(); return s.raw(o); }, all: async () => { await wait(); return s.all(); }, run: async () => { await wait(); return s.run(); } });
const slow = (db) => ({ prepare: (q) => st(db.prepare(q)), batch: async (l) => { await wait(); return db.batch(l.map((x) => x.s)); } });
export default {
  scheduled: real.scheduled,
  fetch(request, env, ctx) {
    const url = new URL(request.url);
    if (url.pathname === "/__skip") { globalThis.__skip = (globalThis.__skip ?? 0) + Number(url.searchParams.get("ms")); return new Response("ok"); }
    return real.fetch(request, { ...env, DB: slow(env.DB) }, ctx);
  },
};`;

function wasmExec() {
  let text = readFileSync(wasmExecPath, "utf8");
  for (const [from, to] of [
    ["performance.now()", "(performance.now() + (globalThis.__skip ?? 0))"],
    ["(new Date).getTime()", "((new Date).getTime() + (globalThis.__skip ?? 0))"],
  ]) {
    if (!text.includes(from)) throw new Error(`wasm_exec.js no longer reads the clock with ${from}`);
    text = text.replaceAll(from, to);
  }
  return text;
}

const bundle = await build({
  stdin: { contents: entry, resolveDir: root, loader: "ts" },
  write: false,
  bundle: true,
  format: "esm",
  platform: "neutral",
  target: "es2022",
  conditions: ["workerd", "worker", "browser"],
  external: ["cloudflare:*", "node:*"],
  logLevel: "error",
  plugins: [
    {
      name: "edge-inputs",
      setup(b) {
        b.onResolve({ filter: /dist\/[a-z]+\.wasm$/ }, () => ({ path: "./panel.wasm", external: true }));
        b.onResolve({ filter: /dist\/wasm_exec\.js$/ }, () => ({ path: "wasm_exec.js", namespace: "go" }));
        b.onLoad({ filter: /.*/, namespace: "go" }, () => ({ contents: wasmExec(), loader: "js" }));
      },
    },
  ],
});

const mf = new Miniflare(
  convertV4MiniflareOptions({
    name: "main",
    modules: [
      { type: "ESModule", path: "index.js", contents: bundle.outputFiles[0].text },
      { type: "CompiledWasm", path: "panel.wasm", contents: readFileSync(wasmPath) },
    ],
    compatibilityDate: "2026-10-01",
    cf: false, // no request.cf data: fetching it needs the network
    d1Databases: { DB: "edge" },
    durableObjects: { LIMITER: { className: "Limiter", useSQLite: true }, NODELINK: { className: "NodeLink", useSQLite: true } },
    bindings: {
      MASTER_KEY: "0123456789abcdef".repeat(4),
      PUBLIC_URL: "https://panel.example.test",
      ADMIN_PREFIX: "/adm/",
      SUB_PREFIX: "/sub/",
      SETUP_TOKEN_SHA256: createHash("sha256").update("ab".repeat(32)).digest("hex"),
    },
  }),
);

const APP = "Happ/3.0";
const BROWSER = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0 Safari/537.36";
let address = 0;
/** The status of one request, or "no answer" after 15 s. Every request comes from an address of its own. */
async function get(path, ua = APP, signal) {
  const headers = { "CF-Connecting-IP": `198.51.${Math.floor(address / 250) % 250}.${(address++ % 250) + 1}`, "User-Agent": ua };
  let timer;
  const late = new Promise((r) => (timer = setTimeout(() => r("no answer"), 15_000)));
  // the catch covers the body too: a client that leaves may do it between the status and the end of the answer
  const answer = mf
    .dispatchFetch("https://panel.example.test" + path, { headers, signal })
    .then(async (response) => (await response.arrayBuffer(), response.status))
    .catch((error) => `failed: ${String(error).slice(0, 80)}`);
  return Promise.race([answer, late]).finally(() => clearTimeout(timer));
}
const stranger = () => "/sub/" + randomBytes(32).toString("base64url");
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
// 61 s expires every cache and is safe only while nothing is in flight (it would expire the reads' deadlines too).
const skip = (ms = 61_000) => mf.dispatchFetch(`https://panel.example.test/__skip?ms=${ms}`).then((r) => r.text());

let failed = false;
/** Reports one step; `statuses` is every answer of it. A 5xx or no answer at all fails the run. */
function check(step, statuses) {
  const count = {};
  for (const status of statuses) count[status] = (count[status] ?? 0) + 1;
  const ok = statuses.every((s) => typeof s === "number" && s < 500);
  console.log(`${ok ? "ok  " : "FAIL"} ${step}: ${JSON.stringify(count)} at ${Math.round(performance.now() / 1000)} s`);
  failed ||= !ok;
  return ok;
}

try {
  let first;
  for (let i = 0; i < 6 && first !== 200; i++) first = await get("/");
  if (!check("first start", [first])) throw new Error("the panel did not start");
  // One real person (an empty server list is enough): their link must keep answering.
  const token = randomBytes(32).toString("base64url");
  const db = await mf.getD1Database("DB");
  await db.batch([
    db.prepare("INSERT INTO user_group (id, name, created_at) VALUES ('grp_test', 'test', 1)"),
    db
      .prepare("INSERT INTO user (id, name, group_id, status, sub_token_hash, sub_token_enc, period_start, created_at) VALUES ('usr_test', 'test', 'grp_test', 'active', ?, ?, 1, 1)")
      .bind(createHash("sha256").update(token).digest(), new Uint8Array(40)),
  ]);
  check("a real link", [await get("/sub/" + token)]);

  for (let round = 1; round <= 3; round++) {
    await skip();
    check(`20 requests at once, expired caches, round ${round}`, await Promise.all(Array.from({ length: 20 }, () => get(stranger()))));
  }

  // An app and a browser at the same moment, again and again: the case that left a lock taken for good.
  const pairs = [];
  for (let round = 0; round < 40 && !pairs.some((s) => s !== 200 && s !== 404); round++) {
    await skip();
    pairs.push(...(await Promise.all([get(stranger()), sleep(3).then(() => get(stranger(), BROWSER))])));
    await sleep(100);
    pairs.push(await get(stranger(), BROWSER));
  }
  check("an app and a browser together, then a browser alone", pairs);

  // Requests that never stop arriving, so that no moment has the isolate to itself. The 6 s steps expire the brand (5 s)
  // while requests are in flight and stay under the 10 s deadline of their reads.
  await skip();
  const stream = [];
  for (let i = 0; i < 150; i++) {
    if (i % 25 === 24) await skip(6_000);
    stream.push(get(i % 3 === 0 ? "/sub/" + token : stranger(), i % 2 === 0 ? APP : BROWSER));
    await sleep(15);
  }
  check("a steady stream of requests", await Promise.all(stream));

  // Clients that leave while their request is being served, and a cron tick, beside requests that stay.
  for (let round = 1; round <= 3; round++) {
    await skip();
    const leaving = Array.from({ length: 10 }, (_, i) => get(stranger(), APP, AbortSignal.timeout(5 + i * 15)));
    const cron = mf.getWorker().then((worker) => worker.scheduled({ cron: "* * * * *" })).then((r) => (r.outcome === "ok" ? 200 : r.outcome), (error) => String(error).slice(0, 80));
    const staying = Array.from({ length: 10 }, () => get(stranger(), BROWSER));
    await Promise.all(leaving);
    check(`10 requests stay while 10 clients leave and the cron runs, round ${round}`, await Promise.all([...staying, cron]));
  }

  await sleep(500);
  await skip();
  check("after all of it, the real link and the front page", [await get("/sub/" + token), await get("/sub/" + token, BROWSER), await get("/")]);
} catch (error) {
  console.error(error);
  failed = true;
}
await Promise.race([mf.dispose(), sleep(5_000)]);
process.exit(failed ? 1 : 0);
