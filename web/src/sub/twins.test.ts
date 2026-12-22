import { describe, expect, it } from "vitest";
import { dialogView } from "./dialogs";
import { sampleQr } from "./dev-data";
import { checksOf } from "./dev-feed";
import { dict } from "./i18n";
import { awgConfig, linkServer, namedServers, normalize, serverMark, serverNum, serverTitle, serversOf } from "./logic";
import type { Ctx } from "./state";
import { actions, data, dialog, state, text } from "./test-kit";
import type { MgData, ServerEntry } from "./types";
import { view } from "./view";

// Five servers of one country with no place of their own (a live panel: "Германия", "Германия 2", ... in the order of the subscription),
// as the screenshot of the TrustTunnel tab had them. Every list that names a server names it as the Servers table does: country, the
// owner's place, or with no place the number among the twins, counted over the person's servers, never over one tab.

const num = (d: MgData, id: string) => serverNum(d, namedServers(d).find((x) => x.id === id)!);

/** The `twins` scene: five servers of Germany, then one with a place in Romania, one in Estonia, one in Russia; the links of both tabs name them by `node_id`. */
function world(over: (d: MgData) => void = () => {}): MgData {
  return data("twins", (d) => {
    for (const x of d.servers) {
      x.checks = null;
      x.dns = { choice: "", effective: "dns_adblock", options: ["dns_adblock", "dns_standard"], default: "", keys_to_refresh: [] };
      x.connections.push({ way: "key", exit: "direct", app_name: "", profile_id: "p31" });
    }
    over(d);
  });
}

const de = ["nod_de1", "nod_de2", "nod_de3", "nod_de4", "nod_de5"];
const expected = { nod_de1: "DE-1", nod_de2: "DE-2", nod_de3: "DE-3", nod_de4: "DE-4", nod_de5: "DE-5" };

describe("the number of a twin", () => {
  const s = (id: string, label: string, over: Partial<ServerEntry> = {}): ServerEntry => ({ ...normalize({ servers: [{ id, country_code: "DE", label }] }).servers[0]!, ...over });
  const of = (servers: ServerEntry[]) => {
    const d = normalize({});
    d.servers = servers;
    return servers.map((x) => serverNum(d, x));
  };

  it("is the number the panel gave the server, whatever the order of the page (a server that is down goes last)", () => {
    expect(of([s("a", "Германия"), s("b", "Германия 2"), s("c", "Германия 3")])).toEqual(["DE-1", "DE-2", "DE-3"]);
    // the first of the three is down: the page lists it last, and it is still the first, not a second "DE-3"
    expect(of([s("b", "Германия 2"), s("c", "Германия 3"), s("a", "Германия", { online: false })])).toEqual(["DE-2", "DE-3", "DE-1"]);
  });

  it("is never the same for two servers: a missing, repeated or taken number gets the lowest free one", () => {
    for (const labels of [["", "", "", "", ""], ["Германия", "Германия", "Германия", "Германия", "Германия"], ["Германия 2", "Германия 2", "Германия", "Германия 3", ""], ["Германия 5", "", "", "Германия 1", "Германия 2"]]) {
      const nums = of(labels.map((l, i) => s(`n${i}`, l)));
      expect(new Set(nums).size, labels.join("|")).toBe(labels.length);
      expect(nums.every((x) => /^DE-[1-9]\d?$/.test(x))).toBe(true);
    }
    expect(of([s("a", ""), s("b", ""), s("c", "")])).toEqual(["DE-1", "DE-2", "DE-3"]);
  });

  it("is left out for a server that has no twin or has a place, which tells it apart", () => {
    expect(of([s("a", "Германия")])).toEqual([""]);
    expect(of([s("a", "Германия 2", { place: "Франкфурт" }), s("b", "Германия")])).toEqual(["", ""]);
    const d = normalize({});
    d.servers = [s("a", "Германия 2", { place: "Франкфурт" })];
    expect(serverMark(d, d.servers[0]!)).toBe("Франкфурт");
  });

  it("two servers that match completely are told apart in the table, in the title and on a link", () => {
    const d = world((x) => {
      x.servers = [...de.slice(0, 2).map((id) => ({ ...x.servers[0]!, id, label: "Германия" }))];
    });
    const [a, b] = d.servers as [ServerEntry, ServerEntry];
    expect([a.country_code, a.place, a.label]).toEqual([b.country_code, b.place, b.label]);
    expect([serverMark(d, a), serverMark(d, b)]).toEqual(["DE-1", "DE-2"]);
    expect([serverTitle(d, a, "ru"), serverTitle(d, b, "ru")]).toEqual(["Германия DE-1", "Германия DE-2"]);
  });

  it("is counted over the servers the links name too: a server only a link is for takes the number the panel gave it", () => {
    const d = world((x) => {
      x.servers = x.servers.filter((y) => y.id !== "nod_de5");
    });
    // nod_de5 is not in servers[] any more, but its Telegram and TrustTunnel links still name it
    expect(serversOf(d).map((x) => x.id)).not.toContain("nod_de5");
    expect(namedServers(d).map((x) => x.id)).toContain("nod_de5");
    const link = d.trust_tunnel!.links.find((l) => l.node_id === "nod_de5")!;
    expect(serverNum(d, linkServer(d, link))).toBe("DE-5");
    expect(de.slice(0, 4).map((id) => num(d, id))).toEqual(["DE-1", "DE-2", "DE-3", "DE-4"]);
  });
});

