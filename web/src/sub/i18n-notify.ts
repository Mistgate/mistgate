import type { Lang } from "./types";

// notify: the words of the block "Notifications in Telegram" (notify.ts). Keys are added to `ru`, the board's own words; every other
// language has the same keys (the type is `ru`'s). Functions take plain values. The user is addressed formally («вы»). The example
// messages in the pane beside the block are the texts of the bot itself (internal/panel/telegram/user_texts.go for the welcome, the
// panel's notices for the rest): the bot says them in the chat's language, so the page shows them in its own.

const minutesRu = (n: number) => {
  const r = new Intl.PluralRules("ru").select(n);
  return `${n} ${r === "one" ? "минуту" : r === "few" ? "минуты" : "минут"}`;
};

const ru = {
  tgnT: "Уведомления в Telegram",
  tgnP: "Бот напишет, когда подходит конец срока, заканчивается трафик или не работают серверы",
  tgnWarn: "Telegram будет знать, что вы пользуетесь этим сервисом",
  tgnConnect: "Подключить Telegram",
  tgnWait: "Ждём Telegram",
  tgnWaitP: (min: number) => `Откройте бота и нажмите «Запустить». Ссылка одноразовая и работает ${minutesRu(min)}`,
  tgnLeft: "осталось",
  tgnOpen: "Открыть Telegram",
  tgnCancel: "Отмена",
  tgnExp: "Ссылка устарела",
  tgnExpP: (min: number) => `Ссылка работала ${minutesRu(min)} и больше не подойдёт. Получите новую`,
  tgnNew: "Новая ссылка",
  tgnOn: "Подключено",
  tgnOf: (n: number, m: number) => `${n} из ${m}`,
  tgnChat: (lang: string) => `Telegram · ${lang}`,
  tgnSince: (d: string) => `с ${d}`,
  tgnAnn: "Объявления",
  tgnOff: "Отключить",
  tgnOffAria: (chat: string) => `Отключить: ${chat}`,
  tgnMore: "Подключить ещё один",
  tgnCmd: "В чате с ботом: /stop — отключить этот чат, /mute — без объявлений",
  tgnEx: "Пример",
  tgnSilent: "Бот не отвечает: ссылка устарела",
  tgnMsgSoon: "Доступ закончится через 3 дня, 14 декабря. Чтобы продлить, напишите тому, кто вас подключил",
  tgnMsgQuota: "Потрачено 80% трафика: 80 ГБ из 100 ГБ. Новый период начнётся 1 января",
  tgnMsgDown: "Есть проблемы с доступом. Уже чиним, напишем, когда заработает",
  tgnMsgWelcome: "Готово, уведомления подключены. Этот бот никогда не присылает ссылок и ничего не спрашивает. /stop — отключить этот чат, /mute — без объявлений",
  tgnErr: (c: string, m: number, limit: number) =>
    (
      {
        chat_limit: `Подключено максимум чатов: ${limit}. Отключите один из них и попробуйте снова.`,
        no_bot: "Уведомления сейчас недоступны. Напишите тому, кто вас подключил.",
        self_service_disabled: "Здесь это выключено владельцем сервиса. Напишите ему.",
        too_many_requests: m > 0 ? `Слишком много действий подряд. Попробуйте через ${m} мин.` : "Слишком много действий подряд. Попробуйте позже.",
        not_found: "Такого чата уже нет. Обновите страницу.",
        network: "Нет связи. Проверьте интернет и повторите.",
        locked: "Нужен пароль. Обновите страницу.",
      } as Record<string, string>
    )[c] ?? "Не получилось. Попробуйте ещё раз.",
};

export type NotifyDict = typeof ru;

