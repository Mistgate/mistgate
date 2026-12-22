import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { beforeAll, expect, it, vi } from "vitest";
import { AddNodeProvider } from "@/components/add-node";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { InboundState, NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { NodeScreen } from "./index";

const at = { id: "nod_a" };
const mk = (id: string, name: string) => ({
  node: { id, name, countryCode: "DE", address: `${name}.example.com`, status: NodeStatus.ONLINE, protocols: ["hysteria2"], online: [], agentVersion: "1", lastSeenUnix: 1 },
  inbounds: [{ id: `inb_${name}`, profileId: "prf", profileName: `Main ${name}`, protocol: "hysteria2", port: 443, state: InboundState.ACTIVE, nodeId: id, nodeName: name, tlsServerName: "", lastError: "" }],
  notes: "", dnsResolvers: [], portChecks: [], tcpChecks: [], sharedPorts: [],
});
const any = vi.hoisted(() => () => new Proxy({}, { get: () => () => new Promise(() => {}) }));
vi.mock("@/lib/api", async (orig) => {
  const m = await orig<Record<string, unknown>>();
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(m)) out[k] = typeof v === "function" || typeof v === "string" ? v : any();
  return {
    ...out,
    auth: { me: () => Promise.resolve({ admin: { id: "adm", role: Role.OWNER } }) },
    nodes: { getNode: (r: { nodeId: string }) => Promise.resolve(r.nodeId === "nod_a" ? mk("nod_a", "de1") : mk("nod_b", "nl1")), listNodes: () => Promise.resolve({ nodes: [mk("nod_a", "de1").node, mk("nod_b", "nl1").node] }) },
    profiles: { listProfiles: () => Promise.resolve({ profiles: [] }), listProtocols: () => Promise.resolve({ protocols: [] }) },
  };
});
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children }: { children?: ReactNode }) => <a>{children}</a>,
  useNavigate: () => () => {},
  useSearch: () => ({ tab: "profiles" }),
  useParams: () => at,
  useBlocker: () => ({ status: "idle" }),
}));
beforeAll(() => void ((globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true));

it("a window left open does not carry over to another node (Back)", async () => {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const draw = async () => {
    await act(async () => root.render(<QueryClientProvider client={qc}><ToastProvider><AddNodeProvider><NodeScreen /></AddNodeProvider></ToastProvider></QueryClientProvider>));
    for (let i = 0; i < 10; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 5))));
  };
  await draw(); // de1 first, so that its data is cached
  at.id = "nod_b";
  await draw();
  await act(async () => [...document.querySelectorAll("button")].find((b) => b.getAttribute("aria-label") === "Remove")!.click());
  expect(document.querySelector("[role=dialog]")?.textContent).toContain("nl1");
  at.id = "nod_a";
  await draw();
  expect(document.querySelector("[role=dialog]")).toBeNull();
  act(() => root.unmount());
});
