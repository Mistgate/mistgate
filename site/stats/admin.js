import { createRemoteJWKSet, jwtVerify } from "jose";

const keySets = new Map();
const security = {
  "Content-Security-Policy": "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
  "Cache-Control": "no-store",
  "X-Frame-Options": "DENY",
  "Referrer-Policy": "no-referrer",
  "X-Content-Type-Options": "nosniff",
};
const secured = (response) => {
  const headers = new Headers(response.headers);
  for (const [key, value] of Object.entries(security)) headers.set(key, value);
  return new Response(response.body, { status: response.status, statusText: response.statusText, headers });
};
const json = (value, status = 200) => Response.json(value, { status });

export async function authorized(request, env, injectedKeys) {
  try {
    if (!env.ACCESS_TEAM || !env.ACCESS_AUD || !env.OWNER_EMAIL) return false;
    const token = request.headers.get("Cf-Access-Jwt-Assertion");
    if (!token) return false;
    let keys = injectedKeys;
    if (!keys) {
      if (!keySets.has(env.ACCESS_TEAM)) keySets.set(env.ACCESS_TEAM, createRemoteJWKSet(new URL(`https://${env.ACCESS_TEAM}/cdn-cgi/access/certs`)));
      keys = keySets.get(env.ACCESS_TEAM);
    }
    const { payload } = await jwtVerify(token, keys, { issuer: `https://${env.ACCESS_TEAM}`, audience: env.ACCESS_AUD, algorithms: ["RS256"] });
    return typeof payload.email === "string" && payload.email.toLowerCase() === env.OWNER_EMAIL.toLowerCase();
  } catch { return false; }
}

const columns = new Set(["day", "path", "src", "country", "lang", "os"]);
const filters = new Set(["kind", "path", "src", "country", "lang", "os"]);
const dayString = (time) => new Date(time).toISOString().slice(0, 10);
const parseDay = (value) => {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return NaN;
  const time = Date.parse(`${value}T00:00:00Z`);
  return Number.isFinite(time) && dayString(time) === value ? time : NaN;
};
export async function query(request, db, now = Date.now()) {
  const params = new URL(request.url).searchParams;
  const by = params.get("by");
  if (!columns.has(by) || [...params.keys()].some((key) => !filters.has(key) && !["by", "from", "to"].includes(key))) return new Response(null, { status: 400 });
  const to = params.get("to") ?? dayString(now);
  if (!Number.isFinite(parseDay(to))) return new Response(null, { status: 400 });
  const from = params.get("from") ?? dayString(parseDay(to) - 29 * 86400000);
  const start = parseDay(from), end = parseDay(to);
  if (!Number.isFinite(start) || !Number.isFinite(end) || end < start || end - start > 366 * 86400000) return new Response(null, { status: 400 });
  const clauses = [], values = [from, to];
  for (const key of filters) if (params.has(key)) { clauses.push(` AND ${key} = ?`); values.push(params.get(key)); }
  const sql = `SELECT ${by} AS key, SUM(n) AS n FROM hits WHERE day BETWEEN ? AND ?${clauses.join("")} GROUP BY key ORDER BY n DESC LIMIT 500`;
  const result = await db.prepare(sql).bind(...values).all();
  return json(result.results);
}

export async function handle(request, env, injectedKeys) {
  if (!await authorized(request, env, injectedKeys)) return secured(new Response(null, { status: 403 }));
  const path = new URL(request.url).pathname;
  try {
    if (request.method === "GET" && path === "/api/q") return secured(await query(request, env.DB));
    if (request.method === "GET" && path === "/api/releases") {
      try {
        const response = await fetch("https://api.github.com/repos/Mistgate/mistgate/releases?per_page=30", { headers: { "User-Agent": "mistgate-admin" }, cf: { cacheTtl: 600 } });
        if (!response.ok) throw new Error("unavailable");
        const releases = await response.json();
        return secured(json(releases.map((r) => ({ tag: r.tag_name, published: r.published_at, assets: r.assets.map((a) => ({ name: a.name, downloads: a.download_count })) }))));
      } catch { return secured(json({ error: "unavailable" }, 502)); }
    }
    return secured(await env.ASSETS.fetch(request));
  } catch { return secured(new Response(null, { status: 500 })); }
}

export default { fetch: (request, env) => handle(request, env) };
