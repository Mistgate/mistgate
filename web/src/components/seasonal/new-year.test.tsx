import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it } from "vitest";
import { NewYearToggle } from "@/components/prefs";
import { inNewYearSeason, setNewYear, setNewYearClock } from "@/lib/seasonal";
import { garland, NewYear } from "./new-year";

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  act(() => {
    setNewYear(true);
    setNewYearClock();
  });
  localStorage.clear();
});

function mount(node: React.ReactNode) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  act(() => root!.render(node));
}

describe("the New Year season", () => {
  it("runs from 15 December to 14 January", () => {
    expect(inNewYearSeason(new Date(2026, 11, 14))).toBe(false);
    expect(inNewYearSeason(new Date(2026, 11, 15))).toBe(true);
    expect(inNewYearSeason(new Date(2027, 0, 14))).toBe(true);
    expect(inNewYearSeason(new Date(2027, 0, 15))).toBe(false);
    expect(inNewYearSeason(new Date(2027, 6, 1))).toBe(false);
  });

  it("hangs five bulbs per span, every one inside the window", () => {
    const g = garland(4);
    expect(g.bulbs).toHaveLength(20);
    expect(g.bulbs.every((b) => b.x > 0 && b.x < 100 && b.y >= 1 && b.y <= 8)).toBe(true);
  });
});

describe("NewYear and its switch", () => {
  it("draws nothing and offers no switch outside the season", () => {
    act(() => setNewYearClock(() => new Date(2027, 6, 1)));
    mount(
      <>
        <NewYear />
        <NewYearToggle />
      </>,
    );
    expect(host!.querySelector(".ny-g")).toBeNull();
    expect(host!.querySelector("button")).toBeNull();
    expect(host!.querySelector("[role=group]")).toBeNull();
  });

  it("is on in the season; the snowflake turns it off and the device remembers", () => {
    act(() => setNewYearClock(() => new Date(2026, 11, 20)));
    mount(
      <>
        <NewYear />
        <NewYearToggle />
      </>,
    );
    const btn = host!.querySelector<HTMLButtonElement>("button")!;
    expect(btn.getAttribute("aria-pressed")).toBe("true");
    expect(btn.getAttribute("aria-label")).toBe("Garland and snow");
    expect(btn.title).toBe("Garland and snow");
    // the 34px button sits in its own group, the same frame as the theme switch
    expect(btn.parentElement!.getAttribute("role")).toBe("group");
    expect(btn.parentElement!.getAttribute("aria-label")).toBe("New Year look");
    expect(btn.querySelector("path")!.getAttribute("d")).toMatch(/^M12\.00 20\.00L12\.00 4\.00M13\.56 5\.04/);
    expect(document.querySelector(".ny-g")).not.toBeNull();

    act(() => btn.click());
    expect(btn.getAttribute("aria-pressed")).toBe("false");
    expect(document.querySelector(".ny-g")).toBeNull();
    expect(localStorage.getItem("ny")).toBe("off");

    act(() => btn.click());
    expect(document.querySelector(".ny-g")).not.toBeNull();
    expect(localStorage.getItem("ny")).toBeNull();
  });
});
