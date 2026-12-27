// @vitest-environment jsdom
import { describe, expect, it } from "vitest";
import { cases, devPage, sampleQr } from "./dev-data";
import { dialogOpen, dialogView } from "./dialogs";
import { dict } from "./i18n";
import { awgConfig, awgDevice, nodeCode, normalize } from "./logic";
import type { Ctx } from "./state";
import { actions, data, dialog, state, text } from "./test-kit";
import type { Lang, MgData } from "./types";
import { view } from "./view";

// The page does not show where a server is, unless the owner turned that on ("Show the node name and address": the panel then sends
// `node_name` and `host` with each server and link, cases node-names, tt-* and wireguard-names): no node host and no node IP, neither in the data it reads nor in anything
// it draws, in any of its five languages. What stays is what a person's own links and keys carry: the Telegram link (its `server=`),
// the subscription and app links (the page's own address), and the tunnel address a key gives the device.

const langs = ["ru", "en", "zh", "fa", "tr"] as Lang[];
/** A host of the dev data that is not the page's own (`sub.example.com`), or an IP address that is not a version number. */
const nodeAddr = /\b(?!sub\.)[a-z0-9-]+\.example\.(com|org)\b|\b(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]\d)(\.\d{1,3}){3}\b|\b2001:db8:/;
/** Where an address is the person's own and so allowed in the data. */
const own = /^\.(subscription_url|apps\[\]\.(add_url|download_url)|telegram\.links\[\]\.url|amnezia\.devices\[\]\.address)$/;

function strings(v: unknown, path: string, out: [string, string][] = []): [string, string][] {
  if (typeof v === "string") out.push([path, v]);
  else if (Array.isArray(v)) v.forEach((x) => strings(x, `${path}[]`, out));
  else if (v && typeof v === "object") for (const [k, x] of Object.entries(v)) strings(x, `${path}.${k}`, out);
  return out;
}
function keys(v: unknown, out = new Set<string>()): Set<string> {
  if (Array.isArray(v)) v.forEach((x) => keys(x, out));
  else if (v && typeof v === "object") for (const [k, x] of Object.entries(v)) {
    out.add(k);
    keys(x, out);
  }
  return out;
}

/** The cases of an owner who shows the node names: the only ones that carry an address. */
const shown = ["node-names", "tt-names", "tt-twins", "wireguard-names"];
const hidden = Object.keys(cases).filter((x) => !shown.includes(x));

describe("the page data holds no node address", () => {
  const names = hidden;

  it("walking the data of every dev case: no `host` field, and no host or IP in any string but the person's own links", () => {
    expect(names.length).toBeGreaterThan(20);
    for (const name of names) {
      const d = normalize(structuredClone(devPage(`case=${name}`)));
      expect(keys(d).has("host"), `${name} has a host field`).toBe(false);
      const bad = strings(d, "").filter(([p, s]) => !own.test(p) && nodeAddr.test(s));
      expect(bad, name).toEqual([]);
    }
  });

  it("a server keeps an address only when the panel sends one (the owner's switch); an empty one is none", () => {
    const raw = structuredClone(devPage("case=key-many")) as MgData;
    raw.servers.forEach((x, i) => Object.assign(x, i === 0 ? { host: " de1.example.org ", node_name: " de1 " } : { host: "", node_name: "  " }));
    const d = normalize(raw);
    expect(d.servers.filter((x) => "host" in x || "node_name" in x).map((x) => [x.node_name, x.host])).toEqual([["de1", "de1.example.org"]]);
    // a page that has neither, as the panel sends with the switch off, draws no address
    const none = normalize(structuredClone(devPage("case=key-many")));
    expect(keys(none).has("host") || keys(none).has("node_name")).toBe(false);
    expect(view(none, state("android", { returning: true }), actions()).textContent).not.toMatch(nodeAddr);
  });
});

