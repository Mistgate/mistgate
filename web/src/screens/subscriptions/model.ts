import { App } from "@/gen/mistgate/admin/v1/common_pb";
import { DnsCategory, DnsClient, DnsServerKind, DnsTransport, type ClientDnsSupport, type DnsPreset, type DnsProvider, type ResolverReadiness } from "@/gen/mistgate/admin/v1/dns_pb";
import { Platform, SubFormat, type SubscriptionSettings } from "@/gen/mistgate/admin/v1/subscription_pb";
import type { Key, Tx } from "@/screens/users/t";
import type { Plain } from "@/lib/plain";
import { reveal, veilText } from "@/lib/private";

// Plain shapes of what the screens edit (64-bit free, no protobuf bookkeeping): see lib/plain.ts.
export type Settings = Plain<SubscriptionSettings>;
export type Rule = Settings["rules"][number];
export type PlatformApp = Settings["apps"][number];
export type Preset = Plain<DnsPreset>;
export type DnsServerN = Preset["servers"][number];
export type SplitRuleN = Preset["split"][number];
export type Provider = Plain<DnsProvider>;
export type Variant = Provider["variants"][number];
export type ClientSupport = Plain<ClientDnsSupport>;
/** What ListDnsPresets returns: the presets, the built-in provider catalog, what each app can carry and how many nodes are ready to give their resolver out (an older panel does not count them). */
export type DnsData = { presets: Preset[]; providers: Provider[]; clientSupport: ClientSupport[]; resolverReadiness?: Plain<ResolverReadiness> | undefined };

export const formatKey: Partial<Record<SubFormat, Key>> = {
  [SubFormat.BASE64_URIS]: "subs.fmt.base64",
  [SubFormat.USER_PAGE]: "subs.fmt.page",
  [SubFormat.DECOY]: "subs.fmt.decoy",
  [SubFormat.MIHOMO_YAML]: "subs.fmt.mihomo",
  [SubFormat.XRAY_JSON]: "subs.fmt.xray",
  [SubFormat.SINGBOX_JSON]: "subs.fmt.singbox",
};
export const formatDescKey: Partial<Record<SubFormat, Key>> = {
  [SubFormat.BASE64_URIS]: "subs.fmt.base64.desc",
  [SubFormat.USER_PAGE]: "subs.fmt.page.desc",
  [SubFormat.DECOY]: "subs.fmt.decoy.desc",
  [SubFormat.MIHOMO_YAML]: "subs.fmt.mihomo.desc",
  [SubFormat.XRAY_JSON]: "subs.fmt.xray.desc",
  [SubFormat.SINGBOX_JSON]: "subs.fmt.singbox.desc",
};
/** The formats a rule can hand out, in the order the pickers list them. */
export const ruleFormats = [SubFormat.BASE64_URIS, SubFormat.MIHOMO_YAML, SubFormat.XRAY_JSON, SubFormat.SINGBOX_JSON, SubFormat.USER_PAGE, SubFormat.DECOY] as const;

/** The rule a User-Agent lands on, as the panel picks it (internal/panel/subs/format.go Choose): the first one whose text it contains, case aside; -1 for none. */
export const ruleFor = (rules: readonly Rule[], ua: string): number => rules.findIndex((r) => r.uaContains !== "" && reveal(ua).toLowerCase().includes(reveal(r.uaContains).toLowerCase()));

/** What the official sing-box apps send as their User-Agent (sing-box-for-android HTTPClient.kt, sing-box-for-apple HTTPClient.swift). */
export const singboxAgents = ["SFA (sing-box 1.14.3; language en_US)", "SFI (sing-box 1.14.3; language en_US)", "SFM (sing-box 1.14.3; language en_US)"] as const;

export const platformKey: Partial<Record<Platform, Key>> = {
  [Platform.IOS]: "subs.platform.ios",
  [Platform.ANDROID]: "subs.platform.android",
  [Platform.WINDOWS]: "subs.platform.windows",
  [Platform.MACOS]: "subs.platform.macos",
  [Platform.LINUX]: "subs.platform.linux",
};
export const platforms = [Platform.IOS, Platform.ANDROID, Platform.WINDOWS, Platform.MACOS, Platform.LINUX] as const;

export const kindKey: Partial<Record<App, Key>> = { [App.HAPP]: "subs.kind.happ", [App.AMNEZIA]: "subs.kind.amnezia" };
export const kinds = [App.HAPP, App.AMNEZIA] as const;

export const dnsKindKey: Partial<Record<DnsServerKind, Key>> = {
  [DnsServerKind.PLAIN]: "subs.dns.kind.plain",
  [DnsServerKind.DOH]: "subs.dns.kind.doh",
  [DnsServerKind.DOT]: "subs.dns.kind.dot",
};
export const dnsAddrKey: Partial<Record<DnsServerKind, Key>> = {
  [DnsServerKind.PLAIN]: "subs.dns.addr.plain",
  [DnsServerKind.DOH]: "subs.dns.addr.doh",
  [DnsServerKind.DOT]: "subs.dns.addr.dot",
};
export const dnsKinds = [DnsServerKind.PLAIN, DnsServerKind.DOH, DnsServerKind.DOT] as const;

/** The categories of the DNS tab in the order of the chips; UNSPECIFIED is a preset of the admin's own. */
export const dnsCategories = [DnsCategory.REGIONAL, DnsCategory.REGULAR, DnsCategory.NO_ADS, DnsCategory.FAMILY, DnsCategory.SECURITY] as const;
export const categoryKey: Record<DnsCategory, Key> = {
  [DnsCategory.UNSPECIFIED]: "subs.dns.cat.own",
  [DnsCategory.REGIONAL]: "subs.dns.cat.regional",
  [DnsCategory.REGULAR]: "subs.dns.cat.regular",
  [DnsCategory.NO_ADS]: "subs.dns.cat.noAds",
  [DnsCategory.FAMILY]: "subs.dns.cat.family",
  [DnsCategory.SECURITY]: "subs.dns.cat.security",
};

// A regional preset or catalog variant is filed under its country: one chip each ("1:CN"), Russia and China first.
const countryKey: Record<string, Key> = { RU: "subs.dns.cat.russia", CN: "subs.dns.cat.china" };
const countryOrder = Object.keys(countryKey);
/** The chip a preset or a catalog variant is filed under: its category, and for a regional one its country. */
export const chipOf = (x: { category: DnsCategory; country: string }): string => (x.category === DnsCategory.REGIONAL ? `${x.category}:${x.country}` : String(x.category));
/** The chips that some of the items are filed under, in display order: the regional countries, the other categories, then "own". */
export function dnsChips(items: readonly { category: DnsCategory; country: string }[]): string[] {
  const have = new Set(items.map(chipOf));
  const regional = [...have].filter((c) => c.startsWith(`${DnsCategory.REGIONAL}:`)).sort((a, b) => {
    const ia = countryOrder.indexOf(a.split(":")[1]!);
    const ib = countryOrder.indexOf(b.split(":")[1]!);
    return (ia < 0 ? countryOrder.length : ia) - (ib < 0 ? countryOrder.length : ib) || a.localeCompare(b);
  });
  const rest = [...dnsCategories.filter((c) => c !== DnsCategory.REGIONAL), DnsCategory.UNSPECIFIED].map(String).filter((c) => have.has(c));
  return [...regional, ...rest];
}
/** The country of a regional chip ("CN"), "" for any other chip. */
export const chipCountry = (chip: string): string => (chip.startsWith(`${DnsCategory.REGIONAL}:`) ? chip.slice(chip.indexOf(":") + 1) : "");
/** A rule's geo list holds a site category alone as "geosite:<name>" (internal/panel/dns/geo.go). */
const geositePrefix = "geosite:";
/** A country by its code ("cn", "IR") in the UI language: the panel's own word for Russia and China, else the browser's, else the code. */
export function countryName(code: string, t: Tx): string {
  if (code.startsWith(geositePrefix)) return code; // a site category, not a country: the subtitle names it as written
  const c = code.toUpperCase();
  const key = countryKey[c];
  if (key) return t(key);
  try {
    return new Intl.DisplayNames([t.locale], { type: "region" }).of(c) || c;
  } catch {
    return c;
  }
}
/** The text of a chip: the country of a regional one, else the category. */
export function chipLabel(chip: string, t: Tx): string {
  const country = chipCountry(chip);
  if (country) return countryName(country, t);
  const cat = Number(chip.split(":")[0]) as DnsCategory;
  return t(categoryKey[cat] ?? categoryKey[DnsCategory.REGIONAL]);
}

