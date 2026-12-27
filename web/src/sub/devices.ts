import "./sub-b.css";
import { h, type Kid } from "./dom";
import { icon, type IconName } from "./icons";
import { countryName, deviceAbout, fmtAgo, isShared, keyAppName, linkFull, otherDevices, platformWord, selfServe, ttOnly } from "./logic";
import type { Ctx, DevFilter } from "./state";
import { notifySection } from "./notify";
import { connectNeeded } from "./status";
import { ttNever, ttReady } from "./trusttunnel";
import { copyButton, gap } from "./ui";
import type { AwgDevice, Device, WgKey } from "./types";
import { wgName } from "./wireguard";

// The devices, as the board draws them: the card of the places (how many are taken, the bar, "Add a device" and the link), then
// the list, grouped by the kind of key (devicesSection). A row: a tile with the kind of device, the name, one quiet line (what the
// app said about itself, or what kind of key it is), when it last updated (a computer; a phone has it in the quiet line) and "more",
// which opens the window of that device (the key, rename, replace, remove: the page's windows, not this list). The devices of the
// link apps (each app that reports a device ID is a device of its own), the shared place of the apps that report none, the AmneziaVPN
// keys, the WireGuard keys the owner gave (a button that shows the key, and "more"), then the TrustTunnel and Telegram keys: the owner issues them, so there is nothing to rename or remove, and the button of the
// row says what it does: it opens the TrustTunnel key (trusttunnel.ts) or the tab of the proxies. A key that needs a new one says so on
// its row and has its own button. A subscription that is not active still lists the devices: they can be renamed and removed, no key is
// shown or issued. Blocked devices are not listed.

const whyOff = "why-off";

/** The tile of a row: the board's phone, laptop and computer; a router for a key of a device that is none of them. */
function devIcon(platform: string, key = false): IconName {
  if (platform === "ios" || platform === "android" || platform === "phone") return "ph";
  if (platform === "macos") return "laptop";
  if (platform === "windows" || platform === "linux" || platform === "computer") return "pc";
  if (platform === "router") return "router";
  return key ? "router" : "other";
}

/** When the device last updated (the board's .when): "in the network" with a green dot, or the time; a dim dot for one that never did. */
function when(c: Ctx, last: number, online: boolean, never: string, text: (w: string) => string): { text: string; node: Kid[] } {
  const { t, s } = c;
  if (online) return { text: t.online, node: [h("i", { class: "u-dot" }), t.online] };
  if (last) return { text: text(fmtAgo(last, s.lang)), node: [text(fmtAgo(last, s.lang))] };
  return { text: never, node: [h("i", { class: "u-dot off" }), never] };
}

type RowSpec = {
  id: string;
  ico: IconName;
  name: string;
  meta: string;
  /** What the device needs, in place of the quiet line. */
  mark?: string;
  when?: ReturnType<typeof when>;
  /** The id the "more" window is opened for (none: nothing to press). */
  more?: boolean;
  busy?: boolean;
  /** A key that needs a new one: the mark (with why, as its title) and, when the page may issue keys, the button. */
  stale?: false | "profile" | "dns" | "routes";
  /** The page may issue keys (self-service): the stale mark has its button. */
  serve?: boolean;
  error?: HTMLElement | null;
  /** The row is no device ("not connected" of the apps with no device ID under STRICT): a dash tile. */
  quiet?: boolean;
  /** What the row does, said on its button (`short` on a phone); a press anywhere on the row is that button. `pri`: the thing to do next. */
  act?: { k: string; label: string; short?: string; aria: string; dialog?: boolean; pri?: boolean; run: () => void };
  /** A key that cannot be shown now (the subscription is not active): a quiet row with nothing to press. */
  gone?: boolean;
};

/** The error of the last call made for a device (the window may be closed by then), under its row. */
function rowError(c: Ctx, id: string): HTMLElement | null {
  const am = c.s.amz;
  if (!am.error || ![id, `rename:${id}`, `renew:${id}`].includes(am.errorAt)) return null;
  return h("p", { class: "a-err u-dvx", role: "alert" }, icon("warn"), c.t.err(am.error, am.retryMin));
}

