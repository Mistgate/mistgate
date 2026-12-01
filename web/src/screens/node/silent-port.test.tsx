import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { fill, pickForm } from "@/i18n";
import { en } from "@/i18n/en";
import { CheckPortsButton, Ports, usePortCheck } from "./ports";
import { SilentAddress } from "./silent-port";

/** The block as the Direct way in shows it: the whole-address card, then the table. */
function Block({ data }: { data: never }) {
  const run = usePortCheck((data as { node: { id: string } }).node.id);
  return (
    <>
      <SilentAddress data={data} action={<CheckPortsButton data={data} run={run} />} />
      <Ports data={data} run={run} />
    </>
  );
}

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, className }: { children?: ReactNode; className?: string }) => <a className={className}>{children}</a>,
}));
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  nodes: { checkPorts: () => Promise.resolve({}), listNodes: () => Promise.resolve({ nodes: [] }) },
  auth: { me: () => Promise.resolve({ admin: { id: "adm_1", role: Role.OWNER } }) },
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

const now = Math.floor(Date.now() / 1000);
// the hour the server went quiet: the start of this hour, so the stamp is a clock of today ("13:00")
const since = Math.floor(new Date().setMinutes(0, 0, 0) / 1000);
const sinceText = /since \d\d:00/;
const inbound = (over: Record<string, unknown>) => ({ id: "inb_v", profileId: "prf_v", profileName: "VLESS · Reality", protocol: "vless", port: 8443, directInSubscriptions: true, ...over });
const hy = inbound({ id: "inb_h", profileId: "prf_h", profileName: "Hysteria2", protocol: "hysteria2", port: 443 });
const finding = (over: Record<string, unknown>) => ({
  inboundId: "inb_v",
  profileName: "VLESS · Reality",
  protocol: "vless",
  port: 8443,
  network: "tcp",
  state: "silent",
  reason: "",
  variant: "",
  sinceUnix: since,
  baselineDevices: 19,
  movedDevices: 7,
  movedPeople: 4,
  stayedDevices: 0,
  confirm: "",
  evidence: [],
  judgedUnix: now,
  ports: [],
  ipv6Entry: false,
  ipv6Verdict: "",
  relayEntries: [],
  networks: [],
  ...over,
});
const data = (silentPorts: unknown[]) =>
  ({
    node: { id: "nod_1", name: "de1", status: NodeStatus.ONLINE },
    inbounds: [hy, inbound({})],
    portChecks: [{ nodeId: "nod_1", port: 443, verdict: "ok", sent: 300, got: 300, checkedUnix: now - 120, badUnix: 0, sender: "fi1", reason: "" }],
    tcpChecks: [{ nodeId: "nod_1", port: 8443, role: "", alpn: false, profile: "", verdict: "ours", reason: "", sender: "", checkedUnix: now - 120 }],
    silentPorts,
  }) as never;

async function mount(d: never) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <Block data={d} />
      </QueryClientProvider>,
    ),
  );
  for (let i = 0; i < 4; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
}
const q = (id: string) => [...document.querySelectorAll(`[data-testid="${id}"]`)];
const text = (el?: Element | null) => el?.textContent ?? "";
const row = (name: string) => q("port-row").find((r) => text(r).startsWith(name));
const moved = (n: number, baseline: number) => fill(pickForm(en["wy.silent.moved"], n, "en"), { n, baseline });
const notJudged = (reason: string) => fill(en["wy.silent.nj"], { why: en[`wy.silent.nj.${reason}` as keyof typeof en] });

describe("nothing found", () => {
  it("draws nothing when the detector has no findings", async () => {
    await mount(data([]));
    for (const id of ["silent-card", "silent-line", "silent-note", "silent-address"]) expect(q(id)).toEqual([]);
    expect(text(row("VLESS"))).toContain(en["ports.tcp.ours"]);
  });
});