/**
 * The country lists the split-rule editor offers: China, Russia and Iran, the ones with a built-in preset that goes by a list (Russia and
 * China with resolvers checked from inside the country, Iran not). A rule that already holds another code shows it as well so it can be
 * seen and turned off.
 */
const geoOffered = ["cn", "ru", "ir"];
export const geoChoices = (have: readonly string[]): string[] => [...new Set([...geoOffered, ...have.filter((g) => !g.startsWith(geositePrefix))])];
/** The category names of a rule ("telegram" for "geosite:telegram"). */
export const geoCategories = (geo: readonly string[]): string[] => geo.filter((g) => g.startsWith(geositePrefix)).map((g) => g.slice(geositePrefix.length));
// The form the panel checks: lower-case letters and digits, then also - ! @, at most 64. A name the lists do not hold is not caught here or there.
const categoryRe = /^[a-z0-9][a-z0-9!@-]{0,63}$/;
/** Categories typed in one go, separated by commas, semicolons or spaces, lower-cased, with or without the "geosite:" in front: the well-formed ones and the rest. */
export function parseCategories(text: string): { ok: string[]; bad: string[] } {
  const tokens = [...new Set(text.toLowerCase().split(/[\s,;]+/).filter(Boolean))];
  const name = (n: string) => (n.startsWith(geositePrefix) ? n.slice(geositePrefix.length) : n);
  return { ok: [...new Set(tokens.map(name).filter((n) => categoryRe.test(n)))], bad: tokens.filter((n) => !categoryRe.test(name(n))) };
}
/** The geo list of a rule with these category names added (the ones it has already are not repeated). */
export const addCategories = (geo: readonly string[], names: readonly string[]): string[] => [...geo, ...names.filter((n) => !geo.includes(geositePrefix + n)).map((n) => geositePrefix + n)];
/** The geo list of a rule without this category. */
export const removeCategory = (geo: readonly string[], name: string): string[] => geo.filter((g) => g !== geositePrefix + name);
/** The country lists of a rule with `code` switched on (added at the end) or off; the others keep their order. */
export const toggleGeo = (geo: readonly string[], code: string): string[] => (geo.includes(code) ? geo.filter((g) => g !== code) : [...geo, code]);

/** The switch of a preset, left to right. */
export const dnsTransports = [DnsTransport.PLAIN, DnsTransport.DOT, DnsTransport.DOH] as const;
export const transportKey: Record<DnsTransport, Key> = {
  [DnsTransport.UNSPECIFIED]: "subs.dns.tr.plain",
  [DnsTransport.PLAIN]: "subs.dns.tr.plain",
  [DnsTransport.DOT]: "subs.dns.tr.dot",
  [DnsTransport.DOH]: "subs.dns.tr.doh",
};
const kindTransport: Record<DnsServerKind, DnsTransport> = {
  [DnsServerKind.UNSPECIFIED]: DnsTransport.PLAIN,
  [DnsServerKind.PLAIN]: DnsTransport.PLAIN,
  [DnsServerKind.DOT]: DnsTransport.DOT,
  [DnsServerKind.DOH]: DnsTransport.DOH,
};

// The panel's fallback (internal/panel/dns/transport.go, order): the preferred transport, then down DoH -> DoT -> plain,
// and only as a last resort the ones above it.
const chain = [DnsTransport.DOH, DnsTransport.DOT, DnsTransport.PLAIN];
export function transportOrder(pref: DnsTransport): DnsTransport[] {
  const i = chain.indexOf(pref);
  const at = i < 0 ? chain.length - 1 : i;
  return [...chain.slice(at), ...chain.slice(0, at)];
}

/** Catalog variants by id, each with its provider. */
export type Catalog = ReadonlyMap<string, { provider: Provider; variant: Variant }>;
export const catalogOf = (providers: readonly Provider[]): Catalog => new Map(providers.flatMap((provider) => provider.variants.map((variant) => [variant.id, { provider, variant }] as const)));

