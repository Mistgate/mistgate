// Two pictures a page spells as a fenced block; GitHub and the wiki show the block as it is written, a small text sketch.
//
// ```tour: a sketch of an admin screen (or of a terminal), and, when a list follows the block, a walk through it: the
// list's items are the steps, and choosing a step marks its part of the sketch. Line by line:
//   the first line is the title of the screen; "$ command" makes the window a terminal
//   [Name] a button or a tab, [Name]* the chosen or the main one, {value} a field with a value in it
//   " | " splits a line into the cells of a table row; an empty line starts a new block
//   (2) marks what stands before it as the part of step 2; at the start of a line it marks the whole line
//
// ```flow: what goes over a wire between two ends, one variant per line, a row of radios to choose it:
//   App → Node
//   Salamander: [x9$k] the handshake does not look like QUIC      ([..] are the packets, the rest is the caption)
//
// No script: tours.css picks the step and the variant with :has(). A walk hides nothing either way. A flow shows one
// variant at a time once <html> has .js; without it, without :has() and in print every variant stands under its name.
const esc = (s) => String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
const TOKEN = /\[([^\]\n]+)\](\*?)|\{([^}\n]*)\}|\((\d)\)/g;

/** One cell of a line: [{kind: "text" | "btn" | "field", text, on, step}], plus the step of the cell itself. */
function cell(src) {
  const out = { step: 0, parts: [] };
  let at = 0;
  const text = (s) => { if (s.trim()) out.parts.push({ kind: "text", text: s.trim(), step: 0 }); };
  for (const m of src.matchAll(TOKEN)) {
    text(src.slice(at, m.index));
    at = m.index + m[0].length;
    if (m[4]) { const last = out.parts.at(-1); if (last) last.step = Number(m[4]); else out.step = Number(m[4]); }
    else if (m[1] !== undefined) out.parts.push({ kind: "btn", text: m[1].trim(), on: m[2] === "*", step: 0 });
    else out.parts.push({ kind: "field", text: m[3].trim(), step: 0 });
  }
  text(src.slice(at));
  return out;
}

/** @returns {{term: boolean, head: object, blocks: {step: number, cells: object[]}[][], steps: number[], names: string[]}}
 *  steps: the step numbers the sketch marks; names: the text of every [button], for the test that checks them against the admin */
export function parseTour(src) {
  const lines = src.replace(/\s+$/, "").split("\n");
  const term = /^\s*\$\s/.test(lines[0] ?? "");
  const blocks = [[]];
  for (const raw of lines.slice(1)) {
    if (!raw.trim()) { if (blocks.at(-1).length) blocks.push([]); continue; }
    const m = /^\s*\((\d)\)\s+/.exec(raw); // a mark that opens the line is the line's own
    const cells = (m ? raw.slice(m[0].length) : raw).split(/\s+\|\s+/).map(cell);
    blocks.at(-1).push({ step: m ? Number(m[1]) : 0, cells });
  }
  const head = cell(lines[0] ?? ""), all = [head, ...blocks.flat().flatMap((r) => r.cells)];
  const steps = [...new Set([...blocks.flat().map((r) => r.step), ...all.flatMap((c) => [c.step, ...c.parts.map((p) => p.step)])].filter(Boolean))].sort();
  return { term, head, blocks: blocks.filter((b) => b.length), steps, names: all.flatMap((c) => c.parts.filter((p) => p.kind === "btn").map((p) => p.text)) };
}

const mark = (n) => (n ? ` data-s="${n}"` : "");
const badge = (n) => (n ? `<i class="tw__n">${n}</i>` : "");
const part = (p) => `<span class="tw__${p.kind}${p.on ? " on" : ""}"${mark(p.step)}>${esc(p.text)}${badge(p.step)}</span>`;
const cellHtml = (c) => `<span class="tw__c"${mark(c.step)}>${c.parts.map(part).join("")}${badge(c.step)}</span>`;

