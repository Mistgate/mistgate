import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "./api";
import { dict, langs } from "./i18n";
import { fmtDate, normalize, tgInfo } from "./logic";
import { chatLanguage, notifySection, tgView } from "./notify";
import { countdown, tgActions, type TgApi } from "./notify-actions";
import { newTgState, type Ctx, type State } from "./state";
import { actions, data, state, text } from "./test-kit";
import type { Lang, MgData, TgChat, TgInfo } from "./types";
import { view } from "./view";

// The block "Notifications in Telegram": which state it is in and what each state says (the words of the board, in every language of
// the page), and what its calls do (the link, the wait for Telegram, the chats), against a fake of the page's endpoints.

const endpoint = "https://sub.example.com/k3xq8/tok/telegram";
const chat = (id: string, lang = "ru", muted = false): TgChat => ({ id, lang, muted, linked_unix: 1_796_000_000 });
const info = (over: Partial<TgInfo> = {}): TgInfo => ({ bot: "example_people_bot", limit: 3, chats: [], expires_in: 0, url: "", ...over });

const on = (d: MgData) => {
  d.tg_notify = { endpoint };
};
const ctx = (i: TgInfo | null, over: Partial<State["tg"]> = {}, lang: Lang = "ru", f: (d: MgData) => void = on): Ctx => {
  const d = data("first", f);
  const s = state("windows", { tab: "devices" }, lang);
  s.tg = { ...newTgState(), info: i, ...over };
  return { d, s, a: actions(), t: dict[lang], support: "" };
};
const block = (c: Ctx, now = Date.now()) => notifySection(c, now);
const kind = (el: HTMLElement | null) => el?.getAttribute("data-tg");

describe("which state the block is in", () => {
  it("not drawn without a bot, without the endpoint, before the panel has answered, or when the panel says there is no bot", () => {
    expect(block(ctx(info()))).not.toBeNull();
    expect(block(ctx(info(), {}, "ru", () => {}))).toBeNull(); // tg_notify null: self-service is off or the page cannot write
    expect(block(ctx(null))).toBeNull();
    expect(block(ctx(info({ bot: "" })))).toBeNull();
  });

  it("not connected, waiting (the link is in memory and has not run out), connected, and the link ran out", () => {
    const now = 1_000_000;
    const at = (i: TgInfo, over: Partial<State["tg"]> = {}) => tgView(ctx(i, over), now);
    expect(at(info())).toBe("off");
    expect(at(info(), { url: "https://t.me/b?start=x", until: now + 5000 })).toBe("wait");
    expect(at(info(), { url: "https://t.me/b?start=x", until: now - 1 })).toBe("off"); // the clock ran out before the timer noticed
    expect(at(info({ chats: [chat("utc_a")] }))).toBe("on");
    expect(at(info({ chats: [chat("utc_a")] }), { url: "https://t.me/b?start=x", until: now + 5000 })).toBe("wait"); // "connect another one"
    expect(at(info(), { expired: true })).toBe("exp");
    expect(at(info({ chats: [chat("utc_a")] }), { expired: true })).toBe("on"); // the chats stay in reach
  });

  it("a pending link whose address the page does not have (after a reload) is not a wait: the person asks for a new one", () => {
    expect(tgView(ctx(info({ expires_in: 600 })))).toBe("off");
  });
});

