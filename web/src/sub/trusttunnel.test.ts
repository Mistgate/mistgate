import { describe, expect, it } from "vitest";
import { sampleQr } from "./dev-data";
import { dialogClosed, dialogOpen, dialogView } from "./dialogs";
import { dict, langs } from "./i18n";
import { normalize, pathNote, safeTtUrl, serverNote, ttOnly, type ServerPath } from "./logic";
import type { Ctx, TtState } from "./state";
import { actions, data, state, text } from "./test-kit";
import { ttAppsUrl } from "./trusttunnel";
import type { Lang, MgData, ServerEntry } from "./types";
import { view } from "./view";

// The TrustTunnel key on the person's own page (subs/page_trusttunnel.go), after the boards V2TtRows and V2Tt: its row among the devices
// in each of its states, the window the row opens in each of its own, the way of the Telegram row to its tab, and the words in all five
// languages. What the real page does with a press (the focus, Esc, the arrows) is in main.test.ts.

/** Another code than the sample's, to see that a pick changes it. */
const otherQr = { ...sampleQr, bits: `AAAA${sampleQr.bits.slice(4)}` };
const link = (over: object = {}) => ({ label: "Германия", node_id: "nod_fra", country_code: "DE", place: "Франкфурт", ipv6: false, relay: false, via: "", note: "", url: "tt://?AAEB1", qr: sampleQr, ...over });
const selfSigned = { url: "", qr: null, note: "self_signed" };
/** The page of a person with the key, its links replaced; `f` may change the rest. */
const withTt = (links: object[], f: (d: MgData) => void = () => {}) => data("trusttunnel", (d) => ((d.trust_tunnel = normalize({ trust_tunnel: { links } }).trust_tunnel), f(d)));

describe("the TrustTunnel links of the page data", () => {
  it("keeps tt:// links, and a row with a note and no link; drops any other scheme without a word", () => {
    const d = normalize({
      trust_tunnel: { links: [link(), link({ url: "javascript:alert(1)" }), link({ url: "https://example.com/x" }), link({ ...selfSigned, label: "Finland" }), link({ url: "" })] },
    });
    expect(d.trust_tunnel?.links.map((l) => [l.url, l.note])).toEqual([
      ["tt://?AAEB1", ""],
      ["", "self_signed"],
    ]);
    expect(safeTtUrl("TT://?AAEB")).toBe("TT://?AAEB");
    expect(safeTtUrl("tg://proxy?server=a")).toBe("");
    expect(normalize({}).trust_tunnel).toBeNull();
    expect(normalize({ access: { trust_tunnel: true } }).access.trust_tunnel).toBe(true);
    expect(normalize({ devices: [{ id: "k", kind: "trusttunnel" }] }).devices[0]?.kind).toBe("trusttunnel");
  });

  it("a link to the node's IPv6 entry is the one that says ipv6; a server that gives IPv6 out (has_ipv6) is no twin", () => {
    const [plain, v6] = normalize({ trust_tunnel: { links: [link({ has_ipv6: true }), link({ has_ipv6: true, ipv6: true })] } }).trust_tunnel!.links;
    expect([plain!.ipv6, v6!.ipv6, "has_ipv6" in plain!]).toEqual([false, true, false]);
  });

  it("the node's name and the link's own address are there only when the panel sends them", () => {
    const [none, both, empty] = normalize({ trust_tunnel: { links: [link(), link({ node_name: " de1 ", host: " de1.example.com " }), link({ node_name: " ", host: "" })] } }).trust_tunnel!.links;
    expect([both!.node_name, both!.host]).toEqual(["de1", "de1.example.com"]);
    for (const l of [none!, empty!]) expect("node_name" in l || "host" in l).toBe(false);
  });
});

// ---- the rows ----

