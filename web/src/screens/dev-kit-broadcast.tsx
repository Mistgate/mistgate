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
import { isLang, setLang, useLang, type Lang } from "@/i18n";
import { userNotify, users } from "@/lib/api";
import { setEffectsEnabled } from "@/lib/effects";
import { awaitingQuery } from "@/lib/integrations";
import { userCountQuery } from "@/lib/queries";
import { meQuery } from "@/lib/session";
import { setTheme, useTheme } from "@/lib/theme";
import { APP, noticeSettingsQuery, peopleBotQuery, TG, textHasLink } from "@/lib/usernotify";
import { Shot } from "@/screens/dev-kit-redesign";
import { BroadcastScreen, type BroadcastDemo } from "@/screens/users/broadcast";
import { groupsQuery } from "@/screens/users/rpc";
import { shellSeed } from "./dev-kit-ai-page";
import { botData, settingsData } from "./dev-kit-people-notify";
import { ShellLayout } from "./shell";

// Development only. /dev-kit?only=pn-broadcast: Users -> Broadcast to people (PnNt, view "cast") in every state of the board, each in a frame of
// its own width (an iframe, so the window's breakpoints answer to the frame); each frame is a page of its own, for the side-by-side with the board:
//   /dev-kit?only=pn-broadcast-page&state=<c0..c5|…>[&lang=en|ru|zh|fa|tr][&theme=light|dark][&role=owner|helper|readonly]
// c0 ready (group Family, 42 people); c1 a link (Telegram on); c1app the same link, the app only (allowed); c2 too long; c3 the pause (the last
// went 4 minutes ago, 10 is the gap); c4 sending (8 of 12 in Telegram); c5 sent (11, 1 blocked, 22 of 30 apps took it). all: everybody;
// empty: no text yet; users: two people chosen; pick: the window of the chosen; nobody: the group reaches no one; loud: with a sound.
// Made-up data of the board: the group Family of 46, 12 with Telegram, 30 with the app, 4 with neither.

const NOW = Math.floor(Date.now() / 1000);
const mods = (state: string) => new Set(state.split(".").filter(Boolean));

// the owner's own words, so in the scene's language; the board's are the Russian ones
const TEXT: Partial<Record<Lang, string>> & { en: string } = {
  en: "On Saturday from 02:00 to 04:00 the de1 server will be down. The other servers work, the app switches by itself",
  ru: "В субботу с 02:00 до 04:00 сервер de1 будет недоступен. Остальные серверы работают, приложение переключится само",
  zh: "周六 02:00 至 04:00 服务器 de1 将无法使用。其他服务器正常工作，应用会自动切换",
  fa: "شنبه از ساعت ۰۲:۰۰ تا ۰۴:۰۰ سرور de1 در دسترس نیست. سرورهای دیگر کار می‌کنند و برنامه خودش جابه‌جا می‌شود",
  tr: "Cumartesi 02:00–04:00 arasında de1 sunucusu kapalı olacak. Diğer sunucular çalışıyor, uygulama kendisi geçiş yapar",
};
const LINK = " status.example.com";
const FAMILY: Partial<Record<Lang, string>> = { ru: "Семья", zh: "家人", fa: "خانواده", tr: "Aile" };

/** Who the channels reach in the scene: the group's 46 (12 by Telegram, 30 by the app), everybody's 140. */
function reachOf(m: ReadonlySet<string>, req: { text: string; audience: string; channels: number }) {
  const all = req.audience === "all";
  const [tg, app, none] = m.has("nobody") ? [0, 0, 46] : all ? [37, 97, 6] : req.audience === "users" ? [1, 2, 0] : [12, 30, 4];
  const both = req.channels === 0 || req.channels === (TG | APP);
  const reach = both ? tg + app : req.channels === TG ? tg : app;
  const noChannel = both ? none : tg + app + none - reach;
  const link = (req.channels === 0 || (req.channels & TG) !== 0) && textHasLink(req.text);
  const next = m.has("c3") ? NOW + 6 * 60 : m.has("c5") ? NOW + 9 * 60 : 0;
  return { reach, noChannel, tg, app, validationError: link ? "link" : reach === 0 ? "nobody" : next > NOW ? "too_soon" : "", nextAllowedUnix: BigInt(next) };
}

