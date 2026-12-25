import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";

const getSubscriptionLink = vi.fn();
vi.mock("@/lib/api", () => ({ users: { getSubscriptionLink: (...a: unknown[]) => getSubscriptionLink(...a) } }));

import { putLink, usePersonLink } from "./sub-link";

let root: Root;
const drawn = vi.fn<(link: ReturnType<typeof usePersonLink>) => void>();
const link = () => drawn.mock.lastCall![0];
function Screen({ id }: { id: string }) {
  drawn(usePersonLink(id, { retry: false }));
  return null;
}
/** Another screen that still shows the first person: their reading goes on. */
function Other() {
  usePersonLink("usr_1", { retry: false });
  return null;
}
const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 5))));

afterEach(() => act(() => root.unmount()));

describe("a screen that gets another person", () => {
  const open = () => {
    root = createRoot(document.createElement("div"));
    const qc = new QueryClient();
    return async (id: string) => {
      await act(async () => root.render(<QueryClientProvider client={qc}><Screen id={id} /><Other /></QueryClientProvider>));
      await settle();
    };
  };

  it("does not show them why the link of the one before could not be read", async () => {
    const show = open();
    getSubscriptionLink.mockRejectedValueOnce(new Error("one")).mockReturnValue(new Promise(() => {}));
    await show("usr_1");
    expect(link().error?.message).toBe("one");
    await show("usr_2"); // still being read
    expect(link().error).toBeNull();
    expect(link().ready).toBe(false);
  });

  it("shows them their own reason while the link of the one before is being tried again", async () => {
    const show = open();
    getSubscriptionLink.mockRejectedValueOnce(new Error("one")).mockReturnValueOnce(new Promise(() => {})).mockRejectedValue(new Error("two"));
    await show("usr_1");
    act(() => link().retry());
    expect(link().error).toBeNull();
    await show("usr_2");
    expect(link().error?.message).toBe("two");
  });
});

it("a replacement that failed is not forgotten after another failure, only once there is a link", async () => {
  root = createRoot(document.createElement("div"));
  const qc = new QueryClient();
  getSubscriptionLink.mockReset().mockRejectedValue(new Error("down"));
  await act(async () => root.render(<QueryClientProvider client={qc}><Screen id="usr_1" /></QueryClientProvider>));
  await settle();
  expect(link().unsure).toBe(false);
  await act(() => putLink(qc, "usr_1", undefined, { replacing: true }));
  await settle();
  expect(link().unsure).toBe(true);
  await act(() => putLink(qc, "usr_1")); // a change of the password that failed
  await settle();
  expect(link().unsure).toBe(true);
  await act(() => putLink(qc, "usr_1", { url: "new", password: "" }));
  await settle();
  expect(link().unsure).toBe(false);
});
