import { useQueryClient } from "@tanstack/react-query";
import type { ListProfilesResponse, ProfileSummary } from "@/gen/mistgate/admin/v1/profile_pb";
import { useT } from "@/i18n";
import { profiles } from "@/lib/api";
import { useIsPhone } from "@/lib/media";
import { shownAs } from "@/lib/series";
import { useInlineOrder } from "../inline-order";
import { profileSnapshotQuery } from "./profiles-data";
import { byProtocol } from "./protocol-meta";

const byShown = (a: ProfileSummary, b: ProfileSummary) => byProtocol(shownAs(a), shownAs(b));

/** Use protocol order, preserving the server's name order within each protocol, for unranked profiles. */
export function sortProfiles(rows: ProfileSummary[], saved: readonly string[] = []): ProfileSummary[] {
  if (!saved.length) return rows.sort(byShown);
  const ranks = new Map<string, number>();
  for (const [i, id] of saved.entries()) ranks.set(id, i);
  return rows.sort((a, b) =>
    (ranks.get(a.id) ?? saved.length) - (ranks.get(b.id) ?? saved.length) || byShown(a, b),
  );
}

function orderRows(data: ListProfilesResponse) {
  const previous = data.savedProfileOrder;
  const defaults = sortProfiles([...data.profiles]);
  const rows = previous.length ? sortProfiles([...defaults], previous) : defaults;
  return { previous, defaults, rows };
}

export function useProfileOrder(onClose: () => void) {
  const t = useT();
  const qc = useQueryClient();
  const phone = useIsPhone();
  const { start, edit } = useInlineOrder({
    phone,
    onClose,
    title: t("pf.order.title"),
    hint: t("pf.order.hint"),
    conflictMessage: t("pf.order.conflict"),
    persist: async (previousProfileIds, profileIds) => {
      await profiles.setProfileOrder({ previousProfileIds, profileIds });
      await qc.cancelQueries({ queryKey: profileSnapshotQuery.queryKey });
      qc.setQueryData(profileSnapshotQuery.queryKey, (current) => current && { ...current, savedProfileOrder: profileIds });
      void qc.invalidateQueries({ queryKey: profileSnapshotQuery.queryKey });
    },
    fetchLatest: async () => {
      await qc.cancelQueries({ queryKey: profileSnapshotQuery.queryKey });
      return orderRows(await qc.fetchQuery({ ...profileSnapshotQuery, staleTime: 0 }));
    },
  });
  return { start: (data: ListProfilesResponse) => start(orderRows(data)), edit };
}