/** "Cloudflare · Family": the provider and the variant in the UI language. */
export function variantLabel(e: { provider: Provider; variant: Variant }, lang: string): string {
  const name = lang === "ru" ? e.variant.nameRu : (variantNames[lang]?.[e.variant.id] ?? e.variant.nameEn);
  return `${e.provider.name} · ${name}`;
}
// The catalog (internal/panel/dns/providers.go) names its variants in Russian and English only; these are the other
// languages of the admin.
const variantNamesZh: Record<string, string> = {
  "cloudflare/standard": "标准",
  "cloudflare/security": "安全",
  "cloudflare/family": "儿童",
  "google/standard": "标准",
  "quad9/standard": "安全",
  "adguard/default": "默认",
  "adguard/family": "儿童",
  "adguard/unfiltered": "不过滤",
  "yandex/basic": "基础",
  "yandex/safe": "安全",
  "yandex/family": "儿童",
  "mullvad/standard": "标准",
  "mullvad/adblock": "无广告",
  "mullvad/base": "广告与恶意网站",
  "opendns/familyshield": "FamilyShield",
  "dnssb/standard": "标准",
  "alidns/standard": "标准",
  "dnspod/standard": "标准",
};
const variantNamesFa: Record<string, string> = {
  "cloudflare/standard": "استاندارد",
  "cloudflare/security": "امنیت",
  "cloudflare/family": "خانواده",
  "google/standard": "استاندارد",
  "quad9/standard": "امنیت",
  "adguard/default": "پیش‌فرض",
  "adguard/family": "خانواده",
  "adguard/unfiltered": "بدون فیلتر",
  "yandex/basic": "پایه",
  "yandex/safe": "امن",
  "yandex/family": "خانواده",
  "mullvad/standard": "استاندارد",
  "mullvad/adblock": "بدون تبلیغ",
  "mullvad/base": "تبلیغ و بدافزار",
  "opendns/familyshield": "FamilyShield",
  "dnssb/standard": "استاندارد",
  "alidns/standard": "استاندارد",
  "dnspod/standard": "استاندارد",
};
const variantNamesTr: Record<string, string> = {
  "cloudflare/standard": "Standart",
  "cloudflare/security": "Güvenlik",
  "cloudflare/family": "Aile",
  "google/standard": "Standart",
  "quad9/standard": "Güvenlik",
  "adguard/default": "Varsayılan",
  "adguard/family": "Aile",
  "adguard/unfiltered": "Filtresiz",
  "yandex/basic": "Temel",
  "yandex/safe": "Güvenli",
  "yandex/family": "Aile",
  "mullvad/standard": "Standart",
  "mullvad/adblock": "Reklamsız",
  "mullvad/base": "Reklam ve zararlı yazılım",
  "opendns/familyshield": "FamilyShield",
  "dnssb/standard": "Standart",
  "alidns/standard": "Standart",
  "dnspod/standard": "Standart",
};
const variantNames: Record<string, Record<string, string>> = { zh: variantNamesZh, fa: variantNamesFa, tr: variantNamesTr };
// The catalog's notes are Russian and English only; these are the other languages of the admin.
const variantNotesZh: Record<string, string> = {
  "cloudflare/standard": "速度快，不过滤。2026 年 8 月起，俄罗斯封锁了到 Cloudflare 的 DoH，在隧道内不受影响。",
  "cloudflare/security": "拦截恶意和钓鱼网站。2026 年 8 月起，俄罗斯封锁了 DoH。",
  "cloudflare/family": "拦截恶意网站和成人内容。2026 年 8 月起，俄罗斯封锁了 DoH。",
  "google/standard": "不过滤。",
  "quad9/standard": "拦截已知的恶意和钓鱼域名。",
  "adguard/default": "拦截广告和跟踪器。",
  "adguard/family": "拦截广告、跟踪器和成人内容。",
  "adguard/unfiltered": "不拦截任何内容。",
  "yandex/basic": "俄罗斯网站解析更稳定。在俄罗斯可使用 DoH 和 DoT。",
  "yandex/safe": "拦截恶意和诈骗网站。在俄罗斯可使用 DoH 和 DoT。",
  "yandex/family": "拦截成人内容和恶意网站。在俄罗斯可使用 DoH 和 DoT。",
  "mullvad/standard": "仅支持 DoH/DoT，没有普通 DNS。该服务将于 2026-11-02 停止运营。",
  "mullvad/adblock": "拦截广告和跟踪器。仅支持 DoH/DoT。该服务将于 2026-11-02 停止运营。",
  "mullvad/base": "拦截广告、跟踪器和恶意网站。仅支持 DoH/DoT。该服务将于 2026-11-02 停止运营。",
  "opendns/familyshield": "拦截成人内容。没有 DoT：主机名尚未确认。",
  "dnssb/standard": "不记录日志，支持 DNSSEC，不过滤。",
  "alidns/standard": "国内网站解析更稳定。仅支持普通 DNS，不支持 DoH 和 DoT。",
  "dnspod/standard": "国内网站解析更稳定。仅支持普通 DNS，不支持 DoH 和 DoT。",
};
const variantNotesFa: Record<string, string> = {
  "cloudflare/standard": "سریع و بدون فیلتر. از اوت 2026 روسیه DoH به Cloudflare را مسدود کرده است؛ داخل تونل اثری ندارد.",
  "cloudflare/security": "بدافزار و سایت‌های فیشینگ را مسدود می‌کند. از اوت 2026 روسیه DoH آن را مسدود کرده است.",
  "cloudflare/family": "بدافزار و محتوای بزرگسالان را مسدود می‌کند. از اوت 2026 روسیه DoH آن را مسدود کرده است.",
  "google/standard": "بدون فیلتر.",
  "quad9/standard": "دامنه‌های شناخته‌شدهٔ بدافزار و فیشینگ را مسدود می‌کند.",
  "adguard/default": "تبلیغ‌ها و ردیاب‌ها را مسدود می‌کند.",
  "adguard/family": "تبلیغ‌ها، ردیاب‌ها و محتوای بزرگسالان را مسدود می‌کند.",
  "adguard/unfiltered": "هیچ چیزی را مسدود نمی‌کند.",
  "yandex/basic": "سایت‌های روسی را پایدارتر پیدا می‌کند. DoH و DoT در روسیه کار می‌کنند.",
  "yandex/safe": "بدافزار و سایت‌های کلاه‌برداری را مسدود می‌کند. DoH و DoT در روسیه کار می‌کنند.",
  "yandex/family": "محتوای بزرگسالان و بدافزار را مسدود می‌کند. DoH و DoT در روسیه کار می‌کنند.",
  "mullvad/standard": "فقط DoH/DoT، بدون DNS معمولی. این سرویس از 2026-11-02 کار نمی‌کند.",
  "mullvad/adblock": "تبلیغ‌ها و ردیاب‌ها را مسدود می‌کند. فقط DoH/DoT. این سرویس از 2026-11-02 کار نمی‌کند.",
  "mullvad/base": "تبلیغ‌ها، ردیاب‌ها و بدافزار را مسدود می‌کند. فقط DoH/DoT. این سرویس از 2026-11-02 کار نمی‌کند.",
  "opendns/familyshield": "محتوای بزرگسالان را مسدود می‌کند. DoT ندارد: نام میزبان آن هنوز تأیید نشده است.",
  "dnssb/standard": "بدون لاگ، با DNSSEC و بدون فیلتر.",
  "alidns/standard": "سایت‌های چینی را پایدارتر پیدا می‌کند. فقط DNS معمولی، بدون DoH و DoT.",
  "dnspod/standard": "سایت‌های چینی را پایدارتر پیدا می‌کند. فقط DNS معمولی، بدون DoH و DoT.",
};
const variantNotesTr: Record<string, string> = {
  "cloudflare/standard": "Hızlı, filtresiz. Ağustos 2026'dan beri Rusya Cloudflare'a giden DoH'yi engelliyor; tünelin içinde etkisi yok.",
  "cloudflare/security": "Zararlı ve oltalama sitelerini engeller. Ağustos 2026'dan beri Rusya bunun DoH'sini engelliyor.",
  "cloudflare/family": "Zararlı siteleri ve yetişkin içeriğini engeller. Ağustos 2026'dan beri Rusya bunun DoH'sini engelliyor.",
  "google/standard": "Filtresiz.",
  "quad9/standard": "Bilinen zararlı ve oltalama alan adlarını engeller.",
  "adguard/default": "Reklamları ve izleyicileri engeller.",
  "adguard/family": "Reklamları, izleyicileri ve yetişkin içeriğini engeller.",
  "adguard/unfiltered": "Hiçbir şeyi engellemez.",
  "yandex/basic": "Rus sitelerini daha kararlı çözümler. DoH ve DoT Rusya'da çalışır.",
  "yandex/safe": "Zararlı ve dolandırıcı siteleri engeller. DoH ve DoT Rusya'da çalışır.",
  "yandex/family": "Yetişkin içeriğini ve zararlı siteleri engeller. DoH ve DoT Rusya'da çalışır.",
  "mullvad/standard": "Yalnızca DoH/DoT, düz DNS yok. Hizmet 2026-11-02 tarihinde kapanıyor.",
  "mullvad/adblock": "Reklamları ve izleyicileri engeller. Yalnızca DoH/DoT. Hizmet 2026-11-02 tarihinde kapanıyor.",
  "mullvad/base": "Reklamları, izleyicileri ve zararlı siteleri engeller. Yalnızca DoH/DoT. Hizmet 2026-11-02 tarihinde kapanıyor.",
  "opendns/familyshield": "Yetişkin içeriğini engeller. DoT yok: sunucu adı henüz doğrulanmadı.",
  "dnssb/standard": "Kayıt tutmaz, DNSSEC destekler, filtresiz.",
  "alidns/standard": "Çin sitelerini daha kararlı çözümler. Yalnızca düz DNS; DoH ve DoT yok.",
  "dnspod/standard": "Çin sitelerini daha kararlı çözümler. Yalnızca düz DNS; DoH ve DoT yok.",
};
const variantNotes: Record<string, Record<string, string>> = { zh: variantNotesZh, fa: variantNotesFa, tr: variantNotesTr };
export const variantNote = (v: Variant, lang: string) => (lang === "ru" ? v.noteRu : (variantNotes[lang]?.[v.id] ?? v.noteEn));

