import type { T } from "@/i18n";
import type { Fmt } from "./format";

// The country WARP's exit is in (WarpHealthView.exit_country, the doctor's param "country"), beside the Cloudflare data centre.
// "The node is in Germany, sites see the Netherlands" bends the names: Russian needs "в Германии" and "Нидерланды", Turkish
// "Almanya'da" and "Hollanda'yı". Every country "Add node" offers is here ("where|whom"); for a country that is not, the sentence is
// left out and the row still names it.

const ru: Record<string, string> = {
  AE: "в ОАЭ|ОАЭ", AM: "в Армении|Армению", AR: "в Аргентине|Аргентину", AT: "в Австрии|Австрию", AU: "в Австралии|Австралию",
  AZ: "в Азербайджане|Азербайджан", BE: "в Бельгии|Бельгию", BG: "в Болгарии|Болгарию", BR: "в Бразилии|Бразилию",
  BY: "в Беларуси|Беларусь", CA: "в Канаде|Канаду", CH: "в Швейцарии|Швейцарию", CL: "в Чили|Чили", CN: "в Китае|Китай",
  CY: "на Кипре|Кипр", CZ: "в Чехии|Чехию", DE: "в Германии|Германию", DK: "в Дании|Данию", EE: "в Эстонии|Эстонию",
  ES: "в Испании|Испанию", FI: "в Финляндии|Финляндию", FR: "во Франции|Францию", GB: "в Великобритании|Великобританию",
  GE: "в Грузии|Грузию", GR: "в Греции|Грецию", HK: "в Гонконге|Гонконг", HR: "в Хорватии|Хорватию", HU: "в Венгрии|Венгрию",
  ID: "в Индонезии|Индонезию", IE: "в Ирландии|Ирландию", IL: "в Израиле|Израиль", IN: "в Индии|Индию", IR: "в Иране|Иран",
  IS: "в Исландии|Исландию", IT: "в Италии|Италию", JP: "в Японии|Японию", KG: "в Киргизии|Киргизию",
  KR: "в Южной Корее|Южную Корею", KZ: "в Казахстане|Казахстан", LT: "в Литве|Литву", LU: "в Люксембурге|Люксембург",
  LV: "в Латвии|Латвию", MD: "в Молдове|Молдову", MX: "в Мексике|Мексику", MY: "в Малайзии|Малайзию",
  NL: "в Нидерландах|Нидерланды", NO: "в Норвегии|Норвегию", PL: "в Польше|Польшу", PT: "в Португалии|Португалию",
  RO: "в Румынии|Румынию", RS: "в Сербии|Сербию", RU: "в России|Россию", SE: "в Швеции|Швецию", SG: "в Сингапуре|Сингапур",
  SI: "в Словении|Словению", SK: "в Словакии|Словакию", TH: "в Таиланде|Таиланд", TR: "в Турции|Турцию", TW: "на Тайване|Тайвань",
  UA: "в Украине|Украину", US: "в США|США", UZ: "в Узбекистане|Узбекистан", VN: "во Вьетнаме|Вьетнам", ZA: "в ЮАР|ЮАР",
}; // prettier-ignore

