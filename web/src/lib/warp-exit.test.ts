import { describe, expect, it } from "vitest";
import { dictionaries as dict, fill, langs, type Lang, type T } from "@/i18n";
import { en } from "@/i18n/en";
import { countryCodes } from "./countries";
import { makeFmt } from "./format";
import { exitElsewhere, exitLine } from "./warp-exit";

const tOf = (lang: Lang) => Object.assign((key: keyof typeof en, vars?: Record<string, string | number>) => fill(dict[lang][key], vars), { n: () => "" }) as unknown as T;
const line = (lang: Lang, node: string, exit: string, colo: string) => exitLine(tOf(lang), makeFmt(lang, tOf(lang)), node, exit, colo);
const elsewhere = (lang: Lang, node: string, exit: string) => exitElsewhere(tOf(lang), makeFmt(lang, tOf(lang)), node, exit);

describe("where WARP comes out", () => {
  it("names the country and the data centre, and says when the country is unknown", () => {
    expect(line("ru", "DE", "DE", "FRA")).toBe("Выход: Германия · FRA");
    expect(line("ru", "DE", "", "FRA")).toBe("Выход: FRA, страна неизвестна"); // an old node
    expect(line("en", "", "DE", "FRA")).toBe("Exit: Germany · FRA"); // the node's own country is not known
    expect(line("ru", "DE", "NL", "AMS")).toBe("Выход: Нидерланды · AMS. Нода в Германии, сайты видят Нидерланды");
  });

  it("bends the names as the sentence of each language needs them", () => {
    expect(elsewhere("ru", "FI", "DE")).toBe("Нода в Финляндии, сайты видят Германию");
    expect(elsewhere("en", "DE", "NL")).toBe("The node is in Germany, sites see the Netherlands");
    expect(elsewhere("en", "DE", "PH")).toBe("The node is in Germany, sites see the Philippines");
    expect(elsewhere("tr", "DE", "NL")).toBe("Düğüm Almanya'da, siteler Hollanda'yı görüyor");
    expect(elsewhere("zh", "DE", "NL")).toBe("节点在德国，网站看到的是荷兰");
    expect(elsewhere("fa", "DE", "NL")).toBe("نود در آلمان است، سایت‌ها هلند را می‌بینند");
  });

  it("says nothing when the countries are the same or one is not known", () => {
    for (const [node, exit] of [["DE", "DE"], ["de", "DE"], ["", "DE"], ["DE", ""]] as const) expect(elsewhere("ru", node, exit)).toBe("");
  });

  it("has a sentence in every language for every country a node can be added in", () => {
    for (const lang of langs)
      for (const code of [...countryCodes, "IR"]) {
        const [from, to] = [elsewhere(lang, code, code === "DE" ? "NL" : "DE"), elsewhere(lang, code === "DE" ? "NL" : "DE", code)];
        expect(from, `${lang} ${code}`).not.toBe("");
        expect(to, `${lang} ${code}`).not.toBe("");
        expect(from + to, `${lang} ${code}`).not.toMatch(/undefined|[{}|]/);
      }
  });

  it("leaves the sentence out, not half of it, for a country it cannot bend", () => {
    expect(elsewhere("ru", "DE", "MC")).toBe("");
    expect(line("ru", "DE", "MC", "MRS")).toBe("Выход: Монако · MRS");
  });
});
