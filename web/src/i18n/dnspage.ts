// The DNS section (screens/dns/*): its place in the menu, its tabs and "Ad blocking". The words of "Presets" are in subs.ts and subsdns.ts,
// where they were while the presets were a tab of Subscriptions. English is the source of truth: the other four are type-checked against
// it. The admin speaks «ты» in Russian. The refusals of a rule are the panel's codes (err.resolver_rule*, en.ts).
export const en = {
  "nav.dns": "DNS",
  "section.dns.desc": "How people find sites inside the tunnel: presets, the nodes’ own resolver and ad blocking",
  "dn.tabs": "DNS sections",
  "dn.tab.presets": "Presets",
  "dn.tab.blocking": "Ad blocking",
  "dn.leave.text": "There are unsaved changes. If you leave, they’re lost",

  "dn.bk.intro": "The node does not answer for the names of ads and trackers, so most ads do not load. Ads inside YouTube cannot be removed this way.",
  "dn.bk.nobody": "Nobody gets it yet: this panel has no preset that gives people the resolver of the node",
  "dn.bk.lists": "Lists",
  "dn.bk.always": "always on",
  "dn.bk.hagezi": "Ads, trackers and malicious domains, the basic set",
  "dn.bk.adguard": "Ads and trackers, built from the AdGuard and EasyList filters",
  "dn.bk.source": "source",
  "dn.bk.sourceOf": "Source of {list}",
  "dn.bk.broken": "If a site or an app broke, add its name to “Never block”",

  "dn.bk.rules": "Your own rules",
  "dn.bk.rulesSub": "One name per line, up to 1000 in a field. They cover subdomains too",
  "dn.bk.block": "Block",
  "dn.bk.blockHint": "On top of the lists",
  "dn.bk.allow": "Never block",
  "dn.bk.allowHint": "Stronger than the lists and the “Block” field",
  "dn.bk.cname": "If the panel’s name leads through a CNAME to a domain in “Block”, the panel stops opening for people with blocking",
  "dn.bk.safe": "The names of the panel, the subscriptions and the nodes are never blocked, so a rule on a domain above one of them does nothing",
  "dn.bk.reload": "Load the new rules, keep my edits",
  "dn.bk.reloaded": "The rules are up to date and your edits are still here. Check them and save",

  "dn.bk.who": "Who gets the blocking",
  "dn.bk.whoText": "People on the “{preset}” preset, if “{ads}” is on in it and a node with the list answers. Devices behind a Keenetic router do not get it",
  "dn.bk.whoApps":
    "“Never block” works in full in AmneziaWG and TrustTunnel keys, and in sing-box when every node of the subscription blocks. In Happ, Xray, INCY and the Mistgate app their own ad rule stays as well, and “Never block” does not affect it. Mihomo blocks by its own rule alone: your rules reach only its AmneziaWG servers",
  "dn.bk.names": "{n} name, {ago}|{n} names, {ago}",
  "dn.bk.nodeNone": "no list yet, does not block",
  "dn.bk.nodeOff": "the resolver is off, does not block",
  "dn.bk.nodeOld": "the agent is outdated, does not block",
  "dn.bk.openPresets": "Open the presets",

  "dn.bk.edgeT": "The Cloudflare version of the panel has no ad blocking",
  "dn.bk.edgeS": "The resolver on the nodes works here too, but only a panel on its own server hands out the ad lists",
};

type Words = Record<keyof typeof en, string>;

