// @vitest-environment jsdom
import { describe, expect, it } from "vitest";
import { amzActions, type Api } from "./amz-actions";
import { dialogOpen, dialogView } from "./dialogs";
import { devPage, sampleQr } from "./dev-data";
import { devLockScene, devScene } from "./dev-scene";
import { dnsActions } from "./dns-actions";
import { dict } from "./i18n";
import { awgConfig, awgDevice, asPlatform, mainProfile, normalize, safeUrl } from "./logic";
import { lockView, type LockState } from "./lock";
import { newAmzState, newDnsState, newTgState, newTtState, type Actions, type Ctx, type State, type Tab } from "./state";
import { actions, plain, text } from "./test-kit";
import { annKey, openTab, view } from "./view";

// The scenes: every state of the page and every window opens on a page of its own, by the parameters of the URL (dev-scene.ts), on
// the real parts. This is the list of those pages. `w` is the width of the window to look at it in (1280 a computer, 390 a phone);
// `tab` the tab that is open (the first when not said), `stage` the window that is open (null: none), `has` / `lacks` pieces of the page,
// `in` / `notIn` pieces of the window.

type Scene = { name: string; q: string; w: 1280 | 820 | 390; tab?: Tab; stage?: string | null; has?: string[]; lacks?: string[]; in?: string[]; notIn?: string[] };
const S = (name: string, q: string, w: 1280 | 820 | 390, o: Partial<Scene> = {}): Scene => ({ name, q, w, ...o });

