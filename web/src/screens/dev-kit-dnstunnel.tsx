import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { AddNodeProvider } from "@/components/add-node";
import { ChatButton } from "@/components/assistant/chat";
import { LangToggle, ThemeToggle } from "@/components/prefs";
import { PageTitle } from "@/components/ui/bits";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { InboundState } from "@/gen/mistgate/admin/v1/common_pb";
import { SubFormat } from "@/gen/mistgate/admin/v1/subscription_pb";
import { useLang } from "@/i18n";
import { profiles as profilesApi } from "@/lib/api";
import { checksQuery } from "@/lib/health";
import { useTheme } from "@/lib/theme";
import { nodePageData } from "@/screens/dev-kit-node-page";
import { seeded as listSeeded } from "@/screens/dev-kit-profiles";
import { seeded as pageSeeded } from "@/screens/dev-kit-profile";
import { checksOf, GROUPS, nid, NODES, NOW, PROTOCOLS, summaries } from "@/screens/dev-kit-profiles-data";
import { seeded as wizardSeeded } from "@/screens/dev-kit-profile-new";
import { Shot } from "@/screens/dev-kit-redesign";
import { applyScene, SceneGuard } from "@/screens/dev-kit-scene";
import { ProfilesTab } from "@/screens/node/profiles";
import { dnsDemo, type DnsRecordsDemo } from "@/screens/profiles/dnstunnel";
import type { DnsRecords } from "@/screens/profiles/dnstunnel-model";
import { ProfilesScreen } from "@/screens/profiles/list";
import { ProfilePage, type PageScene } from "@/screens/profiles/page";
import type { PageData } from "@/screens/profiles/page-types";
import { profileSnapshotQuery } from "@/screens/profiles/profiles-data";
import { setAt, type Settings } from "@/screens/profiles/schema";
import { dnstunnel as dnsSchema } from "@/screens/profiles/schema.fixtures";
import { ProfileNewScreen, type WizardDemo } from "@/screens/profiles/wizard";
import { emptyRun } from "@/screens/profiles/wizard-run";
import { groupsQuery, profileListQuery, protocolsQuery } from "@/screens/users/rpc";
import { ShellLayout } from "./shell";

// Development only. /dev-kit?only=dnstunnel: the DNS tunnel (experimental) wherever the panel shows it, each scene in a frame of its own
// width; each frame is a page of its own, for the screenshot script and the side-by-side with the board (PnNxDns):
//   /dev-kit?only=dnstunnel-page&state=<state>[&lang=en|ru|zh|fa|tr][&theme=light|dark][&role=owner|readonly]
// states: w-task (the wizard's first step, the DNS tunnel chosen) | w-form (its settings, the domain written) | w-empty (no domain yet) |
//   w-ip (an address where a domain goes) | w-panel (the panel's own domain: the server's answer) | w-all (All settings open) | w-done (made: what is next) |
//   settings (the profile page) | settings-moved (another domain typed over a profile that is on nodes) | list (the profile list) | node (a node's Profiles tab) |
//   node-nokey | rec-<records> (the profile's Servers tab, the card of de1 in that state), <records> one of: idle (not set up) | checking | ok (both found) |
//   one (one of two) | none (both there, both wrong) | wait (not spread yet) | taken (another server of the panel) | failed (the lookups failed) |
//   aaaa | unreached | nokey (the node's key has not come) | noip (the node has no IPv4 address) | loading | error.
// Made-up data: the nodes de1 and fi1 of the board, the domain t.example.net, documentation addresses.

const DOMAIN = "t.example.net";
const PID = "prf_dn1";
const LABEL: Record<string, string> = { de1: "k3x9ab", fi1: "q7m2wd" };
const ipOf = (node: string) => NODES.find((n) => n.n === node)?.ip ?? "203.0.113.7";
const iid = (node: string) => `inb_dn1_${node}`;

