import { describe, expect, it } from "vitest";
import { fill } from "@/i18n";
import { ru } from "@/i18n/ru";
import { agoOf, coarseDuration, dateTimeOf, dayLabel, dayOf, makeFmt, minutesText, scaleBytes, stampAtOffsetOf, stampOf } from "./format";

describe("minutesText", () => {
  const t = Object.assign((key: keyof typeof ru, vars?: Record<string, string | number>) => fill(ru[key], vars), { n: () => "" });
  it("keeps minutes up to an hour and a half, then two units", () => {
    expect(minutesText(t as never, 47)).toBe("47 мин");
    expect(minutesText(t as never, 90)).toBe("90 мин");
    expect(minutesText(t as never, 125)).toBe("2 ч 5 мин");
    expect(minutesText(t as never, 180)).toBe("3 ч");
    expect(minutesText(t as never, 2880)).toBe("2 дн");
    expect(minutesText(t as never, 3065)).toBe("2 дн 3 ч");
  });
  it("never shows nonsense for a missing or negative value", () => {
    expect(minutesText(t as never, Number(undefined))).toBe("0 мин");
    expect(minutesText(t as never, -5)).toBe("0 мин");
  });
});

describe("scaleBytes", () => {
  it("scales by 1000 for traffic and by 1024 for RAM and disk", () => {
    expect(scaleBytes(999)).toEqual({ value: 999, unit: 0 });
    expect(scaleBytes(1_500_000)).toEqual({ value: 1.5, unit: 2 });
    expect(scaleBytes(2 * 1024 ** 3, 1024)).toEqual({ value: 2, unit: 3 });
    expect(scaleBytes(3 * 1000 ** 4)).toEqual({ value: 3, unit: 4 });
  });
  it("stops at terabytes and never goes negative", () => {
    expect(scaleBytes(5000 * 1000 ** 4).unit).toBe(4);
    expect(scaleBytes(-5)).toEqual({ value: 0, unit: 0 });
  });
});

describe("coarseDuration", () => {
  it("picks days, hours or minutes", () => {
    expect(coarseDuration(27 * 86400 + 5)).toEqual([27, "d"]);
    expect(coarseDuration(5 * 3600 + 59)).toEqual([5, "h"]);
    expect(coarseDuration(540)).toEqual([9, "m"]);
    expect(coarseDuration(10)).toEqual([0, "m"]);
  });
});

describe("stampOf", () => {
  const now = new Date(2026, 8, 30, 15, 0, 0);
  const at = (d: Date) => Math.floor(d.getTime() / 1000);
  it("shows only the time for today and the date with the time for other days", () => {
    expect(stampOf(at(new Date(2026, 8, 30, 14, 6)), "en", now)).toMatch(/^14:06$/);
    const other = stampOf(at(new Date(2026, 8, 27, 3, 0)), "en", now);
    expect(other).toMatch(/27/);
    expect(other).toMatch(/03:00$/);
  });
  it("writes the day the same way everywhere, the year only when it is not this one", () => {
    expect(dateTimeOf(at(new Date(2026, 8, 28, 18, 15)), "ru", now)).toBe("28 сент., 18:15");
    expect(dayOf(at(new Date(2025, 10, 30)), "ru", now)).toMatch(/^30 нояб\. 2025/);
  });
});

describe("agoOf", () => {
  const t = (key: keyof typeof ru, vars?: Record<string, string | number>) => fill(ru[key], vars);
  it("is short in every list", () => {
    expect(agoOf(t, 1000 - 20, 1000)).toBe("только что");
    expect(agoOf(t, 10_000 - 5 * 60, 10_000)).toBe("5 мин назад");
    expect(agoOf(t, 100_000 - 3 * 3600 - 59, 100_000)).toBe("3 ч назад");
    expect(agoOf(t, 1_000_000 - 2 * 86400, 1_000_000)).toBe("2 дн назад");
    expect(agoOf(t, 1010, 1000)).toBe("только что"); // a clock a little ahead is not "in 10 s"
  });
});

describe("stampAtOffsetOf", () => {
  // 2026-11-09 07:30 UTC, seen on 2026-11-08 13:00 UTC
  const at = Date.UTC(2026, 10, 9, 7, 30) / 1000;
  const now = new Date(Date.UTC(2026, 10, 8, 13, 0));
  it("shows the time in the given offset, not in the browser's zone", () => {
    expect(stampAtOffsetOf(at, 0, "en", now)).toContain("07:30");
    expect(stampAtOffsetOf(at, 180, "en", now)).toContain("10:30");
    expect(stampAtOffsetOf(at, -300, "en", now)).toContain("02:30");
  });
  it("says only the clock for a time on the same day in that offset, and the day otherwise", () => {
    expect(stampAtOffsetOf(Date.UTC(2026, 10, 8, 20, 0) / 1000, 0, "en", now)).toBe("20:00");
    // 20:00 UTC is already the next day at UTC+5
    expect(stampAtOffsetOf(Date.UTC(2026, 10, 8, 20, 0) / 1000, 300, "en", now)).not.toBe("01:00");
    expect(stampAtOffsetOf(Date.UTC(2026, 10, 8, 20, 0) / 1000, 300, "en", now)).toContain("01:00");
  });
});

describe("a time no date can hold", () => {
  it("reads as a dash and never throws", () => {
    const f = makeFmt("ru", ((k: string) => k) as never);
    for (const unix of [9_000_000_000_000_000, -9_000_000_000_000_000, Number.NaN]) {
      expect([f.clock(unix), f.date(unix), f.dateTime(unix), f.stamp(unix), f.stampAt(unix, 180), dayLabel(((k: string) => k) as never, f, unix)]).toEqual(Array(6).fill("—"));
    }
  });
});