export const scenes: Scene[] = [
  // ---- the states of the subscription ----
  S("active", "case=return", 1280, { has: [".u-tabs", ".u-hero-c", ".u-qr"], lacks: [".u-alert", ".u-ann"] }),
  S("active, a phone", "case=return", 390, { has: [".u-tabs", ".u-hero-c.only-m"] }),
  S("first visit", "case=first", 1280, { has: [".u-alert", ".u-ann"] }),
  S("first visit, a phone", "case=first", 390, { has: [".u-alert"] }),
  S("ends soon", "case=soon", 1280, { has: [".u-alert.warn", ".u-hero .u-dot.warn"] }),
  S("ends soon, a phone", "case=soon", 390, { has: [".u-alert.warn"] }),
  S("traffic used up, with the day it resets", "case=quota", 1280, { has: [".u-hero.solo", ".u-alert.warn"], lacks: [".u-tabs", ".u-qr", ".u-ann"] }),
  S("traffic used up, no reset", "case=quota-plain", 1280, { has: [".u-hero.solo", ".u-alert.warn"], lacks: [".u-tabs"] }),
  S("traffic used up, a phone", "case=quota", 390, { has: [".u-hero.solo"] }),
  S("ended", "case=expired", 1280, { has: [".u-hero.solo", ".u-alert", ".u-hero .u-dot.off"], lacks: [".u-tabs", ".u-ask"] }),
  S("ended, no support", "case=expired-plain", 1280, { has: [".u-alert"], lacks: [".u-alert a", ".u-ask"] }),
  S("ended, a phone", "case=expired", 390, { has: [".u-hero.solo"] }),
  S("turned off", "case=disabled", 1280, { has: [".u-hero.solo", ".u-alert"], lacks: [".u-tabs"] }),
  S("turned off, a phone", "case=disabled", 390, { has: [".u-hero.solo"] }),
  S("no end, no limit, no support, no QR", "case=plain", 1280, { lacks: [".u-qr", ".u-ask", ".u-ann", "header a"] }),
  // ---- the announcement, the support, the QR code ----
  S("announcement", "case=first", 1280, { has: [".u-ann"] }),
  S("announcement, a phone", "case=first", 390, { has: [".u-ann"] }),
  S("no announcement", "case=return", 1280, { lacks: [".u-ann"] }),
  S("long announcement, a long name", "case=long", 1280, { has: [".u-ann .u-ic"] }),
  S("long announcement, a phone", "case=long", 390, { has: [".u-ann"] }),
  S("no support link", "case=nosupport", 1280, { lacks: [".u-ask", "header a"] }),
  // the owner's feed and the checks of the servers (feed.ts, checks.ts)
  S("feed: announcements, news, questions", "case=feed", 1280, { has: [".u-ann", ".u-row2 .u-nw.pin", ".u-faq .u-q"], lacks: [".u-ck", ".u-need"] }),
  S("checks: the table, the picker", "case=checks", 1280, { has: [".u-ck", ".u-need", ".u-sw .u-ckt"], lacks: [".u-sx"] }),
  S("checks: a row unfolded", "case=checks&open=nod_fra", 1280, { has: [".u-sw.open .u-sx", ".u-sx .u-sv"] }),
  S("checks: a row unfolded, a phone", "case=checks&open=nod_ams", 390, { has: [".u-sw.open .u-sx", ".u-sr.only-m"] }),
  S("checks: a picker choice", "case=checks&need=youtube", 1280, { has: [".u-sw.dim", ".u-nc [aria-pressed=true]"] }),
  S("checks: no feed", "case=checks-only", 1280, { has: [".u-ck"], lacks: [".u-row2", ".u-faq"] }),
  S("nothing to show: the owner's one text stays", "case=feed-empty", 1280, { has: [".u-ann"], lacks: [".u-row2", ".u-faq"] }),
  S("no QR code", "case=noqr", 1280, { has: [".u-hero-c"], lacks: [".u-qr"] }),
  // ---- the ways: the keys alone, the apps alone, both ----
  S("keys only", "case=keys-only", 1280, { has: [".u-tabs"] }),
  S("apps only", "case=happ&tab=devices", 1280, { tab: "devices" }),
  S("both ways", "case=both&tab=devices", 1280, { tab: "devices" }),
  // ---- the places of the devices ----
  S("0 of 20 devices", "case=dev-0&tab=devices", 1280, { tab: "devices" }),
  S("3 of 20 devices", "case=dev-3&tab=devices", 1280, { tab: "devices" }),
  S("16 of 20 devices, folded", "case=dev-16&tab=devices", 1280, { tab: "devices", has: [".u-more"] }),
  S("16 of 20 devices, unfolded", "case=dev-16&tab=devices&more=1", 1280, { tab: "devices" }),
  S("16 of 20 devices, a phone", "case=dev-16&tab=devices", 390, { tab: "devices" }),
  S("20 of 20 devices", "case=dev-20&tab=devices", 1280, { tab: "devices" }),
  S("devices, no limit", "case=dev-nolimit&tab=devices", 1280, { tab: "devices" }),
  // ---- the servers ----
  S("2 servers", "case=servers-2", 1280, { has: [".u-tbl"] }),
  S("11 servers", "case=servers-11", 1280, { has: [".u-tbl"] }),
  S("11 servers, a phone", "case=servers-11", 390, { has: [".u-tbl"] }),
  S("30 servers", "case=servers-30", 1280, { has: [".u-tbl"] }),
  S("30 servers, a phone", "case=servers-30", 390, { has: [".u-tbl"] }),
  // ---- the other tabs ----
  S("Telegram proxies", "case=telegram&tab=telegram", 1280, { tab: "telegram" }),
  S("Telegram proxies, the second one", "case=telegram&tab=telegram&proxy=2", 1280, { tab: "telegram" }),
  S("Telegram proxies, a phone", "case=telegram&tab=telegram", 390, { tab: "telegram" }),
  S("Telegram proxies, none yet", "case=telegram-soon&tab=telegram", 1280, { tab: "telegram" }),
  // ---- the TrustTunnel key: its row, its window ----
  S("TrustTunnel, the row", "case=trusttunnel&tab=devices", 1280, { tab: "devices", has: [".u-dv.act [data-k=tt-show]"] }),
  S("TrustTunnel, the row of a key never used", "case=trusttunnel-one&tab=devices", 1280, { tab: "devices", has: ["[data-k=tt-show].pri"] }),
  S("TrustTunnel, the row with no links yet", "case=trusttunnel-soon&tab=devices", 390, { tab: "devices", has: ["[data-k=tt-show]:not(.pri)"] }),
  S("TrustTunnel, the row of a subscription that is off", "case=trusttunnel-disabled", 1280, { has: [".u-dv.gone"], lacks: [".u-tabs", "[data-k=tt-show]"] }),
  S("TrustTunnel, the key", "case=tt-names&tab=devices&tt=0", 1280, { tab: "devices", stage: "tt", in: [".a-dlg.tt.got", ".a-ri .dom.no", "[data-k=tt-open]"] }),
  S("TrustTunnel, the key, a phone", "case=tt-names&tab=devices&tt=0", 390, { tab: "devices", stage: "tt", in: [".a-rcur", "details.t-qr:not([open])"] }),
  S("TrustTunnel, the key, a phone, the code unfolded", "case=tt-names&tab=devices&tt=1&ttqr=1", 390, { tab: "devices", stage: "tt", in: ["details.t-qr[open] .u-qr"] }),
  S("TrustTunnel, the key, a server with no link", "case=tt-names&tab=devices&tt=2", 1280, { tab: "devices", stage: "tt", in: [".t-no"], notIn: [".u-qr", "[data-k=tt-open]"] }),
  S("TrustTunnel, the key, the twins", "case=tt-twins&tab=devices&tt=1", 1280, { tab: "devices", stage: "tt", in: [".a-ri .u-tag.ru", ".a-kq .u-tag"] }),
  S("TrustTunnel, the key, the names not shown", "case=tt-off&tab=devices&tt=0", 1280, { tab: "devices", stage: "tt", notIn: [".dom:not(.no)"] }),
  S("TrustTunnel, the key, one server", "case=trusttunnel-one&tab=devices&tt=0", 1280, { tab: "devices", stage: "tt", in: [".a-rk.solo .u-qr"], notIn: [".a-rl"] }),
  S("TrustTunnel, the key, no links yet", "case=trusttunnel-soon&tab=devices&tt=0", 1280, { tab: "devices", stage: "tt", in: [".a-dlg.sm .t-none"], notIn: [".t-key"] }),
  // five servers of Germany with no place: the table, the Telegram proxies and TrustTunnel tell them apart by the same numbers (DE-1 ... DE-5)
  S("twins: the table", "case=twins", 1280, { has: [".u-tbl .u-name .id"] }),
  S("twins: TrustTunnel", "case=twins&tab=devices&tt=0", 1280, { tab: "devices", stage: "tt", in: [".a-ri .id"] }),
  S("twins: Telegram proxies", "case=twins&tab=telegram", 1280, { tab: "telegram", has: [".u-tg .u-pick .id"] }),
  // ---- the devices by the kind of key, the node names ----
  S("every kind of device", "case=dev-kinds&tab=devices", 1280, { tab: "devices", has: [".u-dvf", ".u-dvg .u-dvgh", ".u-more"] }),
  S("every kind of device, a phone", "case=dev-kinds&tab=devices", 390, { tab: "devices", has: [".u-dvf"] }),
  S("one kind of device", "case=dev-kinds&tab=devices&kind=tg", 1280, { tab: "devices", has: ["[data-k=dev-f-tg][aria-pressed=true]"] }),
  S("node names: the table", "case=node-names", 1280, { has: [".u-tbl .u-name .dom"] }),
  S("node names: the table, a phone", "case=node-names", 390, { has: [".u-tbl .u-name .dom"] }),
  S("node names: the servers of a key", "case=node-names&sheet=key&list=1&as=windows", 1280, { stage: "key", in: [".a-srv .dom"] }),
  S("node names: the key just made", "case=node-names&sheet=made&as=windows", 1280, { stage: "ready:dev_new:created", in: [".a-rk.solo .a-kq .dom"] }),
  S("node names: the key just made, a phone", "case=node-names&sheet=made&as=android", 390, { stage: "ready:dev_new:created", in: [".a-kq .dom"] }),
  S("a tab this person has not got is the servers", "case=return&tab=telegram", 1280, { tab: "servers" }),
  // ---- the window "New device", step by step ----
  S("new device, the way", "case=both&sheet=pick&as=windows", 1280, { stage: "way" }),
  S("new device, the way, a phone", "case=both&sheet=pick&as=ios", 390, { stage: "way" }),
  S("new device, the app", "case=both&sheet=link&as=windows", 1280, { stage: "app" }),
  S("new device, the app, a phone", "case=both&sheet=link&as=ios", 390, { stage: "app" }),
  S("new device, connecting", "case=both&sheet=conn&as=windows", 1280, { stage: "conn" }),
  S("new device, connecting, a phone", "case=both&sheet=conn&as=android", 390, { stage: "conn" }),
  S("new device, the key form", "case=both&sheet=key&as=windows", 1280, { stage: "key" }),
  S("new device, the key form, a phone", "case=both&sheet=key&as=ios", 390, { stage: "key" }),
  S("key form, one profile", "case=key-one&sheet=key&as=windows", 1280, { stage: "key", in: [".a-vone", ".a-sets.solo"], notIn: [".a-vers", ".a-srv"] }),
  S("key form, one profile, servers unfolded", "case=key-one&sheet=key&as=windows&list=1", 1280, { stage: "key", in: [".a-srv li"] }),
  S("key form, one profile, a phone", "case=key-one&sheet=key&as=ios", 390, { stage: "key", in: [".a-vone", ".a-sets.solo"] }),
  S("key form, a key of each version", "case=key-pair&sheet=key&as=windows", 1280, { stage: "key", in: [".a-vers", ".a-sets.solo"] }),
  S("key form, a key of each version, a phone", "case=key-pair&sheet=key&as=ios", 390, { stage: "key", in: [".a-vers", ".a-sets.solo"] }),
  S("key form, several keys of a version", "case=key-many&sheet=key&as=windows", 1280, { stage: "key", in: [".a-vers", ".a-sets:not(.solo) .a-set"], notIn: [".a-srv"] }),
  S("key form, several keys of a version, a tablet", "case=key-many&sheet=key&as=windows", 820, { stage: "key", in: [".a-vers", ".a-sets:not(.solo) .a-set"] }),
  S("key form, several keys of a version, a phone", "case=key-many&sheet=key&as=ios", 390, { stage: "key", in: [".a-vers", ".a-sets:not(.solo) .a-set"] }),
  S("key form, ten servers unfolded", "case=key-many&sheet=key&as=windows&list=1", 1280, { stage: "key", in: [".a-srv li"] }),
  S("key form, ten servers unfolded, a phone", "case=key-many&sheet=key&as=ios&list=1", 390, { stage: "key", in: [".a-srv li"] }),
  S("key form, the old version with the spare exit", "case=key-many&sheet=key&as=windows&profile=p20w&list=1", 1280, { stage: "key", in: [".a-set.on .u-tag.warp", ".a-srv li"] }),
  S("new device, no place left (the link refuses)", "case=dev-20&sheet=pick&as=windows", 1280, { stage: "full" }),
  S("new device, no place left (said by the panel)", "case=return&sheet=full&as=windows", 1280, { stage: "full" }),
  S("new device, no place left, a phone", "case=dev-20&sheet=pick&as=ios", 390, { stage: "full" }),
  // ---- the key, in each of its kinds ----
  S("the key just made, on a phone", "case=both&sheet=made&as=ios", 390, { stage: "ready:dev_new:created", in: [".a-acts3 .a-act", ".a-kq .u-qr"] }),
  S("the key just made, on a computer", "case=both&sheet=made&as=windows", 1280, { stage: "ready:dev_new:created", in: [".a-acts3 .a-act", ".a-kq .u-qr"] }),
  S("the key just made, several keys of a version (the dev server gives a config for each server)", "case=key-many&sheet=made&as=windows", 1280, { stage: "ready:dev_new:created" }),
  S("the key of a device, a phone", "case=amnezia&key=d3&as=android", 390, { stage: "ready:d3:shown" }),
  S("the key of a device, a computer", "case=amnezia&key=d3&as=windows", 1280, { stage: "ready:d3:shown" }),
  S("the key of a device, the second server", "case=amnezia&key=d3&country=1&as=windows", 1280, { stage: "ready:d3:shown" }),
  S("the new key of a stale device", "case=stale&renew=d3&as=android", 390, { stage: "ready:d3:renew" }),
  S("the new key of a stale device, a computer", "case=stale&renew=d3&as=windows", 1280, { stage: "ready:d3:renew" }),
  // ---- the small windows of a device ----
  S("the menu of a key", "case=amnezia&menu=d3", 1280, { stage: "menu:d3", tab: "servers" }),
  S("the menu of a key, a phone", "case=amnezia&menu=d3&tab=devices", 390, { stage: "menu:d3", tab: "devices" }),
  S("the menu of an app's device", "case=hwid-full&menu=l1&tab=devices", 1280, { stage: "menu:l1", tab: "devices" }),
  S("the menu of an app's device, a phone", "case=hwid-full&menu=l1&tab=devices", 390, { stage: "menu:l1", tab: "devices" }),
  S("the name of a key", "case=amnezia&rename=d3&tab=devices", 1280, { stage: "rename:d3", tab: "devices" }),
  S("the name of an app's device, a phone", "case=hwid-full&rename=l1&tab=devices", 390, { stage: "rename:l1", tab: "devices" }),
  S("remove a key", "case=amnezia&ask=remove:d3&tab=devices", 1280, { stage: "confirm:remove:d3", tab: "devices" }),
  S("remove an app's device, a phone", "case=hwid-full&ask=remove:l1&tab=devices", 390, { stage: "confirm:remove:l1", tab: "devices" }),
  S("replace a key", "case=amnezia&ask=rotate:d3&tab=devices", 1280, { stage: "confirm:rotate:d3", tab: "devices" }),
  S("replace a key, a phone", "case=amnezia&ask=rotate:d3&tab=devices", 390, { stage: "confirm:rotate:d3", tab: "devices" }),
  S("a new key is needed", "case=stale&stale=d3&tab=devices", 1280, { stage: "stale:d3", tab: "devices" }),
  S("a new key is needed, a phone", "case=stale&stale=d3&tab=devices", 390, { stage: "stale:d3", tab: "devices" }),
  // ---- the plain WireGuard keys ----
  S("WireGuard keys in the list", "case=wireguard&tab=devices", 1280, { tab: "devices", has: ["#amz-row-w1.two .u-dvb", "#amz-row-w3 .mk"] }),
  S("WireGuard keys in the list, a phone", "case=wireguard&tab=devices&kind=wg", 390, { tab: "devices", has: ["#amz-row-w4"] }),
  S("WireGuard is all the person has", "case=wireguard-only&tab=devices", 1280, { tab: "devices", has: ["#amz-row-w1 .u-dvb"] }),
  S("WireGuard keys, the subscription ended", "case=wireguard-off", 390, { has: ["#amz-row-w1.gone"], lacks: [".u-dvb"] }),
  S("a WireGuard key with two servers", "case=wireguard&key=w1&tab=devices", 1280, { stage: "wg:w1", tab: "devices", in: [".wg-m"] }),
  S("a WireGuard key with one server, a phone", "case=wireguard&key=w4&tab=devices", 390, { stage: "wg:w4", tab: "devices", in: [".wg-m"] }),
  S("a WireGuard key too long for a code", "case=wireguard&key=w2&tab=devices", 1280, { stage: "wg:w2", tab: "devices" }),
  S("the file of a WireGuard key is old", "case=wireguard&stale=w3&tab=devices", 1280, { stage: "stale:w3", tab: "devices" }),
  S("the menu of a WireGuard key", "case=wireguard&menu=w1&tab=devices", 1280, { stage: "menu:w1", tab: "devices", notIn: ['[data-k="dlg-m-rot"]'] }),
  S("remove a WireGuard key", "case=wireguard&ask=remove:w1&tab=devices", 390, { stage: "confirm:remove:w1", tab: "devices" }),
  // ---- DNS ----
  S("DNS of a server", "case=dns-both&dns=de1&dnsall=0", 1280, { stage: "dns:pick" }),
  S("DNS of all servers", "case=dns-both&dns=de1&dnsall=1", 1280, { stage: "dns:pick" }),
  S("DNS of all servers, a phone", "case=dns-both&dns=de1&dnsall=1", 390, { stage: "dns:pick" }),
  S("DNS of the link apps", "case=dns-both&dns=link", 1280, { stage: "dns:pick" }),
  S("DNS of the link apps, a person with no keys", "case=dns-link&dns=link", 1280, { stage: "dns:pick" }),
  S("DNS of a server, a phone", "case=dns-both&dns=nl1&dnsall=0", 390, { stage: "dns:pick" }),
  S("DNS changed, with the keys to get again", "case=stale-dns&dns=nod_fra&dnsall=0&dnsdone=1", 1280, { stage: "dns:done", in: ['[data-k="dlg-get-d3"]'] }),
  S("DNS changed, with the keys to get again, a phone", "case=stale-dns&dns=nod_fra&dnsall=0&dnsdone=1", 390, { stage: "dns:done" }),
  S("DNS changed, no keys to get again", "case=dns-both&dns=de1&dnsall=0&dnsdone=1", 1280, { stage: "dns:done", notIn: [".a-opt"] }),
  S("DNS changed for all but one server", "case=dns-both&dns=de1&dnsall=1&dnsdone=1&dnsskip=nl1", 1280, { stage: "dns:done", in: [".u-hint"] }),
  S("DNS of the link apps changed", "case=dns-both&dns=link&dnsdone=1", 1280, { stage: "dns:done" }),
  // ---- the page's language ----
  S("English", "case=return&lang=en", 1280, {}),
  S("Chinese", "case=return&lang=zh", 1280, {}),
  S("Persian, right to left", "case=return&lang=fa", 1280, {}),
  S("Turkish", "case=return&lang=tr", 1280, {}),
  S("Persian, a phone, the menu of a key", "case=amnezia&lang=fa&menu=d3&tab=devices", 390, { stage: "menu:d3", tab: "devices" }),
  // ---- the password page ----
  S("the password page", "case=locked", 1280, {}),
  S("the password page, a phone", "case=locked", 390, {}),
  S("the password page, a wrong password", "case=locked&lockerr=wrong", 1280, {}),
  S("the password page, too short", "case=locked&lockerr=short", 390, {}),
  S("the password page, a letter of another keyboard", "case=locked&lockerr=latin", 1280, {}),
  S("the password page, too many tries", "case=locked&lockerr=later", 1280, {}),
  S("the password page, no network", "case=locked&lockerr=net", 390, {}),
];

