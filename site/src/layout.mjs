// HTML templates and UI strings. No dependencies: plain template literals.
import { SITE, GITHUB, pageUrl, landingUrl, editUrl } from "./urls.mjs";
import { icon, NAV } from "./icons.mjs";
import { WEBSITE, ldScript } from "./jsonld.mjs";

export const T = {
  en: {
    hreflang: "en", htmlLang: "en", ogLocale: "en_US", name: "English", short: "EN", docs: "Docs", home: "Home", siteTitle: "Mistgate docs",
    skip: "Skip to content", menu: "Menu", closeMenu: "Close menu", navLabel: "Documentation", crumbs: "Breadcrumb",
    search: "Search docs", searchLabel: "Search the documentation", searchEmpty: "Nothing found. Try another word.", searchClose: "Close search", searchIn: "in",
    onPage: "On this page", inShort: "In short", prev: "Previous", next: "Next", edit: "Edit this page on GitHub", theme: "Switch theme", github: "Mistgate on GitHub", stars: "Mistgate on GitHub, {n} stars",
    language: "Language", copy: "Copy", copied: "Copied", table: "Table", plain: "Text", diagram: "Diagram", permalink: "Link to the section", pending: "This page is not written yet", roadmap: { label: "Roadmap phases", stage: "Phase {n}", goal: "Conditions", filter: "Admin section", section: "Section", all: "All", hint: "The filter by admin section keeps only its items below.", more: "{n} more", items: { one: "{n} item", other: "{n} items" }, released: "in the docs", now: "{items} in testing", next: "{items} queued", later: "{items} planned", goalCount: "{items} for 1.0" },
    license: "Released under AGPL-3.0", other: "Other",
    install: "Install", tabs: "Options", sectionsNav: "Sections", keySelect: "select", keyOpen: "open", keyClose: "close", llms: "Documentation map for AI agents",
    inAdmin: "In the admin", sections: { overview: "Overview", nodes: "Nodes", users: "Users", profiles: "Profiles", subscriptions: "Subscriptions", health: "Health", reachability: "Reachability", updates: "Updates", ai: "AI", integrations: "Integrations", settings: "Settings" },
    notFound: "Page not found", notFoundText: "There is no such page. It may have moved or not been written yet.", toHome: "Go to the documentation",
  },
  ru: {
    hreflang: "ru", htmlLang: "ru", ogLocale: "ru_RU", name: "Русский", short: "RU", docs: "Документация", home: "Главная", siteTitle: "Документация Mistgate",
    skip: "К содержимому", menu: "Меню", closeMenu: "Закрыть меню", navLabel: "Документация", crumbs: "Навигация по разделам",
    search: "Поиск по документации", searchLabel: "Поиск по документации", searchEmpty: "Ничего не нашлось. Попробуйте другое слово.", searchClose: "Закрыть поиск", searchIn: "в",
    onPage: "На этой странице", inShort: "Коротко", prev: "Назад", next: "Дальше", edit: "Править страницу на GitHub", theme: "Сменить тему", github: "Mistgate на GitHub", stars: "Mistgate на GitHub, звёзд: {n}",
    language: "Язык", copy: "Копировать", copied: "Скопировано", table: "Таблица", plain: "Текст", diagram: "Схема", permalink: "Ссылка на раздел", pending: "Эта страница ещё не написана", roadmap: { label: "Этапы плана", stage: "Этап {n}", goal: "Условия", filter: "Раздел админки", section: "Раздел", all: "Все", hint: "Фильтр по разделу админки оставляет ниже только его пункты.", more: "Ещё {n}", items: { one: "{n} пункт", few: "{n} пункта", many: "{n} пунктов", other: "{n} пункта" }, released: "описано в документации", now: "{items} проверяется", next: "{items} на очереди", later: "{items} в плане", goalCount: "{items}, условия выхода" },
    license: "Лицензия AGPL-3.0", other: "Прочее",
    install: "Установить", tabs: "Варианты", sectionsNav: "Разделы", keySelect: "выбрать", keyOpen: "открыть", keyClose: "закрыть", llms: "Карта документации для ИИ-агентов",
    inAdmin: "В админке", sections: { overview: "Обзор", nodes: "Ноды", users: "Пользователи", profiles: "Профили", subscriptions: "Подписки", health: "Здоровье", reachability: "Доступность", updates: "Обновления", ai: "ИИ", integrations: "Интеграции", settings: "Настройки" },
    notFound: "Страница не найдена", notFoundText: "Такой страницы нет. Возможно, она переехала или ещё не написана.", toHome: "К документации",
  },
  zh: {
    hreflang: "zh-Hans", htmlLang: "zh-Hans", ogLocale: "zh_CN", name: "简体中文", short: "中文", docs: "文档", home: "首页", siteTitle: "Mistgate 文档",
    skip: "跳到正文", menu: "菜单", closeMenu: "关闭菜单", navLabel: "文档", crumbs: "面包屑导航",
    search: "搜索文档", searchLabel: "搜索文档", searchEmpty: "没有找到结果。换个词试试。", searchClose: "关闭搜索", searchIn: "位于",
    onPage: "本页内容", inShort: "要点", prev: "上一页", next: "下一页", edit: "在 GitHub 上编辑此页", theme: "切换主题", github: "GitHub 上的 Mistgate", stars: "GitHub 上的 Mistgate，{n} 个星标",
    language: "语言", copy: "复制", copied: "已复制", table: "表格", plain: "文本", diagram: "示意图", permalink: "链接到此小节", pending: "此页尚未撰写", roadmap: { label: "路线图阶段", stage: "阶段 {n}", goal: "条件", filter: "管理后台栏目", section: "栏目", all: "全部", hint: "按管理后台栏目筛选后，下方只保留该栏目的条目。", more: "还有 {n} 项", items: { other: "{n} 项" }, released: "已写入文档", now: "{items}正在验证", next: "{items}排队中", later: "{items}在计划中", goalCount: "{items}，发布条件" },
    license: "基于 AGPL-3.0 发布", other: "其他",
    install: "安装", tabs: "选项", sectionsNav: "栏目", keySelect: "选择", keyOpen: "打开", keyClose: "关闭", llms: "面向 AI 智能体的文档地图",
    inAdmin: "在管理后台", inAdminSep: "：", sections: { overview: "概览", nodes: "节点", users: "用户", profiles: "协议配置", subscriptions: "订阅", health: "运行状况", reachability: "可达性", updates: "更新", ai: "AI", integrations: "集成", settings: "设置" },
    notFound: "页面不存在", notFoundText: "没有这个页面。它可能已移动，或尚未撰写。", toHome: "前往文档",
  },
  // Persian, right to left; the words of the admin's glossary (web/src/i18n/fa.ts), in the README's formal «شما»
  fa: {
    hreflang: "fa", htmlLang: "fa", dir: "rtl", ogLocale: "fa_IR", name: "فارسی", short: "FA", docs: "مستندات", home: "صفحهٔ اصلی", siteTitle: "مستندات Mistgate",
    skip: "رفتن به محتوا", menu: "منو", closeMenu: "بستن منو", navLabel: "مستندات", crumbs: "مسیر صفحه",
    search: "جستجو در مستندات", searchLabel: "جستجو در مستندات", searchEmpty: "چیزی پیدا نشد. واژهٔ دیگری را امتحان کنید.", searchClose: "بستن جستجو", searchIn: "در صفحهٔ",
    onPage: "در این صفحه", inShort: "خلاصه", prev: "قبلی", next: "بعدی", edit: "ویرایش این صفحه در GitHub", theme: "تغییر تم", github: "Mistgate در GitHub", stars: "Mistgate در GitHub، {n} ستاره",
    language: "زبان", copy: "کپی", copied: "کپی شد", table: "جدول", plain: "متن", diagram: "نمودار", permalink: "پیوند به این بخش", pending: "این صفحه هنوز نوشته نشده است", roadmap: { label: "مرحله‌های نقشهٔ راه", stage: "مرحلهٔ {n}", goal: "شرط‌ها", filter: "بخش پنل مدیریت", section: "بخش", all: "همه", hint: "فیلتر بخش پنل مدیریت فقط موردهای همان بخش را در پایین نگه می‌دارد.", more: "{n} مورد دیگر", items: { one: "{n} مورد", other: "{n} مورد" }, released: "در مستندات آمده است", now: "{items} در حال آزمایش", next: "{items} در صف", later: "{items} در برنامه", goalCount: "{items}، شرط‌های 1.0" },
    license: "منتشرشده با مجوز AGPL-3.0", other: "سایر صفحه‌ها",
    install: "نصب", tabs: "گزینه‌ها", sectionsNav: "بخش‌ها", keySelect: "انتخاب", keyOpen: "باز کردن", keyClose: "بستن", llms: "نقشهٔ مستندات برای عامل‌های هوش مصنوعی", inEnglish: "این صفحه هنوز ترجمه نشده است و به انگلیسی باز می‌شود",
    callouts: { note: "نکته", tip: "توصیه", warning: "هشدار", danger: "خطر" },
    inAdmin: "در پنل مدیریت", sections: { overview: "نمای کلی", nodes: "نودها", users: "کاربران", profiles: "پروفایل‌ها", subscriptions: "اشتراک‌ها", health: "سلامت", reachability: "دسترس‌پذیری", updates: "به‌روزرسانی‌ها", ai: "هوش مصنوعی", integrations: "یکپارچه‌سازی‌ها", settings: "تنظیمات" },
    notFound: "صفحه پیدا نشد", notFoundText: "چنین صفحه‌ای وجود ندارد. شاید جابه‌جا شده یا هنوز نوشته نشده باشد.", toHome: "رفتن به مستندات",
  },
  // Turkish; the words of the admin's glossary (web/src/i18n/tr.ts), in the README's formal «siz»
  tr: {
    hreflang: "tr", htmlLang: "tr", ogLocale: "tr_TR", name: "Türkçe", short: "TR", docs: "Belgeler", home: "Ana sayfa", siteTitle: "Mistgate belgeleri",
    skip: "İçeriğe geç", menu: "Menü", closeMenu: "Menüyü kapat", navLabel: "Belgeler", crumbs: "Sayfa yolu",
    search: "Belgelerde ara", searchLabel: "Belgelerde ara", searchEmpty: "Hiçbir şey bulunamadı. Başka bir sözcük deneyin.", searchClose: "Aramayı kapat", searchIn: "Sayfa:",
    onPage: "Bu sayfada", inShort: "Kısaca", prev: "Önceki", next: "Sonraki", edit: "Bu sayfayı GitHub'da düzenleyin", theme: "Temayı değiştir", github: "GitHub'da Mistgate", stars: "GitHub'da Mistgate, {n} yıldız",
    language: "Dil", copy: "Kopyala", copied: "Kopyalandı", table: "Tablo", plain: "Metin", diagram: "Şema", permalink: "Bu bölümün bağlantısı", pending: "Bu sayfa henüz yazılmadı", roadmap: { label: "Yol haritasının aşamaları", stage: "Aşama {n}", goal: "Koşullar", filter: "Yönetim paneli bölümü", section: "Bölüm", all: "Tümü", hint: "Yönetim paneli bölümüne göre filtre, aşağıda yalnızca o bölümün maddelerini bırakır.", more: "{n} madde daha", items: { one: "{n} madde", other: "{n} madde" }, released: "belgelerde anlatılıyor", now: "{items} sınanıyor", next: "{items} sırada", later: "{items} planda", goalCount: "{items}, 1.0 koşulları" },
    license: "AGPL-3.0 lisansıyla yayımlanır", other: "Diğer sayfalar",
    install: "Kur", tabs: "Seçenekler", sectionsNav: "Bölümler", keySelect: "seç", keyOpen: "aç", keyClose: "kapat", llms: "Yapay zekâ ajanları için belge haritası", inEnglish: "Bu sayfa henüz çevrilmedi, İngilizce açılır",
    callouts: { note: "Not", tip: "İpucu", warning: "Uyarı", danger: "Tehlike" },
    inAdmin: "Yönetim panelinde", sections: { overview: "Genel bakış", nodes: "Düğümler", users: "Kullanıcılar", profiles: "Profiller", subscriptions: "Abonelikler", health: "Sağlık", reachability: "Erişilebilirlik", updates: "Güncellemeler", ai: "Yapay zekâ", integrations: "Entegrasyonlar", settings: "Ayarlar" },
    notFound: "Sayfa bulunamadı", notFoundText: "Böyle bir sayfa yok. Taşınmış ya da henüz yazılmamış olabilir.", toHome: "Belgelere git",
  },
};

