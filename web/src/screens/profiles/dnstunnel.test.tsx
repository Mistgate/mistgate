import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { dictionaries, fill, langs, setLang, type Lang } from "@/i18n";
import type { Tx } from "@/screens/users/t";
import { DnsRecordsCard, DnsTunnelApps, DnsTunnelTags, protocolLabel, type DnsRecordsDemo } from "./dnstunnel";
import { dnsDomainProblems, isDnsTunnel, prettyPath, recordsVerdict, withDnsDomain, type DnsRecord, type DnsRecords } from "./dnstunnel-model";
import { kindOf, PK } from "./pf-bits";
import { problemText } from "./problem-text";
import { byProtocol } from "./protocol-meta";
import { allFields, parseSchema } from "./schema";
import { dnstunnel } from "./schema.fixtures";
import { taskOfProtocol, tasks } from "./wizard-model";

// The DNS tunnel on the profile screens: the check of its domain as it is typed (the server's own rules and codes), the words of every
// code in the five languages, what a check of a server's two records comes to, and the card that shows them.

const getDnsTunnelRecords = vi.fn();
vi.mock("@/lib/api", async (orig) => ({ ...(await orig<object>()), profiles: { getDnsTunnelRecords: (...a: unknown[]) => getDnsTunnelRecords(...a) } }));

const txOf = (lang: Lang) => {
  const t = ((k: string, v?: Record<string, string | number>) => fill((dictionaries[lang] as Record<string, string>)[k] ?? k, v)) as unknown as Tx;
  t.opt = (k: string, v?: Record<string, string | number>) => (k in dictionaries[lang] ? fill((dictionaries[lang] as Record<string, string>)[k]!, v) : undefined);
  return t;
};

describe("the protocol on the profile screens", () => {
  it("has a mark, a place after the others and a task of its own", () => {
    expect(isDnsTunnel("dnstunnel") && !isDnsTunnel("trusttunnel") && !isDnsTunnel(undefined)).toBe(true);
    expect(kindOf("dnstunnel")).toBe("dn");
    expect(PK.dn.net).toBe("udp");
    expect(["dnstunnel", "hysteria2", "trusttunnel"].sort(byProtocol)).toEqual(["hysteria2", "trusttunnel", "dnstunnel"]);
    expect(taskOfProtocol("dnstunnel")).toBe("dns");
    expect(tasks.find((k) => k.id === "dns")).toMatchObject({ protocol: "dnstunnel", group: "blocked", apps: ["Mistgate"], mark: { tone: "part", key: "wiz.mark.exp" } });
  });

  it.each(langs)("is named in the reader's language in %s, the other protocols by their own names", (lang) => {
    const t = txOf(lang);
    expect(protocolLabel("dnstunnel", "DNS tunnel", t)).toBe(dictionaries[lang]["dnst.name"]);
    expect(protocolLabel("hysteria2", "Hysteria2", t)).toBe("Hysteria2");
    expect(protocolLabel("new", undefined, t)).toBe("new");
  });

  it("draws its form from the plugin's schema: the domain first and critical, the rest folded, the resolvers a list of strings", () => {
    const groups = parseSchema(dnstunnel);
    expect(groups.map((g) => [g.id, g.fields.map((f) => `${f.id}:${f.kind}`)])).toEqual([
      ["basics", ["base_domain:text"]],
      ["advanced", ["egress:choice", "max_sessions:number", "client_resolvers:list"]],
    ]);
    const fields = allFields(groups);
    expect(fields.find((f) => f.id === "base_domain")!.critical).toBe(true);
    // the schema does not say what the array holds: its default does, and its length limit is kept
    expect(fields.find((f) => f.id === "client_resolvers")).toMatchObject({ max: 24, pattern: "" });
    // an array with no such hint stays out of the form
    expect(allFields(parseSchema(JSON.stringify({ type: "object", properties: { a: { type: "array" }, b: { type: "array", default: [] }, c: { type: "array", default: [1, 2] }, d: { type: "array", items: { type: "integer" }, default: ["x"] } } })))).toEqual([]);
  });

  it("shows the app's path settings a field to a line, and leaves any other preview alone", () => {
    expect(prettyPath('{"v":1,"domain":"k3x9ab.t.example.net","udp":false}')).toBe('{\n  "v": 1,\n  "domain": "k3x9ab.t.example.net",\n  "udp": false\n}');
    expect(prettyPath("hysteria2://••••@node.example.org:443/")).toBe("hysteria2://••••@node.example.org:443/");
    expect(prettyPath("")).toBe("");
    expect(prettyPath("42")).toBe("42");
  });
});

