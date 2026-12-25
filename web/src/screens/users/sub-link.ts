import { queryOptions, useIsMutating, useQuery, useQueryClient, type Query, type QueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { users } from "@/lib/api";

/**
 * The subscription link of a person and the password of their page. `gone`: there was a password before its last change here and there is
 * none now, so it was removed (the row of the person says that later, or not at all when the answer was lost). Without it "" may also mean
 * that the panel asks nobody for a password.
 */
export type SubLink = { url: string; password: string; gone?: boolean };

const linkKey = (userId: string) => ["users", "link", userId];

const isGone = (qc: QueryClient, userId: string) => !!qc.getQueryData<SubLink>(linkKey(userId))?.gone;

/**
 * The people whose link was to be replaced, the replacement failed and nothing was read since: the panel may have made it, and the link sent
 * before may not work. Kept apart from the link, which is forgotten with its last screen: the window opened again must still say so.
 */
const unsure = new WeakMap<QueryClient, Set<string>>();
const unsureOf = (qc: QueryClient) => unsure.get(qc) ?? unsure.set(qc, new Set()).get(qc)!;

/** Asked before a change of the password: whether the person has one, or had one that was removed here. */
export const hadPassword = (qc: QueryClient, userId: string) => !!qc.getQueryData<SubLink>(linkKey(userId))?.password || isGone(qc, userId);

/**
 * The link of a person: one query for every screen, never kept after the screens are gone (it is a secret).
 * `known` is what the panel has just answered (a new person): the value to start with, and nothing is asked while it holds.
 */
const linkQuery = (userId: string, known?: SubLink) =>
  queryOptions({
    queryKey: linkKey(userId),
    queryFn: async ({ signal, client }): Promise<SubLink> => {
      const r = await users.getSubscriptionLink({ userId }, { signal });
      signal.throwIfAborted(); // begun before a replacement: it knows nothing of it
      unsureOf(client).delete(userId);
      return { url: r.url, password: r.pagePassword, gone: !r.pagePassword && isGone(client, userId) };
    },
    gcTime: 0,
    staleTime: 0,
    refetchInterval: 10_000, // as often as the person: a link or a password another admin changed says nothing in the row
    ...(known && { initialData: known, refetchOnMount: (q: Query<SubLink>) => !q.state.data?.url }),
  });

/** The key of a change of the link or of the password alone: while one is under way no screen shows what it is about to replace. */
export const linkChange = (userId: string, what: "link" | "password") => ["users", "link", userId, what];

/** The changes of one person's link and password go one after another: a question left open on another screen may be answered meanwhile. */
export const linkScope = (userId: string) => ({ id: `link:${userId}` });

/** How long an answer with the link stays in memory after its screen is gone (0 would make a request under way spin). */
export const secretGc = 1000;

/**
 * The link and the password of a person as every screen shows them. While a change is under way the old ones are not given ("" for both,
 * or for the password when only it changes): the panel may have replaced them before its answer comes. `ready` is false then, and while
 * they are being read. `replacing`: a new link is on its way; `error`: why there is no link to show; `unsure`: the link sent before
 * may not work (see above). When `pageOpen`
 * (their password was removed) turns, another admin may have removed or brought back the password: what is shown is taken off and read
 * again. `hasPassword` keeps its value, so the words around it do not jump.
 */
export function usePersonLink(userId: string, { known, pageOpen, ...opts }: { known?: SubLink; pageOpen?: boolean; enabled?: boolean; retry?: false } = {}) {
  const q = useQuery({ ...linkQuery(userId, known), ...opts });
  const changing = useIsMutating({ mutationKey: linkKey(userId) }) > 0;
  const replacing = useIsMutating({ mutationKey: linkChange(userId, "link") }) > 0;
  const qc = useQueryClient();
  const seen = useRef(pageOpen);
  useEffect(() => {
    if (seen.current === pageOpen) return;
    seen.current = pageOpen;
    const known = qc.getQueryData<SubLink>(linkKey(userId));
    if (!known || pageOpen === !!known.password) void putLink(qc, userId); // after a change made here the two agree
  }, [qc, userId, pageOpen]);
  const now = q.data ?? { url: "", password: "" };
  // the next reading (one every 10 s) clears the error of a query with no data: the reason stays until there is a link or "Try again".
  // Both are of one person: the same screen may get another one
  const [failed, setFailed] = useState<{ userId: string; error: Error | null }>({ userId, error: null });
  const [retrying, setRetrying] = useState("");
  const error = now.url ? null : (q.error ?? (failed.userId === userId ? failed.error : null));
  if (failed.userId !== userId || failed.error !== error) setFailed({ userId, error });
  return {
    url: replacing ? "" : now.url,
    password: changing ? "" : now.password,
    hasPassword: !!now.password,
    removed: !!now.gone,
    replacing,
    unsure: unsureOf(qc).has(userId),
    ready: !changing && !!now.url,
    error: !changing && retrying !== userId ? error : null,
    retry: () => {
      setRetrying(userId);
      void q.refetch().finally(() => setRetrying((of) => (of === userId ? "" : of)));
    },
  };
}

/**
 * Puts a new link on every screen that shows it; a reading begun before the change must not bring the old one back. Without a link (the
 * change failed, and the panel may have made it all the same) the old one is taken off the screens and read again. `gone`: see SubLink;
 * `replacing`: what failed was a replacement of the link.
 */
export async function putLink(qc: QueryClient, userId: string, link?: SubLink, { gone = isGone(qc, userId), replacing = false } = {}) {
  if (link) unsureOf(qc).delete(userId);
  else if (replacing) unsureOf(qc).add(userId);
  const queryKey = linkKey(userId);
  await qc.cancelQueries({ queryKey });
  if (qc.getQueryState(queryKey)) qc.setQueryData<SubLink>(queryKey, { url: "", password: "", ...link, gone });
  if (!link) void qc.invalidateQueries({ queryKey });
}
