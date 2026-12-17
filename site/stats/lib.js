const date = (now) => new Date(now).toISOString().slice(0, 10);
const country = (req) => /^[A-Z]{2}$/.test(req.cf?.country || "") ? req.cf.country : "XX";
const lang = (req) => {
  const value = (req.headers.get("Accept-Language") || "").split(",")[0].trim().split("-")[0].toLowerCase();
  return /^[a-z]{2,3}$/.test(value) ? value : "";
};
const os = (req) => {
  const value = req.headers.get("Sec-CH-UA-Platform") ?? req.headers.get("User-Agent") ?? "";
  if (/android/i.test(value)) return "android";
  if (/iphone|ipad|ipod|ios/i.test(value)) return "ios";
  if (/windows/i.test(value)) return "windows";
  if (/mac/i.test(value)) return "mac";
  if (/linux/i.test(value)) return "linux";
  return "other";
};
const source = (ref) => {
  if (!ref) return "";
  if (typeof ref !== "string") return "(bad)";
  try {
    const url = new URL(ref), host = url.hostname.toLowerCase();
    if (!host || !/^[a-z0-9.-]+$/.test(host)) return "(bad)";
    if (host === "mistgate.app") return /^\/(?:(ru|zh|fa|tr)\/)?(?:app\/)?$/.test(url.pathname) ? "@landing" : "@docs";
    return host.replace(/^www\./, "").slice(0, 60) || "(bad)";
  } catch { return "(bad)"; }
};

export function classify(req, bodyText, pages, now) {
  const base = { day: date(now), kind: "drop", path: "", src: "", country: country(req), lang: lang(req), os: os(req) };
  const drop = (reason) => ({ ...base, path: reason });
  if (req.method !== "POST") return drop("method");
  if (new TextEncoder().encode(bodyText).length > 1024) return drop("body");
  let body;
  try { body = JSON.parse(bodyText); } catch { return drop("body"); }
  if (!body || typeof body !== "object" || Array.isArray(body)) return drop("body");
  if (req.headers.get("Origin") !== "https://mistgate.app") return drop("origin");
  if (req.headers.get("Sec-Fetch-Site") !== "same-origin") return drop("fetch-site");
  if (/bot|crawl|spider|slurp|headless|lighthouse|preview|python|curl|wget|go-http/i.test(req.headers.get("User-Agent") || "")) return drop("bot");
  if (body.k !== undefined && body.k !== "out") return drop("body");
  const out = body.k === "out";
  const target = typeof body.t === "string" ? body.t : "";
  return { ...base, kind: out ? "out" : "view", path: pages.has(body.p) ? body.p : "(other)", src: out ? (target.startsWith("https://github.com/Mistgate/") ? (target.includes("/releases") ? "releases" : "repo") : "other") : source(body.r) };
}

export const record = (db, row) => db.prepare("INSERT INTO hits VALUES (?,?,?,?,?,?,?,1) ON CONFLICT DO UPDATE SET n = n + 1").bind(row.day, row.kind, row.path, row.src, row.country, row.lang, row.os).run();

export function installRow(req, now) {
  return { day: date(now), kind: "install", path: "/install.sh", src: "", country: country(req), lang: lang(req), os: /^(curl\/|Wget\/)/i.test(req.headers.get("User-Agent") || "") ? "cli" : "browser" };
}

export function parseSitemap(xml) {
  const paths = new Set();
  for (const match of xml.matchAll(/<loc>\s*([^<]+?)\s*<\/loc>/g)) {
    try { paths.add(new URL(match[1].replaceAll("&amp;", "&")).pathname); } catch {}
  }
  return paths;
}
