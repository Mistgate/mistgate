import { Code, ConnectError } from "@connectrpc/connect";
import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { isStepUpCancelled, useStepUp } from "@/components/step-up";
import { useToast } from "@/components/ui/toast";
import type { UserBot, UserDraftSettings, UserIncidentSettings, UserNoticeKind, UserNoticeSettings, UserNoticeValues } from "@/gen/mistgate/usernotify/v1/usernotify_pb";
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
] as const;

/** The server's code of a failed call ("" for anything else). */
export const errorCodeOf = (e: unknown) => ConnectError.from(e).rawMessage;

/** A failed call as one sentence: the codes of this service are worded here, the rest goes through errorText. */
export function peopleNotifyErrorText(e: unknown, t: T): string {
  const c = ConnectError.from(e);
  if (c.code !== Code.PermissionDenied && (codes as readonly string[]).includes(c.rawMessage)) return t(`pn.err.${c.rawMessage}` as MessageKey);
  return errorText(e, t);
}

export function usePeopleNotifyActions() {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const guard = useStepUp();
  const refreshBot = () => qc.invalidateQueries({ queryKey: peopleBotQuery.queryKey });
  const refreshSettings = () => qc.invalidateQueries({ queryKey: noticeSettingsQuery.queryKey });
  const fail = (e: unknown) => {
    if (!isStepUpCancelled(e)) toast.error(peopleNotifyErrorText(e, t));
  };

  // The token form says what went wrong under the field itself: no toast here.
  const setBot = useMutation({
    mutationFn: async (token: string) => plain(await guard(() => userNotify.setUserBot({ token }))),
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

  // A kind changes on the screen at once; the server's answer replaces it, a refusal brings the stored one back.
  const setKind = useMutation({
    mutationFn: async ({ kind, patch }: { kind: string; patch: KindPatch }) => plain(await userNotify.setUserNoticeKind({ kind, ...patch })),
    onMutate: ({ kind, patch }) =>
      qc.setQueryData<NoticeSettings>(noticeSettingsQuery.queryKey, (s) => s && { ...s, kinds: s.kinds.map((k) => (k.kind === kind && k.value ? { ...k, value: { ...k.value, ...patch } } : k)) }),
    onSuccess: (k) => qc.setQueryData<NoticeSettings>(noticeSettingsQuery.queryKey, (s) => s && { ...s, kinds: s.kinds.map((o) => (o.kind === k.kind ? k : o)) }),
    onError: (e) => {
      fail(e);
      void refreshSettings();
    },
  });
  const settingsFail = (e: unknown) => {
    fail(e);
    void refreshSettings();
  };
  // "Restore defaults · N": every changed kind in one call, each against the stored value it was read with.
  const resetKinds = useMutation({
    mutationFn: async (kinds: NoticeKind[]) => {
      await userNotify.applyUserNoticeChanges({ kinds: kinds.map((k) => ({ patch: { kind: k.kind }, toDefault: true, storedJson: k.storedJson })) });
    },
    onSuccess: () => toast(t("pn.kinds.resetDone")),
    onError: settingsFail,
    onSettled: refreshSettings,
  });
  // The failures, the drafts and the journal show the new value at once too; the read after the call brings the new stored_json.
  const shown = (patch: Partial<NoticeSettings>) => qc.setQueryData<NoticeSettings>(noticeSettingsQuery.queryKey, (s) => s && { ...s, ...patch });
  const setIncidents = useMutation({
    mutationFn: async ({ value, storedJson }: { value: IncidentSettings; storedJson: string }) => {
      await userNotify.applyUserNoticeChanges({ incidents: { value, storedJson } });
    },
    onMutate: ({ value, storedJson }) => shown({ incidents: { ...value, storedJson } }),
    onError: settingsFail,
    onSettled: refreshSettings,
  });
  const setDrafts = useMutation({
    mutationFn: async ({ value, storedJson }: { value: DraftSettings; storedJson: string }) => {
      await userNotify.applyUserNoticeChanges({ drafts: { value, storedJson } });
    },
    onMutate: ({ value, storedJson }) => shown({ drafts: { ...value, storedJson } }),
    onError: settingsFail,
    onSettled: refreshSettings,
  });
  const setJournal = useMutation({
    mutationFn: async ({ days, storedJson }: { days: number; storedJson: string }) => {
      await userNotify.applyUserNoticeChanges({ journal: { value: { days }, storedJson } });
    },
    onMutate: ({ days, storedJson }) => shown({ journal: { days, storedJson } }),
    onError: settingsFail,
    onSettled: refreshSettings,
  });
  const setLimit = useMutation({
    mutationFn: async (limit: number) => {
      await userNotify.setUserTelegramChatLimit({ userId: "", limit });
    },
    onMutate: (chatLimit) => qc.setQueryData<PeopleBot>(peopleBotQuery.queryKey, (b) => b && { ...b, chatLimit }),
    onError: fail,
    onSettled: refreshBot,
  });
  return { setBot, clearBot, testBot, setKind, resetKinds, setIncidents, setDrafts, setJournal, setLimit };
}
