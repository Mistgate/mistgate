// @vitest-environment jsdom
import { describe, expect, it } from "vitest";
import { devPage } from "./dev-data";
import { dict } from "./i18n";
import { normalize } from "./logic";
import { answerOf, bannerText, faqFiltered } from "./feed";
import { actions, state, text } from "./test-kit";
import type { Lang, MgData } from "./types";
import { view } from "./view";

// The blocks of the server's own text (feed.ts): the announcement on top, "Анонсы", "Что нового", the questions. All of it is text of the
// server, in the page's language; none of it holds an address.

const page = (q: string, o: Partial<ReturnType<typeof state>> = {}, lang: Lang = "ru") => {
  const d = normalize(structuredClone(devPage(`case=${q}&lang=${lang}`)));
  const a = actions();
  return { d, a, el: view(d, state("android", { returning: true, lang, ...o }, lang), a) };
};
const host = /example\.(com|org)|\b\d{1,3}(\.\d{1,3}){3}\b/;

describe("the announcement on top", () => {
  it("is the first one (pinned first): title, tag, date, first line; a cross and the way to the list", () => {
    const { el, d } = page("feed");
    const ann = el.querySelector(".u-ann")!;
    expect(text(ann.querySelector(".t b"))).toBe(d.announcements[0]!.title);
    expect(text(ann.querySelector(".u-tag"))).toBe(dict.ru.fdTags.important);
    expect(text(ann.querySelector(".cl"))).toBe("С 02:00 до 03:00 обновляю серверы, соединение может пропасть на пару минут.");
    expect(ann.querySelector("[data-k=ann-more]")!.classList.contains("only-w")).toBe(true);
    expect(ann.querySelector("[data-k=ann-x]")).not.toBeNull();
  });

  it("the cross asks to close it; closed, it is gone", () => {
    const { el, a } = page("feed");
    el.querySelector<HTMLElement>("[data-k=ann-x]")!.click();
    expect(a.log).toContain("closed");
    expect(page("feed", { annClosed: true }).el.querySelector(".u-ann")).toBeNull();
  });

  it("a panel with no announcements keeps the owner's one text; the key it is closed under follows what is shown", () => {
    const { el, d } = page("feed-empty");
    expect(el.querySelector(".u-ann")).not.toBeNull();
    expect(bannerText(d)).toBe(d.announcement);
    expect(bannerText(page("feed").d)).toContain("ann1");
  });
});

describe("Анонсы and Что нового", () => {
  it("a card of announcements, the pinned one first and marked, each with its tag and date", () => {
    const { el, d } = page("feed");
    const rows = [...el.querySelectorAll(".u-row2 > .col:first-child .u-nw")];
    expect(rows).toHaveLength(d.announcements.length);
    expect(rows[0]!.classList.contains("pin")).toBe(true);
    expect(text(rows[0]!.querySelector(".u-pin"))).toBe(dict.ru.fdPinned);
    expect(rows.slice(1).some((r) => r.querySelector(".u-pin"))).toBe(false);
    expect(rows.map((r) => text(r.querySelector("h3")))).toEqual(d.announcements.map((x) => x.title));
    expect(rows.every((r) => r.querySelector(".u-tag") && /\d/.test(text(r.querySelector(".dt"))))).toBe(true);
    expect(text(el.querySelector(".u-news .u-foot2"))).toBe(dict.ru.fdAnnFoot);
  });

  it("an empty list hides the block (and the banner), the release notes stay alone", () => {
    const { el } = page("feed", {}, "ru");
    const d = normalize(structuredClone(devPage("case=feed")));
    d.announcements = [];
    const alone = view(d, state("android", { returning: true }), actions());
    expect(alone.querySelector("#u-news")).toBeNull();
    expect(alone.querySelector(".u-ann")).toBeNull();
    expect(alone.querySelector(".u-row2.one")).not.toBeNull();
    expect(alone.querySelectorAll("#u-log")).toHaveLength(1);
    expect(el.querySelector("#u-news")).not.toBeNull();
  });

  it("the owner's switch \"Show announcement\" off: neither the banner nor the list is drawn, the release notes stay", () => {
    const d = normalize(structuredClone(devPage("case=feed")));
    expect(d.announcements.length).toBeGreaterThan(0);
    d.options.show_announcement = false;
    const el = view(d, state("android", { returning: true }), actions());
    expect(el.querySelector(".u-ann")).toBeNull();
    expect(el.querySelector("#u-news")).toBeNull();
    expect(el.querySelector(".u-nw .u-pin")).toBeNull();
    expect(el.querySelector("#u-log")).not.toBeNull();
  });

  it("the release notes: the version, the date, a chip for each kind of change", () => {
    const { el } = page("feed");
    const log = el.querySelector("#u-log")!.parentElement!;
    const rel = [...log.querySelectorAll(".u-nw")];
    expect(rel.map((r) => text(r.querySelector(".ver")))).toEqual(["0.2.0", "0.1.10"]);
    expect([...rel[0]!.querySelectorAll(".u-chg .u-tag")].map(text)).toEqual([dict.ru.fdKinds.new, dict.ru.fdKinds.chg, dict.ru.fdKinds.fix]);
    expect(text(rel[0]!.querySelector("h3"))).toBe("Страница подписки стала удобнее");
    const link = log.querySelector<HTMLAnchorElement>(".u-foot2 a")!;
    expect(link.rel).toContain("noopener");
    expect(link.href).toBe("https://github.com/Mistgate/mistgate/releases");
  });

  it("both go only to a subscription that works; the other states have no block", () => {
    const d = normalize(structuredClone(devPage("case=feed")));
    d.user.status = "expired";
    const el = view(d, state("android", { returning: true }), actions());
    expect(el.querySelector(".u-below")).toBeNull();
    expect(el.querySelector(".u-ann")).toBeNull();
  });
});

