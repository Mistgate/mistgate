import { QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { ChatButton } from "@/components/assistant/chat";
import { LangToggle, ThemeToggle } from "@/components/prefs";
import { PageTitle } from "@/components/ui/bits";
import { ToastProvider } from "@/components/ui/toast";
import { AddNodeProvider } from "@/components/add-node";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { isLang, setLang, useLang } from "@/i18n";
import { routerGate } from "@/lib/api";
import { clientLogsQuery } from "@/lib/client-debug";
import { setEffectsEnabled } from "@/lib/effects";
import { setTheme, useTheme } from "@/lib/theme";
import { cacheOf as personCache, detailOf } from "./dev-kit-user";
import { Shot } from "./dev-kit-redesign";
import { ShellLayout } from "./shell";
import { RouterPage } from "./users/router-page";
import { routerQuery, userDetailQuery } from "./users/rpc";

// Development only. /dev-kit?only=pn-router: the page of a person's router in every state, each in a frame of its own width (an iframe); each
// frame is a page of its own: /dev-kit?only=router-page&state=<state>[&lang=…][&theme=…][&role=helper|readonly]. The states are the keys of
// `routers` and `sentTo` below, and: loading (the router has not answered yet) | error (it did not come) | missing (no such router with this person).
// Made-up data of the board: bob, his grandmother's router, de1, fi1 and nl1. The scenes of the remote sign-in (`logins`, "login-…") are of alice, whose
// router is on de1; the panel's calls of the card answer with the scene and change nothing.

const NOW = Math.floor(Date.now() / 1000);
const D = 86_400;
const BOB = "usr_bob";
const RT = "dev_rt";
const NODES = ["de1", "fi1", "nl1"];

const state = (over: object = {}) => ({
  model: "Keenetic KN-1012", os: "KeeneticOS 5.1.8", app: "0.3.1", acts: ["subs.refresh"], startedUnix: NOW - 12 * D - 6.5 * 3600, cpu: 23, memMb: 512, memFreeMb: 230,
  vpn: "connected", nodeId: "nod_nl1", protocol: "awg", killSwitch: true, via: "vpn", refreshedUnix: NOW - 40 * 60, check: { ok: true, code: "", atUnix: NOW - 6 * 60 }, ...over,
});
const status = (over: object = {}, st: object | null = state()) => ({ seenUnix: NOW - 120, online: true, trusted: true, level: "full", remoteLogin: false, stateUnix: st ? NOW - 120 : 0, state: st ?? undefined, ...over });
/** What a router sends at the levels where the panel may do nothing: what it is and when it took its subscription. */
const little = state({ startedUnix: 0, cpu: undefined, memMb: 0, memFreeMb: 0, vpn: "", nodeId: "", protocol: "", killSwitch: undefined, via: "", check: undefined });

const routers: Record<string, object | null> = {
  ok: status(),
  consent: status({ level: "consent" }),
  subscription: status({ level: "subscription" }, little),
  unset: status({ level: "unset" }, little),
  direct: status({}, state({ via: "direct", vpn: "off", nodeId: "", protocol: "", killSwitch: false, check: { ok: true, code: "", atUnix: NOW - 6 * 60 } })),
  offline: status({ online: false, seenUnix: NOW - 1320, stateUnix: NOW - 1320 }, state({ refreshedUnix: NOW - 3000, check: { ok: true, code: "", atUnix: NOW - 1500 } })),
  key: status({ trusted: false }),
  "other-sub": status({}, state({ vpn: "other_subscription", nodeId: "", protocol: "" })),
  connecting: status({}, state({ vpn: "connecting", nodeId: "", protocol: "", via: "direct", check: undefined })),
  "vpn-error": status({}, state({ vpn: "error", nodeId: "", protocol: "", via: "direct", check: { ok: false, code: "no_server_answers", atUnix: NOW - 6 * 60 } })),
  blocked: status({}, state({ vpn: "blocked", nodeId: "", protocol: "", via: "direct", netClosed: true, check: { ok: false, code: "strange_new_code", atUnix: NOW - 6 * 60 } })),
  sparse: status({}, state({ cpu: undefined, memFreeMb: 0, killSwitch: undefined, check: undefined })),
  "no-state": status({ level: "consent" }, null),
  absent: null,
};

const command = (id: string, st: string, ago: number, over: object = {}) => ({ id: `rcm_${id}`, act: "subs.refresh", state: st, code: "", createdUnix: NOW - ago, takenUnix: 0, closedUnix: 0, ...over });
const closed = (id: string, st: string, ago: number, over: object = {}) => command(id, st, ago, { takenUnix: NOW - ago + 170, closedUnix: NOW - ago + 200, ...over });
const ended = [closed("d1", "done", 5 * 3600), closed("d2", "failed", D, { code: "panel_unreachable" })];

/** The scenes of the commands: the router behind each and what was sent to it. */
const sentTo: Record<string, [object | null, object[]]> = {
  "cmd-none": [status(), []],
  "cmd-queued": [status(), [command("q", "queued", 40), ...ended]],
  "cmd-given": [status(), [command("g", "given", 200), ...ended]],
  "cmd-waiting": [status({ level: "consent" }), [command("w", "waiting", 300, { takenUnix: NOW - 130 }), ...ended]],
  "cmd-started": [status(), [command("s", "started", 300, { takenUnix: NOW - 130 }), ...ended]],
  "cmd-offline": [routers.offline!, [command("q", "queued", 40), ...ended]],
  "cmd-ended": [
    status(),
    [
      closed("e1", "done", 1800),
      closed("e2", "failed", 5400, { code: "consent_timeout" }),
      closed("e3", "failed", 9000, { code: "strange_new_code" }),
      closed("e4", "failed", 12_600, { code: "interrupted" }),
      closed("e5", "unknown", D),
      command("e6", "expired", 3 * D, { closedUnix: NOW - 2 * D }),
      command("e7", "cancelled", 3 * D + 3600, { closedUnix: NOW - 3 * D - 3500 }),
      closed("e8", "paused", 4 * D, { act: "strange.act" }),
    ],
  ],
  "cmd-unsupported": [status({}, state({ acts: ["vpn.reconnect"] })), []],
};

const CAA = 'r.example.com. CAA 0 issue "letsencrypt.org; validationmethods=tls-alpn-01; accounturi=https://acme-v02.api.letsencrypt.org/acme/acct/1234567890"';
const EXTRA = ['issue "letsencrypt.org; validationmethods=tls-alpn-01; accounturi=https://acme-v02.api.letsencrypt.org/acme/acct/1234560000"', 'issue "ca.example.com"'];
const blocked = (...codes: string[]) => ({ blocked: codes, caaRecord: codes.includes("needs_caa") ? CAA : "", caaExtra: codes.includes("caa_extra") ? EXTRA : [] });
const login = (st: string, over: object = {}) => ({ blocked: st === "closed" ? [] : ["open"], caaRecord: "", caaExtra: [], login: { id: "rln_1", state: st, code: "", createdUnix: NOW - 200, readyUnix: 0, closedUnix: 0, url: "", caaPresent: true, ...over } });
const over = (code: string, readyUnix = NOW - 3000) => login("closed", { code, readyUnix, closedUnix: NOW - 1500 });
const link = { readyUnix: NOW - 40, url: "https://k3v9q0x7m2t5h8r1.r.example.com/e/example" };

/** The scenes of the remote sign-in: what the panel answers of it. Every reason and every ending are in the tests of the words; here is a scene of each look. */
const logins: Record<string, object | null> = {
  "login-can": blocked(),
  "login-can-full": blocked(),
  "login-not-set-up": blocked("not_set_up"),
  "login-gate-down": blocked("gate_down"),
  "login-level": blocked("level", "switch_off"),
  "login-switch-off": blocked("switch_off"),
  "login-offline": blocked("offline"),
  "login-needs-caa": blocked("needs_caa"),
  "login-caa-extra": blocked("caa_extra"),
  "login-caa-both": blocked("needs_caa", "caa_extra"),
  "login-caa-unknown": blocked("caa_unknown"),
  "login-other": blocked("strange_new_code"),
  "login-preparing": login("preparing"),
  "login-asking": login("asking"),
  "login-asking-full": login("asking"),
  "login-consent": login("waiting_consent"),
  "login-connecting": login("connecting"),
  "login-again": login("connecting", { readyUnix: NOW - 900 }),
  "login-certificate": login("certificate"),
  "login-ready": login("ready", link),
  "login-ready-nocaa": login("ready", { ...link, caaPresent: false }),
  "login-ready-over": login("ready", { readyUnix: NOW - 400 }),
  "login-active": login("active", { readyUnix: NOW - 400 }),
  "login-refused": over("refused", 0),
  "login-lost": over("link_lost"),
  "login-ended": over("idle"),
  "login-ended-blocked": { ...over("cert_caa", 0), ...blocked("needs_caa") },
  "login-ended-other": over("strange_new_code", 0),
  "login-error": null,
};

export function cacheOf(scene: string, role: Role) {
  const signIn = scene in logins;
  Object.assign(routerGate, {
    getRouterLogin: async () => logins[scene] ?? (signIn ? Promise.reject(new Error("no answer")) : blocked("not_set_up")),
    openRouterLogin: async () => ({}),
    closeRouterLogin: async () => ({}),
  });
  const c = personCache({ state: "router", tab: "devices", role, ui: "" });
  const base = detailOf("router");
  const online = scene !== "offline" && scene !== "cmd-offline";
  const devices = scene === "missing" ? [] : base.devices.filter((d) => d.id === RT).map((d) => ({ ...d, model: signIn ? "Keenetic Giga" : "Бабушка", online, onlineNodeIds: online ? [signIn ? "nod_de1" : "nod_nl1"] : [] }));
  c.setQueryData(userDetailQuery(BOB).queryKey, { ...base, user: { ...base.user, id: BOB, name: signIn ? "alice" : "bob" }, nodeAccess: base.nodeAccess.filter((n) => NODES.includes(n.nodeName)), devices });
  c.setQueryData(clientLogsQuery(BOB).queryKey, { items: [] } as never);
  const { queryKey } = routerQuery(RT);
  if (scene === "loading") void c.prefetchQuery({ queryKey, queryFn: () => new Promise<never>(() => {}) });
  else if (scene === "error") {
    c.setQueryDefaults(queryKey, { retryOnMount: false });
    c.getQueryCache().build(c, { queryKey }).setState({ status: "error", fetchStatus: "idle", error: new Error("no answer"), errorUpdateCount: 1, errorUpdatedAt: Date.now(), fetchFailureCount: 1 });
  } else {
    const at = scene.endsWith("-full") ? "full" : scene === "login-level" ? "subscription" : "consent";
    const [router, commands] = signIn ? [status({ level: at }, state({ nodeId: "nod_de1" })), []] : sentTo[scene] ?? [routers[scene] ?? null, scene in routers && routers[scene] ? ended : []];
    c.setQueryData(queryKey, { router, commands } as never);
  }
  return c;
}

export function RouterScenePage() {
  const params = new URLSearchParams(location.search);
  const [qc] = useState(() => {
    const lang = params.get("lang");
    if (isLang(lang)) setLang(lang);
    const theme = params.get("theme");
    if (theme === "light" || theme === "dark") setTheme(theme);
    setEffectsEnabled(params.get("fx") === "1", false);
    const role = params.get("role");
    return cacheOf(params.get("state") ?? "ok", role === "helper" ? Role.HELPER : role === "readonly" ? Role.READONLY : Role.OWNER);
  });
  return (
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <AddNodeProvider>
          <ShellLayout current="users" fab={<ChatButton onClick={() => {}} running={false} unread={0} />}>
            <RouterPage userId={BOB} deviceId={RT} />
          </ShellLayout>
        </AddNodeProvider>
      </ToastProvider>
    </QueryClientProvider>
  );
}

export const frames: { id: string; state: string; title: string; w: number; h: number; params?: string }[] = [
  { id: "router-ok", state: "ok", title: "Online through the VPN, full access (1440)", w: 1440, h: 620 },
  { id: "router-ok-light", state: "ok", title: "The same on the light theme", w: 1440, h: 620, params: "&theme=light" },
  { id: "router-ok-phone", state: "ok", title: "A phone, 390 wide", w: 390, h: 900 },
  { id: "router-ok-fa", state: "ok", title: "Right to left (fa)", w: 1440, h: 620, params: "&lang=fa" },
  { id: "router-ok-fa-phone", state: "ok", title: "Right to left on a phone", w: 390, h: 900, params: "&lang=fa" },
  { id: "router-readonly", state: "ok", title: "An observer sees the same", w: 1440, h: 620, params: "&role=readonly" },
  { id: "router-consent", state: "consent", title: "By consent", w: 1440, h: 620 },
  { id: "router-subscription", state: "subscription", title: "Subscription only: the router says little", w: 1440, h: 620 },
  { id: "router-unset", state: "unset", title: "Nothing chosen on the router yet", w: 1440, h: 620 },
  { id: "router-direct", state: "direct", title: "Online directly, the VPN is off", w: 1440, h: 620 },
  { id: "router-offline", state: "offline", title: "Not reached: the last data", w: 1440, h: 620 },
  { id: "router-offline-phone", state: "offline", title: "The same on a phone", w: 390, h: 900 },
  { id: "router-key", state: "key", title: "The panel's key changed", w: 1440, h: 700 },
  { id: "router-key-phone", state: "key", title: "The same on a phone", w: 390, h: 1000 },
  { id: "router-other-sub", state: "other-sub", title: "It works by another subscription", w: 1440, h: 620 },
  { id: "router-connecting", state: "connecting", title: "The VPN is connecting", w: 1440, h: 620 },
  { id: "router-vpn-error", state: "vpn-error", title: "The VPN did not connect, the check says why", w: 1440, h: 620 },
  { id: "router-blocked", state: "blocked", title: "The VPN failed; a reason the panel does not know", w: 1440, h: 620 },
  { id: "router-sparse", state: "sparse", title: "Fields the router did not tell", w: 1440, h: 620 },
  { id: "router-no-state", state: "no-state", title: "It is known, its state has not come", w: 1440, h: 620 },
  { id: "router-absent", state: "absent", title: "It never talked to the panel: what the subscription knows", w: 1440, h: 620 },
  { id: "router-absent-phone", state: "absent", title: "The same on a phone", w: 390, h: 800 },
  { id: "router-cmd-none", state: "cmd-none", title: "Nothing sent yet", w: 1440, h: 720 },
  { id: "router-cmd-queued", state: "cmd-queued", title: "In the queue: it can be cancelled", w: 1440, h: 900 },
  { id: "router-cmd-queued-readonly", state: "cmd-queued", title: "The same for an observer: the list alone", w: 1440, h: 900, params: "&role=readonly" },
  { id: "router-cmd-given", state: "cmd-given", title: "Handed over, not confirmed", w: 1440, h: 900 },
  { id: "router-cmd-waiting", state: "cmd-waiting", title: "Somebody is asked at home", w: 1440, h: 900 },
  { id: "router-cmd-started", state: "cmd-started", title: "In progress", w: 1440, h: 900 },
  { id: "router-cmd-offline", state: "cmd-offline", title: "Not reached: the command waits for the router", w: 1440, h: 900 },
  { id: "router-cmd-ended", state: "cmd-ended", title: "Every way a command ends", w: 1440, h: 1200 },
  { id: "router-cmd-ended-phone", state: "cmd-ended", title: "The same on a phone", w: 390, h: 1700 },
  { id: "router-cmd-ended-fa", state: "cmd-ended", title: "The same right to left", w: 1440, h: 1200, params: "&lang=fa" },
  { id: "router-cmd-unsupported", state: "cmd-unsupported", title: "This version does not know the command", w: 1440, h: 720 },
  { id: "router-login-can", state: "login-can", title: "Remote sign-in: it can be opened, home will be asked", w: 1440, h: 900 },
  { id: "router-login-can-full", state: "login-can-full", title: "The same at full access: nobody is asked", w: 1440, h: 900 },
  { id: "router-login-can-phone", state: "login-can", title: "The same on a phone", w: 390, h: 1300 },
  { id: "router-login-not-set-up", state: "login-not-set-up", title: "It is not set up in the panel", w: 1440, h: 900 },
  { id: "router-login-gate-down", state: "login-gate-down", title: "It does not run on the node", w: 1440, h: 900 },
  { id: "router-login-level", state: "login-level", title: "The router does not allow it: only home can", w: 1440, h: 900 },
  { id: "router-login-switch-off", state: "login-switch-off", title: "The switch on the router is off", w: 1440, h: 900 },
  { id: "router-login-offline", state: "login-offline", title: "The router is not reached", w: 1440, h: 900 },
  { id: "router-login-needs-caa", state: "login-needs-caa", title: "A CAA record is needed", w: 1440, h: 900 },
  { id: "router-login-needs-caa-phone", state: "login-needs-caa", title: "The same on a phone", w: 390, h: 1400 },
  { id: "router-login-needs-caa-fa", state: "login-needs-caa", title: "The same right to left", w: 1440, h: 900, params: "&lang=fa" },
  { id: "router-login-caa-extra", state: "login-caa-extra", title: "Extra CAA records are to be removed", w: 1440, h: 1000 },
  { id: "router-login-caa-both", state: "login-caa-both", title: "One is to be added, others removed", w: 1440, h: 1100 },
  { id: "router-login-caa-both-phone", state: "login-caa-both", title: "The same on a phone", w: 390, h: 1800 },
  { id: "router-login-caa-unknown", state: "login-caa-unknown", title: "The CAA record could not be checked", w: 1440, h: 900 },
  { id: "router-login-other", state: "login-other", title: "A reason this page does not know", w: 1440, h: 900 },
  { id: "router-login-preparing", state: "login-preparing", title: "The node is being prepared", w: 1440, h: 900 },
  { id: "router-login-asking", state: "login-asking", title: "Waiting for the router to ask", w: 1440, h: 900 },
  { id: "router-login-asking-full", state: "login-asking-full", title: "The same at full access: no step of consent", w: 1440, h: 900 },
  { id: "router-login-consent", state: "login-consent", title: "Waiting for consent at home", w: 1440, h: 900 },
  { id: "router-login-consent-phone", state: "login-consent", title: "The same on a phone", w: 390, h: 1400 },
  { id: "router-login-connecting", state: "login-connecting", title: "The router is connecting", w: 1440, h: 900 },
  { id: "router-login-again", state: "login-again", title: "The connection broke, it connects again", w: 1440, h: 900 },
  { id: "router-login-certificate", state: "login-certificate", title: "The router is getting its certificate", w: 1440, h: 900 },
  { id: "router-login-ready", state: "login-ready", title: "Ready: the link and its time", w: 1440, h: 900 },
  { id: "router-login-ready-light", state: "login-ready", title: "The same on the light theme", w: 1440, h: 900, params: "&theme=light" },
  { id: "router-login-ready-phone", state: "login-ready", title: "The same on a phone", w: 390, h: 1400 },
  { id: "router-login-ready-nocaa", state: "login-ready-nocaa", title: "Ready without a CAA record", w: 1440, h: 900 },
  { id: "router-login-ready-over", state: "login-ready-over", title: "The time of the link is over", w: 1440, h: 900 },
  { id: "router-login-active", state: "login-active", title: "Somebody has signed in", w: 1440, h: 900 },
  { id: "router-login-refused", state: "login-refused", title: "Home refused; it can be opened again", w: 1440, h: 900 },
  { id: "router-login-lost", state: "login-lost", title: "The connection was lost", w: 1440, h: 900 },
  { id: "router-login-ended", state: "login-ended", title: "Nothing was done, it ended", w: 1440, h: 900 },
  { id: "router-login-ended-blocked", state: "login-ended-blocked", title: "It ended, and the way to a new one is closed", w: 1440, h: 900 },
  { id: "router-login-ended-other", state: "login-ended-other", title: "An ending this page does not know", w: 1440, h: 900 },
  { id: "router-login-error", state: "login-error", title: "The panel did not say", w: 1440, h: 900 },
  { id: "router-loading", state: "loading", title: "Loading", w: 1440, h: 480 },
  { id: "router-error", state: "error", title: "The state did not come", w: 1440, h: 480 },
  { id: "router-missing", state: "missing", title: "No such router with this person", w: 1440, h: 480 },
];

export function RouterKit() {
  // the frames read the theme and the language when they load: a change at the top reloads them
  const key = `${useTheme()}-${useLang()}`;
  const path = location.pathname;
  return (
    <div className="flex flex-col gap-8">
      <div className="flex items-center gap-3">
        <PageTitle>Router</PageTitle>
        <div className="flex-1" />
        <LangToggle />
        <ThemeToggle />
      </div>
      {frames.map((f) => (
        <Shot key={f.id} id={f.id} title={f.title}>
          <div className="max-w-full overflow-x-auto rounded-card border border-line">
            {/* the frame is this same app (a made-up page of it), so a sandbox would only break it */}
            {/* oxlint-disable-next-line react/iframe-missing-sandbox */}
            <iframe key={key} title={f.title} src={`${path}?only=router-page&state=${f.state}${f.params ?? ""}`} width={f.w} height={f.h} className="block max-w-none border-0" />
          </div>
        </Shot>
      ))}
    </div>
  );
}
