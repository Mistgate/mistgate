// The first thing the admin page runs, before the bundle: makes the splash in index.html (#mg-splash) look like this device
// and this instance. A classic script on purpose: the panel's CSP allows no inline scripts. Everything is best-effort;
// without it the splash is still there, dark and in English, with the built-in badge.
(function () {
  var doc = document;
  var root = doc.documentElement;
  function pref(key) {
    try {
      return localStorage.getItem(key);
    } catch {
      return null;
    }
  }

  // The same choices lib/theme.ts, lib/accent.ts and i18n make later; made now so the first paint is already right.
  root.dataset.theme = pref("theme") === "light" ? "light" : "dark";
  var accent = pref("accent") || pref("instance-accent"); // the device's own pick wins over the instance default
  if (accent && /^#[0-9a-f]{6}$/i.test(accent)) root.style.setProperty("--accent", accent);
  var langs = ["en", "ru", "zh", "fa", "tr"];
  var saved = pref("lang");
  var nav = (navigator.language || "").toLowerCase().split("-")[0];
  var lang = langs.indexOf(saved) >= 0 ? saved : langs.indexOf(nav) >= 0 ? nav : "en";
  root.lang = lang === "zh" ? "zh-CN" : lang;
  root.dir = lang === "fa" ? "rtl" : "ltr";

  var text = {
    ru: { load: "Загрузка…", fail: "Не удалось загрузить панель. Обновите страницу.", reload: "Обновить" },
    en: { load: "Loading…", fail: "Cannot load the panel. Reload the page.", reload: "Reload" },
    zh: { load: "正在加载…", fail: "无法加载面板。请刷新页面。", reload: "刷新" },
    fa: { load: "در حال بارگذاری…", fail: "پنل بارگذاری نشد. صفحه را دوباره بارگذاری کن.", reload: "بارگذاری دوباره" },
    tr: { load: "Yükleniyor…", fail: "Panel yüklenemedi. Sayfayı yenile.", reload: "Yenile" },
  }[lang];

  // The cached logo as a node, or null. What the browser stores for this address is not trusted: the panel's own public site
  // can share the address and write there. So the logo is parsed as XML, never as HTML, and shown only when it is made of
  // nothing but the shapes that sanitizeLogo (lib/brand.ts) leaves: no link, no handler, no other markup.
  function safeLogo(source) {
    if (typeof source !== "string" || source.length > 512 * 1024) return null;
    var svg = new DOMParser().parseFromString(source, "image/svg+xml").documentElement;
    var tags = /^(svg|g|path|rect|circle|ellipse|line|polygon|polyline|defs|clipPath|mask|linearGradient|radialGradient|stop|title)$/i;
    var safe = [svg].concat(Array.prototype.slice.call(svg.querySelectorAll("*"))).every(function (el) {
      return (
        el.namespaceURI === "http://www.w3.org/2000/svg" &&
        tags.test(el.localName) &&
        Array.prototype.every.call(el.attributes, function (a) {
          if (a.name === "style") return /^fill:var\(--logo-[wld]\)$/.test(a.value);
          if (a.name === "xmlns") return true;
          return !/^on|href|:/i.test(a.name) && /^[#\w\s.,%()+-]*$/.test(a.value) && !/url\((?!#[\w-]+\)$)/i.test(a.value);
        })
      );
    });
    return safe && svg.localName === "svg" ? doc.importNode(svg, true) : null;
  }

  function fill() {
    var el = doc.getElementById("mg-splash");
    if (!el) return;
    el.querySelector(".sp-sr").textContent = text.load;
    el.querySelector(".sp-fail p").textContent = text.fail;
    var button = el.querySelector(".sp-fail button");
    button.textContent = text.reload;
    button.addEventListener("click", function () {
      location.reload();
    });

    // the brand lib/brand.ts cached on the last visit: {"w": [head, tail], "l": sanitized svg | null}
    try {
      var cached = JSON.parse(pref("brand") || "null");
      if (cached && cached.w && typeof cached.w[0] === "string" && typeof cached.w[1] === "string") {
        el.querySelector(".sp-a").textContent = cached.w[0].slice(0, 24);
        el.querySelector(".sp-b").textContent = cached.w[1].slice(0, 24);
      }
      var logo = safeLogo(cached && cached.l);
      if (logo) {
        var mark = el.querySelector(".sp-mark");
        mark.replaceChildren(logo);
        mark.setAttribute("data-kind", "custom"); // an uploaded logo only breathes as a whole
      }
    } catch {}

    // the bundle never started (a stale chunk after an update, a dropped connection): say so, with a way out
    setTimeout(function () {
      var still = doc.getElementById("mg-splash");
      if (still) still.setAttribute("data-state", "fail");
    }, 10000);
  }
  if (doc.readyState === "loading") doc.addEventListener("DOMContentLoaded", fill);
  else fill();
})();
