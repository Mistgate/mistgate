import { expect, it } from "vitest";

// Turning "Hide personal info" on or off loads the page again (lib/private.ts). A form that forgot to say it holds changes loses them
// with no question, so each screen that works out whether something is unsaved has to say it, itself or through what it shares.
const files = import.meta.glob<string>("../screens/**/*.tsx", { query: "?raw", import: "default", eager: true });
const says = /\b(?:useUnsaved|useEdits|useLeaveGuard)\(|<(?:SvSave|SaveBar)\b/;
// windows: over them the bar and the menu cannot be pressed, the first press closes the window
const windows = ["../screens/decoys/create.tsx", "../screens/node/profiles.tsx"];
const other = ["../screens/profiles/awg-settings.tsx", "../screens/subscriptions/index.tsx", "../screens/dns/index.tsx"]; // the mark of one row; the strips that ask

it("every form that holds changes says so", () => {
  const forms = Object.entries(files).filter(([f, src]) => !/\.test\.|dev-kit/.test(f) && /\bconst dirty = /.test(src));
  expect(forms.length).toBeGreaterThan(15);
  expect(forms.filter(([, src]) => !says.test(src)).map(([f]) => f).sort()).toEqual([...windows, ...other].sort());
});