/** One row of the list (the board's .u-dv); the error of its last call goes under it. */
function row(c: Ctx, o: RowSpec): Kid[] {
  const { a, t } = c;
  const w = o.when;
  const tile = h("span", { class: "tl", "aria-hidden": "true" }, icon(o.ico, 18));
  const stale = o.stale
    ? h(
        "div",
        { class: "sk" },
        h("span", { class: "u-tag work", title: o.stale === "dns" ? t.staleDns : o.stale === "routes" ? t.staleRu : o.serve ? t.staleD : t.keysByAdmin }, t.awgStale),
        o.serve && h("button", { class: "u-btn pri", type: "button", "data-k": `amz-stale-${o.id}`, disabled: o.busy, "aria-busy": o.busy ? "true" : false, on: { click: () => a.amz.stale(o.id) } }, o.busy ? h("span", { class: "spin" }) : icon("refresh"), o.busy ? t.awgBusy : t.newKey),
      )
    : null;
  const more = o.more
    ? h(
        "button",
        { class: "u-ic", type: "button", "data-k": `amz-more-${o.id}`, disabled: o.busy, "aria-busy": o.busy ? "true" : false, "aria-haspopup": "dialog", "aria-label": t.dvMoreAria(o.name), on: { click: () => a.amz.menu(o.id) } },
        o.busy && !o.stale ? h("span", { class: "spin" }) : icon("dots"),
      )
    : null;
  const x = o.act;
  const two = !!x && o.more === true; // a button beside "more": the row is not that button
  const act = x
    ? h(
        "button",
        { class: `u-btn ${two ? "u-dvb" : "u-dva"}${x.pri ? " pri" : ""}`, type: "button", "data-k": x.k, disabled: two && o.busy, "aria-label": x.aria, "aria-haspopup": x.dialog ? "dialog" : false, on: { click: x.run } },
        ...(x.short ? [h("span", { class: "only-w" }, x.label), h("span", { class: "only-m" }, x.short)] : [x.label]),
      )
    : null;
  // a phone has the time in the quiet line; beside a button there is room for the time alone
  const line = o.mark ? [h("span", { class: "mk" }, o.mark)] : act && w ? [h("span", { class: "only-w" }, o.meta), h("span", { class: "only-m" }, w.text)] : [o.meta, w && h("span", { class: "only-m" }, `${o.meta ? " · " : ""}${w.text}`)];
  return [
    h(
      "div",
      { class: `u-dv${o.stale ? " stale" : ""}${o.quiet ? " quiet" : ""}${two ? " two" : act ? " act" : ""}${o.gone ? " gone" : ""}`, id: `amz-row-${o.id}` },
      tile,
      h("div", { class: "b2" }, h("span", { class: "nm" }, h("bdi", null, o.name)), h("span", { class: "mt" }, ...line)),
      w && h("span", { class: "when only-w" }, ...w.node),
      stale,
      ...(two ? [act, more] : [more ?? act ?? h("span", { class: "u-dvs", "aria-hidden": "true" })]),
    ),
    o.error ?? null,
  ];
}

// ---- the rows ----

/** The Telegram proxy key: whether Telegram uses it, and the way to its links, which have a tab of their own. */
function telegramRow(c: Ctx, x: Device): Kid[] {
  const { d, t, a } = c;
  const run = () => {
    a.tab("telegram");
    // the row is gone with its tab: the keyboard goes to the tab that is open now
    document.querySelector<HTMLElement>('[data-k="tab-telegram"]')?.focus();
  };
  return row(c, {
    id: x.id,
    ico: "send",
    name: t.telegramT,
    meta: t.dvByOwner,
    when: when(c, x.last_seen_unix, x.online, t.tgNever, t.tgSeen),
    act: d.user.status === "active" && d.access.telegram ? { k: "tg-go", label: t.tgGo, aria: t.tgGoAria, run } : undefined,
  });
}

/**
 * The TrustTunnel key: the button that opens it (trusttunnel.ts), the first thing to do for a person who never connected. A key with no
 * link yet says so and opens what to do meanwhile; one that is not even issued (`x` is null) is the same row; one that will never have
 * a link says that. For a person who has nothing else the main button is in the card at the top. A subscription that ended
 * or is off keeps the key and shows nothing of it; used-up traffic comes back by itself, so nothing is said of a renewal there.
 */
function trustTunnelRow(c: Ctx, x: Device | null): Kid[] {
  const { d, t, a } = c;
  const status = d.user.status;
  const base = { id: x?.id ?? "tt", ico: "tunnel" as const, name: t.ttKey };
  if (status === "expired" || status === "disabled") return row(c, { ...base, meta: status === "disabled" ? t.ttKeptOff : t.ttKept, gone: true });
  const seen = when(c, x?.last_seen_unix ?? 0, x?.online ?? false, t.tgNever, t.tgSeen);
  if (status !== "active" || !d.trust_tunnel) return row(c, { ...base, meta: t.dvByOwner, when: seen, gone: status !== "active" });
  const ready = ttReady(d);
  const none = ttNever(d) ? t.ttAllT : t.ttSoon;
  return row(c, {
    ...base,
    meta: t.dvByOwner,
    when: ready ? seen : { text: none, node: [none] },
    act: {
      k: "tt-show",
      dialog: true,
      ...(ready ? { label: t.showKey, short: t.showShort, aria: t.ttShowAria, pri: !ttOnly(d) && !x?.last_seen_unix && !x?.online } : { label: t.ckMore, aria: `${t.ckMore}: ${t.ttKey}` }),
      run: () => a.tt({ open: true, qr: false }),
    },
  });
}

