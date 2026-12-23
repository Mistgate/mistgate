import type { QueryClient } from "@tanstack/react-query";
import { langs } from "@/i18n";
import { userNotify } from "@/lib/api";
import { noticeSettingsQuery, peopleBotQuery, personChatsQuery, personHistoryQuery, personOffQuery, type HistoryFilter, type HistoryItem, type PersonChats } from "@/lib/usernotify";
import { SAMPLES } from "./dev-kit-people-notify-samples";
import type { DetailN } from "./users/model";
import type { UserNotifyDemo } from "./users/user-notify";

// Development only. The scenes of the person's tab "Notifications" (the board's PnNt, view "user"): `&tab=notify&nt=<state>[.<what>…]`.
// state: u0 (no bot for people) | u1 (not linked, nothing sent yet) | u2 (a link handed out, the countdown) | u3 (two chats, the history) |
//   u4 (every place taken). what: reload (u2 after a reload: the link is gone, the time it works until stays) | nd (the history's
//   "Not delivered") | fine (nothing failed) | limit | add | unlink (the windows) | own (alice's own chat limit).
// The devices of alice get the app's states of the board: the computer gets the events, the iPhone has them off in the phone, the Pixel has
// an old app, the keys have no app.

const NOW = Math.floor(Date.now() / 1000);
const D = 86_400;
const mods = (nt: string) => new Set(nt.split(".").filter(Boolean));
const look = (m: ReadonlySet<string>) => ["u0", "u1", "u2", "u3", "u4"].find((u) => m.has(u)) ?? "u3";

/** A moment of a day `ago` days back at hh:mm, never later than a minute ago (the board's 14:05 today may not have come yet). */
function at(ago: number, h: number, min: number) {
  const d = new Date();
  d.setHours(h, min, 0, 0);
  d.setDate(d.getDate() - ago);
  return Math.min(Math.floor(d.getTime() / 1000), NOW - 60 * (ago === 0 ? 25 : 1));
}

/** alice's devices with the app's states of the board. */
export function withAppStates(d: DetailN): DetailN {
  const app: Record<string, string> = { dev_pc: "on", dev_ph: "off", dev_px: "", dev_rt: "" };
  return { ...d, devices: d.devices.map((v) => (v.id in app ? { ...v, enrolled: true, appNotify: app[v.id]! } : { ...v, enrolled: false, appNotify: "" })) };
}

const LINK = "https://t.me/example_people_bot?start=7Qk2Xb4vR8mZ9";
const LEFT = 14 * 60 + 32; // the board's 14:32

export function notifyDemoOf(nt: string): UserNotifyDemo {
  const m = mods(nt);
  return {
    ...(look(m) === "u2" && !m.has("reload") ? { link: { deepLink: LINK, expiresUnix: NOW + LEFT } } : {}),
    ...(m.has("nd") ? { filter: "not_delivered" as const } : {}),
    ...(m.has("limit") ? { dialog: "limit" as const } : m.has("add") ? { dialog: "add" as const } : m.has("unlink") ? { dialog: "unlink" as const } : {}),
  };
}

function chatsOf(m: ReadonlySet<string>): PersonChats {
  const u = look(m);
  const own = m.has("own") ? 5 : 0;
  const last = at(0, 14, 5);
  const chats =
    u === "u3" || u === "u4"
      ? [
          { id: "tgc_ru", lang: "ru", muted: false, linkedUnix: NOW - 3 * D, lastSentUnix: last },
          { id: "tgc_en", lang: "en", muted: true, linkedUnix: NOW - 7 * D, lastSentUnix: last },
          ...(u === "u4" ? [{ id: "tgc_ru2", lang: "ru", muted: false, linkedUnix: NOW - D, lastSentUnix: last }] : []),
        ]
      : [];
  return { chats, pendingExpiresUnix: u === "u2" ? NOW + LEFT : 0, chatLimit: own || 3, chatLimitOverride: own, botConfigured: u !== "u0" };
}

/** The owner's broadcast of the board, as the owner wrote it in each language. */
const CAST: Record<string, string> = {
  en: "Maintenance on Saturday. Servers may be unavailable from 10:00 to 12:00",
  ru: "Работы в субботу. С 10:00 до 12:00 серверы могут быть недоступны",
  zh: "周六维护。10:00 至 12:00 服务器可能无法使用",
  fa: "تعمیرات در روز شنبه. از ساعت ۱۰ تا ۱۲ ممکن است سرورها در دسترس نباشند",
  tr: "Cumartesi bakım çalışması. Sunucular 10:00–12:00 arasında kullanılamayabilir",
};

