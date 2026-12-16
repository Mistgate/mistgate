import type { Announcement, CheckService, FaqGroup, Lang, MgData, Release, ServerChecks, ServerPick } from "./types";

// Sample feed and checks for the dev scenes and the tests (dev-data.ts): what the server writes in the language of the page (announcements,
// release notes, questions, the words of the checks). Made-up only: example.org, no real addresses. Russian, English and Persian are written out
// (the screenshots and the right-to-left check); Chinese and Turkish pages get the English words, as a panel with no translation would send them.

type Words = {
  ann: [string, string][]; // [title, text] of three announcements
  news: { title: string; changes: [string, string, string] };
  faq: { groups: [string, [string, string][]][] };
  open: string;
  partial: string;
  closed: string;
  unknown: string;
  originals: string;
  captcha: string;
  sum: { ok: string; warn: string; ru: string; unknown: string };
  ru: { ok: string; part: string; bad: string; unknown: string };
};

const ru: Words = {
  ann: [
    ["Плановые работы в субботу", "С 02:00 до 03:00 обновляю серверы, соединение может пропасть на пару минут.\nПриложение переподключится само."],
    ["Новый сервер в Финляндии", "Финляндия снова в списке. Если приложение её не показывает, обновите подписку."],
    ["Подписка подорожает с 1 января", "Цена для тех, кто уже платит, не изменится."],
  ],
  news: { title: "Страница подписки стала удобнее", changes: ["Показываем, какие сайты открываются на каждом сервере", "Подсказка, какой сервер выбрать для YouTube или Discord", "Исправлено: тёмная тема в мобильном Safari"] },
  faq: {
    groups: [
      ["Подключение", [["Как подключить телефон?", "Установите приложение и нажмите «Добавить подписку».\nПрограмма скопирует ссылку сама."], ["Сколько устройств можно подключить?", "Столько, сколько указано в вашей подписке:\n- один телефон и один компьютер,\n- планшет и телевизор тоже считаются."]]],
      ["Если что-то не работает", [["Сайт не открывается", "Выберите другой сервер из списка. Если не помогло, напишите в поддержку."], ["Почему медленно?", "Скорость зависит от загрузки сервера и вашего провайдера."]]],
    ],
  },
  open: "Открывается",
  partial: "Частично",
  closed: "Не открывается",
  unknown: "Не проверено",
  originals: "Только оригиналы",
  captcha: "Просит капчу",
  sum: { ok: "Открывается всё", warn: "Открывается не всё", ru: "Открывает только российские сайты", unknown: "Не проверено" },
  ru: { ok: "Открывается", part: "Частично", bad: "Не открывается", unknown: "Не проверено" },
};

const en: Words = {
  ann: [
    ["Planned work on Saturday", "From 02:00 to 03:00 I update the servers, the connection may drop for a couple of minutes.\nThe app reconnects by itself."],
    ["A new server in Finland", "Finland is back in the list. If the app does not show it, refresh the subscription."],
    ["The price goes up on 1 January", "The price for people who already pay does not change."],
  ],
  news: { title: "The subscription page got easier", changes: ["Shows which sites open on each server", "A hint on which server to pick for YouTube or Discord", "Fixed: dark theme in mobile Safari"] },
  faq: {
    groups: [
      ["Connecting", [["How do I connect my phone?", "Install the app and tap Add subscription.\nThe app copies the link by itself."], ["How many devices can I connect?", "As many as your subscription says:\n- one phone and one computer,\n- a tablet and a TV count too."]]],
      ["When something does not work", [["A site does not open", "Pick another server from the list. If that does not help, write to support."], ["Why is it slow?", "The speed depends on how busy the server is and on your provider."]]],
    ],
  },
  open: "Opens",
  partial: "Partly",
  closed: "Does not open",
  unknown: "Not checked",
  originals: "Originals only",
  captcha: "Asks for a captcha",
  sum: { ok: "Everything opens", warn: "Not everything opens", ru: "Opens Russian sites only", unknown: "Not checked" },
  ru: { ok: "Opens", part: "Partly", bad: "Does not open", unknown: "Not checked" },
};