const en: NotifyDict = {
  tgnT: "Notifications in Telegram",
  tgnP: "The bot will message you when your term is about to end, your traffic runs out, or the servers stop working",
  tgnWarn: "Telegram will know you use this service",
  tgnConnect: "Connect Telegram",
  tgnWait: "Waiting for Telegram",
  tgnWaitP: (min) => `Open the bot and press “Start”. The link works once and for ${min} ${min === 1 ? "minute" : "minutes"}`,
  tgnLeft: "left",
  tgnOpen: "Open Telegram",
  tgnCancel: "Cancel",
  tgnExp: "Link expired",
  tgnExpP: (min) => `The link worked for ${min} ${min === 1 ? "minute" : "minutes"} and will not work any more. Get a new one`,
  tgnNew: "New link",
  tgnOn: "Connected",
  tgnOf: (n, m) => `${n} of ${m}`,
  tgnChat: (lang) => `Telegram · ${lang}`,
  tgnSince: (d) => `since ${d}`,
  tgnAnn: "Announcements",
  tgnOff: "Disconnect",
  tgnOffAria: (chat) => `Disconnect: ${chat}`,
  tgnMore: "Connect another one",
  tgnCmd: "In the chat with the bot: /stop disconnects this chat, /mute turns announcements off",
  tgnEx: "Example",
  tgnSilent: "The bot does not reply: the link has expired",
  tgnMsgSoon: "Your access ends in 3 days, on December 14. To extend it, contact the person who set it up for you",
  tgnMsgQuota: "You’ve used 80% of your data: 80 GB of 100 GB. A new period starts on January 1",
  tgnMsgDown: "There are problems with access. We’re fixing it and will let you know when it works",
  tgnMsgWelcome: "Done, notifications are on. This bot never sends links and never asks you for anything. /stop turns off this chat, /mute turns off announcements",
  tgnErr: (c, m, limit) =>
    (
      {
        chat_limit: `The most chats are connected already: ${limit}. Disconnect one of them and try again.`,
        no_bot: "Notifications are not available right now. Message the person who set you up.",
        self_service_disabled: "The owner of the service has turned this off here. Message them.",
        too_many_requests: m > 0 ? `Too many actions in a row. Try again in ${m} min.` : "Too many actions in a row. Try again later.",
        not_found: "That chat is gone. Refresh the page.",
        network: "No connection. Check your internet and try again.",
        locked: "A password is needed. Refresh the page.",
      } as Record<string, string>
    )[c] ?? "That did not work. Try again.",
};

const zh: NotifyDict = {
  tgnT: "Telegram 通知",
  tgnP: "有效期临近、流量用完或服务器无法使用时，机器人会通知您",
  tgnWarn: "Telegram 会知道您在使用此服务",
  tgnConnect: "连接 Telegram",
  tgnWait: "等待 Telegram",
  tgnWaitP: (min) => `打开机器人并点击“开始”。链接仅可使用一次，有效期 ${min} 分钟`,
  tgnLeft: "剩余",
  tgnOpen: "打开 Telegram",
  tgnCancel: "取消",
  tgnExp: "链接已过期",
  tgnExpP: (min) => `该链接 ${min} 分钟内有效，现已失效。请获取新链接`,
  tgnNew: "新链接",
  tgnOn: "已连接",
  tgnOf: (n, m) => `${n} / ${m}`,
  tgnChat: (lang) => `Telegram · ${lang}`,
  tgnSince: (d) => `自 ${d} 起`,
  tgnAnn: "公告",
  tgnOff: "断开",
  tgnOffAria: (chat) => `断开：${chat}`,
  tgnMore: "再连接一个",
  tgnCmd: "在与机器人的聊天中：/stop 断开此聊天，/mute 关闭公告",
  tgnEx: "示例",
  tgnSilent: "机器人不会回复：链接已过期",
  tgnMsgSoon: "您的访问将在 3 天后（12 月 14 日）到期。如需续期，请联系为您开通的人",
  tgnMsgQuota: "流量已使用 80%：100 GB 中的 80 GB。新周期将于 1 月 1 日开始",
  tgnMsgDown: "访问出现问题，正在修复，恢复后会通知您",
  tgnMsgWelcome: "已完成，通知已开启。本机器人从不发送链接，也不会向您索取任何信息。/stop 关闭此聊天，/mute 关闭公告",
  tgnErr: (c, m, limit) =>
    (
      {
        chat_limit: `已连接的聊天数已达上限：${limit}。请先断开其中一个，然后重试。`,
        no_bot: "通知目前不可用。请联系为您开通的人。",
        self_service_disabled: "服务的所有者已在此关闭该功能。请联系对方。",
        too_many_requests: m > 0 ? `操作过于频繁，请 ${m} 分钟后再试。` : "操作过于频繁，请稍后再试。",
        not_found: "该聊天已不存在。请刷新页面。",
        network: "无法连接。请检查网络后重试。",
        locked: "需要密码。请刷新页面。",
      } as Record<string, string>
    )[c] ?? "未成功。请重试。",
};