/**
 * A device of an app that reports its ID: the name, what the app said about itself ("iOS 18.1 · Happ 3.4.2"), when it last
 * updated; rename and remove are in the window "more" opens.
 */
function linkRow(c: Ctx, x: Device): Kid[] {
  const { s, t } = c;
  const am = s.amz;
  const word = platformWord(x.platform, t);
  const name = x.model || word || t.devGeneric;
  return row(c, {
    id: x.id,
    ico: devIcon(x.platform),
    name,
    meta: deviceAbout(x) || (word && word !== name ? word : ""),
    when: when(c, x.last_seen_unix, x.online, t.linkNever, t.fetchedOne),
    more: x.can_remove || x.can_rename,
    busy: am.busy === x.id || am.busy === `rename:${x.id}`,
    error: rowError(c, x.id),
  });
}

/**
 * The place the apps without a device ID share (Hiddify, v2rayNG: the server cannot tell them apart): they share one place, or
 * (STRICT, a quiet row that is no device) they do not connect. Before any app took the link it is the link's own row, "not
 * connected yet".
 */
function sharedRow(c: Ctx, x: Device | null, strict: boolean): Kid[] {
  const { t } = c;
  const first = !x && !strict;
  const app = x && !strict ? deviceAbout(x) : "";
  const meta = strict ? t.strictNote : x ? [t.sharedNote, app && t.lastApp(app)].filter(Boolean).join(" · ") : "";
  return row(c, {
    id: x?.id ?? "link",
    ico: "link",
    name: first ? t.linkApps : t.sharedT,
    meta,
    when: strict ? undefined : when(c, x?.last_seen_unix ?? 0, x?.online ?? false, t.linkNever, t.fetched),
    quiet: strict && !x,
  });
}

/** The countries of a key's profile, when they are few enough for one line. */
function countriesOf(c: Ctx, x: AwgDevice): string {
  const list = c.d.amnezia?.profiles.find((p) => p.id === x.profile_id)?.countries ?? [];
  return list.length > 0 && list.length <= 2 ? list.map((cc) => countryName(cc, c.s.lang) || cc).join(", ") : "";
}

function keyRow(c: Ctx, x: AwgDevice, serve: boolean): Kid[] {
  const { d, s, t } = c;
  const am = s.amz;
  const inactive = d.user.status !== "active";
  const word = platformWord(x.platform, t);
  const name = x.label || word || t.devGeneric;
  const tail = countriesOf(c, x);
  const busy = am.busy === x.id || am.busy === `rename:${x.id}` || am.busy === `renew:${x.id}`;
  return row(c, {
    id: x.id,
    ico: devIcon(x.platform, true),
    name,
    meta: t.keyMeta(keyAppName(d, x.platform as never), tail) + (x.route === "ru-direct" ? ` · ${t.adRuTag}` : ""),
    when: when(c, x.last_handshake_unix, x.online, t.awgNever, t.awgHandshake),
    more: serve,
    busy,
    stale: x.stale && !inactive && x.stale_reason,
    serve,
    error: rowError(c, x.id),
  });
}

/** A plain WireGuard key: the button that shows it, or the one that gives its new file; a subscription that is not active keeps the key and shows nothing of it. */
function wgRow(c: Ctx, x: WgKey): Kid[] {
  const { d, s, t, a } = c;
  const am = s.amz;
  const name = wgName(x, t);
  const serve = d.devices_endpoint !== "";
  const base = { id: x.id, ico: devIcon(x.platform), name, more: serve, busy: [x.id, `rename:${x.id}`, `renew:${x.id}`].includes(am.busy), error: rowError(c, x.id) };
  const status = d.user.status;
  // used-up traffic comes back by itself: nothing is said of a renewal there
  if (status !== "active") return row(c, { ...base, meta: status === "expired" ? t.ttKept : status === "disabled" ? t.ttKeptOff : "WireGuard", gone: true });
  return row(c, {
    ...base,
    meta: "WireGuard",
    mark: x.stale ? t.wgStale : undefined,
    when: when(c, x.last_handshake_unix, x.online, t.awgNever, t.awgHandshake),
    act: !serve
      ? undefined
      : x.stale
        ? { k: `wg-show-${x.id}`, label: t.wgGet, short: t.wgGetShort, aria: `${t.wgGet}: ${name}`, dialog: true, pri: true, run: () => a.amz.stale(x.id) }
        : { k: `wg-show-${x.id}`, label: t.showKey, short: t.showShort, aria: `${t.showKey}: ${name}`, dialog: true, run: () => a.amz.show(x.id) },
  });
}

