import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { StepUpCancelled } from "@/components/step-up";
import type * as StepUpModule from "@/components/step-up";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { mirrorsQuery } from "@/lib/queries";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { dictionaries, langs, setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { DomainsPage } from "./domains";

// Settings -> Domains: the card of the subscription mirrors and its three windows (design/adr/0020-subscription-mirrors.md).

const auth = vi.hoisted(() => ({ me: vi.fn() }));
const instance = vi.hoisted(() => ({ getInstance: vi.fn() }));
const nodes = vi.hoisted(() => ({ listNodes: vi.fn() }));
const subHost = vi.hoisted(() => ({ getSubscriptionHost: vi.fn() }));
const subMirror = vi.hoisted(() => ({ listSubscriptionMirrors: vi.fn(), checkSubscriptionMirror: vi.fn(), setSubscriptionMirror: vi.fn(), removeSubscriptionMirror: vi.fn() }));
const stepUp = vi.hoisted(() => ({ beforeCall: vi.fn<(what?: string) => Promise<void>>() }));
vi.mock("@/lib/api", async (orig) => ({ ...(await orig<typeof import("@/lib/api")>()), auth, instance, nodes, subHost, subMirror, routerGate: { getRouterGate: async () => ({}) } }));
vi.mock("@/components/step-up", async () => ({
  ...(await vi.importActual<typeof StepUpModule>("@/components/step-up")),
  useStepUp: () => async <T,>(call: () => Promise<T>, what?: string) => {
    await stepUp.beforeCall(what);
    return call();
  },
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
let client: QueryClient;
let ahead = 0;
const now = Date.now;

const ran = { reportedUnix: 1n, error: "", certPublic: true, certError: "", lastSyncUnix: 1n, synced: true, snapshots: 24, bytes: 1_200_000n, served: 318n, refusedDevices: 4n, lastPassUnix: 0n, passFailed: 0n };
const mirror = (node: string, status: object | null = {}, more: object = {}) => ({
  nodeId: `nod_${node}`, nodeName: node, name: `${node}.example.net`, url: `https://${node}.example.net/s/`, createdUnix: 1n, nodeOnline: true, agentSupported: true, status: status ? { ...ran, ...status } : undefined, ...more,
});
const list = (...mirrors: object[]) => subMirror.listSubscriptionMirrors.mockResolvedValue({ mirrors, max: 8 });
const good = { unfit: "", dnsChecked: true, dnsMatches: true, dnsFound: ["203.0.113.20"], dnsExpected: ["203.0.113.20"], takesOverPort: false, strangersSeeMirror: false };
const checks = (more: object = {}) => subMirror.checkSubscriptionMirror.mockResolvedValue({ ...good, ...more });
const lost = new ConnectError("Failed to fetch", Code.Unavailable);

beforeEach(() => {
  vi.spyOn(Date, "now").mockImplementation(() => now() + ahead);
  stepUp.beforeCall.mockResolvedValue(undefined);
  auth.me.mockResolvedValue({ admin: { id: "adm_1", displayName: "owner", role: Role.OWNER }, unavailable: [] });
  instance.getInstance.mockResolvedValue({ instance: { adminUrl: "https://admin.example/x/", subscriptionBase: "https://sub.example.com/s/" } });
  subHost.getSubscriptionHost.mockResolvedValue({});
  nodes.listNodes.mockResolvedValue({
    nodes: [
      { id: "nod_de1", name: "de1", countryCode: "DE", location: "Frankfurt", address: "203.0.113.7", status: NodeStatus.ONLINE },
      { id: "nod_msk1", name: "msk1", countryCode: "RU", location: "Moscow", address: "203.0.113.20", status: NodeStatus.ONLINE },
      { id: "nod_nl1", name: "nl1", countryCode: "NL", location: "Amsterdam", address: "203.0.113.41", status: NodeStatus.DOWN },
      { id: "nod_fi1", name: "fi1", countryCode: "FI", location: "Helsinki", address: "203.0.113.15", status: NodeStatus.RETIRED },
    ],
  });
  list();
  checks();
  subMirror.setSubscriptionMirror.mockResolvedValue({});
  subMirror.removeSubscriptionMirror.mockResolvedValue({});
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  setLang("en");
  for (const m of [auth, instance, nodes, subHost, subMirror, stepUp]) Object.values(m).forEach((f) => f.mockReset());
});

const settle = async () => {
  for (let i = 0; i < 5; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
async function mount() {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = (client = new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <DomainsPage />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
type Key<K = keyof typeof en> = K extends `set.domains.mirror.${infer R}` ? R : never;
const w = (key: Key, vars: Record<string, string | number> = {}) => Object.entries(vars).reduce((s, [k, v]) => s.replace(`{${k}}`, String(v)), en[`set.domains.mirror.${key}`] as string);
const card = () => document.querySelector<HTMLElement>("[data-card=mirrors]");
const row = (i = 0) => card()!.querySelectorAll<HTMLElement>(".mr-w")[i]!;
const dialog = () => document.querySelector<HTMLElement>("[role=dialog]:not([aria-modal=false])"); // a toast is one too
const said = () => dialog()?.textContent ?? "";
const button = (caption: string, scope: ParentNode | null = document) => [...(scope?.querySelectorAll<HTMLElement>("button, [role=menuitem]") ?? [])].find((b) => b.textContent?.trim() === caption);
async function click(b: HTMLElement | null | undefined) {
  expect(b).toBeTruthy();
  await act(async () => b!.click());
  await settle();
}
async function type(value: string) {
  const input = dialog()!.querySelector<HTMLInputElement>("input.mono")!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
/** A button of the window, pressed after a look at it: a press on the heels of an answer is let go (the double click, below). */
async function press(key: Key) {
  ahead += 1000;
  await click(button(w(key), dialog()));
}
/** The lists as the next poll brings them. */
async function poll() {
  await act(async () => void (await client.invalidateQueries()));
  await settle();
}
const node = (name: string) => [...dialog()!.querySelectorAll<HTMLElement>("[role=radio]")].find((c) => c.textContent === name);
/** An answer that waits to be given. */
function later(call: { mockReturnValue: (v: Promise<unknown>) => unknown }) {
  let give: (answer: object) => void;
  call.mockReturnValue(new Promise((done) => (give = done)));
  return async (answer: object) => {
    await act(async () => give(answer));
    await settle();
  };
}
async function menu(key: "rename" | "turnOff" | "copyAddress") {
  await click(card()!.querySelector<HTMLElement>(`[aria-label^="${w("actions")}"]`));
  await click(button(w(key)));
}
/** The window of a new mirror with a name, checked. */
async function checked(name = "m1.example.net") {
  await mount();
  await click(button(w("add"), card()));
  await type(name);
  await press("check");
}

describe("the card", () => {
  it("is the owner's: nobody else sees it, and the list is not asked for", async () => {
    auth.me.mockResolvedValue({ admin: { id: "adm_2", displayName: "helper", role: Role.HELPER }, unavailable: [] });
    await mount();
    expect(card()).toBeNull();
    expect(subMirror.listSubscriptionMirrors).not.toHaveBeenCalled();
  });

  it("loads, says a list that did not load, and asks again", async () => {
    let fail!: (e: unknown) => void;
    subMirror.listSubscriptionMirrors.mockReturnValueOnce(new Promise((_, no) => (fail = no)));
    await mount();
    expect(card()!.querySelector("[aria-busy=true]")?.getAttribute("aria-label")).toBe(w("loading"));
    await act(async () => fail(lost));
    await settle();
    expect(card()!.querySelector("[role=alert]")?.textContent).toContain(w("loadFailed") + w("loadFailedHint"));
    await click(button(en["sx.err.retry"], card()));
    expect(card()!.textContent).toContain(w("intro"));
  });

  it("without a subscription address says what to do first and adds nothing", async () => {
    instance.getInstance.mockResolvedValue({ instance: { adminUrl: "https://admin.example/x/", subscriptionBase: "" } });
    await mount();
    expect(card()!.textContent).toContain(en["err.sub_mirror_no_public_address"]);
    expect(button(w("add"), card())).toBeUndefined();
    act(() => root!.unmount());
    host!.remove();
    list(mirror("de1"));
    await mount();
    expect(card()!.textContent).toContain(en["err.sub_mirror_no_public_address"]);
    expect((button(w("add"), card()) as HTMLButtonElement).disabled).toBe(true);
  });

  it("counts to the panel's own limit and stops adding at it", async () => {
    subMirror.listSubscriptionMirrors.mockResolvedValue({ mirrors: [mirror("de1"), mirror("nl1")], max: 2 });
    await mount();
    expect(card()!.textContent).toContain("2 of 2");
    expect(card()!.textContent).toContain(en["err.sub_mirror_limit"].replace("{max}", "2"));
    expect((button(w("add"), card()) as HTMLButtonElement).disabled).toBe(true);
    expect(card()!.textContent).not.toContain(w("onlyOne"));
  });

  it("warns that one mirror has no backup, and opens a row on what it keeps", async () => {
    list(mirror("de1"));
    await mount();
    expect(card()!.textContent).toContain(w("onlyOne"));
    await click(row().querySelector<HTMLElement>(".mr-x"));
    expect(row().querySelector(".mr-x")?.getAttribute("aria-expanded")).toBe("true");
    expect(row().textContent).toContain("https://de1.example.net/s/");
    expect(row().textContent).toContain("24 saved lists, 1.2 MB");
    expect(row().textContent).toContain(`${w("refused")}4`);
  });

  it.each<[string, object, string, Key[]]>([
    ["works", mirror("de1"), "ok", ["st.ok"]],
    ["has not reported since its name was given", mirror("de1", null), "busy", ["st.wait"]],
    ["has an old agent", mirror("de1", null, { agentSupported: false }), "part", ["why.agent_too_old"]],
    ["waits for its certificate", mirror("de1", { certPublic: false }), "part", ["st.cert", "st.certHint"]],
    ["got no certificate", mirror("de1", { certPublic: false, certError: "connection" }), "bad", ["st.certBad", "st.certBadHint"]],
    ["is held by the certificate authority", mirror("de1", { certPublic: false, certError: "rateLimited" }), "bad", ["st.certBad", "st.certRate"]],
    ["is stopped, with no certificate either", mirror("de1", { error: "front_down", certPublic: false }), "bad", ["st.stopped", "why.front_down"]],
    ["has neither a certificate nor the subscriptions", mirror("de1", { certPublic: false, synced: false }), "part", ["st.cert", "st.certHint"]],
    ["takes the subscriptions", mirror("de1", { synced: false }), "busy", ["st.sync"]],
    ["did not save its settings", mirror("de1", { error: "role_not_saved" }), "bad", ["st.notSaved", "st.notSavedHint"]],
    ["went offline while it worked", mirror("de1", {}, { nodeOnline: false }), "none", ["st.offline", "st.offlineWorked"]],
    ["went offline before its certificate", mirror("de1", { certPublic: false }, { nodeOnline: false }), "none", ["st.offline", "st.offlineNew"]],
    ["went offline after it had stopped", mirror("de1", { error: "front_down" }, { nodeOnline: false }), "none", ["st.offline", "st.offlineNew"]],
    ["went offline with settings it had not saved", mirror("de1", { error: "role_not_saved" }, { nodeOnline: false }), "none", ["st.offline", "st.offlineNew"]],
    ["was offline all along", mirror("de1", null, { nodeOnline: false }), "none", ["st.offline", "st.offlineNew"]],
    ["has a profile with a foreign site", mirror("de1", { error: "reality_foreign_target" }), "bad", ["st.stopped", "why.reality_foreign_target.on"]],
    ["lost its port to a program", mirror("de1", { error: "front_down" }), "bad", ["st.stopped", "why.front_down"]],
    ["lost its port to a relay's bridge", mirror("de1", { error: "relay_bridge_tcp_443" }), "bad", ["st.stopped", "why.relay_bridge_tcp_443"]],
  ])("a mirror that %s", async (_what, m, tone, words) => {
    list(m);
    await mount();
    expect(row().querySelector(".mr-st")?.classList.contains(tone)).toBe(true);
    expect(row().querySelector(".mr-st")?.textContent).toBe(words.map((k) => w(k)).join(""));
  });

  it("asks for the list again every ten seconds", () => {
    expect(mirrorsQuery.refetchInterval).toBe(10_000);
  });

  it.each([["rateLimited", "certNo"], ["connection", "certBad"], ["", "certNo"]] as const)("the certificate in the details: %s", async (certError, words) => {
    list(mirror("de1", { certPublic: false, certError }));
    await mount();
    await click(row().querySelector<HTMLElement>(".mr-x"));
    expect([...row().querySelectorAll("dd")].map((d) => d.textContent)).toContain(w(words)); // the authority's limit is not cured by DNS
  });

  it("a window of a mirror that is gone does not open by itself when the mirror is back", async () => {
    list(mirror("de1"));
    await mount();
    await menu("rename");
    list();
    await poll();
    expect(dialog()).toBeNull();
    list(mirror("de1"));
    await poll();
    expect(row()).toBeTruthy();
    expect(dialog()).toBeNull();
  });

  it("says nothing of a certificate while the node has not saved the settings: that one is of the name before", async () => {
    list(mirror("de1", { error: "role_not_saved" }));
    await mount();
    await click(row().querySelector<HTMLElement>(".mr-x"));
    expect(row().textContent).toContain(w("keeps"));
    expect(row().textContent).not.toContain(w("certYes"));
  });

  it("never shows a code it has no words for, in any language", async () => {
    list(...["role_invalid", "site_certificate_unavailable", "unknown", "brand_new_code"].map((error, i) => mirror(["de1", "nl1", "fi1", "msk1"][i]!, { error })), mirror("x", { certPublic: false, certError: "brand_new_code" }));
    await mount();
    for (const lang of langs) {
      await act(async () => setLang(lang));
      for (let i = 0; i < 4; i++) expect(row(i).textContent, lang).toContain(dictionaries[lang]["err.sub_mirror_node_unfit"]);
      expect(card()!.textContent, lang).not.toMatch(/role_invalid|site_certificate|unknown|brand_new_code/);
    }
  });
});

describe("a new mirror", () => {
  it("offers neither a mirror nor a retired node, and a Russian one first", async () => {
    list(mirror("de1"));
    await mount();
    await click(button(w("add"), card()));
    const chips = [...dialog()!.querySelectorAll("[role=radio]")];
    expect(chips.map((c) => c.textContent)).toEqual(["msk1", "nl1"]);
    expect(chips[0]!.getAttribute("aria-checked")).toBe("true");
    expect(said()).toContain(w("nodeHint"));
  });

  it("says there is no node left to choose", async () => {
    list(mirror("de1"), mirror("msk1"), mirror("nl1"));
    await mount();
    await click(button(w("add"), card()));
    expect(said()).toContain(w("noNodes"));
    expect(dialog()!.querySelector("[role=radio]")).toBeNull();
    await type("m1.example.net");
    expect((button(w("check"), dialog()) as HTMLButtonElement).disabled).toBe(true);
  });

  it("does not ask the panel about what is not a name", async () => {
    await checked("m1 example");
    expect(said()).toContain(en["err.sub_mirror_name_invalid"]);
    expect(subMirror.checkSubscriptionMirror).not.toHaveBeenCalled();
  });

  it.each([
    [false, false],
    [true, false],
    [false, true],
    [true, true],
  ])("warns by the check's own fields: port %s, strangers %s", async (takesOverPort, strangersSeeMirror) => {
    checks({ takesOverPort, strangersSeeMirror });
    await checked();
    expect(said()).toContain(w("before"));
    expect(said()).toContain(w("dnsOk"));
    expect([...dialog()!.querySelectorAll(".mr-q li")].map((li) => li.textContent)).toEqual([w("warn.reads"), ...(takesOverPort ? [w("warn.port")] : []), ...(strangersSeeMirror ? [w("warn.strangers")] : [])]);
  });

  it("checks, asks who is there and turns on; another name asks for another check", async () => {
    await checked(" M1.Example.net. ");
    expect(subMirror.checkSubscriptionMirror).toHaveBeenCalledWith({ nodeId: "nod_msk1", name: "m1.example.net" });
    await type("m2.example.net");
    expect(button(w("turnOn"), dialog())).toBeUndefined();
    await press("check");
    list(mirror("msk1"));
    await press("turnOn");
    expect(stepUp.beforeCall).toHaveBeenCalledWith("Turn on the mirror m2.example.net");
    expect(subMirror.setSubscriptionMirror).toHaveBeenCalledWith({ nodeId: "nod_msk1", name: "m2.example.net", skipDns: false });
    expect(dialog()).toBeNull();
    expect(card()!.textContent).toContain("1 of 8");
  });

  it("stays as it was when the step-up is closed", async () => {
    stepUp.beforeCall.mockRejectedValue(new StepUpCancelled());
    await checked();
    await press("turnOn");
    expect(subMirror.setSubscriptionMirror).not.toHaveBeenCalled();
    expect(dialog()!.querySelector("[role=alert]")).toBeNull();
    expect(button(w("turnOn"), dialog())).toBeTruthy();
    list(mirror("msk1", null, { name: "m1.example.net" })); // another owner did it: this window has saved nothing
    await poll();
    expect(dialog()).toBeTruthy();
  });

  it("a name that leads elsewhere: both addresses, the records to copy, and a way past it with the warnings", async () => {
    checks({ dnsMatches: false, dnsFound: ["203.0.113.99"], dnsExpected: ["203.0.113.20", "2001:db8::20"], takesOverPort: true, strangersSeeMirror: true });
    await checked();
    expect(said()).toContain("The name still points to 203.0.113.99, it should be 203.0.113.20, 2001:db8::20");
    expect([...dialog()!.querySelectorAll("tbody tr")].map((r) => r.textContent)).toEqual(["Am1.example.net203.0.113.20", "AAAAm1.example.net2001:db8::20"]);
    expect(said()).not.toContain(w("before"));
    expect(button(w("checkAgain"), dialog())).toBeTruthy();
    await press("anyway");
    expect(subMirror.setSubscriptionMirror).not.toHaveBeenCalled(); // the warnings come first
    expect(document.activeElement?.textContent).toContain(w("before")); // and have the focus of the button that is gone
    expect([...dialog()!.querySelectorAll(".mr-q li")].map((li) => li.textContent)).toEqual([w("warn.reads"), w("warn.port"), w("warn.strangers")]);
    await press("turnOn");
    expect(subMirror.setSubscriptionMirror).toHaveBeenCalledWith({ nodeId: "nod_msk1", name: "m1.example.net", skipDns: true });
  });

  it("a check is of the node it was asked of: when the node is taken meanwhile, the next one is checked anew", async () => {
    checks({ dnsMatches: false, dnsFound: ["203.0.113.99"] });
    await checked();
    await press("anyway");
    expect(button(w("turnOn"), dialog())).toBeTruthy();
    list(mirror("msk1")); // somebody made msk1 a mirror; the window falls on another node
    await poll();
    expect(dialog()!.querySelector("[role=radio][aria-checked=true]")?.textContent).toBe("de1");
    expect(said()).not.toContain(w("before"));
    expect(button(w("turnOn"), dialog())).toBeUndefined();
    await press("check");
    expect(subMirror.checkSubscriptionMirror).toHaveBeenLastCalledWith({ nodeId: "nod_de1", name: "m1.example.net" });
    expect(subMirror.setSubscriptionMirror).not.toHaveBeenCalled();
  });

  it("an answer that comes when the window is on another node says nothing of it", async () => {
    const answer = later(subMirror.checkSubscriptionMirror);
    await checked();
    list(mirror("msk1"));
    await poll();
    await answer({ ...good, unfit: "reality_foreign_target" });
    expect(dialog()!.querySelector(".an-f.err")).toBeNull();
    expect(button(w("check"), dialog())).toBeTruthy();
  });

  it("another node chosen by hand asks for another check", async () => {
    await checked();
    await click(node("de1"));
    expect(node("de1")?.getAttribute("aria-checked")).toBe("true");
    expect(button(w("turnOn"), dialog())).toBeUndefined();
    await press("check");
    expect(subMirror.checkSubscriptionMirror).toHaveBeenLastCalledWith({ nodeId: "nod_de1", name: "m1.example.net" });
  });

  it("while a check runs the node and the name stay, and a second press asks nothing", async () => {
    const answer = later(subMirror.checkSubscriptionMirror);
    await checked();
    await click(node("de1"));
    expect(node("msk1")?.getAttribute("aria-checked")).toBe("true");
    expect(dialog()!.querySelector<HTMLInputElement>("input.mono")?.readOnly).toBe(true);
    await act(async () => dialog()!.querySelector("form")!.requestSubmit());
    expect(subMirror.checkSubscriptionMirror).toHaveBeenCalledTimes(1);
    await answer(good);
    expect(button(w("turnOn"), dialog())).toBeTruthy();
  });

  it("a held Enter presses once, however late the key begins to repeat", async () => {
    await checked();
    const press = (repeat: boolean) => {
      const e = new KeyboardEvent("keydown", { key: "Enter", repeat, bubbles: true, cancelable: true });
      dialog()!.querySelector("input.mono")!.dispatchEvent(e);
      return e.defaultPrevented; // then the browser sends no form and presses no button
    };
    expect([press(true), press(false)]).toEqual([true, false]);
  });

  it("a double click on 'Check' does not turn the mirror on", async () => {
    await checked();
    const enter = () => act(async () => dialog()!.querySelector("form")!.requestSubmit());
    for (let i = 0; i < 4; i++) {
      ahead += 400;
      await enter();
    }
    await settle();
    expect(subMirror.setSubscriptionMirror).not.toHaveBeenCalled();
    ahead += 600;
    await enter();
    await settle();
    expect(subMirror.setSubscriptionMirror).toHaveBeenCalledTimes(1);
  });

  it("a refusal over DNS takes back 'anyway'", async () => {
    checks({ dnsMatches: false, dnsFound: ["203.0.113.99"] });
    subMirror.setSubscriptionMirror.mockRejectedValue(new ConnectError("sub_mirror_dns_mismatch: expected=203.0.113.20&found=", Code.FailedPrecondition));
    await checked();
    await press("anyway");
    await press("turnOn");
    expect(button(w("turnOn"), dialog())).toBeUndefined();
    expect(button(w("anyway"), dialog())).toBeTruthy();
  });

  it("does not close while it saves", async () => {
    const answer = later(subMirror.setSubscriptionMirror);
    await checked();
    await press("turnOn");
    await act(async () => void document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })));
    await settle();
    expect(dialog()).toBeTruthy();
    await answer({});
    expect(dialog()).toBeNull();
  });

  it("no record, and a node whose address is not known, each in its own words", async () => {
    checks({ dnsMatches: false, dnsFound: [] });
    await checked();
    expect(said()).toContain(w("dnsNone", { address: "203.0.113.20" }));
    checks({ dnsMatches: false, dnsFound: [], dnsExpected: [] });
    await press("checkAgain");
    expect(said()).toContain(w("dnsNoAddress"));
    expect(dialog()!.querySelector("table")).toBeNull();
  });

  it("a panel that cannot look DNS up takes the address of the node and lets the owner go on", async () => {
    checks({ dnsChecked: false, dnsMatches: false, dnsFound: [], dnsExpected: [] });
    await checked();
    expect(said()).toContain(w("dnsUnchecked"));
    expect(dialog()!.querySelector("tbody tr")?.textContent).toBe("Am1.example.net203.0.113.20");
    await press("turnOn");
    expect(subMirror.setSubscriptionMirror).toHaveBeenCalledWith({ nodeId: "nod_msk1", name: "m1.example.net", skipDns: false });
  });

  it.each(["retired", "agent_too_old", "reality_foreign_target", "hysteria2_site_443", "port_443_unshareable", "relay_tcp_443", "relay_bridge_tcp_443"] as const)("a node that does not fit: %s", async (unfit) => {
    checks({ unfit });
    await checked();
    expect(dialog()!.querySelector("[role=alert]")?.textContent).toBe(w(`why.${unfit}`));
    expect(button(w("turnOn"), dialog())).toBeUndefined();
  });

  it("a taken name is said under the name, a reason without words never as its code", async () => {
    checks({ unfit: "name_taken" });
    await checked();
    expect(dialog()!.querySelector("[role=alert]")?.textContent).toBe(en["err.sub_mirror_name_taken"]);
    expect(dialog()!.querySelector<HTMLInputElement>("input.mono")?.getAttribute("aria-invalid")).toBe("true");
    checks({ unfit: "brand_new_code" });
    await press("check");
    expect(dialog()!.querySelector("[role=alert]")?.textContent).toBe(en["err.sub_mirror_node_unfit"]);
    expect(said()).not.toContain("brand_new_code");
  });

  it.each<[string, Code, string]>([
    ["sub_mirror_node_unfit: reason=relay_tcp_443", Code.FailedPrecondition, w("why.relay_tcp_443")],
    ["sub_mirror_node_unfit: reason=name_taken", Code.FailedPrecondition, en["err.sub_mirror_name_taken"]],
    ["sub_mirror_node_unfit: reason=brand_new_code", Code.FailedPrecondition, en["err.sub_mirror_node_unfit"]],
    ["sub_mirror_dns_mismatch: expected=203.0.113.20&found=203.0.113.99", Code.FailedPrecondition, "The name still points to 203.0.113.99, it should be 203.0.113.20"],
    ["sub_mirror_dns_mismatch: expected=203.0.113.20&found=", Code.FailedPrecondition, w("dnsNone", { address: "203.0.113.20" })],
    ["sub_mirror_limit: max=8", Code.FailedPrecondition, en["err.sub_mirror_limit"].replace("{max}", "8")],
    ["sub_mirror_name_invalid", Code.InvalidArgument, en["err.sub_mirror_name_invalid"]],
    ["sub_mirror_name_taken", Code.AlreadyExists, en["err.sub_mirror_name_taken"]],
    ["sub_mirror_no_public_address", Code.FailedPrecondition, en["err.sub_mirror_no_public_address"]],
  ])("a refusal of the save in words: %s", async (message, code, words) => {
    subMirror.setSubscriptionMirror.mockRejectedValue(new ConnectError(message, code));
    await checked();
    await press("turnOn");
    expect(said()).toContain(words);
    expect(said()).not.toMatch(/sub_mirror_|brand_new_code/);
  });
});

describe("an answer that was lost", () => {
  it.each<[string, () => void, string | null]>([
    ["the change is not in the list", () => list(), w("saveFailed")],
    ["the list does not load either", () => subMirror.listSubscriptionMirrors.mockRejectedValue(lost), w("saveUnknown")],
    ["the change is there", () => list(mirror("msk1", null, { name: "m1.example.net" })), null],
  ])("turning on: %s", async (_what, then, words) => {
    subMirror.setSubscriptionMirror.mockRejectedValue(lost);
    await checked();
    then();
    await press("turnOn");
    if (!words) return expect(dialog()).toBeNull();
    expect(dialog()!.querySelector("[role=alert]")?.textContent).toBe(words);
    expect(button(en["sx.err.retry"], dialog())).toBeTruthy();
  });

  it("closes when the list shows later that the mirror was made, and offers no other node instead", async () => {
    subMirror.setSubscriptionMirror.mockRejectedValue(lost);
    await checked();
    await press("turnOn");
    expect(said()).toContain(w("saveFailed"));
    list(mirror("msk1", null, { name: "m1.example.net" }));
    await poll();
    expect(dialog()).toBeNull();
    expect(row().textContent).toContain("m1.example.net");
  });

  it("brings the failure into view: on a phone the buttons would hide it", async () => {
    const seen: (string | null)[] = [];
    HTMLElement.prototype.scrollIntoView = function (this: HTMLElement) {
      seen.push(this.textContent);
    };
    subMirror.setSubscriptionMirror.mockRejectedValue(lost);
    await checked();
    await press("turnOn");
    expect(seen).toContain(w("saveFailed"));
  });

  it.each<[string, () => void, string | null]>([
    ["the old name is still there", () => {}, w("saveFailed")],
    ["the list does not load either", () => subMirror.listSubscriptionMirrors.mockRejectedValue(lost), w("saveUnknown")],
    ["the new name is there", () => list(mirror("de1", null, { name: "m2.example.net" })), null],
  ])("another name: %s", async (_what, then, words) => {
    subMirror.setSubscriptionMirror.mockRejectedValue(lost);
    list(mirror("de1"));
    await mount();
    await menu("rename");
    await type("m2.example.net");
    await press("check");
    then();
    await press("rename");
    if (!words) return expect(dialog()).toBeNull();
    expect(dialog()!.querySelector("[role=alert]")?.textContent).toBe(words);
  });

  it.each<[string, () => void, string | null]>([
    ["the mirror is still there", () => {}, w("saveFailed")],
    ["the list does not load either", () => subMirror.listSubscriptionMirrors.mockRejectedValue(lost), w("saveUnknown")],
    ["the mirror is gone", () => list(), null],
  ])("turning off: %s", async (_what, then, words) => {
    subMirror.removeSubscriptionMirror.mockRejectedValue(lost);
    list(mirror("de1"));
    await mount();
    await menu("turnOff");
    then();
    await press("turnOff");
    if (!words) return expect(dialog()).toBeNull();
    expect(dialog()!.querySelector("[role=alert]")?.textContent).toBe(words);
  });
});

describe("another name", () => {
  it("has a title, warnings and a button of its own", async () => {
    checks({ strangersSeeMirror: true });
    list(mirror("de1"));
    await mount();
    await menu("rename");
    expect(said()).toContain(w("renameTitle"));
    expect(said()).not.toContain(w("nodeHint"));
    expect((button(w("check"), dialog()) as HTMLButtonElement).disabled).toBe(true); // the same name
    await type("m2.example.net");
    await press("check");
    expect(said()).toContain(w("beforeRename"));
    expect(said()).not.toContain(w("before"));
    expect([...dialog()!.querySelectorAll(".mr-q li")].map((li) => li.textContent)).toEqual([w("warn.oldLinks"), w("warn.reads"), w("warn.strangers")]);
    await press("rename");
    expect(stepUp.beforeCall).toHaveBeenCalledWith("Change the mirror’s name to m2.example.net");
    expect(subMirror.setSubscriptionMirror).toHaveBeenCalledWith({ nodeId: "nod_de1", name: "m2.example.net", skipDns: false });
  });

  it("stays open when the old name is typed again after a check", async () => {
    checks({ dnsMatches: false, dnsFound: [] });
    list(mirror("de1"));
    await mount();
    await menu("rename");
    await type("de12.example.net");
    await press("check");
    await type("de1.example.net");
    await settle();
    expect(said()).toContain(w("renameTitle"));
    await type("not a name");
    await press("check");
    await type("de1.example.net");
    await settle();
    expect(said()).toContain(w("renameTitle"));
  });

  it("goes past DNS by 'Change anyway'", async () => {
    checks({ dnsMatches: false, dnsFound: [] });
    list(mirror("de1"));
    await mount();
    await menu("rename");
    await type("m2.example.net");
    await press("check");
    await press("renameAnyway");
    expect(subMirror.setSubscriptionMirror).not.toHaveBeenCalled();
    await press("rename");
    expect(subMirror.setSubscriptionMirror).toHaveBeenCalledWith({ nodeId: "nod_de1", name: "m2.example.net", skipDns: true });
  });
});

describe("turning off", () => {
  it("says what stops, asks who is there, and tells it is done", async () => {
    list(mirror("de1"));
    await mount();
    await menu("turnOff");
    expect(said()).toContain("Turn off the mirror de1.example.net?");
    expect(said()).toContain(w("off.body"));
    expect(said()).toContain(w("off.port"));
    expect(said()).not.toContain(w("off.offline"));
    list();
    await press("turnOff");
    expect(stepUp.beforeCall).toHaveBeenCalledWith("Turn off the mirror de1.example.net");
    expect(subMirror.removeSubscriptionMirror).toHaveBeenCalledWith({ nodeId: "nod_de1" });
    expect(dialog()).toBeNull();
    expect(document.body.textContent).toContain(w("off.done"));
    expect(document.activeElement?.textContent).toBe(w("title"));
  });

  it("a slow answer does not close the window that was opened meanwhile", async () => {
    const answer = later(subMirror.removeSubscriptionMirror);
    list(mirror("de1"));
    await mount();
    await menu("turnOff");
    await press("turnOff");
    list();
    await poll();
    await click(button(w("add"), card()));
    await answer({});
    expect(said()).toContain(w("new"));
  });

  it("a node out of touch keeps the mirror answering, and a closed step-up changes nothing", async () => {
    stepUp.beforeCall.mockRejectedValue(new StepUpCancelled());
    list(mirror("de1", {}, { nodeOnline: false }));
    await mount();
    await menu("turnOff");
    expect(said()).toContain(w("off.offline"));
    await press("turnOff");
    expect(subMirror.removeSubscriptionMirror).not.toHaveBeenCalled();
    expect(dialog()!.querySelector("[role=alert]")).toBeNull();
  });
});
