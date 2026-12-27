import "./sub-wg.css";
import { keyHead, serverPicker, serverView } from "./amnezia";
import { qrLogoSrc } from "./brand";
import { errLine, foot, frame, spin } from "./dlg-kit";
import { h, type Kid } from "./dom";
import { icon } from "./icons";
import { isPhone, keyAppName, keyAvailability, pathNote, platformWord, serversOf } from "./logic";
import { qrCard } from "./qr";
import type { Ctx } from "./state";
import type { WgKey } from "./types";
import { DONE_MS } from "./ui";

// The windows of a plain WireGuard key, after the boards V2WgWin and V2WgDlg: the key (its server, the code, the file, three steps) and
// the question of a file that is old. The owner gives these keys: the page shows, renames and removes them, never makes or replaces one.
// The file holds a private key: it exists only in `AmzState.configs`, in memory. The row that opens the window is devices.ts.

export const wgKey = (c: Pick<Ctx, "d">, id: string | null): WgKey | undefined => (id ? c.d.wireguard.find((x) => x.id === id) : undefined);

/** The name of a key: its label, else its platform's word, else "Device". */
export const wgName = (x: WgKey, t: Ctx["t"]) => x.label || platformWord(x.platform, t) || t.devGeneric;

/** The window of a key can be shown: it is asked for and the subscription works (the panel gives no file otherwise). */
export const wgHas = (c: Ctx): boolean => !!wgKey(c, c.s.amz.open) && c.d.user.status === "active";
export const wgStaleHas = (c: Ctx): boolean => !!wgKey(c, c.s.amz.stale);

const steps = (c: Ctx, x: WgKey, code: boolean): string[] => {
  const p = x.platform;
  if (isPhone(p) || p === "phone") return c.t.wgPhone(code);
  if (["windows", "macos", "linux", "computer"].includes(p)) return c.t.wgPc;
  return c.t.wgDevice(p === "router");
};