/** The card of the places: how many are taken (the figure, the bar), then "Add a device" and the link to copy. */
function places(c: Ctx): HTMLElement {
  const { d, a, t } = c;
  const u = d.user;
  const inactive = u.status !== "active";
  const limit = u.device_limit;
  const free = Math.max(0, limit - u.devices_used);
  const full = limit > 0 && u.devices_used >= limit;
  const left = (wide: boolean) => (limit > 0 ? t.dvTail(wide, free > 0 ? t.devFree(free) : t.devNoFree) : t.dvUnl);
  // every place taken and a new app on the link would be refused: how to free one, calmly (TRACK refuses nobody: nothing)
  const refused = !inactive && linkFull(d);
  const canAdd = connectNeeded(d);
  const copyAble = !inactive && d.access.happ && d.subscription_url !== "";
  const copy = (cls: string, label: string, done: string, key: string) => copyButton(a, { text: d.subscription_url, label, done, toast: t.copied, cls: `u-btn ${cls}`, key, after: a.mark });
  return h(
    "section",
    { class: "u-card u-dvh", "aria-label": t.dvSlotsAria, "aria-describedby": inactive ? whyOff : refused ? "dev-full" : false },
    h(
      "div",
      { class: "tx" },
      h("p", { class: "u-fig" }, t.devUsed(u.devices_used, limit), ...(limit > 0 ? [h("span", { class: "only-w" }, left(true)), h("span", { class: "only-m" }, left(false))] : [h("span", null, left(true))])),
      limit > 0 && h("div", { class: "u-prog", role: "img", "aria-label": t.slotsAria(u.devices_used, limit) }, h("i", { class: full ? "full" : "", style: { width: `${Math.min(100, Math.round((u.devices_used / limit) * 1000) / 10)}%` } })),
      inactive && h("p", { class: "u-hint", id: whyOff }, u.status === "disabled" ? t.devOffDisabled : t.devOff),
      refused && h("p", { class: "u-hint", id: "dev-full" }, h("b", null, t.fullT), gap(t.fullT), t.linkFullD),
    ),
    (canAdd || copyAble) &&
      h(
        "div",
        { class: "u-acts" },
        canAdd && h("button", { class: "u-btn pri", type: "button", "data-k": "dev-add", disabled: inactive, "aria-describedby": inactive ? whyOff : false, on: { click: () => a.amz.add(true) } }, icon("plus"), t.awgAdd),
        copyAble && copy("only-w", t.copyLink, t.copied, "dev-link-copy"),
        copyAble && copy("only-m", t.linkShort, t.copiedShort, "dev-link-copy-m"),
      ),
  );
}

/** One kind of device, as the list groups them: its name, the word of its chip, a line of what it is, how many devices it has (a row may be none), its rows. */
type Group = { id: Exclude<DevFilter, "all">; title: string; chip: string; about: string; n: number; rows: Kid[][] };

/**
 * The devices: the card of the places and the list, grouped by the kind of key (the apps on the link, the AmneziaVPN keys, the
 * WireGuard keys, the TrustTunnel key, the Telegram proxy, which takes no place). The chips over the list show one kind; they are there when the person
 * has more than one. A long group folds to three rows.
 */
