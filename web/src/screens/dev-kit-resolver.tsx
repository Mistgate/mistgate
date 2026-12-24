import { QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { AddNodeProvider } from "@/components/add-node";
import { ChatButton } from "@/components/assistant/chat";
import { LangToggle, ThemeToggle } from "@/components/prefs";
import { PageTitle } from "@/components/ui/bits";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { useLang } from "@/i18n";
import { meQuery } from "@/lib/session";
import { useTheme } from "@/lib/theme";
import { seeded } from "./dev-kit-overview";
import { Shot } from "./dev-kit-redesign";
import { installFleet, readiness } from "./dev-kit-resolver-data";
import { applyScene, SceneKeep } from "./dev-kit-scene";
import { ResolverTab } from "./dns/resolver";
import { ShellLayout } from "./shell";
import { SbTabs } from "./subscriptions/parts";
import { dnsPresetsQuery } from "./subscriptions/queries";
import "./subscriptions/subs.css";

// Development only. /dev-kit?only=resolver: the tab DNS → Resolver (screens/dns/resolver.tsx) in every state of the board and the ones the
// board does not draw, each in a frame of its own width. A frame is a page of its own:
// /dev-kit?only=resolver-page&state=off|part|all|ok|fallback|awg|versions|fresh|many|long|empty|load|error|none
//   &role=helper|readonly, &preset=0 (a panel without the built-in preset), &refuse=1 (every change is refused), &lang=, &theme=
// The switches work: the scene keeps what was turned. The card of a node's Exit tab is in ?only=nodepage&tab=exit (dev-kit-node-page.tsx, ?rsv=).
// The title and the strip stand in for the DNS section, which draws the tab in the product.

const strip = { ru: ["Пресеты", "Резолвер", "Блокировка рекламы"], en: ["Presets", "Resolver", "Ad blocking"] };

export function ResolverScenePage() {
  const params = new URLSearchParams(location.search);
  const lang = useLang();
  const [qc] = useState(() => {
    applyScene(params);
    const role = params.get("role");
    installFleet(params.get("state") ?? "part", params.get("refuse") === "1");
    const c = seeded("calm");
    c.setQueryData(meQuery.queryKey, (d) => d && { ...d, admin: { ...d.admin!, role: role === "helper" ? Role.HELPER : role === "readonly" ? Role.READONLY : Role.OWNER }, ...(params.get("edge") === "1" && { edition: "edge", unavailable: ["node_blocking"] }) });
    c.setQueryData(dnsPresetsQuery.queryKey, { presets: params.get("preset") === "0" ? [] : [{ id: "dns_builtin_node", name: "Mistgate resolver", userCount: 3 }], providers: [], clientSupport: [], resolverReadiness: readiness } as never);
    return c;
  });
  const names = strip[lang === "ru" ? "ru" : "en"];
  return (
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <AddNodeProvider>
          <SceneKeep>
            <ShellLayout current="dns" fab={<ChatButton onClick={() => {}} running={false} unread={0} />}>
              <div className="sbp">
                <header className="sb-h">
                  <h1>DNS</h1>
                </header>
                <SbTabs label="DNS" value="1" onValueChange={() => {}} items={names.map((label, i) => ({ value: String(i), label }))} />
                <div className="sb-tab">
                  <ResolverTab />
                </div>
              </div>
            </ShellLayout>
          </SceneKeep>
        </AddNodeProvider>
      </ToastProvider>
    </QueryClientProvider>
  );
}

export const frames: { id: string; q: string; title: string; w: number; h: number }[] = [
  { id: "resolver-off", q: "state=off", title: "Off on all nodes: what it is for, and where to start", w: 1440, h: 800 },
  { id: "resolver-part", q: "state=part", title: "On at two of four: one off but marked, one with an old agent", w: 1440, h: 1200 },
  { id: "resolver-viewer", q: "state=part&role=readonly", title: "An observer: the states without the switches", w: 1440, h: 1200 },
  { id: "resolver-all", q: "state=all", title: "Every state at once", w: 1440, h: 1500 },
  { id: "resolver-ok", q: "state=ok", title: "On everywhere, nothing to say", w: 1440, h: 1000 },
  { id: "resolver-fallback", q: "state=fallback", title: "The worst is the fallback path", w: 1440, h: 1100 },
  { id: "resolver-awg", q: "state=awg", title: "The worst is trouble in AmneziaWG tunnels", w: 1440, h: 1100 },
  { id: "resolver-versions", q: "state=versions", title: "Different versions, one unknown", w: 1440, h: 1100 },
  { id: "resolver-fresh", q: "state=fresh", title: "Just switched on, no report yet; an old agent that runs the resolver", w: 1440, h: 1000 },
  { id: "resolver-many", q: "state=many", title: "Five nodes do not answer: three names and how many more", w: 1440, h: 1200 },
  { id: "resolver-eight", q: "state=eight", title: "Eight nodes answer: the addresses to type by hand name three and how many more", w: 1440, h: 1500 },
  { id: "resolver-edge", q: "state=part&edge=1", title: "The Cloudflare edition: only the address without ad blocking", w: 1440, h: 1300 },
  { id: "resolver-long", q: "state=long", title: "A long name, big numbers, a date instead of a time", w: 1440, h: 1000 },
  { id: "resolver-nopreset", q: "state=part&preset=0", title: "A panel without the built-in preset: nobody can get the address, so nothing is said about it", w: 1440, h: 800 },
  { id: "resolver-refuse", q: "state=part&refuse=1", title: "Every change is refused: a pressed switch goes back", w: 1440, h: 1200 },
  { id: "resolver-empty", q: "state=empty", title: "No nodes", w: 1440, h: 600 },
  { id: "resolver-load", q: "state=load", title: "Loading", w: 1440, h: 500 },
  { id: "resolver-error", q: "state=error", title: "The panel does not answer", w: 1440, h: 500 },
  { id: "resolver-none", q: "state=none", title: "A panel that does not collect the state: the section has no such tab, here it is empty", w: 1440, h: 400 },
  { id: "resolver-all-light", q: "state=all&theme=light", title: "Every state on the light theme", w: 1440, h: 1500 },
  { id: "resolver-all-900", q: "state=all", title: "A 900 window", w: 900, h: 2000 },
  { id: "resolver-all-phone", q: "state=all", title: "A phone, 390 wide", w: 390, h: 2800 },
  { id: "resolver-all-fa", q: "state=all&lang=fa", title: "Right to left (fa)", w: 1440, h: 1500 },
];

export function ResolverKit() {
  // the frames read the theme and the language when they load: a change at the top reloads them
  const key = `${useTheme()}-${useLang()}`;
  const path = location.pathname;
  return (
    <div className="flex flex-col gap-8">
      <div className="flex items-center gap-3">
        <PageTitle>DNS: resolver</PageTitle>
        <div className="flex-1" />
        <LangToggle />
        <ThemeToggle />
      </div>
      {frames.map((f) => (
        <Shot key={f.id} id={f.id} title={`${f.title} · ${f.w} px`}>
          <div className="max-w-full overflow-x-auto rounded-card border border-line">
            {/* the frame is this same app (a made-up page of it), so a sandbox would only break it */}
            {/* oxlint-disable-next-line react/iframe-missing-sandbox */}
            <iframe key={key} title={f.title} src={`${path}?only=resolver-page&${f.q}`} width={f.w} height={f.h} className="block max-w-none border-0" />
          </div>
        </Shot>
      ))}
    </div>
  );
}
