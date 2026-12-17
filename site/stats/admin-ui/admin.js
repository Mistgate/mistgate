import { dayString, daysBetween, fillDays, total, shares, percent, groupReleases, label } from "./model.js";

const stats = document.getElementById("stats"), range = document.getElementById("range"), picker = document.getElementById("period");
const num = new Intl.NumberFormat("en");
const date = (day) => new Date(`${day}T00:00:00Z`).toLocaleDateString("en", { month: "short", day: "numeric", timeZone: "UTC" });
const names = {};
try { names.country = new Intl.DisplayNames(["en"], { type: "region" }); names.lang = new Intl.DisplayNames(["en"], { type: "language" }); } catch {}

const h = (tag, cls, ...kids) => { const e = document.createElement(tag); if (cls) e.className = cls; e.append(...kids.filter((k) => k != null)); return e; };
// Widths and heights go through the CSSOM: the Worker's CSP (default-src 'self') refuses style="" attributes.
const css = (e, name, value) => (e.style.setProperty(name, value), e);

const empty = (text) => h("p", "empty", text);
const card = (title, count, ...body) => {
  const id = `h-${title.toLowerCase().replace(/\W+/g, "-")}`;
  const section = h("section", "card", h("div", "ch", h("h2", "", title, count == null ? null : h("span", "", count))), ...body);
  section.setAttribute("aria-labelledby", id); section.firstChild.firstChild.id = id;
  return section;
};
const unavailable = (title) => card(title, null, empty("Could not load this section. Reload the page to try again."));

function figures(items) {
  const list = h("dl", "stats");
  for (const [name, value] of items) list.append(h("div", "stat", h("dt", "", name), h("dd", "", value == null ? "-" : num.format(value))));
  return h("section", "card figures", list);
}

function barChart(title, unit, rows, days, tone) {
  const series = fillDays(rows, days), sum = total(rows);
  if (!sum) return card(title, null, empty("No data for the period yet."));
  const max = Math.max(...series.map((d) => d.n)), peak = series.find((d) => d.n === max);
  const text = (d) => `${date(d.day)}: ${num.format(d.n)} ${unit}`;
  const summary = `Peak ${num.format(max)} on ${date(peak.day)}`;
  const caption = h("p", "cap", summary);
  const plot = h("div", `plot ${tone}${series.length > 31 ? " dense" : ""}`, ...series.map((d) => css(h("i", d.n ? "" : "zero"), "--h", `${(d.n / max) * 100}%`)));
  const bars = [...plot.children];
  plot.tabIndex = 0;
  plot.setAttribute("role", "slider");
  plot.setAttribute("aria-label", `${title}, ${num.format(sum)} in ${series.length} days. Use the arrow keys to read each day`);
  plot.setAttribute("aria-valuemin", "1"); plot.setAttribute("aria-valuemax", String(series.length));
  let at = -1;
  const select = (i) => {
    at = i;
    bars.forEach((b, k) => b.classList.toggle("on", k === i));
    plot.classList.toggle("sel", i >= 0);
    caption.textContent = i < 0 ? summary : text(series[i]);
    if (i >= 0) { plot.setAttribute("aria-valuenow", String(i + 1)); plot.setAttribute("aria-valuetext", text(series[i])); }
  };
  const under = (event) => { const box = plot.getBoundingClientRect(); return Math.min(series.length - 1, Math.max(0, Math.floor(((event.clientX - box.left) / box.width) * series.length))); };
  plot.addEventListener("pointermove", (event) => select(under(event)));
  plot.addEventListener("pointerleave", () => { if (document.activeElement !== plot) select(-1); });
  plot.addEventListener("focus", () => select(at < 0 ? series.length - 1 : at));
  plot.addEventListener("blur", () => select(-1));
  plot.addEventListener("keydown", (event) => {
    const next = { ArrowLeft: at - 1, ArrowRight: at + 1, Home: 0, End: series.length - 1 }[event.key];
    if (next === undefined) return;
    event.preventDefault(); select(Math.min(series.length - 1, Math.max(0, next)));
  });
  return card(title, num.format(sum), h("div", "chart", caption, plot, h("div", "xl", h("span", "", date(series[0].day)), h("span", "", date(series[series.length - 1].day)))));
}

