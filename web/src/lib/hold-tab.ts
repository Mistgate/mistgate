import { Code, ConnectError } from "@connectrpc/connect";
import { auth } from "./api";

/** Work that only this page can finish (one call after another): while it runs, closing or reloading the tab asks first. */
export async function holdTab<T>(work: () => Promise<T>): Promise<T> {
  const ask = (e: BeforeUnloadEvent) => e.preventDefault();
  window.addEventListener("beforeunload", ask);
  try {
    return await work();
  } finally {
    window.removeEventListener("beforeunload", ask);
  }
}

/**
 * A check to make before each write of a run that goes on without its screen: the same person must still be signed in.
 * Another tab can end the session or sign someone else in (the cookie is shared). Throws Unauthenticated when not.
 */
export function samePerson(id: string | undefined) {
  return async () => {
    let now: string | undefined;
    try {
      now = (await auth.me({})).admin?.id;
    } catch (e) {
      if (ConnectError.from(e).code === Code.Unauthenticated) throw e;
      return; // the network: the write itself will say
    }
    id ??= now;
    if (now !== undefined && now !== id) throw new ConnectError("not signed in", Code.Unauthenticated);
  };
}

/** A failed read of a run that ends the following: signed out, or what is followed is gone. Anything else is just no news. */
export const readIsOver = (e: unknown) => [Code.Unauthenticated, Code.PermissionDenied, Code.NotFound].includes(ConnectError.from(e).code);