export function devicesSection(c: Ctx): Kid[] {
  const { d, s, a, t } = c;
  const am = d.amnezia;
  const inactive = d.user.status !== "active";
  const keys = am && (d.access.amnezia || inactive) ? am : null;
  const serve = selfServe(d);
  const others = otherDevices(d);
  const shared = others.find(isShared) ?? null;
  const strict = d.link_device_limit === "strict";
  const of = (kind: Device["kind"]) => others.filter((x) => x.kind === kind);
  // the devices of the link: the one in use first, so a short list never hides it; then the shared place, or STRICT's row
  const link = of("link").sort((x, y) => Number(y.online) - Number(x.online) || y.last_seen_unix - x.last_seen_unix);
  const linkRows = link.map((x) => linkRow(c, x));
  if (shared || (d.access.happ && (strict || link.length === 0))) linkRows.push(sharedRow(c, shared, strict));
  // the keys, a short list must not hide the ones that matter: first the ones that need a new key, then the ones in use; the ones of a
  // person the app was turned off for are only in the list of the devices, and still take their places
  const own = [...(keys?.devices ?? [])].sort((x, y) => Number(y.stale) - Number(x.stale) || Number(y.online) - Number(x.online) || y.last_handshake_unix - x.last_handshake_unix);
  const keyRows = [...own.map((x) => keyRow(c, x, serve)), ...of("key").map((x) => linkRow(c, x))];
  // the TrustTunnel key that is on and not issued yet has its row too: there is no other place that says it is on its way
  const tt = of("trusttunnel");
  const ttRows = tt.length === 0 && d.trust_tunnel && !inactive ? [trustTunnelRow(c, null)] : tt.map((x) => trustTunnelRow(c, x));
  const wg = [...d.wireguard].sort((x, y) => Number(y.stale) - Number(x.stale) || Number(y.online) - Number(x.online) || y.last_handshake_unix - x.last_handshake_unix);
  const app = keyAppName(d, null);
  const groups = (
    [
      { id: "link", title: t.linkApps, chip: t.dvLinkChip, about: t.dvLinkD, n: link.length + (shared ? 1 : 0), rows: linkRows },
      { id: "key", title: t.dvKeysT(app), chip: app, about: t.dvKeysD, n: keyRows.length, rows: keyRows },
      { id: "wg", title: "WireGuard", chip: "WireGuard", about: t.dvKeysD, n: wg.length, rows: wg.map((x) => wgRow(c, x)) },
      { id: "tt", title: t.tabTrustTunnel, chip: t.tabTrustTunnel, about: t.dvTtD, n: tt.length, rows: ttRows },
      { id: "tg", title: t.telegramT, chip: t.tabTelegramShort, about: t.dvTgD, n: of("telegram").length, rows: of("telegram").map((x) => telegramRow(c, x)) },
    ] satisfies Group[]
  ).filter((g) => g.rows.length > 0);
  // the panel does not count a device that was idle for long, and does not say which one it is: then the groups name no places, or they would not add up to the figure above
  const exact = groups.reduce((n, g) => (g.id === "tg" ? n : n + g.n), 0) === d.user.devices_used;
  const notify = notifySection(c);
  if (inactive && groups.length === 0) return notify ? [notify] : [];
  // the chip of a kind the person has no more is the chip "All"
  const on = groups.some((g) => g.id === s.devicesFilter) ? s.devicesFilter : "all";
  const chip = (id: DevFilter, label: string, n: number | null) =>
    h("button", { type: "button", "aria-pressed": on === id, "data-k": `dev-f-${id}`, on: { click: () => a.devicesFilter(id) } }, label, h("span", { class: "n" }, n === null ? "" : String(n)));
  const group = (g: Group) => {
    const takes = g.id === "tg" ? t.dvNoSeat : exact && g.n > 0 ? t.dvSeats(g.n) : "";
    // a long list folds to three rows, so the page stays short; a kind shown alone is shown whole
    const fold = on === "all" && g.rows.length > 3;
    const open = s.devicesOpen.includes(g.id);
    const rows = fold && !open ? g.rows.slice(0, 3) : g.rows;
    return h(
      "div",
      { class: "u-dvg", role: "group", "aria-label": g.title },
      h("div", { class: "u-dvgh" }, h("h3", null, h("bdi", null, g.title)), h("span", { class: "gd" }, g.about), takes && h("span", { class: "gp" }, takes)),
      ...rows.flat(),
      fold &&
        h(
          "div",
          { class: "u-more" },
          h("button", { class: "u-btn quiet", type: "button", "data-k": `dev-fold-${g.id}`, "aria-expanded": open, on: { click: () => a.devicesOpen(g.id, !open) } }, open ? t.lessDevices : t.moreDevices(g.rows.length - 3), icon("chev")),
        ),
    );
  };
  return [
    places(c),
    h(
      "section",
      { class: "u-card u-dvl", "aria-label": t.devicesAria },
      groups.length > 1 && h("div", { class: "u-dvf", role: "group", "aria-label": t.dvFilterAria }, chip("all", t.dvAll, null), ...groups.map((g) => chip(g.id, g.chip, g.n))),
      ...groups.filter((g) => on === "all" || g.id === on).map(group),
      groups.length === 0 && h("p", { class: "u-empty" }, t.devNone),
    ),
    notify,
  ];
}
