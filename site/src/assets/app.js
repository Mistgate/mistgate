// Progressive enhancement only: the site reads and navigates fine without this file.
(() => {
  if (location.hostname === "mistgate.app" && !navigator.webdriver && !document.prerendering) {
    navigator.sendBeacon("/api/p", JSON.stringify({ p: location.pathname, r: document.referrer }));
    document.addEventListener("click", (e) => {
      const href = e.target.closest("a[href]")?.href;
      if (href?.startsWith("https://github.com/")) navigator.sendBeacon("/api/p", JSON.stringify({ k: "out", p: location.pathname, t: href }));
    }, true);
  }
  const d = document, root = d.documentElement;
  const T = JSON.parse(d.body.dataset.t || "{}");
  const $ = (s, el = d) => el.querySelector(s);
  const $$ = (s, el = d) => [...el.querySelectorAll(s)];

  // the address in the hash: a section that moved from this hub to a child page (the map in <main data-moved>) opens
  // there; a section inside a closed <details> opens it
  const target = () => { try { return decodeURIComponent(location.hash.slice(1)); } catch { return ""; } };
  const reveal = () => {
    const id = target(), el = id && d.getElementById(id);
    if (!el) return;
    let scroll = false;
    for (let p = el.closest("details"); p; p = p.parentElement.closest("details")) if (!p.open) { p.open = true; scroll = true; }
    if (scroll) el.scrollIntoView();
  };
  let moved = {};
  try { moved = JSON.parse($("main")?.dataset.moved || "{}"); } catch {}
  const id0 = target();
  if (id0 && !d.getElementById(id0) && Object.hasOwn(moved, id0)) { location.replace(moved[id0] + "#" + encodeURIComponent(id0)); return; }
  reveal();
  addEventListener("hashchange", reveal);

  // theme: no saved choice = follow the system; the toggle pins light or dark
  const dark = () => (root.dataset.theme ? root.dataset.theme === "dark" : matchMedia("(prefers-color-scheme: dark)").matches);
  $$("[data-theme-toggle]").forEach((b) => b.addEventListener("click", () => {
    const next = dark() ? "light" : "dark";
    root.dataset.theme = next;
    try { localStorage.setItem("mg-theme", next); } catch {}
  }));

  // language menu (<details class="lang">): works without JS; here it also closes on a click elsewhere, on Esc (focus returns
  // to its button) and when another <details> opens
  const menus = $$("details.lang");
  d.addEventListener("click", (e) => menus.forEach((m) => { if (m.open && !m.contains(e.target)) m.open = false; }));
  d.addEventListener("keydown", (e) => { if (e.key === "Escape") menus.forEach((m) => { if (m.open) { m.open = false; $("summary", m).focus(); } }); });
  d.addEventListener("toggle", (e) => { if (e.target.open) menus.forEach((m) => { if (m !== e.target) m.open = false; }); }, true);

  // the slide-out panel (1100 px and below): without JS the same links work through :target
  const nav = $("#nav");
  const setNav = (open) => {
    root.classList.toggle("nav-open", open);
    if (!open && location.hash === "#nav") history.replaceState(null, "", location.pathname + location.search);
    if (open) $("a", nav)?.focus(); else $("[data-menu]")?.focus({ preventScroll: true });
  };
  $$("[data-menu]").forEach((a) => a.addEventListener("click", (e) => { e.preventDefault(); setNav(true); }));
  $$("[data-menu-close]").forEach((a) => a.addEventListener("click", (e) => { e.preventDefault(); setNav(false); }));
  d.addEventListener("keydown", (e) => { if (e.key === "Escape" && root.classList.contains("nav-open")) setNav(false); });
  $$("a", nav || d.body).forEach((a) => a.addEventListener("click", () => root.classList.remove("nav-open")));
  // the open page's row is in view in the menu (the sidebar scrolls by itself, in the panel its list does)
  const here = nav && $("[aria-current]", nav);
  if (here) for (const box of [nav, $(".side__scroll", nav)]) {
    const r = here.getBoundingClientRect(), b = box.getBoundingClientRect();
    if (r.top > b.top + box.clientHeight * 0.6 || r.top < b.top) box.scrollTop += r.top - b.top - box.clientHeight / 3;
  }
  matchMedia("(min-width: 1101px)").addEventListener("change", (e) => e.matches && root.classList.remove("nav-open"));

  // copy buttons on code blocks
  $$(".code").forEach((box) => {
    const b = d.createElement("button");
    b.type = "button"; b.className = "copy"; b.textContent = T.copy;
    b.addEventListener("click", async () => {
      try { await navigator.clipboard.writeText($("pre", box).innerText.replace(/\n$/, "")); } catch { return; }
      b.textContent = T.copied; b.classList.add("ok"); // .ok also runs the wave through the block (blocks.css)
      setTimeout(() => { b.textContent = T.copy; b.classList.remove("ok"); }, 1800);
    });
    $(".code__bar", box).append(b);
    box.insertAdjacentHTML("beforeend", '<div class="wave" aria-hidden="true"><i></i></div>');
  });

  // a diagram gets .in the first time it comes into view (its rings, blocks.css); with less motion asked for, never
  const figs = $$(".diagram"), still = !("IntersectionObserver" in window) || matchMedia("(prefers-reduced-motion: reduce)").matches;
  if (figs.length && !still) {
    const seen = new IntersectionObserver((es) => es.forEach((e) => { if (e.isIntersecting) { e.target.classList.add("in"); seen.unobserve(e.target); } }), { threshold: 0.25 });
    figs.forEach((f) => seen.observe(f));
  }

  // the blocks of an article appear as they scroll in (.rv, widgets.css). Only what is below the screen when this
  // runs is hidden, so nothing the reader sees disappears, and without this script nothing is hidden at all
  if (!still) {
    const io = new IntersectionObserver((es) => es.forEach((e) => { if (e.isIntersecting) { e.target.classList.add("seen"); io.unobserve(e.target); } }), { rootMargin: "0px 0px -8% 0px" });
    $$(".prose > *").forEach((el) => { if (el.getBoundingClientRect().top > innerHeight) { el.classList.add("rv"); io.observe(el); } });
  }

  // table of contents (under the page in the sidebar, and the sticky strip at 1100 px and below): highlight the section
  // being read; the strip scrolls sideways to keep it in view
  const links = $$(".toc a, .tocm a"), strip = $(".tocm");
  if (links.length && "IntersectionObserver" in window) {
    const byId = new Map();
    links.forEach((a) => { const id = decodeURIComponent(a.hash.slice(1)); byId.set(id, [...(byId.get(id) ?? []), a]); });
    const io = new IntersectionObserver((es) => es.forEach((e) => {
      if (!e.isIntersecting) return;
      links.forEach((a) => a.classList.remove("is-active"));
      byId.get(e.target.id)?.forEach((a) => { a.classList.add("is-active"); if (a.parentElement === strip) strip.scrollTo({ left: a.offsetLeft - strip.offsetWidth / 3 }); });
    }), { rootMargin: "-80px 0px -70% 0px" });
    byId.forEach((_, id) => { const h = d.getElementById(id); if (h) io.observe(h); });
  }

  // the star count on the GitHub button: the build baked one in; ask GitHub at most once an hour, keep the baked one on any error
  const gh = $("[data-stars-label]");
  if (gh) {
    /*@formatStars*/
    const show = (n) => { $(".gh__n", gh).textContent = formatStars(n); $(".gh__stars", gh).hidden = false; gh.setAttribute("aria-label", gh.dataset.starsLabel.replace("{n}", n)); };
    let cached;
    try { const c = JSON.parse(localStorage.getItem("mg-stars")); if (Date.now() - c.t < 36e5 && Number.isInteger(c.n)) cached = c.n; } catch {}
    if (cached !== undefined) show(cached);
    else fetch(gh.href.replace("//github.com/", "//api.github.com/repos/")).then((r) => r.json()).then(({ stargazers_count: n }) => {
      if (!Number.isInteger(n)) return;
      show(n);
      try { localStorage.setItem("mg-stars", JSON.stringify({ n, t: Date.now() })); } catch {}
    }).catch(() => {});
  }

  // search: titles, descriptions, headings and names in code (flags, variables, tools), index fetched on first use
  const dlg = $("#search");
  if (!dlg || !dlg.showModal) return;
  const q = $("#search-q"), list = $("#search-list"), none = $(".search__empty", dlg);
  let index = null, shown = [], sel = -1;
  const load = () => index ||= fetch(dlg.dataset.index).then((r) => r.json()).catch(() => []);
  /*@find*/
  const esc = (s) => s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);
  const mark = (i) => {
    sel = i;
    $$("li", list).forEach((li, n) => li.setAttribute("aria-selected", n === i));
    q.setAttribute("aria-activedescendant", i >= 0 ? `sr-${i}` : "");
    $(`#sr-${i}`)?.scrollIntoView({ block: "nearest" });
  };
  const draw = async () => {
    shown = find(await load(), q.value);
    list.innerHTML = shown.map((h, n) => `<li role="option" id="sr-${n}" aria-selected="false"><a href="${h.url}"><span class="t">${h.code ? `<code>${esc(h.label)}</code>` : esc(h.label)}</span>${h.sub || h.group ? `<small>${h.sub ? `${esc(T.inn)} ${esc(h.sub)}` : esc(h.group)}</small>` : ""}</a></li>`).join("");
    none.hidden = shown.length > 0 || !q.value.trim();
    q.setAttribute("aria-expanded", shown.length > 0);
    mark(shown.length ? 0 : -1);
  };
  const open = () => { root.classList.remove("nav-open"); dlg.showModal(); q.select(); load(); };
  $$("[data-search-open]").forEach((b) => b.addEventListener("click", open));
  $$("[data-search-close]").forEach((b) => b.addEventListener("click", () => dlg.close()));
  dlg.addEventListener("click", (e) => { if (e.target === dlg) dlg.close(); });
  dlg.addEventListener("click", (e) => { if (e.target.closest("a")) dlg.close(); });
  // while an input method composes (pinyin, kana), the half-typed letters are not a query and Enter picks a candidate
  q.addEventListener("input", (e) => { if (!e.isComposing) draw(); });
  q.addEventListener("compositionend", draw);
  q.addEventListener("keydown", (e) => {
    if (e.isComposing) return;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") { e.preventDefault(); if (shown.length) mark((sel + (e.key === "ArrowDown" ? 1 : -1) + shown.length) % shown.length); }
    else if (e.key === "Enter" && shown[sel]) { e.preventDefault(); location.href = shown[sel].url; }
  });
  if (/Mac|iPhone|iPad/.test(navigator.platform)) $$("[data-mod]").forEach((k) => (k.textContent = "⌘"));
  d.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === "k") { e.preventDefault(); if (dlg.open) dlg.close(); else open(); return; }
    if (e.key === "/" && !e.ctrlKey && !e.metaKey && !e.altKey && !dlg.open && !/^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName) && !e.target.isContentEditable) { e.preventDefault(); open(); }
  });
})();