function listCard(title, kind, rows) {
  const { total: sum, top, rest } = shares(rows);
  if (!sum) return card(title, null, empty("No data for the period yet."));
  const item = ({ key, n, share }) => {
    const text = label(kind, key, names);
    return css(h("li", "", h("span", `lbl${kind === "path" ? " mono" : ""}`, text), h("span", "pc", percent(share)), h("span", "v", num.format(n)), h("i", "bar")), "--w", `${share * 100}%`);
  };
  const body = [h("ul", "list", ...top.map(item))];
  if (rest.length) body.push(h("details", "more", h("summary", "", `Show ${rest.length} more`), h("ul", "list", ...rest.map(item))));
  return card(title, num.format(sum), ...body);
}

function releasesCard(releases) {
  const groups = groupReleases(releases);
  if (!groups.length) return card("Releases", null, empty("No releases yet."));
  const head = h("div", "rh", h("span", "", "Version"), h("span", "n", "Downloads"), h("span", "n", "Update checks"));
  const rows = groups.map((g, i) => {
    const files = g.files.length ? g.files.map((f) => h("li", "", h("span", "lbl mono", f.name), h("span", "v", num.format(f.downloads)))) : [h("li", "none", "No release files")];
    const checks = g.checks.map((f) => h("li", "chk", h("span", "lbl mono", f.name), h("span", "v", num.format(f.downloads))));
    const details = h("details", "rel", h("summary", "", h("b", "mono", g.tag), h("span", "date", g.published), h("span", "n mono", num.format(g.downloads)), h("span", "n mono muted", num.format(g.updateChecks))),
      h("div", "rb", h("ul", "files", ...files), checks.length ? h("p", "sub", "Update checks (manifest and signature files, requested by panels)") : null, checks.length ? h("ul", "files", ...checks) : null));
    details.open = i === 0;
    return details;
  });
  return card("Releases", num.format(groups.length), h("div", "rels", head, ...rows));
}

let generation = 0;
async function load() {
  const current = ++generation, end = new Date(), start = new Date(end.getTime() - (Number(picker.querySelector("[aria-pressed=true]").value) - 1) * 86400000);
  const from = dayString(start), to = dayString(end), dates = `&from=${from}&to=${to}`, days = daysBetween(from, to);
  range.textContent = `${date(from)} - ${date(to)}, UTC days`;
  stats.setAttribute("aria-busy", "true");
  const q = (by, kind) => `/api/q?by=${by}&kind=${kind}${dates}`;
  const urls = { views: q("day", "view"), installs: q("day", "install"), clicks: q("src", "out"), drops: q("path", "drop"), pages: q("path", "view"), sources: q("src", "view"), countries: q("country", "view"), langs: q("lang", "view"), os: q("os", "view"), releases: "/api/releases" };
  const data = Object.fromEntries(await Promise.all(Object.entries(urls).map(async ([name, url]) => {
    try { const response = await fetch(url); if (!response.ok) throw new Error(); const body = await response.json(); if (!Array.isArray(body)) throw new Error(); return [name, body]; } catch { return [name, null]; }
  })));
  if (current !== generation) return;
  const sum = (name) => data[name] && total(data[name]);
  const make = (name, build) => data[name] ? build(data[name]) : null;
  const lists = [["Pages", "path", "pages"], ["Sources", "src", "sources"], ["Countries", "country", "countries"], ["Languages", "lang", "langs"], ["Operating systems", "os", "os"], ["GitHub clicks", "out", "clicks"]];
  const drops = make("drops", (r) => listCard("Drops by reason", "drop", r)) ?? unavailable("Drops by reason");
  stats.replaceChildren(
    figures([["Views", sum("views")], ["Installs", sum("installs")], ["GitHub clicks", sum("clicks")], ["Drops", sum("drops")]]),
    h("div", "charts", make("views", (r) => barChart("Views by day", "views", r, days, "views")) ?? unavailable("Views by day"), make("installs", (r) => barChart("Installs by day", "installs", r, days, "installs")) ?? unavailable("Installs by day")),
    h("div", "grid", ...lists.map(([title, kind, name]) => make(name, (r) => listCard(title, kind, r)) ?? unavailable(title))),
    h("div", "tail", drops, make("releases", releasesCard) ?? unavailable("Releases")),
  );
  stats.removeAttribute("aria-busy");
}

picker.addEventListener("click", (event) => {
  const button = event.target.closest("button");
  if (!button || button.getAttribute("aria-pressed") === "true") return;
  for (const other of picker.children) other.setAttribute("aria-pressed", String(other === button));
  load();
});
load();