// The status page's strings reach roadmap.mjs as this one object (markdown.mjs passes t.roadmap): it also needs the
// language, for the plural of the counts, and the names of the admin sections, for the filter.
for (const [lang, t] of Object.entries(T)) Object.assign(t.roadmap, { lang, sections: t.sections });

/** The quiet mark after the name of a page a language has not translated yet: the link opens the English page. */
export const enMark = (t) => `<span class="en-mark" title="${esc(t.inEnglish)}"><span aria-hidden="true">EN</span><span class="sr">${esc(t.inEnglish)}</span></span>`;
/** A page name in a sidebar or a list: the English title of an untranslated page is marked as English. */
export const pageName = (t, p) => `<span${p.titleLang ? ` lang="${p.titleLang}" dir="ltr"` : ""}>${esc(p.title)}</span>${p.en ? enMark(t) : ""}`;

const esc = (s) => String(s ?? "").replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

const GH = '<svg class="ico" viewBox="0 0 16 16" width="18" height="18" fill="currentColor" aria-hidden="true"><path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.013 8.013 0 0016 8c0-4.42-3.58-8-8-8z"/></svg>';

// Runs before the stylesheet: restores the saved theme (none saved = follow the system), marks JS as available.
export const THEME_INIT = `try{var t=localStorage.getItem("mg-theme");if(t==="light"||t==="dark")document.documentElement.dataset.theme=t}catch(e){}document.documentElement.classList.add("js")`;