describe("a silent server", () => {
  it("says so in the check column and opens into the card with every source", async () => {
    const evidence = [
      { source: "tcp_check", verdict: "open", by: "fi1", atUnix: now - 600, count: 0 },
      { source: "own_probe", verdict: "closed", by: "msk1", atUnix: now - 180, count: 0 },
      { source: "client_report", verdict: "no_answer", by: "", atUnix: now - 300, count: 3 },
      { source: "country_check", verdict: "closed", by: "", atUnix: now - 900, count: 0 },
    ];
    await mount(data([finding({ variant: "nothing_arrives", confirm: "confirmed", evidence })]));
    // the column: the word instead of the panel's own check, and the hour
    expect(text(row("VLESS"))).toContain(en["wy.silent.col.silent"]);
    expect(text(row("VLESS"))).toMatch(sinceText);
    expect(text(row("VLESS"))).not.toContain(en["ports.tcp.ours"]);
    // the other server keeps its check
    expect(text(row("Hysteria2"))).toContain(en["ports.ok"]);
    const [card] = q("silent-card");
    expect(card?.getAttribute("data-state")).toBe("silent");
    expect(text(card)).toContain(moved(7, 19));
    expect(text(card)).toContain(en["wy.silent.sub"]);
    // people, the app, the server, then the checks in the order the panel gives them
    expect([...card!.querySelectorAll('[data-testid="silent-ev"] .wy-gs')].map((e) => text(e))).toEqual(["people", "app", "server", "check fi1", "probe msk1", "check"]);
    const rows = [...card!.querySelectorAll('[data-testid="silent-ev"]')].map((e) => text(e));
    expect(rows[0]).toMatch(sinceText);
    expect(rows[1]).toContain("3 server-check reports: this server does not answer");
    expect(rows[2]).toContain(en["wy.silent.ev.nothing_arrives"] + en["wy.silent.ev.lastHour"]);
    expect(rows[3]).toContain(en["wy.silent.v.open"]);
    expect(rows[4]).toContain(en["wy.silent.v.closed"]);
    expect(rows[5]).toContain(fill(en["wy.silent.ev.country"], { verdict: en["wy.silent.v.closed"] }));
    expect(text(card)).toContain(en["wy.silent.foot"]);
    // the one action is the block's own port check; nothing offers a probe run or a proposal
    expect([...card!.querySelectorAll("button")].map((b) => text(b))).toEqual([en["ports.check"]]);
    expect(q("silent-networks")).toEqual([]);
  });

  it("names the handshakes that do not finish", async () => {
    await mount(data([finding({ variant: "handshakes_fail" })]));
    expect(text(q("silent-card")[0])).toContain(en["wy.silent.ev.handshakes_fail"]);
  });

  it("stays whole with the least data: the title, the people's row, the action", async () => {
    await mount(data([finding({})]));
    const [card] = q("silent-card");
    expect(text(card)).toContain(moved(7, 19));
    expect(card!.querySelectorAll('[data-testid="silent-ev"]')).toHaveLength(1);
    expect(text(card)).toContain(en["wy.silent.ev.people"]);
    expect(text(card)).toContain(en["wy.silent.foot"]);
    expect(card!.querySelector("button")).not.toBeNull();
  });

  it("takes the alert's title when an alert is held with nobody left to count", async () => {
    await mount(data([finding({ reason: "held", movedDevices: 0 })]));
    expect(text(q("silent-card")[0])).toContain(fill(en["health.alert.silent_port.title"], { profile: "VLESS · Reality" }));
  });

  it("lists the networks plainly once the panel counts them", async () => {
    await mount(data([finding({ networks: [{ name: "Operator A", asn: 1, people: 4 }, { name: "Operator B", asn: 2, people: 2 }] })]));
    expect(text(q("silent-networks")[0])).toBe("Operator A 4Operator B 2");
  });

  it("is in doubt when a probe from the people's country sees the port open", async () => {
    await mount(data([finding({ confirm: "refuted", evidence: [{ source: "own_probe", verdict: "open", by: "msk1", atUnix: now - 180, count: 0 }] })]));
    expect(text(row("VLESS"))).toContain(en["wy.silent.col.doubt"]);
    expect(text(row("VLESS"))).toMatch(sinceText);
    const [card] = q("silent-card");
    expect(card?.getAttribute("data-state")).toBe("refuted");
    expect(card?.className).toContain("q");
    expect(text(card)).toContain(en["wy.silent.refuted.title"]);
    expect(text(card)).toContain("7 devices of 19 do not get here");
    expect(text(card)).toContain("probe msk1" + en["wy.silent.v.open"]);
    expect(text(card)).toContain(en["wy.silent.refuted.foot"]);
    expect(text(card)).not.toContain(en["wy.silent.foot"]);
  });
});

describe("a suspect", () => {
  it.each(["partial", "profile_everywhere", "node_quiet"] as const)("gives the reason %s in one neutral line", async (reason) => {
    await mount(data([finding({ state: "suspect", reason })]));
    const [line] = q("silent-line");
    expect(text(line)).toContain(en[`wy.silent.suspect.${reason}`]);
    expect(text(line)).toMatch(sinceText);
    // the row keeps the panel's own check, and no card opens
    expect(text(row("VLESS"))).toContain(en["ports.tcp.ours"]);
    expect(q("silent-card")).toEqual([]);
  });

  it.each(["few_moved", "one_person", "one_hour"])("counts the devices for %s and says no probe checked", async (reason) => {
    await mount(data([finding({ state: "suspect", reason, movedDevices: 2 })]));
    expect(text(q("silent-line")[0])).toMatch(new RegExp(`^${moved(2, 19)} · since \\d\\d:00 · ${en["wy.silent.unprobed"]}$`));
  });
});

