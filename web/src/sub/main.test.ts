// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from "vitest";
import { devPage } from "./dev-data";
import { text } from "./test-kit";

// The entry of the page with its real actions, on a sample case (the calls answer from dev-api.ts): what the other tests, which draw
// the parts with actions that only note what was asked, cannot see.

const $ = (sel: string) => document.querySelector<HTMLElement>(sel);
const click = (key: string) => $(`[data-k="${key}"]`)!.click();
const heads = () => [...document.querySelectorAll(".u-dvg h3")].map(text);
const chosen = () => $('.u-dvf [aria-pressed="true"]')?.dataset.k;

const focused = () => (document.activeElement as HTMLElement | null)?.dataset.k;
const press = (key: string) => document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true }));

/** The whole page of a sample case, by its real entry. */
async function open(query: string) {
  const page = document.createElement("script");
  page.type = "application/json";
  page.id = "mg-data";
  page.textContent = JSON.stringify(devPage(query));
  document.body.replaceChildren(page, Object.assign(document.createElement("div"), { id: "root" }));
  vi.resetModules();
  await import("./main");
}

beforeEach(() => {
  vi.stubGlobal("matchMedia", () => ({ matches: false, addEventListener: () => {} }));
  Element.prototype.scrollIntoView = () => {}; // jsdom has none
  document.dir = "";
});

it("the chips over the devices show one kind and keep the keyboard; a key made while they hide the keys brings every kind back", async () => {
  await open("case=dev-kinds&lang=ru");
  click("tab-devices");
  expect([heads().length, chosen()]).toEqual([4, "dev-f-all"]);
  $('[data-k="dev-f-tg"]')!.focus();
  click("dev-f-tg");
  expect([heads(), chosen(), document.activeElement?.getAttribute("data-k")]).toEqual([["Telegram-прокси"], "dev-f-tg", "dev-f-tg"]);

  click("dev-add");
  click("add-way-key");
  click("modal-create");
  await vi.waitFor(() => expect($('[data-k="modal-done"]')).not.toBeNull(), 5000);
  expect(heads()).toEqual(["Telegram-прокси"]); // the window is open: nothing moves behind it
  click("modal-done");
  expect([heads().length, chosen()]).toEqual([4, "dev-f-all"]);
  expect(document.querySelectorAll('.u-dvg[aria-label="Ключи AmneziaVPN"] .u-dv')).toHaveLength(2);
});

it("a key made while the long list of keys is folded unfolds it, so the new row is there to look at", async () => {
  await open("case=devices-rich&lang=ru");
  click("tab-devices");
  expect($('[data-k="dev-fold-key"]')?.getAttribute("aria-expanded")).toBe("false");
  click("dev-add");
  click("add-way-key");
  click("modal-create");
  await vi.waitFor(() => expect($('[data-k="modal-done"]')).not.toBeNull(), 5000);
  click("modal-done");
  expect($('[data-k="dev-fold-key"]')?.getAttribute("aria-expanded")).toBe("true");
  expect($('[id^="amz-row-dev_"]')).not.toBeNull();
});