const fa: Words = {
  ann: [
    ["کار برنامه‌ریزی‌شده در روز شنبه", "از ساعت 02:00 تا 03:00 سرورها را به‌روز می‌کنم، ممکن است اتصال چند دقیقه قطع شود.\nبرنامه خودش دوباره وصل می‌شود."],
    ["سرور تازه در فنلاند", "فنلاند دوباره در فهرست است. اگر برنامه آن را نشان نمی‌دهد، اشتراک را به‌روز کنید."],
    ["قیمت از اول ژانویه بالا می‌رود", "قیمت برای کسانی که الان پرداخت می‌کنند تغییر نمی‌کند."],
  ],
  news: { title: "صفحهٔ اشتراک ساده‌تر شد", changes: ["نشان می‌دهد کدام سایت‌ها روی هر سرور باز می‌شوند", "راهنمایی برای انتخاب سرور YouTube یا Discord", "اصلاح شد: حالت تیره در Safari موبایل"] },
  faq: {
    groups: [
      ["اتصال", [["گوشی را چطور وصل کنم؟", "برنامه را نصب کنید و «افزودن اشتراک» را بزنید.\nبرنامه پیوند را خودش کپی می‌کند."], ["چند دستگاه را می‌توانم وصل کنم؟", "به اندازهٔ اشتراک شما:\n- یک گوشی و یک رایانه،\n- تبلت و تلویزیون هم حساب می‌شوند."]]],
      ["وقتی چیزی کار نمی‌کند", [["سایتی باز نمی‌شود", "سرور دیگری از فهرست انتخاب کنید. اگر کمک نکرد به پشتیبانی بنویسید."], ["چرا کند است؟", "سرعت به شلوغی سرور و ارائه‌دهندهٔ اینترنت شما بستگی دارد."]]],
    ],
  },
  open: "باز می‌شود",
  partial: "نیمه‌کاره",
  closed: "باز نمی‌شود",
  unknown: "بررسی نشده",
  originals: "فقط محتوای اصلی",
  captcha: "کپچا می‌خواهد",
  sum: { ok: "همه‌چیز باز می‌شود", warn: "همه‌چیز باز نمی‌شود", ru: "فقط سایت‌های روسی باز می‌شوند", unknown: "بررسی نشده" },
  ru: { ok: "باز می‌شود", part: "نیمه‌کاره", bad: "باز نمی‌شود", unknown: "بررسی نشده" },
};

const words = (lang: Lang): Words => (lang === "ru" ? ru : lang === "fa" ? fa : en);

/** The owner's three announcements (the first pinned), two releases and two groups of questions, in the language of the page. */
export function feedOf(lang: Lang, now: number): Pick<MgData, "announcements" | "whats_new" | "faq"> {
  const w = words(lang);
  const day = 86400;
  const tags = ["important", "servers", "update"];
  const announcements: Announcement[] = w.ann.map(([title, text], i) => ({ id: `ann${i + 1}`, date_unix: now - (i * 3 + 1) * day, tag: tags[i]!, pinned: i === 0, title, text }));
  const kinds = ["new", "chg", "fix"] as const;
  const release = (version: string, ago: number, title: string): Release => ({ version, published_unix: now - ago * day, title, changes: w.news.changes.map((text, i) => ({ kind: kinds[i]!, text })) });
  const faq: FaqGroup[] = w.faq.groups.map(([title, items], g) => ({ id: `g${g + 1}`, title, items: items.map(([q, a], i) => ({ id: `q${g + 1}${i + 1}`, q, a })) }));
  return { announcements, whats_new: [release("0.2.0", 4, w.news.title), release("0.1.10", 20, "")], faq };
}

const svc = (w: Words, id: string, name: string, state: CheckService["state"], detail: CheckService["detail"] = ""): CheckService => ({
  id,
  name,
  state,
  detail,
  text: detail === "originals_only" ? w.originals : detail === "captcha" ? w.captcha : state === "open" ? w.open : state === "partial" ? w.partial : state === "closed" ? w.closed : w.unknown,
});

/** What the checks found of a made-up server (`nod_fra`, `nod_ams`, `nod_ber`, `nod_mow`); nothing for the others (not checked). */
export function checksOf(lang: Lang, id: string, now: number): ServerChecks | null {
  const w = words(lang);
  const day = 86400;
  const mk = (seen: string, s: [CheckService["state"], CheckService["state"], CheckService["state"], CheckService["state"], CheckService["state"]], tone: "ok" | "warn" | "ru" | "unknown", ruState: ServerChecks["ru"]["state"], mbit: number, details: Partial<Record<number, CheckService["detail"]>> = {}): ServerChecks => ({
    checked_unix: now - 5 * 3600,
    seen_country: seen,
    services: ["YouTube", "Discord", "Telegram", "ChatGPT", "Netflix"].map((n, i) => svc(w, n.toLowerCase(), n, s[i]!, details[i] ?? "")),
    summary: { kind: tone, tone, text: w.sum[tone], missing: [] },
    ru: { state: ruState, text: w.ru[ruState] },
    speed: mbit > 0 ? { state: "ok", mbit_s: mbit, at_unix: now - 2 * day } : { state: "none", mbit_s: 0, at_unix: 0 },
  });
  if (id === "nod_fra") return mk("DE", ["open", "open", "open", "open", "partial"], "ok", "ok", 212, { 4: "originals_only" });
  if (id === "nod_ams") return mk("NL", ["open", "open", "open", "closed", "closed"], "warn", "part", 0, { 4: "captcha" });
  if (id === "nod_ber") return mk("NL", ["open", "open", "open", "unknown", "open"], "ok", "unknown", 148);
  if (id === "nod_mow") return mk("RU", ["partial", "closed", "open", "closed", "closed"], "ru", "ok", 96);
  return null;
}

/** "Pick a server for ...": the servers that fit each need, best first (made-up, for the five servers of the checks scene). */
export const pickerOf = (): ServerPick[] => [
  { need: "any", node_ids: ["nod_fra", "nod_ber", "nod_ams", "nod_mow"] },
  { need: "youtube", node_ids: ["nod_fra", "nod_ber", "nod_ams"] },
  { need: "discord", node_ids: ["nod_fra", "nod_ams"] },
  { need: "chatgpt", node_ids: ["nod_fra"] },
  { need: "netflix", node_ids: [] },
  { need: "ru", node_ids: ["nod_mow", "nod_fra"] },
];
