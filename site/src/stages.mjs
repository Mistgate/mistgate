// A ```mermaid sequenceDiagram whose messages are grouped by comment lines "%% stage: Name" is shown stage by stage:
// lanes of the participants, the arrows of the chosen stage, a row of radios to choose it. GitHub and the wiki ignore
// the comments and draw the usual diagram. No script: widgets.css picks the stage with :has() once <html> has .js;
// without it, and in print, every stage stands under its name.
const esc = (s) => String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
export const STAGED = /^\s*%%\s*stage\s*:/m;
const MSG = /^(\w+)\s*(--?>>|--?>|--?x|--?\))\s*(\w+)\s*:\s*(.+)$/;

/** {title, descr, who: [[id, label]], stages: [{name, msgs: [{from, to, reply, text}]}]}; `warn` hears of every line it cannot show. */
export function parseStages(src, warn = () => {}) {
  const out = { title: "", descr: "", who: [], stages: [] };
  const col = (id) => out.who.findIndex((w) => w[0] === id);
  for (const raw of src.split("\n")) {
    const l = raw.trim();
    let m;
    if (!l || l === "sequenceDiagram") continue;
    if ((m = /^acc(Title|Descr)\s*:\s*(.*)$/.exec(l))) out[m[1] === "Title" ? "title" : "descr"] = m[2];
    else if ((m = /^(?:participant|actor)\s+(\w+)(?:\s+as\s+(.+))?$/.exec(l))) out.who.push([m[1], m[2] ?? m[1]]);
    else if ((m = /^%%\s*stage\s*:\s*(.+)$/.exec(l))) out.stages.push({ name: m[1], msgs: [] });
    else if (l.startsWith("%%")) continue;
    else if ((m = MSG.exec(l)) && out.stages.length && col(m[1]) >= 0 && col(m[3]) >= 0 && m[1] !== m[3]) out.stages.at(-1).msgs.push({ from: col(m[1]), to: col(m[3]), reply: m[2].startsWith("--"), text: m[4] });
    else warn(`a staged sequence diagram cannot show "${l}" (declare the participants, put every message after a "%% stage:" line)`);
  }
  return out;
}

/** @param {string} src the fence  @param {{n: number, warn: Function}} o  n: a number unique on the page, for the radios' name */
export function stagesHtml(src, { n, warn }) {
  const d = parseStages(src, warn), cols = d.who.length;
  const msg = (m, i) => {
    const lo = Math.min(m.from, m.to), hi = Math.max(m.from, m.to);
    return `<li class="sx__m${m.to < m.from ? " sx__m--back" : ""}${m.reply ? " sx__m--reply" : ""}" style="--s:${lo};--e:${cols - 1 - hi};--w:${hi - lo};--i:${i}"><span class="sr">${esc(d.who[m.from][1])} → ${esc(d.who[m.to][1])}: </span><span class="sx__l">${esc(m.text)}</span><i aria-hidden="true"></i></li>`;
  };
  return `<figure class="sx" style="--n:${cols}">
<div class="sx__steps" role="radiogroup" aria-label="${esc(d.title)}">${d.stages.map((s, i) => `<label><input type="radio" name="sx${n}"${i ? "" : " checked"}><span><b>${i + 1}</b>${esc(s.name)}</span></label>`).join("")}</div>
<div class="sx__who" aria-hidden="true">${d.who.map((w) => `<span>${esc(w[1])}</span>`).join("")}</div>
<div class="sx__body">${d.stages.map((s, i) => `<section class="sx__st"><p class="sx__t"><b>${i + 1}</b>${esc(s.name)}</p><ol>${s.msgs.map(msg).join("")}</ol></section>`).join("")}</div>
${d.descr ? `<figcaption class="sr">${esc(d.descr)}</figcaption>` : ""}</figure>\n`;
}