describe("the page draws no node address, in any language", () => {
  // one test a language: the whole page of every case is drawn (the table, on a computer and on a phone, is part of it)
  it.each(langs)("the page of every case, in %s", (lang) => {
    let windows = 0;
    for (const name of hidden) {
      const d = data(name);
      const tabs = ["servers", "telegram", "devices"] as const;
      const drawn: [string, HTMLElement][] = tabs.map((tab) => [tab, view(d, state("android", { returning: true, tab, lang }, lang), actions())]);
      const c: Ctx = { d, s: state("windows", { tab: "devices", tt: { open: true, at: null, qr: true } }, lang), a: actions(), t: dict[lang], support: "" };
      if (d.trust_tunnel?.links.length && dialogOpen(c)) {
        const box = document.createElement("div");
        box.append(...(dialogView(c).content as Node[]));
        drawn.push(["the TrustTunnel window", box]);
        windows++;
      }
      for (const [where, el] of drawn) {
        for (const x of el.querySelectorAll(".dom")) expect(x.classList.contains("no"), `${lang} ${name}, ${where}: ${text(x)}`).toBe(true); // a reason, not an address
        expect(text(el).match(nodeAddr)?.[0] ?? "", `${lang} ${name}, ${where}`).toBe("");
      }
    }
    expect(windows).toBeGreaterThan(2);
  }, 60_000);

  it("the key form and its list of servers name a server by its country and mark", () => {
    for (const lang of langs) {
      const d = data("key-many");
      const box = dialog(d, { platform: "windows", lang, amz: { pane: "key", form: { profile: "p31", platform: "windows", label: "", list: true, route: "" } } }).box;
      const items = [...box.querySelectorAll(".a-srv li")];
      expect(items.length, lang).toBe(10);
      expect(box.querySelector(".dom"), lang).toBeNull();
      expect(text(box).match(nodeAddr)?.[0] ?? "", lang).toBe("");
    }
  });
});

