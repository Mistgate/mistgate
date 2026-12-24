import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { DnsServerKind, ListDnsPresetsResponseSchema, UpdateDnsPresetResponseSchema } from "@/gen/mistgate/admin/v1/dns_pb";
import { GetResolverFleetResponseSchema, NodeResolverState as S } from "@/gen/mistgate/admin/v1/node_pb";
import { GetSubscriptionSettingsResponseSchema, UpdateSubscriptionSettingsResponseSchema } from "@/gen/mistgate/admin/v1/subscription_pb";
import { fill, langs, setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { meQuery } from "@/lib/session";
import { nodePresetScenes } from "@/screens/dev-kit-node-preset";
import { sceneOf, SceneScreen } from "@/screens/dev-kit-subs-page";
import { DnsTab } from "@/screens/subscriptions/dns";

// DNS → Presets with the preset that hands out the node's own resolver: the card, the row, the question before it goes to everyone, and its
// editor. The panel is the variables below; the default moves only by UpdateSubscriptionSettings, as in the real one.

const api = vi.hoisted(() => ({ fleet: vi.fn(), list: vi.fn(), update: vi.fn(), settings: vi.fn(), save: vi.fn() }));
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  nodes: { getResolverFleet: (...a: unknown[]) => api.fleet(...a) },
  dns: { listDnsPresets: (...a: unknown[]) => api.list(...a), updateDnsPreset: (...a: unknown[]) => api.update(...a) },
  subscriptions: { getSubscriptionSettings: (...a: unknown[]) => api.settings(...a), updateSubscriptionSettings: (...a: unknown[]) => api.save(...a) },
}));
vi.mock("@tanstack/react-router", async (orig) => ({
  ...(await orig<object>()),
  useNavigate: () => vi.fn(),
  useSearch: () => ({}),
  useBlocker: () => ({ status: "idle" }),
  Link: ({ children, to, search, className }: { children?: ReactNode; to: string; search?: { tab?: string }; className?: string }) => (
    <a href={to + (search?.tab ? `?tab=${search.tab}` : "")} className={className}>
      {children}
    </a>
  ),
}));

type Node = NonNullable<MessageInitShape<typeof GetResolverFleetResponseSchema>["nodes"]>[number];
const node = (name: string, enabled: boolean, state: S, ready = state === S.OK): Node => ({ nodeId: `nod_${name}`, name, countryCode: "DE", version: "0.1.86", enabled, resolver: { state, ready } });
const fleetOf = (...nodes: Node[]) => create(GetResolverFleetResponseSchema, { nodes });
const de1 = node("de1", true, S.OK);
const nl1 = node("nl1", true, S.OK);
const fi1 = node("fi1", false, S.OFF);
const msk1 = node("msk1", false, S.AGENT_OLD);

const variant = (id: string, ipv4: string) => ({ id, nameRu: "Обычный", nameEn: "Standard", ipv4: [ipv4], plain: true });
const NODE = "dns_builtin_node";
const own = { id: "dns_own", name: "Office", servers: [{ kind: DnsServerKind.PLAIN, address: "203.0.113.9" }] };
const plainPreset = { id: "dns_builtin_quad9", name: "Quad9 only", builtin: true, servers: [{ providerVariant: "quad9/standard" }] };
const nodePreset = {
  id: NODE,
  name: "Резолвер Mistgate",
  description: "Нода сама находит адреса\nThe node finds the addresses itself",
  builtin: true,
  nodeResolver: true,
  servers: [{ providerVariant: "quad9/standard" }, { providerVariant: "cloudflare/standard" }],
};

let presets: MessageInitShape<typeof ListDnsPresetsResponseSchema>["presets"];
let readiness: MessageInitShape<typeof ListDnsPresetsResponseSchema>["resolverReadiness"];
const addresses = { address: "192.0.2.53", blockAddress: "192.0.2.54" };
let def: string;
let root: Root | null = null;
let host: HTMLDivElement | null = null;
let qc: QueryClient;
const drop = () => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
};
beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  presets = [nodePreset, plainPreset, own];
  readiness = undefined;
  def = own.id;
  api.fleet.mockImplementation(async () => fleetOf(de1, nl1, fi1, msk1));
  api.list.mockImplementation(async () =>
    create(ListDnsPresetsResponseSchema, {
      presets: (presets ?? []).map((p) => ({ ...p, isDefault: p.id === def }) as typeof p),
      providers: [
        { id: "quad9", name: "Quad9", variants: [variant("quad9/standard", "9.9.9.9")] },
        { id: "cloudflare", name: "Cloudflare", variants: [variant("cloudflare/standard", "1.1.1.1")] },
      ],
      ...(readiness && { resolverReadiness: readiness }),
    }),
  );
  api.settings.mockImplementation(async () => create(GetSubscriptionSettingsResponseSchema, { settings: { defaultDnsPresetId: def } }));
  api.save.mockImplementation(async (r: { settings: { defaultDnsPresetId: string } }) => {
    def = r.settings.defaultDnsPresetId;
    return create(UpdateSubscriptionSettingsResponseSchema, { settings: { defaultDnsPresetId: def } });
  });
  api.update.mockImplementation(async () => create(UpdateDnsPresetResponseSchema, {}));
});
afterEach(() => {
  drop();
  setLang("en");
  for (const m of Object.values(api)) m.mockReset();
});

