import { create } from "@bufbuild/protobuf";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { SetProviderKeyResponseSchema } from "@/gen/mistgate/admin/v1/assistant_pb";
import { hideForTest, hideMessage } from "@/lib/private";
import type { SecretAction } from "@/lib/ui-actions";
import { SecretCard } from "./secret-card";

vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  assistant: {
    setProviderKey: async () => {
      const r = create(SetProviderKeyResponseSchema, { status: { keyHint: "…Q7wA" } });
      hideMessage(SetProviderKeyResponseSchema, r as never);
      return r;
    },
  },
}));
vi.mock("@/components/step-up", () => ({ useStepUp: () => async <T,>(call: () => Promise<T>) => call(), isStepUpCancelled: () => false }));

const action = { kind: "secret", secret: "provider_key", provider: "deepseek", node: "" } as SecretAction;

afterEach(() => (hideForTest(false), localStorage.clear()));

async function card(act1: (host: HTMLElement) => Promise<void> = async () => {}) {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  const host = document.body.appendChild(document.createElement("div"));
  const root = createRoot(host);
  await act(async () =>
    root.render(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <SecretCard toolId="call_1" action={action} owner />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await act1(host);
  const text = host.textContent ?? "";
  act(() => root.unmount());
  host.remove();
  return text;
}

it("the hint of an entered key is hidden in the hidden mode and whole again after it", async () => {
  hideForTest(true);
  const entered = await card(async (host) => {
    const input = host.querySelector("input")!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, "key-1");
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => host.querySelector("form")!.requestSubmit());
    await act(async () => new Promise((r) => setTimeout(r, 20)));
  });
  expect(entered).toContain("••••••••");
  expect(entered).not.toContain("Q7wA");
  expect(await card()).not.toContain("Q7wA"); // opened again: the hint comes from the browser's storage
  hideForTest(false);
  expect(await card()).toContain("●●●● …Q7wA");
});
