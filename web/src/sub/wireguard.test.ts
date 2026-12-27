// @vitest-environment jsdom
import { describe, expect, it, vi } from "vitest";
import { amzActions, type Api } from "./amz-actions";
import { ApiError, type Answer } from "./api";
import { sampleWgQr } from "./dev-data";
import { dialogClosed, dialogOpen, dialogView } from "./dialogs";
import { dict, langs } from "./i18n";
import { awgConfig, isReturning, normalize, wgOnly } from "./logic";
import type { Ctx } from "./state";
import { actions, data, state, text } from "./test-kit";
import type { MgData } from "./types";
import { view } from "./view";

// The plain WireGuard keys on the person's own page, after the boards V2Wg*: the rows, the window of a key in each of its states, the
// question of an old file, and what the buttons ask of the panel. A person never makes or replaces one.

const file = (cc: string, over: object = {}) => awgConfig({ node_id: `nod_${cc}`, label: cc, country_code: cc, version: "wg", conf: `conf ${cc}`, filename: `mistgate-${cc.toLowerCase()}.conf`, qr: sampleWgQr, ...over });
const ok = (...configs: Answer["configs"]): Answer => ({ configs });

/** The page with real actions over a fake panel. */
function page(name = "wireguard", over: Partial<Api> = {}, f: (d: MgData) => void = () => {}) {
  const d = data(name, f);
  const s = state("windows", { tab: "devices" });
  const api = {
    addDevice: vi.fn(),
    getConfigs: vi.fn(async () => ok(file("DE"))),
    rotateKey: vi.fn(),
    revokeDevice: vi.fn(async () => {}),
    renameDevice: vi.fn(async () => ok()),
    ...over,
  } as unknown as { [K in keyof Api]: ReturnType<typeof vi.fn> };
  const pressed: string[] = [];
  const a = actions();
  a.amz = amzActions({ data: d, st: s, render: () => {}, api: api as unknown as Api, reveal: () => {}, press: (k) => pressed.push(k) });
  const c = (): Ctx => ({ d, s, a, t: dict[s.lang], support: d.options.show_support ? d.support_url : "" });
  const win = () => {
    const el = document.createElement("div");
    if (dialogOpen(c())) for (const k of dialogView(c()).content) if (k instanceof Node) el.append(k);
    return el;
  };
  const row = (id: string) => view(d, s, a).querySelector<HTMLElement>(`#amz-row-${id}`);
  const settle = () => new Promise((r) => setTimeout(r));
  return { d, s, a, api, c, win, row, pressed, settle };
}
const click = (el: Element, k: string) => el.querySelector<HTMLElement>(`[data-k="${k}"]`)!.click();

describe("the data", () => {
  it("an older panel sends no list; a broken one is read as far as it goes", () => {
    expect(normalize({}).wireguard).toEqual([]);
    expect(normalize({ wireguard: "x" }).wireguard).toEqual([]);
    expect(normalize({ wireguard: [null, { label: "no id" }, { id: "w", label: 5, stale: "yes" }] }).wireguard).toEqual([
      { id: "w", platform: "", label: "", last_handshake_unix: 0, online: false, stale: false },
    ]);
  });

  it("without keys the page has nothing about WireGuard", () => {
    const p = page("return");
    expect(view(p.d, p.s, p.a).textContent).not.toContain("WireGuard");
    expect(isReturning(p.d, false)).toBe(true);
  });
});