type ServerLike = { address: string; kind?: DnsServerKind; providerVariant?: string };

const hasTransport = (v: Variant, t: DnsTransport) => (t === DnsTransport.PLAIN ? v.plain : t === DnsTransport.DOT ? v.dotHost !== "" : v.dohUrl !== "");

/**
 * What one app gets out of a preset's servers: the transport of the first server it can carry (null when it carries none)
 * and about how many resolvers it is handed (a catalog variant in plain DNS is its IPv4 addresses; no IPv6, the link apps
 * take IPv4 only). sing-box keeps only the first of them.
 */
export type AppResult = { client: DnsClient; transport: DnsTransport | null; resolvers: number };
export function appResults(servers: readonly ServerLike[], preferred: DnsTransport, support: readonly ClientSupport[], catalog: Catalog): AppResult[] {
  return support.map(({ client, transports }) => {
    const got = servers.flatMap((s) => {
      if (!s.providerVariant) return s.kind !== undefined && transports.includes(kindTransport[s.kind]) ? [{ t: kindTransport[s.kind], n: 1 }] : [];
      const v = catalog.get(s.providerVariant)?.variant;
      const t = v && transportOrder(preferred).find((x) => transports.includes(x) && hasTransport(v, x));
      return v && t !== undefined ? [{ t, n: t === DnsTransport.PLAIN ? Math.max(1, v.ipv4.length) : 1 }] : [];
    });
    return { client, transport: got[0]?.t ?? null, resolvers: got.reduce((n, g) => n + g.n, 0) };
  });
}

/** A copy of `items` with the element at `from` moved to `to` (out-of-range or same place: the same array). */
export function move<T>(items: readonly T[], from: number, to: number): T[] {
  if (from === to || from < 0 || to < 0 || from >= items.length || to >= items.length) return [...items];
  const out = [...items];
  const [m] = out.splice(from, 1);
  out.splice(to, 0, m!);
  return out;
}

/** The two regional-indicator letters of a country code: a flag where the system draws one. */
export function flagOf(code: string): string {
  if (!/^[A-Za-z]{2}$/.test(code)) return "";
  return [...code.toUpperCase()].map((c) => String.fromCodePoint(0x1f1e6 + c.charCodeAt(0) - 65)).join("");
}

/** The default server-name template (subsettings.DefaultNameTemplate): country and profile, including WARP twins. */
export const defaultNameTemplate = "{flag} {country} · {profile}";

/** The server name the subscription would carry: placeholders filled, spaces tidied, and dangling separators removed. */
export function renderName(template: string, v: { flag: string; country: string; node: string; profile: string }): string {
  const tpl = template.trim() === "" ? defaultNameTemplate : template;
  return tpl
    .replaceAll("{flag}", v.flag)
    .replaceAll("{country}", v.country)
    .replaceAll("{node}", v.node)
    .replaceAll("{profile}", v.profile)
    .replace(/\s+/g, " ")
    .trim()
    .replace(/^(?:·\s*)+|(?:\s*·)+$/g, "")
    .trim();
}

/**
 * The names of one person's servers, in order, by the rules of the subscription (internal/panel/subs/names.go remarks):
 * the template, the node when it renders to nothing, and a number from 2 on for a rendered name that is already taken
 * ("🇩🇪 DE · Hysteria2", "🇩🇪 DE · Hysteria2 · 64%"). A load percentage is kept in the name before duplicates are numbered.
 */
export function serverNames(template: string, servers: readonly { node: string; countryCode: string; profile: string; loadPercent?: number }[], country: (code: string) => string): string[] {
  const taken = new Set<string>();
  return servers.map((s) => {
    const baseName = renderName(template, { flag: flagOf(s.countryCode), country: s.countryCode ? country(s.countryCode.toUpperCase()) : "", node: s.node, profile: s.profile }) || s.node.trim() || "server";
    const loadSuffix = s.loadPercent === undefined ? "" : ` · ${s.loadPercent}%`;
    let name = fitHappRemark(baseName, loadSuffix, s.profile);
    for (let k = 2; taken.has(name); k++) name = fitHappRemark(baseName, `${loadSuffix} ${k}`, s.profile);
    taken.add(name);
    return name;
  });
}

const happNameMaxLength = 30;

function fitHappRemark(base: string, suffix: string, profile: string): string {
  if (base.length + suffix.length <= happNameMaxLength) return base + suffix;

  const compactProfile = compactProfileName(profile);
  if (compactProfile !== profile) {
    base = base.replaceAll(profile, compactProfile);
    if (base.length + suffix.length <= happNameMaxLength) return base + suffix;
  }

  const budget = Math.max(0, happNameMaxLength - suffix.length);
  let shortened = "";
  for (const char of base) {
    if (shortened.length + char.length > budget) break;
    shortened += char;
  }
  shortened = shortened.replace(/[ ·]+$/u, "");
  if (shortened === "") shortened = "server".slice(0, budget);
  return shortened + suffix;
}

function compactProfileName(profile: string): string {
  for (const [full, short] of [["Hysteria2", "HY2"], ["AmneziaWG", "AWG"], ["WireGuard", "WG"]] as const) {
    if (profile.slice(0, full.length).toLowerCase() === full.toLowerCase()) return short + profile.slice(full.length);
  }
  return profile;
}

/** How much of the announcement Happ shows. */
export const announceMax = 200;

/**
 * The announcement as Happ gets it (internal/panel/subs/names.go cutAnnounce): whole when it fits, else cut at the last
 * word boundary of the second half with "…", never in the middle of a word.
 */
export function cutAnnounce(text: string, max = announceMax): string {
  const r = [...text.trim()];
  if (r.length <= max) return r.join("");
  let cut = r.slice(0, max - 1);
  if (!/\s/u.test(r[max - 1]!)) {
    for (let i = cut.length - 1; i >= Math.floor(max / 2); i--) {
      if (/\s/u.test(cut[i]!)) {
        cut = cut.slice(0, i);
        break;
      }
    }
  }
  return `${cut.join("").replace(/[\s,;:—–-]+$/u, "")}…`;
}

/** "", https://… and tg://… are links a support button can open; anything else (plain http too) is refused, as by the panel. */
export const validSupportLink = (s: string) => s.trim() === "" || /^(https:\/\/|tg:\/\/)\S+$/i.test(reveal(s).trim());

/** "" or https://…: a download link, as the panel takes it (internal/panel/subsettings httpsURL). */
export const validDownload = (u: string) => u.trim() === "" || /^https:\/\/\S+$/i.test(reveal(u).trim());

/** Suffixes typed in one go: separated by commas, semicolons or spaces, lower-cased, without repeats. */
export function parseSuffixes(text: string): string[] {
  return [...new Set(text.toLowerCase().split(/[\s,;]+/).filter(Boolean))];
}

