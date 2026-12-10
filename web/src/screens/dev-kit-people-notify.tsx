import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { AddNodeProvider } from "@/components/add-node";
import { ChatButton } from "@/components/assistant/chat";
import { LangToggle, ThemeToggle } from "@/components/prefs";
import { StepUpProvider } from "@/components/step-up";
import { PageTitle } from "@/components/ui/bits";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { isLang, langs, setLang, useLang } from "@/i18n";
import { userNotify } from "@/lib/api";
import { setEffectsEnabled } from "@/lib/effects";
import { awaitingQuery } from "@/lib/integrations";
import { userCountQuery } from "@/lib/queries";
import { meQuery } from "@/lib/session";
import { setTheme, useTheme } from "@/lib/theme";
import { noticeSamplesQuery, noticeSettingsQuery, peopleBotQuery, type NoticeKind, type NoticeValues } from "@/lib/usernotify";
import { Shot } from "@/screens/dev-kit-redesign";
import { SettingsFrame } from "@/screens/settings";
import { PeopleNotifyPage, type PeopleNotifyDemo } from "@/screens/settings-pages/people-notify";
import { shellSeed } from "./dev-kit-ai-page";
import { SAMPLES } from "./dev-kit-people-notify-samples";
import { ShellLayout } from "./shell";

// Development only. /dev-kit?only=pn-people-notify: Settings -> People notifications (PnNt, view "set") in every state of the board, each in
// a frame of its own width (an iframe, so the window's breakpoints answer to the frame); each frame is a page of its own, for the
// screenshot script and for the side-by-side with the board:
//   /dev-kit?only=pn-people-notify-page&state=<b0..b5>[.<what>…][&lang=en|ru|zh|fa|tr][&theme=light|dark][&role=owner|helper|readonly]
// b0..b5: the board's states of the bot — not connected, working, token not accepted, no connection, taken by another program, the
//   owner's own bot. what: closed (no row open; the board opens "Device removed"), open-<kind> (that row open), changed (three kinds differ
//   from the defaults), own (the owner's own failure text), send (drafts go out by themselves), dlg-rep | dlg-clear (the windows), nostart
//   (the test found no chat of the owner's), load | err.
// Made-up data of the board: the bot example_people_bot, 37 people linked, 412 sent in a week. The texts are the panel's own samples.

const NOW = Math.floor(Date.now() / 1000);
const mods = (state: string) => new Set(state.split(".").filter(Boolean));
const look = (m: ReadonlySet<string>) => ["b0", "b1", "b2", "b3", "b4", "b5"].find((b) => m.has(b)) ?? "b1";
const STATE: Record<string, string> = { b0: "", b1: "ok", b2: "unauthorized", b3: "unreachable", b4: "conflict", b5: "same_as_owner" };

/** The bot the panel answers with: `raw` keeps the 64-bit numbers as the wire has them (bigint), otherwise as the cache holds them. */
export function botData(m: ReadonlySet<string>, raw = false) {
  const n = (v: number) => (raw ? BigInt(v) : v);
  const b = look(m);
  const configured = b !== "b0";
  return {
    configured,
    username: configured ? "example_people_bot" : "",
    state: STATE[b] ?? "",
    lastSentUnix: n(configured ? NOW - 180 : 0),
    linkedPeople: configured ? 37 : 0,
    linkedChats: configured ? 41 : 0,
    chatLimit: 3,
    chatLimitDefault: 3,
    lastOkUnix: n(b === "b3" ? NOW - 14 * 60 : configured ? NOW - 180 : 0),
    week: { sent: 412, failed: 3, blocked: 2, queued: b === "b1" ? 0 : 12 },
  };
}

const value = (v: Partial<NoticeValues>): NoticeValues => ({
  mode: "auto",
  loud: false,
  channels: 3,
  days: [],
  percent: 0,
  deviceName: false,
  perDay: 0,
  quietMin: 0,
  usualHours: 0,
  cooldownMin: 0,
  causeBeforeMin: 0,
  causeAfterMin: 0,
  quietMaxHours: 0,
  requireCause: false,
  ...v,
});
// The 14 kinds with the code's defaults (store/user_notice_kinds.go), in the order of the table.
const KINDS: [string, string, Partial<NoticeValues>][] = [
  ["expiry_soon", "term_traffic", { days: [3, 1] }],
  ["expired", "term_traffic", { loud: true }],
  ["quota_warn", "term_traffic", { percent: 80 }],
  ["quota_over", "term_traffic", { loud: true }],
  ["restored", "term_traffic", {}],
  ["link_rotated", "access_devices", { loud: true }],
  ["device_removed", "access_devices", { loud: true }],
  ["awg_reconfig", "access_devices", { loud: true }],
  ["tg_key_changed", "access_devices", {}],
  ["device_limit", "access_devices", { perDay: 1 }],
  ["incident_all_down", "failures", { mode: "ask", loud: true }],
  [
    "incident_key_down",
    "failures",
    { quietMin: 15, usualHours: 12, cooldownMin: 360, causeBeforeMin: 180, causeAfterMin: 60, quietMaxHours: 24, requireCause: true },
  ],
  ["incident_primary_down", "failures", { mode: "off" }],
  ["torrent", "violations", { mode: "off", loud: true, perDay: 1 }],
];
// "changed": what the owner made different
const CHANGES: Record<string, Partial<NoticeValues>> = { quota_warn: { percent: 70 }, device_removed: { deviceName: true }, torrent: { mode: "ask", channels: 1 } };

