const stats = document.getElementById("stats"), period = document.getElementById("period");
const reports = [["Views by day", "day", "view"], ["Pages", "path", "view"], ["Sources", "src", "view"], ["Countries", "country", "view"], ["Languages", "lang", "view"], ["Operating systems", "os", "view"], ["Installs by day", "day", "install"], ["Outbound links", "src", "out"], ["Drops", "path", "drop"]];
let generation = 0;
async function load() {
  const current = ++generation, end = new Date(), start = new Date(end.getTime() - (Number(period.value) - 1) * 86400000);
  const dates = `&from=${start.toISOString().slice(0, 10)}&to=${end.toISOString().slice(0, 10)}`;
  const sections = [...reports.map(([title, by, kind]) => [title, `/api/q?by=${by}&kind=${kind}${dates}`]), ["Releases", "/api/releases"]];
  const results = await Promise.all(sections.map(async ([, url]) => {
    try { const response = await fetch(url); if (!response.ok) throw new Error(); return await response.json(); } catch { return null; }
  }));
  if (current !== generation) return;
  stats.replaceChildren();
  sections.forEach(([title], i) => {
    const section = document.createElement("section"), heading = document.createElement("h2"), table = document.createElement("table");
    heading.textContent = title; section.append(heading, table); stats.append(section);
    const rows = results[i];
    if (!rows) { table.textContent = "Unavailable"; return; }
    const entries = title === "Releases" ? rows.flatMap((r) => r.assets.map((a) => [`${r.tag} (${r.published}) / ${a.name}`, a.downloads])) : rows.map((r) => [r.key, r.n]);
    for (const entry of entries) {
      const row = document.createElement("tr");
      for (const value of entry) { const cell = document.createElement("td"); cell.textContent = value; row.append(cell); }
      table.append(row);
    }
  });
}
period.addEventListener("change", load);
load();
