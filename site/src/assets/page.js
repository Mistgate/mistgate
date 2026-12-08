// The widgets of an article that need a script: tabs and the domain field. Loaded only by the pages that have one
// (build.mjs LAZY). Progressive enhancement: the markup and widgets.css show the first tab before this file arrives.
(() => {
  const d = document;
  const $$ = (s, el = d) => [...el.querySelectorAll(s)];

  // tabs (WAI-ARIA tabs, selection follows focus): arrows, Home and End move between the tabs of a group
  const pick = (tab, focus) => {
    for (const t of $$('[role="tab"]', tab.parentElement)) {
      const on = t === tab;
      t.setAttribute("aria-selected", on);
      t.tabIndex = on ? 0 : -1;
      d.getElementById(t.getAttribute("aria-controls")).classList.toggle("on", on);
    }
    if (focus) tab.focus();
  };
  for (const list of $$(".tabs__list")) {
    list.addEventListener("click", (e) => { const t = e.target.closest('[role="tab"]'); if (t) pick(t); });
    list.addEventListener("keydown", (e) => {
      const tabs = $$('[role="tab"]', list), i = tabs.indexOf(d.activeElement), fwd = getComputedStyle(list).direction === "rtl" ? "ArrowLeft" : "ArrowRight", back = fwd === "ArrowLeft" ? "ArrowRight" : "ArrowLeft";
      const to = { [fwd]: i + 1, [back]: i - 1, Home: 0, End: tabs.length - 1 }[e.key];
      if (i < 0 || to === undefined) return;
      e.preventDefault();
      pick(tabs[(to + tabs.length) % tabs.length], true);
    });
  }

  // the domain field: what is typed replaces the example domain wherever the page's code has it. Only letters, digits,
  // dots and hyphens get through: the text lands in commands that the reader copies into a root shell
  const fields = $$("input[data-domain]");
  if (fields.length) {
    const base = fields[0].defaultValue, spots = [], hits = [];
    const walk = d.createTreeWalker(d.querySelector(".prose"), NodeFilter.SHOW_TEXT);
    while (walk.nextNode()) if (walk.currentNode.data.includes(base) && walk.currentNode.parentElement.closest("code")) hits.push(walk.currentNode);
    for (let n of hits) for (let i; (i = n.data.indexOf(base)) >= 0;) {
      const hit = n.splitText(i), s = d.createElement("span");
      n = hit.splitText(base.length);
      hit.replaceWith(s);
      s.append(hit);
      spots.push(s);
    }
    const clean = (v) => v.trim().toLowerCase().replace(/^[a-z]+:\/\//, "").replace(/[:/?#].*$/, "").replace(/[^\p{L}\p{N}.-]/gu, "");
    for (const f of fields) f.addEventListener("input", () => {
      const v = clean(f.value) || base;
      for (const s of spots) s.textContent = v;
      for (const o of fields) if (o !== f) o.value = f.value;
    });
  }
})();