describe("a server the detector does not judge", () => {
  it.each(["few_devices", "warming_up", "agent_reconnected", "stats_gap", "agent_old"])("says why under the server: %s", async (reason) => {
    await mount(data([finding({ state: "not_judged", reason, sinceUnix: 0, movedDevices: 0 })]));
    expect(q("silent-line").map((l) => text(l))).toEqual([notJudged(reason)]);
    expect(q("silent-note")).toEqual([]);
    expect(text(row("VLESS"))).toContain(en["ports.tcp.ours"]);
  });

  it("says it once for the block when every server has the same reason", async () => {
    const f = (over: Record<string, unknown>) => finding({ state: "not_judged", reason: "few_devices", sinceUnix: 0, movedDevices: 0, ...over });
    await mount(data([f({}), f({ inboundId: "inb_h", port: 443, network: "udp" })]));
    expect(q("silent-line")).toEqual([]);
    expect(q("silent-note").map((l) => text(l))).toEqual([notJudged("few_devices")]);
  });

  it("keeps a line a server when the reasons differ", async () => {
    const f = (over: Record<string, unknown>) => finding({ state: "not_judged", reason: "few_devices", sinceUnix: 0, movedDevices: 0, ...over });
    await mount(data([f({}), f({ inboundId: "inb_h", port: 443, network: "udp", reason: "warming_up" })]));
    expect(q("silent-line").map((l) => text(l))).toEqual([notJudged("warming_up"), notJudged("few_devices")]);
    expect(q("silent-note")).toEqual([]);
  });

  it("is silent about a reason this build does not know", async () => {
    await mount(data([finding({ state: "not_judged", reason: "something_new" })]));
    expect(q("silent-line")).toEqual([]);
  });
});

describe("the whole address", () => {
  const ports = [finding({ state: "suspect", reason: "node_quiet" }), finding({ inboundId: "inb_h", port: 443, network: "udp", state: "suspect", reason: "node_quiet" })];
  const address = (over: Record<string, unknown>) => finding({ inboundId: "", profileName: "", protocol: "", port: 0, network: "", ports: [443, 8443], ...over });

  it("is one card above the block, with the ports and the ways people may still get in", async () => {
    await mount(data([...ports, address({ ipv6Entry: true, relayEntries: ["msk1", "msk2"] })]));
    const [card] = q("silent-address");
    expect(text(card)).toContain(en["health.alert.silent_port.title.address"]);
    expect(text(card)).toContain(en["wy.silent.addr.sub"]);
    expect(text(card)).toMatch(sinceText);
    expect([...card!.querySelectorAll('li[dir="ltr"]')].map((e) => text(e))).toEqual(["udp/443", "tcp/8443"]);
    expect([...card!.querySelectorAll(".wy-rs li")].map((e) => text(e))).toEqual([en["wy.silent.addr.ipv6"], "2 relays lead to this node through other entry nodes"]);
    expect(text(card)).toContain(en["wy.silent.foot"]);
    expect([...card!.querySelectorAll("button")].map((b) => text(b))).toEqual([en["ports.check"]]);
    // it stands before the table, every row of it is silent, and no row opens a card or a line of its own
    expect(card!.compareDocumentPosition(q("ports")[0]!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    for (const name of ["Hysteria2", "VLESS"]) {
      expect(text(row(name))).toContain(en["wy.silent.col.silent"]);
      expect(text(row(name))).toMatch(sinceText);
    }
    expect(q("silent-card")).toEqual([]);
    expect(q("silent-line")).toEqual([]);
    // no node address anywhere
    expect(text(host)).not.toMatch(/\d+\.\d+\.\d+\.\d+/);
  });

  it("has no hints without an IPv6 entry and relays", async () => {
    await mount(data([...ports, address({})]));
    const [card] = q("silent-address");
    expect(card!.querySelector(".wy-rs")).toBeNull();
    expect(text(card)).toContain(en["wy.silent.foot"]);
  });

  it("counts one relay in the singular", async () => {
    await mount(data([...ports, address({ relayEntries: ["msk1"] })]));
    expect(text(q("silent-address")[0]!.querySelector(".wy-rs"))).toBe("1 relay leads to this node through another entry node");
  });
});
