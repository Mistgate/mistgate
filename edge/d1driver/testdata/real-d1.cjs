// Stands in for fake-d1.cjs with the same globalThis.__d1 over the D1 of a local workerd (Miniflare, no network). The fake
// is plain SQLite and does not know D1's own limits (100 bound values in a statement, 2 MB in one value) or how D1 counts
// changed rows. It starts workerd and runs the migrations anew for every database, so only the tests of those limits run on
// it (go test -run D1Limits); it has none of the fake's hooks. Needs `pnpm install` in edge/worker.
const path = require("node:path");
const { Miniflare, convertV4MiniflareOptions } = require(path.join(__dirname, "../../worker/node_modules/miniflare"));

const names = Array.from({ length: 8 }, (_, i) => "DB" + i);
const mf = new Miniflare(convertV4MiniflareOptions({
  modules: true,
  script: "export default { fetch: () => new Response('ok') }",
  compatibilityDate: "2026-10-01",
  cf: false, // no request.cf data: fetching it needs the network and leaves a cache file in the package
  d1Databases: Object.fromEntries(names.map((name) => [name, name])),
}));
let used = 0;
let db;

function prepared(mine, query, args) {
  const statement = async () => {
    const s = (await mine).prepare(query);
    return args ? s.bind(...args) : s;
  };
  return {
    statement,
    bind: (...bound) => prepared(mine, query, bound),
    raw: async (options) => (await statement()).raw(options),
    all: async () => (await statement()).all(),
    run: async () => (await statement()).run(),
  };
}

globalThis.__d1 = {
  prepare: (query) => prepared(db, query),
  batch: async (list) => (await db).batch(await Promise.all(list.map((s) => s.statement()))),
  __reset() {
    if (used === names.length) throw new Error("real-d1.cjs: add databases to names");
    db = mf.getD1Database(names[used++]);
  },
};
