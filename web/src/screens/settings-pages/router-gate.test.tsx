import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { DomainsPage } from "./domains";

// Settings -> Domains: the card of the remote sign-in to the routers and its two windows.

const api = vi.hoisted(() => ({ me: vi.fn(), getRouterGate: vi.fn(), checkRouterGate: vi.fn(), setRouterGate: vi.fn(), removeRouterGate: vi.fn() }));
const stepUp = vi.hoisted(() => ({ ask: vi.fn<(what?: string) => Promise<void>>() }));
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  auth: { me: api.me },
  instance: { getInstance: async () => ({ instance: { adminUrl: "https://admin.example.com/x/", subscriptionBase: "https://sub.example.com/s/" } }) },
  subHost: { getSubscriptionHost: async () => ({}) },
  subMirror: { listSubscriptionMirrors: async () => ({ mirrors: [], max: 8 }) },
  nodes: {
    listNodes: async () => ({
      nodes: [
        { id: "nod_de1", name: "de1", countryCode: "DE", status: NodeStatus.ONLINE },
        { id: "nod_nl1", name: "nl1", countryCode: "NL", status: NodeStatus.ONLINE },
        { id: "nod_fi1", name: "fi1", countryCode: "FI", status: NodeStatus.RETIRED },
      ],
    }),
  },
  routerGate: api,
}));
vi.mock("@/components/step-up", async (orig) => ({
  ...(await orig<object>()),
  useStepUp: () => async (call: () => Promise<unknown>, what?: string) => {
    await stepUp.ask(what);
    return call();
  },
}));

const none = { nodeId: "", nodeName: "", domain: "", caaRequired: true, gateName: "", nodeOnline: false, agentSupported: false, caa: [], caaExtra: [] };
const works = {
  nodeId: "nod_de1", nodeName: "de1", domain: "r.example.com", caaRequired: true, gateName: "gate.r.example.com", nodeOnline: true, agentSupported: true,
  status: { reportedUnix: 1, error: "", routers: 2, browsers: 0 }, caa: [], caaExtra: [],
};
const gateIs = (gate: object) => api.getRouterGate.mockImplementation(async () => ({ gate }));
const right = { unfit: "", dnsMatches: true, found: ["203.0.113.7"], expected: ["203.0.113.7", "2001:db8::7"] };
const checks = (more: object = {}) => api.checkRouterGate.mockImplementation(async () => ({ ...right, ...more }));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
beforeEach(() => {
  vi.useFakeTimers();
  for (const f of Object.values(api)) f.mockReset();
  api.me.mockResolvedValue({ admin: { id: "adm_1", role: Role.OWNER }, unavailable: [] });
  api.setRouterGate.mockResolvedValue({});
  api.removeRouterGate.mockResolvedValue({});
  stepUp.ask.mockReset().mockResolvedValue(undefined);
  gateIs(none);
  checks();
});

let root: Root | null = null;
afterEach(() => {
  act(() => root?.unmount());
  root = null;
  document.body.innerHTML = "";
  setLang("en");
  vi.useRealTimers();
});

const step = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
/** The time, and then what it has started. */
const wait = async (ms = 50) => {
  await step(ms);
  await step(50);
};
async function draw() {
  const host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <ToastProvider>
          <DomainsPage />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await wait();
}
const card = () => document.querySelector<HTMLElement>("[data-card=routergate]")!;
const dialog = () => document.querySelector(".sx-dlg")?.closest<HTMLElement>("[role=dialog]") ?? null!; // a toast is a dialog too
const button = (label: string, within: ParentNode = dialog() ?? card()) => [...within.querySelectorAll("button")].find((b) => b.textContent === label);
const press = async (label: string, within?: ParentNode) => {
  await act(async () => button(label, within)!.click());
  await wait();
};
const type = async (value: string) => {
  const input = dialog().querySelector<HTMLInputElement>("input.an-i")!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
};
/** The line under a field: what is wrong with the node, with the domain. */
const errors = () => [...dialog().querySelectorAll(".an-f")].map((f) => f.querySelector("small.e")!.textContent);
const open = async (domain?: string) => {
  await press(button(en["rtr.login.setUp"], card()) ? en["rtr.login.setUp"] : en["set.domains.gate.edit"], card());
  if (domain !== undefined) await type(domain);
  await wait(700);
};
const off = (label: string) => button(label)!.hasAttribute("disabled") || button(label)!.getAttribute("aria-disabled") === "true" || button(label)!.hasAttribute("data-disabled");

