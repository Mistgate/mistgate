import { useState } from "react";

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/**
 * A form over what the server holds: only the fields edited here are kept, the rest follow the server. A form left open for
 * a long time then neither shows nor sends back what someone else has changed since.
 */
export function useEdits<T extends object>(server: T, initial: Partial<T> = {}) {
  const [edits, setEdits] = useState(initial);
  const value: T = { ...server, ...edits };
  return {
    value,
    edits,
    /** Is anything here different from what the server holds? */
    dirty: !same(value, server),
    set: (patch: Partial<T>) =>
      setEdits((old) => Object.fromEntries(Object.entries({ ...old, ...patch }).filter(([k, v]) => !same(v, server[k as keyof T]))) as Partial<T>),
    reset: () => setEdits({}),
  };
}