describe("the base domain, checked as it is typed by the server's rules", () => {
  const code = (value: unknown, own: string[] = []) => dnsDomainProblems(value, own).map((p) => `${p.pointer} ${p.code}`);

  it("is required, at most 134 characters, and a domain name: not an address, no port, no spaces", () => {
    expect(code("")).toEqual(["/base_domain required"]);
    expect(code("   ")).toEqual(["/base_domain required"]);
    expect(code(undefined)).toEqual(["/base_domain required"]);
    expect(code(`${"a".repeat(63)}.${"b".repeat(63)}.${"c".repeat(6)}`)).toEqual([]); // 134
    expect(code(`${"a".repeat(63)}.${"b".repeat(63)}.${"c".repeat(7)}`)).toEqual(["/base_domain length"]); // 135
    for (const bad of ["203.0.113.7", "t.example.net:53", "example", "t..example.net", ".example.net", "t.example.net.", "-t.example.net", "t-.example.net", "t example.net", " t.example.net", "https://t.example.net", "туннель.example.net", `${"a".repeat(64)}.example.net`]) {
      expect(code(bad), bad).toEqual(["/base_domain invalid"]);
    }
    for (const ok of ["t.example.net", "T.Example.NET", "a-b.example.co.uk", "1.2.3.example", "999.1.1.1"]) expect(code(ok), ok).toEqual([]);
  });

  it("is not the panel's own domain, nor one that holds it (access/dnstunnel_domain.go)", () => {
    const own = ["panel.example.com", "Sub.Example.ORG."];
    expect(code("panel.example.com", own)).toEqual(["/base_domain panel_domain"]);
    expect(code("example.com", own)).toEqual(["/base_domain panel_domain"]);
    expect(code("EXAMPLE.com", own)).toEqual(["/base_domain panel_domain"]);
    expect(code("example.org", own)).toEqual(["/base_domain panel_domain"]);
    // a name under the panel's, a neighbour, and a name that only ends the same way are somebody else's
    expect(code("t.panel.example.com", own)).toEqual([]);
    expect(code("t.example.com", own)).toEqual([]);
    expect(code("ample.com", own)).toEqual([]);
    expect(code("t.example.net", own)).toEqual([]);
    expect(code("t.example.net", ["", "localhost"])).toEqual([]);
  });

  it("goes in front of the server's problems and takes the place of its word about the same field, for this protocol only", () => {
    const server = [
      { pointer: "/base_domain", code: "panel_domain", message: "x" },
      { pointer: "/max_sessions", code: "out_of_range", message: "y" },
    ];
    expect(withDnsDomain("hysteria2", { base_domain: "" }, server, [])).toBe(server);
    expect(withDnsDomain("dnstunnel", { base_domain: "t.example.net" }, server, [])).toBe(server);
    expect(withDnsDomain("dnstunnel", { base_domain: "" }, server, []).map((p) => p.code)).toEqual(["required", "out_of_range"]);
    expect(withDnsDomain("dnstunnel", { base_domain: "example.com" }, [], ["panel.example.com"]).map((p) => p.code)).toEqual(["panel_domain"]);
  });

  // every (pointer, code) of internal/panel/protocols/dnstunnel/dnstunnel.go and access/dnstunnel_domain.go that has words of its own
  const codes: [string, string][] = [["/base_domain", "required"], ["/base_domain", "length"], ["/base_domain", "invalid"], ["/base_domain", "panel_domain"], ["/max_sessions", "out_of_range"], ["/client_resolvers", "length"], ["/client_resolvers/2", "invalid"], ["/client_resolvers/2", "duplicate"]];
  it.each(langs)("has words in %s for every code, the field's own before the general one", (lang) => {
    const t = txOf(lang);
    expect(codes.filter(([pointer, c]) => !problemText(t, "dnstunnel", { pointer, code: c }))).toEqual([]);
    expect(problemText(t, "dnstunnel", { pointer: "/base_domain", code: "invalid" })).toBe(dictionaries[lang]["field.dnstunnel.base_domain.invalid"]);
    expect(problemText(t, "dnstunnel", { pointer: "/client_resolvers/0", code: "invalid" })).toBe(dictionaries[lang]["field.dnstunnel.invalid"]);
    for (const key of ["base_domain", "egress", "max_sessions", "client_resolvers"]) expect(t.opt(`profiles.f.dnstunnel.${key}.title`), key).toBeTruthy();
  });
});

