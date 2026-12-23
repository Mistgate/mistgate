import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { AddNodeProvider } from "@/components/add-node";
import { ChatButton } from "@/components/assistant/chat";
import { LangToggle, ThemeToggle } from "@/components/prefs";
import { PageTitle } from "@/components/ui/bits";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { HappPing, SubFormat } from "@/gen/mistgate/admin/v1/subscription_pb";
import { isLang, setLang, useLang } from "@/i18n";
import { adblockListsQuery } from "@/lib/adblock";
import { accessQuery } from "@/lib/assistant";
import { setEffectsEnabled } from "@/lib/effects";
import { readPref, writePref } from "@/lib/storage";
import { nodesQuery } from "@/lib/queries";
import { resolverFleetQuery } from "@/lib/resolver";
import { meQuery } from "@/lib/session";
import { setTheme, useTheme } from "@/lib/theme";
import { Shot } from "@/screens/dev-kit-redesign";
import { groupsQuery, protocolsQuery } from "@/screens/users/rpc";
import { DnsScreen } from "./dns";
import { setRulesDemo } from "./dns/demo";
import { dnsTabs, type DnsTabId } from "./dns/tabs";
import { SubscriptionsScreen } from "./subscriptions";
import { setDnsDemo } from "./subscriptions/demo-dns";
import { setHxDemo } from "./subscriptions/demo";
import { setSbDemo } from "./subscriptions/demo-sb";
import type { Settings } from "./subscriptions/model";
import { clientsQuery, pickerUsersQuery, settingsQuery } from "./subscriptions/queries";
import { subsTabs, type SubsTab } from "./subscriptions/tabs";
import { demoNodes } from "./dev-kit-decoys-data";
import { blockScenes } from "./dev-kit-dns-block";
import { nodePresetScenes } from "./dev-kit-node-preset";
import { dnsScenes } from "./dev-kit-subs-dns";
import { hxScenes } from "./dev-kit-subs-hx";
import { rtScenes } from "./dev-kit-subs-rt";
import { baseScenes } from "./dev-kit-subs-scenes";
import { ShellLayout } from "./shell";

// Development only. /dev-kit?only=subs-page&state=<state>[&tab=<tab>][&lang=en|ru|zh|fa|tr][&theme=light|dark][&fx=1]: the Subscriptions
// screen of the redesign in the real shell, on made-up data of the board's PnSubs (alice, bob, carol, dave; the groups Семья and
// Друзья; the nodes de1, nl1, fi1, msk1). Every state of the board's switch is a state here; a scene starts the screen on its tab and
// keeps it there (a click on the strip does not leave the page). `state` names a scene (see the three lists), `tab` overrides its tab.
// The scenes of the tabs are in dev-kit-subs-scenes.tsx (apps, rules, versions, texts, page), -hx.tsx (headers, Mihomo templates) and
// -dns.tsx (DNS presets; the one with the node's own resolver in dev-kit-node-preset.tsx), and dev-kit-dns-block.tsx has those of Ad blocking: a scene on a tab of /dns draws that section in the same shell
// (the gallery of both is ?only=pn-dns). The panel's calls are answered here (the scene patches the clients of the services), nothing leaves the page.

/** What a scene is built on: its private query cache and the answers of the panel, which the scene's setup changes. */
export type World = {
  qc: QueryClient;
  role: Role;
  edge: boolean;
  settings: Settings;
  /** The rest of GetSubscriptionSettings besides the settings themselves. */
  extra: { reservedHeaderNames: string[]; samples: { node: string; countryCode: string; profile: string; loadPercent: number }[]; sampleGroup: string; effectiveTitle: string; namesLanguage: string; sharedLinkUsers: number; linkAwgKeys: number };
  /** Seeds one query of the screen. */
  seed: (key: readonly unknown[], data: unknown) => void;
  /** Answers calls of a service client (the generated one the screens use) with the given functions. */
  patch: (client: object, fns: Record<string, (req: never) => unknown>) => void;
};

export type SceneDef = {
  state: string;
  /** The tab it opens; one of /dns draws that section. */
  tab: SubsTab | DnsTabId;
  title: string;
  w?: number;
  h?: number;
  /** Extra URL parameters of the frame (&theme=light, &lang=fa). */
  params?: string;
  /** What the scene changes in the world before the screen draws. */
  setup?: (w: World) => void;
  /** The `user` of the App versions tab (?user=). */
  user?: string;
};

const subsScenes: SceneDef[] = [...baseScenes, ...hxScenes, ...rtScenes];
const dnsPageScenes: SceneDef[] = [...dnsScenes, ...nodePresetScenes, ...blockScenes];
const allScenes: SceneDef[] = [...subsScenes, ...dnsPageScenes];

