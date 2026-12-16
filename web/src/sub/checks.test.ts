// @vitest-environment jsdom
import { describe, expect, it } from "vitest";
import { readFileSync } from "node:fs";
import { devPage } from "./dev-data";
import { dict } from "./i18n";
import { fitsNeed, hasChecks, needOf, normalize, pickNeeds } from "./logic";
import { actions, state, text } from "./test-kit";
import type { Lang, MgData } from "./types";
import { view } from "./view";

// What opens on a server (checks.ts): the picker, the column, the rows that unfold, and the states of a server with nothing checked.

const checksCss = readFileSync("src/sub/checks.css", "utf8");
const feedCss = readFileSync("src/sub/feed.css", "utf8");
const load = (q: string, lang: Lang = "ru") => normalize(structuredClone(devPage(`case=${q}&lang=${lang}`)));
const page = (q: string, o: Partial<ReturnType<typeof state>> = {}, lang: Lang = "ru", f: (d: MgData) => void = () => {}) => {
  const d = load(q, lang);
  f(d);
  const a = actions();
  return { d, a, el: view(d, state("android", { returning: true, lang, ...o }, lang), a) };
};
const row = (el: HTMLElement, id: string) => el.querySelector<HTMLElement>(`.u-sw:has([data-k="ck-${id}"])`)!;
const sx = (el: HTMLElement, id: string) => row(el, id).querySelector<HTMLElement>(".u-sx");
const host = /example\.(com|org)|\b\d{1,3}(\.\d{1,3}){3}\b/;

describe("the table with the checks", () => {
  it("is the old table while no server has a check: no column, no picker, no rows that unfold", () => {
    const el = view(load("return"), state("android"), actions());
    expect(el.querySelector(".u-tbl")!.classList.contains("ck")).toBe(false);
    expect([...el.querySelectorAll(".u-th > span")].map(text)).toEqual(["Сервер", "Загрузка", "Маршрут", "DNS ключа", ""]);
    expect(el.querySelector(".u-need, .u-sw, .u-sx, .u-ckt")).toBeNull();
    expect(hasChecks(load("return"))).toBe(false);
  });

  it("has the column «Что открывается», a row that unfolds for each server, a line for a computer and for a phone", () => {
    const { el, d } = page("checks");
    expect([...el.querySelectorAll(".u-th > span")].map(text)).toEqual(["Сервер", "Что открывается", "Загрузка", "Маршрут", "DNS ключа", ""]);
    expect(el.querySelectorAll(".u-sw")).toHaveLength(d.servers.length);
    for (const w of el.querySelectorAll(".u-sw")) {
      expect(w.querySelectorAll(".u-tr.u-ck.only-w")).toHaveLength(1);
      expect(w.querySelectorAll("button.u-sr.only-m")).toHaveLength(1);
    }
    // the checks are the server's words, one line a row, with the tone of the dot
    expect(text(row(el, "nod_fra").querySelector(".u-ckt"))).toBe("Открывается всё");
    expect(row(el, "nod_ams").querySelector(".u-ckt")!.classList.contains("warn")).toBe(true);
    expect(row(el, "nod_mow").querySelector(".u-ckt")!.classList.contains("ru")).toBe(true);
  });

  it("a server nothing is known of says «Не проверено», and its unfolded part says why", () => {
    const { el } = page("checks", { open: "nod_hel" });
    const t = dict.ru;
    expect(text(row(el, "nod_hel").querySelector(".u-ckt"))).toBe(t.ckNone);
    expect(row(el, "nod_hel").querySelector(".u-ckt")!.classList.contains("unk")).toBe(true);
    expect(text(sx(el, "nod_hel")!.querySelector(".u-sxn"))).toBe(t.ckNoData);
    expect(sx(el, "nod_hel")!.querySelector(".u-sv, .u-sxf")).toBeNull();
  });

  it("a server that sent a check with no words still says «Не проверено», not an empty line", () => {
    const { el } = page("checks", {}, "ru", (d) => (d.servers[0]!.checks!.summary.text = ""));
    for (const w of el.querySelectorAll(".u-sw .u-ckt")) expect(text(w)).not.toBe("");
  });
});