describe("the questions", () => {
  it("groups as cards, a question is a button; none is open at first", () => {
    const { el, d } = page("feed");
    const cards = [...el.querySelectorAll(".u-faq .u-card")];
    expect(cards.map((c) => text(c.querySelector(".u-qh")))).toEqual(d.faq.map((g) => g.title));
    const qs = [...el.querySelectorAll<HTMLButtonElement>(".u-q button")];
    expect(qs.map((b) => b.getAttribute("aria-expanded"))).toEqual(["false", "false", "false", "false"]);
    expect(el.querySelector(".u-q .ans")).toBeNull();
    expect(text(el.querySelector(".u-hrow h2"))).toBe(dict.ru.fdFaqT);
  });

  it("a question opens its answer, lines and bullets; the next one closes it", () => {
    const { el } = page("feed");
    const btn = () => [...el.querySelectorAll<HTMLButtonElement>(".u-q button")];
    btn()[1]!.click();
    expect(btn()[1]!.getAttribute("aria-expanded")).toBe("true");
    const ans = el.querySelector(".u-q.on .ans")!;
    expect(ans.querySelectorAll("ul.u-bul li")).toHaveLength(2);
    expect(text(ans.querySelector("p"))).toBe("Столько, сколько указано в вашей подписке:");
    expect(btn()[1]!.getAttribute("aria-controls")).toBe(ans.id);
    btn()[2]!.click();
    expect(el.querySelectorAll(".u-q.on")).toHaveLength(1);
    expect(btn()[1]!.getAttribute("aria-expanded")).toBe("false");
    btn()[2]!.click();
    expect(el.querySelector(".u-q.on")).toBeNull();
  });

  it("the state of the questions (an open one, the words typed) is kept when the page is drawn again", () => {
    const { el } = page("feed", { faq: "q11", faqQ: "телефон" });
    expect(el.querySelector<HTMLInputElement>(".u-search input")!.value).toBe("телефон");
    expect(el.querySelectorAll(".u-q")).toHaveLength(2);
    expect(el.querySelectorAll(".u-q.on")).toHaveLength(1);
    expect(el.querySelector(".u-q.on .ans")).not.toBeNull();
  });

  it("the search looks in the question and the answer, every word; the empty result says so, with the support when there is one", () => {
    const { el, d } = page("feed");
    const input = el.querySelector<HTMLInputElement>(".u-search input")!;
    const type = (v: string) => {
      input.value = v;
      input.dispatchEvent(new Event("input"));
    };
    type("ПРОВАЙДЕРА");
    expect([...el.querySelectorAll(".u-q button span")].map(text)).toEqual(["Почему медленно?"]);
    type("zzz");
    expect(el.querySelector(".u-faq")).toBeNull();
    expect(text(el.querySelector(".u-faqbox .u-empty"))).toBe(dict.ru.fdFaqNone(true));
    type("");
    expect(el.querySelectorAll(".u-q")).toHaveLength(4);
    expect(faqFiltered(d.faq, "  ")).toBe(d.faq);
    expect(faqFiltered(d.faq, "телефон провайдера")).toEqual([]);
  });

  it("the help card is the last of the part under the tabs; with no questions it stands on its own", () => {
    expect(page("feed").el.querySelector(".u-below > .col + .u-ask")).not.toBeNull();
    const d = normalize(structuredClone(devPage("case=feed")));
    d.faq = [];
    d.announcements = [];
    d.whats_new = [];
    const el = view(d, state("android", { returning: true }), actions());
    expect(el.querySelector(".u-below .u-ask")).not.toBeNull();
    expect(el.querySelector(".u-faq, .u-row2")).toBeNull();
  });

  it("an answer is built from text nodes: a tag in it is only text", () => {
    const a = answerOf("<b>x</b> <img src=x onerror=alert(1)>\n- one\n- two\nlast");
    expect(a.querySelector("b, img")).toBeNull();
    expect(a.textContent).toContain("<b>x</b>");
    expect(a.querySelectorAll("li")).toHaveLength(2);
    expect(a.querySelectorAll("p")).toHaveLength(2);
  });
});

