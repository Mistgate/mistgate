import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it } from "vitest";
import { en } from "@/i18n/en";
import { router } from "./router";

it("a screen that fails to draw shows its own error, in place of the screen alone", async () => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  const Failed = router.options.defaultErrorComponent!;
  const host = document.createElement("div");
  const root = createRoot(host);
  await act(async () => root.render(<Failed error={new RangeError("Invalid time value")} reset={() => {}} />));
  expect(host.textContent).toBe(en["err.generic"] + en["common.retry"]);
  act(() => root.unmount());
});
