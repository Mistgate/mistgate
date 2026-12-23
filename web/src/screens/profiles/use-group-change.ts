import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useToast } from "@/components/ui/toast";
import { useT } from "@/i18n";
import { groups as groupsApi } from "@/lib/api";
import { errorText } from "@/lib/errors";
import { useTx } from "@/screens/users/t";

/** What changes with who gets a profile: the groups, the people and their subscriptions, the profiles' own counts. */
export function useGroupsRefresh() {
  const qc = useQueryClient();
  return () => Promise.all(["groups", "users", "subs", "profiles"].map((k) => qc.invalidateQueries({ queryKey: [k] })));
}

/** Gives a profile to a group, or takes it back (UpdateGroup). This one profile alone is named: what else changed in the group stays. */
export function useGroupChange() {
  const t = useTx();
  const tt = useT();
  const toast = useToast();
  const refresh = useGroupsRefresh();
  return useMutation({
    mutationFn: (p: { g: { id: string; name: string }; profileId: string; add: boolean }) => groupsApi.updateGroup({ groupId: p.g.id, ...(p.add ? { addProfileIds: [p.profileId] } : { removeProfileIds: [p.profileId] }) }),
    onSuccess: async (_, p) => {
      await refresh();
      toast(t(p.add ? "where.addedToGroup" : "ps.pp.removed", { group: p.g.name }));
    },
    onError: (e) => toast.error(errorText(e, tt)),
  });
}