describe("the row of the key among the devices", () => {
  const page = (d: MgData, a = actions(), lang: Lang = "ru") => view(d, state("windows", { tab: "devices" }, lang), a);
  const row = (el: HTMLElement, name = "Ключ TrustTunnel") => [...el.querySelectorAll<HTMLElement>(".u-dv")].find((r) => text(r.querySelector(".nm")) === name)!;
  const btn = (r: HTMLElement) => r.querySelector<HTMLButtonElement>("button");
  const never = (d: MgData) => d.devices.forEach((x) => x.kind === "trusttunnel" && (x.last_seen_unix = 0));

  it("used before: when, and a plain 'Show key' that opens the window; the whole row is that button", () => {
    const a = actions();
    const r = row(page(data("trusttunnel"), a));
    expect(r.className).toBe("u-dv act");
    expect([text(r.querySelector(".mt .only-w")), text(r.querySelector(".mt .only-m")), text(r.querySelector(".when"))]).toEqual(["Выдаёт владелец сервиса", "подключался вчера", "подключался вчера"]);
    const b = btn(r)!;
    // a phone has the short word; both sizes are named by the whole one
    expect([text(b.querySelector(".only-w")), text(b.querySelector(".only-m")), b.getAttribute("aria-label"), b.getAttribute("aria-haspopup")]).toEqual(["Показать ключ", "Показать", "Показать ключ TrustTunnel", "dialog"]);
    expect(b.classList.contains("pri")).toBe(false);
    b.click();
    expect(a.log).toEqual(['tt {"open":true,"qr":false}']);
    expect(r.querySelectorAll("button")).toHaveLength(1); // nothing to rename or remove: the owner issues it
  });

  it("never used: the button is the main one", () => {
    const r = row(page(data("trusttunnel", never)));
    expect([text(r.querySelector(".when")), btn(r)!.classList.contains("pri")]).toEqual(["ещё не подключался", true]);
  });

  it("no link yet: the row says so and its button is 'Details', not the main one, on a key never used too", () => {
    // a server with a self-signed certificate never has a link: with such servers alone nothing is on its way
    for (const [d, words] of [[data("trusttunnel-soon"), "ссылки ещё готовятся"], [withTt([link(selfSigned)], never), "Ссылок TrustTunnel нет"]] as const) {
      const a = actions();
      const r = row(page(d, a));
      expect([text(r.querySelector(".when")), text(r.querySelector(".mt .only-m"))]).toEqual([words, words]);
      expect([text(btn(r)), btn(r)!.getAttribute("aria-label"), btn(r)!.classList.contains("pri")]).toEqual(["Подробнее", "Подробнее: Ключ TrustTunnel", false]);
      btn(r)!.click();
      expect(a.log).toHaveLength(1);
    }
  });

  it("the key is on and not issued yet: the same row, or nothing would say it is on its way; it takes no place", () => {
    const el = page(withTt([], (d) => (d.devices = d.devices.filter((x) => x.kind !== "trusttunnel"))));
    expect([text(row(el).querySelector(".when")), text(btn(row(el)))]).toEqual(["ссылки ещё готовятся", "Подробнее"]);
    expect(text(el.querySelector("[data-k=dev-f-tt]"))).toBe("TrustTunnel0");
    expect(row(page(data("first")))).toBeUndefined(); // it is off for this person
  });

  it("a subscription that ended or is off: the key is kept, the row is quiet and has nothing to press", () => {
    // a renewal does not bring back what the owner switched off
    for (const [status, words] of [["expired", "Ключ сохранён, покажем после продления"], ["disabled", "Ключ сохранён, покажем, когда подписку снова включат"]] as const) {
      const r = row(page(data("trusttunnel-disabled", (d) => (d.user.status = status))));
      expect([r.className, text(r.querySelector(".mt")), r.querySelector(".when"), btn(r)], status).toEqual(["u-dv gone", words, null, null]);
    }
    // used-up traffic comes back by itself: no word of a renewal
    const r = row(page(data("trusttunnel-disabled", (d) => (d.user.status = "limited"))));
    expect([r.className, btn(r), text(r).includes("продления"), text(r.querySelector(".when"))]).toEqual(["u-dv gone", null, false, "подключался вчера"]);
  });

  it("the one thing a person has: its main button is in the top card, once; without a link there is none there, with another way it stays in the row", () => {
    const main = (d: MgData) => {
      const el = page(d);
      return [el.querySelectorAll(".u-hero [data-k=hero-tt].pri").length, btn(row(el))!.classList.contains("pri"), el.querySelector("[data-k=hero-add], [data-k=dev-add]") !== null];
    };
    expect(main(data("trusttunnel-only"))).toEqual([2, false, false]); // one for a computer, one for a phone
    expect(main(data("trusttunnel-self-signed"))).toEqual([0, false, false]);
    expect(main(data("trusttunnel-one"))).toEqual([0, true, true]);
    for (const way of ["happ", "amnezia"] as const) expect(ttOnly(data("trusttunnel-only", (d) => (d.access[way] = true))), way).toBe(false);
  });

  it("the Telegram proxy: the same row, its button goes to the tab of the links and puts the keyboard there", () => {
    const a = actions();
    const el = page(data("dev-kinds"), a);
    document.body.append(el);
    const r = row(el, "Telegram-прокси");
    expect([r.className, text(btn(r)), btn(r)!.getAttribute("aria-label"), btn(r)!.hasAttribute("aria-haspopup"), btn(r)!.classList.contains("pri")]).toEqual(["u-dv act", "К ссылкам", "К ссылкам Telegram-прокси", false, false]);
    btn(r)!.click();
    expect([a.log, document.activeElement?.getAttribute("data-k")]).toEqual([["tab telegram"], "tab-telegram"]);
    el.remove();
    // no tab to go to: a key the owner has turned off, a subscription that ended
    for (const f of [(d: MgData) => (d.access.telegram = false), (d: MgData) => (d.user.status = "expired")]) expect(btn(row(page(data("dev-kinds", f)), "Telegram-прокси"))).toBeNull();
  });

  it("the links are nowhere on the page itself: neither under the list nor on another tab", () => {
    for (const tab of ["devices", "servers"] as const) {
      const el = view(data("trusttunnel"), state("windows", { tab }), actions());
      expect(el.querySelector('a[href^="tt:"], .u-tg, .u-prow, [data-k=tab-trusttunnel]')).toBeNull();
    }
  });
});

