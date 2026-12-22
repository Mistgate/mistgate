// The Cloudflare ("edge") edition does not run everything the VPS one does yet. MeResponse.unavailable lists the feature ids
// (internal/panel/edition); the admin says so in these words instead of showing a button that does nothing. English is the
// source of truth: `ru` is type-checked against it. The admin speaks «ты». Never rename an id: the server sends them.
/** The feature ids MeResponse.unavailable carries (internal/panel/edition). */
export const editionFeatures = ["backups", "mcp", "assistant", "health_checks", "agent_logs", "panel_update", "decoy_own", "tspu_probe", "os_updates", "own_probes", "sni_scan", "trusttunnel", "subscription_host", "node_checks", "node_blocking"] as const;
export type EditionFeature = (typeof editionFeatures)[number];

export const en = {
  // the sentence for the refusal "unavailable_in_edition: feature=<id>" (src/lib/errors.ts) and the lead of every notice; {feature} is one of the names below
  "err.unavailable_in_edition": "Not available in the Cloudflare edition yet: {feature}.",
  "edition.feature.backups": "Backups",
  "edition.feature.mcp": "MCP and API tokens",
  "edition.feature.health_checks": "Tunnel checks",
  "edition.feature.agent_logs": "Node logs",
  "edition.feature.panel_update": "Updating the panel",
  "edition.feature.decoy_own": "Own decoy site",
  "edition.feature.tspu_probe": "TSPU probe of the country check",
  "edition.feature.os_updates": "Operating-system updates of the servers",
  "edition.feature.own_probes": "Own probes",
  "edition.feature.sni_scan": "Looking for sites near the node",
  "edition.feature.assistant": "The assistant",
  "edition.feature.trusttunnel": "TrustTunnel profiles and keys",
  "edition.feature.subscription_host": "Subscription host (a panel behind NAT)",
  "edition.feature.node_checks": "Node checks: IP region, sites, reach from Russia",
  "edition.feature.node_blocking": "Blocking on the node resolver",
  // what to do instead, where there is something
  "edition.hint.mcp": "Tokens you already have are listed and can be revoked; new ones cannot be created yet.",
};

export const ru: typeof en = {
  "err.unavailable_in_edition": "Пока недоступно в Cloudflare-версии: {feature}.",
  "edition.feature.backups": "Резервные копии",
  "edition.feature.mcp": "MCP и API-токены",
  "edition.feature.health_checks": "Проверки туннелей",
  "edition.feature.agent_logs": "Логи ноды",
  "edition.feature.panel_update": "Обновление панели",
  "edition.feature.decoy_own": "Свой сайт-ширма",
  "edition.feature.tspu_probe": "ТСПУ-зонд проверки из страны",
  "edition.feature.os_updates": "Обновления операционной системы серверов",
  "edition.feature.own_probes": "Свои зонды",
  "edition.feature.sni_scan": "Подбор сайтов рядом с нодой",
  "edition.feature.assistant": "Ассистент",
  "edition.feature.trusttunnel": "Профили и ключи TrustTunnel",
  "edition.feature.subscription_host": "Хост подписок (панель за NAT)",
  "edition.feature.node_checks": "Проверки ноды: регион IP, сайты, доступность из России",
  "edition.feature.node_blocking": "Блокировка на резолвере ноды",
  "edition.hint.mcp": "Уже выданные токены видны и отзываются; новые пока создать нельзя.",
};