const clients = [
  { id: "happ", name: "Happ", protocols: ["vless", "hysteria2"], formats: [SubFormat.BASE64_URIS, SubFormat.XRAY_JSON] },
  { id: "mihomo", name: "kl!ck", protocols: ["vless", "hysteria2", "awg"], formats: [SubFormat.MIHOMO_YAML, SubFormat.BASE64_URIS] },
  { id: "clash", name: "Mihomo", protocols: ["vless", "hysteria2"], formats: [SubFormat.MIHOMO_YAML] },
  { id: "singbox", name: "sing-box", protocols: ["vless", "hysteria2"], formats: [SubFormat.SINGBOX_JSON] },
  { id: "v2rayng", name: "v2rayNG", protocols: ["vless"], formats: [SubFormat.XRAY_JSON, SubFormat.BASE64_URIS] },
  { id: "amnezia", name: "AmneziaVPN", protocols: ["awg"], formats: [] },
];
const protocols = [
  { id: "vless", displayName: "VLESS" },
  { id: "hysteria2", displayName: "Hysteria2" },
  { id: "awg", displayName: "AmneziaWG" },
];
const demoGroups = [
  { id: "grp_fm", name: "Семья", color: "sand" },
  { id: "grp_fr", name: "Друзья", color: "sky" },
];
const demoPeople = [
  { id: "usr_alice", name: "alice", groupId: "grp_fm" },
  { id: "usr_bob", name: "bob", groupId: "grp_fr" },
  { id: "usr_carol", name: "carol", groupId: "grp_fm" },
  { id: "usr_dave", name: "dave", groupId: "grp_fr" },
];

/** The settings of a fresh made-up panel: the board's rules, the three apps' texts, the page switches. */
const baseSettings = (): Settings =>
  ({
    title: "Mistgate",
    announcement: "В воскресенье с 03:00 до 03:30 UTC перезагрузим de1 — подключение вернётся само",
    supportUrl: "https://t.me/example",
    updateIntervalHours: 12,
    serverNameTemplate: "{flag} {country} · {profile}",
    rules: [
      { uaContains: "mihomo", format: SubFormat.MIHOMO_YAML },
      { uaContains: "clash", format: SubFormat.MIHOMO_YAML },
      { uaContains: "klick", format: SubFormat.MIHOMO_YAML },
      { uaContains: "sing-box", format: SubFormat.SINGBOX_JSON },
      { uaContains: "v2rayng", format: SubFormat.XRAY_JSON },
      { uaContains: "happ", format: SubFormat.BASE64_URIS },
      { uaContains: "curl", format: SubFormat.BASE64_URIS },
    ],
    apps: [],
    defaultDnsPresetId: "",
    userPage: { showAnnouncement: true, showSupport: true, showQr: true },
    happPing: HappPing.TCP,
    happPingOnOpen: false,
    responseHeaders: [],
    mihomoTemplates: [],
    routingProfiles: [],
  }) as unknown as Settings;

function worldOf(def: SceneDef, role: Role, edge: boolean): World {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false, refetchOnWindowFocus: false, refetchInterval: false } } });
  const w: World = {
    qc,
    role,
    edge,
    settings: baseSettings(),
    extra: { reservedHeaderNames: [], samples: [], sampleGroup: "", effectiveTitle: "Mistgate", namesLanguage: "", sharedLinkUsers: 0, linkAwgKeys: 0 },
    seed: (key, data) => qc.setQueryData(key, data as never),
    patch: (client, fns) => Object.assign(client, fns),
  };
  def.setup?.(w);
  return w;
}

const nodeRow = (n: (typeof demoNodes)[number]) => ({
  id: n.id, name: n.name, countryCode: n.cc, location: "", provider: "Example Cloud", notes: "", address: n.address, status: NodeStatus.ONLINE, protocols: ["hysteria2", "vless"], online: [],
  decoyMode: "builtin", decoySiteId: "", decoySupported: true, decoyReasonCode: "", decoyBundleSha256: "", decoyPanelAvailable: true, decoyOwnAvailable: true, agentVersion: "0.1.71", warp: { state: 0 },
});