describe("the card", () => {
  it("says what it is for and sets it up", async () => {
    await draw();
    expect(card().textContent).toContain(en["set.domains.gate.intro"]);
    expect(button(en["rtr.login.setUp"], card())).toBeDefined();
    expect(button(en["set.domains.mirror.turnOff"], card())).toBeUndefined();
  });

  it("is not read for anybody but the owner", async () => {
    api.me.mockResolvedValue({ admin: { id: "adm_2", role: Role.READONLY }, unavailable: [] });
    await draw();
    expect(card()).toBeNull();
    expect(api.getRouterGate).not.toHaveBeenCalled();
  });

  it("shows the node, the domain, the routers and every record with its state", async () => {
    gateIs({ ...works, caa: ["present", "absent", "unknown", "brand_new"].map((state, i) => ({ deviceId: `dev_${i}`, record: `record ${i}`, state, userName: ["alice", "bob", "carol", "dave"][i]!, model: i ? "" : "Keenetic Giga" })) });
    await draw();
    for (const words of ["de1", "r.example.com", en["set.domains.mirror.st.ok"], en["set.domains.gate.caaOn"]]) expect(card().textContent).toContain(words);
    const unknown = en["set.domains.gate.caa.unknown"];
    expect([...card().querySelectorAll(".gt-r li")].map((li) => [li.querySelector(".gt-h span")!.textContent, li.querySelector("code")!.textContent])).toEqual([
      [en["set.domains.gate.caa.present"], "record 0"],
      [en["set.domains.gate.caa.absent"], "record 1"],
      [unknown, "record 2"],
      [unknown, "record 3"],
    ]);
    // whose record it is; a router that told no model is named by what it is
    expect([...card().querySelectorAll(".gt-h bdi")].slice(0, 2).map((b) => b.textContent)).toEqual(["alice, Keenetic Giga", `bob, ${en["users.dev.router"]}`]);
    expect(card().textContent).not.toContain(en["set.domains.gate.extra"]);
  });

  it("extra records: to be removed, as text, and nothing claims protection meanwhile", async () => {
    const extra = ['issue "ca.example.net"', 'issuewild "<b>x</b>"'];
    gateIs({ ...works, caa: [{ deviceId: "dev_1", record: "record", state: "present", userName: "alice", model: "Keenetic Giga" }], caaExtra: extra });
    await draw();
    const list = card().querySelector(".gt-x")!;
    expect(list.textContent).toContain(en["set.domains.gate.extra"] + en["set.domains.gate.extraHint"]);
    expect([...list.querySelectorAll("code")].map((c) => [c.textContent, c.dir])).toEqual(extra.map((x) => [x, "ltr"]));
  });

  it("a node that has not reported is not a failure; one that stopped says why", async () => {
    gateIs({ ...works, status: undefined });
    await draw();
    expect(card().textContent).toContain(en["set.domains.gate.st.wait"]);
    expect(card().textContent).not.toContain(en["set.domains.gate.routers"]);
    gateIs({ ...works, status: { ...works.status, error: "site_name_required" } });
    await wait(10_000);
    expect(card().textContent).toContain(en["set.domains.gate.st.bad"] + en["set.domains.gate.why.site_name_required"]);
  });

  it("does not load: says so and asks again", async () => {
    api.getRouterGate.mockRejectedValue(new ConnectError("no", Code.Internal));
    await draw();
    expect(card().textContent).toContain(en["set.domains.gate.loadFailed"]);
    gateIs(works);
    await press(en["sx.err.retry"], card());
    expect(card().textContent).toContain("r.example.com");
  });
});