describe("the screenshot of the live panel: five servers in Germany with no place", () => {
  const d = world();

  it("the table numbers them DE-1 ... DE-5 and leaves the ones with a place alone", () => {
    expect(Object.fromEntries(de.map((id) => [id, num(d, id)]))).toEqual(expected);
    const el = view(d, state("windows", {}, "ru"), actions());
    const rows = [...el.querySelectorAll(".u-tbl .u-tr:not(.u-th)")];
    expect(rows.map((r) => text(r.querySelector(".u-name .id")))).toEqual(["DE-1", "DE-2", "DE-3", "DE-4", "DE-5", "", "", ""]);
    expect(rows.map((r) => text(r.querySelector(".u-name small")))).toEqual(["", "", "", "", "", "buharest", "Таллин", "Москва"]);
  });

  /** The numbers of a tab's links, by the server each stands for: [node id, number written beside the name]. */
  const written = (el: HTMLElement, tab: "telegram" | "trusttunnel", where: string) => {
    const links = (tab === "telegram" ? d.telegram!.links : d.trust_tunnel!.links) as { node_id: string }[];
    const nodes = [...el.querySelectorAll(where)];
    expect(nodes).toHaveLength(links.length);
    return nodes.map((n, i) => [links[i]!.node_id, text(n.querySelector(".id"))] as const);
  };
  const same = (pairs: (readonly [string, string])[]) => {
    const table = Object.fromEntries(de.map((id) => [id, num(d, id)]));
    for (const [id, n] of pairs) expect(n, id).toBe(table[id] ?? "");
    // the five of Germany are five different numbers on the tab
    expect(new Set(pairs.filter(([id]) => de.includes(id)).map(([, n]) => n)).size).toBe(5);
  };

  it("the Telegram links: the list, the pane and the rows of a phone carry the table's numbers", () => {
    const el = view(d, state("windows", { tab: "telegram" }, "ru"), actions());
    same(written(el, "telegram", ".u-tg .u-pick"));
    same(written(el, "telegram", ".u-prow"));
    // the pane of the chosen one (the first link is the second server of Germany)
    expect(text(el.querySelector(".u-tg .u-pane .u-h2 .id"))).toBe("DE-2");
    el.querySelectorAll<HTMLButtonElement>(".u-tg .u-pick")[4]!.click();
    expect(text(el.querySelector(".u-tg .u-pane .u-h2 .id"))).toBe("DE-5");
    // the labels of the picture and the button say it too, and tell the marks of the twins of one server apart from the rest
    expect(el.querySelector("[data-k=tg-copy-m-0]")?.getAttribute("aria-label")).toContain("Германия DE-2");
  });

  /** The window of the TrustTunnel key, at the n-th link. */
  const tt = (lang: "ru" | "en" | "zh" | "fa" | "tr" = "ru", at = 0, page = d) => {
    const box = document.createElement("div");
    box.append(...(dialogView({ d: page, s: state("windows", { tab: "devices", tt: { open: true, at, qr: false } }, lang), a: actions(), t: dict[lang], support: "" }).content as Node[]));
    return box;
  };

  it("the TrustTunnel links: the list, the chosen one's button and the head of the code carry them too, in every language", () => {
    for (const lang of ["ru", "en", "zh", "fa", "tr"] as const) same(written(tt(lang), "trusttunnel", ".a-ri").filter(([id]) => de.includes(id))); // the others have the owner's place there
    const box = tt("ru", 4);
    expect([text(box.querySelector(".a-rcur .id")), text(box.querySelector(".a-kq .id"))]).toEqual(["DE-5", "DE-5"]);
    expect(box.querySelector(".u-qr svg")?.getAttribute("aria-label")).toBe("QR-код ссылки TrustTunnel: Германия DE-5");
  });

  it("the phone's rows of the table, and the line that asks to pick another server, name the server with its number", () => {
    const busy = world((x) => {
      x.servers[2]!.load = "high";
    });
    const el = view(busy, state("android", {}, "ru"), actions());
    expect([...el.querySelectorAll(".u-sr")].slice(0, 5).map((r) => r.getAttribute("aria-label")?.split(":")[0])).toEqual(["Германия DE-1", "Германия DE-2", "Германия DE-3", "Германия DE-4", "Германия DE-5"]);
    expect(text(el.querySelector(".u-busy"))).toContain("Сервер Германия DE-3 сильно загружен. Если соединение медленное, попробуйте Германия DE-1."); // the first of the calm ones
  });

  it("the DNS window names the server in its chip as the table does", () => {
    const c = (id: string): Ctx => {
      const s = state("android", { returning: true }, "ru");
      s.dns.open = id;
      s.dns.all = false;
      return { d, s, a: actions(), t: dict.ru, support: "" };
    };
    for (const id of de) {
      const box = document.createElement("div");
      box.append(...(dialogView(c(id)).content as Node[]));
      expect([...box.querySelectorAll(".a-seg .a-chip")].map(text), id).toEqual(["Все серверы", `Только Германия ${expected[id as keyof typeof expected]}`]);
    }
  });

  it("the key form lists the servers of the key with the same numbers", () => {
    const { box } = dialog(d, { platform: "windows", amz: { pane: "key", form: { profile: "p31", platform: "windows", label: "", list: true, route: "" } } });
    expect([...box.querySelectorAll(".a-srv li")].map((x) => text(x.querySelector(".id")))).toEqual(["DE-1", "DE-2", "DE-3", "DE-4", "DE-5", "buharest", "Таллин", "Москва"]);
  });

  it("the servers of a made key are rows with the same numbers, and the twins of one server keep its number", () => {
    const device = d.amnezia!.devices[0]!;
    const conf = (id: string, o: object = {}) => awgConfig({ node_id: id, label: id, country_code: "DE", version: "3.1", conf: "[Interface]\nPrivateKey = x\n", vpn_key: "vpn://k", filename: `${id}.conf`, qr: sampleQr, ...o });
    const configs = [...de.map((id) => conf(id)), conf("nod_de2", { ipv6: true, label: "Германия 2 · IPv6" }), conf("nod_de4", { via_node_id: "nod_ru", via_country: "RU", label: "Германия 4 · via RU" })];
    const { box } = dialog(d, { platform: "windows", amz: { open: device.id, configs: { [device.id]: configs }, here: "windows" } });
    const chips = [...box.querySelectorAll(".a-rk > .a-fld .a-ri")].map((x) => [text(x.querySelector(".id")), text(x.querySelector(".no"))]);
    expect(chips).toEqual([...["DE-1", "DE-2", "DE-3", "DE-4", "DE-5"].map((n) => [n, ""]), ["DE-2", "IPv6тот же сервер"], ["DE-4", "через RUтот же сервер"]]);
  });

  it("the checks of the table (a row that unfolds) are named with the number too", () => {
    const checked = world((x) => x.servers.forEach((y) => (y.checks = checksOf("ru", "nod_fra", 0))));
    const el = view(checked, state("windows", {}, "ru"), actions());
    expect(de.map((id) => el.querySelector(`[data-k=ckm-${id}]`)?.getAttribute("aria-label")?.split(": ")[1])).toEqual(["Германия DE-1", "Германия DE-2", "Германия DE-3", "Германия DE-4", "Германия DE-5"]);
    expect(el.querySelector(`[data-k=dns-${de[2]}]`)?.getAttribute("aria-label")).toContain("Германия DE-3");
  });

  it("a page whose links name no server (an older panel) still draws every link", () => {
    const old = world((x) => {
      for (const l of [...x.trust_tunnel!.links, ...x.telegram!.links]) l.node_id = "";
    });
    expect(view(old, state("windows", { tab: "telegram" }, "ru"), actions()).querySelectorAll(".u-tg .u-pick")).toHaveLength(8);
    expect(tt("ru", 0, old).querySelectorAll(".a-ri")).toHaveLength(8);
  });
});