// ---- the page as main.ts puts it together ----

const cfg = (node: string, cc: string) =>
  awgConfig({ node_id: `nod_${node}`, label: cc, country_code: cc, version: "3.1", conf: "[Interface]\nPrivateKey = x\n", vpn_key: "vpn://k", filename: `mistgate-${cc.toLowerCase()}.conf`, warnings: [], qr: sampleQr });
const api: Api = {
  addDevice: async (_e, b) => ({ device: awgDevice({ id: "dev_new", platform: b.platform, label: b.label, profile_id: b.profile_id, profile_name: "Main", version: "3.1" }), configs: [cfg("de1", "DE")] }),
  getConfigs: async () => ({ configs: [cfg("de1", "DE"), cfg("fi1", "FI")] }),
  rotateKey: async () => ({ configs: [cfg("de1", "DE")] }),
  revokeDevice: async () => {},
  renameDevice: async (_e, id, label) => ({ device: awgDevice({ id, label, platform: "android", profile_id: "p31" }), configs: [] }),
};
const dnsApi = { setDns: async () => ({ server: undefined, stale_devices: [] }) };
const settle = () => new Promise((r) => setTimeout(r, 0));

/** What main.ts builds for the URL: the data of the case, the state, the page's actions, the scene put in place. */
async function open(q: string) {
  const params = new URLSearchParams(q);
  const d = normalize(devPage(q));
  const want = asPlatform(params.get("as"));
  const here = want ?? "";
  const st: State = {
    lang: d.lang,
    tab: "servers",
    platform: want ?? "windows",
    detected: want,
    app: "",
    theme: "auto",
    devicesOpen: [],
    devicesFilter: "all",
    annClosed: false,
    need: "any",
    open: "",
    faq: "",
    faqQ: "",
    returning: !q.includes("case=first"),
    amz: newAmzState(here || "other", mainProfile(d.amnezia?.profiles ?? []), here),
    dns: newDnsState(),
    tg: newTgState(),
    tt: newTtState(),
  };
  const a: Actions = { ...actions(), amz: amzActions({ data: d, st, render: () => {}, api, reveal: () => {}, focus: () => {} }), dns: dnsActions({ data: d, st, render: () => {}, api: dnsApi }) };
  devScene(params, d, st, a);
  await settle();
  const c: Ctx = { d, s: st, a, t: dict[st.lang], support: d.options.show_support ? safeUrl(d.support_url) : "" };
  return { d, st, a, c, params };
}