describe("setting it up", () => {
  it.each([true, false])("takes the panel's own default for the CAA record: %s", async (caaRequired) => {
    gateIs({ ...none, caaRequired });
    await draw();
    await open("r.example.com");
    expect(dialog().querySelector("[role=switch]")!.getAttribute("aria-checked")).toBe(String(caaRequired));
    expect(dialog().textContent!.includes(en["set.domains.gate.caaOff"])).toBe(!caaRequired);
    await press(en["set.domains.gate.save"]);
    expect(api.setRouterGate.mock.calls).toEqual([[{ nodeId: "nod_de1", domain: "r.example.com", caaRequired, skipDns: false }]]);
    expect(stepUp.ask).toHaveBeenCalledWith("Remote sign-in to the routers on r.example.com");
    expect(dialog()).toBeNull();
  });

  it("checks after a pause in the typing, once, and only a whole domain", async () => {
    await draw();
    await open("r");
    expect(api.checkRouterGate).not.toHaveBeenCalled();
    expect(errors()).toEqual(["", en["err.router_gate_domain_invalid"]]);
    await type("r.example.co");
    await wait(300);
    await type("R.example.com.");
    await wait(400);
    expect(api.checkRouterGate).not.toHaveBeenCalled();
    expect(off(en["set.domains.gate.save"])).toBe(true);
    await wait(300);
    expect(api.checkRouterGate.mock.calls.map((c) => c[0])).toEqual([{ nodeId: "nod_de1", domain: "r.example.com" }]);
    expect([...dialog().querySelectorAll("tbody tr")].map((tr) => [...tr.children].map((td) => td.textContent))).toEqual([
      ["A", "*.r.example.com", "203.0.113.7"],
      ["AAAA", "*.r.example.com", "2001:db8::7"],
    ]);
    expect(dialog().textContent).toContain(en["set.domains.gate.warn.port"]);
    expect(dialog().textContent).not.toContain("fi1"); // retired
  });

  it("an answer about what was typed before is not shown for what is typed now", async () => {
    await draw();
    await open("r.example.com");
    expect(dialog().textContent).toContain(en["set.domains.gate.dnsOk"]);
    await type("other.example.com");
    expect(dialog().textContent).not.toContain(en["set.domains.gate.dnsOk"]);
    expect(off(en["set.domains.gate.save"])).toBe(true);
  });

  it("the domain leads elsewhere: where to, check again, or save anyway", async () => {
    checks({ dnsMatches: false, found: ["203.0.113.99"], expected: ["203.0.113.7"] });
    await draw();
    await open("r.example.com");
    expect(dialog().textContent).toContain("The domain points to 203.0.113.99, it should be 203.0.113.7");
    expect(button(en["set.domains.gate.save"])).toBeUndefined();
    await press(en["set.domains.mirror.checkAgain"]);
    expect(api.checkRouterGate).toHaveBeenCalledTimes(2);
    expect(api.setRouterGate).not.toHaveBeenCalled();
    await press(en["set.domains.gate.anyway"]);
    expect(api.setRouterGate.mock.calls).toEqual([[{ nodeId: "nod_de1", domain: "r.example.com", caaRequired: true, skipDns: true }]]);
  });

  it("the DNS changed between the check and the save: the refusal is a check that failed", async () => {
    api.setRouterGate.mockRejectedValueOnce(new ConnectError("router_gate_dns_mismatch: expected=203.0.113.7&found=203.0.113.99", Code.FailedPrecondition));
    await draw();
    await open("r.example.com");
    await press(en["set.domains.gate.save"]);
    expect(dialog().textContent).toContain("The domain points to 203.0.113.99, it should be 203.0.113.7");
    await press(en["set.domains.gate.anyway"]);
    expect(api.setRouterGate.mock.calls.map((c) => c[0].skipDns)).toEqual([false, true]);
  });

  it.each([
    ["the check", "router_gate_domain_taken: name=sub.example.com", 1],
    ["the check", "router_gate_domain_invalid", 1],
    ["the save", "router_gate_domain_taken: name=sub.example.com", 1],
    ["the save", "router_gate_node_unfit: reason=relay_tcp_443", 0],
    ["the save", "router_gate_node_unfit: reason=names_invalid", 1],
  ])("a refusal of %s stands at its own field: %s", async (of, message, field) => {
    const refusal = new ConnectError(message, Code.FailedPrecondition);
    if (of === "the check") api.checkRouterGate.mockRejectedValue(refusal);
    else api.setRouterGate.mockRejectedValue(refusal);
    await draw();
    await open("r.example.com");
    if (of === "the save") await press(en["set.domains.gate.save"]);
    expect(errors()[field]).not.toBe("");
    expect(errors()[1 - field]).toBe("");
    expect(button(en["set.domains.gate.anyway"])).toBeUndefined();
    expect(button(en["set.domains.gate.save"])).toBeUndefined();
  });

  it("a node that does not do says why, and another can be chosen", async () => {
    api.checkRouterGate.mockImplementation(async ({ nodeId }: { nodeId: string }) => ({ ...right, unfit: nodeId === "nod_de1" ? "relay_tcp_443" : "" }));
    await draw();
    await open("r.example.com");
    expect(errors()).toEqual([en["set.domains.mirror.why.relay_tcp_443"], ""]);
    await act(async () => [...dialog().querySelectorAll<HTMLElement>("[role=radio]")].find((r) => r.textContent === "nl1")!.click());
    await wait(700);
    expect(errors()).toEqual(["", ""]);
    await press(en["set.domains.gate.save"]);
    expect(api.setRouterGate.mock.calls[0]![0].nodeId).toBe("nod_nl1");
  });

  it("a lost answer: what was saved closes the window, what was not says so", async () => {
    api.setRouterGate.mockRejectedValue(new ConnectError("Failed to fetch", Code.Unavailable));
    await draw();
    await open("r.example.com");
    await press(en["set.domains.gate.save"]);
    expect(dialog().textContent).toContain(en["set.domains.mirror.saveFailed"]);
    gateIs(works);
    await press(en["set.domains.gate.save"]);
    expect(dialog()).toBeNull();
  });
});