// Turkish and Persian: for the owner's proofreading.
const tr: NotifyDict = {
  tgnT: "Telegram bildirimleri",
  tgnP: "Süreniz bitmek üzereyken, trafiğiniz tükenirken veya sunucular çalışmadığında bot size yazar",
  tgnWarn: "Telegram, bu hizmeti kullandığınızı bilecek",
  tgnConnect: "Telegram’ı bağla",
  tgnWait: "Telegram bekleniyor",
  tgnWaitP: (min) => `Botu açın ve “Başlat”a basın. Bağlantı tek kullanımlıktır ve ${min} dakika geçerlidir`,
  tgnLeft: "kaldı",
  tgnOpen: "Telegram’ı aç",
  tgnCancel: "İptal",
  tgnExp: "Bağlantının süresi doldu",
  tgnExpP: (min) => `Bağlantı ${min} dakika geçerliydi, artık çalışmaz. Yeni bir bağlantı alın`,
  tgnNew: "Yeni bağlantı",
  tgnOn: "Bağlandı",
  tgnOf: (n, m) => `${n} / ${m}`,
  tgnChat: (lang) => `Telegram · ${lang}`,
  tgnSince: (d) => `${d} tarihinden beri`,
  tgnAnn: "Duyurular",
  tgnOff: "Bağlantıyı kes",
  tgnOffAria: (chat) => `Bağlantıyı kes: ${chat}`,
  tgnMore: "Bir tane daha bağla",
  tgnCmd: "Botla sohbette: /stop bu sohbetin bağlantısını keser, /mute duyuruları kapatır",
  tgnEx: "Örnek",
  tgnSilent: "Bot yanıt vermiyor: bağlantının süresi doldu",
  tgnMsgSoon: "Erişiminiz 3 gün sonra, 14 Aralık’ta sona erecek. Uzatmak için sizi bağlayan kişiye yazın",
  tgnMsgQuota: "Trafiğinizin %80’ini kullandınız: 100 GB’ın 80 GB’ı. Yeni dönem 1 Ocak’ta başlıyor",
  tgnMsgDown: "Erişimde sorunlar var. Üzerinde çalışıyoruz, düzelince yazacağız",
  tgnMsgWelcome: "Tamam, bildirimler açıldı. Bu bot hiçbir zaman bağlantı göndermez ve sizden hiçbir şey istemez. /stop bu sohbeti kapatır, /mute duyuruları kapatır",
  tgnErr: (c, m, limit) =>
    (
      {
        chat_limit: `Bağlanabilecek en fazla sohbet sayısına ulaşıldı: ${limit}. Birinin bağlantısını kesip tekrar deneyin.`,
        no_bot: "Bildirimler şu an kullanılamıyor. Sizi bağlayan kişiye yazın.",
        self_service_disabled: "Hizmetin sahibi bunu burada kapatmış. Ona yazın.",
        too_many_requests: m > 0 ? `Arka arkaya çok fazla işlem. ${m} dk sonra tekrar deneyin.` : "Arka arkaya çok fazla işlem. Daha sonra tekrar deneyin.",
        not_found: "Bu sohbet artık yok. Sayfayı yenileyin.",
        network: "Bağlantı yok. İnternetinizi kontrol edip tekrar deneyin.",
        locked: "Şifre gerekiyor. Sayfayı yenileyin.",
      } as Record<string, string>
    )[c] ?? "Olmadı. Tekrar deneyin.",
};