// A client-side look at a server address. It is here to tell the admin early and is lenient: the panel's own check
// (internal/panel/dns/validate.go) has the last word.
const hostRe = /^(?=.{1,253}$)[\p{L}\p{N}]([\p{L}\p{N}-]{0,61}[\p{L}\p{N}])?(\.[\p{L}\p{N}]([\p{L}\p{N}-]{0,61}[\p{L}\p{N}])?)*$/u;
const v4Re = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/;
const isV4 = (h: string) => {
  const m = v4Re.exec(h);
  return m !== null && m.slice(1).every((o) => Number(o) <= 255);
};
const isV6 = (h: string) => (h.match(/:/g)?.length ?? 0) >= 2 && /^[0-9a-f:.]+$/i.test(h) && (h.match(/::/g)?.length ?? 0) <= 1 && h.length <= 45;
const portOk = (p: string) => /^\d{1,5}$/.test(p) && Number(p) >= 1 && Number(p) <= 65535;

/** "ip", "ip:port", "[v6]" or "[v6]:port": true when it parses as an address. */
function isIpAddr(a: string): boolean {
  const br = /^\[([^\]]+)\](?::(\d+))?$/.exec(a);
  if (br) return isV6(br[1]!) && (br[2] === undefined || portOk(br[2]));
  if (isV6(a)) return true;
  const at = a.lastIndexOf(":");
  return isV4(at < 0 ? a : a.slice(0, at)) && (at < 0 || portOk(a.slice(at + 1)));
}