describe("changing it and turning it off", () => {
  beforeEach(() => gateIs(works));

  it("has nothing to save until something is changed; the CAA alone ends no sign-in", async () => {
    await draw();
    await open();
    expect(off(en["set.domains.gate.save"])).toBe(true);
    await act(async () => dialog().querySelector<HTMLElement>("[role=switch]")!.click());
    await wait();
    expect(dialog().textContent).not.toContain(en["set.domains.gate.warn.open"]);
    await press(en["set.domains.gate.save"]);
    expect(api.setRouterGate.mock.calls).toEqual([[{ nodeId: "nod_de1", domain: "r.example.com", caaRequired: false, skipDns: false }]]);
  });

  it("another domain warns of the open sign-ins and of the new records", async () => {
    await draw();
    await open("r2.example.com");
    for (const k of ["port", "open", "records"] as const) expect(dialog().textContent).toContain(en[`set.domains.gate.warn.${k}`]);
  });

  it("is turned off after a confirmation that says what ends", async () => {
    await draw();
    await press(en["set.domains.mirror.turnOff"], card());
    expect(dialog().textContent).toContain(en["set.domains.gate.off.body"]);
    expect(api.removeRouterGate).not.toHaveBeenCalled();
    gateIs(none);
    await press(en["set.domains.mirror.turnOff"]);
    expect(api.removeRouterGate).toHaveBeenCalledTimes(1);
    expect(dialog()).toBeNull();
    expect(button(en["rtr.login.setUp"], card())).toBeDefined();
  });
});