// Which admin section a page is about: its icon and pastel come from the panel's sidebar (icons.tsx navPaths), and the
// page wears that tone (table headers, numbered steps, the "In the admin" label). Pages about no single section get an
// icon of their own in the neutral colour.
export const PAGE_SECTION = {
  "getting-started/overview": "overview",
  "getting-started/requirements": "nodes", "getting-started/add-node": "nodes", "getting-started/ssh-install": "nodes",
  "guide/nodes": "nodes", "guide/warp": "nodes", "guide/torrent-protection": "nodes", "guide/relays": "nodes",
  "getting-started/first-users": "users", "guide/users-and-groups": "users",
  "guide/profiles": "profiles", "guide/hysteria2": "profiles", "guide/amneziawg": "profiles",
  "guide/subscriptions": "subscriptions", "guide/client-apps": "subscriptions", "guide/user-page": "subscriptions", "guide/dns": "subscriptions",
  "operations/health": "health", "operations/troubleshooting": "health",
  "operations/reachability": "reachability", "operations/probes": "reachability",
  "operations/updates": "updates", "operations/releases": "updates",
  "guide/assistant": "ai", "getting-started/ai-agents": "ai", "reference/api": "ai", "reference/mcp": "ai", "operations/telegram-alerts": "integrations",
  "getting-started/install-panel": "settings", "guide/decoy-site": "settings", "operations/backups": "settings", "operations/security": "settings", "operations/panel-watcher": "settings",
};
// pages that wear a section's colour but describe no screen of the admin: no "In the admin" label on them
const NOT_IN_ADMIN = new Set(["getting-started/overview", "getting-started/requirements", "getting-started/install-panel"]);
const PAGE_ICON = { index: "map", "reference/cli": "terminal", "reference/configuration": "sliders", "reference/architecture": "network", "reference/faq": "info", "roadmap/status": "list", "reference/comparison": "layers", "reference/benchmarks": "gauge" };
/** {section, tone, icon, inAdmin} of a page; section and tone are null for a page about no single admin section. */
export function pageStyle(key) {
  // a child of a hub (guide/nodes/list) that names no section of its own wears its parent's (guide/nodes)
  const hub = key.split("/").length > 2 ? key.replace(/\/[^/]+$/, "") : key;
  const section = PAGE_SECTION[key] ?? PAGE_SECTION[hub] ?? null;
  return section ? { section, tone: NAV[section].tone, icon: `nav-${section}`, inAdmin: !NOT_IN_ADMIN.has(key) } : { section: null, tone: null, icon: PAGE_ICON[key] ?? PAGE_ICON[hub] ?? "text", inAdmin: false };
}

