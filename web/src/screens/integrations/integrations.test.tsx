import { Code, ConnectError } from "@connectrpc/connect";
import { relayFacts } from "@/test/relay-plan";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { ApprovalState, TokenChannel, TokenProfile } from "@/gen/mistgate/admin/v1/integrations_pb";
import { AiScreen } from "@/screens/ai";
import { TokensTab } from "@/screens/ai/tokens";
import { IntegrationsScreen } from "./index";

const listApiTokens = vi.fn();
const createApiToken = vi.fn();
const revokeApiToken = vi.fn();
const setApiTokenBulk = vi.fn();
const setApiTokenNodeAddresses = vi.fn();
const toastNote = vi.fn();
const toastError = vi.fn();
vi.mock("@/components/ui/toast", async (orig) => ({ ...(await orig<object>()), useToast: () => Object.assign(toastNote, { error: toastError }) }));
const listApprovals = vi.fn();
const approve = vi.fn();
const reject = vi.fn();
let role = Role.OWNER;
let accessList: { nodeId: string; panelKeyFingerprint: string }[] = [];
const panelPublicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGq7cYk4m1x mistgate-panel";
vi.mock("@/lib/api", () => ({
  apiTokens: {
    listApiTokens: (...a: unknown[]) => listApiTokens(...a),
    createApiToken: (...a: unknown[]) => createApiToken(...a),
    revokeApiToken: (...a: unknown[]) => revokeApiToken(...a),
    setApiTokenBulk: (...a: unknown[]) => setApiTokenBulk(...a),
    setApiTokenNodeAddresses: (...a: unknown[]) => setApiTokenNodeAddresses(...a),
  },
  approvals: {
    listApprovals: (...a: unknown[]) => listApprovals(...a),
    approve: (...a: unknown[]) => approve(...a),
    reject: (...a: unknown[]) => reject(...a),
  },
  // the Telegram card has its own tests (telegram.test.tsx); here it only has to render
  integrationStatus: { getIntegrationStatus: () => Promise.resolve({ rows: [], checkedUnix: 0 }) },
  telegram: { getTelegram: () => Promise.resolve({ status: { bot: { configured: false, username: "", error: "" }, links: [], adminUrlKnown: false } }) },
  updates: {},
  // a node_install approval: whether the panel key logs in to some node (the default login), and the key itself
  provisioning: {
    listNodeServerAccess: async () => ({ access: accessList }),
    getPanelSSHKey: async () => ({ publicKey: panelPublicKey, fingerprint: "SHA256:pAnElKeYfInGeRpRiNt0123456789abcdefghijkl" }),
  },
  auth: { me: () => Promise.resolve({ admin: { id: "adm_1", role } }) },
  isUnauthenticated: () => false,
  webauthnSupported: () => false,
}));
// the screen is tested without a router: a link is just an anchor here, the search is set by a test
let search: Record<string, string> = {};
const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, className }: { children?: ReactNode; to: string; className?: string }) => (
    <a href={to} className={className}>
      {children}
    </a>
  ),
  useSearch: () => search,
  useNavigate: () => navigate,
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
beforeEach(() => {
  role = Role.OWNER;
  search = { tab: "mcp" };
  accessList = [];
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  for (const m of [listApiTokens, createApiToken, revokeApiToken, setApiTokenBulk, setApiTokenNodeAddresses, toastNote, toastError, listApprovals, approve, reject, navigate]) m.mockReset();
});

const NOW = Math.floor(Date.now() / 1000);
const token = (over: Record<string, unknown> = {}) => ({
  id: "tok_1",
  name: "claude-ops",
  profile: TokenProfile.OPERATOR,
  createdUnix: NOW - 86400,
  expiresUnix: NOW + 86400 * 30,
  lastUsedUnix: NOW - 180,
  lastUsedIp: "127.0.0.1",
  lastUsedVia: TokenChannel.MCP,
  revokedUnix: 0,
  createdByName: "Owner",
  rateLimitPerMin: 120,
  hint: "ab12",
  allowBulkUserChanges: false,
  allowNodeAddresses: false,
  ...over,
});
const approval = (over: Record<string, unknown> = {}) => ({
  id: "pln_1",
  tokenId: "tok_1",
  tokenName: "claude-ops",
  tokenProfile: TokenProfile.ADMIN,
  tool: "node_fix",
  facts: [
    { key: "node", value: "de1", untrusted: true },
    { key: "fix", value: "restart_engine", untrusted: false },
    { key: "drops_sessions", value: "true", untrusted: false },
  ],
  danger: ["fleet"],
  reason: "the engine looks stuck",
  state: ApprovalState.AWAITING,
  createdUnix: NOW - 60,
  expiresUnix: NOW + 540,
  decidedByName: "",
  decidedUnix: 0,
  appliedUnix: 0,
  result: "",
  error: "",
  ...over,
});
const tokens = (list: unknown[]) => ({ tokens: list, nowUnix: NOW });
const inbox = (list: unknown[], awaiting = list.filter((a) => (a as { state: number }).state === ApprovalState.AWAITING).length) => ({ approvals: list, awaiting, nowUnix: NOW });

