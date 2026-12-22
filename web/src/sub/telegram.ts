import { h, type Kid } from "./dom";
import { icon } from "./icons";
import { qrLogoSrc } from "./brand";
import { linkServer, pathNote, safeUrl, serverTitle } from "./logic";
import { qrCard } from "./qr";
import { flag, serverLine } from "./servers";
import type { Ctx } from "./state";
import type { ServerLink } from "./types";
import { copyButton } from "./ui";

// The Telegram proxies of the person, one per tg://proxy link, as the board draws them. A computer: the list of the proxies' countries
// on the left (one is chosen) and the pane of the chosen one on the right: the QR code, the name, one line of what happens, "Open in
// Telegram" and "Copy the link". A phone: one line of what happens and a row for each proxy with "Open" and a copy button. Only the list
// of a person with one proxy is left out (nothing to choose).

// which proxy is chosen (a computer): kept while the page is open, it is not the page's state, so a drawing of the page keeps it
let chosen = 0;

/** The dev server's `&proxy=<n>`: the n-th proxy is the chosen one. */
export const pickProxy = (n: number) => void (chosen = n);

/** The marks of a proxy: IPv6, and a twin through a node of another country. */
const marks = (c: Ctx, l: ServerLink): HTMLElement[] => [l.ipv6 && h("span", { class: "u-tag dir" }, "IPv6"), l.relay && h("span", { class: "u-tag ru", title: c.t.viaHint(l.via) }, c.t.chipVia(l.via))].filter((x): x is HTMLElement => !!x);

/** The proxy's server named in one line for the labels of its picture and button ("Германия DE-2"). */
const nameOf = (c: Ctx, l: ServerLink) => serverTitle(c.d, linkServer(c.d, l), c.s.lang);

export function telegramSection(c: Ctx): Kid[] {
  const { d, s, t, a } = c;
  if (!d.telegram) return [];
  const links = d.telegram.links;
  if (links.length === 0) return [h("section", { class: "u-card", "aria-label": t.telegramT }, h("p", { class: "u-empty" }, t.telegramNoLinks))];
  const at = () => Math.min(Math.max(chosen, 0), links.length - 1);

  /**
   * The name of a proxy's server, as the Servers table writes it; under it, while the owner shows the addresses, the proxy's own or why it
   * has none. Then its marks, but for the only way to a server: the words have said it.
   */
  const name = (l: ServerLink): Kid[] => {
    const note = l.node_name && !l.host ? pathNote(l, links, s.lang) : null;
    return [
      h("span", { class: "nx" }, h("span", { class: "l1" }, ...serverLine(c, linkServer(d, l))), l.host ? h("span", { class: "dom", title: l.host }, l.host) : note && h("span", { class: "dom no" }, note.text)),
      ...(note && !note.tag ? [] : marks(c, l)),
    ];
  };

  const pane = (l: ServerLink, i: number) => {
    const url = safeUrl(l.url);
    const qr = url ? qrCard(l.qr, t.telegramQr(nameOf(c, l)), qrLogoSrc(d), { big: true }) : null;
    return h(
      "section",
      { class: `u-card u-pane${qr ? "" : " noqr"}`, "aria-label": t.tgPane },
      qr,
      h(
        "div",
        { class: "u-pane-b" },
        h(
          "div",
          null,
          h("h3", { class: "u-h2" }, flag(c, l, true), h("span", null, ...serverLine(c, linkServer(d, l))), ...marks(c, l)),
          l.host && h("p", { class: "u-adr" }, l.host),
          h("p", { class: "u-hint", style: { "margin-top": "8px" } }, url ? t.tgHintDesk : t.telegramNoLinks),
        ),
        url &&
          h(
            "div",
            { class: "u-acts col" },
            h("a", { class: "u-btn pri", href: url, "data-k": `tg-open-${i}` }, icon("send"), t.telegramOpen),
            copyButton(a, { text: l.url, label: t.telegramCopy, done: t.copied, toast: t.copied, key: `tg-copy-${i}` }),
          ),
      ),
    );
  };

  const picker = () =>
    h(
      "section",
      { class: "u-card u-list", "aria-label": t.tgCap },
      h("p", { class: "u-cap" }, t.tgCap),
      ...links.map((l, i) => {
        const on = i === at();
        const ck = icon("check");
        ck.classList.add("ck");
        return h(
          "button",
          {
            class: `u-pick${on ? " on" : ""}`,
            type: "button",
            "aria-pressed": on,
            "data-k": `tg-pick-${i}`,
            on: {
              click: () => {
                chosen = i;
                draw();
                desk.querySelector<HTMLElement>(`[data-k="tg-pick-${i}"]`)?.focus({ preventScroll: true });
              },
            },
          },
          flag(c, l),
          ...name(l),
          ck,
        );
      }),
    );

  const desk = h("div", { class: `u-tg only-w${links.length === 1 ? " one" : ""}` });
  const draw = () => desk.replaceChildren(...(links.length > 1 ? [picker()] : []), pane(links[at()]!, at()));
  draw();

  const row = (l: ServerLink, i: number) => {
    const url = safeUrl(l.url);
    return h(
      "div",
      { class: "u-prow" },
      h("span", { class: "grow" }, flag(c, l), ...name(l)),
      url && h("a", { class: "u-btn", href: url, "data-k": `tg-open-m-${i}` }, icon("send"), t.openShort),
      url && copyButton(a, { text: l.url, cls: "u-ic", aria: t.tgCopyAria(nameOf(c, l)), toast: t.copied, key: `tg-copy-m-${i}` }),
    );
  };

  return [desk, h("p", { class: "u-hint only-m", style: { padding: "4px 4px 0" } }, t.tgHintPhone), h("section", { class: "u-card u-list only-m", "aria-label": t.telegramT }, ...links.map(row))];
}