describe("what each state says (Russian, the words of the board)", () => {
  it("not connected: the privacy warning, the button, the example of the chat", () => {
    const el = block(ctx(info()))!;
    expect(el.getAttribute("aria-label")).toBe("Уведомления в Telegram");
    expect(text(el.querySelector(".u-tgn-hd b"))).toBe("Уведомления в Telegram");
    expect(text(el.querySelector(".u-tgn-p"))).toBe("Бот напишет, когда подходит конец срока, заканчивается трафик или не работают серверы");
    expect(text(el.querySelector(".u-tgn-w"))).toBe("Telegram будет знать, что вы пользуетесь этим сервисом");
    expect(text(el.querySelector(".u-tgn-a .u-btn"))).toBe("Подключить Telegram");
    expect(text(el.querySelector(".u-tgn-chat .who"))).toBe("@example_people_botПример");
    expect(el.querySelector(".u-tgn-chat")?.getAttribute("aria-hidden")).toBe("true");
    expect([...el.querySelectorAll(".u-tgn-chat .bb")].map(text)).toEqual([
      "Доступ закончится через 3 дня, 14 декабря. Чтобы продлить, напишите тому, кто вас подключил",
      "Потрачено 80% трафика: 80 ГБ из 100 ГБ. Новый период начнётся 1 января",
      "Есть проблемы с доступом. Уже чиним, напишем, когда заработает",
    ]);
  });

  it("the button asks for a link", () => {
    const c = ctx(info());
    block(c)!.querySelector<HTMLButtonElement>("[data-k=tg-link]")!.click();
    expect((c.a as ReturnType<typeof actions>).log).toEqual(["tg-link"]);
  });

  it("waiting: the one-time link opens Telegram in a new tab, the time left, cancel", () => {
    const now = 5_000_000;
    const c = ctx(info(), { url: "https://t.me/example_people_bot?start=abc", until: now + 872_000, ttl: 15 });
    const el = block(c, now)!;
    expect(text(el.querySelector(".u-tgn-st"))).toBe("Ждём Telegram");
    expect(text(el.querySelector(".u-tgn-p"))).toBe("Откройте бота и нажмите «Запустить». Ссылка одноразовая и работает 15 минут");
    expect(text(el.querySelector(".u-tgn-t"))).toBe("осталось14:32");
    expect(el.querySelector("[data-tg-left]")?.getAttribute("dir")).toBe("ltr");
    const open = el.querySelector<HTMLAnchorElement>("a[data-k=tg-open]")!;
    expect([open.getAttribute("href"), open.target, open.rel, text(open)]).toEqual(["https://t.me/example_people_bot?start=abc", "_blank", "noopener noreferrer", "Открыть Telegram"]);
    expect(text(el.querySelector("[data-k=tg-cancel]"))).toBe("Отмена");
    expect([...el.querySelectorAll(".u-tgn-chat .bb")].map(text)).toEqual(["/start", ""]); // the person's /start and the typing dots
    el.querySelector<HTMLButtonElement>("[data-k=tg-cancel]")!.click();
    expect((c.a as ReturnType<typeof actions>).log).toEqual(["tg-cancel"]);
  });

  it("the link ran out: it says so and offers a new one", () => {
    const el = block(ctx(info(), { expired: true }))!;
    expect(text(el.querySelector(".u-tgn-st"))).toBe("Ссылка устарела");
    expect(text(el.querySelector(".u-tgn-p"))).toBe("Ссылка работала 15 минут и больше не подойдёт. Получите новую");
    expect(text(el.querySelector("[data-k=tg-link]"))).toBe("Новая ссылка");
    expect(text(el.querySelector(".u-tgn-sil"))).toBe("Бот не отвечает: ссылка устарела");
  });

  it("connected: how many of how many, a row for each chat, the commands, no way to add one over the limit", () => {
    const rows = [chat("utc_a", "ru"), chat("utc_b", "en", true)];
    const el = block(ctx(info({ chats: rows })))!;
    expect(text(el.querySelector(".u-tgn-st"))).toBe("Подключено 2 из 3");
    const r = [...el.querySelectorAll<HTMLElement>(".u-tgn-r")];
    expect(r.map((x) => [text(x.querySelector(".u-tgn-lc")), text(x.querySelector(".u-tgn-rn b")), text(x.querySelector(".u-tgn-rn em"))])).toEqual([
      ["RU", "Telegram · русский", `с ${fmtDate(1_796_000_000, "ru")}`],
      ["EN", "Telegram · английский", `с ${fmtDate(1_796_000_000, "ru")}`],
    ]);
    expect(r.map((x) => x.querySelector("[role=switch]")?.getAttribute("aria-checked"))).toEqual(["true", "false"]); // announcements are on unless muted
    expect(r.map((x) => text(x.querySelector(".u-tgn-sw span")))).toEqual(["Объявления", "Объявления"]);
    expect(r.map((x) => text(x.querySelector(".u-btn")))).toEqual(["Отключить", "Отключить"]);
    expect(text(el.querySelector("[data-k=tg-link]"))).toBe("Подключить ещё один");
    expect(text(el.querySelector(".u-tgn-cmd"))).toBe("В чате с ботом: /stop — отключить этот чат, /mute — без объявлений");
    expect(text(el.querySelector(".u-tgn-chat .bb"))).toBe("Готово, уведомления подключены. Этот бот никогда не присылает ссылок и ничего не спрашивает. /stop — отключить этот чат, /mute — без объявлений");

    const full = block(ctx(info({ limit: 2, chats: rows })))!;
    expect(text(full.querySelector(".u-tgn-st"))).toBe("Подключено 2 из 2");
    expect(full.querySelector("[data-k=tg-link]")).toBeNull();
  });

  it("the switch turns announcements off (when they are on) or on, and Disconnect names the chat", () => {
    const c = ctx(info({ chats: [chat("utc_a", "ru"), chat("utc_b", "en", true)] }));
    const el = block(c)!;
    el.querySelector<HTMLButtonElement>("[data-k=tg-mute-utc_a]")!.click();
    el.querySelector<HTMLButtonElement>("[data-k=tg-mute-utc_b]")!.click();
    el.querySelector<HTMLButtonElement>("[data-k=tg-off-utc_b]")!.click();
    expect((c.a as ReturnType<typeof actions>).log).toEqual(["tg-mute utc_a true", "tg-mute utc_b false", "tg-unlink utc_b"]);
    expect(el.querySelector("[data-k=tg-off-utc_b]")?.getAttribute("aria-label")).toBe("Отключить: Telegram · английский");
  });

  it("a call in flight turns the controls off; a failure is said under the block", () => {
    const busy = block(ctx(info({ chats: [chat("utc_a")] }), { busy: "mute:utc_a" }))!;
    expect([...busy.querySelectorAll<HTMLButtonElement>("button")].every((b) => b.disabled)).toBe(true);
    const el = block(ctx(info({ chats: [chat("utc_a")] }), { error: { code: "chat_limit", retryMin: 0 } }))!;
    expect(text(el.querySelector(".note.bad"))).toBe("Подключено максимум чатов: 3. Отключите один из них и попробуйте снова.");
    expect(el.querySelector(".note.bad")?.getAttribute("role")).toBe("alert");
  });
});