describe("the rows", () => {
  it("a working key: the button and 'more'; the group stands after the AmneziaVPN keys", () => {
    const p = page("wireguard", {}, (d) => ((d.access.trust_tunnel = true), (d.trust_tunnel = { links: [] })));
    const r = p.row("w1")!;
    expect([...r.querySelectorAll("button")].map((b) => b.dataset.k)).toEqual(["wg-show-w1", "amz-more-w1"]);
    expect(text(r.querySelector(".nm"))).toBe("Домашний роутер");
    expect([...view(p.d, p.s, p.a).querySelectorAll(".u-dvgh h3")].map((x) => text(x)).slice(-2)).toEqual(["WireGuard", "TrustTunnel"]);
    p.s.devicesOpen = ["wg"]; // four of them fold to three
    expect(text(p.row("w2")!)).toContain("ещё не подключалось");
  });

  it("an old file: the mark and its own button, which asks first", () => {
    const p = page();
    expect(text(p.row("w3")!.querySelector(".mk"))).toBe("нужен новый файл");
    click(p.row("w3")!, "wg-show-w3");
    expect(text(p.win())).toContain("Нужен новый файл для «Приставка в гостиной»");
    expect(p.api.getConfigs).not.toHaveBeenCalled();
  });

  it.each([
    ["wireguard-off", "покажем после продления"],
    ["wireguard-disabled", "когда подписку снова включат"],
    ["wireguard-quota", ""],
  ])("%s: the key is kept, not shown; it can be renamed and removed", (name, words) => {
    const p = page(name);
    const r = p.row("w1")!;
    expect([...r.querySelectorAll("button")].map((b) => b.dataset.k)).toEqual(["amz-more-w1"]);
    if (words) expect(text(r)).toContain(words);
    else expect(text(r)).not.toMatch(/продления|включат/);
    p.a.amz.menu("w1");
    expect([...p.win().querySelectorAll(".a-act")].map((x) => (x as HTMLElement).dataset.k)).toEqual(["dlg-m-ren", "dlg-m-del"]);
    p.s.amz.open = "w1";
    p.s.amz.menu = null;
    expect(dialogOpen(p.c())).toBe(false);
  });

  it("no address to call (self-service off, the admin's preview): nothing to press", () => {
    const p = page("wireguard", {}, (d) => (d.devices_endpoint = ""));
    expect(p.row("w1")!.querySelectorAll("button")).toHaveLength(0);
    p.a.amz.show("w1");
    expect(dialogOpen(p.c())).toBe(false);
    expect(p.api.getConfigs).not.toHaveBeenCalled();
  });
});