// ---- the window ----

function win(d: MgData, tt: Partial<TtState> = {}, o: { lang?: Lang; support?: string; a?: ReturnType<typeof actions> } = {}) {
  const a = o.a ?? actions();
  const lang = o.lang ?? "ru";
  const c: Ctx = { d, s: state("windows", { tab: "devices", tt: { open: true, at: null, qr: false, ...tt } }, lang), a, t: dict[lang], support: o.support ?? "https://t.me/example_support" };
  const box = document.createElement("div");
  if (dialogOpen(c)) box.append(...(dialogView(c).content as Node[]));
  return { box, a, c, rows: [...box.querySelectorAll<HTMLButtonElement>(".a-ri")] };
}
const href = (box: HTMLElement) => box.querySelector("[data-k=tt-open]")?.getAttribute("href");
const code = (box: HTMLElement, where = ".a-kq.only-w") => box.querySelector(`${where} .u-qr path`)?.getAttribute("d");

describe("the window of the TrustTunnel key", () => {
  const two = () => withTt([link(), link({ node_id: "nod_ams", label: "Нидерланды", country_code: "NL", place: "", url: "tt://?AAEB2", qr: otherQr })]);

  it("several servers: the list with the first one chosen, its code, 'Open in the app' and 'Copy the link'", () => {
    const { box, rows, c } = win(two());
    expect([dialogView(c).label, box.querySelector(".a-dlg")!.className, text(box.querySelector(".a-h .t"))]).toEqual(["Ключ TrustTunnel", "a-dlg tt got", "Ключ TrustTunnel"]);
    expect(box.querySelector(".a-h .t")!.hasAttribute("data-autofocus")).toBe(true);
    expect(text(box.querySelector(".a-lbl"))).toBe("Сервер2 сервера");
    expect(rows.map((r) => [text(r.querySelector(".l1")), r.getAttribute("aria-checked"), r.getAttribute("tabindex")])).toEqual([["ГерманияФранкфурт", "true", "0"], ["Нидерланды", "false", "-1"]]);
    const open = box.querySelector("[data-k=tt-open]")!;
    expect([open.tagName, href(box), text(open), open.classList.contains("pri")]).toEqual(["A", "tt://?AAEB1", "Открыть в приложении", true]);
    expect(text(box.querySelector(".a-kq.only-w .tx"))).toBe("Код для сервераГерманияФранкфуртОтсканируйте в приложении TrustTunnel на телефоне");
    expect(box.querySelector(".u-qr svg")?.getAttribute("aria-label")).toBe("QR-код ссылки TrustTunnel: Германия · Франкфурт");
    expect([text(box.querySelector(".a-meta")), text(box.querySelector(".a-f"))]).toEqual(["Ключ личный, не пересылайте его", "Ключ один на все серверы и занимает одно местоГотово"]);
  });

  it("a pick asks for that server; its link, its code and its name take the place of the first one's", () => {
    const first = win(two());
    first.rows[1]!.click();
    expect(first.a.log).toEqual(['tt {"at":1}']);
    const next = win(two(), { at: 1 });
    expect([href(first.box), href(next.box)]).toEqual(["tt://?AAEB1", "tt://?AAEB2"]);
    expect(code(next.box)).toBeTruthy();
    expect(code(next.box)).not.toBe(code(first.box));
    expect(code(next.box, ".t-qr")).toBe(code(next.box)); // the phone's is the same one
    expect(text(next.box.querySelector(".a-kq.only-w .l1"))).toBe("Нидерланды");
    expect(text(next.box.querySelector(".a-rcur .l1"))).toBe("Нидерланды");
    expect(next.rows.map((r) => r.getAttribute("aria-checked"))).toEqual(["false", "true"]);
    next.box.querySelector<HTMLButtonElement>("[data-k=tt-copy]")!.click();
    expect(next.a.log).toEqual(["copy tt://?AAEB2"]);
  });

  it("the copied link is said in place, on the button and to a screen reader, with no toast over the button above", () => {
    const asked: unknown[] = [];
    const a = actions({ copy: (_text, done, message) => (asked.push(message), done?.()) });
    const { box } = win(two(), {}, { a });
    const b = box.querySelector<HTMLButtonElement>("[data-k=tt-copy]")!;
    expect([b.dataset.cp, text(box.querySelector("[role=status]"))]).toEqual(["", ""]);
    b.click();
    expect([b.dataset.cp, text(b.querySelector(".u-cpt > span:last-child")), text(box.querySelector("[role=status]")), asked]).toEqual(["done", "Скопировано", "Скопировано", [""]]);
  });

  it("a phone: the code is folded under 'QR code for another device' and stays as it was left", () => {
    const { box, a } = win(two());
    const fold = box.querySelector<HTMLDetailsElement>("details.t-qr.only-m")!;
    expect([fold.open, text(fold.querySelector("summary")), text(fold.querySelector(".u-hint"))]).toEqual([false, "QR-код для другого устройства", "Отсканируйте в приложении TrustTunnel на другом устройстве"]);
    fold.open = true;
    fold.dispatchEvent(new Event("toggle"));
    expect(a.log).toEqual(['tt {"qr":true}']);
    expect(win(two(), { qr: true }).box.querySelector<HTMLDetailsElement>("details.t-qr")!.open).toBe(true);
  });

  it("one server: no list, the code and the buttons alone", () => {
    const { box, rows } = win(withTt([link()]));
    expect([box.querySelector(".a-dlg")!.className, rows.length, box.querySelector(".a-rcur"), box.querySelector(".a-rk.solo") !== null, href(box)]).toEqual(["a-dlg tt", 0, null, true, "tt://?AAEB1"]);
    // a phone has neither the list nor the code open: the server is named once above the buttons, with its address
    const phone = win(withTt([link({ node_id: "nod_de1", node_name: "de1", host: "de1.example.com", place: "" })])).box.querySelectorAll(".a-kq.only-m");
    expect([...phone].map((x) => [text(x.querySelector(".l1")), text(x.querySelector(".dom")), x.querySelector(".u-qr")])).toEqual([["ГерманияDE-1", "de1.example.com", null]]);
    expect(win(withTt([link(), link({ node_id: "nod_ams", url: "tt://?AAEB2" })])).box.querySelector(".a-kq.only-m")).toBeNull();
  });

  it("the twins of a server: the same name with a mark and 'the same server', never the server's address", () => {
    const named = { node_id: "nod_de1", node_name: "de1", place: "" };
    const { rows, box } = win(withTt([link({ ...named, host: "de1.example.com" }), link({ ...named, ipv6: true, url: "tt://?v6" }), link({ ...named, relay: true, via: "RU", url: "tt://?ru" })]), { at: 1 });
    expect(rows.map((r) => [text(r.querySelector(".l1")), text(r.querySelector(".dom:not(.no)")), text(r.querySelector(".u-tag")), text(r.querySelector(".no > span:last-child"))])).toEqual([
      ["ГерманияDE-1", "de1.example.com", "", ""],
      ["ГерманияDE-1", "", "IPv6", "тот же сервер"],
      ["ГерманияDE-1", "", "через RU", "тот же сервер"],
    ]);
    // beside the code of the twin: no address either
    expect([box.querySelector(".a-kq .dom:not(.no)"), text(box.querySelector(".a-kq .dom.no"))]).toEqual([null, "IPv6тот же сервер"]);
  });

  it("a server whose IPv6 is only the way out has no mark: that is what has_ipv6 says", () => {
    const { box } = win(withTt([link({ has_ipv6: true }), link({ node_id: "nod_ams", country_code: "NL", place: "", url: "tt://?AAEB2" })]));
    expect(box.querySelector(".u-tag")).toBeNull();
  });

  it("the ways to one server with no link are still told apart by their marks", () => {
    const { rows } = win(withTt([link({ node_id: "nod_ams", url: "tt://?AAEB2" }), link(selfSigned), link({ ...selfSigned, ipv6: true }), link({ ...selfSigned, relay: true, via: "RU" })]));
    expect(rows.slice(1).map((r) => [text(r.querySelector(".u-tag")), text(r.querySelector(".dom.no")).endsWith("ссылки нет")])).toEqual([["", true], ["IPv6", true], ["через RU", true]]);
  });

  it("a server with no link: it is in the list and says so; in the place of the code, what to do", () => {
    const d = withTt([link(), link({ node_id: "nod_hel", country_code: "FI", place: "", ...selfSigned })]);
    const { box, rows } = win(d, { at: 1 });
    expect(text(rows[1]!.querySelector(".dom.no"))).toBe("ссылки нет");
    expect(text(box.querySelector(".t-no"))).toBe("Для этого сервера ссылки нетОн работает только в приложении Mistgate. Выберите другой серверНаписать в поддержку");
    expect(box.querySelector("[data-k=tt-write]")?.getAttribute("href")).toBe("https://t.me/example_support");
    expect(box.querySelector("[data-k=tt-open], [data-k=tt-copy], .u-qr, details")).toBeNull();
    // a page with no support: no button
    const alone = win(d, { at: 1 }, { support: "" }).box;
    expect(text(alone.querySelector(".t-no"))).toBe("Для этого сервера ссылки нетОн работает только в приложении Mistgate. Выберите другой сервер");
    expect(alone.querySelector("[data-k=tt-write]")).toBeNull();
  });

  it("opens on the first server that has a link", () => {
    const d = withTt([link(selfSigned), link({ node_id: "nod_ams", country_code: "NL", place: "", url: "tt://?AAEB2" })]);
    expect([href(win(d).box), href(win(d, { at: 0 }).box)]).toEqual(["tt://?AAEB2", undefined]);
  });

  it("no link at all: a small window that says the keys are being prepared, the app to install meanwhile, the support", () => {
    // servers that will never have a link: nothing to wait for and no app to install
    for (const [links, words, app] of [
      [[], "Ключи ещё готовятсяСсылок на серверы пока нет. Если они не появятся, напишите в поддержку", "Можно установить заранее"],
      [[link(selfSigned), link({ ...selfSigned, node_id: "nod_hel" })], "Ссылок TrustTunnel нетЭти серверы работают только в приложении Mistgate", ""],
    ] as const) {
      const { box, a } = win(withTt([...links]));
      expect(box.querySelector(".a-dlg")!.className).toBe("a-dlg tt sm");
      expect([text(box.querySelector(".t-none")), text(box.querySelector(".t-app .d"))]).toEqual([words, app]);
      expect(box.querySelector(".a-rl, .t-key, .u-qr, [data-k=tt-open]")).toBeNull();
      expect(box.querySelector(".a-f [data-k=tt-write].pri")).not.toBeNull();
      box.querySelector<HTMLButtonElement>("[data-k=modal-done]")!.click();
      expect(a.log).toEqual(['tt {"open":false}']);
    }
    const alone = win(withTt([]), {}, { support: "" }).box;
    expect([text(alone.querySelector(".t-none .d")), text(alone.querySelector(".a-f"))]).toEqual(["Ссылок на серверы пока нет. Они появятся здесь, когда будут готовы", "Готово"]);
  });

  it("where to get the app is always in sight, on the official page the project's README names", () => {
    expect(ttAppsUrl).toBe("https://github.com/TrustTunnel/TrustTunnel#clients");
    for (const d of [two(), withTt([link()]), withTt([])]) {
      const a = win(d).box.querySelector<HTMLAnchorElement>("[data-k=tt-get]")!;
      expect([a.getAttribute("href"), a.getAttribute("rel"), a.getAttribute("target"), text(a)]).toEqual([ttAppsUrl, "noopener noreferrer", "_blank", "Где взять приложение"]);
    }
  });

  it("a link too long for a code: no code and no fold, the server is still named, the buttons stay", () => {
    const { box } = win(withTt([link({ qr: null })]));
    expect([box.querySelector(".u-qr, details"), text(box.querySelector(".a-kq .tx")), href(box)]).toEqual([null, "СерверГерманияФранкфурт", "tt://?AAEB1"]);
  });

  it("closing it, by a button, the cross or Esc, asks for the same thing; it is not there while the subscription is not active", () => {
    const { box, a, c } = win(two());
    for (const k of ["modal-done", "modal-x"]) box.querySelector<HTMLButtonElement>(`[data-k=${k}]`)!.click();
    dialogClosed(c);
    expect(a.log).toEqual(['tt {"open":false}', 'tt {"open":false}', 'tt {"open":false}']);
    for (const f of [(d: MgData) => (d.user.status = "expired"), (d: MgData) => (d.trust_tunnel = null)]) expect(dialogOpen(win(data("trusttunnel", f)).c)).toBe(false);
  });
});

