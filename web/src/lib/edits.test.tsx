import { act } from "react";
import { createRoot } from "react-dom/client";
import { beforeAll, expect, it } from "vitest";
import { useEdits } from "./edits";

beforeAll(() => void ((globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true));

it("a save drops what it sent and keeps what was typed while it was on the way, the old value included", async () => {
  let server = { days: 30, hours: 24, name: "a" };
  // the hook as it was at the last draw
  const drawn: ReturnType<typeof useEdits<typeof server>>[] = [];
  const Probe = () => {
    drawn.push(useEdits(server));
    return null;
  };
  const form = () => drawn.at(-1)!;
  const root = createRoot(document.createElement("div"));
  const draw = () => act(async () => root.render(<Probe />));
  await draw();
  await act(async () => form().set({ days: 60, hours: 12 }));
  let done: () => void = () => {};
  let sent!: Promise<void>;
  await act(async () => void (sent = form().send(form().edits, () => new Promise<void>((r) => (done = r)))));
  await act(async () => form().set({ days: 30, name: "b" })); // days typed back to what the server still has
  server = { ...server, days: 60, hours: 12 };
  await act(async () => {
    done();
    await sent;
  });
  await draw();
  expect(form().value).toEqual({ days: 30, hours: 12, name: "b" });
  expect(form().edits).toEqual({ days: 30, name: "b" });
  act(() => root.unmount());
});