export function settingsData(m: ReadonlySet<string>) {
  const kinds: NoticeKind[] = KINDS.map(([kind, group, d]) => {
    const def = value(d);
    const ch = m.has("changed") ? CHANGES[kind] : undefined;
    return { kind, group, value: { ...def, ...ch }, default: def, changed: !!ch, storedJson: ch ? JSON.stringify(ch) : "" };
  });
  return {
    kinds,
    drafts: { ttlMin: 30, autoSend: m.has("send"), storedJson: "" },
    incidents: { openAfterMin: 10, recoverMin: 5, cooldownMin: 60, template: 1, own: m.has("own") ? "Чиним вместе с хостером, к вечеру всё заработает" : "", scope: "affected", storedJson: "" },
    journal: { days: 30, storedJson: "" },
    broadcast: { gapMin: 10, storedJson: "" },
  };
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
const never = () => new Promise<never>(() => {});
const samplesOf = (lang: string) => Object.entries(SAMPLES[lang] ?? {}).map(([kind, text]) => ({ kind, text, lang }));

/** The panel's calls of the scene: what the page reads comes from the scene's data; what a button does is answered after a breath. */
export function fakeCalls(m: ReadonlySet<string>) {
  const settings = settingsData(m);
  const gate = <T,>(v: T) => (m.has("load") ? never() : m.has("err") ? Promise.reject(new Error("panel did not answer")) : Promise.resolve(v));
  Object.assign(userNotify as object, {
    getUserBot: () => gate(botData(m, true)),
    getUserNoticeSettings: () => gate(settings),
    listUserNoticeSamples: ({ lang }: { lang: string }) => Promise.resolve({ samples: samplesOf(lang) }),
    setUserBot: async () => (await sleep(1300), { bot: { ...botData(mods("b1"), true) }, droppedChats: 0 }),
    clearUserBot: async () => (await sleep(800), { bot: botData(mods("b0"), true), droppedChats: 41 }),
    testUserBot: async () => {
      await sleep(900);
      if (m.has("nostart")) throw new ConnectError("telegram_not_started", Code.FailedPrecondition);
      return {};
    },
    setUserNoticeKind: async (req: { kind: string } & Partial<NoticeValues>) => {
      await sleep(300);
      const k = settings.kinds.find((x) => x.kind === req.kind)!;
      const patch = Object.fromEntries(Object.entries(req).filter(([f, v]) => f !== "kind" && v !== undefined && v !== "" && v !== 0 && !(Array.isArray(v) && v.length === 0)));
      return { ...k, value: { ...k.value, ...patch }, changed: true };
    },
    applyUserNoticeChanges: async () => (await sleep(400), {}),
    setUserTelegramChatLimit: async () => (await sleep(300), {}),
  });
}

/** The private query cache of a scene (exported for the screen's tests). */
export function seeded(state: string, role: Role) {
  const m = mods(state);
  fakeCalls(m);
  const c = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false, refetchOnWindowFocus: false, refetchInterval: false } } });
  c.setQueryData(meQuery.queryKey, { admin: { id: "adm_1", displayName: "owner", role }, version: "0.1.71", sourceUrl: "https://github.com/example/mistgate", sourceStars: 298, stepUpUntilUnix: NOW + 3600 } as never);
  shellSeed(c, 4, 0);
  c.setQueryData(userCountQuery.queryKey, { counts: { all: 140, online: 31, devicesUsed: 0, devicesOnline: 0 } } as never);
  c.setQueryData(awaitingQuery.queryKey, { awaiting: 0 } as never);
  if (!m.has("load") && !m.has("err")) {
    c.setQueryData(peopleBotQuery.queryKey, botData(m) as never);
    c.setQueryData(noticeSettingsQuery.queryKey, settingsData(m));
  }
  for (const lang of langs) c.setQueryData(noticeSamplesQuery(lang).queryKey, SAMPLES[lang] ?? {});
  return c;
}

/** What the page opens with: the opened row, a window, the hint of the test. */
export function demoOf(state: string): PeopleNotifyDemo {
  const m = mods(state);
  const open = [...m].find((x) => x.startsWith("open-"))?.slice(5);
  return { open: m.has("closed") ? "" : (open ?? "device_removed"), dialog: m.has("dlg-rep") ? "replace" : m.has("dlg-clear") ? "clear" : undefined, notStarted: m.has("nostart") };
}

const roleOf = (r: string | null) => (r === "helper" ? Role.HELPER : r === "readonly" ? Role.READONLY : Role.OWNER);

