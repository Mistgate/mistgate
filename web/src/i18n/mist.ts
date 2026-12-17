// Mist (experimental, ours): the words of its card in the new-profile wizard and of what the panel says about who gets it. Its form
// (port, certificate name) is in profiles.ts. English is the source of truth: the other four are type-checked against it. The admin
// speaks «ты» in Russian.
export const en = {
  // the card of step 1: the title, the line under it, the description
  "wiz.t.mist.t": "When the connection keeps dropping",
  "wiz.t.mist.p": "Mist",
  "wiz.t.mist.w": "Open downloads carry on when the path changes, even through a relay. The Mistgate app only",
  // what the person's app gets (step 2, the profile's page), and how it reaches them (step 4, step 5, the People tab)
  "wiz.apps.mist": "Only the Mistgate app. Each device gets its own key; Happ, Klick, AmneziaVPN and links do not get this server",
  "wiz.deliv.mist": "The Mistgate app gets the server by itself. Happ, Klick, AmneziaVPN and subscription links do not get Mist",
  "profiles.appMist": "the Mistgate app",
};

export const ru: typeof en = {
  "wiz.t.mist.t": "Когда связь то и дело рвётся",
  "wiz.t.mist.p": "Mist",
  "wiz.t.mist.w": "Открытые загрузки не обрываются при смене пути, даже через реле. Только приложение Mistgate",
  "wiz.apps.mist": "Только приложение Mistgate. У каждого устройства свой ключ; Happ, Klick, AmneziaVPN и ссылки этот сервер не получают",
  "wiz.deliv.mist": "Приложение Mistgate получит сервер само. Happ, Klick, AmneziaVPN и ссылки подписки Mist не получают",
  "profiles.appMist": "приложении Mistgate",
};

export const zh: typeof en = {
  "wiz.t.mist.t": "连接总是中断时",
  "wiz.t.mist.p": "Mist",
  "wiz.t.mist.w": "路径切换时，进行中的下载不会中断，经中继也一样。仅限 Mistgate 应用",
  "wiz.apps.mist": "仅限 Mistgate 应用。每台设备有自己的密钥；Happ、Klick、AmneziaVPN 和链接不会收到这台服务器",
  "wiz.deliv.mist": "Mistgate 应用会自动获得该服务器。Happ、Klick、AmneziaVPN 和订阅链接不会获得 Mist",
  "profiles.appMist": "Mistgate 应用",
};

export const fa: typeof en = {
  "wiz.t.mist.t": "وقتی اتصال مدام قطع می‌شود",
  "wiz.t.mist.p": "Mist",
  "wiz.t.mist.w": "با عوض شدن مسیر، دانلودهای باز ادامه پیدا می‌کنند، حتی از راه رله. فقط برنامهٔ Mistgate",
  "wiz.apps.mist": "فقط برنامهٔ Mistgate. هر دستگاه کلید خودش را دارد؛ Happ، Klick، AmneziaVPN و لینک‌ها این سرور را نمی‌گیرند",
  "wiz.deliv.mist": "برنامهٔ Mistgate سرور را خودش می‌گیرد. Happ، Klick، AmneziaVPN و لینک‌های اشتراک Mist را نمی‌گیرند",
  "profiles.appMist": "برنامهٔ Mistgate",
};

export const tr: typeof en = {
  "wiz.t.mist.t": "Bağlantı sürekli koptuğunda",
  "wiz.t.mist.p": "Mist",
  "wiz.t.mist.w": "Yol değişince açık indirmeler, aktarıcı üzerinden bile, kesilmeden sürer. Yalnızca Mistgate uygulaması",
  "wiz.apps.mist": "Yalnızca Mistgate uygulaması. Her cihazın kendi anahtarı olur; Happ, Klick, AmneziaVPN ve bağlantılar bu sunucuyu almaz",
  "wiz.deliv.mist": "Mistgate uygulaması sunucuyu kendisi alır. Happ, Klick, AmneziaVPN ve abonelik bağlantıları Mist'i almaz",
  "profiles.appMist": "Mistgate uygulaması",
};