export const ru: Words = {
  "nav.dns": "DNS",
  "section.dns.desc": "Как люди находят сайты внутри туннеля: пресеты, свой резолвер нод и блокировка рекламы",
  "dn.tabs": "Разделы DNS",
  "dn.tab.presets": "Пресеты",
  "dn.tab.blocking": "Блокировка рекламы",
  "dn.leave.text": "Есть несохранённые изменения. Если уйти, они пропадут",

  "dn.bk.intro": "Нода не отвечает на имена рекламы и трекеров, и большая часть рекламы не загружается. Рекламу внутри YouTube так не убрать.",
  "dn.bk.nobody": "Пока её никто не получает: в этой панели нет пресета, который выдаёт людям резолвер ноды",
  "dn.bk.lists": "Списки",
  "dn.bk.always": "включены всегда",
  "dn.bk.hagezi": "Реклама, трекеры и вредоносные домены, базовый набор",
  "dn.bk.adguard": "Реклама и трекеры, собран из фильтров AdGuard и EasyList",
  "dn.bk.source": "источник",
  "dn.bk.sourceOf": "Источник списка {list}",
  "dn.bk.broken": "Если сайт или приложение сломались, впиши имя в «Не блокировать никогда»",

  "dn.bk.rules": "Свои правила",
  "dn.bk.rulesSub": "По одному имени на строку, до 1000 в поле. Действуют и на поддомены",
  "dn.bk.block": "Блокировать",
  "dn.bk.blockHint": "Вдобавок к спискам",
  "dn.bk.allow": "Не блокировать никогда",
  "dn.bk.allowHint": "Сильнее списков и поля «Блокировать»",
  "dn.bk.cname": "Если имя панели ведёт через CNAME на домен из «Блокировать», панель перестанет открываться у людей с блокировкой",
  "dn.bk.safe": "Имена панели, подписок и нод не блокируются никогда, поэтому правило на домен выше такого имени не действует",
  "dn.bk.reload": "Загрузить новые, мои правки оставить",
  "dn.bk.reloaded": "Правила свежие, твои правки на месте. Проверь и сохрани",

  "dn.bk.who": "Кто получает блокировку",
  "dn.bk.whoText": "Люди с пресетом «{preset}», если в нём включено «{ads}» и отвечает нода со списком. Устройства за роутером Keenetic её не получают",
  "dn.bk.whoApps":
    "«Не блокировать никогда» действует полностью в ключах AmneziaWG и TrustTunnel, а в sing-box, когда рекламу режут все ноды подписки. В Happ, Xray, INCY и приложении Mistgate остаётся ещё их своё правило рекламы, на него оно не действует. Mihomo режет только своим правилом: твои правила доходят лишь до его серверов AmneziaWG",
  "dn.bk.names": "{n} имя, {ago}|{n} имени, {ago}|{n} имён, {ago}",
  "dn.bk.nodeNone": "списка ещё нет, не режет",
  "dn.bk.nodeOff": "резолвер выключен, не режет",
  "dn.bk.nodeOld": "агент устарел, не режет",
  "dn.bk.openPresets": "Открыть пресеты",

  "dn.bk.edgeT": "В Cloudflare-версии панели блокировки рекламы нет",
  "dn.bk.edgeS": "Резолвер на нодах работает и здесь, но списки рекламы раздаёт только панель на своём сервере",
};

export const zh: Words = {
  "nav.dns": "DNS",
  "section.dns.desc": "用户在隧道内如何找到网站：预设、节点自有解析器和广告拦截",
  "dn.tabs": "DNS 各部分",
  "dn.tab.presets": "预设",
  "dn.tab.blocking": "广告拦截",
  "dn.leave.text": "有未保存的更改。离开后将丢失",

  "dn.bk.intro": "节点不会应答广告和跟踪器的域名，因此大部分广告不会加载。YouTube 视频内的广告无法用这种方式去除。",
  "dn.bk.nobody": "目前还没有人得到拦截：此面板没有向用户提供节点解析器的预设",
  "dn.bk.lists": "列表",
  "dn.bk.always": "始终启用",
  "dn.bk.hagezi": "广告、跟踪器和恶意域名，基础版",
  "dn.bk.adguard": "广告和跟踪器，由 AdGuard 和 EasyList 的过滤规则生成",
  "dn.bk.source": "来源",
  "dn.bk.sourceOf": "{list} 的来源",
  "dn.bk.broken": "如果某个网站或应用出现问题，请将其域名填入「永不拦截」",

  "dn.bk.rules": "自己的规则",
  "dn.bk.rulesSub": "每行一个域名，每栏最多 1000 个。对子域名同样有效",
  "dn.bk.block": "拦截",
  "dn.bk.blockHint": "在列表之外追加",
  "dn.bk.allow": "永不拦截",
  "dn.bk.allowHint": "优先于列表和「拦截」一栏",
  "dn.bk.cname": "如果面板的域名通过 CNAME 指向「拦截」中的域名，启用拦截的用户将无法打开面板",
  "dn.bk.safe": "面板、订阅和节点的域名永远不会被拦截，因此针对其上级域名的规则不起作用",
  "dn.bk.reload": "加载新规则，保留我的修改",
  "dn.bk.reloaded": "规则已是最新，你的修改仍在。请检查后保存",

  "dn.bk.who": "谁会得到拦截",
  "dn.bk.whoText": "使用「{preset}」预设、其中启用了「{ads}」且由带有列表的节点应答的用户。Keenetic 路由器后面的设备不会得到拦截",
  "dn.bk.whoApps":
    "「永不拦截」在 AmneziaWG 和 TrustTunnel 密钥中完全有效；在 sing-box 中，当订阅的所有节点都拦截广告时完全有效。在 Happ、Xray、INCY 和 Mistgate 应用中，还保留着应用自己的广告规则，「永不拦截」对它不起作用。Mihomo 只按自己的规则拦截：你的规则仅对其中的 AmneziaWG 服务器有效",
  "dn.bk.names": "{n} 个域名，{ago}",
  "dn.bk.nodeNone": "还没有列表，不拦截",
  "dn.bk.nodeOff": "解析器已关闭，不拦截",
  "dn.bk.nodeOld": "Agent 版本过旧，不拦截",
  "dn.bk.openPresets": "打开预设",

  "dn.bk.edgeT": "Cloudflare 版面板没有广告拦截",
  "dn.bk.edgeS": "节点上的解析器在这里同样可用，但只有运行在自己服务器上的面板才会下发广告列表",
};

