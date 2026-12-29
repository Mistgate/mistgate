import { useEffect } from "react";

// "Hide personal info", on or off, loads the page again, and with that goes whatever a form holds and has not saved. Every form that
// holds changes says so here, most of them through what they share (the save bars, useEdits, useLeaveGuard), and the browser asks once.

const forms = new Set<object>();

/** This form holds changes that are not saved. */
export function useUnsaved(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return;
    const form = {};
    forms.add(form);
    return () => void forms.delete(form);
  }, [dirty]);
}

/** Loads the page again; while a form holds changes the browser asks first. */
export function reloadPage() {
  if (forms.size) window.addEventListener("beforeunload", (e) => e.preventDefault(), { once: true });
  window.location.reload();
}