describe("the owner shows the node names and addresses", () => {
  const d = () => data("node-names");
  const cells = (el: HTMLElement, sel: string) => [...el.querySelectorAll<HTMLElement>(sel)].map((r) => [text(r.querySelector(".l1 > span:first-child")), text(r.querySelector(".id")), text(r.querySelector(".dom"))]);

  it("the code of a node: its name in capitals, a hyphen before the digits it ends in", () => {
    expect(["de1", "msk1", " ee12 ", "edge", "de-2", "DE1", "7", "ru1a"].map(nodeCode)).toEqual(["DE-1", "MSK-1", "EE-12", "EDGE", "DE-2", "DE-1", "7", "RU1A"]);
  });

  it("the table, on a computer and on a phone: the node's code beside the country, the address under it", () => {
    const el = view(d(), state("windows", { returning: true }), actions());
    const want = [["Беларусь", "BY-1", "by1.example.com"], ["Германия", "DE-1", "de1.example.com"], ["Германия", "DE-2", "de2.example.com"], ["Германия", "DE-3", "203.0.113.24"]];
    expect(cells(el, ".u-tr.only-w:not(.u-th)").slice(0, 4)).toEqual(want);
    expect(cells(el, ".u-sr.only-m").slice(0, 4)).toEqual(want);
    // the code takes the place of the owner's place, and is the node's, not the number among the twins ("RU-1")
    const ro = [...el.querySelectorAll<HTMLElement>(".u-tr.only-w")].find((r) => text(r).includes("Румыния"))!;
    expect([text(ro.querySelector("small")), text(ro.querySelector(".id")), text(ro.querySelector(".dom"))]).toEqual(["", "RO-1", "ro1.example.com"]);
    expect(cells(el, ".u-tr.only-w:not(.u-th)").map((x) => x[1]).slice(-2)).toEqual(["MSK-1", "MSK-2"]);
    // a phone's row is read by its label, which says the address too
    expect(el.querySelector(".u-sr.only-m.adr")?.getAttribute("aria-label")).toMatch(/^Беларусь BY-1, by1\.example\.com: /);
    // the address is the second line of the name, under the line of the country
    expect([...el.querySelector(".u-tr.only-w:not(.u-th) .u-name .nx")!.children].map((x) => x.className)).toEqual(["l1", "dom"]);
  });

  it("a server the panel names no node for keeps the number among its twins, and has no line of an address", () => {
    const mixed = data("node-names", (x) => x.servers.filter((s) => s.country_code === "DE").forEach((s) => (delete s.node_name, delete s.host)));
    const el = view(mixed, state("windows", { returning: true }), actions());
    expect(cells(el, ".u-tr.only-w:not(.u-th)").slice(0, 4)).toEqual([["Беларусь", "BY-1", "by1.example.com"], ["Германия", "DE-1", ""], ["Германия", "DE-2", ""], ["Германия", "DE-3", ""]]);
    expect(el.querySelectorAll(".u-tr.only-w .dom")).toHaveLength(8);
  });

  it("a server only a proxy link names has no code from the panel: it never takes the code of another one", () => {
    const link = (node_id: string, label: string) => ({ label, node_id, country_code: "DE", place: "", ipv6: false, relay: false, via: "", url: "tg://proxy?server=x&port=443&secret=ee", qr: null });
    const el = view(data("node-names", (x) => ((x.access.telegram = true), (x.telegram = { links: [link("nod_de1", "Germany"), link("nod_tgonly", "Germany 2")] }))), state("windows", { returning: true, tab: "telegram" }), actions());
    expect([...el.querySelectorAll(".u-prow")].map((x) => text(x.querySelector(".id")))).toEqual(["DE-1", ""]);
  });

  it("the servers of a key in the form: the code and, at the end of the row, the address", () => {
    const { box } = dialog(d(), { platform: "windows", amz: { pane: "key", form: { profile: "p31", platform: "windows", label: "", list: true, route: "" } } });
    const items = [...box.querySelectorAll(".a-srv li")].map((x) => [text(x.querySelector(".nm")), text(x.querySelector(".dom"))]);
    expect(items).toHaveLength(10);
    expect(items.slice(0, 4)).toEqual([["БеларусьBY-1", "by1.example.com"], ["ГерманияDE-1", "de1.example.com"], ["ГерманияDE-2", "de2.example.com"], ["ГерманияDE-3", "203.0.113.24"]]);
    expect(items.at(-1)).toEqual(["РоссияMSK-1", "msk1.example.com"]);
    expect(items.map((x) => x[0])).toContain("РумынияRO-1"); // the code, not the owner's place: there is room for one
  });

  it("the form says the address of the key, not of the server's link: a key that goes only through a relay has none", () => {
    const relayed = normalize(JSON.parse(JSON.stringify(data("node-names", (x) => x.servers.find((s) => s.id === "nod_de1")!.connections.forEach((k) => delete k.host)))));
    expect(relayed.servers.find((s) => s.id === "nod_de1")!.host).toBe("de1.example.com"); // the link's, still in the table
    const { box } = dialog(relayed, { platform: "windows", amz: { pane: "key", form: { profile: "p31", platform: "windows", label: "", list: true, route: "" } } });
    const rows = [...box.querySelectorAll(".a-srv li")].map((x) => [text(x.querySelector(".id")), x.querySelector(".dom")?.textContent ?? null]);
    expect(rows.slice(0, 3)).toEqual([["BY-1", "by1.example.com"], ["DE-1", null], ["DE-2", "de2.example.com"]]);
  });

  it("the made key: each server of the list and the head of the code carry the code and the address; a twin of a server (IPv6, through an entry) has another address, so none is shown", () => {
    const page = data("node-names", (x) => x.amnezia!.devices.push(awgDevice({ id: "d3", platform: "windows", label: "PC", profile_id: "p31", version: "3.1" })));
    const conf = (slug: string, o: object = {}) => awgConfig({ node_id: `nod_${slug}`, label: slug, country_code: "DE", version: "3.1", conf: "[Interface]\nPrivateKey = x\n", vpn_key: "vpn://k", filename: `${slug}.conf`, qr: sampleQr, ...o });
    const configs = [conf("de1"), conf("de3"), conf("de1", { ipv6: true }), conf("de2", { via_node_id: "nod_rus1", via_country: "RU" })];
    const draw = (at: number) => dialog(page, { platform: "windows", amz: { open: "d3", configs: { d3: configs }, node: { d3: at }, here: "windows" } }).box;
    const rows = [...draw(0).querySelectorAll(".a-rl .a-ri")].map((x) => [text(x.querySelector(".l1")), text(x.querySelector(".dom"))]);
    // the IPv6 twin stands beside its server; the other is the only way to its own
    expect(rows).toEqual([["ГерманияDE-1", "de1.example.com"], ["ГерманияDE-3", "203.0.113.24"], ["ГерманияDE-1", "IPv6тот же сервер"], ["ГерманияDE-2", "вход через узел в России"]]);
    expect([text(draw(1).querySelector(".a-kq .l1")), text(draw(1).querySelector(".a-kq .dom")), text(draw(1).querySelector(".a-rcur .dom"))]).toEqual(["ГерманияDE-3", "203.0.113.24", "203.0.113.24"]);
    expect([text(draw(2).querySelector(".a-kq .l1")), draw(2).querySelector(".a-kq .dom:not(.no)"), text(draw(2).querySelector(".a-kq .dom.no"))]).toEqual(["ГерманияDE-1", null, "IPv6тот же сервер"]);
  });

  it("a server with no address of its own says why in its place: in the table, in a phone's label, in the servers of a key; with the switch off nothing is said", () => {
    const el = view(data("tt-names"), state("windows", { returning: true }), actions());
    const dom = (r: Element) => [text(r.querySelector(".id")), text(r.querySelector(".dom")), r.querySelector(".dom")!.classList.contains("no")];
    const want = [["EST-1", "вход через узел в России", true], ["EST-2", "доступен только по IPv6", true], ["NL-1", "2001:db8:85a3::8a2e:370:7334", false]];
    expect([...el.querySelectorAll(".u-tr.only-w:not(.u-th)")].map(dom).slice(3, 6)).toEqual(want);
    expect([...el.querySelectorAll(".u-sr.only-m")].map(dom).slice(3, 6)).toEqual(want);
    expect(el.querySelectorAll(".u-sr.only-m.adr")[3]?.getAttribute("aria-label")).toBe("Эстония EST-1, вход через узел в России: работает, загрузка низкая");
    const form = dialog(data("tt-names"), { platform: "windows", amz: { pane: "key", form: { profile: "p31", platform: "windows", label: "", list: true, route: "" } } }).box;
    expect([...form.querySelectorAll(".a-srv li")].map((x) => text(x.querySelector(".dom"))).slice(3, 6)).toEqual(want.map((x) => x[1]));
    expect(view(data("tt-off"), state("windows", { returning: true }), actions()).querySelector(".dom")).toBeNull();
  });

  it("the Telegram proxies: the proxy's own address under its server; one with none says why, and its mark is left to a twin", () => {
    const page = (x: MgData) => view(x, state("windows", { returning: true, tab: "telegram" }), actions());
    const cells2 = (el: HTMLElement, sel: string) => [...el.querySelectorAll(sel)].map((r) => [text(r.querySelector(".id")), text(r.querySelector(".dom")), text(r.querySelector(".u-tag"))]);
    const want = [["EDGE", "edge.example.com", ""], ["FRANKFURT-MAIN-1", "very-long-node-name.vpn.example.com", ""], ["EST-1", "вход через узел в России", ""], ["EST-2", "доступен только по IPv6", ""], ["NL-1", "2001:db8:85a3::8a2e:370:7334", ""]];
    const el = page(data("tt-names"));
    expect(cells2(el, ".u-tg .u-pick")).toEqual(want);
    expect(cells2(el, ".u-prow")).toEqual(want);
    expect(text(el.querySelector(".u-pane .u-adr"))).toBe("edge.example.com");
    const twin = page(data("tt-names", (x) => x.telegram!.links.push({ ...x.telegram!.links[0]!, host: undefined, ipv6: true })));
    expect(cells2(twin, ".u-prow").at(-1)).toEqual(["EDGE", "тот же сервер", "IPv6"]);
    // the switch is off: the marks as they were, no words
    expect(cells2(page(data("tt-off")), ".u-prow")).toEqual([["DE-1", "", ""], ["DE-2", "", ""], ["EE-1", "", "через RU"], ["EE-2", "", "IPv6"], ["", "", ""]]);
  });
});