// ---- the records

const rec = (type: string, state: string, over: Partial<DnsRecord> = {}): DnsRecord => ({ type, name: type === "NS" ? "k3x9ab.t.example.net" : "ns-k3x9ab.t.example.net", value: type === "NS" ? "ns-k3x9ab.t.example.net" : "203.0.113.7", state, seen: [], takenBy: "", ...over });
const answer = (verdict: string, ns: string, a: string, over: Partial<DnsRecords> = {}, nsOver: Partial<DnsRecord> = {}, aOver: Partial<DnsRecord> = {}): DnsRecords => ({
  zone: "k3x9ab.t.example.net",
  nodeName: "de1",
  verdict,
  reached: "unchecked",
  checkedUnix: verdict === "unchecked" ? 0 : Math.floor(Date.now() / 1000) - 120,
  publicReported: true,
  records: [rec("NS", ns, nsOver), rec("A", a, aOver)],
  ...over,
});
const plain = () => answer("unchecked", "unchecked", "unchecked");

describe("what a check of the two records comes to (records.go)", () => {
  it.each([
    ["unchecked", "unchecked", "unchecked", "idle"],
    ["ok", "found", "found", "ok"],
    ["no_ns", "missing", "found", "one"],
    ["wrong_ns", "other_value", "found", "one"],
    ["no_a", "found", "missing", "one"],
    ["wrong_a", "found", "other_value", "one"],
    ["no_ns", "missing", "missing", "wait"],
    ["no_ns", "missing", "other_value", "none"],
    ["wrong_ns", "other_value", "missing", "none"],
    ["wrong_ns", "other_value", "other_value", "none"],
    ["taken", "taken", "found", "taken"],
    ["taken", "taken", "missing", "taken"],
    ["lookup_failed", "lookup_failed", "found", "failed"],
    ["lookup_failed", "missing", "lookup_failed", "failed"],
    ["has_aaaa", "found", "found", "aaaa"],
    ["not_reached", "found", "found", "notReached"],
  ])("%s with NS %s and A %s is %s", (verdict, ns, a, want) => {
    expect(recordsVerdict(answer(verdict, ns, a))).toBe(want);
  });

  it("says first that the node has no IPv4 address, whatever the NS record is, but not over a zone that is taken or a lookup that failed", () => {
    const noIp = { value: "" };
    expect(recordsVerdict(answer("unchecked", "unchecked", "unchecked", {}, {}, noIp))).toBe("noIp");
    expect(recordsVerdict(answer("ok", "found", "unchecked", {}, {}, noIp))).toBe("noIp");
    expect(recordsVerdict(answer("no_ns", "missing", "unchecked", {}, {}, noIp))).toBe("noIp");
    expect(recordsVerdict(answer("taken", "taken", "unchecked", {}, {}, noIp))).toBe("taken");
    expect(recordsVerdict(answer("lookup_failed", "lookup_failed", "unchecked", {}, {}, noIp))).toBe("failed");
  });
});

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
const copied = vi.fn();
beforeEach(() => {
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: (s: string) => (copied(s), Promise.resolve()) } });
  getDnsTunnelRecords.mockImplementation((r: { check: boolean }) => Promise.resolve(r.check ? answer("ok", "found", "found", { reached: "yes" }) : plain()));
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  getDnsTunnelRecords.mockReset();
  copied.mockReset();
  setLang("en");
});