const wordmark = '<span class="wordmark">mist<span>gate</span></span>';

/** The star count on the GitHub button: 999, then 1k, 1.2k, 12.3k. app.js gets this same function (build.mjs inlines it). */
export const formatStars = (n) => (n > 999 ? `${(n / 1000).toFixed(1).replace(/\.0$/, "")}k` : String(n));

/** The GitHub button: the mark, then the count baked in and a star at build time (none: hidden until app.js fetches one). */
function githubButton(t, stars) {
  return `<a class="ib gh" href="${GITHUB}" rel="noopener" aria-label="${esc(stars ? t.stars.replace("{n}", stars) : t.github)}" data-stars-label="${esc(t.stars)}">${GH}<span class="gh__stars"${stars ? "" : " hidden"}><span class="gh__n">${stars ? formatStars(stars) : ""}</span>${icon("star", 14)}</span></a>`;
}

// the font files a page needs at once: Turkish letters (ş ğ İ) are in latin-ext, Persian ones in Vazirmatn
const PRELOAD = { ru: ["onest-cyrillic", "onest-latin"], fa: ["vazirmatn-arabic", "onest-latin"], tr: ["onest-latin", "onest-latin-ext"] };

/** `scripts`: the names of the page's own assets (build.mjs LAZY: "page" for the widgets of markdown.mjs), loaded only
 *  where the renderer asked for them (env.scripts); each is a hashed script, a stylesheet or both. */