const settle = async (n = 12) => {
  for (let i = 0; i < n; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
async function draw(client: QueryClient, what: ReactNode) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={client}>
        <ToastProvider>{what}</ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
async function mount(role = Role.OWNER) {
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(meQuery.queryKey, { admin: { id: "adm_1", role } } as never);
  await draw(qc, <DnsTab />);
}
const text = () => document.body.textContent ?? "";
const card = () => document.querySelector<HTMLElement>(".np-card");
const row = (id: string) => document.querySelector<HTMLElement>(`[data-preset=${id}]`)!;
const dot = (id: string) => row(id).querySelector<HTMLButtonElement>(".dq-def")!;
// a toast is a dialog too, not a modal one
const dialog = () => document.querySelector<HTMLElement>("[role=dialog]:not([aria-modal=false])");
const inside = (box: ParentNode | null, label: string) => [...(box?.querySelectorAll("button") ?? [])].find((b) => b.textContent?.trim() === label);
const press = async (...els: (Element | null | undefined)[]) => {
  await act(async () => {
    for (const el of els) el?.dispatchEvent(new MouseEvent("click", { bubbles: true }));
  });
  await settle();
};
const offer = () => inside(card(), en["sx.dns.mkDef"]);
const confirm = () => inside(dialog(), en["sx.dns.mkDef"]);
const sent = () => api.save.mock.calls.map((c) => (c[0] as { settings: { defaultDnsPresetId: string } }).settings.defaultDnsPresetId);
const warnings = () => [...dialog()!.querySelectorAll(".rsv-warn b")].map((b) => b.textContent);
const links = (box: ParentNode) => [...box.querySelectorAll("a")].map((a) => `${a.textContent} ${a.getAttribute("href")}`);

describe("the card and the row", () => {
  it("offers the preset in the server's words and says which nodes are ready", async () => {
    await mount();
    expect(card()!.querySelector("h2")!.textContent).toBe("Mistgate resolver");
    expect(card()!.textContent).toContain("The node finds the addresses itself");
    expect([...card()!.querySelectorAll("li")].map((l) => [l.querySelector("bdi")!.textContent, l.querySelector("span")!.textContent])).toEqual([
      ["de1", en["np.ready"]],
      ["nl1", en["np.ready"]],
      ["fi1", en["rsv.st.off"]],
      ["msk1", en["rsv.st.old"]],
    ]);
    expect(card()!.textContent).toContain("2 of 4 nodes ready");
    expect(links(card()!)).toEqual(["Turn on /dns?tab=resolver", "Update /updates"]);
  });
  it("a node that is ready but off says both; one just switched on, with no report of it yet, is not offered to be switched on", async () => {
    api.fleet.mockImplementation(async () => fleetOf(node("de1", false, S.OFF, true), node("nl1", true, S.OFF)));
    await mount();
    expect([...card()!.querySelectorAll("li")].map((l) => l.querySelector("span")!.textContent)).toEqual([en["np.readyOff"], en["rsv.st.on"]]);
    expect(links(card()!)).toEqual(["Turn on /dns?tab=resolver"]);
  });
  it("names eight nodes at most, and says when the resolver is on nowhere", async () => {
    api.fleet.mockImplementation(async () => fleetOf(...Array.from({ length: 10 }, (_, i) => node(`de${i}`, false, S.OFF))));
    await mount();
    expect(card()!.querySelectorAll("li bdi")).toHaveLength(8);
    expect(card()!.querySelector("li.more")!.textContent).toBe(fill(en["np.more"], { n: 2 }));
    expect(card()!.textContent).toContain(en["np.s.none"]);
  });
  it("shows in the row who answers and what is in reserve", async () => {
    readiness = addresses;
    await mount();
    expect([...row(NODE).querySelectorAll(".dq-n > b > i")].map((i) => i.textContent)).toEqual([en["np.onNode"], en["subs.dns.builtin"], en["np.new"]]);
    const servers = row(NODE).querySelector(".np-s")!;
    expect(servers.textContent).toContain("The node answers, 192.0.2.53");
    expect(servers.textContent).toContain("2 of 4 nodes ready");
    expect(servers.textContent).toContain("fallback: 9.9.9.9, 1.1.1.1");
    expect(servers.querySelectorAll(".np-pips i.on")).toHaveLength(2);
    expect(row(plainPreset.id).querySelector(".np-s")).toBeNull();
  });
  it("names the address with ad blocking when the preset blocks ads, and the editor follows its switch at once", async () => {
    readiness = addresses;
    presets = [{ ...nodePreset, blockAds: true }, plainPreset, own];
    await mount();
    expect(row(NODE).querySelector(".np-a")!.textContent).toBe("The node answers, 192.0.2.54");
    await press(row(NODE).querySelector(".dq-open"));
    const lead = () => document.querySelector(".np-ea")!.textContent;
    expect(lead()).toBe("192.0.2.54");
    const block = [...document.querySelectorAll<HTMLElement>("[role=switch]")].find((s) => (s.getAttribute("aria-label") ?? document.getElementById(s.getAttribute("aria-labelledby") ?? "")?.textContent) === en["subs.dns.blockAds"]);
    await press(block);
    expect(lead()).toBe("192.0.2.53");
  });
  it("does not call a silent node ready, though it may give its address out", async () => {
    api.fleet.mockImplementation(async () => fleetOf(de1, node("nl1", true, S.DOWN, true)));
    await mount();
    expect([...card()!.querySelectorAll("li")].map((l) => l.textContent)).toEqual([`nl1${en["rsv.st.down"]}`, `de1${en["np.ready"]}`]);
  });
  it("has a filter of its own, and is in no other", async () => {
    await mount();
    const chip = (label: string) => [...document.querySelectorAll('.dq-cat [role="radio"]')].find((b) => b.textContent?.startsWith(label));
    expect(chip(en["np.filter"])!.textContent).toBe(`${en["np.filter"]}1`);
    await press(chip(en["np.filter"]));
    expect([...document.querySelectorAll("[data-preset]")].map((r) => r.getAttribute("data-preset"))).toEqual([NODE]);
  });
  it("keeps only the nodes once the preset is everyone's", async () => {
    def = NODE;
    await mount();
    expect(card()!.querySelector("h2")).toBeNull();
    expect(offer()).toBeUndefined();
    expect(card()!.textContent).toContain("2 of 4 nodes ready");
    // the default says in words what the preset is: its servers are only the fallback
    expect(document.querySelector(".dq-now em")!.textContent).toBe("The node finds the addresses itself");
    drop();
    api.fleet.mockImplementation(async () => {
      throw new ConnectError("x", Code.Unimplemented);
    });
    await mount();
    expect(card()).toBeNull(); // nothing to offer and nothing known of the nodes: no empty card
  });
  it("is not there, and asks for no nodes, where the panel has no such preset", async () => {
    presets = [plainPreset, own];
    await mount();
    expect(card()).toBeNull();
    expect(api.fleet).not.toHaveBeenCalled();
  });
  it("lives with a panel that tells nothing of the nodes, and with one that only counts them", async () => {
    api.fleet.mockImplementation(async () => {
      throw new ConnectError("x", Code.Unimplemented);
    });
    await mount();
    expect(offer()).toBeDefined();
    expect(card()!.querySelector(".np-r")).toBeNull();
    drop();
    readiness = { nodesTotal: 4, nodesReady: 3, nodesOn: 1 };
    await mount();
    expect(card()!.textContent).toContain("3 of 4 nodes ready");
    expect(card()!.querySelectorAll("li, a")).toHaveLength(0);
  });
  it("offers nothing to a read-only admin, and a helper does not turn the resolver on", async () => {
    await mount(Role.READONLY);
    expect(offer()).toBeUndefined();
    expect(dot(NODE).disabled).toBe(true);
    drop();
    await mount(Role.HELPER);
    expect(offer()).toBeDefined();
    expect(card()!.querySelectorAll("a")).toHaveLength(0);
  });
});

describe("the question before it goes to everyone", () => {
  it("is asked by the card; only its answer changes the default, and once", async () => {
    await mount();
    act(() => offer()!.focus());
    await press(offer());
    expect(dialog()!.textContent).toContain(fill(en["np.w.title"], { name: "Mistgate resolver" }));
    expect([...dialog()!.querySelectorAll(".np-ch dd")].map((d) => d.textContent)).toEqual(["Office", "the node, with Quad9 and Cloudflare in reserve", "Office", "Quad9 and Cloudflare, except for the AmneziaWG servers"]);
    expect(api.save).not.toHaveBeenCalled();
    await press(confirm(), confirm());
    expect(sent()).toEqual([NODE]);
    expect(dialog()).toBeNull();
    expect(dot(NODE).getAttribute("aria-checked")).toBe("true");
    expect(text()).toContain(fill(en["sx.dns.nowDef"], { name: "Mistgate resolver" }));
    expect(offer()).toBeUndefined();
    // the button that had the focus is gone
    await act(async () => vi.waitFor(() => expect(document.activeElement).toBe(card())));
    await press(inside(document, en["common.undo"]));
    expect(sent()).toEqual([NODE, own.id]);
  });
  it("stays until the save is over, with the default it was asked about", async () => {
    let done = () => {};
    api.save.mockImplementation(() => new Promise((ok) => (done = () => ok(create(UpdateSubscriptionSettingsResponseSchema, { settings: { defaultDnsPresetId: NODE } })))));
    await mount();
    await press(offer());
    await press(confirm());
    def = NODE; // saved already, the lists are read before the answer is here
    await act(async () => void (await qc.refetchQueries({ queryKey: ["dns"] })));
    await settle();
    expect(dialog()!.querySelector(".np-ch dd")!.textContent).toBe("Office");
    await press(dialog()!.querySelector(`[aria-label="${en["common.close"]}"]`));
    expect(dialog()).not.toBeNull();
    await act(async () => done());
    await settle();
    expect(dialog()).toBeNull();
  });
  it("is asked by the dot too, and Cancel changes nothing", async () => {
    await mount();
    await press(dot(NODE));
    expect(dialog()).not.toBeNull();
    await press(inside(dialog(), en["common.cancel"]));
    expect(dialog()).toBeNull();
    expect(api.save).not.toHaveBeenCalled();
    expect(dot(own.id).getAttribute("aria-checked")).toBe("true");
  });
  it("is not asked for another preset, nor by Undo", async () => {
    await mount();
    await press(dot(plainPreset.id));
    expect(dialog()).toBeNull();
    expect(sent()).toEqual([plainPreset.id]);
    drop();
    api.save.mockClear();
    def = NODE;
    await mount();
    await press(dot(own.id)); // away from it, and back
    await press(inside(document, en["common.undo"]));
    expect(dialog()).toBeNull();
    expect(sent()).toEqual([own.id, NODE]);
  });
  it("keeps a refusal inside, and the press can be repeated", async () => {
    api.save.mockRejectedValueOnce(new ConnectError("the panel does not answer", Code.Unavailable));
    await mount();
    await press(offer());
    await press(confirm());
    expect(dialog()!.querySelector("[role=alert]")!.textContent).not.toBe("");
    expect(dot(own.id).getAttribute("aria-checked")).toBe("true");
    await press(confirm());
    expect(dialog()).toBeNull();
    expect(sent()).toEqual([NODE, NODE]);
  });
  it("stays open over a read of the lists, and shows what they say now", async () => {
    await mount();
    await press(offer());
    api.fleet.mockImplementation(async () => fleetOf(de1, nl1));
    await act(async () => {
      await qc.refetchQueries({ queryKey: ["resolver-fleet"] });
      await qc.refetchQueries({ queryKey: ["dns"] });
    });
    await settle();
    expect(warnings()).toEqual([en["np.w.keys"]]);
  });

  const down = (name: string) => node(name, true, S.DOWN, true);
  it.each<[string, Node[], string[]]>([
    ["every node is ready and on", [de1, nl1], []],
    ["the resolver is on nowhere", [node("de1", false, S.OFF), msk1], [en["np.w.none"]]],
    ["an old agent, the resolver off at one", [de1, nl1, fi1, msk1], ["The agent is outdated on msk1", "The resolver is off on fi1"]],
    ["an old agent that is on does not also wait for a report", [de1, node("nl1", true, S.AGENT_OLD)], ["The agent is outdated on nl1"]],
    ["trouble comes first", [msk1, node("nl1", true, S.DEGRADED, true), down("fi1"), de1], ["fi1 does not answer", fill(en["rsv.h.awg"], { names: "nl1" }), "The agent is outdated on msk1"]],
    ["trouble in AmneziaWG alone", [de1, node("nl1", true, S.DEGRADED, true)], [fill(en["rsv.h.awg"], { names: "nl1" })]],
    ["switched on, no report yet", [de1, node("nl1", true, S.UNKNOWN)], ["No fresh report from nl1"]],
    ["many names", ["a1", "a2", "a3", "a4", "a5"].map(down), ["a1, a2, a3 and 2 more do not answer"]],
  ])("warns: %s", async (_name, nodes, said) => {
    api.fleet.mockImplementation(async () => fleetOf(...nodes));
    await mount();
    await press(dot(NODE));
    expect(warnings()).toEqual([...said, en["np.w.keys"]]);
    expect(dialog()!.textContent).toContain(en["np.w.singbox"]);
    expect(dialog()!.textContent!.includes(en["np.w.keysLater"])).toBe(nodes.some((n) => !n.enabled || !n.resolver?.ready || n.resolver.state === S.DEGRADED));
    expect(dialog()!.querySelectorAll(".rsv-warn.bad")).toHaveLength(said.filter((s) => /do(es)? not answer|only in some/.test(s)).length);
    expect(confirm()!.disabled).toBe(false);
  });
  it("warns by the counts where the nodes are not listed", async () => {
    api.fleet.mockImplementation(async () => {
      throw new ConnectError("x", Code.Unimplemented);
    });
    await mount();
    await press(offer());
    expect(warnings()).toEqual([en["np.w.keys"]]); // not even the counts: nothing is claimed of the nodes
    expect(dialog()!.textContent).toContain(en["np.w.keysLater"]);
    drop();
    // either count is enough: all ready but not on, all on but not ready
    for (const [nodesReady, nodesOn] of [[4, 1], [3, 4]] as const) {
      readiness = { nodesTotal: 4, nodesReady, nodesOn };
      await mount();
      await press(offer());
      expect(warnings()).toEqual([`Ready: ${nodesReady} of 4. The resolver is on at ${nodesOn}`, en["np.w.keys"]]);
      expect(dialog()!.textContent).toContain(en["np.w.keysLater"]);
      expect(dialog()!.querySelectorAll("a")).toHaveLength(0);
      drop();
    }
  });
});

describe("the editor", () => {
  it("says the servers are the fallback, sends them as they were and no address of the node, and has no delete", async () => {
    readiness = addresses;
    await mount();
    await press(row(NODE).querySelector(".dq-open"));
    expect(text()).toContain("The panel fills in its address, 192.0.2.53");
    expect(inside(document, en["subs.dns.delete"])).toBeUndefined();
    const desc = document.querySelector<HTMLTextAreaElement>("#dns-desc")!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(desc, "Ours");
      desc.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await press(inside(document, en["subs.dns.save"]));
    const req = api.update.mock.calls[0]![0] as { id: string; servers: { address?: string; providerVariant?: string }[] };
    expect(req).toMatchObject({ id: NODE, name: nodePreset.name, description: "Ours" });
    expect(req.servers.map((s) => [s.providerVariant, s.address ?? ""])).toEqual([["quad9/standard", ""], ["cloudflare/standard", ""]]);
    expect(Object.keys(req)).not.toContain("nodeResolver");
  });
  it("asks before its own Make default as well", async () => {
    await mount();
    await press(row(NODE).querySelector(".dq-open"));
    await press(inside(document, en["subs.dns.setDefault"]));
    expect(dialog()).not.toBeNull();
    expect(api.save).not.toHaveBeenCalled();
    await press(confirm());
    expect(sent()).toEqual([NODE]);
    expect(dialog()).toBeNull();
  });
});

// last: a scene answers the calls itself, over the mocks above
describe("the scenes of the dev kit", () => {
  const drawScene = async (state: string) => {
    const scene = sceneOf(state);
    await draw(scene.qc, <SceneScreen tab={scene.tab} user={scene.user} />);
  };
  it.each(nodePresetScenes.map((s) => s.state))("%s draws", async (state) => {
    await drawScene(state);
    expect(text()).not.toMatch(/undefined|\b(np|rsv|sx\.dns)\.[a-z]+\b/);
    expect(!!card()).toBe(state !== "np-none" && state !== "np-edit");
    expect(!!dialog()).toBe(state.startsWith("np-ask"));
  });
  it("the card and the question draw in every language", async () => {
    for (const lang of langs) {
      setLang(lang);
      await drawScene("np-ask");
      expect(text(), lang).not.toMatch(/undefined|\b(np|rsv|sx\.dns)\.[a-z]+\b/);
      expect(warnings(), lang).toHaveLength(3);
      drop();
    }
  });
});
