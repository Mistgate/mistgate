import { useEffect } from "react";

// "Hide personal info", on or off, loads the page again, and with that goes whatever was entered and not saved. So the browser asks first.
//
// What was entered into a field is seen here, for every field there is and will be: no form has to say it. A question too many (a form
// that was saved and is still on the screen) is fine, a lost text is not. A field that only looks for something has `data-find`.
// An open window is asked about as it is: the mode is reached over one only through the search (Ctrl+K).
// A switch, a choice from a list, an order, a removed row on a page are not entered into a field: a form with these says so
// (useUnsaved), most of them through what they share (the save bars, useEdits, useLeaveGuard).

type Field = HTMLInputElement | HTMLTextAreaElement;
const held = new WeakSet<Field>(); // had a text when the person came to it: emptied, that is a change too
const entered = new Set<Field>();

const fieldOf = ({ target: el }: Event) => ((el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) && !el.closest("[data-find]") ? el : null);
document.addEventListener("focusin", (e) => {
  const el = fieldOf(e);
  if (el?.value) held.add(el);
});
document.addEventListener(
  "input",
  (e) => {
    const el = fieldOf(e);
    if (!el || el.type === "checkbox" || el.type === "radio") return; // a tick is a choice: its form says so
    for (const old of entered) if (!old.isConnected) entered.delete(old);
    entered.add(el);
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

const holds = () => forms.size > 0 || [...entered].some((el) => el.isConnected && (el.value !== "" || held.has(el))) || !!document.querySelector("[data-window]:not([data-window=search])");

let forget = () => {};

/**
 * Loads the page again; while something entered is not saved the browser asks first. `onLeave` runs when the page is really left. Nothing
 * tells a page that the person chose to stay, but a second `beforeunload` does: the first one was answered so, and `onLeave` is dropped.
 */
export function reloadPage(onLeave: () => void) {
  forget();
  const asks = holds();
  let first = true;
  const leaving = (e: Event) => {
    if (!first) return forget();
    first = false;
    if (asks) e.preventDefault();
  };
  forget = () => {
    window.removeEventListener("beforeunload", leaving);
    window.removeEventListener("pagehide", onLeave);
  };
  window.addEventListener("beforeunload", leaving);
  window.addEventListener("pagehide", onLeave, { once: true });
  window.location.reload();
}