/** The last broadcast: the one of the pause (c3), the one going (c4), the one done (c5), else one of two days ago. */
function lastOf(m: ReadonlySet<string>, text: string) {
  const base = { id: "bc_1", pending: 0, sent: 0, blocked: 0, dropped: 0, appTaken: 0, text, people: 42, tgPeople: 12, appPeople: 30 };
  if (m.has("c4")) return { ...base, pending: 4, sent: 8, sentUnix: BigInt(NOW - 30), nextAllowedUnix: BigInt(NOW + 10 * 60 - 30) };
  if (m.has("c5")) return { ...base, sent: 11, blocked: 1, appTaken: 22, sentUnix: BigInt(NOW - 60), nextAllowedUnix: BigInt(NOW + 9 * 60) };
  if (m.has("c3")) return { ...base, id: "bc_0", sent: 12, appTaken: 30, sentUnix: BigInt(NOW - 4 * 60), nextAllowedUnix: BigInt(NOW + 6 * 60) };
  return { ...base, id: "bc_0", sent: 12, appTaken: 30, sentUnix: BigInt(NOW - 2 * 86400), nextAllowedUnix: 0n };
}

const PEOPLE = ["alice", "bob", "carol", "dave", "erin", "frank", "grace", "heidi", "ivan", "judy"];
const person = (name: string, i: number) => ({ id: `usr_${name}`, name, groupId: i < 4 ? "grp_family" : "grp_friends", groupName: i < 4 ? "family" : "friends", usedBytes: 0n, quotaBytes: 0n, nextResetUnix: 0n, expiresUnix: 0n, lastSeenUnix: 0n, speedLimitBps: 0n, deviceSpeedLimitBps: 0n, createdUnix: 0n });

/** The panel's calls of the scene: the check counts the scene's people; the send answers after a breath. */
function fakeCalls(m: ReadonlySet<string>, text: string) {
  const settings = settingsData(m);
  Object.assign(userNotify as object, {
    getUserBot: () => Promise.resolve(botData(mods("b1"), true)),
    getUserNoticeSettings: () => Promise.resolve(settings),
    checkUserBroadcast: (req: { text: string; audience: string; channels: number }) => Promise.resolve(reachOf(m, req)),
    getUserBroadcast: () => Promise.resolve(lastOf(m, text)),
    sendUserBroadcast: async (req: { text: string; audience: string; channels: number }) => {
      await new Promise((r) => setTimeout(r, 600));
      const r = reachOf(m, req);
      if (r.validationError === "link") throw new ConnectError("link", Code.InvalidArgument);
      return { id: "bc_1", reach: r, nextAllowedUnix: BigInt(NOW + 600) };
    },
  });
  Object.assign(users as object, {
    listUsers: ({ query }: { query: string }) => Promise.resolve({ users: PEOPLE.map(person).filter((u) => u.name.includes(query)), nextPageToken: "", counts: { all: 140 } }),
  });
}

export function seeded(state: string, role: Role, lang: Lang) {
  const m = mods(state);
  const text = TEXT[lang] ?? TEXT.en;
  fakeCalls(m, text);
  const c = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false, refetchOnWindowFocus: false } } });
  c.setQueryData(meQuery.queryKey, { admin: { id: "adm_1", displayName: "owner", role }, version: "0.1.71", sourceUrl: "https://github.com/example/mistgate", sourceStars: 298, stepUpUntilUnix: NOW + 3600 } as never);
  shellSeed(c, 4, 0);
  c.setQueryData(userCountQuery.queryKey, { counts: { all: 140, online: 31, devicesUsed: 0, devicesOnline: 0 } } as never);
  c.setQueryData(awaitingQuery.queryKey, { awaiting: 0 } as never);
  c.setQueryData(peopleBotQuery.queryKey, botData(mods("b1")) as never);
  c.setQueryData(noticeSettingsQuery.queryKey, settingsData(m));
  c.setQueryData(groupsQuery.queryKey, [
    { id: "grp_family", name: FAMILY[lang] ?? "Family", profileIds: [], userCount: 46, dnsPresetId: "" },
    { id: "grp_friends", name: "friends", profileIds: [], userCount: 94, dnsPresetId: "" },
  ] as never);
  return c;
}

/** What the screen opens with in the scene. */
export function demoOf(state: string, lang: Lang): BroadcastDemo {
  const m = mods(state);
  const words = TEXT[lang] ?? TEXT.en;
  const text = m.has("empty") ? "" : m.has("c1") || m.has("c1app") ? words + LINK : m.has("c2") ? `${words}. `.repeat(10).trim() : words;
  const audience = m.has("all") ? "all" : m.has("users") || m.has("pick") ? "users" : "group";
  return {
    text,
    audience,
    groupId: "grp_family",
    picked: m.has("users") ? [["usr_alice", "alice"], ["usr_bob", "bob"]] : [],
    picking: m.has("pick"),
    channels: m.has("c1app") ? APP : TG | APP,
    loud: m.has("loud"),
    sent: m.has("c4") || m.has("c5") ? { id: "bc_1", who: "" } : undefined,
  };
}

