import { afterEach, expect, it, vi } from "vitest";
import { reloadPage } from "./unsaved";

// Turning "Hide personal info" on or off loads the page again (lib/private.ts): what was entered and is still on the screen is asked about.
const asks = () => (reloadPage(), !window.dispatchEvent(new Event("beforeunload", { cancelable: true })));
afterEach(() => void (document.body.innerHTML = ""));

const draw = (html: string) => {
  document.body.innerHTML = html;
  return document.querySelector<HTMLInputElement>("input, textarea")!;
};
const enter = (el: HTMLInputElement, value: string) => {
  el.focus();
  el.value = value;
  el.dispatchEvent(new Event("input", { bubbles: true }));
};

it("a text entered into any field is asked about until it is as it was, or its field is gone", () => {
  for (const html of ['<input value="Mist">', "<textarea>Mist</textarea>"]) {
    const el = draw(html);
    expect(asks()).toBe(false);
    enter(el, "Mist 2");
    expect(asks()).toBe(true);
    el.blur();
    el.focus(); // coming back to it does not make the new text the old one
    expect(asks()).toBe(true);
    enter(el, "Mist");
    expect(asks()).toBe(false);
    enter(el, ""); // a stored text taken out is a change too
    expect(asks()).toBe(true);
    el.remove();
    expect(asks()).toBe(false);
  }
});

it("a field that stops the event is seen as well", () => {
  const el = draw("<input>");
  const stop = vi.fn((e: Event) => e.stopPropagation());
  el.addEventListener("input", stop);
  enter(el, "a token");
  expect(stop).toHaveBeenCalled();
  expect(asks()).toBe(true);
});

it("a field that only looks for something is not asked about, nor is a tick on a page", () => {
  enter(draw("<input data-find>"), "alice");
  expect(asks()).toBe(false);
  draw('<input type="checkbox">').click();
  expect(asks()).toBe(false);
});

it("a window is asked about while it is open, also when the field was on an earlier step of it; the search over it is not", () => {
  const el = draw("<div data-window><input></div>");
  enter(el, "alice");
  el.remove();
  expect(asks()).toBe(true);
  document.querySelector("[data-window]")!.remove();
  expect(asks()).toBe(false);
  enter(draw("<div data-window><input data-find></div>"), "hide");
  expect(asks()).toBe(false);
  draw('<div data-window><input type="checkbox"></div>').click();
  expect(asks()).toBe(true);
});
