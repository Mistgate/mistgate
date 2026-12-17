// Mist (experimental, ours): the words of its card in the new-profile wizard and of what the panel says about who gets it. Its form
// (port, certificate name) is in profiles.ts. English is the source of truth: the other four are type-checked against it. The admin
// speaks «ты» in Russian.
export const en = {
  // the card of step 1: the title, the line under it, the description
  "wiz.t.mist.t": "Mistgate's own protocol",
  "wiz.t.mist.p": "Mist",
  "wiz.t.mist.w": "HTTP/2 over TLS; the connection holds when the network or relay changes",
  // what the person's app gets (step 2, the profile's page), and how it reaches them (step 4, step 5, the People tab)
  "wiz.apps.mist": "Only the Mistgate app. Each device gets its own key; Happ, Klick, AmneziaVPN and links do not get this server",
  "wiz.deliv.mist": "The Mistgate app gets the server by itself. Happ, Klick, AmneziaVPN and subscription links do not get Mist",
  "profiles.appMist": "the Mistgate app",
};

export const ru: typeof en = {
  "wiz.t.mist.t": "Свой протокол Mistgate",
  "wiz.t.mist.p": "Mist",
  "wiz.t.mist.w": "HTTP/2 через TLS, соединение не рвётся при смене сети и реле",
  "wiz.apps.mist": "Только приложение Mistgate. У каждого устройства свой ключ; Happ, Klick, AmneziaVPN и ссылки этот сервер не получают",
  "wiz.deliv.mist": "Приложение Mistgate получит сервер само. Happ, Klick, AmneziaVPN и ссылки подписки Mist не получают",
  "profiles.appMist": "приложении Mistgate",
};

export const zh: typeof en = {
  "wiz.t.mist.t": "Mistgate 自有协议",
  "wiz.t.mist.p": "Mist",
  "wiz.t.mist.w": "基于 TLS 的 HTTP/2，切换网络或中继时连接不断",
  "wiz.apps.mist": "仅限 Mistgate 应用。每台设备有自己的密钥；Happ、Klick、AmneziaVPN 和链接不会收到这台服务器",
  "wiz.deliv.mist": "Mistgate 应用会自动获得该服务器。Happ、Klick、AmneziaVPN 和订阅链接不会获得 Mist",
  "profiles.appMist": "Mistgate 应用",
};

export const fa: typeof en = {
  "wiz.t.mist.t": "پروتکل خود Mistgate",
  "wiz.t.mist.p": "Mist",
  "wiz.t.mist.w": "HTTP/2 روی TLS؛ با عوض شدن شبکه یا رله، اتصال قطع نمی‌شود",
  "wiz.apps.mist": "فقط برنامهٔ Mistgate. هر دستگاه کلید خودش را دارد؛ Happ، Klick، AmneziaVPN و لینک‌ها این سرور را نمی‌گیرند",
  "wiz.deliv.mist": "برنامهٔ Mistgate سرور را خودش می‌گیرد. Happ، Klick، AmneziaVPN و لینک‌های اشتراک Mist را نمی‌گیرند",
  "profiles.appMist": "برنامهٔ Mistgate",
};

export const tr: typeof en = {
  "wiz.t.mist.t": "Mistgate'in kendi protokolü",
  "wiz.t.mist.p": "Mist",
  "wiz.t.mist.w": "TLS üzerinden HTTP/2; ağ ya da aktarıcı değişince bağlantı kopmaz",
  "wiz.apps.mist": "Yalnızca Mistgate uygulaması. Her cihazın kendi anahtarı olur; Happ, Klick, AmneziaVPN ve bağlantılar bu sunucuyu almaz",
  "wiz.deliv.mist": "Mistgate uygulaması sunucuyu kendisi alır. Happ, Klick, AmneziaVPN ve abonelik bağlantıları Mist'i almaz",
  "profiles.appMist": "Mistgate uygulaması",
};
