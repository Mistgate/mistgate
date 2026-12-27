import "./sub.css";
import { amzActions } from "./amz-actions";
import * as api from "./api";
import { dialogClosed, dialogOpen, dialogView } from "./dialogs";
import { dnsActions } from "./dns-actions";
import { h } from "./dom";
import { bannerText } from "./feed";
import { scramble } from "./fx";
import { dict, dirOf, htmlLang, isLang } from "./i18n";
import { icon } from "./icons";
import { lockActions, lockView, type LockState } from "./lock";
import { addPlatforms, asPlatform, asTheme, detectPlatform, isHex, isReturning, mainProfile, normalize, pickPlatform, safeUrl, ttOnly, wgOnly } from "./logic";
import { createModal } from "./modal";
import { tgActions } from "./notify-actions";
import { newAmzState, newDnsState, newTgState, newTtState, type Actions, type Ctx, type State } from "./state";
import { placeToast } from "./ui";
import type { Lang, Theme } from "./types";
import { annKey, brandName, logoSrc, view } from "./view";

// Entry of the public user page. All state is here: the language, the theme and the picked device (remembered on this
// device), the chosen app, the open tab and whether the announcement was closed. The page data is embedded by
// the server, there is no network I/O except the self-service calls (and the password form's one). A page whose password was
// not entered is the form and nothing else.

function readData() {
  try {
    return normalize(JSON.parse(document.getElementById("mg-data")?.textContent ?? ""));
  } catch {
    return normalize(null);
  }
}

// localStorage can throw or be empty (private windows, blocked site data): what it keeps is a convenience only
function stored(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}
function store(key: string, value: string) {
  try {
    localStorage.setItem(key, value);
  } catch {
    // ignore
  }
}
const langKey = "lang";
function savedLang(): Lang | null {
  const v = stored(langKey);
  return isLang(v) ? v : null;
}
const saveLang = (l: Lang) => store(langKey, l);

/** "auto" follows the system; a chosen theme is written on <html> where sub.css reads it. */
function applyTheme(theme: Theme) {
  if (theme === "auto") delete document.documentElement.dataset.theme;
  else document.documentElement.dataset.theme = theme;
}
// `vite -c vite.sub.config.ts` only: &as=<platform> pretends the page is open on that device, &theme=light|dark picks the theme
const devQuery = import.meta.env.DEV ? new URLSearchParams(location.search) : new URLSearchParams();
const startTheme = asTheme(devQuery.get("theme") ?? stored("theme"));
applyTheme(startTheme);

const data = readData();
// `vite -c vite.sub.config.ts` only: the sample cases answer the self-service calls themselves (dev-api.ts); a build drops this
const devApi = import.meta.env.DEV ? (await import("./dev-api")).devApi : (undefined as never);
const want = asPlatform(devQuery.get("as")) ?? detectPlatform(navigator.userAgent, navigator.maxTouchPoints);
if (isHex(data.brand.accent)) document.documentElement.style.setProperty("--accent", data.brand.accent);

// the entrance of the boards (.u-anim): from the computer layout up, not for people who asked for calm; a phone has none
const calm = matchMedia("(prefers-reduced-motion: reduce)");
const wide = matchMedia("(min-width: 720px)");
const syncAnim = () => document.documentElement.classList.toggle("u-anim", wide.matches && !calm.matches);
syncAnim();
wide.addEventListener("change", syncAnim);
calm.addEventListener("change", syncAnim);

const root = document.getElementById("root") as HTMLElement;
const toast = h("div", { class: "u-toast", role: "status", "aria-live": "polite" });
document.body.append(toast);
let toastTimer = 0;
// the board's toast stands 56 px above the control that was pressed (top of the page when there is none)
function flash(message: string, from?: HTMLElement) {
  toast.replaceChildren(icon("check", 16), message);
  placeToast(toast, from);
  toast.classList.remove("show");
  void toast.offsetWidth; // the toast rises again when it is shown again
  toast.classList.add("show");
  clearTimeout(toastTimer);
  toastTimer = window.setTimeout(() => toast.classList.remove("show"), 1800);
}