describe("every language of the page", () => {
  it.each(langs)("%s: every state has all its words, the page's direction and no leftover placeholder", (lang) => {
    const now = 9_000_000;
    const states: [string, TgInfo, Partial<State["tg"]>][] = [
      ["off", info(), {}],
      ["wait", info(), { url: "https://t.me/b?start=x", until: now + 60_000 }],
      ["exp", info(), { expired: true }],
      ["on", info({ chats: [chat("utc_a", "ru"), chat("utc_b", "zh")] }), {}],
    ];
    for (const [want, i, over] of states) {
      const el = block(ctx(i, { ...over, error: { code: "chat_limit", retryMin: 0 } }, lang), now)!;
      expect(kind(el)).toBe(want);
      const all = text(el);
      expect(all).not.toMatch(/undefined|NaN|\{|\}/);
      expect(el.querySelector(".u-tgn-hd b")!.textContent!.length).toBeGreaterThan(3);
      expect(text(el.querySelector(".note.bad")).length).toBeGreaterThan(10);
    }
    // the example of the chat is in the page's language
    const off = block(ctx(info(), {}, lang))!;
    expect([...off.querySelectorAll(".u-tgn-chat .bb")].map((b) => b.getAttribute("lang"))).toEqual([lang === "zh" ? "zh-CN" : lang, lang === "zh" ? "zh-CN" : lang, lang === "zh" ? "zh-CN" : lang]);
    expect(dict[lang].tgnMsgWelcome).toContain("/stop");
    expect(dict[lang].tgnCmd).toContain("/mute");
  });

  it("the other languages say the same things as Russian (the privacy warning, the commands)", () => {
    for (const lang of langs) {
      const t = dict[lang];
      expect(t.tgnWarn.length).toBeGreaterThan(10);
      expect(t.tgnCmd).toMatch(/\/stop[\s\S]*\/mute/);
      expect(t.tgnMsgDown).not.toBe("");
    }
    expect(text(block(ctx(info(), {}, "en"))!.querySelector(".u-tgn-w"))).toBe("Telegram will know you use this service");
    expect(text(block(ctx(info({ chats: [chat("utc_a", "ru")] }), {}, "zh"))!.querySelector(".u-tgn-rn b"))).toBe("Telegram · 俄语");
    expect(chatLanguage("pt", "en")).toBe("Portuguese");
    expect(chatLanguage("", "en")).toBe("");
  });
});