const item = (id: string, kind: string, created: number, over: Partial<NonNullable<HistoryItem["notice"]>>, rest: Partial<Omit<HistoryItem, "notice">> = {}): HistoryItem => ({
  notice: { id, userId: "usr_alice", kind, createdUnix: created, doneUnix: created + 2, result: "sent", approval: "", channels: 3, loud: false, telegramSent: 2, appTaken: 3, attempts: 1, ...over },
  text: "",
  nodes: [],
  restoredUnix: 0,
  wantedChannels: 3,
  ...rest,
});

/** What went to alice, newest first, in a language: the board's five events (u2-u4; `fine` without the failed one); nothing yet in u0 and u1. */
function historyOf(u: string, lang: string, fine: boolean): HistoryItem[] {
  if (u === "u0" || u === "u1") return [];
  const s = SAMPLES[lang] ?? SAMPLES.en!;
  const cast = item("unt_5", "broadcast", at(6, 18, 0), { channels: 2, telegramSent: 0, appTaken: 2 }, { text: CAST[lang] ?? CAST.en! });
  const soon = item("unt_1", "expiry_soon", at(0, 14, 5), {}, { text: s.expiry_soon ?? "" });
  return [
    soon,
    item("unt_2", "incident_all_down", at(1, 21, 40), { loud: true }, { text: s.incident_all_down ?? "", nodes: ["de1", "nl1"], restoredUnix: at(1, 21, 58) }),
    ...(fine ? [] : [item("unt_3", "quota_warn", at(4, 9, 0), { result: "dropped", channels: 1, telegramSent: 0, appTaken: 0, attempts: 8 }, { text: s.quota_warn ?? "" })]),
    item("unt_4", "torrent", at(5, 3, 12), { result: "dismissed", approval: "dismissed", telegramSent: 0, appTaken: 0 }),
    cast,
  ];
}

const page = (u: string, lang: string, filter: HistoryFilter, fine = false) => {
  const all = historyOf(u, lang, fine);
  const bad = all.filter((x) => x.notice!.result === "dropped" || x.notice!.result === "unlinked");
  return { items: filter === "not_delivered" ? bad : all, nextCursor: "", notDelivered: bad.length };
};

/** Fills the scene's cache with what the tab reads, and answers its buttons here (the scene is its own page, so patching the client is safe). */
export function seedNotify(c: QueryClient, nt: string) {
  const m = mods(nt);
  const u = look(m);
  let chats = chatsOf(m);
  let off = ["torrent"];
  c.setQueryData(personChatsQuery("usr_alice").queryKey, chats);
  c.setQueryData(personOffQuery("usr_alice").queryKey, { off, storedJson: "" });
  c.setQueryData(peopleBotQuery.queryKey, { configured: u !== "u0", chatLimit: 3, chatLimitDefault: 3 } as never);
  c.setQueryData(noticeSettingsQuery.queryKey, { journal: { days: 30, storedJson: "" } } as never);
  for (const lang of langs) for (const f of ["", "not_delivered"] as const) c.setQueryData(personHistoryQuery("usr_alice", f, lang).queryKey, { pages: [page(u, lang, f, m.has("fine"))], pageParams: [""] });

  const api = userNotify as unknown as Record<string, unknown> | undefined;
  if (!api) return; // the unit test of the scenes mocks the client without it
  api.listUserTelegramChats = async () => chats;
  api.beginUserTelegramLink = async () => {
    chats = { ...chats, pendingExpiresUnix: NOW + 15 * 60 };
    return { deepLink: LINK, expiresUnix: chats.pendingExpiresUnix };
  };
  api.cancelUserTelegramLink = async () => void (chats = { ...chats, pendingExpiresUnix: 0 });
  api.unlinkUserTelegramChat = async ({ chatId }: { chatId: string }) => void (chats = { ...chats, chats: chats.chats.filter((x) => x.id !== chatId) });
  api.testUserTelegramChat = async () => ({});
  api.setUserTelegramChatLimit = async ({ limit }: { limit: number }) => void (chats = { ...chats, chatLimit: limit || 3, chatLimitOverride: limit });
  api.getUserNoticeOverrides = async () => ({ off, storedJson: "" });
  api.setUserNoticeOff = async ({ kinds }: { kinds: string[] }) => ({ off: (off = kinds), storedJson: "" });
  api.listUserNoticeHistory = async ({ filter, lang }: { filter: HistoryFilter; lang: string }) => page(u, lang, filter, m.has("fine"));
}