const settingsJson = JSON.stringify({ base_domain: DOMAIN, egress: "direct", max_sessions: 64, client_resolvers: ["system", "77.88.8.8", "77.88.8.1"] });
const protocol = { id: "dnstunnel", displayName: "DNS tunnel", apps: [], experimental: true, settingsSchemaJson: dnsSchema, defaultSettingsJson: JSON.stringify({ egress: "direct", max_sessions: 64, client_resolvers: ["system", "77.88.8.8", "77.88.8.1"] }) };
const summary = {
  id: PID,
  name: "DNS tunnel",
  protocol: "dnstunnel",
  summary: `DNS · *.${DOMAIN} · UDP/TCP 53`,
  nodeCount: 2,
  userCount: 4,
  warnings: [],
  engines: [],
  version: 1,
  formats: [SubFormat.BASE64_URIS, SubFormat.MIHOMO_YAML, SubFormat.XRAY_JSON, SubFormat.SINGBOX_JSON].map((format) => ({ format, ok: false, note: "unsupported" })),
};
const inbound = (node: string) => ({
  id: iid(node), profileId: PID, profileName: summary.name, protocol: "dnstunnel", nodeId: nid(node), nodeName: node, port: 53, tlsServerName: "", state: InboundState.ACTIVE, lastError: "", certPinSha256: "", certNotAfterUnix: 0,
  egress: "direct", portOverride: 0, tlsServerNameOverride: "", enabled: true, directInSubscriptions: true, cdn: false, engine: { protocol: "dnstunnel", version: "", build: "b996849", kernel: false }, dnsZone: `${LABEL[node] ?? "k3x9ab"}.${DOMAIN}`,
});

// ---- the records of a server, as GetDnsTunnelRecords answers

type Rec = DnsRecords["records"][number];
function records(node: string, over: Partial<DnsRecords> = {}, ns: Partial<Rec> = {}, a: Partial<Rec> = {}): DnsRecords {
  const label = LABEL[node] ?? "k3x9ab";
  const zone = `${label}.${DOMAIN}`;
  const nsName = `ns-${label}.${DOMAIN}`;
  const checked = over.verdict !== undefined && over.verdict !== "unchecked";
  return {
    zone,
    nodeName: node,
    verdict: "unchecked",
    reached: "unchecked",
    checkedUnix: checked ? NOW - 120 : 0,
    publicReported: true,
    records: [
      { type: "NS", name: zone, value: nsName, state: "unchecked", seen: [], takenBy: "", ...ns },
      { type: "A", name: nsName, value: ipOf(node), state: "unchecked", seen: [], takenBy: "", ...a },
    ],
    ...over,
  };
}
const found = { state: "found" };

export const recordStates = ["idle", "checking", "ok", "one", "none", "wait", "taken", "failed", "aaaa", "unreached", "nokey", "noip", "loading", "error"] as const;
export type RecordState = (typeof recordStates)[number];

/** What the card of de1 is in a scene: the answer of a check (or the check running), and what the panel says without one. */
export function recordScene(state: RecordState): { demo?: DnsRecordsDemo; plain?: DnsRecords } {
  switch (state) {
    case "checking":
      return { demo: { checking: true } };
    case "ok":
      return { demo: { checked: records("de1", { verdict: "ok", reached: "yes" }, found, found) } };
    case "one":
      return { demo: { checked: records("de1", { verdict: "wrong_a" }, found, { state: "other_value", seen: ["198.51.100.20"] }) } };
    case "none":
      return { demo: { checked: records("de1", { verdict: "wrong_ns" }, { state: "other_value", seen: ["ns1.registrar.example", "ns2.registrar.example"] }, { state: "missing" }) } };
    case "wait":
      return { demo: { checked: records("de1", { verdict: "no_ns" }, { state: "missing" }, { state: "missing" }) } };
    case "taken":
      return { demo: { checked: records("de1", { verdict: "taken" }, { state: "taken", takenBy: "fi1" }, found) } };
    case "failed":
      return { demo: { checked: records("de1", { verdict: "lookup_failed" }, { state: "lookup_failed" }, { state: "lookup_failed" }) } };
    case "aaaa":
      return { demo: { checked: records("de1", { verdict: "has_aaaa" }, found, found) } };
    case "unreached":
      return { demo: { checked: records("de1", { verdict: "not_reached", reached: "no" }, found, found) } };
    case "nokey":
      return { plain: records("de1", { publicReported: false }) };
    case "noip":
      return { plain: records("de1", {}, {}, { value: "" }) };
    default:
      return {};
  }
}

const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));
const never = () => new Promise<never>(() => {});