describe("the row that unfolds", () => {
  it("folded: the buttons say «Подробнее» and are not expanded; nothing is drawn under the row", () => {
    const { el } = page("checks");
    expect(el.querySelector(".u-sx")).toBeNull();
    const b = row(el, "nod_fra").querySelector<HTMLElement>(".u-more")!;
    expect([text(b), b.getAttribute("aria-expanded"), b.hasAttribute("aria-controls")]).toEqual([dict.ru.ckMore, "false", false]);
    expect(row(el, "nod_fra").querySelector(".u-name")!.getAttribute("aria-expanded")).toBe("false");
  });

  it("the name, the button and the row of a phone each ask to unfold that server", () => {
    const { el, a } = page("checks");
    for (const sel of ['[data-k="ck-nod_fra"]', '[data-k="ckm-nod_fra"]', '[data-k="ckp-nod_fra"]']) row(el, "nod_fra").querySelector<HTMLElement>(sel)!.click();
    expect(a.log.filter((x) => x === "server nod_fra")).toHaveLength(3);
  });

  it("unfolded: the part is linked to its buttons and says «Свернуть»; only that server's is drawn", () => {
    const { el } = page("checks", { open: "nod_fra" });
    const panel = sx(el, "nod_fra")!;
    expect(el.querySelectorAll(".u-sx")).toHaveLength(1);
    expect(row(el, "nod_fra").classList.contains("open")).toBe(true);
    const b = row(el, "nod_fra").querySelector<HTMLElement>(".u-more")!;
    expect([text(b), b.getAttribute("aria-expanded"), b.getAttribute("aria-controls")]).toEqual([dict.ru.ckLess, "true", panel.id]);
    expect(row(el, "nod_fra").querySelector('[data-k="ckp-nod_fra"]')!.getAttribute("aria-expanded")).toBe("true");
    expect(panel.getAttribute("role")).toBe("region");
    expect(panel.getAttribute("aria-label")).toBe(dict.ru.ckOf("Германия · Франкфурт"));
  });

  it("holds the country the sites see, «из России», the speed, and a tile for each service with its mark", () => {
    const { el } = page("checks", { open: "nod_fra" });
    const p = sx(el, "nod_fra")!;
    const facts = [...p.querySelectorAll(".u-sxf > div")].map((x) => text(x));
    expect(facts[0]).toContain(dict.ru.ckSeen);
    expect(facts[0]).toContain("Германия");
    expect(facts[0]).not.toContain(dict.ru.ckSeenDiff("")); // the same country as the server's own: no second line
    expect(facts[1]).toContain(dict.ru.ckRuL);
    expect(facts[1]).toContain("Открывается");
    expect(facts[2]).toContain("212");
    expect(facts[2]).toContain(dict.ru.ckMbit);
    expect(facts[2]).toContain(dict.ru.ckWeekly);
    const svc = [...p.querySelectorAll(".u-sv")];
    expect(svc.map((s) => text(s.querySelector("span:not(.ck-g)")))).toEqual(["YouTube", "Discord", "Telegram", "ChatGPT", "Netflix"]);
    expect(svc.map((s) => s.querySelector(".ck-g")!.className.replace("ck-g ", ""))).toEqual(["y", "y", "y", "y", "p"]);
    expect(text(svc[4]!.querySelector("small"))).toBe("Только оригиналы");
    expect(p.querySelector(".u-sxs")!.getAttribute("role")).toBe("list");
    expect(svc.every((s) => s.getAttribute("role") === "listitem")).toBe(true);
    expect(text(p.querySelector(".u-sxn"))).toContain(dict.ru.ckAsk);
  });

  it("a service that does not open has a cross, one not checked a dot; the mark is drawn, the word is beside it", () => {
    const { el } = page("checks", { open: "nod_ams" });
    const ams = [...sx(el, "nod_ams")!.querySelectorAll(".u-sv")].map((s) => [s.className.replace("u-sv ", ""), text(s.querySelector("small"))]);
    expect(ams).toEqual([["y", "Открывается"], ["y", "Открывается"], ["y", "Открывается"], ["n", "Не открывается"], ["n", "Просит капчу"]]);
    const { el: e2 } = page("checks", { open: "nod_ber" });
    expect([...sx(e2, "nod_ber")!.querySelectorAll(".u-sv")].map((s) => s.className.replace("u-sv ", ""))).toEqual(["y", "y", "y", "u", "y"]);
    expect(sx(e2, "nod_ber")!.querySelector(".ck-g svg path")).not.toBeNull();
    expect(sx(e2, "nod_ber")!.querySelector(".ck-g")!.getAttribute("aria-hidden")).toBe("true");
  });

  it("«из России»: the server's word and a line by state; no speed yet says so; a seen country that is not the server's own is told", () => {
    const t = dict.ru;
    const { el } = page("checks", { open: "nod_ams" });
    const f = [...sx(el, "nod_ams")!.querySelectorAll(".u-sxf > div")];
    expect(text(f[1])).toContain("Частично");
    expect(text(f[1])).toContain(t.ckRuHint.part);
    expect(f[1]!.querySelector("b.warn")).not.toBeNull();
    expect(text(f[2])).toContain(t.ckNoSpeed);
    expect(f[2]!.querySelector(".mono")).toBeNull();
    const { el: e2 } = page("checks", { open: "nod_ber" });
    const f2 = [...sx(e2, "nod_ber")!.querySelectorAll(".u-sxf > div")];
    expect(text(f2[0])).toContain("Нидерланды");
    expect(text(f2[0])).toContain(t.ckSeenDiff("Германия"));
    expect(text(f2[1])).toContain(t.ckRuHint.unknown);
    expect(text(f2[2])).toContain("148");
  });

  it("the way to the support is in the note only when the page has one", () => {
    const { el } = page("checks", { open: "nod_fra" });
    expect(text(sx(el, "nod_fra")!.querySelector(".u-sxn"))).toContain(dict.ru.ckAsk);
    const d = load("checks");
    d.options.show_support = false;
    const e2 = view(d, state("android", { returning: true, open: "nod_fra" }), actions());
    expect(text(e2.querySelector(".u-sx .u-sxn"))).not.toContain(dict.ru.ckAsk);
  });

  it("a phone's row has the DNS button inside the unfolded part (its row is the one that unfolds)", () => {
    const { el } = page("checks", { open: "nod_fra" });
    const b = sx(el, "nod_fra")!.querySelector<HTMLElement>(".u-btn.only-m");
    expect(b).not.toBeNull();
    expect(row(el, "nod_fra").querySelector(".u-sr .u-ckl .u-mp")!.textContent).toBe(dict.ru.ckLess);
  });
});