const settle = async () => {
  for (let i = 0; i < 6; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
async function mount(props: { nodeName?: string; demo?: DnsRecordsDemo } = {}) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <DnsRecordsCard inboundId="inb_1" {...props} />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
const card = () => document.querySelector<HTMLElement>("[data-dns-records=inb_1]")!;
const rows = () => [...card().querySelectorAll<HTMLElement>(".dt-rec:not(.hd)")];
const foot = () => card().querySelector(".dt-ft")!;
const button = (label: string) => [...document.querySelectorAll<HTMLElement>("button")].find((b) => b.textContent?.trim() === label || b.getAttribute("aria-label") === label);
const click = (el: Element | undefined | null) => act(async () => void el?.dispatchEvent(new MouseEvent("click", { bubbles: true })));

describe("the records card of a server", () => {
  it("shows the two records to add, names and values left to right, each to copy, and what to do with them", async () => {
    await mount({ nodeName: "de1" });
    expect(getDnsTunnelRecords).toHaveBeenCalledWith({ inboundId: "inb_1", check: false }, expect.anything());
    expect(card().querySelector("h3")!.textContent).toBe("DNS records · de1");
    expect(card().dataset.verdict).toBe("idle");
    expect(rows().map((r) => r.querySelector(".dt-tag")!.textContent)).toEqual(["NS", "A"]);
    expect([...card().querySelectorAll("code")].map((c) => [c.textContent, c.getAttribute("dir")])).toEqual([
      ["k3x9ab.t.example.net", "ltr"],
      ["ns-k3x9ab.t.example.net", "ltr"],
      ["ns-k3x9ab.t.example.net", "ltr"],
      ["203.0.113.7", "ltr"],
    ]);
    // nothing was looked up: no state on a row, and no word about the node's key (it has come)
    expect(rows().map((r) => r.querySelector(".dt-st")!.textContent)).toEqual(["", ""]);
    expect(card().querySelector(".dt-key")).toBeNull();
    expect(foot().textContent).toContain("Add them at the domain’s registrar, then press Check");
    await click(button("Copy the value of the A record"));
    expect(copied).toHaveBeenCalledWith("203.0.113.7");
    await click(button("Copy the name of the NS record"));
    expect(copied).toHaveBeenLastCalledWith("k3x9ab.t.example.net");
  });

  it("asks the public DNS on Check: every row says it is being checked, then what was found and when", async () => {
    let done: (r: DnsRecords) => void = () => {};
    getDnsTunnelRecords.mockImplementation((r: { check: boolean }) => (r.check ? new Promise<DnsRecords>((resolve) => (done = resolve)) : Promise.resolve(plain())));
    await mount();
    await click(button("Check"));
    await settle();
    expect(getDnsTunnelRecords).toHaveBeenLastCalledWith({ inboundId: "inb_1", check: true });
    expect(card().dataset.verdict).toBe("checking");
    expect(rows().map((r) => r.querySelector(".dt-st")!.textContent)).toEqual(["checking", "checking"]);
    expect(foot().textContent).toContain("Asking the public DNS servers");
    const busy = button("Checking…")!;
    expect(busy.getAttribute("aria-disabled")).toBe("true");
    await click(busy); // a second click while it runs asks nothing
    expect(getDnsTunnelRecords.mock.calls.filter((c) => (c[0] as { check: boolean }).check)).toHaveLength(1);
    await act(async () => done(answer("ok", "found", "found", { reached: "yes" })));
    await settle();
    expect(card().dataset.verdict).toBe("ok");
    expect(rows().map((r) => r.querySelector(".dt-st")!.textContent)).toEqual(["found", "found"]);
    expect(foot().textContent).toContain("Both found, the node answers for its zone · checked 2 min ago");
    expect(button("Check again")).toBeTruthy();
  });

  it("says that the check did not run, and keeps the records on screen", async () => {
    getDnsTunnelRecords.mockImplementation((r: { check: boolean }) => (r.check ? Promise.reject(new Error("unavailable")) : Promise.resolve(plain())));
    await mount();
    await click(button("Check"));
    await settle();
    expect(foot().querySelector("[role=alert]")!.textContent).toContain("The check did not run:");
    expect(rows()).toHaveLength(2);
    expect(button("Check")).toBeTruthy();
  });

  const cases: [string, DnsRecords, string, string[]][] = [
    ["one", answer("wrong_a", "found", "other_value", {}, {}, { seen: ["198.51.100.20"] }), "Found 1 of 2. Fix the other one and check again", ["found", "another value"]],
    ["none", answer("wrong_ns", "other_value", "missing", {}, { seen: ["ns1.registrar.example"] }), "Found 0 of 2. Fix the records and check again", ["another value", "not found"]],
    ["wait", answer("no_ns", "missing", "missing"), "Not visible yet. Records can take up to an hour to spread: check later", ["not found", "not found"]],
    ["taken", answer("taken", "taken", "found", {}, { takenBy: "fi1" }), "This zone already leads to another server of the panel, on fi1. Fix the NS record so that it points to this server", ["taken", "found"]],
    ["failed", answer("lookup_failed", "lookup_failed", "lookup_failed"), "The public DNS servers did not answer, so nothing is known. Try again in a minute", ["no answer", "no answer"]],
    ["aaaa", answer("has_aaaa", "found", "found"), "The records are right, but the server name also has an IPv6 (AAAA) record. The node does not answer over IPv6: remove it", ["found", "found"]],
    ["notReached", answer("not_reached", "found", "found", { reached: "no" }), "The records are right, but a test query did not reach this node.", ["found", "found"]],
    ["ok", answer("ok", "found", "found"), "Both found · checked 2 min ago", ["found", "found"]],
  ];
  it.each(cases)("words the answer of a check: %s", async (verdict, checked, words, states) => {
    await mount({ demo: { checked } });
    expect(card().dataset.verdict).toBe(verdict);
    expect(foot().textContent).toContain(words);
    expect(rows().map((r) => r.querySelector(".dt-st")!.textContent)).toEqual(states);
  });

  it("shows what the DNS holds instead of the value, left to right", async () => {
    await mount({ demo: { checked: answer("wrong_ns", "other_value", "found", {}, { seen: ["ns1.registrar.example", "ns2.registrar.example"] }) } });
    const seen = rows()[0]!.querySelector(".dt-val small")!;
    expect(seen.textContent).toBe("now: ns1.registrar.example, ns2.registrar.example");
    expect(seen.querySelector("bdi")!.getAttribute("dir")).toBe("ltr");
    expect(rows()[1]!.querySelector(".dt-val small")).toBeNull();
  });

  it("drops the answer of a check made for the zone the profile had before its domain changed", async () => {
    getDnsTunnelRecords.mockImplementation(() => Promise.resolve({ ...plain(), zone: "q7m2wd.other.example.org" }));
    await mount({ demo: { checked: answer("ok", "found", "found") } });
    expect(card().dataset.verdict).toBe("idle");
  });

  it("says that the node's key has not arrived until the node reports it, and that the app does not get the server before", async () => {
    getDnsTunnelRecords.mockImplementation(() => Promise.resolve({ ...plain(), publicReported: false }));
    await mount();
    const note = card().querySelector(".dt-key")!;
    expect(note.getAttribute("role")).toBe("status");
    expect(note.textContent).toContain("The node’s key has not arrived yet");
    expect(note.textContent).toContain("The app gets this server only after the node reports its key");
    // the records can be added and checked meanwhile
    expect(rows()).toHaveLength(2);
    expect(button("Check")).toBeTruthy();
  });

  it("says that a node with no IPv4 address has nothing to put into the A record", async () => {
    getDnsTunnelRecords.mockImplementation(() => Promise.resolve(answer("unchecked", "unchecked", "unchecked", {}, {}, { value: "" })));
    await mount();
    expect(card().dataset.verdict).toBe("noIp");
    expect(rows()[1]!.textContent).toContain("the node has no IPv4 address");
    expect(button("Copy the value of the A record")).toBeUndefined();
    expect(button("Copy the name of the A record")).toBeTruthy();
    expect(foot().textContent).toContain("The tunnel does not work over IPv6");
  });

  it("says that the records did not load, and tries again", async () => {
    getDnsTunnelRecords.mockRejectedValueOnce(new Error("unavailable"));
    await mount();
    expect(card().querySelector("[role=alert]")!.textContent).toContain("The records did not load");
    await click(button("Retry"));
    await settle();
    expect(rows()).toHaveLength(2);
  });

  it.each(langs)("has every word of the card in %s", async (lang) => {
    setLang(lang);
    for (const [, checked] of cases) {
      await mount({ nodeName: "de1", demo: { checked } });
      expect(card().textContent).not.toMatch(/dnst\.|\{|undefined/);
      act(() => root?.unmount());
      host?.remove();
    }
    await mount({ demo: { checking: true } });
    expect(card().textContent).not.toMatch(/dnst\.|\{|undefined/);
  });
});

describe("who gets the channel, and its tags", () => {
  async function draw(node: ReactNode) {
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    await act(async () => root!.render(node));
  }

  it("gives it to the Mistgate app alone: Happ, Klick, AmneziaVPN and the links do not get it", async () => {
    await draw(<DnsTunnelApps />);
    expect([...host!.querySelectorAll("li")].map((li) => [li.querySelector("b")!.textContent, li.querySelector(".dt-gs")!.textContent])).toEqual([
      ["Mistgate", "gets it"],
      ["Happ", "not supported"],
      ["Klick", "not supported"],
      ["AmneziaVPN", "not supported"],
    ]);
    expect(host!.textContent).toContain("Windows and macOS");
    expect(host!.textContent).toContain("Links, the Mihomo and sing-box formats and the person’s page never carry it");
  });

  it("is two tags where there is room and one small tag in a table, the whole text in its tooltip", async () => {
    await draw(<DnsTunnelTags />);
    expect([...host!.querySelectorAll(".dt-tag")].map((x) => x.textContent)).toEqual(["experimental", "for getting past whitelists"]);
    act(() => root?.unmount());
    host!.remove();
    await draw(<DnsTunnelTags short />);
    const small = host!.querySelector(".dt-tag")!;
    expect(host!.querySelectorAll(".dt-tag")).toHaveLength(1);
    expect(small.textContent).toBe("exp. · for getting past whitelists");
    expect(small.getAttribute("title")).toBe("experimental · for getting past whitelists");
    act(() => root?.unmount());
    host!.remove();
    // a row of a list: the word, or the small tag when the table is narrow (the style sheet shows one of them)
    await draw(<DnsTunnelTags fold />);
    expect([...host!.querySelectorAll(".dt-tag")].map((x) => x.className)).toEqual(["dt-tag warn dt-full", "dt-tag warn dt-short"]);
  });
});