function head({ lang, t, title, seoTitle, description, canonical, alternates, assets, noindex, home, ld, scripts = [] }) {
  const own = scripts.map((n) => assets.lazy[n]).map((a) => (a.css ? `\n<link rel="stylesheet" href="${a.css}">` : "") + (a.js ? `\n<script src="${a.js}" defer></script>` : "")).join("");
  const fonts = (PRELOAD[lang] ?? ["onest-latin"]).map((f) => `<link rel="preload" href="/fonts/${f}.woff2" as="font" type="font/woff2" crossorigin>`).join("\n");
  const alts = alternates.map((a) => `<link rel="alternate" hreflang="${a.lang}" href="${SITE}${a.url}">`).join("\n");
  // seoTitle (front matter): the whole <title>, worded for the search result; the page keeps its own title in the sidebar, the crumbs and the h1
  const fullTitle = seoTitle ?? (home ? title : `${title} — ${t.siteTitle}`);
  return `<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${esc(fullTitle)}</title>
<meta name="description" content="${esc(description)}">
${noindex ? '<meta name="robots" content="noindex">' : `<link rel="canonical" href="${SITE}${canonical}">`}
${alts}
<meta property="og:site_name" content="Mistgate">
<meta property="og:type" content="website">
<meta property="og:title" content="${esc(fullTitle)}">
<meta property="og:description" content="${esc(description)}">
<meta property="og:url" content="${SITE}${canonical}">
<meta property="og:locale" content="${t.ogLocale}">
${assets.og ? `<meta property="og:image" content="${SITE}${assets.og}">\n<meta name="twitter:card" content="summary_large_image">` : '<meta name="twitter:card" content="summary">'}
<meta name="color-scheme" content="dark light">
<meta name="theme-color" media="(prefers-color-scheme: dark)" content="#0c0c0e">
<meta name="theme-color" media="(prefers-color-scheme: light)" content="#f8f8f6">
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
${assets.favicon32 ? '<link rel="icon" href="/favicon-32.png" sizes="32x32" type="image/png">\n<link rel="apple-touch-icon" href="/apple-touch-icon.png">' : ""}
${fonts}
${ld ? ldScript(ld) + "\n" : ""}<script>${THEME_INIT}</script>
<link rel="stylesheet" href="${assets.css}">
<script src="${assets.js}" defer></script>${own}`;
}

/** The language menu: a native <details> (works without JS; app.js closes it on outside click and Esc). One entry per language
 *  that has docs: the same page when it exists there, else that language's home (build.mjs decides the url). */
export function langMenu({ lang, t, langLinks }) {
  if (!langLinks || langLinks.length < 2) return "";
  const item = (l) => {
    const n = T[l.lang], cur = l.lang === lang;
    const inner = `<span class="lang__name">${esc(n.name)}</span><span class="lang__code">${esc(n.short)}</span><span class="lang__tick">${cur ? icon("check", 14) : ""}</span>`;
    return `<li>${cur ? `<span class="lang__item" lang="${n.htmlLang}" aria-current="true">${inner}</span>` : `<a class="lang__item" href="${l.url}" lang="${n.htmlLang}" hreflang="${n.hreflang}">${inner}</a>`}</li>`;
  };
  return `<details class="lang"><summary class="ib lang__btn" aria-label="${esc(t.language)}">${icon("globe", 18)}<span class="lang__cur" lang="${t.htmlLang}">${esc(t.short)}</span>${icon("chevronDown", 14, "lang__chev")}</summary>
<ul class="lang__panel">${langLinks.map(item).join("")}</ul></details>`;
}

// the five groups of the sidebar wear the icon of their folder
const GROUP_ICON = { "getting-started": "g-start", guide: "g-guide", operations: "g-ops", roadmap: "g-roadmap", reference: "g-ref" };
const groupIcon = (g) => GROUP_ICON[g.items[0]?.key.split("/")[0]] ?? "text";
/** The pages of a sidebar group, children after their hub. */
const flat = (g) => g.items.flatMap((x) => [x, ...(x.kids ?? [])]);
/** A link per group, to its first page: the header's row (1280 px and wider) and the footer. */
const groupLinks = (nav, current) => nav.map((g) => `<a href="${g.items[0].url}"${g.items[0].en ? ' hreflang="en"' : ""}${flat(g).some((x) => x.key === current) ? ' aria-current="true"' : ""}>${esc(g.title)}</a>`).join("");
const themeToggle = (t, cls = "") => `<button class="ib js-only${cls}" type="button" data-theme-toggle aria-label="${esc(t.theme)}"><span class="theme-ico theme-ico--sun">${icon("sun", 18)}</span><span class="theme-ico theme-ico--moon">${icon("moon", 18)}</span></button>`;

/** The header scrolls away with the page. Wide: the group links in the middle, the search field is in the sidebar. At
 *  1100 px and below: a search button and the button of the slide-out panel (the sidebar with the whole menu). */
