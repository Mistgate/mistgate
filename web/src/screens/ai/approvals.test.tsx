import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { beforeAll, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { ApprovalState, TokenProfile } from "@/gen/mistgate/admin/v1/integrations_pb";
import { ApprovalsTab } from "./approvals";

vi.mock("@tanstack/react-router", () => ({ Link: () => null, useSearch: () => ({}), useNavigate: () => () => {}, useLocation: () => [] }));
vi.mock("@/lib/api", async (orig) => ({ ...(await orig<object>()), nodes: { listNodes: () => Promise.resolve({ nodes: [] }) } }));
beforeAll(() => void ((globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true));

// the countdown redraws the card every second
it.each(["user_disable", "node_install"])("%s: the plan opened from the chat is scrolled to once", async (tool) => {
  const scroll = vi.fn();
  Element.prototype.scrollIntoView = scroll;
  vi.useFakeTimers();
  const now = Math.floor(Date.now() / 1000);
  const a = { id: "apr_1", tool, facts: [], danger: [], reason: "", state: ApprovalState.AWAITING, tokenName: "t", tokenProfile: TokenProfile.ADMIN, createdUnix: now, expiresUnix: now + 600 };
  const data = { approvals: [a], awaiting: 1, nowUnix: now, receivedMs: Date.now() } as never;
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  await act(async () => root.render(<QueryClientProvider client={new QueryClient()}><ToastProvider><ApprovalsTab data={data} focus="apr_1" /></ToastProvider></QueryClientProvider>));
  for (let i = 0; i < 3; i++) await act(async () => void (await vi.advanceTimersByTimeAsync(1100)));
  act(() => root.unmount());
  vi.useRealTimers();
  expect(scroll).toHaveBeenCalledTimes(1);
});