// Clipboard API needs a secure context and a user gesture; the textarea path covers plain http and old WebViews.
function copy(text: string, done?: () => void, message?: string, from?: HTMLElement) {
  const ok = () => {
    if (message) flash(message, from);
    done?.();
  };
  const fallback = () => {
    const ta = h("textarea", { readonly: true, style: { position: "fixed", opacity: "0" } });
    ta.value = text;
    const back = document.activeElement as HTMLElement | null;
    // under an open window the page is inert: a field there cannot be selected, and "copied" would be said of nothing
    (document.querySelector("dialog[open]") ?? document.body).append(ta);
    ta.select();
    try {
      if (document.execCommand("copy")) ok();
    } finally {
      ta.remove();
      back?.focus({ preventScroll: true });
    }
  };
  if (navigator.clipboard) navigator.clipboard.writeText(text).then(ok, fallback);
  else fallback();
}

function download(filename: string, text: string) {
  const url = URL.createObjectURL(new Blob([text], { type: "application/octet-stream" }));
  const link = h("a", { href: url, download: filename });
  document.body.append(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

function setDocument(lang: Lang) {
  document.documentElement.lang = htmlLang(lang);
  document.documentElement.dir = dirOf(lang);
  document.title = data.title.trim() || brandName(data);
}

if (data.locked) {
  // ---- the password form ----
  const st: LockState = { lang: savedLang() ?? data.lang, pw: "", busy: false, error: "", note: "" };
  // `vite -c vite.sub.config.ts` only: &lockerr=wrong|short|latin|later|net shows the form with that error (dev-scene.ts)
  if (import.meta.env.DEV) (await import("./dev-scene")).devLockScene(devQuery, st);
  const actions = lockActions({
    st,
    endpoint: data.unlock_url,
    unlock: import.meta.env.DEV && data.unlock_url === "dev:" ? (await import("./dev-api")).devUnlock : api.unlock,
    render: () => render(),
    reload: () => (import.meta.env.DEV && data.unlock_url === "dev:" ? location.assign("?case=multi") : location.reload()),
    save: saveLang,
  });
  const render = (animate = false) => {
    const tree = lockView(data, st, actions);
    if (animate) tree.classList.add("enter");
    const key = (document.activeElement as HTMLElement | null)?.dataset?.k;
    root.replaceChildren(tree);
    setDocument(st.lang);
    root.querySelector<HTMLElement>(key ? `[data-k="${key}"]` : "[data-autofocus]")?.focus({ preventScroll: true });
  };
  render(true);
} else {
  // ---- the page ----
  const ann = annKey(bannerText(data));
  const here = want && (addPlatforms as readonly string[]).includes(want) ? want : "";
  const st: State = {
    lang: savedLang() ?? data.lang,
    tab: ttOnly(data) || wgOnly(data) ? "devices" : "servers",
    platform: pickPlatform(data, asPlatform(stored("platform")), want),
    detected: want,
    app: "",
    theme: startTheme,
    devicesOpen: [],
    devicesFilter: "all",
    annClosed: stored(ann) === "1",
    need: "any",
    open: "",
    faq: "",
    faqQ: "",
    returning: isReturning(data, stored("setup") === "1"),
    amz: newAmzState(here || "other", mainProfile(data.amnezia?.profiles ?? []), here),
    dns: newDnsState(),
    tg: newTgState(),
    tt: newTtState(),
  };
  // a control by its data-k; one that is drawn twice, for a phone and for a computer, is the one on screen (a hidden one takes no focus)
  const control = (key: string) => {
    const all = [...root.querySelectorAll<HTMLElement>(`[data-k="${key}"]`)];
    return all.find((x) => x.getClientRects().length > 0) ?? all[0];
  };
  // the first of the controls (a|b) that is on screen: a row has one for a phone and one for a computer
  const focusKey = (keys: string) =>
    requestAnimationFrame(() => {
      for (const key of keys.split("|")) {
        const el = [...root.querySelectorAll<HTMLElement>(`[data-k="${key}"]`)].find((x) => x.offsetParent !== null || x.getClientRects().length > 0);
        if (el) return el.focus({ preventScroll: true });
      }
    });
  const lockedPage = () => location.reload(); // the cookie is gone or the link was renewed: the reload shows the password form

  const actions: Actions = {
    lang(l) {
      st.lang = l;
      saveLang(l);
      render();
    },
    tab(t) {
      if (st.tab === t) return;
      st.tab = t;
      render("tab");
    },
    platform(p) {
      st.platform = p;
      st.app = "";
      store("platform", p);
      render();
    },
    app(key) {
      st.app = key;
      render();
    },
    theme(t) {
      st.theme = t;
      store("theme", t);
      applyTheme(t);
      render();
    },
    devicesOpen(kind, open) {
      st.devicesOpen = [...st.devicesOpen.filter((x) => x !== kind), ...(open ? [kind] : [])];
      render();
    },
    devicesFilter(f) {
      st.devicesFilter = f;
      render();
    },
    closeAnn() {
      st.annClosed = true;
      store(ann, "1");
      render();
    },
    need(n) {
      st.need = n;
      st.open = "";
      render();
    },
    server(id) {
      st.open = st.open === id ? "" : id;
      render();
    },
    mark() {
      store("setup", "1");
    },
    copy,
    download,
    amz: amzActions({
      data,
      st,
      render: () => render(),
      api: import.meta.env.DEV && (data.amnezia?.endpoints === "dev:" || data.devices_endpoint === "dev:") ? devApi : api,
      reveal(id) {
        // a key made while the list shows another kind, or folds the keys: every kind is shown and the keys unfold, or the new row would not be there
        const hidden = () => st.tab === "devices" && !document.getElementById(id);
        if (hidden() && st.devicesFilter !== "all") actions.devicesFilter("all");
        if (hidden() && !st.devicesOpen.includes("key")) actions.devicesOpen("key", true);
        requestAnimationFrame(() => {
          const el = document.getElementById(id);
          el?.scrollIntoView({ block: "center", behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" });
        });
      },
      focus: focusKey,
      press: (key) => modal.el.querySelector<HTMLElement>(`[data-k="${key}"]`)?.click(),
      locked: lockedPage,
      marked: () => actions.mark(),
    }),
    dns: dnsActions({ data, st, render: () => render(), api: import.meta.env.DEV && data.dns?.endpoint === "dev:" ? devApi : api, focus: focusKey, locked: lockedPage }),
    tg: tgActions({ data, st, render: () => render(), api, locked: lockedPage }),
    tt(patch, draw = true) {
      Object.assign(st.tt, patch);
      if (draw) render();
    },
  };

  // the control used last (a tap does not focus a button in Safari): where the dialog gives the focus back
  let lastKey = "";
  document.addEventListener(
    "click",
    (e) => {
      const el = e.target as Element;
      lastKey = el.closest?.("[data-k]")?.getAttribute("data-k") ?? "";
    },
    true,
  );

  const ctx = (): Ctx => ({ d: data, s: st, a: actions, t: dict[st.lang], support: data.options.show_support ? safeUrl(data.support_url) : "" });

  // the dialog lives outside the tree the page rebuilds
  const modal = createModal({
    label: () => dialogView(ctx()).label,
    lastUsed: () => lastKey,
    onClose: () => dialogClosed(ctx()),
    refocus: (key) => control(key)?.focus({ preventScroll: true }),
  });

  // `enter`: "all" = the first drawing (every part comes in), "tab" = a tab was opened (its panel comes in), "" = nothing moves
  const render = (enter: "all" | "tab" | "" = "") => {
    // the tree is rebuilt on every change; keep keyboard focus on the control that was used
    const key = modal.el.contains(document.activeElement) ? undefined : (document.activeElement as HTMLElement | null)?.dataset?.k;
    const tree = view(data, st, actions);
    if (enter) tree.classList.add(enter === "tab" ? "et" : "ea");
    root.replaceChildren(tree);
    setDocument(st.lang);
    // the chosen tab, and the chosen kind of device, out of sight in a bar that scrolls is brought into it (the board's tabIn); measured by the boxes, so it holds from right to left too
    for (const bar of root.querySelectorAll<HTMLElement>(".u-tabs, .u-dvf")) {
      const on = bar.querySelector('[aria-pressed="true"]');
      if (!on || bar.scrollWidth <= bar.clientWidth) continue;
      const [box, x] = [bar.getBoundingClientRect(), on.getBoundingClientRect()];
      bar.scrollLeft += (x.left + x.right - box.left - box.right) / 2;
    }
    if (key) control(key)?.focus({ preventScroll: true });
    scramble(root);
    const c = ctx();
    const open = dialogOpen(c);
    const dlg = open ? dialogView(c) : null;
    modal.sync(open, dlg?.content ?? [], dlg?.stage);
  };

  // `vite -c vite.sub.config.ts` only: the scenes (every state of the page and every window opens on a page of its own; dev-scene.ts)
  if (import.meta.env.DEV) (await import("./dev-scene")).devScene(devQuery, data, st, actions);
  render("all");
  actions.tg.read();
}
// the static favicon in sub.html is a placeholder (so the browser never asks for /favicon.ico); show the brand
document.querySelector<HTMLLinkElement>('link[rel="icon"]')?.setAttribute("href", logoSrc(data));