describe("on the page", () => {
  it("the devices tab carries it under the list; the other tabs and a page without the block do not", () => {
    const d = data("first", on);
    const st = state("windows", { tab: "devices" });
    st.tg = { ...newTgState(), info: info() };
    const el = view(d, st, actions());
    const tg = el.querySelector(".u-tgn");
    expect(tg).not.toBeNull();
    expect(el.querySelector(".u-dvl")!.nextElementSibling).toBe(tg);
    const servers = state("windows", { tab: "servers" });
    servers.tg = st.tg;
    expect(view(d, servers, actions()).querySelector(".u-tgn")).toBeNull();
    expect(view(data("first"), st, actions()).querySelector(".u-tgn")).toBeNull();
  });

  it("the page data switches the block on only with a real endpoint", () => {
    expect(normalize({ tg_notify: { endpoint } }).tg_notify).toEqual({ endpoint });
    for (const raw of [{}, { tg_notify: null }, { tg_notify: { endpoint: "" } }, { tg_notify: "x" }]) expect(normalize(raw).tg_notify).toBeNull();
  });
});

describe("the answer of the panel", () => {
  it("is read defensively, and keeps only a t.me link", () => {
    expect(tgInfo(null)).toEqual({ bot: "", limit: 0, chats: [], expires_in: 0, url: "" });
    expect(tgInfo({ bot: "b", limit: 3, expires_in: 12.9, url: "https://t.me/b?start=x", chats: [{ id: "utc_a", lang: "ru", muted: true, linked_unix: 5 }, { lang: "en" }] })).toEqual({
      bot: "b",
      limit: 3,
      expires_in: 12,
      url: "https://t.me/b?start=x",
      chats: [{ id: "utc_a", lang: "ru", muted: true, linked_unix: 5 }],
    });
    expect(tgInfo({ url: "javascript:alert(1)" }).url).toBe("");
    expect(tgInfo({ url: "https://t.me.evil.example/x" }).url).toBe("");
  });

  it("the countdown is minutes and seconds", () => {
    expect([0, -5, 1, 999, 1000, 59_000, 872_000, 900_000].map(countdown)).toEqual(["0:00", "0:00", "0:01", "0:01", "0:01", "0:59", "14:32", "15:00"]);
  });
});

// ---- the calls ----