/** One whole page of the scene: the Settings tab in the real shell, at the window's own width. */
export function PeopleNotifyScenePage() {
  const params = new URLSearchParams(location.search);
  const state = params.get("state") ?? "b1";
  const [qc] = useState(() => {
    const lang = params.get("lang");
    if (isLang(lang)) setLang(lang);
    const theme = params.get("theme");
    if (theme === "light" || theme === "dark") setTheme(theme);
    setEffectsEnabled(false, false);
    return seeded(state, roleOf(params.get("role")));
  });
  return (
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <StepUpProvider>
          <AddNodeProvider>
            <ShellLayout current="settings" fab={<ChatButton onClick={() => {}} running={false} unread={0} />}>
              <SettingsFrame section="notify" onPick={() => {}}>
                <PeopleNotifyPage demo={demoOf(state)} />
              </SettingsFrame>
            </ShellLayout>
          </AddNodeProvider>
        </StepUpProvider>
      </ToastProvider>
    </QueryClientProvider>
  );
}

type Frame = { id: string; state: string; title: string; w: number; h: number; params?: string };
const f = (id: string, state: string, title: string, w = 1440, h = 3400, params = ""): Frame => ({ id: `pn-${id}`, state, title, w, h, params });
export const frames: Frame[] = [
  f("b0", "b0", "b0 The bot is not connected: three steps and the token"),
  f("b1", "b1", "b1 Working: the test, the token, the week's counts (the board's default, “Device removed” open)"),
  f("b2", "b2", "b2 Telegram does not accept the token: 12 wait, the token field"),
  f("b3", "b3", "b3 No connection for 14 minutes: check again, the proxy"),
  f("b4", "b4", "b4 Another program polls the bot"),
  f("b5", "b5", "b5 The owner's own bot: the field says why"),
  f("b1-light", "b1", "b1 on the light theme", 1440, 3400, "&theme=light"),
  f("b0-light", "b0", "b0 on the light theme", 1440, 3400, "&theme=light"),
  f("b1-fa", "b1", "b1 right to left (fa)", 1440, 3400, "&lang=fa"),
  f("b2-fa", "b2", "b2 right to left (fa)", 1440, 3400, "&lang=fa"),
  f("b1-ru", "b1", "b1 in Russian, as the board", 1440, 3400, "&lang=ru"),
  f("b1-phone", "b1", "b1 on a phone, 400 wide", 400, 6400),
  f("b0-phone", "b0", "b0 on a phone", 400, 6000),
  f("b1-phone-light", "b1", "b1 on a phone, light", 400, 6400, "&theme=light"),
  f("b1-1000", "b1", "b1 in a 1000 window", 1000, 3800),
  f("days", "b1.open-expiry_soon", "Row open: the terms of “Term ends soon”"),
  f("pct", "b1.open-quota_warn", "Row open: the share of “Traffic running out”"),
  f("freq", "b1.open-device_limit", "Row open: how often “Hit the device limit”"),
  f("fixed", "b1.open-link_rotated", "Row open: a fixed condition"),
  f("inc", "b1.open-incident_all_down", "Row open: a failure (set below)"),
  f("changed", "b1.changed", "Three kinds changed: the dots and “Restore defaults · 3”"),
  f("own", "b1.own.send", "The owner's own failure text; drafts go out by themselves"),
  f("nostart", "b1.nostart", "The test found no chat of the owner's: the hint with the bot"),
  f("dlg-rep", "b1.dlg-rep", "Change the token: the window", 1440, 1000),
  f("dlg-clear", "b1.dlg-clear", "Turn off and forget: the window", 1440, 1000),
  f("gap", "b1.closed", "«General»: the pause between broadcasts (10 min), with the chats limit and the journal", 1440, 2600, "&lang=ru"),
  f("helper", "b1", "A helper: everything read-only", 1440, 3400, "&role=helper"),
  f("readonly-b0", "b0", "An observer, no bot: the owner connects it", 1440, 3000, "&role=readonly"),
  f("load", "load", "Loading", 1440, 700),
  f("err", "err", "Did not load", 1440, 700),
];

export function PnPeopleNotifyKit() {
  // the frames read the theme and the language when they load: a change at the top reloads them
  const key = `${useTheme()}-${useLang()}`;
  const path = location.pathname;
  return (
    <div className="flex flex-col gap-8">
      <div className="flex items-center gap-3">
        <PageTitle>People notifications</PageTitle>
        <div className="flex-1" />
        <LangToggle />
        <ThemeToggle />
      </div>
      {frames.map((fr) => (
        <Shot key={fr.id} id={fr.id} title={fr.title}>
          <div className="max-w-full overflow-x-auto rounded-card border border-line">
            {/* the frame is this same app (a made-up page of it), so a sandbox would only break it */}
            {/* oxlint-disable-next-line react/iframe-missing-sandbox */}
            <iframe key={key} title={fr.title} src={`${path}?only=pn-people-notify-page&state=${fr.state}${fr.params ?? ""}`} width={fr.w} height={fr.h} className="block max-w-none border-0" />
          </div>
        </Shot>
      ))}
    </div>
  );
}
