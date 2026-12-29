import { afterEach, expect, it, vi } from "vitest";
import { reloadPage } from "./unsaved";

// Turning "Hide personal info" on or off loads the page again (lib/private.ts): what was entered and is still on the screen is asked about.
const leave = () => !window.dispatchEvent(new Event("beforeunload", { cancelable: true }));
const asks = () => (reloadPage(() => {}), leave());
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

it("a text entered into any field is asked about until its field is gone", () => {
  for (const html of ['<input value="Mist">', "<textarea>Mist</textarea>"]) {
    const el = draw(html);
    expect(asks()).toBe(false);
    enter(el, "Mist 2");
    expect(asks()).toBe(true);
    enter(el, ""); // a stored text taken out is a change too
    expect(asks()).toBe(true);
    el.remove();
    expect(asks()).toBe(false);
  }
});

it("a field that was empty and is empty again is not asked about", () => {
  const el = draw("<input>");
  enter(el, "alice");
  expect(asks()).toBe(true);
  enter(el, "");
  expect(asks()).toBe(false);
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

it("an open window is asked about, whatever was done in it; the search over a page is not", () => {
  document.body.innerHTML = '<div data-window="search"></div>';
  expect(asks()).toBe(false);
  document.body.innerHTML += "<div data-window></div>";
  expect(asks()).toBe(true);
});

it("what is to be done on leaving is done only when the page is left: with “Stay” no later loading of the page does it", () => {
  const hide = () => window.dispatchEvent(new Event("pagehide"));
  const done = vi.fn();
  reloadPage(done);
  leave();
  expect(done).not.toHaveBeenCalled(); // the question is on the screen
  hide();
  expect(done).toHaveBeenCalledTimes(1);

  enter(draw("<input>"), "Mist 2");
  const stayed = vi.fn();
  reloadPage(stayed);
  expect(leave()).toBe(true);
  expect(leave()).toBe(false); // F5 later: it is not ours to ask, and "Stay" was the answer
  hide();
  expect(stayed).not.toHaveBeenCalled();

  const again = vi.fn();
  reloadPage(stayed);
  leave();
  reloadPage(again); // pressed once more
  leave();
  hide();
  expect(stayed).not.toHaveBeenCalled();
  expect(again).toHaveBeenCalledTimes(1);
});