function header({ lang, t, langLinks, stars, nav, current }) {
  const inst = nav.flatMap(flat).find((x) => x.key === "getting-started/install-panel");
  return `<header class="top"><div class="top__in">
<a class="brand" href="${landingUrl(lang)}" aria-label="Mistgate — ${esc(t.docs)}"><img src="/mistgate-badge.svg" width="32" height="32" alt="">${wordmark}</a>
<a class="chip tag" href="${pageUrl(lang, "index")}" lang="en" aria-label="${esc(t.docs)}">Docs</a>
<nav class="top__nav" aria-label="${esc(t.sectionsNav)}">${groupLinks(nav, current)}</nav>
<span class="grow"></span>
<button class="ib js-only top__search" type="button" data-search-open aria-label="${esc(t.search)}" aria-keyshortcuts="Control+K Meta+K /">${icon("search", 18)}</button>
${githubButton(t, stars)}
${langMenu({ lang, t, langLinks })}
${themeToggle(t, " hide-xs")}
${inst ? `<a class="btn btn--primary btn--sm top__install" href="${inst.url}"${inst.en ? ' hreflang="en"' : ""} aria-label="${esc(t.install)}">${icon("install", 16)}<span>${esc(t.install)}</span></a>` : ""}
<a class="ib menu-btn" href="#nav" data-menu aria-controls="nav" aria-label="${esc(t.menu)}">${icon("menu", 18)}</a>
</div></header>`;
}

const tocLinks = (items) => items.map((h) => `<a${h.level === 3 ? ' class="l3"' : ""} href="#${esc(h.id)}">${esc(h.title)}</a>`).join("");

/** The sidebar: the search field (a button that opens the dialog), Home, then a <details> per group (open at the page's
 *  group, the first one on the home page) with the subheadings of index.md. The page being read has its table of
 *  contents under it; a hub that is open, or whose child is, lists its children. At 1100 px and below this whole
 *  element is the slide-out panel. No <nav> inside: tests cut the sidebar at its first closing tag. */
function sidebar({ lang, t, nav, current, toc }) {
  const tocBox = toc.length ? `<div class="toc" role="group" aria-label="${esc(t.onPage)}">${tocLinks(toc)}</div>` : "";
  const link = (p, kid) => {
    const st = pageStyle(p.key), cur = p.key === current;
    const a = `<a class="nav-link" href="${p.url}"${p.en ? ' hreflang="en"' : ""}${cur ? ' aria-current="page"' : ""}>${kid ? "" : `<span class="nav-ico"${st.tone ? ` data-tone="${st.tone}"` : ""}>${icon(st.icon, 18)}</span>`}${pageName(t, p)}</a>`;
    const kids = p.kids && (cur || p.kids.some((k) => k.key === current)) ? `<div class="nav-kids">${p.kids.map((k) => link(k, true)).join("")}</div>` : "";
    return a + (cur ? tocBox : "") + kids;
  };
  const group = (g, n) => {
    let sub;
    const rows = g.items.map((p) => { const head = p.sub && p.sub !== sub ? `<p class="grp__sub">${esc(p.sub)}</p>` : ""; sub = p.sub ?? sub; return head + link(p); }).join("");
    const open = current === "index" ? n === 0 : flat(g).some((x) => x.key === current);
    return `<details class="grp"${open ? " open" : ""}><summary class="grp__sum">${icon(groupIcon(g), 18)}<span class="grp__label">${esc(g.title)}</span><span class="grp__n">${g.items.length}</span>${icon("chevronDown", 16, "grp__chev")}</summary><div class="grp__list">${rows}</div></details>`;
  };
  return `<nav class="side" id="nav" aria-label="${esc(t.navLabel)}">
<div class="side__head"><a class="brand" href="${landingUrl(lang)}" aria-label="Mistgate — ${esc(t.docs)}"><img src="/mistgate-badge.svg" width="28" height="28" alt="">${wordmark}</a><a class="ib" href="#content" data-menu-close aria-label="${esc(t.closeMenu)}">${icon("x", 18)}</a></div>
<div class="side__scroll"><button class="side-q js-only" type="button" data-search-open aria-keyshortcuts="Control+K Meta+K /">${icon("search", 16)}<span>${esc(t.search)}</span><span class="kbds"><kbd data-mod>Ctrl</kbd><kbd>K</kbd></span></button>
<div class="grp grp--home">${link({ url: pageUrl(lang, "index"), title: t.home, key: "index" })}</div>${nav.map(group).join("")}
<a class="side-ai" href="/llms.txt"><b>llms.txt${icon("upRight", 14)}</b><span>${esc(t.llms)}</span></a>
<div class="side__tools">${themeToggle(t)}<a class="ib" href="${GITHUB}" aria-label="${esc(t.github)}" rel="noopener">${GH}</a></div></div>
</nav><a class="backdrop" href="#content" data-menu-close tabindex="-1" aria-hidden="true"></a>`;
}