/** The problem with a server address as a message key. Empty text is not one here: presetProblem asks for it. */
export function serverProblem(kind: DnsServerKind, address: string): Key | null {
  const a = reveal(address).trim();
  if (a === "") return null;
  if (kind === DnsServerKind.DOH) {
    try {
      const u = new URL(a);
      return u.protocol === "https:" && u.hostname !== "" && !u.username && !u.hash ? null : "subs.dns.bad.doh";
    } catch {
      return "subs.dns.bad.doh";
    }
  }
  if (kind === DnsServerKind.DOT) {
    if (/[\s/?#@]/.test(a)) return "subs.dns.bad.dot";
    if (isIpAddr(a)) return null;
    const at = a.lastIndexOf(":");
    return hostRe.test(at < 0 ? a : a.slice(0, at)) && (at < 0 || portOk(a.slice(at + 1))) ? null : "subs.dns.bad.dot";
  }
  return isIpAddr(a) ? null : "subs.dns.bad.plain";
}

// a catalog server is valid by construction (the panel checks the id); a custom one needs a good address
const serverBad = (s: ServerLike) => !s.providerVariant && (s.address.trim() === "" || (s.kind !== undefined && serverProblem(s.kind, s.address) !== null));

/** The problem with a preset draft, as a message key, or null when it can be saved. */
export function presetProblem(p: { name: string; servers: readonly ServerLike[]; split: readonly { suffixes: readonly string[]; geo?: readonly string[]; servers: readonly ServerLike[] }[] }): Key | null {
  if (p.name.trim() === "") return "subs.dns.needName";
  if (p.servers.length === 0 || p.servers.some(serverBad)) return "subs.dns.needServer";
  // a rule needs suffixes or country lists (or both), and a server
  if (p.split.some((r) => (r.suffixes.length === 0 && (r.geo ?? []).length === 0) || r.servers.length === 0 || r.servers.some(serverBad))) return "subs.dns.needSuffix";
  return null;
}

// a catalog server goes by its id alone; the panel fills in the addresses
export const cleanServers = (l: readonly DnsServerN[]) => l.map((s) => (s.providerVariant ? { providerVariant: s.providerVariant } : { kind: s.kind, address: s.address.trim() }));
/** The split rules as the panel takes them: every field of a rule is sent back, the country lists as much as the suffixes. */
export const cleanSplit = (split: readonly SplitRuleN[]) => split.map((r) => ({ suffixes: r.suffixes, geo: r.geo, servers: cleanServers(r.servers) }));

export const emptyServer = (): DnsServerN => ({ kind: DnsServerKind.PLAIN, address: "", providerVariant: "" });
export const variantServer = (id: string): DnsServerN => ({ kind: DnsServerKind.UNSPECIFIED, address: "", providerVariant: id });

/** A URL a preview iframe can load: the admin prefix is whatever <base href> says. */
export const previewUrl = (base: string, userId: string) => new URL(`preview/user-page/${encodeURIComponent(userId)}`, base).href;

/**
 * A preset description in the UI language. The built-ins store "Russian text\nEnglish text": the first line is
 * Russian, what follows the first newline English. A description without a newline (an instance's own, or one
 * language only) comes back as it is.
 */
export function describePreset(text: string, lang: string): string {
  const at = text.indexOf("\n");
  if (at < 0) return text.trim();
  return (lang === "ru" ? text.slice(0, at) : text.slice(at + 1)).trim();
}

const punyBase = 36;
/** RFC 3492 decoding of one label without its "xn--" prefix; "" when it is not valid or there is nothing but ASCII in it. */
function punyDecode(input: string): string {
  const out: number[] = [];
  const basic = input.lastIndexOf("-");
  for (let j = 0; j < Math.max(basic, 0); j++) out.push(input.charCodeAt(j));
  let i = 0;
  let n = 128;
  let bias = 72;
  for (let idx = basic > 0 ? basic + 1 : 0; idx < input.length; ) {
    const oldi = i;
    for (let w = 1, k = punyBase; ; k += punyBase) {
      if (idx >= input.length) return "";
      const c = input.charCodeAt(idx++);
      const digit = c - 48 < 10 ? c - 22 : c - 65 < 26 ? c - 65 : c - 97 < 26 ? c - 97 : punyBase;
      if (digit >= punyBase) return "";
      i += digit * w;
      const t = k <= bias ? 1 : k >= bias + 26 ? 26 : k - bias;
      if (digit < t) break;
      w *= punyBase - t;
    }
    const len = out.length + 1;
    let delta = oldi === 0 ? Math.floor(i / 700) : Math.floor((i - oldi) / 2);
    delta += Math.floor(delta / len);
    let k = 0;
    while (delta > 455) {
      delta = Math.floor(delta / 35);
      k += punyBase;
    }
    bias = k + Math.floor((36 * delta) / (delta + 38));
    n += Math.floor(i / len);
    if (n > 0x10ffff) return "";
    i %= len;
    out.splice(i++, 0, n);
  }
  return out.some((c) => c > 127) ? String.fromCodePoint(...out) : "";
}

/** A split suffix for people: ".xn--p1ai" is shown as ".рф"; anything that is not punycode stays as it is. */
export const unicodeSuffix = (s: string) => {
  const real = reveal(s);
  const out = real.split(".").map((l) => (l.toLowerCase().startsWith("xn--") ? punyDecode(l.slice(4)) || l : l)).join(".");
  return real === s ? out : veilText(out);
};

/** The host of a server address for a chip: a DoH URL is cut to its host, the rest is shown as is. */
export function shortAddress(kind: DnsServerKind, address: string): string {
  if (kind !== DnsServerKind.DOH) return address;
  try {
    const real = reveal(address);
    const host = new URL(real).host;
    return real === address ? host : veilText(host);
  } catch {
    return address;
  }
}

// Seven of these (yandex, cloudflare, google, dnssb and the three family ones) are retired built-ins (migration 00157): one that was assigned
// or changed lives on as an own preset under its id, so its name is still translated. The built-in presets have one stored name (Russian). Any other UI language shows these while the stored name is still
// the stock one; a name an admin edited is shown as stored. The Chinese names are the ones the user page shows
// (internal/panel/dns/node.go builtinNames); model.test.ts holds both to internal/panel/dns/testdata/builtin_names.json.
// The Persian ".ru" starts with a left-to-right mark: a leading dot would otherwise take the right-to-left side of the
// Persian around it.
export const builtinNames: Record<string, { ru: string; en: string; zh: string; fa: string; tr: string }> = {
  dns_builtin_ru_split: { ru: "Россия: .ru напрямую", en: "Russia: .ru direct", zh: "俄罗斯：.ru 直连", fa: "روسیه: \u200E.ru مستقیم", tr: "Rusya: .ru doğrudan" },
  dns_builtin_ru_geo: { ru: "Россия: российские сайты напрямую (список сообщества)", en: "Russia: Russian sites direct (community list)", zh: "俄罗斯：俄罗斯网站直连（社区列表）", fa: "روسیه: سایت‌های روسی مستقیم (فهرست جامعه)", tr: "Rusya: Rus siteleri doğrudan (topluluk listesi)" },
  dns_builtin_ru_proxied: { ru: "Россия: всё через VPN", en: "Russia: all through VPN", zh: "俄罗斯：全部经 VPN", fa: "روسیه: همه‌چیز از راه VPN", tr: "Rusya: her şey VPN üzerinden" },
  dns_builtin_cn_split: { ru: "Китай: китайские сайты напрямую", en: "China: Chinese sites direct", zh: "中国：国内网站直连", fa: "چین: سایت‌های چینی مستقیم", tr: "Çin: Çin siteleri doğrudan" },
  dns_builtin_standard: { ru: "Cloudflare + Google", en: "Cloudflare + Google", zh: "Cloudflare + Google", fa: "Cloudflare + Google", tr: "Cloudflare + Google" },
  dns_builtin_adblock: { ru: "AdGuard: без рекламы", en: "AdGuard: no ads", zh: "AdGuard：无广告", fa: "AdGuard: بدون تبلیغ", tr: "AdGuard: reklamsız" },
  dns_builtin_family: { ru: "AdGuard Family: без рекламы и 18+", en: "AdGuard Family: no ads, no 18+", zh: "AdGuard Family：无广告和成人内容", fa: "AdGuard Family: بدون تبلیغ و محتوای بزرگسالان", tr: "AdGuard Family: reklam ve +18 yok" },
  dns_builtin_quad9: { ru: "Quad9: защита от вредоносных", en: "Quad9: malware blocking", zh: "Quad9：拦截恶意网站", fa: "Quad9: مسدودسازی بدافزار", tr: "Quad9: zararlı yazılım engeli" },
  dns_builtin_yandex: { ru: "Яндекс DNS", en: "Yandex DNS", zh: "Yandex DNS", fa: "Yandex DNS", tr: "Yandex DNS" },
  dns_builtin_cloudflare: { ru: "Cloudflare: без фильтров", en: "Cloudflare: no filtering", zh: "Cloudflare：无过滤", fa: "Cloudflare: بدون فیلتر", tr: "Cloudflare: filtresiz" },
  dns_builtin_google: { ru: "Google: без фильтров", en: "Google: no filtering", zh: "Google：无过滤", fa: "Google: بدون فیلتر", tr: "Google: filtresiz" },
  dns_builtin_dnssb: { ru: "DNS.SB: без фильтров", en: "DNS.SB: no filtering", zh: "DNS.SB：无过滤", fa: "DNS.SB: بدون فیلتر", tr: "DNS.SB: filtresiz" },
  dns_builtin_cloudflare_family: { ru: "Cloudflare Family: без вредоносных и 18+", en: "Cloudflare Family: no malware, no 18+", zh: "Cloudflare Family：无恶意网站和成人内容", fa: "Cloudflare Family: بدون بدافزار و محتوای بزرگسالان", tr: "Cloudflare Family: zararlı ve +18 yok" },
  dns_builtin_yandex_family: { ru: "Яндекс семейный: без 18+", en: "Yandex Family: no 18+", zh: "Yandex Family：无成人内容", fa: "Yandex Family: بدون محتوای بزرگسالان", tr: "Yandex Family: +18 yok" },
  dns_builtin_opendns_family: { ru: "OpenDNS FamilyShield: без 18+", en: "OpenDNS FamilyShield: no 18+", zh: "OpenDNS FamilyShield：无成人内容", fa: "OpenDNS FamilyShield: بدون محتوای بزرگسالان", tr: "OpenDNS FamilyShield: +18 yok" },
  dns_builtin_cloudflare_security: { ru: "Cloudflare Security: защита от вредоносных", en: "Cloudflare Security: malware blocking", zh: "Cloudflare Security：拦截恶意网站", fa: "Cloudflare Security: مسدودسازی بدافزار", tr: "Cloudflare Security: zararlı yazılım engeli" },
  dns_builtin_yandex_safe: { ru: "Яндекс безопасный: защита от вредоносных", en: "Yandex Safe: malware blocking", zh: "Yandex Safe：拦截恶意网站", fa: "Yandex Safe: مسدودسازی بدافزار", tr: "Yandex Safe: zararlı yazılım engeli" },
  dns_builtin_ir_split: { ru: "Иран: иранские сайты напрямую", en: "Iran: Iranian sites direct", zh: "伊朗：伊朗网站直连", fa: "ایران: سایت‌های ایرانی مستقیم", tr: "İran: İran siteleri doğrudan" },
  dns_builtin_tr_split: { ru: "Турция: .tr напрямую", en: "Turkey: .tr direct", zh: "土耳其：.tr 直连", fa: "ترکیه: ‎.tr مستقیم", tr: "Türkiye: .tr doğrudan" },
  dns_builtin_kz_split: { ru: "Казахстан: .kz напрямую", en: "Kazakhstan: .kz direct", zh: "哈萨克斯坦：.kz 直连", fa: "قزاقستان: ‎.kz مستقیم", tr: "Kazakistan: .kz doğrudan" },
  dns_builtin_by_split: { ru: "Беларусь: .by напрямую", en: "Belarus: .by direct", zh: "白俄罗斯：.by 直连", fa: "بلاروس: ‎.by مستقیم", tr: "Belarus: .by doğrudan" },
  dns_builtin_uz_split: { ru: "Узбекистан: .uz напрямую", en: "Uzbekistan: .uz direct", zh: "乌兹别克斯坦：.uz 直连", fa: "ازبکستان: ‎.uz مستقیم", tr: "Özbekistan: .uz doğrudan" },
  dns_builtin_ads_device: { ru: "Без рекламы на устройстве", en: "No ads on the device", zh: "设备端拦截广告", fa: "مسدودسازی تبلیغ روی دستگاه", tr: "Cihazda reklam engeli" },
  dns_builtin_node: { ru: "Резолвер Mistgate", en: "Mistgate resolver", zh: "Mistgate 解析器", fa: "ریزالور Mistgate", tr: "Mistgate çözümleyicisi" },
};

/** The name of a preset in the UI language (see builtinNames). */
export function presetName(p: { id: string; name: string }, lang: string): string {
  const b = builtinNames[p.id];
  return b && lang !== "ru" && p.name === b.ru ? (lang === "zh" || lang === "fa" || lang === "tr" ? b[lang] : b.en) : p.name;
}

// Who runs a resolver, by address: what a person knows it by ("Cloudflare · Google"), not the IPs.
const byAddress: readonly [RegExp, string][] = [
  [/^(1\.[01]\.[01]\.[1-3]$|2606:4700:4700:)/i, "Cloudflare"],
  [/^(8\.8\.[48]\.[48]$|2001:4860:4860:)/i, "Google"],
  [/^(9\.9\.9\.\d+$|149\.112\.112\.\d+$|2620:fe:)/i, "Quad9"],
  [/^94\.140\.1[45]\.\d+$/, "AdGuard"],
  [/^77\.88\.8\.\d+$/, "Яндекс"],
  [/^208\.67\.2(22\.222|20\.220)$/, "OpenDNS"],
];
const byHost: readonly [RegExp, string][] = [
  [/(^|\.)cloudflare-dns\.com$/, "Cloudflare"],
  [/(^|\.)dns\.google$/, "Google"],
  [/(^|\.)quad9\.net$/, "Quad9"],
  [/(^|\.)adguard-dns\.com$/, "AdGuard"],
  [/(^|\.)dns\.yandex\.(ru|net|com)$/, "Яндекс"],
  [/(^|\.)nextdns\.io$/, "NextDNS"],
  [/(^|\.)opendns\.com$/, "OpenDNS"],
];

/** "Cloudflare", "Google", "AdGuard"… for a resolver that is known (a catalog server by its provider), else its address (a DoH URL cut to its host). */
export function providerName(s: DnsServerN, catalog?: Catalog): string {
  if (s.providerVariant) return catalog?.get(s.providerVariant)?.provider.name ?? s.providerVariant;
  const shown = s.kind === DnsServerKind.DOH ? shortAddress(s.kind, s.address) : s.address;
  const real = reveal(shown);
  let host = real.replace(/^\[([^\]]+)\](:\d+)?$/, "$1"); // "[v6]:53" -> "v6"
  if ((host.match(/:/g)?.length ?? 0) === 1) host = host.split(":")[0]!; // "host:853", "1.1.1.1:53": without the port
  const hit = [...byAddress, ...byHost].find(([re]) => re.test(host.toLowerCase()));
  return hit ? hit[1] : real === shown ? host : veilText(host);
}

/**
 * The line that says what a preset holds: its main resolvers by provider, the transport when it is not plain and some
 * server is from the catalog, then what goes direct ("Cloudflare · Google · DoH · .ru direct"). `direct` turns the first
 * split suffix into that phrase in the UI language; `transport` names DoT/DoH; `country` names a country list ("China"),
 * which is otherwise shown by its code.
 */
export function presetSubtitle(
  p: { servers: readonly DnsServerN[]; split: readonly SplitRuleN[]; splitDirect: boolean; preferredTransport?: DnsTransport },
  direct: (suffix: string) => string,
  catalog?: Catalog,
  transport?: (t: DnsTransport) => string,
  country: (code: string) => string = (c) => c.toUpperCase(),
): string {
  const parts = [...new Set(p.servers.map((s) => providerName(s, catalog)))];
  const pref = p.preferredTransport ?? DnsTransport.PLAIN;
  if (transport && pref !== DnsTransport.PLAIN && pref !== DnsTransport.UNSPECIFIED && p.servers.some((s) => s.providerVariant)) parts.push(transport(pref));
  // the first thing that goes direct: a suffix, else (a rule of country lists only) the country code
  const rule = p.split.find((r) => r.suffixes.length > 0 || r.geo.length > 0);
  const first = rule?.suffixes[0] !== undefined ? unicodeSuffix(rule.suffixes[0]) : rule?.geo[0] && country(rule.geo[0]);
  if (p.splitDirect && first) parts.push(direct(first));
  return parts.join(" · ");
}

/** The first thing a preset's split sends direct: a suffix, else (a rule of country lists only) the country; "" when it has no rule (what a row of the list says under its servers). */
export function splitFirst(split: readonly SplitRuleN[], country: (code: string) => string): string {
  const rule = split.find((r) => r.suffixes.length > 0 || r.geo.length > 0);
  return rule?.suffixes[0] !== undefined ? unicodeSuffix(rule.suffixes[0]) : rule?.geo[0] ? country(rule.geo[0]) : "";
}

// ---- the owner's own response headers ("Response headers" tab) ----

export type ResponseHeader = Settings["responseHeaders"][number];
/** The answer formats a header can be limited to: what an app is served. */
export const headerFormats = [SubFormat.BASE64_URIS, SubFormat.MIHOMO_YAML, SubFormat.XRAY_JSON, SubFormat.SINGBOX_JSON] as const;
/** The limits the panel enforces on save (internal/panel/subsettings/headers.go); the panel is the one that refuses, this only says why early. */
export const headerLimit = { count: 20, name: 64, value: 1000, total: 4096 } as const;

/** A message of the editor: the dictionary key and what fills it. */
export type HeaderProblem = { key: Key; vars?: Record<string, string | number> };

const utf8 = new TextEncoder();
const tokenName = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;

/** Whether the panel keeps this name (any case): `reserved` is GetSubscriptionSettingsResponse.reserved_header_names, a trailing "*" being a prefix. */
export function reservedHeaderName(name: string, reserved: readonly string[]): boolean {
  const l = name.toLowerCase();
  return reserved.some((r) => (r.endsWith("*") ? l.startsWith(r.slice(0, -1).toLowerCase()) : l === r.toLowerCase()));
}

/** The entry of the panel's list of kept names that holds this name (a trailing * is a family): what the message names. */
export const reservedEntry = (name: string, reserved: readonly string[]): string | undefined => {
  const l = name.toLowerCase();
  return reserved.find((r) => (r.endsWith("*") ? l.startsWith(r.slice(0, -1).toLowerCase()) : l === r.toLowerCase()));
};

export function headerNameProblem(name: string, reserved: readonly string[]): HeaderProblem | null {
  const n = name.trim();
  if (n === "") return { key: "subs.hdr.err.noName" };
  if (n.length > headerLimit.name || !tokenName.test(n)) return { key: "subs.hdr.err.name", vars: { max: headerLimit.name } };
  if (reservedHeaderName(n, reserved)) return { key: "subs.hdr.err.reserved", vars: { name: n } };
  return null;
}

export function headerValueProblem(value: string, base64: boolean): HeaderProblem | null {
  const v = reveal(value).trim();
  if (v === "") return { key: "subs.hdr.err.noValue" };
  if (utf8.encode(v).length > headerLimit.value) return { key: "subs.hdr.err.long", vars: { max: headerLimit.value } };
  if (/\p{Cc}/u.test(v)) return { key: "subs.hdr.err.ctl" };
  if (!base64 && [...v].some((c) => c.charCodeAt(0) > 0x7f)) return { key: "subs.hdr.err.ascii" };
  return null;
}

/** The bytes one header takes in an answer, as the panel counts them: the name, the value as sent and the separators. */
export function headerSize(h: Pick<ResponseHeader, "name" | "value" | "base64">): number {
  const bytes = utf8.encode(reveal(h.value).trim()).length;
  return h.name.trim().length + (h.base64 ? 7 + 4 * Math.ceil(bytes / 3) : bytes) + 4;
}

/**
 * What goes to the panel: trimmed, a format list that names every format folded into "all", and no group id of a group that is
 * gone (`known` is the ids of the groups there are; null = not known, nothing is dropped).
 */
export function headerToSave(h: ResponseHeader, known: readonly string[] | null): ResponseHeader {
  const formats = h.formats.length === headerFormats.length ? [] : [...h.formats];
  const groupIds = !h.onlyGroups ? [] : known === null ? [...h.groupIds] : h.groupIds.filter((g) => known.includes(g));
  return { ...h, name: h.name.trim(), value: h.value.trim(), formats, groupIds };
}

/**
 * Whether an entry above this one with the same name (any case) is sent where this one would be too, so that this one is not (only the first
 * of two goes). Checked for every format and every group in `groupIds`, and for a person in none of them ("").
 */
export function headerShadowed(rows: readonly ResponseHeader[], i: number, groupIds: readonly string[]): boolean {
  const name = rows[i]!.name.trim().toLowerCase();
  if (name === "") return false;
  const fits = (h: ResponseHeader, f: SubFormat, g: string) => (h.formats.length === 0 || h.formats.includes(f)) && (!h.onlyGroups || h.groupIds.includes(g));
  const above = rows.slice(0, i).filter((q) => q.name.trim().toLowerCase() === name);
  return above.length > 0 && headerFormats.some((f) => ["", ...groupIds].some((g) => fits(rows[i]!, f, g) && above.some((q) => fits(q, f, g))));
}

// ---- the owner's own Mihomo templates ("Mihomo templates" tab) ----

export type MihomoTemplate = Settings["mihomoTemplates"][number];
/** What the panel enforces on save (internal/panel/subsettings/mihomo.go); the panel is the one that refuses, this only says why early. */
export const templateLimit = { count: 20, name: 60, bytes: 64 << 10, total: 256 << 10 } as const;
/** The largest file the editor takes from a drop or the file button; a template is far smaller, the panel says by how much. */
export const templateFileMax = 1 << 20;

export const templateBytes = (yaml: string): number => utf8.encode(reveal(yaml)).length;
/** Bytes as KiB with one decimal ("12.3"): the unit of the panel's limits. */
export const kib = (bytes: number): string => (bytes / 1024).toFixed(1);

/** A short key for a text (its length and a hash): what a query is told apart by, so that 64 KiB are not a key. */
export function textKey(s: string): string {
  let h = 5381;
  for (let i = 0; i < s.length; i++) h = ((h * 33) ^ s.charCodeAt(i)) | 0;
  return `${s.length}:${h >>> 0}`;
}

/** The text a new template starts with: one select group over every server of the person (and Auto while the panel adds it). */
export const starterTemplate = (auto: boolean): string =>
  [
    "# Use mistgate-ordered-proxies: true to include each person's servers in panel order.",
    "# Mistgate puts explicit group members first, then the person's servers, then template proxies.",
    "# This flag is only for templates; don't combine it with include-all-proxies or include-all.",
    "mixed-port: 7890",
    "mode: rule",
    "",
    "# Group block example (off by default): assign the template to Router, or change the name below.",
    "# Remove the first '# ' from each of the next three lines to enable it.",
    "# # @mistgate-if [\"Router\"]",
    "# redir-port: 1182",
    "# # @mistgate-end",
    "",
    "proxy-groups:",
    "  - name: Proxy",
    "    type: select",
    "    mistgate-ordered-proxies: true",
    `    proxies: [${auto ? "Auto, " : ""}DIRECT]`,
    "rules:",
    "  - MATCH,Proxy",
    "",
  ].join("\n");

// The panel trims Unicode White_Space and uses Go's simple, non-contextual Unicode lowercase.
export const trimTemplateName = (name: string): string => name.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, "");
export const templateNameKey = (name: string): string => Array.from(trimTemplateName(reveal(name)), (c) => c === "İ" ? "i" : c.toLowerCase()).join("");