// Tokens, MCP and the approvals live on AI (ADR 0014): its MCP and approvals tabs; Integrations keeps Telegram.
async function mount(t: unknown, a: unknown = inbox([]), screen: "ai" | "integrations" = "ai") {
  listApiTokens.mockResolvedValue(t);
  listApprovals.mockResolvedValue(a);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        {screen === "ai" ? <AiScreen /> : <IntegrationsScreen />}
      </QueryClientProvider>,
    ),
  );
  for (let i = 0; i < 3; i++) await settle();
}
const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 0))));
const text = () => document.body.textContent ?? "";
const buttons = () => [...document.querySelectorAll("button")];
const button = (label: string) => buttons().find((b) => b.textContent?.trim() === label);
const click = (b: Element | undefined | null) => act(async () => void b?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
const dialog = () => document.querySelector<HTMLElement>("[role=dialog]");
const inDialog = (label: string) => [...(dialog()?.querySelectorAll("button") ?? [])].find((b) => b.textContent?.trim() === label);
function type(input: Element | null, value: string) {
  const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
  return act(async () => {
    set.call(input, value);
    input?.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
const buttonsOf = (label: string) => document.querySelector(`button[aria-label='${label}']`);
const radio = (label: string) => [...document.querySelectorAll("[role=radio]")].find((r) => r.textContent?.includes(label));

describe("the Integrations screen: tokens", () => {
  it("lists live tokens with their access, expiry and last use, and hides the dead ones until asked", async () => {
    await mount(
      tokens([
        token(),
        token({ id: "tok_2", name: "nightly-backup", profile: TokenProfile.READONLY, lastUsedUnix: 0, lastUsedIp: "", lastUsedVia: TokenChannel.UNSPECIFIED, hint: "zz99" }),
        token({ id: "tok_3", name: "old-script", revokedUnix: NOW - 5 }),
        token({ id: "tok_4", name: "lapsed", expiresUnix: NOW - 5 }),
      ]),
    );
    expect(text()).toContain("claude-ops");
    expect(text()).toContain("Operator");
    expect(text()).toContain("last used 3 min ago from 127.0.0.1 via MCP");
    expect(text()).toContain("nightly-backup");
    expect(text()).toContain("not used yet");
    expect(text()).toContain("120/min");
    expect(text()).toContain("…ab12");
    expect(text()).not.toContain("old-script");
    expect(text()).not.toContain("lapsed");
    await click(button("Show expired and revoked (2)"));
    expect(text()).toContain("old-script");
    expect(text()).toContain("Revoked");
    expect(text()).toContain("Expired");
    expect(document.querySelector("button[aria-label='Revoke token old-script']")).toBeNull();
  });

  it("creates a token, shows its secret once and forgets it when the dialog is closed", async () => {
    createApiToken.mockResolvedValue({ token: token({ id: "tok_9", name: "grafana" }), secret: "tk1_exampleexampleexampleexampleexampleexample1" });
    await mount(tokens([]));
    expect(text()).toContain("No tokens");
    await click(button("New token"));
    expect(radio("Read only")?.getAttribute("aria-checked")).toBe("true"); // the safest access is preselected
    await type(document.querySelector("input[placeholder='claude-ops']"), "  grafana ");
    await click(radio("Operator"));
    await click([...document.querySelectorAll("[role=radio]")].find((r) => r.textContent === "180 days"));
    await click(button("Create token"));
    await settle();
    // the hourly limit of user changes stays on unless the owner switches it off for this token
    expect(createApiToken).toHaveBeenCalledWith({ name: "grafana", profile: TokenProfile.OPERATOR, ttlDays: 180, rateLimitPerMin: 120, allowBulkUserChanges: false, allowNodeAddresses: false });
    expect(dialog()!.textContent).toContain("Token created");
    expect(document.querySelector("[data-testid=token-secret]")?.textContent).toBe("tk1_exampleexampleexampleexampleexampleexample1");

    // Esc does not lose it; only the button closes it
    await act(async () => void dialog()!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })));
    expect(dialog()).not.toBeNull();
    await click(inDialog("I have copied it"));
    await settle();
    expect(dialog()).toBeNull();
    expect(text()).not.toContain("tk1_example");
  });

  it("checks the form before it asks the panel, and offers no lifetime beyond a year", async () => {
    await mount(tokens([]));
    await click(button("New token"));
    const labels = [...document.querySelectorAll("[role=radio]")].map((r) => r.textContent);
    expect(labels).toEqual(expect.arrayContaining(["30 days", "90 days", "180 days", "1 year"]));
    expect(labels.filter((l) => /^(never|no expiry|forever|unlimited)/i.test(l ?? ""))).toEqual([]);
    await click(button("Create token"));
    expect(text()).toContain("Give the token a name");
    await type(document.querySelector("input[placeholder='claude-ops']"), "x");
    await type(document.querySelector("input[inputmode=numeric]"), "601");
    await click(button("Create token"));
    expect(text()).toContain("Enter a whole number from 1 to 600");
    expect(createApiToken).not.toHaveBeenCalled();
  });

  it("keeps the form open under a toast when the panel refuses", async () => {
    createApiToken.mockRejectedValue(new ConnectError("name taken", Code.AlreadyExists));
    await mount(tokens([token()]));
    await click(button("New token"));
    await type(document.querySelector("input[placeholder='claude-ops']"), "claude-ops");
    await click(button("Create token"));
    await settle();
    expect(createApiToken).toHaveBeenCalledTimes(1);
    // the create window stays open: nothing the owner typed is lost
    expect(dialog()).not.toBeNull();
    expect(inDialog("Create token")).toBeDefined();
  });

  it("asks before revoking, then revokes that token", async () => {
    revokeApiToken.mockResolvedValue({});
    await mount(tokens([token()]));
    await click(document.querySelector("button[aria-label='Revoke token claude-ops']"));
    expect(dialog()!.textContent).toContain("Revoke “claude-ops”?");
    expect(revokeApiToken).not.toHaveBeenCalled();
    await click(inDialog("Revoke token"));
    await settle();
    expect(revokeApiToken).toHaveBeenCalledWith({ id: "tok_1" });
    expect(dialog()).toBeNull();
  });

  it("shows each token's limit of user changes and lets the owner lift it and put it back", async () => {
    setApiTokenBulk.mockResolvedValue({});
    await mount(tokens([token(), token({ id: "tok_2", name: "billing", allowBulkUserChanges: true }), token({ id: "tok_3", name: "grafana", profile: TokenProfile.READONLY })]));
    expect(text()).toContain("up to 10 user changes an hour");
    expect(text()).toContain("bulk user changes allowed");
    expect(buttonsOf("User change limit of token billing")?.textContent).toContain("Restore the limit"); // the exempt token offers to put it back
    // a read-only token changes nobody: no limit line and no control
    expect(document.querySelector("button[aria-label='User change limit of token grafana']")).toBeNull();

    await click(document.querySelector("button[aria-label='User change limit of token claude-ops']"));
    expect(dialog()!.textContent).toContain("at most 10 people in an hour");
    expect(dialog()!.textContent).toContain("Every person in every call counts");
    expect(dialog()!.textContent).toContain("Without a limit"); // what lifting the limit risks, before the button
    expect(setApiTokenBulk).not.toHaveBeenCalled();
    await click(inDialog("Allow bulk changes"));
    await settle();
    expect(setApiTokenBulk).toHaveBeenCalledWith({ id: "tok_1", allow: true });
    expect(dialog()).toBeNull();

    // putting the limit back is one press, no window
    await click(document.querySelector("button[aria-label='User change limit of token billing']"));
    await settle();
    expect(setApiTokenBulk).toHaveBeenLastCalledWith({ id: "tok_2", allow: false });
  });

  it("offers the exemption in the create form only to a token that can change users", async () => {
    createApiToken.mockResolvedValue({ token: token({ id: "tok_9", name: "billing" }), secret: "tk1_exampleexampleexampleexampleexampleexample1" });
    await mount(tokens([]));
    await click(button("New token"));
    expect(document.querySelector("[role=switch][aria-label='Bulk user changes without approval']")).toBeNull(); // read only is preselected
    await type(document.querySelector("input[placeholder='claude-ops']"), "billing");
    await click(radio("Operator"));
    await click(document.querySelector("[role=switch][aria-label='Bulk user changes without approval']"));
    await click(button("Create token"));
    await settle();
    expect(createApiToken).toHaveBeenCalledWith({ name: "billing", profile: TokenProfile.OPERATOR, ttlDays: 90, rateLimitPerMin: 120, allowBulkUserChanges: true, allowNodeAddresses: false });
  });

  it("says on each token whether it sees node addresses, and a gone one only if it did", async () => {
    await mount(tokens([token(), token({ id: "tok_2", name: "inventory-sync", allowNodeAddresses: true }), token({ id: "tok_3", name: "backup-cron", expiresUnix: NOW - 5, allowNodeAddresses: true }), token({ id: "tok_4", name: "lapsed", expiresUnix: NOW - 5 })]));
    expect(text()).toContain("node addresses hidden");
    expect(text()).toContain("sees node addresses");
    expect(document.querySelector(".ai-adr.on")?.textContent).toBe("sees node addresses");
    expect(buttonsOf("Node addresses for “claude-ops”")?.textContent).toBe("Show node addresses");
    expect(buttonsOf("Node addresses for “inventory-sync”")?.textContent).toBe("Hide node addresses");
    await click(button("Show expired and revoked (2)"));
    // a gone token keeps only the mark, no button
    expect(text()).toContain("saw node addresses");
    expect(text().match(/saw node addresses/g)).toHaveLength(1);
    expect(document.querySelector("button[aria-label='Node addresses for “backup-cron”']")).toBeNull();
  });

  it("asks before showing a token node addresses, then saves it with allow: true", async () => {
    setApiTokenNodeAddresses.mockResolvedValue({});
    await mount(tokens([token()]));
    await click(buttonsOf("Node addresses for “claude-ops”"));
    expect(dialog()!.textContent).toContain("Show node addresses to “claude-ops”?");
    expect(dialog()!.textContent).toContain("find and block your nodes");
    expect(dialog()!.textContent).toContain("Next you’ll need a passkey or a code");
    expect(setApiTokenNodeAddresses).not.toHaveBeenCalled();
    await click(inDialog("Show"));
    await settle();
    expect(setApiTokenNodeAddresses).toHaveBeenCalledWith({ id: "tok_1", allow: true });
    expect(dialog()).toBeNull();
    expect(toastNote).toHaveBeenCalledWith("Token claude-ops sees node addresses");
  });

  it("hides node addresses at one press, and waits on the button while it saves", async () => {
    let done = () => {};
    setApiTokenNodeAddresses.mockReturnValue(new Promise<object>((r) => (done = () => r({}))));
    await mount(tokens([token({ allowNodeAddresses: true })]));
    await click(buttonsOf("Node addresses for “claude-ops”"));
    expect(dialog()).toBeNull();
    expect(setApiTokenNodeAddresses).toHaveBeenCalledWith({ id: "tok_1", allow: false });
    await settle();
    const b = buttonsOf("Node addresses for “claude-ops”")!;
    expect(b.textContent).toBe("Saving");
    expect(b.hasAttribute("data-disabled")).toBe(true);
    await act(async () => done());
    await settle();
    expect(toastNote).toHaveBeenCalledWith("Node addresses are hidden from claude-ops");
  });

  it("says the permission was not saved when the panel refuses", async () => {
    setApiTokenNodeAddresses.mockRejectedValue(new ConnectError("boom", Code.Internal));
    await mount(tokens([token({ allowNodeAddresses: true })]));
    await click(buttonsOf("Node addresses for “claude-ops”"));
    await settle();
    expect(toastError).toHaveBeenCalledWith("Couldn’t save the permission");
  });

  it("creates a token that sees node addresses when the box is ticked", async () => {
    createApiToken.mockResolvedValue({ token: token({ id: "tok_9", name: "inventory-sync" }), secret: "tk1_exampleexampleexampleexampleexampleexample1" });
    await mount(tokens([]));
    await click(button("New token"));
    const box = document.querySelector("[role=checkbox]");
    expect(box?.getAttribute("aria-checked")).toBe("false");
    await type(document.querySelector("input[placeholder='claude-ops']"), "inventory-sync");
    await click(box);
    expect(dialog()!.textContent).toContain("Creating it will need a passkey or a code");
    await click(button("Create token"));
    await settle();
    expect(createApiToken).toHaveBeenCalledWith(expect.objectContaining({ name: "inventory-sync", allowNodeAddresses: true }));
  });

  it("gives no node address button to anyone but the owner", async () => {
    role = Role.HELPER;
    listApiTokens.mockResolvedValue(tokens([token()]));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    await act(async () =>
      root!.render(
        <QueryClientProvider client={qc}>
          <TokensTab />
        </QueryClientProvider>,
      ),
    );
    for (let i = 0; i < 3; i++) await settle();
    expect(text()).toContain("node addresses hidden");
    expect(text()).toContain("Only the owner can show node addresses to tokens");
    expect(document.querySelector("button[aria-label='Node addresses for “claude-ops”']")).toBeNull();
  });

  it("says only the owner manages tokens and MCP, and asks the panel for nothing", async () => {
    role = Role.HELPER;
    await mount(tokens([token()]));
    expect(text()).toContain("Only the owner sets up the assistant, MCP and the tokens.");
    expect(button("New token")).toBeUndefined();
    expect(listApiTokens).not.toHaveBeenCalled();
    expect(listApprovals).not.toHaveBeenCalled();
  });

  it("offers Telegram alerts (the card has its own tests)", async () => {
    search = { tab: "telegram" };
    await mount(tokens([]), inbox([]), "integrations");
    expect(text()).toContain("Bot token");
  });

  it("opens the create form for the palette's “New API token” and takes ?new=token out of the address", async () => {
    search = { tab: "mcp", new: "token" };
    await mount(tokens([token()]));
    expect(button("Create token")).toBeDefined();
    expect(navigate).toHaveBeenCalledWith(expect.objectContaining({ to: "/ai", search: { tab: "mcp" }, replace: true }));
  });
});

describe("the Integrations screen: MCP", () => {
  it("shows the address and a snippet per client, with a placeholder instead of a token", async () => {
    await mount(tokens([token()]));
    const url = document.querySelector("[data-testid=mcp-url]")?.textContent ?? "";
    expect(url).toMatch(/\/mcp$/);
    expect(text()).toContain(`claude mcp add --transport http mistgate ${url}`);
    expect(text()).toContain("Bearer <token>");
    await click(radio("Claude Desktop"));
    expect(text()).toContain('"command": "mistgate"');
    expect(text()).toContain("--token-file");
    await click(radio("stdio"));
    expect(text()).toContain("mistgate mcp --url");
    expect(text()).not.toContain("tk1_");
  });
});

describe("the Integrations screen: approvals", () => {
  beforeEach(() => {
    search = { tab: "approvals" };
  });
  it("shows what the agent wants in the panel's words, quotes what came from data, and counts down", async () => {
    await mount(tokens([token()]), inbox([approval()]));
    expect(text()).toContain("1 change is waiting for your decision");
    expect(text()).toContain("Waiting for you");
    expect(text()).toContain("Fix de1"); // the title carries the node's name, as the assistant's card does
    expect(text()).toContain("by token claude-ops");
    expect(text()).toContain("Admin");
    expect(text()).toContain("Drops connections");
    expect(text()).toMatch(/Drops connections\s*yes/);
    expect(text()).toContain("It changes what runs on your nodes.");
    expect(text()).toMatch(/left\s*\d:\d\d/);
    // the node name and the agent's reason are quoted, not mixed into the panel's wording
    expect(text()).toContain("“de1”");
    expect(text()).toContain("“the engine looks stuck”");
    expect(text()).toContain("Written by the agent");
  });

  it("titles a plan with the names its facts carry, as the assistant's card does; one without names keeps the tool's title", async () => {
    await mount(
      tokens([]),
      inbox([
        approval({
          id: "pln_relay",
          tool: "relay",
          facts: [
            { key: "action", value: "enable", untrusted: false },
            { key: "entry", value: "msk1", untrusted: true },
            { key: "exit", value: "fi1", untrusted: true },
          ],
        }),
        approval({ id: "pln_2", tool: "rollout_start", facts: [] }),
      ]),
    );
    expect([...document.querySelectorAll(".ai-ap h3")].map((h) => h.textContent)).toEqual(["Turn on the relay of fi1 through msk1", "Update nodes now"]);
    expect(document.querySelector("button[aria-label='Approve: Turn on the relay of fi1 through msk1']")).not.toBeNull();
  });

  it("approves and rejects by id", async () => {
    approve.mockResolvedValue({});
    reject.mockResolvedValue({});
    await mount(tokens([]), inbox([approval(), approval({ id: "pln_2", tool: "rollout_start" })]));
    await click(document.querySelector("button[aria-label='Approve: Fix de1']"));
    await settle();
    expect(approve).toHaveBeenCalledWith({ id: "pln_1" });
    await click(document.querySelector("button[aria-label='Reject: Update nodes now']"));
    await settle();
    expect(reject).toHaveBeenCalledWith({ id: "pln_2" });
  });

  it("takes the server password and a host key confirmation on a node install, never through the agent", async () => {
    approve.mockResolvedValue({});
    const fp = "SHA256:" + "A".repeat(43);
    await mount(
      tokens([]),
      inbox([
        approval({
          tool: "node_install",
          facts: [
            { key: "node", value: "edge-1", untrusted: true },
            { key: "username", value: "root", untrusted: true },
            { key: "host_key", value: fp, untrusted: false },
            { key: "host_key_algorithm", value: "ssh-ed25519", untrusted: false },
          ],
        }),
      ]),
    );
    const approveButton = () => document.querySelector("button[aria-label='Approve: Install the node edge-1 over SSH']") as HTMLButtonElement;
    expect(document.querySelector("[data-testid=host-key]")?.textContent).toBe(fp);
    expect(text()).toContain("Host key fingerprint · ssh-ed25519");
    expect(approveButton().hasAttribute("data-disabled")).toBe(true);
    // a password install approved here adds the panel key too: the owner reads it before approving
    expect(text()).toContain("The panel also adds its own key to the server");

    await type(document.querySelector("input[type=password]"), "root-secret");
    expect(approveButton().hasAttribute("data-disabled")).toBe(true); // the key is not confirmed yet
    await act(async () => void document.querySelector<HTMLInputElement>("input[type=checkbox]")!.click());
    expect(approveButton().hasAttribute("data-disabled")).toBe(false);
    await click(approveButton());
    await settle();
    expect(approve).toHaveBeenCalledWith({ id: "pln_1", sshPassword: "root-secret", confirmedFingerprint: fp });
    expect(document.querySelector<HTMLInputElement>("input[type=password]")?.value ?? "").toBe("");
    // a plan without the panel key fact (made before the panel key) offers no choice: the panel would refuse the key
    expect(document.querySelector("article [role=radio]")).toBeNull();
  });

  describe("the panel key on a node install", () => {
    const fp = "SHA256:" + "B".repeat(43);
    const install = approval({
      tool: "node_install",
      facts: [
        { key: "node", value: "nl1", untrusted: true },
        { key: "username", value: "root", untrusted: true },
        { key: "host_key", value: fp, untrusted: false },
        { key: "host_key_algorithm", value: "ssh-ed25519", untrusted: false },
        { key: "panel_ssh_key", value: panelPublicKey, untrusted: false },
      ],
    });
    const approveButton = () => document.querySelector("button[aria-label='Approve: Install the node nl1 over SSH']") as HTMLButtonElement;
    const loginRadio = (label: string) => [...document.querySelectorAll<HTMLElement>("article [role=radio]")].find((r) => r.textContent === label);

    it("lets the owner pick the panel key, then approves with no password", async () => {
      approve.mockResolvedValue({});
      await mount(tokens([]), inbox([install]));
      expect(loginRadio("Password")?.getAttribute("aria-checked")).toBe("true"); // no node logs in by key yet
      // the key is shown under the choice, not once more among the facts
      expect([...document.querySelectorAll("dd")].some((dd) => dd.textContent?.includes("mistgate-panel"))).toBe(false);

      await click(loginRadio("Panel key"));
      await settle();
      expect(document.querySelector("article input[type=password]")).toBeNull();
      expect(document.querySelector("[data-testid=panel-key]")?.textContent).toBe(panelPublicKey);
      expect(text()).toContain("Confirm the host key to approve.");
      expect(approveButton().hasAttribute("data-disabled")).toBe(true);
      await act(async () => void document.querySelector<HTMLInputElement>("article input[type=checkbox]")!.click());
      expect(approveButton().hasAttribute("data-disabled")).toBe(false);
      await click(approveButton());
      await settle();
      expect(approve).toHaveBeenCalledWith({ id: "pln_1", usePanelKey: true, confirmedFingerprint: fp });
    });

    it("starts on the panel key once it logs in to some node", async () => {
      accessList = [{ nodeId: "nod_9", panelKeyFingerprint: "SHA256:pAnElKeYfInGeRpRiNt0123456789abcdefghijkl" }];
      await mount(tokens([]), inbox([install]));
      await settle();
      expect(loginRadio("Panel key")?.getAttribute("aria-checked")).toBe("true");
      expect(document.querySelector("article input[type=password]")).toBeNull();
    });
  });

  it("shows the WARP terms link and explains the owner-approved device replacement", async () => {
    await mount(
      tokens([]),
      inbox([
        approval({
          tool: "warp_reregister",
          danger: ["step_up"],
          facts: [
            { key: "node", value: "de1", untrusted: true },
            { key: "profiles", value: "Main, Backup", untrusted: true },
            { key: "effect", value: "", untrusted: false, code: "warp_reregister" },
            { key: "terms_url", value: "https://www.cloudflare.com/application/terms/", untrusted: false },
          ],
        }),
      ]),
    );
    expect(text()).toContain("Register a new WARP device");
    expect(text()).toContain("accepts Cloudflare's WARP terms for this account");
    const link = document.querySelector<HTMLAnchorElement>('a[href="https://www.cloudflare.com/application/terms/"]');
    expect(link?.textContent).toBe("Cloudflare WARP terms");
    expect(link?.target).toBe("_blank");
    expect(link?.rel).toBe("noopener noreferrer");
  });

  it("refuses to approve what has run out of time", async () => {
    await mount(tokens([]), inbox([approval({ expiresUnix: NOW - 1 })]));
    // the board's answer: the card goes, and the tab says the request lapsed
    expect(text()).toContain("Request expired");
    expect(document.querySelector("button[aria-label='Approve: Fix a node']")).toBeNull();
    expect(document.querySelector("button[aria-label='Reject: Fix a node']")).toBeNull();
  });

  it("keeps decided changes in a history below, and no queue when nothing waits", async () => {
    await mount(
      tokens([]),
      inbox([
        approval({ id: "pln_3", state: ApprovalState.APPLIED, decidedByName: "Owner", decidedUnix: NOW - 100, appliedUnix: NOW - 90, result: "Fix applied." }),
        approval({ id: "pln_4", tool: "node_rollback", state: ApprovalState.FAILED, error: "node is offline" }),
        approval({ id: "pln_5", tool: "rollout_cancel", state: ApprovalState.REJECTED }),
      ]),
    );
    // the tab is named "Waiting for you"; the queue under that title is not there
    expect(text().split("Waiting for you").length - 1).toBe(1);
    expect(text()).toContain("Recent decisions");
    expect(text()).toContain("Done");
    expect(text()).toContain("Fix applied.");
    expect(text()).toContain("Error");
    expect(text()).toContain("node is offline");
    expect(text()).toContain("Rejected");
    expect(text()).toContain("MCP and tokens"); // the other tabs are still there
    expect(document.querySelector("nav[aria-label='Recent decisions']")).toBeNull(); // a short history has no pager
  });

  it("pages a long history, ten decisions to a page, and asks the panel for the latest hundred", async () => {
    const done = (n: number) => approval({ id: `pln_${n}`, tool: "node_fix", tokenName: `agent${n}`, state: ApprovalState.APPLIED, decidedUnix: NOW - n, appliedUnix: NOW - n, result: `done ${n}` });
    await mount(tokens([]), inbox(Array.from({ length: 25 }, (_, i) => done(i + 1))));
    expect(listApprovals.mock.calls[0]![0]).toMatchObject({ awaitingOnly: false, historyLimit: 100 });
    expect(text()).toContain("done 10");
    expect(text()).not.toContain("done 11");
    expect(text()).toContain("Showing 1–10 of 25");
  });

  it("opens the history on the page of the URL", async () => {
    search = { tab: "approvals", page: 3 as never };
    const done = (n: number) => approval({ id: `pln_${n}`, tool: "node_fix", state: ApprovalState.APPLIED, decidedUnix: NOW - n, appliedUnix: NOW - n, result: `done ${n}` });
    await mount(tokens([]), inbox(Array.from({ length: 25 }, (_, i) => done(i + 1))));
    expect(text()).toContain("Showing 21–25 of 25");
    expect(text()).toContain("done 25");
  });

  it("words a relay plan: the tool, every fact it writes, and keeps names and networks on plates", async () => {
    await mount(tokens([]), inbox([approval({ tool: "relay", facts: relayFacts.create })]));
    expect(text()).toContain("Change the relay of de1 through msk1");
    const rows = [...document.querySelectorAll("dl > div")].map((d) => [d.querySelector("dt")?.textContent, d.querySelector("dd")?.textContent]);
    expect(rows.map(([k]) => k)).toEqual([
      "Entry node",
      "Exit node",
      "Server on the exit",
      "Port on the entry",
      "The exit from inside the country",
      "The entry from inside the country",
      "The entry reaches the exit",
      "Note",
      "Checks",
      "What happens",
    ]);
    expect(rows[3]![1]).toBe("chosen by the panel: 2053, the exit’s port, when it is free on the entry, else a free one");
    expect(rows[4]![1]).toBe("partly blocked; dark for “MTS, Tele2”");
    expect(rows[6]![1]).toBe("yes (TSPU check)");
    // nothing reads as a raw key or as the panel's own English
    expect(text()).not.toMatch(/approval\.[a-z]|entry_port|tspu_row|dark for MTS|after it is made|in their subscription at its next refresh/);
  });

  it("words the coded facts, keeps a profile's name on a plate inside the sentence, and words the outcomes", async () => {
    await mount(
      tokens([]),
      inbox([
        approval({
          facts: [
            { key: "node", value: "de1", untrusted: true },
            { key: "fix", value: "restart_inbound", untrusted: false, code: "restart_inbound", params: { profile: "hy2 · 443", port: "443" }, untrustedParams: ["profile"] },
            { key: "duration", value: "3600 s", untrusted: false, code: "seconds", params: { n: "3600" } },
            { key: "quota", value: "93.1 GiB, reset month", untrusted: false, code: "quota", params: { bytes: "100000000000", reset: "month" } },
            { key: "term", value: "never expires", untrusted: false, code: "never" },
            { key: "effect", value: "the used traffic of the current period becomes 0", untrusted: false, code: "traffic_reset" },
            { key: "user_change_limit", value: "this token has used 9 of 10 user changes in its fixed one-hour window", untrusted: false, code: "user_change_limit", params: { used: "9", limit: "10" } },
          ],
          danger: ["user_change_limit"],
        }),
        approval({ id: "pln_6", tool: "user_disable", state: ApprovalState.APPLIED, result: "3 users disabled.", outcomeCode: "users_disabled", outcomeParams: { n: "3" } }),
        approval({ id: "pln_7", tool: "rollout_start", state: ApprovalState.FAILED, error: "failed_precondition: no trusted bundle", outcomeCode: "no_trusted_bundle", outcomeParams: {} }),
      ]),
    );
    expect(text()).toContain("Restart the profile “hy2 · 443” (port 443)");
    const plate = [...document.querySelectorAll("dd span[title]")].find((s) => s.textContent === "“hy2 · 443”");
    expect(plate).toBeDefined(); // the name is its own plate, not part of the panel's words
    expect(text()).toMatch(/For how long\s*1 h/);
    expect(text()).toContain("100 GB, resets on the 1st");
    expect(text()).toContain("no end date");
    expect(text()).toContain("users stopped by the quota can connect again");
    // the token's hourly limit: a label and a sentence in the admin's words, and why the plan waits
    expect(text()).toMatch(/Token's hourly limit\s*9 of 10 user changes used in this hour/);
    expect(text()).toContain("With this change the token would pass its hourly limit of user changes (10)");
    expect(text()).not.toContain("fixed one-hour window");
    expect(text()).toContain("3 users disabled");
    expect(text()).not.toContain("3 users disabled.");
    expect(text()).toContain("Error: no trusted update bundle");
    expect(text()).not.toContain("failed_precondition");
  });

  it("shows a change of the user page's apps in full: every field of a new app, before → after of an update, the agent's values on plates", async () => {
    const tmpl = "myclient://add?url={url_enc}&name={name_enc}";
    await mount(
      tokens([]),
      inbox([
        approval({
          tool: "subscription_app_upsert",
          danger: ["user_page"],
          facts: [
            { key: "platform", value: "macOS", untrusted: false },
            { key: "app", value: "My Client", untrusted: true },
            { key: "effect", value: "a new app card on every user's subscription page", untrusted: false, code: "app_add" },
            { key: "kind", value: "by subscription link", untrusted: false, code: "happ" },
            { key: "download_url", value: "https://example.com/myclient.pkg", untrusted: true },
            { key: "add_link_template", value: tmpl, untrusted: true },
            { key: "description", value: "Hysteria2 in one tap", untrusted: true },
            { key: "recommended", value: "true", untrusted: false },
          ],
        }),
        approval({
          id: "pln_2",
          tool: "subscription_app_upsert",
          danger: ["user_page"],
          facts: [
            { key: "platform", value: "iOS", untrusted: false },
            { key: "app", value: "Happ", untrusted: true },
            { key: "effect", value: "the app's card changes on every user's subscription page", untrusted: false, code: "app_update" },
            { key: "kind", value: "by subscription link -> AmneziaWG key", untrusted: false, code: "change", params: { from: "happ", to: "amnezia" } },
            { key: "download_url", value: "…", untrusted: false, code: "change", params: { from: "https://example.com/old", to: "https://example.com/new" }, untrustedParams: ["from", "to"] },
            { key: "recommended", value: "true -> false", untrusted: false, code: "change", params: { from: "true", to: "false" } },
          ],
        }),
        approval({ id: "pln_3", tool: "subscription_app_remove", state: ApprovalState.APPLIED, result: "App removed from the subscription page.", outcomeCode: "subscription_app_removed" }),
      ]),
    );
    expect(text()).toContain("Add or change the app “My Client” on the user page");
    expect(text()).toContain("Add or change the app “Happ” on the user page");
    expect(text()).toContain("Every user sees it on their subscription page.");
    expect(text()).toMatch(/Platform\s*macOS/);
    expect(text()).toContain("A new app card on every user’s page.");
    expect(text()).toMatch(/Takes\s*By subscription link/);
    expect(text()).toMatch(/Recommended\s*yes/);
    const plates = [...document.querySelectorAll("dd span[title]")].map((s) => s.textContent);
    // what came from the agent is quoted in full, apart from the panel's words
    for (const v of ["My Client", "https://example.com/myclient.pkg", tmpl, "Hysteria2 in one tap", "https://example.com/old", "https://example.com/new"]) {
      expect(plates).toContain(`“${v}”`);
    }
    expect(text()).toContain("The app’s card changes on every user’s page.");
    expect(text()).toContain("By subscription link → AmneziaWG key");
    expect(text()).toMatch(/Recommended\s*yes → no/);
    expect(text()).toContain("App removed from the user page");
  });
});