const known = ["case", "lang", "as", "theme", "tab", "more", "kind", "proxy", "sheet", "profile", "list", "key", "country", "renew", "menu", "rename", "ask", "stale", "dns", "dnsall", "dnsdone", "dnsskip", "tt", "ttqr", "lockerr", "fail", "need", "open", "faq", "faqq"];

describe("the scenes of the page", () => {
  it("each one names a case that exists and parameters the page reads", () => {
    for (const s of scenes) {
      const p = new URLSearchParams(s.q);
      expect(p.get("case"), s.name).toBeTruthy();
      expect(devPage(s.q).user.name, s.name).toBeDefined();
      for (const k of p.keys()) expect(known, `${s.name}: ${k}`).toContain(k);
    }
    expect(new Set(scenes.map((s) => s.name)).size).toBe(scenes.length);
  });

  describe.each(scenes.filter((s) => !s.q.includes("lockerr") && !s.q.includes("case=locked")))("$name ($w px)", (s) => {
    it("opens the tab and the window it names, and every part draws", async () => {
      const { c } = await open(s.q);
      expect(openTab(c)).toBe(s.tab ?? "servers");
      expect(dialogOpen(c)).toBe(!!s.stage);
      const page = view(c.d, c.s, c.a);
      for (const sel of s.has ?? []) expect(page.querySelector(sel), `has ${sel}`).not.toBeNull();
      for (const sel of s.lacks ?? []) expect(page.querySelector(sel), `lacks ${sel}`).toBeNull();
      if (s.stage) {
        const dlg = dialogView(c);
        expect(dlg.stage).toBe(s.stage);
        expect(dlg.label).not.toBe("");
        expect(dlg.content.length).toBeGreaterThan(0);
        const box = document.createElement("div");
        box.append(...(dlg.content as Node[]));
        expect(text(box)).not.toBe("");
        for (const sel of s.in ?? []) expect(box.querySelector(sel), `in ${sel}`).not.toBeNull();
        for (const sel of s.notIn ?? []) expect(box.querySelector(sel), `notIn ${sel}`).toBeNull();
      }
    });
  });

  it("each state of the subscription says its own word", async () => {
    const word = async (q: string) => {
      const { c } = await open(q);
      return text(view(c.d, c.s, c.a).querySelector(".u-hero .u-status b"));
    };
    expect(await word("case=return")).toBe("Активна");
    expect(await word("case=first")).toBe("Активна");
    expect(await word("case=soon")).toMatch(/^Заканчивается через \d+ дн/);
    expect(await word("case=quota")).toBe("Трафик исчерпан");
    expect(await word("case=expired")).toBe("Закончилась");
    expect(await word("case=disabled")).toBe("Отключена");
  });

  it("the sizes of the lists are the ones the scene says", async () => {
    for (const [n, count] of [["servers-2", 2], ["servers-11", 11], ["servers-30", 30]] as const) {
      const { c } = await open(`case=${n}`);
      expect(c.d.servers).toHaveLength(count);
      expect(view(c.d, c.s, c.a).querySelectorAll(".u-tr.only-w:not(.u-th)")).toHaveLength(count);
    }
    for (const [n, used, limit] of [["dev-0", 0, 20], ["dev-3", 3, 20], ["dev-16", 16, 20], ["dev-20", 20, 20], ["dev-nolimit", 5, 0]] as const) {
      const { d } = await open(`case=${n}`);
      expect([d.user.devices_used, d.user.device_limit, d.devices.length], n).toEqual([used, limit, used]);
    }
  });

  it("the language of the URL wins over the data's", async () => {
    const { c } = await open("case=return&lang=fa");
    expect(c.s.lang).toBe("fa");
    expect(view(c.d, c.s, c.a).querySelector(".u-status b")?.textContent).toBe(dict.fa.chip.active);
  });

  it("the key the URL asks for comes from the call, the one just made is a new device", async () => {
    const { st, d } = await open("case=both&sheet=made&as=ios");
    expect(st.amz.created).toBe("dev_new");
    expect(d.amnezia?.devices.map((x) => x.id)).toContain("dev_new");
  });

  it("a closed announcement is remembered by its key, the scene opens none closed", async () => {
    const { d, st } = await open("case=first");
    expect(st.annClosed).toBe(false);
    expect(annKey(d.announcement)).toMatch(/^ann:/);
  });
});

