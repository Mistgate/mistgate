import { queryOptions, type QueryClient } from "@tanstack/react-query";
import { users } from "@/lib/api";

/** The subscription link of a person and the password of their page. */
export type SubLink = { url: string; password: string };

const linkKey = (userId: string) => ["users", "link", userId];

/**
 * The link of a person: every screen that shows it reads this one query, never kept after the screens are gone (it is a secret).
 * `known` is what the panel has just answered (a new person): the value to start with, and nothing is asked until something changes.
 */
export const linkQuery = (userId: string, known?: SubLink) =>
  queryOptions({
    queryKey: linkKey(userId),
    queryFn: async ({ signal }): Promise<SubLink> => {
      const r = await users.getSubscriptionLink({ userId }, { signal });
      return { url: r.url, password: r.pagePassword };
    },
    gcTime: 0,
    staleTime: 0,
    ...(known && { initialData: known, refetchOnMount: false }),
  });

/** The changes of one person's link and password go one after another, so the answer that comes last is the one that holds. */
export const linkScope = (userId: string) => ({ id: `link:${userId}` });

/**
 * Puts a new link on every screen that shows it; a reading begun before the change must not bring the old one back. Without a link (the
 * change failed, and the panel may have made it all the same) the old one is taken off the screens and read again.
 */
export async function putLink(qc: QueryClient, userId: string, link?: SubLink) {
  const queryKey = linkKey(userId);
  await qc.cancelQueries({ queryKey });
  if (qc.getQueryState(queryKey)) qc.setQueryData<SubLink>(queryKey, link ?? { url: "", password: "" });
  if (!link) void qc.invalidateQueries({ queryKey });
}
