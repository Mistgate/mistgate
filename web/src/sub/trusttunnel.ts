import { keyHead, serverPicker, serverView } from "./amnezia";
import { qrLogoSrc } from "./brand";
import { foot, frame } from "./dlg-kit";
import { h, type Kid } from "./dom";
import { icon, type IconName } from "./icons";
import { linkServer, pathNote, serverTitle } from "./logic";
import { qrCard } from "./qr";
import type { Ctx } from "./state";
import type { MgData } from "./types";
import { copyButton } from "./ui";

// The window of the TrustTunnel key, after the board V2Tt: one key for a person, a tt:// link for each server. The list of the servers
// is the one of the AmneziaVPN key (amnezia.ts); beside it the code of the chosen one, "Open in the app" and "Copy the link". A phone
// cannot scan its own screen: there the code is folded under "QR code for another device". The app is another one than Mistgate's and
// the page cannot know whether it is installed, so where to get it is always in sight. The row that opens the window is devices.ts.

/** The official page of the TrustTunnel apps (the clients in the project's README): where a person who has none gets one. */
export const ttAppsUrl = "https://github.com/TrustTunnel/TrustTunnel#clients";

/** There is a link to at least one server: the key can be used. */
export const ttReady = (d: MgData): boolean => !!d.trust_tunnel?.links.some((l) => l.url !== "");

/** There are servers and none will ever have a link: their certificates are self-signed (the one note a server without a link carries). */
export const ttNever = (d: MgData): boolean => !!d.trust_tunnel?.links.length && !ttReady(d);

/** The window can be shown: it is asked for, the key is on, and the subscription works (the panel sends no link otherwise). */
export const ttHas = (c: Ctx): boolean => c.s.tt.open && !!c.d.trust_tunnel && c.d.user.status === "active";

export function ttWindow(c: Ctx): Kid[] {
  const { d, s, a, t, support } = c;
  const close = () => a.tt({ open: false });
  const done = h("button", { class: "u-btn", type: "button", "data-k": "modal-done", on: { click: close } }, t.awgDone);
  const write = (cls = "") => support && h("a", { class: `u-btn${cls}`, href: support, target: "_blank", rel: "noopener noreferrer", "data-k": "tt-write" }, t.writeSupport);
  const app = (...line: Kid[]) =>
    h(
      "div",
      { class: "t-app" },
      h("span", { class: "ic", "aria-hidden": "true" }, icon("tunnel")),
      h("div", { class: "tx" }, h("p", { class: "t" }, t.ttAppT), h("p", { class: "d" }, ...line)),
      h("a", { class: "a-lnk", href: ttAppsUrl, target: "_blank", rel: "noopener noreferrer", "data-k": "tt-get" }, t.ttGet, icon("external")),
    );
  const say = (cls: string, ico: IconName, title: string, line: string, more?: Kid) => h("div", { class: cls }, h("span", { class: "ic", "aria-hidden": "true" }, icon(ico)), h("p", { class: "t" }, title), h("p", { class: "d" }, line), more);
  const win = (cls: string, body: Kid[], ...feet: Kid[]) => frame(c, { label: t.ttKey, title: t.ttKey, cls: `tt${cls}`, focusTitle: true, close, body: h("div", { class: "a-b" }, ...body), foot: foot(...feet) });

  if (ttNever(d)) return win(" sm", [say("t-none", "link", t.ttAllT, t.ttAllD)], done, write(" pri"));
  if (!ttReady(d)) return win(" sm", [say("t-none", "clock", t.ttNoneT, t.ttNoneD(support !== "")), app(t.ttAppN)], done, write(" pri"));

  const links = d.trust_tunnel!.links;
  // the first server that has a link, until the person picks one
  const at = Math.min(s.tt.at ?? links.findIndex((x) => x.url !== ""), links.length - 1);
  const l = links[at]!;
  // the address is the link's own: the server's may be another one
  const rows = links.map((x) => {
    const path = pathNote(x, links, s.lang); // a twin keeps its mark when it has no link: the rows of one server are told apart by it
    return serverView(c, linkServer(d, x), { host: x.host, note: x.url ? path : { tag: path?.tag ?? "", relay: path?.relay ?? false, text: t.ttNoS } });
  });
  const cur = rows[at]!;
  const name = serverTitle(d, linkServer(d, l), s.lang);
  const code = () => qrCard(l.qr, t.ttQr(name), qrLogoSrc(d));
  const drawn = code();
  // the copy button says "copied" itself: a toast would stand over the button above it; this line says it to a screen reader
  const said = h("p", { class: "u-said", role: "status" });
  const key = l.url
    ? [
        keyHead({ cap: drawn ? t.adCodeFor : t.adSrvL, cur, qr: drawn, hint: drawn ? t.ttScan : "", cls: "only-w" }),
        links.length === 1 && keyHead({ cap: t.adSrvL, cur, qr: null, hint: "", cls: "only-m" }), // a phone has no list and no code here to name it
        h(
          "div",
          { class: "t-btns" },
          h("a", { class: "u-btn pri", href: l.url, "data-k": "tt-open" }, t.ttOpen, icon("external")),
          copyButton(a, { text: l.url, label: t.ttCopy, done: t.copiedShort, toast: "", key: "tt-copy", after: () => (said.textContent = t.copiedShort) }),
          said,
        ),
        drawn &&
          h(
            "details",
            { class: "t-qr only-m", open: s.tt.qr, on: { toggle: (e) => a.tt({ qr: (e.currentTarget as HTMLDetailsElement).open }, false) } },
            h("summary", { class: "t-fold", "data-k": "tt-qr" }, t.ttOther, icon("chev")),
            keyHead({ cap: t.adCodeFor, cur, qr: code(), hint: t.ttScanO, bare: true }),
          ),
      ]
    : [say("t-no", "link", t.ttNoT, t.ttNoD, write())];
  const list = links.length > 1 && serverPicker(t, { k: "tt-node", count: t.ttCount(links.length), rows, at, pick: (i) => a.tt({ at: i }) });
  return win(
    list ? " got" : "",
    [
      h("div", { class: `a-rk${list ? "" : " solo"}` }, list, h("div", { class: "t-key" }, ...key)),
      app(h("span", { class: "only-w" }, t.ttAppD), h("span", { class: "only-m" }, t.ttAppP)),
      h("div", { class: "a-meta" }, h("p", null, icon("shield"), h("span", null, t.adSecret))),
    ],
    h("p", { class: "u-hint" }, t.ttFoot),
    done,
  );
}