describe("a server with no address to show", () => {
  const server = (connections: object[], over: object = {}): ServerEntry => normalize({ servers: [{ id: "n", country_code: "EE", label: "Эстония", node_name: "est1", connections, ...over }] }).servers[0]!;
  const relay = (via: string) => ({ way: "link", relay: true, via });
  const v6 = { way: "link", ipv6: true };

  it("in the table: the only way in, when the data says it; silence when it does not", () => {
    const say = (x: ServerEntry) => serverNote(x, "ru");
    expect(say(server([relay("ru")]))).toBe("вход через узел в России");
    expect(say(server([relay("RU"), v6]))).toBe("вход через узел в России");
    expect(say(server([relay("KZ"), relay("RU")]))).toBe("вход через узел: Казахстан, Россия");
    expect(say(server([relay("")]))).toBe("вход через промежуточный узел");
    expect(say(server([v6]))).toBe("доступен только по IPv6");
    expect(say(server([relay("RU"), { way: "link" }]))).toBe(""); // a straight way, its address is not known
    expect(say(server([{ way: "key", profile_id: "p31" }]))).toBe(""); // a key does not tell which of the two it is
    expect(say(server([relay("RU")], { host: "est1.example.com" }))).toBe("");
    expect(say(server([relay("RU")], { node_name: "" }))).toBe(""); // the owner shows no address at all
  });

  it("in a list of links: a twin is 'the same server' only beside another way to it", () => {
    const at = (over: Partial<ServerPath>): ServerPath => ({ node_id: "n", ipv6: false, relay: false, via: "", ...over });
    const [own, six, ru, kz] = [at({}), at({ ipv6: true }), at({ relay: true, via: "RU" }), at({ relay: true, via: "KZ" })];
    const say = (l: ServerPath, all: ServerPath[]) => ((n) => n && [n.tag, n.text])(pathNote(l, all, "ru"));
    expect([say(own, [own, six, ru]), say(six, [own, six, ru]), say(ru, [own, six, ru])]).toEqual([null, ["IPv6", "тот же сервер"], ["через RU", "тот же сервер"]]);
    expect([say(six, [six]), say(ru, [ru])]).toEqual([["", "доступен только по IPv6"], ["", "вход через узел в России"]]);
    expect([say(ru, [ru, kz]), say(kz, [ru, kz])]).toEqual([["", "вход через узел в России"], ["", "вход через узел: Казахстан"]]);
    expect([say(six, [six, ru]), say(ru, [six, ru])]).toEqual([["IPv6", "тот же сервер"], ["через RU", "тот же сервер"]]);
    // links of an older panel name no server: none is taken for another's twin
    const old = [at({ node_id: "" }), at({ node_id: "", ipv6: true })];
    expect(say(old[1]!, old)).toEqual(["", "доступен только по IPv6"]);
  });
});