describe("the password page scenes", () => {
  const open2 = (q: string) => {
    const d = normalize(devPage(q));
    const st: LockState = { lang: d.lang, pw: "", busy: false, error: "", note: "" };
    devLockScene(new URLSearchParams(q), st);
    const t = dict[st.lang];
    return { d, st, t, el: lockView(d, st, { lang: () => {}, input: () => {}, submit: () => {} }) };
  };

  it("the plain page has no error and an empty field", () => {
    const { el, st } = open2("case=locked");
    expect(st.error).toBe("");
    expect(el.querySelector(".a-err")).toBeNull();
    expect(el.querySelector<HTMLInputElement>("#pw")?.value).toBe("");
  });

  it("each error is the one of its kind, under the field", () => {
    const err = (k: string) => open2(`case=locked&lockerr=${k}`);
    expect(text(err("wrong").el.querySelector(".a-err"))).toContain(err("wrong").t.dgLockWrong(2));
    expect(text(err("short").el.querySelector(".a-err"))).toContain(err("short").t.lockShort(3));
    expect(text(err("later").el.querySelector(".a-err"))).toContain(err("later").t.lockLater(10));
    expect(text(err("net").el.querySelector(".a-err"))).toContain(err("net").t.lockNet);
    expect(err("latin").el.querySelector(".a-err")).toBeNull();
    expect(text(err("latin").el.querySelector("#pw-note"))).toBe(plain(err("latin").t.lockLatin));
    expect(err("wrong").el.querySelector("#pw")?.getAttribute("aria-invalid")).toBe("true");
  });

  it("the language of the URL is the form's", () => {
    expect(open2("case=locked&lockerr=wrong&lang=en").st.lang).toBe("en");
  });
});
