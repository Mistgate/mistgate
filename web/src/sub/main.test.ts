// @vitest-environment jsdom
import { expect, it, vi } from "vitest";
import { devPage } from "./dev-data";
import { text } from "./test-kit";

// The entry of the page with its real actions, on a sample case (the calls answer from dev-api.ts): what the other tests, which draw
// the parts with actions that only note what was asked, cannot see.

const $ = (sel: string) => document.querySelector<HTMLElement>(sel);
const click = (key: string) => $(`[data-k="${key}"]`)!.click();
const heads = () => [...document.querySelectorAll(".u-dvg h3")].map(text);
const chosen = () => $('.u-dvf [aria-pressed="true"]')?.dataset.k;

it("the chips over the devices show one kind and keep the keyboard; a key made while they hide the keys brings every kind back", async () => {
  vi.stubGlobal("matchMedia", () => ({ matches: false, addEventListener: () => {} }));
  const page = document.createElement("script");
  page.type = "application/json";
  page.id = "mg-data";
  page.textContent = JSON.stringify(devPage("case=dev-kinds&lang=ru"));
  document.body.append(page, Object.assign(document.createElement("div"), { id: "root" }));
  await import("./main");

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