describe("the window of a key", () => {
  it("opens at once, keeps the place of the code, then has the code, the file and the steps", async () => {
    const p = page();
    click(p.row("w1")!, "wg-show-w1");
    expect(p.win().querySelector(".wg-q.ld")).not.toBeNull();
    expect(p.win().querySelector<HTMLButtonElement>("[data-k=wg-dl]")!.disabled).toBe(true);
    await p.settle();
    expect(p.api.getConfigs).toHaveBeenCalledWith(p.d.devices_endpoint, "w1");
    const w = p.win();
    expect(w.querySelector(".u-qr.wg-q svg")!.getAttribute("viewBox")).toBe(`0 0 ${sampleWgQr.n} ${sampleWgQr.n}`);
    expect([...w.querySelectorAll(".wg-st li span:last-child")].map((x) => text(x))).toEqual(["Скачайте файл", "Откройте настройки WireGuard на роутере", "Загрузите файл"]);
    expect(w.querySelector(".a-rl")).toBeNull();
    click(w, "wg-dl");
    expect(p.a.log).toContain("download mistgate-de.conf");
    expect(text(w.querySelector("[data-k=wg-dl]"))).toBe("Файл скачан");
    dialogClosed(p.c());
    expect(dialogOpen(p.c())).toBe(false);
  });

  it("several servers: a list, and each has its own file", async () => {
    const p = page("wireguard", { getConfigs: async () => ok(file("DE"), file("NL")) });
    p.a.amz.show("w1");
    await p.settle();
    expect(text(p.win())).toContain("На каждый сервер свой файл");
    click(p.win(), "wg-node-1");
    click(p.win(), "wg-dl");
    expect(p.a.log).toContain("download mistgate-nl.conf");
  });

  it("the head is the board's: the quiet name, then the country and its address; no word above it and no count on the list", async () => {
    const two = page("wireguard-names", { getConfigs: vi.fn(async () => ok(file("DE", { node_id: "nod_fra" }), file("NL", { node_id: "nod_ams" }))) });
    two.a.amz.show("w1");
    await two.settle();
    const lines = (w: Element) => [...w.querySelectorAll(".wg-i p")].map((x) => text(x));
    expect(lines(two.win())).toEqual(["Домашний роутер", expect.stringContaining("Германия"), "de1.example.com"]);
    expect(text(two.win().querySelector(".a-rcol .a-lbl"))).toBe("Сервер");
    expect([...two.win().querySelectorAll(".a-ri .dom")].map((x) => text(x))).toEqual(["de1.example.com", "nl1.example.com"]);

    const one = page("wireguard-only", { getConfigs: vi.fn(async () => ok(file("DE", { node_id: "nod_fra" }))) });
    one.a.amz.show("w1");
    await one.settle();
    expect(lines(one.win())).toEqual(["Домашний роутер", expect.stringContaining("Германия")]); // the owner hides the addresses here
  });

  it("a key too long for a code says so, and a phone is not told to scan", async () => {
    const p = page("wireguard", { getConfigs: async () => ok(file("DE", { qr: null })) });
    p.a.amz.show("w4");
    await p.settle();
    expect(text(p.win())).toContain("Ключ слишком длинный для QR-кода. Скачайте файл");
    expect(text(p.win())).toContain("Выберите файл");
    expect(text(p.win())).not.toContain("Отсканируйте");
  });

  it("the file did not come: the reason and 'Retry', which asks again", async () => {
    const answers: (() => Promise<Answer>)[] = [() => Promise.reject(new ApiError(0, "network")), () => Promise.reject(new ApiError(409, "no_inbound")), async () => ok(file("DE"))];
    const p = page("wireguard", { getConfigs: () => answers.shift()!() });
    p.a.amz.show("w1");
    await p.settle();
    expect(text(p.win())).toContain("Проверьте интернет и попробуйте ещё раз");
    click(p.win(), "wg-retry");
    await p.settle();
    expect(text(p.win())).toContain("Этот вариант пока нигде не запущен");
    click(p.win(), "wg-retry");
    await p.settle();
    expect(p.win().querySelector(".u-qr")).not.toBeNull();
  });

  it("only these keys: the page opens on the devices; with any other way to connect it does not", () => {
    expect(wgOnly(data("wireguard-only"))).toBe(true);
    for (const way of ["happ", "amnezia", "trust_tunnel"] as const) expect(wgOnly(data("wireguard-only", (d) => (d.access[way] = true))), way).toBe(false);
    expect(wgOnly(data("wireguard-only", (d) => (d.wireguard = [])))).toBe(false);
  });

  it("no server gave a file: the window says so and 'Retry' asks the panel again", async () => {
    const answers = [ok(), ok(file("DE"))];
    const p = page("wireguard", { getConfigs: async () => answers.shift()! });
    p.a.amz.show("w1");
    await p.settle();
    expect(text(p.win())).toContain("Сервер ещё настраивается");
    click(p.win(), "wg-retry");
    await p.settle();
    expect(p.win().querySelector(".u-qr")).not.toBeNull();
  });

  it("a window closed while the file is on its way does not come back", async () => {
    const p = page();
    p.a.amz.show("w1");
    dialogClosed(p.c());
    await p.settle();
    expect(dialogOpen(p.c())).toBe(false);
  });

  it.each([
    ["an AmneziaVPN key, when the person may make one", () => {}, "[data-k=wg-awg]"],
    ["the support, when not", (d: MgData) => (d.access.amnezia = false), "a[data-k=wg-write]"],
    ["nothing but the line, without a support address", (d: MgData) => ((d.access.amnezia = false), (d.options.show_support = false)), null],
  ])("blocked networks: %s", async (_n, f, sel) => {
    const p = page("wireguard", {}, f);
    p.a.amz.show("w1");
    await p.settle();
    const line = p.win().querySelector(".wg-no")!;
    expect(text(line)).toContain("Некоторые сети блокируют WireGuard");
    expect(line.querySelectorAll("a, button")).toHaveLength(sel ? 1 : 0);
    if (sel) expect(line.querySelector(sel)).not.toBeNull();
  });
});

