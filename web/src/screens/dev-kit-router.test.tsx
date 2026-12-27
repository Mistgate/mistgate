import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { cacheOf, frames } from "./dev-kit-router";
import { RouterPage } from "./users/router-page";

// The scenes of /dev-kit?only=pn-router draw the real page on made-up data: every state a frame names must draw.

vi.mock("@/lib/api", () => ({ basepath: "/", auth: { me: () => Promise.resolve({}) }, users: {}, userNotify: {}, devices: {}, instance: {}, routerGate: {} }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, className }: { children?: ReactNode; className?: string }) => <a className={className}>{children}</a>,
  useBlocker: () => ({ status: "idle" }),
  useSearch: () => ({}),
  useParams: () => ({}),
  useNavigate: () => vi.fn(),
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
});

it.each([...new Set(frames.map((f) => f.state))])("the scene %s draws", async (state) => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={cacheOf(state, Role.OWNER)}>
        <ToastProvider>
          <RouterPage userId="usr_bob" deviceId="dev_rt" />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  expect(host.textContent).not.toContain("undefined");
  expect(host.querySelector("h1")?.textContent).toBe(state === "missing" ? undefined : state.startsWith("login-") ? "Keenetic Giga" : "Бабушка");
  expect(!!host.querySelector(".rt-st")).toBe(!["missing", "loading", "error"].includes(state));
  const known = !["missing", "loading", "error", "absent"].includes(state);
  expect(!!host.querySelector(".rt-login")).toBe(known);
  expect(host.textContent).not.toMatch(/\brtr\.[a-z]/);
});