const roleOf = (r: string | null) => (r === "helper" ? Role.HELPER : r === "readonly" ? Role.READONLY : Role.OWNER);

/** One whole page of the scene: the broadcast screen in the real shell, at the window's own width. */
export function BroadcastScenePage() {
  const params = new URLSearchParams(location.search);
  const state = params.get("state") ?? "c0";
  const [lang] = useState(() => {
    const l = params.get("lang");
    if (isLang(l)) setLang(l);
    return isLang(l) ? l : ("en" as Lang);
  });
  const [qc] = useState(() => {
    const theme = params.get("theme");
    if (theme === "light" || theme === "dark") setTheme(theme);
    setEffectsEnabled(false, false);
    return seeded(state, roleOf(params.get("role")), lang);
  });
  return (
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <StepUpProvider>
          <AddNodeProvider>
            <ShellLayout current="users" fab={<ChatButton onClick={() => {}} running={false} unread={0} />}>
              <BroadcastScreen demo={demoOf(state, lang)} />
            </ShellLayout>
          </AddNodeProvider>
        </StepUpProvider>
      </ToastProvider>
    </QueryClientProvider>
  );
}

type Frame = { id: string; state: string; title: string; w: number; h: number; params?: string };
const f = (id: string, state: string, title: string, w = 1440, h = 1100, params = "&lang=ru"): Frame => ({ id: `bc-${id}`, state, title, w, h, params });
export const frames: Frame[] = [
  f("c0", "c0", "c0 Ready: group Family, 42 people, the preview beside"),
  f("c1", "c1", "c1 A link in the text: it cannot go to Telegram"),
  f("c1app", "c1app", "c1 The same link, the app only: allowed"),
  f("c2", "c2", "c2 Too long: shorten it"),
  f("c3", "c3", "c3 The pause: the next one at a time, 4 of 10 minutes gone"),
  f("c4", "c4", "c4 Sending: 8 of 12 in Telegram"),
  f("c5", "c5", "c5 Sent: by channel, a new broadcast"),
  f("all", "all", "Everybody with a channel"),
  f("empty", "empty", "No text yet"),
  f("users", "users", "Two people chosen"),
  f("pick", "pick", "The window of the chosen", 1440, 900),
  f("nobody", "nobody", "The group reaches nobody"),
  f("loud", "loud", "With a sound"),
  f("helper", "c0", "A helper: sees the numbers, the owner sends", 1440, 1100, "&lang=ru&role=helper"),
  f("readonly", "c0", "An observer", 1440, 1100, "&lang=ru&role=readonly"),
  f("c0-light", "c0", "c0 on the light theme", 1440, 1100, "&lang=ru&theme=light"),
  f("c5-light", "c5", "c5 on the light theme", 1440, 1100, "&lang=ru&theme=light"),
  f("c0-fa", "c0", "c0 right to left (fa)", 1440, 1100, "&lang=fa"),
  f("c1-fa", "c1", "c1 right to left (fa)", 1440, 1100, "&lang=fa"),
  f("c0-en", "c0", "c0 in English", 1440, 1100, "&lang=en"),
  f("c0-1000", "c0", "c0 in a 1000 window: the preview under the form", 1000, 1700),
  f("c0-phone", "c0", "c0 on a phone, 400 wide", 400, 2000),
  f("c5-phone", "c5", "c5 on a phone", 400, 2200),
  f("c0-phone-light", "c0", "c0 on a phone, light", 400, 2000, "&lang=ru&theme=light"),
];

export function PnBroadcastKit() {
  // the frames read the theme and the language when they load: a change at the top reloads them
  const key = `${useTheme()}-${useLang()}`;
  const path = location.pathname;
  return (
    <div className="flex flex-col gap-8">
      <div className="flex items-center gap-3">
        <PageTitle>Broadcast to people</PageTitle>
        <div className="flex-1" />
        <LangToggle />
        <ThemeToggle />
      </div>
      {frames.map((fr) => (
        <Shot key={fr.id} id={fr.id} title={fr.title}>
          <div className="max-w-full overflow-x-auto rounded-card border border-line">
            {/* the frame is this same app (a made-up page of it), so a sandbox would only break it */}
            {/* oxlint-disable-next-line react/iframe-missing-sandbox */}
            <iframe key={key} title={fr.title} src={`${path}?only=pn-broadcast-page&state=${fr.state}${fr.params ?? ""}`} width={fr.w} height={fr.h} className="block max-w-none border-0" />
          </div>
        </Shot>
      ))}
    </div>
  );
}
