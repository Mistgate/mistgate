import "./sub-tg.css";
import { h, type Kid } from "./dom";
import { htmlLang, localeOf } from "./i18n";
import { icon } from "./icons";
import { fmtDate } from "./logic";
import { countdown } from "./notify-actions";
import type { Ctx } from "./state";
import type { Lang, TgChat } from "./types";
import { note } from "./ui";

// The block "Notifications in Telegram", as the board draws it (the devices tab, under the list): a card with the person's side on
// the left and, on the right, an example of the chat that the state leads to. Four states: not connected (the privacy warning and the
// button), waiting for Telegram (the one-time link, the countdown, "Open Telegram"), the link ran out, and connected (a row for each
// chat with its language, since when, the switch of announcements and "Disconnect"). It is not drawn when the owner has no bot for
// the people, when self-service is off or the page cannot write, nor before the panel has answered. The link lives in memory only.

export type TgView = "off" | "wait" | "exp" | "on";

/** Which of the four states the block is in; null when it is not drawn. */
export function tgView({ d, s }: Pick<Ctx, "d" | "s">, now = Date.now()): TgView | null {
  const tg = s.tg;
  if (!d.tg_notify || !tg.info || tg.info.bot === "") return null;
  if (tg.url !== "" && tg.until > now) return "wait";
  if (tg.info.chats.length > 0) return "on";
  return tg.expired ? "exp" : "off";
}

/** A chat's language in the words of the page ("русский"); the code itself when the browser does not know it. */
export function chatLanguage(code: string, page: Lang): string {
  try {
    const name = code ? new Intl.DisplayNames(localeOf(page), { type: "language" }).of(code) : "";
    if (name && name !== code) return name;
  } catch {
    // a code the browser cannot name
  }
  return code.toUpperCase();
}

const bubble = (lang: string, text: string) => h("div", { class: "bb", dir: "auto", lang }, h("span", null, text));

function pane(c: Ctx, body: Kid[]): HTMLElement {
  const { s, t } = c;
  return h(
    "div",
    { class: "u-tgn-chat", "aria-hidden": "true" },
    h("span", { class: "who" }, h("i", null, icon("tg", 12)), h("span", { dir: "ltr" }, `@${s.tg.info?.bot ?? ""}`), h("em", null, t.tgnEx)),
    ...body,
  );
}

const typing = () => h("div", { class: "bb ty" }, h("i", null), h("i", null), h("i", null));

function head(c: Ctx, status?: HTMLElement): HTMLElement {
  return h("div", { class: "u-tgn-hd" }, h("span", { class: "tl" }, icon("tg", 18)), h("b", null, c.t.tgnT), status);
}

function chatRow(c: Ctx, x: TgChat): HTMLElement {
  const { s, t, a } = c;
  const busy = s.tg.busy !== "";
  const name = t.tgnChat(chatLanguage(x.lang, s.lang));
  const on = !x.muted;
  return h(
    "div",
    { class: "u-tgn-r" },
    h("span", { class: "u-tgn-lc mono", "aria-hidden": "true" }, x.lang.toUpperCase().slice(0, 2)),
    h("span", { class: "u-tgn-rn" }, h("b", null, name), x.linked_unix > 0 && h("em", null, t.tgnSince(fmtDate(x.linked_unix, s.lang)))),
    h(
      "label",
      { class: "u-tgn-sw" },
      h("span", null, t.tgnAnn),
      h("button", { type: "button", role: "switch", "aria-checked": on, "aria-label": t.tgnAnn, "data-k": `tg-mute-${x.id}`, disabled: busy, on: { click: () => a.tg.mute(x.id, on) } }, h("i", null)),
    ),
    h("button", { class: "u-btn quiet sm", type: "button", "aria-label": t.tgnOffAria(name), "data-k": `tg-off-${x.id}`, disabled: busy, on: { click: () => a.tg.unlink(x.id) } }, t.tgnOff),
  );
}

/** The block, or null when it is not drawn (see the top of the file). */
export function notifySection(c: Ctx, now = Date.now()): HTMLElement | null {
  const { s, t, a } = c;
  const view = tgView(c, now);
  const info = s.tg.info;
  if (!view || !info) return null;
  const tg = s.tg;
  const lang = htmlLang(s.lang);
  const busy = tg.busy !== "";
  const spin = (key: string) => (tg.busy === key ? h("span", { class: "spin" }) : null);
  const link = (label: string) =>
    h("button", { class: "u-btn", type: "button", "data-k": "tg-link", disabled: busy, "aria-busy": tg.busy === "link" ? "true" : false, on: { click: a.tg.link } }, spin("link") ?? icon("tg"), label);
  const error = tg.error ? note("bad", "warn", t.tgnErr(tg.error.code, tg.error.retryMin, info.limit), { cls: "u-tgn-err" }) : null;
  const open = tg.url
    ? h("a", { class: "u-btn pri", href: tg.url, target: "_blank", rel: "noopener noreferrer", "data-k": "tg-open" }, t.tgnOpen, icon("openx"))
    : null;

  let main: Kid[];
  let side: Kid[];
  switch (view) {
    case "wait":
      main = [
        head(c, h("span", { class: "u-tgn-st w" }, h("i", null), t.tgnWait)),
        h("p", { class: "u-tgn-p" }, t.tgnWaitP(tg.ttl)),
        h("p", { class: "u-tgn-t" }, icon("clock"), h("span", null, t.tgnLeft), h("b", { class: "mono", dir: "ltr", "data-tg-left": "" }, countdown(tg.until - now))),
        h("div", { class: "u-tgn-a" }, open, h("button", { class: "u-btn quiet", type: "button", "data-k": "tg-cancel", disabled: busy, on: { click: a.tg.cancel } }, t.tgnCancel)),
      ];
      side = [h("div", { class: "bb me mono", dir: "ltr" }, "/start"), typing()];
      break;
    case "exp":
      main = [head(c, h("span", { class: "u-tgn-st x" }, h("i", null), t.tgnExp)), h("p", { class: "u-tgn-p" }, t.tgnExpP(tg.ttl)), h("div", { class: "u-tgn-a" }, link(t.tgnNew))];
      side = [h("div", { class: "bb me mono", dir: "ltr" }, "/start"), h("p", { class: "u-tgn-sil" }, t.tgnSilent)];
      break;
    case "on": {
      const full = info.limit > 0 && info.chats.length >= info.limit;
      main = [
        head(c, h("span", { class: "u-tgn-st" }, h("i", null), t.tgnOn, " ", h("span", { class: "u-tgn-n" }, t.tgnOf(info.chats.length, info.limit)))),
        h("div", { class: "u-tgn-ls" }, ...info.chats.map((x) => chatRow(c, x))),
        !full && h("div", { class: "u-tgn-a" }, link(t.tgnMore)),
        h("p", { class: "u-tgn-cmd" }, t.tgnCmd),
      ];
      side = [bubble(lang, t.tgnMsgWelcome), bubble(lang, t.tgnMsgSoon)];
      break;
    }
    default:
      main = [
        head(c),
        h("p", { class: "u-tgn-p" }, t.tgnP),
        h("p", { class: "u-tgn-w" }, icon("eye"), h("span", null, t.tgnWarn)),
        h("div", { class: "u-tgn-a" }, link(t.tgnConnect)),
      ];
      side = [bubble(lang, t.tgnMsgSoon), bubble(lang, t.tgnMsgQuota), bubble(lang, t.tgnMsgDown)];
  }
  return h("section", { class: "u-card u-tgn", "aria-label": t.tgnT, "data-tg": view }, h("div", { class: "u-tgn-m" }, ...main, error), pane(c, side));
}