/** @param {string} src the fence  @param {{n: number, tag: string, steps: {title: string, name: string, body: string}[]}} o
 *  n: a number unique on the page; steps: the items of the list under the block (title and body are HTML, name is text) */
export function tourHtml(src, { n, tag = "ol", steps = [] }) {
  const d = parseTour(src);
  const win = `<div class="tw${d.term ? " tw--term" : ""}" aria-hidden="true"><div class="tw__bar">${d.head.parts.map(part).join("")}</div>${d.blocks.map((b) => `<div class="tw__b">${b.map((r) => `<div class="tw__r${r.cells.length > 1 ? " tw__r--cells" : ""}"${mark(r.step)}>${badge(r.step)}${r.cells.map(cellHtml).join("")}</div>`).join("")}</div>`).join("")}</div>`;
  if (!steps.length) return `<div class="tour tour--still">${win}</div>\n`;
  const step = (s, i) => `<li><label><input type="radio" name="tour${n}"${i ? "" : " checked"} aria-label="${i + 1}${s.name ? `. ${esc(s.name)}` : ""}"><span class="tour__n" aria-hidden="true">${String(i + 1).padStart(2, "0")}</span><span class="tour__t">${s.title ? `<b>${s.title}</b>` : ""}<span>${s.body}</span></span></label></li>`;
  // steps that are whole paragraphs keep the width of the article's text, the sketch stands in the margin beside them
  const long = steps.reduce((n, s) => n + s.body.replace(/<[^>]+>/g, "").length, 0) > 150 * steps.length;
  return `<div class="tour${long ? " tour--long" : ""}"><${tag} class="tour__steps">${steps.map(step).join("")}</${tag}>${win}</div>\n`;
}

/** {from, to, variants: [{name, packets: string[], text}]}; `warn` hears of a line it cannot read. */
export function parseFlow(src, warn = () => {}) {
  const [first = "", ...rest] = src.trim().split("\n").map((l) => l.trim()).filter(Boolean);
  const ends = first.split(/\s*(?:→|->)\s*/);
  if (ends.length !== 2) warn('a flow block starts with its two ends: "App → Node"');
  const variants = [];
  for (const l of rest) {
    const m = /^([^:：\[]+)[:：]\s*((?:\[[^\]]+\]\s*)+)(.*)$/.exec(l);
    if (!m) { warn(`a flow block cannot show "${l}" (a variant is "Name: [packet] caption")`); continue; }
    variants.push({ name: m[1].trim(), packets: [...m[2].matchAll(/\[([^\]]+)\]/g)].map((p) => p[1].trim()), text: m[3].trim() });
  }
  return { from: ends[0] ?? "", to: ends[1] ?? "", variants };
}

/** @param {string} src the fence  @param {{n: number, label: string, warn: Function}} o */
export function flowHtml(src, { n, label, warn }) {
  const d = parseFlow(src, warn);
  if (!d.variants.length) return "";
  const train = (v) => `<span class="flow__p">${v.packets.map((p) => `<span>${esc(p)}</span>`).join("")}</span>`;
  // four trains: three stand on the wire and one waits before its start, so a run that moves each a place on ends as it began
  const variant = (v) => `<div class="flow__v"><p class="flow__t"><b>${esc(v.name)}</b>${v.text ? ` <span>${esc(v.text)}</span>` : ""}</p><div class="flow__w" aria-hidden="true"><span class="flow__e">${esc(d.from)}</span><span class="flow__l">${train(v).repeat(4)}</span><span class="flow__e">${esc(d.to)}</span></div></div>`;
  return `<figure class="flow"><div class="flow__opts" role="radiogroup" aria-label="${esc(label)}">${d.variants.map((v, i) => `<label><input type="radio" name="flow${n}"${i ? "" : " checked"}><span>${esc(v.name)}</span></label>`).join("")}</div><div class="flow__body">${d.variants.map(variant).join("")}</div></figure>\n`;
}