type Fake = TgApi & { calls: string[]; info: TgInfo; fail?: ApiError; next: (i: TgInfo) => void };
function fakeApi(start: TgInfo = info()): Fake {
  const f: Fake = {
    calls: [],
    info: start,
    next: (i) => (f.info = i),
    tgState: async () => (f.fail ? Promise.reject(f.fail) : (f.calls.push("state"), { ...f.info, url: "" })),
    tgLink: async () => {
      if (f.fail) throw f.fail;
      f.calls.push("link");
      f.info = { ...f.info, expires_in: 900 };
      return { ...f.info, url: "https://t.me/example_people_bot?start=code123" };
    },
    tgCancel: async () => {
      f.calls.push("cancel");
      f.info = { ...f.info, expires_in: 0 };
      return { ...f.info };
    },
    tgUnlink: async (_u, id) => {
      f.calls.push(`unlink ${id}`);
      f.info = { ...f.info, chats: f.info.chats.filter((c) => c.id !== id) };
      return { ...f.info };
    },
    tgMute: async (_u, id, muted) => {
      f.calls.push(`mute ${id} ${muted}`);
      f.info = { ...f.info, chats: f.info.chats.map((c) => (c.id === id ? { ...c, muted } : c)) };
      return { ...f.info };
    },
  };
  return f;
}

const settle = async () => {
  for (let i = 0; i < 5; i++) await Promise.resolve();
};

function rig(api: TgApi, f: (d: MgData) => void = on) {
  const d = data("first", f);
  const st = { tg: newTgState() };
  const clock = { t: 1_000_000 };
  const renders = { n: 0 };
  const lockedCalls = { n: 0 };
  const a = tgActions({ data: d, st, render: () => renders.n++, api, locked: () => lockedCalls.n++, now: () => clock.t, pollMs: 4000 });
  return { a, st, clock, renders, lockedCalls };
}