const fa: NotifyDict = {
  tgnT: "اعلان‌ها در تلگرام",
  tgnP: "وقتی مهلت شما رو به پایان باشد، ترافیک تمام شود یا سرورها کار نکنند، ربات به شما پیام می‌دهد",
  tgnWarn: "تلگرام خواهد دانست که شما از این سرویس استفاده می‌کنید",
  tgnConnect: "اتصال تلگرام",
  tgnWait: "در انتظار تلگرام",
  tgnWaitP: (min) => `ربات را باز کنید و «شروع» را بزنید. این پیوند یک‌بار مصرف است و ${min} دقیقه اعتبار دارد`,
  tgnLeft: "باقی‌مانده",
  tgnOpen: "باز کردن تلگرام",
  tgnCancel: "انصراف",
  tgnExp: "پیوند منقضی شد",
  tgnExpP: (min) => `این پیوند ${min} دقیقه معتبر بود و دیگر کار نمی‌کند. پیوند تازه‌ای بگیرید`,
  tgnNew: "پیوند تازه",
  tgnOn: "متصل",
  tgnOf: (n, m) => `${n} از ${m}`,
  tgnChat: (lang) => `تلگرام · ${lang}`,
  tgnSince: (d) => `از ${d}`,
  tgnAnn: "اطلاعیه‌ها",
  tgnOff: "قطع اتصال",
  tgnOffAria: (chat) => `قطع اتصال: ${chat}`,
  tgnMore: "اتصال یک مورد دیگر",
  tgnCmd: "در گفتگو با ربات: /stop این گفتگو را قطع می‌کند، /mute اطلاعیه‌ها را خاموش می‌کند",
  tgnEx: "نمونه",
  tgnSilent: "ربات پاسخ نمی‌دهد: پیوند منقضی شده است",
  tgnMsgSoon: "دسترسی شما 3 روز دیگر، یعنی 14 دسامبر، به پایان می‌رسد. برای تمدید، به کسی که شما را متصل کرده پیام بدهید",
  tgnMsgQuota: "80% ترافیک مصرف شد: 80 گیگابایت از 100 گیگابایت. دورهٔ تازه از 1 ژانویه شروع می‌شود",
  tgnMsgDown: "در دسترسی مشکلاتی وجود دارد. در حال رفع آن هستیم و وقتی درست شد خبر می‌دهیم",
  tgnMsgWelcome: "انجام شد، اعلان‌ها روشن شد. این ربات هرگز پیوند نمی‌فرستد و هیچ چیزی از شما نمی‌خواهد. /stop این گفتگو را قطع می‌کند، /mute اطلاعیه‌ها را خاموش می‌کند",
  tgnErr: (c, m, limit) =>
    (
      {
        chat_limit: `حداکثر تعداد گفتگوها متصل است: ${limit}. یکی را قطع کنید و دوباره تلاش کنید.`,
        no_bot: "اعلان‌ها اکنون در دسترس نیستند. به کسی که شما را متصل کرده پیام بدهید.",
        self_service_disabled: "مالک سرویس این را در اینجا خاموش کرده است. به او پیام بدهید.",
        too_many_requests: m > 0 ? `تعداد کارهای پشت‌سرهم زیاد است. ${m} دقیقه دیگر دوباره تلاش کنید.` : "تعداد کارهای پشت‌سرهم زیاد است. بعداً دوباره تلاش کنید.",
        not_found: "این گفتگو دیگر وجود ندارد. صفحه را تازه کنید.",
        network: "ارتباطی برقرار نیست. اینترنت خود را بررسی کنید و دوباره تلاش کنید.",
        locked: "رمز عبور لازم است. صفحه را تازه کنید.",
      } as Record<string, string>
    )[c] ?? "انجام نشد. دوباره تلاش کنید.",
};

export const notify: Record<Lang, NotifyDict> = { ru, en, zh, fa, tr };
