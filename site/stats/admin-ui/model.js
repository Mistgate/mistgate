// Pure data shaping for the admin page; no DOM here so node --test can load it.

const DAY = 86400000;
export const dayString = (time) => new Date(time).toISOString().slice(0, 10);

// Inclusive list of YYYY-MM-DD between two days; the API returns only days that have hits.
export function daysBetween(from, to) {
  const days = [];
  for (let t = Date.parse(`${from}T00:00:00Z`), end = Date.parse(`${to}T00:00:00Z`); t <= end; t += DAY) days.push(dayString(t));
  return days;
}

export function fillDays(rows, days) {
  const byDay = new Map(rows.map((r) => [r.key, Number(r.n) || 0]));
  return days.map((day) => ({ day, n: byDay.get(day) ?? 0 }));
}

// Whole percent, but a share that exists never shows as 0%.
export const percent = (share) => (share <= 0 ? "0%" : share < 0.01 ? "<1%" : `${Math.round(share * 100)}%`);

export const total = (rows) => rows.reduce((sum, r) => sum + (Number(r.n) || 0), 0);

// Rows sorted by n (the API already does it); the first `limit` are shown, the rest go behind a toggle.
export function shares(rows, limit = 8) {
  const sum = total(rows);
  const all = rows.filter((r) => Number(r.n) > 0).map((r) => ({ key: r.key, n: Number(r.n), share: sum ? Number(r.n) / sum : 0 }));
  return { total: sum, top: all.slice(0, limit), rest: all.slice(limit) };
}

// manifest.json and every signature are panel update checks, not downloads of a release file.
export const isUpdateCheck = (name) => /manifest\.json$/i.test(name) || /\.(sig|sshsig)$/i.test(name);

export function groupReleases(releases) {
  return releases.map((r) => {
    const files = [], checks = [];
    for (const a of r.assets ?? []) (isUpdateCheck(a.name) ? checks : files).push({ name: a.name, downloads: Number(a.downloads) || 0 });
    files.sort((a, b) => b.downloads - a.downloads);
    return { tag: r.tag, published: r.published ? String(r.published).slice(0, 10) : "", files, checks, downloads: total(files.map((f) => ({ n: f.downloads }))), updateChecks: total(checks.map((f) => ({ n: f.downloads }))) };
  });
}

const OS = { android: "Android", ios: "iOS", windows: "Windows", mac: "macOS", linux: "Linux", cli: "curl / wget", browser: "Browser", other: "Other" };
const DROPS = { method: "Not a POST", body: "Bad body", origin: "Wrong origin", "fetch-site": "Cross-site request", bot: "Bot user agent" };
const CLICKS = { repo: "Repository", releases: "Releases page", other: "Other links" };
const SOURCES = { "": "Direct", "@landing": "Landing page", "@docs": "Documentation", "(bad)": "Unreadable referrer" };

// Human label for a raw key; unknown keys are shown as they are. `names` may hold Intl.DisplayNames for country and lang.
export function label(kind, key, names) {
  const map = { os: OS, drop: DROPS, out: CLICKS, src: SOURCES }[kind];
  if (map && key in map) return map[key];
  if ((kind === "country" && key === "XX") || (kind === "lang" && key === "")) return "Unknown";
  if (kind === "country" || kind === "lang") {
    try { const name = names?.[kind]?.of(kind === "lang" ? key : key.toUpperCase()); if (name && name !== key) return `${name} (${key})`; } catch {}
  }
  return key === "" ? "(none)" : key;
}