export const fa: Words = {
  "nav.dns": "DNS",
  "section.dns.desc": "کاربران چطور درون تونل سایت‌ها را پیدا می‌کنند: پیش‌تنظیم‌ها، resolver خود نودها و مسدودسازی تبلیغات",
  "dn.tabs": "بخش‌های DNS",
  "dn.tab.presets": "پیش‌تنظیم‌ها",
  "dn.tab.blocking": "مسدودسازی تبلیغات",
  "dn.leave.text": "تغییرات ذخیره‌نشده هست. اگر خارج شوی از بین می‌روند",

  "dn.bk.intro": "نود به نام‌های تبلیغات و ردیاب‌ها پاسخ نمی‌دهد و بیشتر تبلیغات بارگذاری نمی‌شوند. تبلیغات داخل YouTube را این‌طور نمی‌توان حذف کرد.",
  "dn.bk.nobody": "هنوز کسی آن را نمی‌گیرد: این پنل پیش‌تنظیمی ندارد که resolver نود را به کاربران بدهد",
  "dn.bk.lists": "فهرست‌ها",
  "dn.bk.always": "همیشه روشن",
  "dn.bk.hagezi": "تبلیغات، ردیاب‌ها و دامنه‌های مخرب، مجموعهٔ پایه",
  "dn.bk.adguard": "تبلیغات و ردیاب‌ها، ساخته‌شده از فیلترهای AdGuard و EasyList",
  "dn.bk.source": "منبع",
  "dn.bk.sourceOf": "منبع فهرست {list}",
  "dn.bk.broken": "اگر سایتی یا برنامه‌ای از کار افتاد، نامش را در «هرگز مسدود نشود» بنویس",

  "dn.bk.rules": "قوانین خودت",
  "dn.bk.rulesSub": "در هر سطر یک نام، تا 1000 نام در هر کادر. برای زیردامنه‌ها هم اثر دارند",
  "dn.bk.block": "مسدود شود",
  "dn.bk.blockHint": "افزون بر فهرست‌ها",
  "dn.bk.allow": "هرگز مسدود نشود",
  "dn.bk.allowHint": "قوی‌تر از فهرست‌ها و کادر «مسدود شود»",
  "dn.bk.cname": "اگر نام پنل از راه CNAME به دامنه‌ای در «مسدود شود» برسد، پنل برای کسانی که مسدودسازی دارند باز نمی‌شود",
  "dn.bk.safe": "نام‌های پنل، اشتراک‌ها و نودها هرگز مسدود نمی‌شوند، پس قانونی روی دامنهٔ بالاتر از آن‌ها اثر ندارد",
  "dn.bk.reload": "بارگذاری قوانین تازه و نگه داشتن تغییرات من",
  "dn.bk.reloaded": "قوانین تازه‌اند و تغییراتت سر جایشان است. بررسی و ذخیره کن",

  "dn.bk.who": "چه کسی مسدودسازی می‌گیرد",
  "dn.bk.whoText": "کسانی که پیش‌تنظیم «{preset}» را دارند، اگر در آن «{ads}» روشن باشد و نودی که فهرست دارد پاسخ دهد. دستگاه‌های پشت روتر Keenetic آن را نمی‌گیرند",
  "dn.bk.whoApps":
    "«هرگز مسدود نشود» در کلیدهای AmneziaWG و TrustTunnel کامل اثر دارد، و در sing-box وقتی همهٔ نودهای اشتراک تبلیغات را مسدود کنند. در Happ، Xray، INCY و برنامهٔ Mistgate قانون تبلیغات خود برنامه هم می‌ماند و این گزینه روی آن اثر ندارد. Mihomo فقط با قانون خودش مسدود می‌کند: قوانین تو تنها به سرورهای AmneziaWG آن می‌رسد",
  "dn.bk.names": "{n} نام، {ago}",
  "dn.bk.nodeNone": "هنوز فهرستی ندارد، مسدود نمی‌کند",
  "dn.bk.nodeOff": "resolver خاموش است، مسدود نمی‌کند",
  "dn.bk.nodeOld": "ایجنت قدیمی است، مسدود نمی‌کند",
  "dn.bk.openPresets": "باز کردن پیش‌تنظیم‌ها",

  "dn.bk.edgeT": "نسخهٔ Cloudflare پنل مسدودسازی تبلیغات ندارد",
  "dn.bk.edgeS": "resolver روی نودها اینجا هم کار می‌کند، اما فهرست‌های تبلیغات را فقط پنلی که روی سرور خودش است پخش می‌کند",
};