/** What the form can say about a template before the panel does (the panel's save checks all of it again). */
export function templateProblems(rows: readonly Pick<MihomoTemplate, "name" | "yaml">[], i: number): { name: HeaderProblem | null; text: HeaderProblem | null } {
  const r = rows[i]!;
  const name = trimTemplateName(r.name);
  const key = templateNameKey(name);
  const taken = rows.some((o, j) => j !== i && templateNameKey(o.name) === key);
  const bytes = templateBytes(r.yaml);
  return {
    name: name === "" ? { key: "subs.mt.err.noName" } : [...reveal(name)].length > templateLimit.name ? { key: "subs.mt.err.nameLong", vars: { max: templateLimit.name } } : taken ? { key: "subs.mt.err.nameTaken" } : null,
    text: r.yaml.trim() === "" ? { key: "subs.mt.err.empty" } : bytes > templateLimit.bytes ? { key: "subs.mt.err.big", vars: { n: kib(bytes), max: templateLimit.bytes >> 10 } } : null,
  };
}

/** What the panel's refusal of a template says: the words without the field's path, the line of the text it names, and which template (an index of the list sent). */
export function templateRefusal(raw: string): { text: string; line?: number; index?: number } {
  const real = reveal(raw);
  let s = real.replace(/^invalid subscription settings:\s*/, "");
  let index: number | undefined;
  const m = /^mihomo_templates\[(\d+)\](?: \("(?:[^"\\]|\\.)*"\))?\.yaml:\s*/.exec(s);
  if (m) {
    index = Number(m[1]);
    s = s.slice(m[0].length);
  } else {
    const f = /^mihomo_templates\[(\d+)\]\./.exec(s);
    if (f) index = Number(f[1]);
  }
  const line = /(?:^|: )line (\d+):/.exec(s)?.[1];
  return { text: real === raw ? s : veilText(s), ...(line && { line: Number(line) }), ...(index !== undefined && { index }) };
}

