import { Code, ConnectError } from "@connectrpc/connect";
import { infiniteQueryOptions, queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { isStepUpCancelled, useStepUp } from "@/components/step-up";
import { useToast } from "@/components/ui/toast";
import type {
  ListUserNoticeHistoryResponse,
  ListUserTelegramChatsResponse,
  UserBot,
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
export type SettingValue<S extends "incidents" | "drafts" | "journal"> = Omit<NonNullable<NoticeSettings[S]>, "storedJson">;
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
  const section = <S extends "incidents" | "drafts" | "journal">(name: S) => ({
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
  const setLimit = useMutation({
    ...optimistic<PeopleBot, number>(peopleBotQuery.queryKey, (b, chatLimit) => ({ ...b, chatLimit })),
    mutationFn: async (limit: number) => {
      await userNotify.setUserTelegramChatLimit({ userId: "", limit });
    },
  });
  return { setBot, clearBot, testBot, setKind, resetKinds, setIncidents, setDrafts, setJournal, setLimit };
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