export const tr: Words = {
  "nav.dns": "DNS",
  "section.dns.desc": "İnsanlar tünel içinde siteleri nasıl bulur: ön ayarlar, düğümlerin kendi çözümleyicisi ve reklam engelleme",
  "dn.tabs": "DNS bölümleri",
  "dn.tab.presets": "Ön ayarlar",
  "dn.tab.blocking": "Reklam engelleme",
  "dn.leave.text": "Kaydedilmemiş değişiklikler var. Çıkarsan kaybolurlar",

  "dn.bk.intro": "Düğüm reklam ve izleyici adlarına yanıt vermez, bu yüzden reklamların çoğu yüklenmez. YouTube içindeki reklamlar bu yolla kaldırılamaz.",
  "dn.bk.nobody": "Henüz kimse almıyor: bu panelde insanlara düğümün çözümleyicisini veren bir ön ayar yok",
  "dn.bk.lists": "Listeler",
  "dn.bk.always": "her zaman açık",
  "dn.bk.hagezi": "Reklamlar, izleyiciler ve zararlı alan adları, temel set",
  "dn.bk.adguard": "Reklamlar ve izleyiciler, AdGuard ve EasyList filtrelerinden derlenmiş",
  "dn.bk.source": "kaynak",
  "dn.bk.sourceOf": "{list} listesinin kaynağı",
  "dn.bk.broken": "Bir site veya uygulama bozulduysa adını “Asla engelleme” alanına yaz",

  "dn.bk.rules": "Kendi kuralların",
  "dn.bk.rulesSub": "Her satıra bir ad, alan başına en çok 1000. Alt alan adları için de geçerlidir",
  "dn.bk.block": "Engelle",
  "dn.bk.blockHint": "Listelere ek olarak",
  "dn.bk.allow": "Asla engelleme",
  "dn.bk.allowHint": "Listelerden ve “Engelle” alanından daha güçlü",
  "dn.bk.cname": "Panelin adı CNAME ile “Engelle” alanındaki bir alan adına gidiyorsa, panel engellemesi olan kişilerde açılmaz olur",
  "dn.bk.safe": "Panelin, aboneliklerin ve düğümlerin adları asla engellenmez, bu yüzden üstlerindeki bir alan adına yazılan kural işlemez",
  "dn.bk.reload": "Yeni kuralları yükle, değişikliklerimi koru",
  "dn.bk.reloaded": "Kurallar güncel, değişikliklerin yerinde. Kontrol edip kaydet",

  "dn.bk.who": "Engellemeyi kim alır",
  "dn.bk.whoText": "“{preset}” ön ayarını kullananlar, içinde “{ads}” açıksa ve listesi olan bir düğüm yanıt veriyorsa. Keenetic yönlendirici arkasındaki cihazlar almaz",
  "dn.bk.whoApps":
    "“Asla engelleme” AmneziaWG ve TrustTunnel anahtarlarında tam olarak geçerlidir; sing-box’ta ise aboneliğin tüm düğümleri engelliyorsa. Happ, Xray, INCY ve Mistgate uygulamasında uygulamanın kendi reklam kuralı da kalır, bu alan onu etkilemez. Mihomo yalnızca kendi kuralıyla engeller: senin kuralların sadece oradaki AmneziaWG sunucularına ulaşır",
  "dn.bk.names": "{n} ad, {ago}",
  "dn.bk.nodeNone": "henüz liste yok, engellemiyor",
  "dn.bk.nodeOff": "çözümleyici kapalı, engellemiyor",
  "dn.bk.nodeOld": "ajan eski, engellemiyor",
  "dn.bk.openPresets": "Ön ayarları aç",

  "dn.bk.edgeT": "Panelin Cloudflare sürümünde reklam engelleme yok",
  "dn.bk.edgeS": "Düğümlerdeki çözümleyici burada da çalışır, ama reklam listelerini yalnızca kendi sunucusundaki panel dağıtır",
};