it("the TrustTunnel key: its row opens the window, a pick and the arrows change the link and the code, closing gives the keyboard back to the row", async () => {
  await open("case=tt-names&lang=ru");
  click("tab-devices");
  const dlg = () => $("dialog.modal")!;
  const now = () => [$('[data-k="tt-open"]')?.getAttribute("href"), $(".a-kq.only-w .id")?.textContent, $(".a-kq.only-w svg")?.getAttribute("aria-label")];
  $('[data-k="tt-show"]')!.focus();
  click("tt-show");
  expect([dlg().hasAttribute("open"), dlg().getAttribute("aria-label"), document.activeElement?.id]).toEqual([true, "Ключ TrustTunnel", "dlg-t"]);
  const first = now();
  expect(first.slice(1)).toEqual(["EDGE", "QR-код ссылки TrustTunnel: Германия EDGE"]);

  click("tt-node-1");
  const second = now();
  expect(second.slice(1)).toEqual(["FRANKFURT-MAIN-1", "QR-код ссылки TrustTunnel: Германия FRANKFURT-MAIN-1"]);
  expect(second[0]).toMatch(/^tt:/);
  expect(second[0]).not.toBe(first[0]);

  // the list is one stop of the Tab key; the arrows choose, from the last to the first and back
  const on = $('[data-k="tt-node-1"]')!;
  on.focus();
  press("ArrowDown");
  expect([focused(), $(".a-ri.on")!.dataset.k, $('[data-k="tt-open"]'), text($(".t-no .t"))]).toEqual(["tt-node-2", "tt-node-2", null, "Для этого сервера ссылки нет"]);
  press("End");
  press("ArrowRight");
  expect([focused(), now()]).toEqual(["tt-node-0", first]);
  press("ArrowUp");
  expect(focused()).toBe("tt-node-8");
  press("Home");
  expect([focused(), document.querySelectorAll('.a-ri[tabindex="0"]').length]).toEqual(["tt-node-0", 1]);
  document.dir = "rtl"; // to the left is forward
  press("ArrowLeft");
  expect(focused()).toBe("tt-node-1");

  // a phone's list stays unfolded under the arrows, and folds on a pick
  click("tt-node-change");
  press("ArrowDown");
  expect([$(".a-rcol")!.classList.contains("open"), focused()]).toEqual([true, "tt-node-2"]);
  click("tt-node-0");
  expect([$(".a-rcol")!.classList.contains("open"), focused()]).toEqual([false, "tt-node-change"]);

  // what Esc does (jsdom has no dialog.close): the browser closes the window and says so
  dlg().removeAttribute("open");
  dlg().dispatchEvent(new Event("close"));
  expect([dlg().hasAttribute("open"), focused()]).toEqual([false, "tt-show"]);
});

it("the Telegram row opens the tab of its links and puts the keyboard on it", async () => {
  await open("case=dev-kinds&lang=ru");
  click("tab-devices");
  click("tg-go");
  expect([$(".u-tab.on")!.dataset.k, focused(), $(".u-tg") !== null, $(".u-dvl")]).toEqual(["tab-telegram", "tab-telegram", true, null]);
});

it("a browser with no Clipboard API copies from a field inside the open window (the page under it is inert), and the button keeps the keyboard", async () => {
  await open("case=tt-names&lang=ru");
  click("tab-devices");
  click("tt-show");
  const taken: unknown[] = [];
  document.execCommand = () => {
    const el = document.querySelector("textarea")!;
    taken.push(el.value, el.closest("dialog") !== null);
    return true;
  };
  $('[data-k="tt-copy"]')!.focus();
  click("tt-copy");
  expect(taken).toEqual([$('[data-k="tt-open"]')!.getAttribute("href"), true]);
  expect([$('[data-k="tt-copy"]')!.dataset.cp, focused(), document.querySelector("textarea")]).toEqual(["done", "tt-copy", null]);
});

it("a person who has TrustTunnel alone: the page opens on the devices, the button of the top card opens the key and gets the keyboard back", async () => {
  await open("?case=trusttunnel-only&lang=ru");
  expect([$(".u-tab.on")!.dataset.k, $('[data-k="tt-show"]') !== null, $('[data-k="hero-add"], [data-k="dev-add"]')]).toEqual(["tab-devices", true, null]);
  $('[data-k="hero-tt"]')!.focus();
  click("hero-tt");
  expect($('[data-k="tt-open"]')).not.toBeNull();
  // a phone: the first copy of the button, the computer's, is not on screen and takes no focus
  vi.spyOn(Element.prototype, "getClientRects").mockImplementation(function (this: Element) {
    return (this.closest(".only-w") ? [] : [{}]) as unknown as DOMRectList;
  });
  $("dialog")!.removeAttribute("open");
  $("dialog")!.dispatchEvent(new Event("close"));
  expect([focused(), document.activeElement!.closest(".only-m") !== null]).toEqual(["hero-tt", true]);
  vi.restoreAllMocks();
  // with anything else to connect with, the servers stay first
  await open("?case=trusttunnel&lang=ru");
  expect([$(".u-tab.on")!.dataset.k, $('[data-k="hero-tt"]')]).toEqual(["tab-servers", null]);
});
