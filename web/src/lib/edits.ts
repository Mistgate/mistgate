import { useRef, useState } from "react";
import { useUnsaved } from "./unsaved";

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);
const where = <T extends object>(o: Partial<T>, keep: (k: keyof T, v: unknown) => boolean) => Object.fromEntries(Object.entries(o).filter(([k, v]) => keep(k as keyof T, v))) as Partial<T>;

/**
 * A form over what the server holds: only the fields edited here are kept, the rest follow the server. A form left open for
 * a long time then neither shows nor sends back what someone else has changed since.
 */
export function useEdits<T extends object>(server: T, initial: Partial<T> = {}) {
  const [edits, setEdits] = useState(initial);
  // what is on its way to the server: until it answers, that is what a field typed back has to differ from
  const sending = useRef<Partial<T>>({});
  const value: T = { ...server, ...edits };
  const dirty = !same(value, server);
  useUnsaved(dirty);
  return {
    value,
    edits,
    /** Is anything here different from what the server holds? */
    dirty,
    set: (patch: Partial<T>) => setEdits((old) => where<T>({ ...old, ...patch }, (k, v) => !same(v, k in sending.current ? sending.current[k] : server[k]))),
    reset: () => setEdits({}),
    /** A save of `values`: once it has gone through they are the server's; what was typed while it was on the way stays. */
    async send<R>(values: Partial<T>, save: () => Promise<R>): Promise<R> {
      sending.current = values;
      try {
        const result = await save();
        setEdits((old) => where<T>(old, (k, v) => !(k in values) || !same(v, values[k])));
        return result;
      } finally {
        sending.current = {};
      }
    },
  };
}