/** The footer: the name, the groups (none on the 404 page, which has no sidebar order), the licence and the code. */
function footer({ t, nav, current }) {
  return `<footer class="foot"><div class="foot__in"><div class="foot__card"><div class="foot__top"><div class="foot__brand"><img src="/mistgate-badge.svg" width="24" height="24" alt="">${wordmark}<span class="muted">· ${esc(t.docs.toLowerCase())}</span></div>${nav ? `<nav class="foot__nav" aria-label="${esc(t.sectionsNav)}">${groupLinks(nav, current)}</nav>` : ""}</div>
<div class="foot__links"><a href="${GITHUB}/blob/main/LICENSE" rel="noopener">${esc(t.license)}</a><a href="${GITHUB}" rel="noopener">GitHub</a></div></div></div></footer>`;
}

function searchDialog(t, lang) {
  const key = (keys, what) => `<span>${keys.map((k) => `<kbd>${k}</kbd>`).join("")}${esc(what)}</span>`;
  return `<dialog class="search" id="search" aria-label="${esc(t.searchLabel)}" data-index="${pageUrl(lang, "search-index.json").replace(/\/$/, "")}">
<div class="search__field">${icon("search", 18)}<input type="search" id="search-q" placeholder="${esc(t.search)}" aria-label="${esc(t.searchLabel)}" autocomplete="off" autocapitalize="off" spellcheck="false" enterkeyhint="go" role="combobox" aria-expanded="false" aria-controls="search-list"><button type="button" class="ib" data-search-close aria-label="${esc(t.searchClose)}">${icon("x", 18)}</button></div>
<ul class="search__list" id="search-list" role="listbox" aria-label="${esc(t.search)}"></ul>
<p class="search__empty" hidden>${esc(t.searchEmpty)}</p>
<div class="search__keys" aria-hidden="true">${key(["↑", "↓"], t.keySelect)}${key(["Enter"], t.keyOpen)}${key(["Esc"], t.keyClose)}</div>
</dialog>`;
}

const bodyData = (t) => esc(JSON.stringify({ copy: t.copy, copied: t.copied, inn: t.searchIn }));

/** schema.org of a docs page: the article, and the breadcrumb of the visible one (the section links to its first page of this language). */
function docLd({ lang, t, page, nav, crumbGroup, isHome }) {
  const url = SITE + page.url, group = crumbGroup && nav.find((g) => g.title === crumbGroup)?.items.find((x) => !x.en);
  const crumbs = [[t.docs, pageUrl(lang, "index")], ...(group ? [[crumbGroup, group.url]] : []), [page.title, page.url]];
  return [
    { "@type": "TechArticle", headline: page.title, description: page.description, inLanguage: t.htmlLang, url, mainEntityOfPage: url, dateModified: page.date, isPartOf: { "@type": "WebSite", name: WEBSITE.name, url: WEBSITE.url } },
    ...(isHome ? [] : [{ "@type": "BreadcrumbList", itemListElement: crumbs.map(([name, u], i) => ({ "@type": "ListItem", position: i + 1, name, item: SITE + u })) }]),
  ];
}