describe("what the block does", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("reads the block once; a block that cannot be read is not drawn", async () => {
    const api = fakeApi(info({ chats: [chat("utc_a")] }));
    const { a, st, renders } = rig(api);
    a.read();
    await settle();
    expect(st.tg.info?.chats.map((c) => c.id)).toEqual(["utc_a"]);
    expect(renders.n).toBe(1);

    const bad = rig(Object.assign(fakeApi(), { tgState: () => Promise.reject(new ApiError(0, "network")) }));
    bad.a.read();
    await settle();
    expect(bad.st.tg.info).toBeNull();
    expect(bad.lockedCalls.n).toBe(0);

    const lock = rig(Object.assign(fakeApi(), { tgState: () => Promise.reject(new ApiError(401, "locked")) }));
    lock.a.read();
    await settle();
    expect(lock.lockedCalls.n).toBe(1);

    const none = rig(fakeApi(), () => {});
    none.a.read();
    expect(none.st.tg.info).toBeNull(); // no endpoint, no call
  });

  it("a link starts the wait: the address is kept in memory, the clock follows the panel, the page looks every few seconds", async () => {
    const api = fakeApi(info({ chats: [chat("utc_a")] }));
    const { a, st, clock, renders } = rig(api);
    a.link();
    await settle();
    expect(st.tg).toMatchObject({ url: "https://t.me/example_people_bot?start=code123", until: clock.t + 900_000, before: ["utc_a"], ttl: 15, expired: false, busy: "" });
    expect(renders.n).toBe(2); // busy, then the answer

    await vi.advanceTimersByTimeAsync(4000);
    expect(api.calls).toEqual(["link", "state"]);
    await vi.advanceTimersByTimeAsync(8000);
    expect(api.calls).toEqual(["link", "state", "state", "state"]);
  });

  it("the person links the chat in Telegram: the next look sees it and the wait ends in the connected state", async () => {
    const api = fakeApi();
    const { a, st } = rig(api);
    a.link();
    await settle();
    api.next(info({ chats: [chat("utc_new", "en")], expires_in: 0 }));
    await vi.advanceTimersByTimeAsync(4000);
    expect(st.tg).toMatchObject({ url: "", until: 0, expired: false });
    expect(st.tg.info?.chats.map((c) => c.id)).toEqual(["utc_new"]);
    const before = api.calls.length;
    await vi.advanceTimersByTimeAsync(20_000);
    expect(api.calls.length).toBe(before); // the timers stopped with the wait
  });

  it("a link that is gone and made no chat is an expired one", async () => {
    const api = fakeApi();
    const { a, st } = rig(api);
    a.link();
    await settle();
    api.next(info({ expires_in: 0 }));
    await vi.advanceTimersByTimeAsync(4000);
    expect(st.tg).toMatchObject({ url: "", expired: true });
  });

  it("the countdown runs on the page's clock and the wait ends when it reaches zero, with a last look at the chats", async () => {
    const api = fakeApi();
    const { a, st, clock } = rig(api);
    document.body.innerHTML = '<b data-tg-left="">15:00</b>';
    a.link();
    await settle();
    clock.t += 872_000;
    a.tick();
    expect(document.querySelector("[data-tg-left]")!.textContent).toBe("0:28");
    clock.t += 28_000;
    api.calls.length = 0;
    a.tick();
    await settle();
    expect(st.tg).toMatchObject({ url: "", expired: true });
    expect(api.calls).toEqual(["state"]); // a chat linked in the last second still shows
  });

  it("a tab nobody looks at does not ask", async () => {
    const api = fakeApi();
    const { a } = rig(api);
    a.link();
    await settle();
    Object.defineProperty(document, "hidden", { value: true, configurable: true });
    await vi.advanceTimersByTimeAsync(12_000);
    expect(api.calls).toEqual(["link"]);
    Object.defineProperty(document, "hidden", { value: false, configurable: true });
    await vi.advanceTimersByTimeAsync(4000);
    expect(api.calls).toContain("state");
  });

  it("cancel withdraws the link and ends the wait", async () => {
    const api = fakeApi();
    const { a, st } = rig(api);
    a.link();
    await settle();
    a.cancel();
    await settle();
    expect(api.calls).toEqual(["link", "cancel"]);
    expect(st.tg).toMatchObject({ url: "", until: 0, expired: false });
    await vi.advanceTimersByTimeAsync(20_000);
    expect(api.calls).toEqual(["link", "cancel"]);
  });

  it("disconnects a chat and switches its announcements; the answer replaces the page's copy; one call at a time", async () => {
    const api = fakeApi(info({ chats: [chat("utc_a"), chat("utc_b")] }));
    const { a, st } = rig(api);
    a.read();
    await settle();
    a.mute("utc_a", true);
    a.mute("utc_b", true); // dropped: the first is still in flight
    await settle();
    expect(api.calls).toEqual(["state", "mute utc_a true"]);
    expect(st.tg.info?.chats.map((c) => c.muted)).toEqual([true, false]);
    a.unlink("utc_a");
    await settle();
    expect(st.tg.info?.chats.map((c) => c.id)).toEqual(["utc_b"]);
    expect(st.tg.busy).toBe("");
  });

  it("a refusal is kept as its code and the minutes to wait; a lost password goes to the password form", async () => {
    const api = fakeApi();
    const { a, st, lockedCalls } = rig(api);
    api.fail = new ApiError(409, "chat_limit");
    a.link();
    await settle();
    expect(st.tg.error).toEqual({ code: "chat_limit", retryMin: 0 });
    expect(st.tg.url).toBe("");
    api.fail = new ApiError(429, "too_many_requests", 125);
    a.link();
    await settle();
    expect(st.tg.error).toEqual({ code: "too_many_requests", retryMin: 3 });
    api.fail = new ApiError(0, "network");
    a.link();
    await settle();
    expect(st.tg.error?.code).toBe("network");
    api.fail = new ApiError(401, "locked");
    a.link();
    await settle();
    expect(lockedCalls.n).toBe(1);
  });
});