const tr: Record<string, string> = {
  AE: "BAE'de|BAE'yi", AM: "Ermenistan'da|Ermenistan'ı", AR: "Arjantin'de|Arjantin'i", AT: "Avusturya'da|Avusturya'yı",
  AU: "Avustralya'da|Avustralya'yı", AZ: "Azerbaycan'da|Azerbaycan'ı", BE: "Belçika'da|Belçika'yı", BG: "Bulgaristan'da|Bulgaristan'ı",
  BR: "Brezilya'da|Brezilya'yı", BY: "Belarus'ta|Belarus'u", CA: "Kanada'da|Kanada'yı", CH: "İsviçre'de|İsviçre'yi",
  CL: "Şili'de|Şili'yi", CN: "Çin'de|Çin'i", CY: "Kıbrıs'ta|Kıbrıs'ı", CZ: "Çekya'da|Çekya'yı", DE: "Almanya'da|Almanya'yı",
  DK: "Danimarka'da|Danimarka'yı", EE: "Estonya'da|Estonya'yı", ES: "İspanya'da|İspanya'yı", FI: "Finlandiya'da|Finlandiya'yı",
  FR: "Fransa'da|Fransa'yı", GB: "Birleşik Krallık'ta|Birleşik Krallık'ı", GE: "Gürcistan'da|Gürcistan'ı",
  GR: "Yunanistan'da|Yunanistan'ı", HK: "Hong Kong'da|Hong Kong'u", HR: "Hırvatistan'da|Hırvatistan'ı",
  HU: "Macaristan'da|Macaristan'ı", ID: "Endonezya'da|Endonezya'yı", IE: "İrlanda'da|İrlanda'yı", IL: "İsrail'de|İsrail'i",
  IN: "Hindistan'da|Hindistan'ı", IR: "İran'da|İran'ı", IS: "İzlanda'da|İzlanda'yı", IT: "İtalya'da|İtalya'yı",
  JP: "Japonya'da|Japonya'yı", KG: "Kırgızistan'da|Kırgızistan'ı", KR: "Güney Kore'de|Güney Kore'yi",
  KZ: "Kazakistan'da|Kazakistan'ı", LT: "Litvanya'da|Litvanya'yı", LU: "Lüksemburg'da|Lüksemburg'u", LV: "Letonya'da|Letonya'yı",
  MD: "Moldova'da|Moldova'yı", MX: "Meksika'da|Meksika'yı", MY: "Malezya'da|Malezya'yı", NL: "Hollanda'da|Hollanda'yı",
  NO: "Norveç'te|Norveç'i", PL: "Polonya'da|Polonya'yı", PT: "Portekiz'de|Portekiz'i", RO: "Romanya'da|Romanya'yı",
  RS: "Sırbistan'da|Sırbistan'ı", RU: "Rusya'da|Rusya'yı", SE: "İsveç'te|İsveç'i", SG: "Singapur'da|Singapur'u",
  SI: "Slovenya'da|Slovenya'yı", SK: "Slovakya'da|Slovakya'yı", TH: "Tayland'da|Tayland'ı", TR: "Türkiye'de|Türkiye'yi",
  TW: "Tayvan'da|Tayvan'ı", UA: "Ukrayna'da|Ukrayna'yı", US: "ABD'de|ABD'yi", UZ: "Özbekistan'da|Özbekistan'ı",
  VN: "Vietnam'da|Vietnam'ı", ZA: "Güney Afrika'da|Güney Afrika'yı",
}; // prettier-ignore

/** English names that take "the" in a sentence. */
const the = new Set(["AE", "BS", "CD", "CF", "DO", "GB", "GM", "KM", "KY", "MH", "MV", "NL", "PH", "SB", "SC", "TC", "US"]);

function forms(fmt: Fmt, code: string): [string, string] | null {
  const bent = fmt.lang === "ru" ? ru : fmt.lang === "tr" ? tr : null;
  if (bent) return (bent[code]?.split("|") as [string, string] | undefined) ?? null;
  const name = (fmt.lang === "en" && the.has(code) ? "the " : "") + fmt.country(code);
  return [name, name];
}

/** "The node is in Germany, sites see the Netherlands"; "" when the countries are the same, one is unknown or has no wording. */
export function exitElsewhere(t: T, fmt: Fmt, node: string, exit: string): string {
  const [at, seen] = [node.toUpperCase(), exit.toUpperCase()];
  const a = at && forms(fmt, at);
  const b = seen && forms(fmt, seen);
  return a && b && at !== seen ? t("warp.exit.elsewhere", { at: a[0], seen: b[1] }) : "";
}

/** The doctor's line of a WARP that works: "Exit: Germany · FRA", without a country (an older node sends none) "Exit: FRA, country unknown". */
export function exitLine(t: T, fmt: Fmt, node: string, exit: string, colo: string): string {
  if (!exit) return t("warp.exit.lineUnknown", { colo });
  const line = t("warp.exit.line", { country: fmt.country(exit), colo });
  const elsewhere = exitElsewhere(t, fmt, node, exit);
  return elsewhere ? t("warp.exit.lineElsewhere", { line, elsewhere }) : line;
}