describe("what can be done with a key", () => {
  it("the new file: fetched, the row is not marked any more, the window opens and the file is downloaded", async () => {
    const p = page();
    p.a.amz.stale("w3");
    click(p.win(), "dlg-yes");
    await p.settle();
    expect(p.pressed).toEqual(["wg-dl"]);
    expect(p.win().querySelector(".u-qr.wg-q")).not.toBeNull();
    expect(p.row("w3")!.querySelector(".mk")).toBeNull();
  });

  it("the new file of a key with several servers: the person picks the server, nothing is downloaded by itself", async () => {
    const p = page("wireguard", { getConfigs: async () => ok(file("DE"), file("NL")) });
    p.a.amz.stale("w3");
    click(p.win(), "dlg-yes");
    await p.settle();
    expect(p.pressed).toEqual([]);
    expect(p.win().querySelectorAll(".a-ri")).toHaveLength(2);
  });

  it("the window closed while the new file is on its way: nothing opens, nothing is downloaded, the mark stays", async () => {
    const p = page();
    p.a.amz.stale("w3");
    click(p.win(), "dlg-yes");
    dialogClosed(p.c());
    await p.settle();
    expect([dialogOpen(p.c()), p.pressed]).toEqual([false, []]);
    expect(p.row("w3")!.querySelector(".mk")).not.toBeNull();
  });

  it("the new file did not come: the question stays and says why, the mark too", async () => {
    const p = page("wireguard", { getConfigs: () => Promise.reject(new ApiError(0, "network")) });
    p.a.amz.stale("w3");
    click(p.win(), "dlg-yes");
    await p.settle();
    expect(p.pressed).toEqual([]);
    expect(text(p.win())).toContain("Проверьте интернет и попробуйте ещё раз");
    expect(p.row("w3")!.querySelector(".mk")).not.toBeNull();
  });

  it("the menu never offers to replace the key; the name and the removal go to the page's devices address", async () => {
    const p = page();
    p.a.amz.menu("w1");
    expect([...p.win().querySelectorAll(".a-act")].map((x) => (x as HTMLElement).dataset.k)).toEqual(["dlg-m-show", "dlg-m-ren", "dlg-m-del"]);
    p.a.amz.renameStart("w1");
    p.a.amz.renameInput(" Дача ");
    p.a.amz.renameSave();
    await p.settle();
    expect(p.api.renameDevice).toHaveBeenCalledWith(p.d.devices_endpoint, "w1", "Дача");
    expect(text(p.row("w1")!.querySelector(".nm"))).toBe("Дача");
    p.a.amz.ask({ id: "w1", kind: "remove" });
    expect(text(p.win())).toContain("Новый сможет выдать только владелец");
    const used = p.d.user.devices_used;
    click(p.win(), "dlg-yes");
    await p.settle();
    expect(p.api.revokeDevice).toHaveBeenCalledWith(p.d.devices_endpoint, "w1");
    expect([p.row("w1"), p.d.user.devices_used]).toEqual([null, used - 1]);
    expect(p.api.addDevice).not.toHaveBeenCalled();
    expect(p.api.rotateKey).not.toHaveBeenCalled();
  });
});

it("every language has its own words", () => {
  for (const l of langs) {
    const t = dict[l];
    expect(t.wgStaleT("NAS")).toContain("NAS");
    expect([t.wgPhone(true), t.wgPc, t.wgDevice(true), t.wgDevice(false)].every((x) => x.length === 3 && x.every(Boolean))).toBe(true);
    if (l !== "en") expect([t.wgStale, t.wgFile, t.wgBlocked]).not.toEqual([dict.en.wgStale, dict.en.wgFile, dict.en.wgBlocked]);
  }
});