/** The panel's calls the DNS tunnel adds to a scene (the scene is its own page, so patching the shared client is safe). */
function fakeCalls(rec: RecordState | "") {
  const p = profilesApi as unknown as Record<string, unknown>;
  const before = p.previewProfile as ((r: { protocol: string; settingsJson: string }) => Promise<unknown>) | undefined;
  p.previewProfile = async (r: { protocol: string; settingsJson: string }) => {
    if (r.protocol !== "dnstunnel") return before?.(r);
    const s = JSON.parse(r.settingsJson) as { base_domain?: string };
    const base = (s.base_domain ?? "").toLowerCase();
    // the panel of the scenes lives at panel.example.com: its own domain, and the one above it, are refused by the server
    const errors = base === "example.com" || base === "panel.example.com" ? [{ pointer: "/base_domain", code: "panel_domain", message: "the panel's own domain must not hold the zones of the nodes: use a domain of its own", params: {} }] : !base ? [{ pointer: "/base_domain", code: "required", message: "a domain is required", params: {} }] : [];
    return {
      errors,
      warnings: [],
      clientPreview: errors.length ? "" : JSON.stringify({ v: 1, domain: `k3x9ab.${base}`, key: "••••", server_public_key: "••••", udp: false }),
      clientLabel: "Mistgate app · path settings",
      formats: summary.formats,
      obfuscationScore: undefined,
    };
  };
  const scene = rec ? recordScene(rec) : {};
  p.getDnsTunnelRecords = async (r: { inboundId: string; check: boolean }) => {
    const node = r.inboundId.replace("inb_dn1_", "");
    const mine = node === "de1";
    if (mine && rec === "loading") return never();
    if (mine && rec === "error") throw new Error("unavailable");
    if (!r.check) return (mine && scene.plain) || records(node);
    // a click on "Check" in a scene: the lookups take a moment, then both records are there
    await wait(1400);
    return records(node, { verdict: "ok", reached: "yes", checkedUnix: Math.floor(Date.now() / 1000) }, found, found);
  };
  dnsDemo.current = (inboundId) => (inboundId === iid("de1") ? scene.demo : undefined);
}

// ---- the scenes

const typed = (domain: string) => (s: Settings) => setAt(s, ["base_domain"], domain);
const run = () => {
  const nodes = ["de1", "fi1"].map((n) => ({ id: nid(n), name: n }));
  return { ...emptyRun(nodes, ["friends"]), profile: { phase: "ok" as const, text: "", id: "prf_new" }, groups: { phase: "ok" as const, names: ["friends"], text: "" }, nodes: nodes.map((n) => ({ ...n, phase: "ok" as const, text: "", fix: {}, mend: "" as const, since: 0 })) };
};
/** What a wizard scene starts the wizard with (exported for its smoke test). */
export const wizardDemo: Record<string, WizardDemo> = {
  "w-task": { task: "dns" },
  "w-form": { step: 2, task: "dns", settings: typed(DOMAIN) },
  "w-empty": { step: 2, task: "dns" },
  "w-ip": { step: 2, task: "dns", settings: typed("203.0.113.7") },
  "w-panel": { step: 2, task: "dns", settings: typed("example.com") },
  "w-all": { step: 2, task: "dns", all: true, settings: typed(DOMAIN) },
  "w-done": { step: 5, task: "dns", name: "DNS tunnel", run: run() },
};

/** The profile a scene of the page shows, as the panel answers GetProfile for it. */
export function pageData(): PageData {
  return { profile: summary as never, info: protocol as never, inbounds: ["de1", "fi1"].map(inbound) as never, initial: { name: summary.name, settingsJson } };
}

const roleOf = (s: string | null) => (s === "helper" ? Role.HELPER : s === "readonly" ? Role.READONLY : Role.OWNER);
const recOf = (state: string): RecordState | "" => (state.startsWith("rec-") && (recordStates as readonly string[]).includes(state.slice(4)) ? (state.slice(4) as RecordState) : state === "node-nokey" ? "nokey" : "");

/** The DNS tunnel's profile among the board's ten: the list, the protocols, the groups and the checks know it. */
function withProfile(c: QueryClient) {
  const checks = checksOf();
  // the check of a working server of the board (Main · WARP on de1), under the DNS tunnel's own servers
  const like = checks.columns.findIndex((col) => col.profileId === "prf_hy2");
  c.setQueryData(checksQuery("").queryKey, {
    ...checks,
    columns: [...checks.columns, { profileId: PID, profileName: summary.name, protocol: "dnstunnel" }],
    rows: checks.rows.map((row) => {
      const node = row.nodeName;
      const mine = node === "de1" || node === "fi1";
      return { ...row, cells: [...row.cells, mine ? { ...checks.rows.find((r) => r.nodeName === "de1")!.cells[like]!, inboundId: iid(node) } : { deployed: false, inboundId: "", failStreak: 0, history: [] }] };
    }),
  } as never);
  c.setQueryData(protocolsQuery.queryKey, [...PROTOCOLS, protocol] as never);
  c.setQueryData(groupsQuery.queryKey, GROUPS.map((g) => (g.id === "grp_friends" ? { ...g, profileIds: [...g.profileIds, PID] } : g)) as never);
  c.setQueryData(profileListQuery.queryKey, [...summaries(), summary] as never);
  c.setQueryData(profileSnapshotQuery.queryKey, { profiles: [...summaries(), summary], savedProfileOrder: [] } as never);
}