/** What a scene starts the screen with (exported for its smoke test): the world drawn on, the tab, the person of the versions tab. */
export function sceneOf(state: string, tab?: string) {
  // whatever an earlier scene left of the tabs' demo states is dropped; the scene sets its own in its setup
  setHxDemo({});
  setDnsDemo({});
  setSbDemo({});
  setRulesDemo({});
  const def = allScenes.find((s) => s.state === state) ?? allScenes[0]!;
  const role = state.endsWith("-helper") ? Role.HELPER : Role.OWNER;
  const w = worldOf(def, role, state.endsWith("-edge"));
  const c = w.qc;
  c.setQueryData(meQuery.queryKey, { admin: { id: "adm_1", displayName: "owner", role: w.role }, version: "0.1.71", sourceUrl: "https://github.com/example/mistgate", sourceStars: 298, stepUpUntilUnix: 0, ...(w.edge ? { edition: "edge", unavailable: [] } : {}) } as never);
  c.setQueryData(accessQuery.queryKey, { available: true, unread: 0, readOnly: false, model: "", provider: undefined } as never);
  // what a scene did not seed itself is the board's base
  // (a query a scene left loading or failed, with prefetchQuery, is not seeded over)
  const has = (key: readonly unknown[]) => c.getQueryData(key) !== undefined || c.getQueryState(key) !== undefined;
  c.setQueryData(settingsQuery.queryKey, { settings: w.settings, ...w.extra });
  if (!has(nodesQuery.queryKey)) c.setQueryData(nodesQuery.queryKey, { nodes: demoNodes.map(nodeRow), expectedAgentVersion: "0.1.71" } as never);
  if (!has(resolverFleetQuery.queryKey)) c.setQueryData(resolverFleetQuery.queryKey, null); // no Resolver tab: it has scenes of its own (?only=resolver)
  if (!has(adblockListsQuery.queryKey)) c.setQueryData(adblockListsQuery.queryKey, null); // the page asks for the dot of its tab
  if (!has(clientsQuery.queryKey)) c.setQueryData(clientsQuery.queryKey, clients as never);
  if (!has(protocolsQuery.queryKey)) c.setQueryData(protocolsQuery.queryKey, protocols as never);
  if (!has(groupsQuery.queryKey)) c.setQueryData(groupsQuery.queryKey, demoGroups as never);
  if (!has(pickerUsersQuery.queryKey)) c.setQueryData(pickerUsersQuery.queryKey, demoPeople);
  const t = subsTabs.find((x) => x === tab) ?? def.tab;
  return { qc: c, def, tab: t, user: def.user };
}

/** The screen of a scene: Subscriptions, or the DNS section for a scene on one of its tabs. */
export function SceneScreen({ tab, user }: { tab: SubsTab | DnsTabId; user?: string | undefined }) {
  const dnsTab = dnsTabs.find((x) => x === tab);
  return dnsTab ? <DnsScreen demo={{ tab: dnsTab }} /> : <SubscriptionsScreen demo={{ tab: tab as SubsTab, ...(user && { user }) }} />;
}

/** One whole page of the scene: the screen in the real shell, at the window's own width. */
export function SubsPage() {
  const params = new URLSearchParams(location.search);
  const state = params.get("state") ?? allScenes[0]!.state;
  const [scene] = useState(() => {
    // the scene takes the language, the theme and the effects of its address for this page only: what the browser keeps of them
    // (the setters write it) is put back at once, so another scene on the same origin does not meet them
    const kept = { lang: readPref("lang"), theme: readPref("theme"), fx: readPref("fx") };
    const lang = params.get("lang");
    if (isLang(lang)) setLang(lang);
    const theme = params.get("theme");
    if (theme === "light" || theme === "dark") setTheme(theme);
    setEffectsEnabled(params.get("fx") === "1", false);
    for (const [k, v] of Object.entries(kept)) writePref(k, v);
    return sceneOf(state, params.get("tab") ?? undefined);
  });
  return (
    <QueryClientProvider client={scene.qc}>
      <ToastProvider>
        <AddNodeProvider>
          <ShellLayout current={dnsTabs.some((x) => x === scene.tab) ? "dns" : "subscriptions"} fab={<ChatButton onClick={() => {}} running={false} unread={0} />}>
            <SceneScreen tab={scene.tab} user={scene.user} />
          </ShellLayout>
        </AddNodeProvider>
      </ToastProvider>
    </QueryClientProvider>
  );
}

/** The gallery: every scene in a frame of its own width (an iframe, so the screen's breakpoints answer to the frame). */
export const SubsScenesKit = () => <Gallery title="Subscriptions" scenes={subsScenes} />;
export const DnsScenesKit = () => <Gallery title="DNS" scenes={dnsPageScenes} />;

function Gallery({ title, scenes }: { title: string; scenes: SceneDef[] }) {
  const key = `${useTheme()}-${useLang()}`;
  const path = location.pathname;
  return (
    <div className="flex flex-col gap-8">
      <div className="flex items-center gap-3">
        <PageTitle>{title}</PageTitle>
        <div className="flex-1" />
        <LangToggle />
        <ThemeToggle />
      </div>
      {scenes.map((f) => (
        <Shot key={f.state + (f.params ?? "")} id={`subs-${f.state}${f.params ? f.params.replace(/\W+/g, "-") : ""}`} title={f.title}>
          <div className="max-w-full overflow-x-auto rounded-card border border-line">
            {/* the frame is this same app (a made-up page of it), so a sandbox would only break it */}
            {/* oxlint-disable-next-line react/iframe-missing-sandbox */}
            <iframe key={key} title={f.title} src={`${path}?only=subs-page&state=${f.state}${f.params ?? ""}`} width={f.w ?? 1440} height={f.h ?? 1000} className="block max-w-none border-0" />
          </div>
        </Shot>
      ))}
    </div>
  );
}