describe("the picker «что нужно от сервера»", () => {
  it("the chips come in the server's order; «Любой» is pressed at first; the hint says what the rows do", () => {
    const { el, d } = page("checks");
    const chips = [...el.querySelectorAll<HTMLElement>(".u-nc button")];
    expect(chips.map(text)).toEqual(["Любое назначение", "YouTube", "Discord", "ChatGPT", "Netflix", "Через Россию"].map((x, i) => (i === 0 ? dict.ru.ckNeed.any : i === 5 ? dict.ru.ckNeed.ru : x)));
    expect(chips.map((c) => c.getAttribute("aria-pressed"))).toEqual(["true", "false", "false", "false", "false", "false"]);
    expect(text(el.querySelector(".u-nt"))).toBe(dict.ru.ckHint);
    expect(el.querySelector(".u-sw.dim")).toBeNull();
    expect(pickNeeds(d)).toContain("youtube");
  });

  it("a chip asks for its need", () => {
    const { el, a } = page("checks");
    el.querySelector<HTMLElement>('[data-k="need-discord"]')!.click();
    expect(a.log).toContain("need discord");
  });

  it("a need dims the servers the server did not list for it, and counts the ones that fit", () => {
    const { el, d } = page("checks", { need: "discord" });
    expect([...el.querySelectorAll(".u-sw")].map((w) => w.classList.contains("dim"))).toEqual(d.servers.map((s) => !fitsNeed(d, "discord", s)));
    expect(row(el, "nod_fra").classList.contains("dim")).toBe(false);
    expect(row(el, "nod_mow").classList.contains("dim")).toBe(true);
    expect(text(el.querySelector(".u-nt"))).toBe(dict.ru.ckFit(2, 5));
    expect(el.querySelector('[data-k="need-discord"]')!.getAttribute("aria-pressed")).toBe("true");
    expect(dimmedCount(el)).toBe(3);
  });

  it("a need nothing fits says so, and every row is dimmed", () => {
    const { el } = page("checks", { need: "netflix" });
    expect(text(el.querySelector(".u-nt"))).toBe(dict.ru.ckFitNone);
    expect(dimmedCount(el)).toBe(5);
  });

  it("a need the server did not offer is «any»; no picks from the server: no picker, the rows still unfold", () => {
    const d = load("checks");
    expect(needOf(d, "zzz")).toBe("any");
    expect(page("checks", { need: "zzz" }).el.querySelector(".u-sw.dim")).toBeNull();
    const { el } = page("checks", {}, "ru", (x) => (x.server_picker = []));
    expect(el.querySelector(".u-need")).toBeNull();
    expect(el.querySelectorAll(".u-sw")).toHaveLength(5);
  });
});
const dimmedCount = (el: HTMLElement) => el.querySelectorAll(".u-sw.dim").length;

