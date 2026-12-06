import { Code, ConnectError } from "@connectrpc/connect";
import { infiniteQueryOptions, keepPreviousData, queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { isStepUpCancelled, useStepUp } from "@/components/step-up";
import { useToast } from "@/components/ui/toast";
import type {
  ListUserNoticeHistoryResponse,
  ListUserTelegramChatsResponse,
  UserBot,
  UserBroadcastReach,
  UserBroadcastSummary,
  UserDraftSettings,
  UserIncidentSettings,
  UserNoticeHistoryItem,
  UserNoticeKind,
  UserNoticeOverrides,
  UserNoticeSettings,
  UserNoticeValues,
} from "@/gen/mistgate/usernotify/v1/usernotify_pb";
import { useT, type T } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { userNotify } from "./api";
import { errorText } from "./errors";
import { plain, type Plain } from "./plain";

// Everything Settings -> People notifications reads and does (usernotify.proto). The server answers with short codes; the words are in
// i18n/peoplenotify.ts. The bot token goes up in one request and never comes back. Each change is saved at once: a kind through
// SetUserNoticeKind, the failures, the drafts and the journal through ApplyUserNoticeChanges against the stored value they were read with.

export type PeopleBot = Plain<UserBot>;
export type NoticeSettings = Plain<UserNoticeSettings>;
export type NoticeKind = Plain<UserNoticeKind>;
export type NoticeValues = Plain<UserNoticeValues>;
export type IncidentSettings = Omit<Plain<UserIncidentSettings>, "storedJson">;
export type DraftSettings = Omit<Plain<UserDraftSettings>, "storedJson">;
/** One of the settings saved whole against its stored value, without that value. */
export type SettingValue<S extends Whole> = Omit<NonNullable<NoticeSettings[S]>, "storedJson">;
type Whole = "incidents" | "drafts" | "journal" | "broadcast";
/** The fields of one kind to change; a field left out stays as it is. */
export type KindPatch = Partial<Pick<NoticeValues, "mode" | "loud" | "channels" | "days" | "percent" | "deviceName" | "perDay">>;

/** The channels of a kind: a bit mask. */
export const TG = 1;
export const APP = 2;

export const peopleBotQuery = queryOptions({
  queryKey: ["usernotify", "bot"],
  queryFn: async ({ signal }) => plain(await userNotify.getUserBot({}, { signal })),
  refetchInterval: 30_000,
});

export const noticeSettingsQuery = queryOptions({
  queryKey: ["usernotify", "settings"],
  queryFn: async ({ signal }) => plain(await userNotify.getUserNoticeSettings({}, { signal })),
});

/** The texts a person gets in one language, by kind (and the variants: device_removed_name, incident_template_2, incident_fixed ...). */
export const noticeSamplesQuery = (lang: string) =>
  queryOptions({
    queryKey: ["usernotify", "samples", lang],
    queryFn: async ({ signal }) => Object.fromEntries((await userNotify.listUserNoticeSamples({ lang }, { signal })).samples.map((s) => [s.kind, s.text])) as Record<string, string>,
    staleTime: Infinity,
  });

const codes = [
  "token_invalid",
  "telegram_unauthorized",
  "telegram_unreachable",
  "user_bot_same_as_owner",
  "user_bot_not_configured",
  "owner_chat_not_linked",
  "telegram_test_too_soon",
  "plan_stale",
  "own_invalid",
  "limit_out_of_range",
  "telegram_blocked",
  "user_chat_limit",
  "chat_not_found",
  // a broadcast's refusals (SendUserBroadcast)
  "empty",
  "too_long",
  "link",
  "audience_invalid",
  "nobody",
  "too_soon",
] as const;

/** The server's code of a failed call ("" for anything else). */
export const errorCodeOf = (e: unknown) => ConnectError.from(e).rawMessage;

/** A failed call as one sentence: the codes of this service are worded here, the rest goes through errorText. */
export function peopleNotifyErrorText(e: unknown, t: T): string {
  const c = ConnectError.from(e);
  if (c.code !== Code.PermissionDenied && (codes as readonly string[]).includes(c.rawMessage)) return t(`pn.err.${c.rawMessage}` as MessageKey);
  return errorText(e, t);
}

/** A refusal as a toast in the words of this service; a step-up the admin cancelled says nothing. */
function useFail() {
  const t = useT();
  const toast = useToast();
  return (e: unknown) => {
    if (!isStepUpCancelled(e)) toast.error(peopleNotifyErrorText(e, t));
  };
}

export function usePeopleNotifyActions() {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const guard = useStepUp();
  const refreshBot = () => qc.invalidateQueries({ queryKey: peopleBotQuery.queryKey });
  const fail = useFail();

  // The token form says what went wrong under the field itself: no toast here. The variables are the token: with gcTime 0 the form's
  // reset when the call settles drops the finished mutation, and the token with it, from the mutation cache at once.
  const setBot = useMutation({
    mutationFn: async (token: string) => plain(await guard(() => userNotify.setUserBot({ token }))),
    gcTime: 0,
    onSuccess: (r) => {
      const was = qc.getQueryData<PeopleBot>(peopleBotQuery.queryKey)?.configured;
      if (r.bot) qc.setQueryData(peopleBotQuery.queryKey, r.bot);
      toast(t(was ? "pn.replaced" : "pn.saved"));
    },
    onSettled: refreshBot,
  });
  const clearBot = useMutation({
    mutationFn: async () => plain(await guard(() => userNotify.clearUserBot({}))),
    onSuccess: () => toast(t("pn.dng.done")),
    onError: fail,
    onSettled: refreshBot,
  });
  // telegram_not_started is the card's own hint (a link to the bot): the rest is a toast.
  const testBot = useMutation({
    mutationFn: async () => {
      await userNotify.testUserBot({});
    },
    onSuccess: () => toast(t("pn.test.sent")),
    onError: (e) => errorCodeOf(e) !== "telegram_not_started" && fail(e),
  });

  // Every change shows at once. The changes of one query go one at a time (a shared scope), so an older answer never lands after a
  // newer one. A refusal puts back what the cache held before that change, with no read needed; the read comes after the last change
  // of a burst (one in between would undo the changes still waiting).
  function optimistic<D, V>(key: readonly string[], show: (d: D, v: V) => D) {
    return {
      mutationKey: key,
      scope: { id: key.join("/") },
      onMutate: async (v: V) => {
        await qc.cancelQueries({ queryKey: key });
        const was = qc.getQueryData<D>(key);
        if (was !== undefined) qc.setQueryData<D>(key, show(was, v));
        return { was };
      },
      onError: (e: unknown, _v: V, ctx?: { was?: D }) => {
        fail(e);
        if (ctx?.was !== undefined) qc.setQueryData<D>(key, ctx.was);
      },
      onSettled: () => (last(key) ? qc.invalidateQueries({ queryKey: key }) : undefined),
    };
  }
  // the mutation asking is still pending while its own callbacks run
  const last = (key: readonly string[]) => qc.isMutating({ mutationKey: key }) <= 1;
  const SETTINGS = noticeSettingsQuery.queryKey;
  const settingsNow = () => {
    const s = qc.getQueryData<NoticeSettings>(SETTINGS);
    if (!s) throw new Error("people notification settings are not loaded");
    return s;
  };

  const setKind = useMutation({
    ...optimistic<NoticeSettings, { kind: string; patch: KindPatch }>(SETTINGS, (s, { kind, patch }) => ({
      ...s,
      kinds: s.kinds.map((k) => (k.kind === kind && k.value ? { ...k, value: { ...k.value, ...patch } } : k)),
    })),
    mutationFn: async ({ kind, patch }: { kind: string; patch: KindPatch }) => plain(await userNotify.setUserNoticeKind({ kind, ...patch })),
    // the server's answer replaces the kind (its "changed" dot) unless more changes wait: they show their own values
    onSuccess: (k: NoticeKind) => {
      if (last(SETTINGS)) qc.setQueryData<NoticeSettings>(SETTINGS, (s) => s && { ...s, kinds: s.kinds.map((o) => (o.kind === k.kind ? k : o)) });
    },
  });
  // "Restore defaults · N": every changed kind in one call, each against its stored value as the cache has it when the call goes.
  const resetKinds = useMutation({
    ...optimistic<NoticeSettings, NoticeKind[]>(SETTINGS, (s) => s),
    mutationFn: async (kinds: NoticeKind[]) => {
      const stored = new Map(settingsNow().kinds.map((k) => [k.kind, k.storedJson]));
      await userNotify.applyUserNoticeChanges({ kinds: kinds.map((k) => ({ patch: { kind: k.kind }, toDefault: true, storedJson: stored.get(k.kind) ?? "" })) });
    },
    onSuccess: () => toast(t("pn.kinds.resetDone")),
  });
  // The failures, the drafts and the journal: the call takes the patch, and builds the setting and its stored value from the cache
  // when it goes (after the change before it). The call answers nothing, so the new stored value is read back; it is taken only if
  // the server holds what was just sent (another admin's change in between stays stale and the next save says plan_stale).
  const section = <S extends Whole>(name: S) => ({
      ...optimistic<NoticeSettings, Partial<SettingValue<S>>>(SETTINGS, (s, p) => ({ ...s, [name]: { ...s[name], ...p } })),
      mutationFn: async (patch: Partial<SettingValue<S>>) => {
        const cur = settingsNow()[name];
        if (!cur) throw new Error(`people notification settings have no ${name}`);
        const { storedJson, ...was } = cur;
        const value = { ...was, ...patch };
        await userNotify.applyUserNoticeChanges({ [name]: { value, storedJson } } as never);
        const now = plain(await userNotify.getUserNoticeSettings({}))[name];
        if (now && Object.entries(value).every(([f, v]) => (now as Record<string, unknown>)[f] === v))
          qc.setQueryData<NoticeSettings>(SETTINGS, (s) => s && { ...s, [name]: { ...s[name], storedJson: now.storedJson } });
      },
  });
  const setIncidents = useMutation(section("incidents"));
  const setDrafts = useMutation(section("drafts"));
  const setJournal = useMutation(section("journal"));
  const setGap = useMutation(section("broadcast"));
  const setLimit = useMutation({
    ...optimistic<PeopleBot, number>(peopleBotQuery.queryKey, (b, chatLimit) => ({ ...b, chatLimit })),
    mutationFn: async (limit: number) => {
      await userNotify.setUserTelegramChatLimit({ userId: "", limit });
    },
  });
  return { setBot, clearBot, testBot, setKind, resetKinds, setIncidents, setDrafts, setJournal, setGap, setLimit };
}

// One person's tab "Notifications" (users/user-notify.tsx): the chats and the pending link, the kinds off for them alone, their history.

export type PersonChats = Plain<ListUserTelegramChatsResponse>;
export type PersonOff = Plain<UserNoticeOverrides>;
export type HistoryItem = Plain<UserNoticeHistoryItem>;
export type HistoryPage = Plain<ListUserNoticeHistoryResponse>;
export type HistoryFilter = "" | "not_delivered";
/** A link handed out: it lives only here, in memory, because the panel keeps only a hash of its code. */
export type PersonLink = { deepLink: string; expiresUnix: number };

export const personChatsQuery = (userId: string) =>
  queryOptions({
    queryKey: ["usernotify", "person", userId, "chats"],
    queryFn: async ({ signal }) => plain(await userNotify.listUserTelegramChats({ userId }, { signal })),
  });

export const personOffQuery = (userId: string) =>
  queryOptions({
    queryKey: ["usernotify", "person", userId, "off"],
    queryFn: async ({ signal }) => plain(await userNotify.getUserNoticeOverrides({ userId }, { signal })),
  });

export const personHistoryQuery = (userId: string, filter: HistoryFilter, lang: string) =>
  infiniteQueryOptions({
    queryKey: ["usernotify", "person", userId, "history", filter, lang],
    queryFn: async ({ pageParam, signal }) => plain(await userNotify.listUserNoticeHistory({ userId, filter, lang, cursor: pageParam, limit: 30 }, { signal })),
    initialPageParam: "",
    getNextPageParam: (p: HistoryPage) => p.nextCursor || undefined,
  });

export function usePersonNotifyActions(userId: string) {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const fail = useFail();
  const CHATS = personChatsQuery(userId).queryKey;
  const refresh = () => qc.invalidateQueries({ queryKey: CHATS });
  const pending = (unix: number) => qc.setQueryData<PersonChats>(CHATS, (c) => c && { ...c, pendingExpiresUnix: unix });

  // The answer holds the code: with gcTime 0 the finished mutation, and the link with it, leaves the mutation cache at once. The caller
  // keeps the link in its own state for as long as it shows it.
  const beginLink = useMutation({
    mutationFn: async (): Promise<PersonLink> => {
      const l = plain(await userNotify.beginUserTelegramLink({ userId }));
      return { deepLink: l.deepLink, expiresUnix: l.expiresUnix };
    },
    gcTime: 0,
    onSuccess: (l) => pending(l.expiresUnix),
    onError: fail,
  });
  const cancelLink = useMutation({
    mutationFn: async () => {
      await userNotify.cancelUserTelegramLink({ userId });
    },
    onSuccess: () => pending(0),
    onError: fail,
    onSettled: refresh,
  });
  const unlink = useMutation({
    mutationFn: async (chatId: string) => {
      await userNotify.unlinkUserTelegramChat({ userId, chatId });
    },
    onSuccess: () => toast(t("un.tg.unlinked")),
    onError: fail,
    onSettled: refresh,
  });
  // a chat that blocked the bot is forgotten by the test itself: the list is read again
  const testChat = useMutation({
    mutationFn: async (chatId: string) => {
      await userNotify.testUserTelegramChat({ userId, chatId });
    },
    onSuccess: () => toast(t("un.tg.tested")),
    onError: (e) => {
      fail(e);
      if (errorCodeOf(e) === "telegram_blocked") void refresh();
    },
  });
  const setLimit = useMutation({
    mutationFn: async (limit: number) => {
      await userNotify.setUserTelegramChatLimit({ userId, limit });
    },
    onSuccess: () => toast(t("un.saved")),
    onError: fail,
    onSettled: refresh,
  });
  const setOff = useMutation({
    mutationFn: async (kinds: string[]) => plain(await userNotify.setUserNoticeOff({ userId, kinds })),
    onSuccess: (o) => qc.setQueryData(personOffQuery(userId).queryKey, o),
    onError: fail,
  });
  return { beginLink, cancelLink, unlink, testChat, setLimit, setOff };
}

// Users -> Broadcast to people (users/broadcast.tsx): what a broadcast would reach, sending it, and how it fares.

export type Audience = "all" | "group" | "users";
/** A broadcast as the owner composes it: the same fields check it and send it. */
export type BroadcastDraft = { text: string; audience: Audience; ids: string[]; channels: number; loud: boolean };
export type BroadcastReach = Plain<UserBroadcastReach>;
export type BroadcastSummary = Plain<UserBroadcastSummary>;
/** The longest text, in characters (the server's UserBroadcastTextMax). */
export const BROADCAST_MAX = 1000;

// Go's strings.TrimSpace (Unicode White_Space), as the server trims before it counts: JS \s and trim() also take U+FEFF and leave U+0085
const goSpace = /^(?:(?!\uFEFF)[\s\u0085])+|(?:(?!\uFEFF)[\s\u0085])+$/g;
/** A text trimmed as the server trims it before it counts and sends it. */
export const trimText = (text: string) => text.replace(goSpace, "");

/** What the client finds wrong with a text, as the server words it (telegram/user_broadcast.go): "" for nothing. A link counts only when Telegram is asked for. */
export function textProblem(text: string, channels: number): "" | "empty" | "too_long" | "link" {
  const t = trimText(text);
  const n = [...t].length;
  if (n === 0) return "empty";
  if (n > BROADCAST_MAX) return "too_long";
  if ((channels === 0 || (channels & TG) !== 0) && textHasLink(t)) return "link";
  return "";
}

// the endings of names that are not top-level domains (store/user_incident.go, userTextNotTLD)
const notTLD = new Set("js ts jsx tsx mjs cjs json txt yml yaml xml css html htm php exe dll log cfg conf ini png jpg jpeg gif svg pdf doc docx xls xlsx tar gz bat cpp".split(" "));
const isWord = (r: string) => r === "_" || /[\p{L}\p{Nd}]/u.test(r);
const isAsciiLabel = (r: string) => r < "\x80" && (r === "-" || /[A-Za-z0-9]/.test(r));

/**
 * The text holds a link, or something Telegram turns into one: the server's UserTextHasLink (store/user_incident.go) to the letter, so the
 * screen says it before the server does (the server stays the judge). Besides the schemes and www., a bare domain: an ASCII label, a dot and
 * two or more ASCII letters all of one case, a word boundary on both sides ("example.com", "mail me@example.org"). "v2.0", "т.е.", "e.g.",
 * "Mr.Smith", "Node.js" and "app.json" stay free.
 */
export function textHasLink(text: string): boolean {
  const lower = text.toLowerCase();
  if (["http://", "https://", "www.", "t.me/", "tg://"].some((l) => lower.includes(l))) return true;
  const rs = [...text];
  for (let i = 0; i < rs.length; i++) {
    if (rs[i] !== ".") continue;
    let j = i; // the label before the dot
    while (j > 0 && isAsciiLabel(rs[j - 1]!)) j--;
    if (j === i || (j > 0 && isWord(rs[j - 1]!)) || rs[j] === "-") continue;
    let k = i + 1; // the top-level domain after it
    while (k < rs.length && /[A-Za-z]/.test(rs[k]!)) k++;
    const tld = rs.slice(i + 1, k).join("");
    if (k - i - 1 < 2 || (k < rs.length && (isWord(rs[k]!) || rs[k] === "-")) || (tld !== tld.toLowerCase() && tld !== tld.toUpperCase())) continue;
    if (!notTLD.has(tld.toLowerCase())) return true;
  }
  return false;
}

/**
 * Who a broadcast would reach and what stands in its way. The server counts only for a text it accepts, so an empty or too long text is
 * asked about with a stand-in letter (the numbers do not depend on the words); any other text goes as it is, and the server judges its link.
 */
export const broadcastCheckQuery = (d: BroadcastDraft) => {
  const p = textProblem(d.text, d.channels);
  const text = p === "empty" || p === "too_long" ? "·" : d.text;
  const req = { text, audience: d.audience, ids: d.audience === "all" ? [] : d.ids, channels: d.channels, loud: d.loud };
  return queryOptions({
    queryKey: ["usernotify", "broadcast", "check", req],
    // the answer says whom it counted: the previous one stays on screen while the next is asked, and must not be sent as this one's
    queryFn: async ({ signal }) => ({ ...plain(await userNotify.checkUserBroadcast(req, { signal })), counted: countedOf(req) }),
    placeholderData: keepPreviousData,
  });
};

/** What a broadcast's count depends on: who and by which channels (not the words, not the sound). */
export const countedOf = (d: Pick<BroadcastDraft, "audience" | "ids" | "channels">) => `${d.audience}|${d.audience === "all" ? "" : d.ids.join(",")}|${d.channels}`;

/** How a broadcast fares ("" = the last one: the pause and how the last one ended). While Telegram still has some to send, read every 2 s. */
export const broadcastQuery = (id: string) =>
  queryOptions({
    queryKey: ["usernotify", "broadcast", "summary", id],
    queryFn: async ({ signal }) => plain(await userNotify.getUserBroadcast({ id }, { signal })),
    refetchInterval: (q) => (q.state.data?.pending ? 2000 : false),
  });

/** Sends a broadcast. The refusals are the screen's to say (a link under the text, the pause on the button); the rest is a toast. */
export function useSendBroadcast() {
  const qc = useQueryClient();
  const fail = useFail();
  return useMutation({
    mutationFn: async (d: BroadcastDraft) => plain(await userNotify.sendUserBroadcast({ ...d, ids: d.audience === "all" ? [] : d.ids })),
    onError: (e) => errorCodeOf(e) !== "link" && fail(e),
    onSettled: () => qc.invalidateQueries({ queryKey: ["usernotify", "broadcast"] }),
  });
}