// Simplified Chinese has one plural form: write a message without "|" (a leftover "a|b" shows the last form).
export const zh: typeof en = {
  "err.unavailable_in_edition": "Cloudflare 版暂不支持：{feature}。",
  "edition.feature.backups": "备份",
  "edition.feature.mcp": "MCP 和 API 令牌",
  "edition.feature.health_checks": "隧道检测",
  "edition.feature.agent_logs": "节点日志",
  "edition.feature.panel_update": "更新面板",
  "edition.feature.decoy_own": "自有伪装站点",
  "edition.feature.tspu_probe": "国家可达性检测的 TSPU 探测",
  "edition.feature.os_updates": "服务器操作系统更新",
  "edition.feature.own_probes": "自有探测点",
  "edition.feature.sni_scan": "查找节点附近的站点",
  "edition.feature.assistant": "助手",
  "edition.feature.trusttunnel": "TrustTunnel 配置和密钥",
  "edition.feature.subscription_host": "订阅主机（NAT 后的面板）",
  "edition.feature.node_checks": "节点检测：IP 所在地区、网站、从俄罗斯的可达性",
  "edition.feature.node_blocking": "节点解析器的拦截功能",
  "edition.hint.mcp": "已有的令牌可以查看和吊销，暂时无法创建新令牌。",
};

export const fa: typeof en = {
  "err.unavailable_in_edition": "هنوز در نسخهٔ Cloudflare در دسترس نیست: {feature}.",
  "edition.feature.backups": "نسخه‌های پشتیبان",
  "edition.feature.mcp": "MCP و توکن‌های API",
  "edition.feature.health_checks": "بررسی تونل‌ها",
  "edition.feature.agent_logs": "لاگ‌های نود",
  "edition.feature.panel_update": "به‌روزرسانی پنل",
  "edition.feature.decoy_own": "سایت پوششی اختصاصی",
  "edition.feature.tspu_probe": "نقطهٔ سنجش TSPU در بررسی از داخل کشور",
  "edition.feature.os_updates": "به‌روزرسانی سیستم‌عامل سرورها",
  "edition.feature.own_probes": "نقاط سنجش خودت",
  "edition.feature.sni_scan": "یافتن سایت‌های نزدیک نود",
  "edition.feature.assistant": "دستیار",
  "edition.feature.trusttunnel": "پروفایل‌ها و کلیدهای TrustTunnel",
  "edition.feature.subscription_host": "میزبان اشتراک (پنل پشت NAT)",
  "edition.feature.node_checks": "بررسی‌های نود: منطقه IP، سایت‌ها، دسترسی از روسیه",
  "edition.feature.node_blocking": "مسدودسازی در ریزالور نود",
  "edition.hint.mcp": "توکن‌هایی که قبلاً صادر شده‌اند دیده و ابطال می‌شوند؛ ساختن توکن جدید هنوز ممکن نیست.",
};

export const tr: typeof en = {
  "err.unavailable_in_edition": "Cloudflare sürümünde henüz yok: {feature}.",
  "edition.feature.backups": "Yedekler",
  "edition.feature.mcp": "MCP ve API token'ları",
  "edition.feature.health_checks": "Tünel kontrolleri",
  "edition.feature.agent_logs": "Düğüm günlükleri",
  "edition.feature.panel_update": "Paneli güncelleme",
  "edition.feature.decoy_own": "Kendi kamuflaj sitesi",
  "edition.feature.tspu_probe": "Ülke kontrolünün TSPU ölçüm noktası",
  "edition.feature.os_updates": "Sunucuların işletim sistemi güncellemeleri",
  "edition.feature.own_probes": "Kendi ölçüm noktaların",
  "edition.feature.sni_scan": "Düğümün yakınındaki siteleri bulma",
  "edition.feature.assistant": "Asistan",
  "edition.feature.trusttunnel": "TrustTunnel profilleri ve anahtarları",
  "edition.feature.subscription_host": "Abonelik sunucusu (NAT arkasındaki panel)",
  "edition.feature.node_checks": "Düğüm kontrolleri: IP bölgesi, siteler, Rusya'dan erişim",
  "edition.feature.node_blocking": "Düğüm çözümleyicisinde engelleme",
  "edition.hint.mcp": "Daha önce verilmiş token'lar listelenir ve iptal edilebilir; yenileri henüz oluşturulamaz.",
};