export type Made = { qc: QueryClient; kind: "wizard" | "page" | "list" | "node"; scene?: PageScene; node?: unknown };

/** The private query cache and the screen of a scene (exported for its smoke test). */
export function sceneOf(state: string, role: Role): Made {
  if (state.startsWith("w-")) {
    const qc = wizardSeeded("s2-fast", role);
    fakeCalls("");
    qc.setQueryData(protocolsQuery.queryKey, [...((qc.getQueryData(protocolsQuery.queryKey) as unknown[] | undefined) ?? []), protocol] as never);
    return { qc, kind: "wizard" };
  }
  if (state === "list") {
    const qc = listSeeded("list", role);
    fakeCalls("");
    withProfile(qc);
    (profilesApi as unknown as Record<string, unknown>).listProfiles = () => Promise.resolve(qc.getQueryData(profileSnapshotQuery.queryKey));
    return { qc, kind: "list" };
  }
  if (state.startsWith("node")) {
    const made = nodePageData(role === Role.READONLY ? "viewer" : "calm");
    fakeCalls(recOf(state));
    const data = made.data as unknown as { inbounds: unknown[] };
    data.inbounds = [data.inbounds[0], { ...inbound("de1"), profileId: PID }];
    return { qc: made.qc, kind: "node", node: made.data };
  }
  const qc = pageSeeded("hy1.settings", role);
  const rec = recOf(state);
  fakeCalls(rec);
  withProfile(qc);
  const scene: PageScene = rec ? { tab: "servers" } : state === "settings-moved" ? { tab: "settings", seed: { settings: typed("dns.example.org") } } : { tab: "settings" };
  return { qc, kind: "page", scene };
}

/** The screen of a scene, on what `sceneOf` made for it (exported for its smoke test). */
export function SceneScreen({ made, state }: { made: Made; state: string }) {
  if (made.kind === "wizard") return <ProfileNewScreen demo={wizardDemo[state] ?? wizardDemo["w-form"]} />;
  if (made.kind === "page") return <ProfilePage data={pageData()} scene={made.scene} />;
  if (made.kind === "list") return <ProfilesScreen />;
  return <ProfilesTab data={made.node as never} />;
}

/** One whole page of the scene: the screen in the real shell, at the window's own width. */
export function DnsTunnelScenePage() {
  const params = new URLSearchParams(location.search);
  const state = params.get("state") ?? "w-form";
  const [made] = useState(() => {
    applyScene(params);
    return sceneOf(state, roleOf(params.get("role")));
  });
  return (
    <QueryClientProvider client={made.qc}>
      <ToastProvider>
        <AddNodeProvider>
          <SceneGuard>
            <ShellLayout current={made.kind === "node" ? "nodes" : "profiles"} fab={<ChatButton onClick={() => {}} running={false} unread={0} />}>
              <SceneScreen made={made} state={state} />
            </ShellLayout>
          </SceneGuard>
        </AddNodeProvider>
      </ToastProvider>
    </QueryClientProvider>
  );
}