describe("every language, and right to left", () => {
  it.each(["ru", "en", "zh", "fa", "tr"] as Lang[])("%s: the three blocks draw, the labels are the page's own", (lang) => {
    const { el } = page("feed", {}, lang);
    const t = dict[lang];
    expect(el.querySelectorAll(".u-ann")).toHaveLength(1);
    expect(text(el.querySelector("#u-news"))).toBe(t.fdAnnT);
    expect(text(el.querySelector("#u-log"))).toBe(t.fdNewsT);
    expect(text(el.querySelector(".u-hrow h2"))).toBe(t.fdFaqT);
    expect(el.querySelector<HTMLInputElement>(".u-search input")!.placeholder).toBe(t.fdFaqSearch);
    expect(text(el.querySelector(".u-pin"))).toBe(t.fdPinned);
  });

  it("fa: the texts of the server are Persian, the version stays left to right", () => {
    const { el, d } = page("feed", {}, "fa");
    expect(d.lang).toBe("fa");
    expect(text(el.querySelector(".u-ann .t b"))).toMatch(/[؀-ۿ]/);
    expect(el.querySelector(".u-nw .ver")!.textContent).toBe("0.2.0");
  });

  it("the words of the page exist in all five languages, none empty", () => {
    for (const lang of ["ru", "en", "zh", "fa", "tr"] as Lang[]) {
      const t = dict[lang];
      for (const k of ["fdAnnT", "fdPinned", "fdMore", "fdAnnFoot", "fdNewsT", "fdNewsFoot", "fdNewsLink", "fdFaqT", "fdFaqSearch"] as const) expect(t[k], `${lang} ${k}`).not.toBe("");
      expect(Object.values(t.fdTags).every(Boolean)).toBe(true);
      expect(Object.keys(t.fdKinds).sort()).toEqual(["chg", "fix", "new"]);
      expect(t.fdFaqNone(true)).not.toBe(t.fdFaqNone(false));
    }
  });
});

describe("no address", () => {
  it("the announcements, the notes and the questions hold none, in any language", () => {
    for (const lang of ["ru", "en", "fa", "zh", "tr"] as Lang[]) {
      const { el } = page("feed", { faq: "q12" }, lang);
      const parts = [el.querySelector(".u-ann"), el.querySelector(".u-row2"), el.querySelector(".u-faqbox")];
      for (const p of parts) expect(p?.textContent ?? "", `${lang}`).not.toMatch(host);
    }
  });

  it("what the page reads of the feed is only the fields it knows: a stray address in it is dropped", () => {
    const raw = structuredClone(devPage("case=feed")) as MgData & Record<string, unknown>;
    (raw.announcements[0] as Record<string, unknown>).host = "leak.example.org";
    (raw.whats_new[0] as Record<string, unknown>).ip = "203.0.113.9";
    (raw.faq[0]!.items[0] as Record<string, unknown>).address = "198.51.100.7";
    const d = normalize(raw);
    expect(JSON.stringify([d.announcements, d.whats_new, d.faq])).not.toMatch(/leak|203\.0\.113|198\.51\.100/);
  });
});