describe("the words of the key", () => {
  it("are in all five languages: every state of the row and of the window draws with none missing", () => {
    for (const lang of langs) {
      const seen = new Set<string>();
      const d = data("tt-twins");
      const none = data("trusttunnel-soon");
      const drawn: HTMLElement[] = [win(d, { at: 1, qr: true }, { lang }), win(data("tt-names"), { at: 2 }, { lang }), win(none, {}, { lang }), win(none, {}, { lang, support: "" })].map((x) => x.box);
      for (const x of ["trusttunnel", "trusttunnel-soon", "trusttunnel-disabled", "dev-kinds"]) drawn.push(view(data(x), state("windows", { tab: "devices" }, lang), actions()));
      for (const el of drawn) {
        expect(el.textContent, lang).not.toMatch(/undefined|\[object|NaN/);
        seen.add(text(el));
      }
      expect(seen.size, lang).toBe(drawn.length);
      // the visible word of a button is in its name (it is pressed by voice)
      const w = dict[lang];
      for (const [name, shown] of [[w.ttShowAria, w.showKey], [w.ttShowAria, w.showShort], [w.tgGoAria, w.tgGo]]) expect(name!.toLowerCase(), lang).toContain(shown!.toLowerCase());
    }
  });

  it("Persian: names of nodes and addresses keep their own direction, the words of a note the page's", () => {
    const { rows } = win(data("tt-names"), {}, { lang: "fa" });
    expect(text(rows[3]!.querySelector(".dom.no"))).toBe("ورود از طریق نودی در روسیه");
    expect(rows[0]!.querySelector(".dom")!.classList.contains("no")).toBe(false);
  });
});