export function renderDoc(ctx) {
  const { lang, t, page, nav, assets, langLinks, alternates, prev, next, crumbGroup, parent, moved = {}, stars } = ctx;
  const isHome = page.key === "index";
  const st = pageStyle(page.key);
  // the table of contents is the page's chapters (h2); a page with fewer than two of them lists its h3 as well
  const h2 = page.headings.filter((h) => h.level === 2 && h.toc !== false);
  const all = h2.length >= 2 ? h2 : page.headings.filter((h) => h.level <= 3 && h.toc !== false);
  const toc = all.length >= 2 ? [...(page.kp ? [{ level: 2, title: t.inShort, id: "short" }] : []), ...all] : [];
  const crumbs = isHome ? "" : `<nav class="crumbs" aria-label="${esc(t.crumbs)}"><a href="${pageUrl(lang, "index")}">${esc(t.docs)}</a>${crumbGroup ? `<span aria-hidden="true">/</span><span>${esc(crumbGroup)}</span>` : ""}${parent ? `<span aria-hidden="true">/</span><a href="${parent.url}"${parent.en ? ' hreflang="en"' : ""}>${esc(parent.title)}</a>` : ""}<span aria-hidden="true">/</span><span aria-current="page">${esc(page.title)}</span></nav>`;
  // the chips under the lead: the section of the admin the page is about (from PAGE_SECTION), then the front matter's meta
  const chips = [...(st.inAdmin ? [[t.inAdmin, t.sections[st.section]]] : []), ...(page.meta ?? [])];
  const hero = `<header class="doc-head"><div class="doc-top">${crumbs}<a class="llm" href="/llms.txt" title="${esc(t.llms)}">${icon("spark", 16)}<span>llms.txt</span>${icon("upRight", 14)}</a></div><h1 class="doc-h1">${esc(page.title)}</h1><p class="doc-lead">${esc(page.description)}</p>${chips.length ? `<p class="meta">${chips.map(([k, v]) => `<span><em>${esc(k)}</em> ${esc(v)}</span>`).join("")}</p>` : ""}</header>`;
  const movedAttr = Object.keys(moved).length ? ` data-moved="${esc(JSON.stringify(moved))}"` : "";
  const pn = (x, dir) => x ? `<a class="pn pn--${dir}" href="${x.url}" rel="${dir}"><span class="label">${dir === "prev" ? icon("back", 12) : ""}${esc(t[dir])}${dir === "next" ? icon("chevronRight", 12) : ""}</span><span class="pn__t">${pageName(t, x)}</span></a>` : "<span></span>";
  const edit = `<p class="edit"><a href="${editUrl(lang, page.key)}" rel="noopener">${icon("externalLink", 14)}${esc(t.edit)}</a></p>`;
  return `<!doctype html>
<html lang="${t.htmlLang}"${t.dir ? ` dir="${t.dir}"` : ""}>
<head>
${head({ lang, t, title: page.title, seoTitle: page.seoTitle, description: page.description, canonical: page.url, alternates, assets, home: isHome, ld: docLd({ lang, t, page, nav, crumbGroup, isHome }), scripts: page.scripts })}
</head>
<body class="mg" data-t="${bodyData(t)}"${st.tone ? ` data-tone="${st.tone}"` : ""}>
<a class="skip" href="#content">${esc(t.skip)}</a>
${header({ lang, t, langLinks, stars, nav, current: page.key })}
<div class="shell">
${sidebar({ lang, t, nav, current: page.key, toc })}
<main class="main" id="content" tabindex="-1"${movedAttr}>
${toc.length ? `<nav class="tocm" aria-label="${esc(t.onPage)}">${tocLinks(toc)}</nav>` : ""}
<article class="doc">
${hero}
<div class="prose">
${page.html}
</div>
${edit}
${isHome ? "" : `<nav class="pns" aria-label="${esc(t.docs)}">${pn(prev, "prev")}${pn(next, "next")}</nav>`}
</article>
</main>
</div>
${footer({ t, nav, current: page.key })}
${searchDialog(t, lang)}
</body>
</html>
`;
}

/** `others`: the languages besides English that have a home page, each gets its line and button. */
export function render404({ assets, others = [] }) {
  const t = T.en;
  const alternates = [];
  return `<!doctype html>
<html lang="en">
<head>
${head({ lang: "en", t, title: t.notFound, description: t.notFoundText, canonical: "/404.html", alternates, assets, noindex: true })}
</head>
<body class="mg" data-t="${bodyData(t)}">
<a class="skip" href="#content">${esc(t.skip)}</a>
<header class="top"><div class="top__in"><a class="brand" href="/" aria-label="Mistgate"><img src="/mistgate-badge.svg" width="32" height="32" alt="">${wordmark}</a><span class="grow"></span>${themeToggle(t)}<a class="ib" href="${GITHUB}" aria-label="${esc(t.github)}" rel="noopener">${GH}</a></div></header>
<main class="nf" id="content" tabindex="-1">
<p class="nf__code">404</p>
<h1 class="doc-h1">${esc(t.notFound)}</h1>
<p class="doc-lead">${esc(t.notFoundText)}</p>
${others.map((l) => `<p class="doc-lead" lang="${T[l].htmlLang}"${T[l].dir ? ` dir="${T[l].dir}"` : ""}>${esc(T[l].notFoundText)}</p>`).join("")}
<div class="hero__cta"><a class="btn btn--primary" href="${pageUrl("en", "index")}">${esc(t.toHome)}${icon("chevronRight", 14)}</a>${others.map((l) => `<a class="btn btn--secondary" href="${pageUrl(l, "index")}" lang="${T[l].htmlLang}"${T[l].dir ? ` dir="${T[l].dir}"` : ""}>${esc(T[l].toHome)}</a>`).join("")}</div>
</main>
${footer({ t })}
</body>
</html>
`;
}
