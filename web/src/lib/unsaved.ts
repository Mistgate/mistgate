import { useEffect } from "react";

// "Hide personal info", on or off, loads the page again, and with that goes whatever was entered and not saved. So the browser asks first.
//
// What was entered into a field is seen here, for every field there is and will be: no form has to say it. A question too many (a form
// that was saved and is still on the screen) is fine, a lost text is not. A field that only looks for something has `data-find`.
// A switch, a choice from a list, an order, a removed row are not entered into a field: a form with these says so (useUnsaved), most of
// them through what they share (the save bars, useEdits, useLeaveGuard).

type Field = HTMLInputElement | HTMLTextAreaElement;
const before = new WeakMap<Field, string>(); // what the field held when the person came to it
const entered = new Set<Field>();
const windows = new WeakSet<Element>();

const fieldOf = ({ target: el }: Event) => ((el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) && !el.closest("[data-find]") ? el : null);
document.addEventListener("focusin", (e) => {
  const el = fieldOf(e);
  if (el && !entered.has(el)) before.set(el, el.value);
});
document.addEventListener(
  "input",
  (e) => {
    const el = fieldOf(e);
    if (!el) return;
    for (const old of entered) if (!old.isConnected) entered.delete(old);
    if (el.type !== "checkbox" && el.type !== "radio") entered.add(el); // a tick is a choice: on a page its form says so
    // a window is there until its work is done or given up: what was entered on an earlier step of it is not saved either
    const win = el.closest("[data-window]");
    if (win) windows.add(win);
  },
  true, // before the page has a chance to stop it
);

const forms = new Set<object>();

/** This form holds changes that are not saved, and not all of them are entered into a field. */
export function useUnsaved(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return;
    const form = {};
    forms.add(form);
    return () => void forms.delete(form);
  }, [dirty]);
}

const holds = () =>
  forms.size > 0 || [...entered].some((el) => el.isConnected && el.value !== (before.get(el) ?? "")) || [...document.querySelectorAll("[data-window]")].some((w) => windows.has(w));

/** Loads the page again; while something entered is not saved the browser asks first. */
export function reloadPage() {
  if (holds()) window.addEventListener("beforeunload", (e) => e.preventDefault(), { once: true });
  window.location.reload();
}
