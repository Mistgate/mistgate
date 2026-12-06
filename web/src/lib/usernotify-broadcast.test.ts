import { describe, expect, it, vi } from "vitest";
import { APP, BROADCAST_MAX, TG, textHasLink, textProblem } from "./usernotify";

// The broadcast's text rules as the screen applies them before the server does. The link check must say what the server's
// UserTextHasLink says (internal/panel/store/user_text_link_test.go): the two lists below are that test's, word for word.

vi.mock("@/lib/api", () => ({ userNotify: {} }));

describe("textHasLink", () => {
  it("finds every link the server finds", () => {
    for (const s of [
      "see https://example.com", "HTTP://X.IO", "WWW.example", "write t.me/x", "tg://resolve?domain=x",
      "Visit example.com", "visit Example.com tonight", "EXAMPLE.COM", "(example.com)", "example.com/path?x=1", "example.com:8443",
      "sub.example.co.uk", "my-site2.org.", "mail me@example.org", "a.example.com", "Our site: panel.vpn-name.net, thanks",
      "\nexample.com\n", "text вот example.ru", "readme.md", "x.io",
    ])
      expect(textHasLink(s), s).toBe(true);
  });

  it("lets through every text the server lets through", () => {
    for (const s of [
      "", "Works tonight: 00:00-02:00", "v2.0", "version 1.2.3 is out", "Node.js", "node.js and app.json, file.tar.gz", "т.е. сегодня", "т.д. и т.п.",
      "e.g. this", "i.e. that", "U.S.A", "5.5 GB", "5.5GB and 3.5mm", "price 5.99USD", "Mr.Smith", "St.Petersburg", "end.Next sentence",
      "tonight. Please", "wait...", "a.b", "1.", ".5", "the end.", "пример.рф", "сайт.example", "snake_case.com_x", "-.com", "a_b.com",
    ])
      expect(textHasLink(s), s).toBe(false);
  });
});

describe("textProblem", () => {
  it("an empty or blank text cannot go", () => {
    expect(textProblem("", TG | APP)).toBe("empty");
    expect(textProblem("  \n ", TG | APP)).toBe("empty");
  });

  it("counts characters, not bytes or UTF-16 units, up to the limit", () => {
    expect(textProblem("ж".repeat(BROADCAST_MAX), TG | APP)).toBe("");
    expect(textProblem("😀".repeat(BROADCAST_MAX), TG | APP)).toBe("");
    expect(textProblem("ж".repeat(BROADCAST_MAX + 1), TG | APP)).toBe("too_long");
  });

  it("trims what Go's strings.TrimSpace trims, no more and no less", () => {
    expect(textProblem("ж".repeat(BROADCAST_MAX) + "\u0085", TG | APP)).toBe("");
    expect(textProblem("ж".repeat(BROADCAST_MAX) + "﻿", TG | APP)).toBe("too_long");
    expect(textProblem("　  ", TG | APP)).toBe("empty");
  });

  it("a link stops a broadcast that goes to Telegram, and is allowed to the app alone", () => {
    const text = "status at status.example.com";
    expect(textProblem(text, TG)).toBe("link");
    expect(textProblem(text, TG | APP)).toBe("link");
    expect(textProblem(text, APP)).toBe("");
  });
});