// ---- the owner's own routing profiles for Happ and INCY ("Routing" tab) ----

export type RoutingProfile = Settings["routingProfiles"][number];
export type RoutingInfo = NonNullable<RoutingProfile["info"]>;
/** What the panel enforces on save (internal/panel/subsettings/routing.go); the panel is the one that refuses, this only says why early. `header` is the longest link the `routing` header holds: a longer one goes on a line of the subscription. */
export const routingLimit = { count: 20, profile: 32 << 10, input: 128 << 10, header: 3000 } as const;

/** What the panel's refusal of a profile says: the words without the field's path, and which profile (an index of the list sent). */
export function routingRefusal(raw: string): { text: string; index?: number } {
  const real = reveal(raw);
  const s = real.replace(/^invalid subscription settings:\s*/, "");
  const m = /^routing_profiles\[(\d+)\]\.(?:profile|group_ids):\s*/.exec(s);
  const text = m ? s.slice(m[0].length) : s;
  return { text: real === raw ? text : veilText(text), ...(m && { index: Number(m[1]) }) };
}

/** The mode a pasted link says: `routing/add/` adds only, `routing/onadd/` adds and turns on; null for text that is no such link. */
export function linkMode(text: string): "add" | "onadd" | null {
  const m = /:\/\/routing\/(onadd|add)\//i.exec(reveal(text).trim());
  return m ? (m[1]!.toLowerCase() as "add" | "onadd") : null;
}

/** The hosts a profile's geo files come from, in the words of a list ("geo.example.com"); empty when it has none. */
export function geoHosts(info: Pick<RoutingInfo, "geoipAddress" | "geositeAddress">): string[] {
  const host = (u: string) => {
    try {
      const real = reveal(u);
      const name = new URL(real).host;
      return real === u ? name : veilText(name);
    } catch {
      return u;
    }
  };
  return [...new Set([info.geoipAddress, info.geositeAddress].filter(Boolean).map(host))];
}