export function wgWindow(c: Ctx): Kid[] {
  const { d, s, a, t, support } = c;
  const x = wgKey(c, s.amz.open)!;
  const list = s.amz.configs[x.id];
  const close = () => a.amz.show(null);
  const win = (cls: string, ...body: Kid[]) => frame(c, { label: t.wgKey, title: t.wgKey, note: t.adSecret, cls: `wg${cls}`, focusTitle: true, close, body: h("div", { class: "a-b" }, ...body) });

  const failed = s.amz.error !== "" && s.amz.errorAt === x.id;
  if (failed || list?.length === 0) {
    const why = !failed ? t.noProfile : s.amz.error === "network" ? t.wgNet : t.err(s.amz.error, s.amz.retryMin);
    return win(
      "",
      h(
        "div",
        { class: "wg-err", role: "alert" },
        h("span", { class: "ic", "aria-hidden": "true" }, icon("warn")),
        h("p", { class: "t" }, t.wgFail),
        h("p", { class: "d" }, why),
        h("button", { class: "u-btn pri", type: "button", "data-k": "wg-retry", on: { click: () => a.amz.show(x.id) } }, icon("refresh"), t.dnsRetry),
      ),
    );
  }

  // while the file is on its way the window has every part in its place, so nothing jumps when it comes
  const i = Math.min(s.amz.node[x.id] ?? 0, (list?.length ?? 1) - 1);
  const cfg = list?.[i];
  const all = serversOf(d);
  // a path through an entry or the IPv6 one is a connection of its own, at an address that is not the server's
  const paths = (list ?? []).map((l) => ({ node_id: l.node_id, ipv6: l.ipv6, relay: l.via_node_id !== "", via: l.via_country }));
  const rows = (list ?? []).map((l, k) => {
    const srv = all.find((y) => y.id === l.node_id);
    const note = srv ? pathNote(paths[k]!, paths, s.lang) : null;
    return serverView(c, srv, { name: l.label || String(k + 1), cc: l.country_code, host: note ? "" : srv?.host, note });
  });
  const cur = rows[i];
  const servers = rows.length > 1 && serverPicker(t, { k: "wg-node", count: String(rows.length), rows, at: i, pick: (k) => a.amz.node(x.id, k) });
  if (servers) servers.append(h("p", { class: "u-hint" }, t.wgEach));

  const drawn = cfg ? qrCard(cfg.qr, t.wgQr, qrLogoSrc(d), { cls: "wg-q" }) : null;
  const code =
    drawn ??
    (cfg
      ? h("span", { class: "wg-q no" }, icon("file"), h("span", null, t.wgLong))
      : h("span", { class: "wg-q ld", role: "status", "aria-label": t.wgLoad }, icon("key")));

  const filename = cfg?.filename || "wireguard.conf";
  let timer = 0;
  const word = h("span", { "aria-live": "polite" }, t.wgFile);
  const dl: HTMLElement = h(
    "button",
    {
      class: "u-btn pri",
      type: "button",
      "data-k": "wg-dl",
      disabled: !cfg,
      on: {
        click: () => {
          if (!cfg) return;
          a.download(filename, cfg.conf);
          word.textContent = t.adFileDone;
          dl.classList.add("got");
          clearTimeout(timer);
          timer = window.setTimeout(() => {
            word.textContent = t.wgFile;
            dl.classList.remove("got");
          }, DONE_MS);
        },
      },
    },
    icon("file"),
    word,
  );

  const amnezia = keyAvailability(d) === "ok";
  return win(
    servers ? " got" : "",
    h(
      "div",
      { class: `a-rk wg-k${servers ? " many" : ""}` },
      servers,
      h(
        "div",
        { class: "wg-m" },
        h("div", { class: "wg-i" }, h("p", { class: "nm" }, h("bdi", null, wgName(x, t))), cur && keyHead({ cap: t.adSrvL, cur, cls: servers ? "only-w" : "" })),
        code,
        h("div", { class: "wg-d" }, dl, h("p", { class: "f" }, cfg ? filename : "\u00a0")),
      ),
    ),
    h("ol", { class: "wg-st" }, ...steps(c, x, !cfg || !!drawn).map((line, n) => h("li", null, h("span", { class: "a-n" }, String(n + 1)), h("span", null, line)))),
    h(
      "p",
      { class: "wg-no" },
      h("span", null, t.wgBlocked),
      amnezia
        ? h("button", { class: "a-lnk", type: "button", "data-k": "wg-awg", on: { click: () => a.amz.add(true, "key") } }, t.wgTryAwg(keyAppName(d, null)))
        : support && h("a", { class: "a-lnk", href: support, target: "_blank", rel: "noopener noreferrer", "data-k": "wg-write" }, t.wgWrite),
    ),
  );
}

export function wgStaleWindow(c: Ctx): Kid[] {
  const { s, a, t } = c;
  const x = wgKey(c, s.amz.stale)!;
  const busy = s.amz.busy === `renew:${x.id}`;
  const title = t.wgStaleT(wgName(x, t));
  return frame(c, {
    label: title,
    title,
    small: true,
    cls: "wg",
    close: () => a.amz.stale(null),
    body: h("div", { class: "a-b" }, h("p", { class: "a-lead" }, t.wgStaleD), s.amz.error !== "" && s.amz.errorAt === `renew:${x.id}` && errLine(s.amz.error === "network" ? t.wgNet : t.err(s.amz.error, s.amz.retryMin), "dlg-err")),
    foot: foot(
      h("button", { class: "u-btn", type: "button", "data-k": "dlg-no", on: { click: () => a.amz.stale(null) } }, t.dgLater),
      h("button", { class: "u-btn pri", type: "button", "data-k": "dlg-yes", "data-autofocus": "", disabled: busy, "aria-busy": busy ? "true" : false, on: { click: () => !busy && a.amz.renew(x.id) } }, busy ? spin() : icon("file"), busy ? t.awgBusy : t.wgGet),
    ),
  });
}