describe("every language, and right to left", () => {
  it.each(["ru", "en", "zh", "fa", "tr"] as Lang[])("%s: the labels are the page's own, the checks the server's", (lang) => {
    const { el } = page("checks", { open: "nod_fra" }, lang);
    const t = dict[lang];
    expect(text(el.querySelector(".u-th > span:nth-child(2)"))).toBe(t.ckCol);
    expect(text(el.querySelector("#ck-need"))).toBe(t.ckNeedL);
    expect(text(el.querySelector(".u-nt"))).toBe(t.ckHint);
    expect(text(row(el, "nod_fra").querySelector(".u-more"))).toBe(t.ckLess);
    expect(text(row(el, "nod_hel").querySelector(".u-ckt"))).toBe(t.ckNone);
    const f = [...sx(el, "nod_fra")!.querySelectorAll(".u-sxf > div > span")].map(text);
    expect(f).toEqual([t.ckSeen, t.ckRuL, t.ckSpeedL]);
    expect(el.querySelectorAll(".u-sv")).toHaveLength(5);
  });

  it("fa: the speed number and its unit stay left to right inside the Persian line", () => {
    const { el } = page("checks", { open: "nod_fra" }, "fa");
    const speed = sx(el, "nod_fra")!.querySelector(".u-sxf > div:last-child b")!;
    expect([...speed.querySelectorAll("[dir=ltr]")]).toHaveLength(2);
    expect(text(sx(el, "nod_fra")!.querySelector(".u-sxf b"))).toMatch(/[؀-ۿ]/);
  });

  it("the words of the page exist in all five languages, none empty", () => {
    for (const lang of ["ru", "en", "zh", "fa", "tr"] as Lang[]) {
      const t = dict[lang];
      for (const k of ["ckCol", "ckNeedL", "ckHint", "ckFitNone", "ckMore", "ckLess", "ckNone", "ckNoData", "ckSeen", "ckSeenNone", "ckRuL", "ckSpeedL", "ckMbit", "ckWeekly", "ckNoSpeed", "ckAsk", "ckListAria"] as const) expect(t[k], `${lang} ${k}`).not.toBe("");
      expect(Object.keys(t.ckRuHint).sort()).toEqual(["bad", "ok", "part", "unknown"]);
      expect([t.ckFit(2, 5), t.ckSeenDiff("X"), t.ckOf("Y"), t.ckChecked("Z")].every((x) => x.length > 3)).toBe(true);
    }
  });
});

describe("motion, and the width of a phone", () => {
  it("the unfold, the chevrons and the entrance of the answers stand still when the person asks for less motion", () => {
    for (const css of [checksCss, feedCss]) {
      const block = css.slice(css.indexOf("prefers-reduced-motion"));
      expect(block.length).toBeGreaterThan(30);
      expect(block).toMatch(/animation: none|transition: none/);
    }
  });

  it("the phone has its own rules at the page's one breakpoint", () => {
    expect(checksCss).toContain("@media (max-width: 719.98px)");
    expect(feedCss).toContain("@media (max-width: 719.98px)");
  });

  it("uses start and end, never left and right, so the page reads right to left", () => {
    for (const css of [checksCss, feedCss]) expect(css).not.toMatch(/(margin|padding|border)-(left|right)|text-align: (left|right)|[^-](left|right): ?\d/);
  });
});

describe("no address", () => {
  it("the picker, the summary and the unfolded part hold none, in any language, for any row", () => {
    for (const lang of ["ru", "en", "fa", "zh", "tr"] as Lang[]) {
      for (const id of ["nod_fra", "nod_ams", "nod_hel", "nod_ber", "nod_mow"]) {
        const { el } = page("checks", { open: id, need: "youtube" }, lang);
        const parts = [el.querySelector(".u-need"), sx(el, id), ...el.querySelectorAll(".u-ckt")];
        for (const p of parts) expect(p?.textContent ?? "", `${lang} ${id}`).not.toMatch(host);
      }
    }
  });

  it("the unfolded part draws what the checks say and nothing of the server's own address, even if it were sent", () => {
    const { el } = page("checks", { open: "nod_fra" }, "ru");
    const raw = structuredClone(devPage("case=checks")) as MgData;
    (raw.servers[0]!.checks as unknown as Record<string, unknown>).host = "leak.example.org";
    (raw.servers[0]!.checks!.services[0] as unknown as Record<string, unknown>).ip = "203.0.113.9";
    const d = normalize(raw);
    expect(JSON.stringify(d.servers[0]!.checks)).not.toMatch(/leak|203\.0\.113/);
    expect(sx(el, "nod_fra")!.innerHTML).not.toContain("fra1");
  });

  it("the table's own name cell keeps the domain it always had (the panel says it); the new parts do not repeat it", () => {
    const { el } = page("checks", { open: "nod_fra" });
    expect(text(row(el, "nod_fra").querySelector(".u-name .dom"))).toBe("fra1.example.com");
    expect(row(el, "nod_fra").querySelectorAll(".dom")).toHaveLength(2); // the row of a computer and the row of a phone
    expect(sx(el, "nod_fra")!.querySelector(".dom")).toBeNull();
  });
});