export type Frame = { id: string; state: string; title: string; w: number; h: number; params?: string };
const recTitle: Record<RecordState, string> = {
  idle: "not set up yet: the two records to add, and Check",
  checking: "the check is running",
  ok: "both records found, the node answers for its zone",
  one: "one of two: the A record has another address",
  none: "none of two: the zone is delegated elsewhere, the name has no address",
  wait: "nothing visible yet: records take up to an hour to spread",
  taken: "the zone leads to another server of the panel",
  failed: "the public DNS did not answer",
  aaaa: "right, but the name also has an AAAA record",
  unreached: "right, but a query did not reach the node",
  nokey: "the node's key has not arrived yet",
  noip: "the node has no IPv4 address",
  loading: "the records are loading",
  error: "the records did not load",
};
export const frames: Frame[] = [
  { id: "dns-w-task", state: "w-task", title: "Wizard, step 1: the DNS tunnel's card, chosen", w: 1440, h: 1000 },
  { id: "dns-w-form", state: "w-form", title: "Wizard, step 2: the warning, the domain, who gets it", w: 1440, h: 1200 },
  { id: "dns-w-form-light", state: "w-form", title: "The same on the light theme", w: 1440, h: 1200, params: "&theme=light" },
  { id: "dns-w-form-phone", state: "w-form", title: "The same on a phone, 400 wide", w: 400, h: 2100 },
  { id: "dns-w-form-ru", state: "w-form", title: "The same in Russian", w: 1440, h: 1200, params: "&lang=ru" },
  { id: "dns-w-form-fa", state: "w-form", title: "The same right to left (fa)", w: 1440, h: 1200, params: "&lang=fa" },
  { id: "dns-w-empty", state: "w-empty", title: "Step 2: no domain yet (Next is off)", w: 1440, h: 1200 },
  { id: "dns-w-ip", state: "w-ip", title: "Step 2: an address where a domain goes", w: 1440, h: 1200 },
  { id: "dns-w-panel", state: "w-panel", title: "Step 2: the panel's own domain is refused", w: 1440, h: 1200, params: "&lang=ru" },
  { id: "dns-w-all", state: "w-all", title: "Step 2: All settings open (the exit, the sessions, the resolvers)", w: 1440, h: 1700 },
  { id: "dns-w-done", state: "w-done", title: "Step 5: made; what is next names the records", w: 1440, h: 800 },
  { id: "dns-settings", state: "settings", title: "The profile page: the warning over the form, who gets it on the right", w: 1440, h: 1500 },
  { id: "dns-settings-phone", state: "settings", title: "The profile page on a phone", w: 400, h: 2800 },
  { id: "dns-settings-moved", state: "settings-moved", title: "Another domain typed: new zones, new records", w: 1440, h: 1500 },
  ...recordStates.map((r) => ({ id: `dns-rec-${r}`, state: `rec-${r}`, title: `Servers of the profile, de1: ${recTitle[r]}`, w: 1440, h: 1300 })),
  { id: "dns-rec-ok-light", state: "rec-ok", title: "Both found, light", w: 1440, h: 1300, params: "&theme=light" },
  { id: "dns-rec-one-phone", state: "rec-one", title: "One of two on a phone, 400 wide", w: 400, h: 2300 },
  { id: "dns-rec-idle-phone-light", state: "rec-idle", title: "Not set up, a phone, light", w: 400, h: 2300, params: "&theme=light" },
  { id: "dns-rec-one-fa", state: "rec-one", title: "One of two, right to left (fa): names and values stay left to right", w: 1440, h: 1300, params: "&lang=fa" },
  { id: "dns-rec-wait-zh", state: "rec-wait", title: "Not spread yet, in Chinese", w: 1440, h: 1300, params: "&lang=zh" },
  { id: "dns-rec-ok-readonly", state: "rec-ok", title: "An observer reads the records and may check them", w: 1440, h: 1300, params: "&role=readonly" },
  { id: "dns-list", state: "list", title: "The profile list: the row is marked at once", w: 1440, h: 1000 },
  { id: "dns-list-900", state: "list", title: "A 900 window: one small tag", w: 900, h: 1000 },
  { id: "dns-list-phone", state: "list", title: "The list on a phone: one small tag", w: 400, h: 1900 },
  { id: "dns-node", state: "node", title: "A node's Profiles tab: the server's row, its zone, who gets it, its records", w: 1440, h: 1100 },
  { id: "dns-node-nokey", state: "node-nokey", title: "The same while the node's key is awaited", w: 1440, h: 1200 },
  { id: "dns-node-phone", state: "node", title: "A node's Profiles tab on a phone", w: 400, h: 1900 },
];

export function DnsTunnelKit() {
  // the frames read the theme and the language when they load: a change at the top reloads them
  const key = `${useTheme()}-${useLang()}`;
  const path = location.pathname;
  return (
    <div className="flex flex-col gap-8">
      <div className="flex items-center gap-3">
        <PageTitle>DNS tunnel</PageTitle>
        <div className="flex-1" />
        <LangToggle />
        <ThemeToggle />
      </div>
      {frames.map((f) => (
        <Shot key={f.id} id={f.id} title={f.title}>
          <div className="max-w-full overflow-x-auto rounded-card border border-line">
            {/* the frame is this same app (a made-up page of it), so a sandbox would only break it */}
            {/* oxlint-disable-next-line react/iframe-missing-sandbox */}
            <iframe key={key} title={f.title} src={`${path}?only=dnstunnel-page&state=${f.state}${f.params ?? ""}`} width={f.w} height={f.h} className="block max-w-none border-0" />
          </div>
        </Shot>
      ))}
    </div>
  );
}
