import { useSyncExternalStore } from "react";
import type { Candidate, RelayMsg } from "@/lib/relay";
import { shownAs } from "@/lib/series";
import { runOne, type Entry, type Run, type RunCtx } from "./relay-run";

// The run of "Make reachable from…" (relay-wizard.tsx) outlives its window: the relays of a run are made and turned on one after another, and the owner may
// close the window and go on. The run lives here, by the exit it is for, and the window and the strip over the ways (relay-strip.tsx) read it. The page
// keeps no timers of its own: a run stops when the panel is closed, and what it left (relays made and checked but off) the strip finds again in the data.

export type JobItem = { c: Candidate; /** The relay of this server through this entry that is there already, off. */ existing?: RelayMsg; /** The port asked for on the entry; none: the panel chooses. */ port?: string };

export type Job = {
  /** Where the store keeps it: the exit's id for a run of the exit's wizard (the default), `batchKey` for one exit of an entry's queue, so two never share a slot. */
  key?: string;
  exitId: string;
  exitName: string;
  exitCc: string;
  entry: Entry;
  /** The servers of the run, in the order they go. */
  items: readonly JobItem[];
  /** The run goes over a bridge: the exit holds the connection to the entry. */
  bridge: boolean;
  runs: Readonly<Record<string, Run>>;
  /** How many servers are finished (on, or said why not). */
  done: number;
  /** How many of those are on. */
  on: number;
  state: "running" | "stopping" | "finished" | "stopped";
};

const jobs = new Map<string, Job>();
const stops = new Set<string>();
const listeners = new Set<() => void>();
let version = 0;
const emit = () => {
  version++;
  listeners.forEach((l) => l());
};
const put = (job: Job) => {
  jobs.set(job.key ?? job.exitId, job);
  emit();
};
/** The slot of one exit of the queue of an entry: the same exit in the queue of another entry, or in its own wizard, is another run. */
export const batchKey = (entryId: string, exitId: string) => `${entryId}>${exitId}`;

/** The run turned on a server that comes to people with the subscription: plain WireGuard does not, its files are handed out by hand. */
export const reachesPeople = (job?: Job) => !!job?.items.some((i) => job.runs[i.c.inboundId]?.tone === "ok" && shownAs(i.c) !== "wg");

export const jobOf = (exitId: string): Job | undefined => jobs.get(exitId);

const watchers = new Map<string, number>();
/** A window is on the run's last step and shows how it goes: the end of the run is no news to tell in a toast. Returns what takes it back. */
export function watch(exitId: string): () => void {
  watchers.set(exitId, (watchers.get(exitId) ?? 0) + 1);
  return () => watchers.set(exitId, Math.max(0, (watchers.get(exitId) ?? 1) - 1));
}
export const isWatched = (exitId: string): boolean => (watchers.get(exitId) ?? 0) > 0;

/** The run for an exit, now: undefined when there is none. */
export function useJob(exitId: string): Job | undefined {
  return useSyncExternalStore(
    (cb) => {
      listeners.add(cb);
      return () => listeners.delete(cb);
    },
    () => jobs.get(exitId),
    () => undefined,
  );
}

/** What the run says when it ends: the window may be closed by then, and the toast is how the owner hears of it. */
export type JobEnd = (job: Job) => void;

/**
 * Starts the run: every server one after another through `runOne`. A second run for the same exit is refused while one goes. `onEnd` is told once,
 * when the last server is through or after "Stop"; the entry in the store stays until `dismissJob`.
 */
export function startJob(ctx: RunCtx, exit: { id: string; name: string; cc: string }, items: readonly JobItem[], bridge: boolean, onEnd?: JobEnd, key: string = exit.id): boolean {
  const live = jobs.get(key);
  if (live && (live.state === "running" || live.state === "stopping")) return false;
  stops.delete(key);
  put({ ...(key === exit.id ? {} : { key }), exitId: exit.id, exitName: exit.name, exitCc: exit.cc, entry: ctx.entry, items, bridge, runs: {}, done: 0, on: 0, state: "running" });
  void (async () => {
    for (const it of items) {
      if (stops.has(key)) break;
      const inbound = it.c.inboundId;
      const ok = await runOne(
        ctx,
        it.c,
        true,
        it.port ?? "",
        (patch) => {
          const job = jobs.get(key);
          if (job) put({ ...job, runs: { ...job.runs, [inbound]: { ...({ leg: "waiting", path: "waiting" } satisfies Run), ...job.runs[inbound], ...patch } } });
        },
        it.existing,
      );
      const job = jobs.get(key)!;
      put({ ...job, done: job.done + 1, on: job.on + (ok ? 1 : 0) });
    }
    const job = jobs.get(key)!;
    const stopped = stops.has(key) && job.done < items.length;
    stops.delete(key);
    put({ ...job, state: stopped ? "stopped" : "finished" });
    // the relays changed on the panel: the lanes and the servers read them again
    await ctx.qc.invalidateQueries({ queryKey: ["relays"] });
    onEnd?.(jobs.get(key)!);
  })();
  return true;
}

/**
 * One server of a run that is over, run again on another port ("Take 8444" when the one asked for was taken): the run is on its way again for
 * the time it takes, and ends as it ended, with this server's new result counted. `existing`: the relay that the run made and could not turn on, to check again.
 */
export function retryItem(ctx: RunCtx, key: string, inboundId: string, port: string, onEnd?: JobEnd, existing?: RelayMsg): void {
  const job = jobs.get(key);
  const it = job?.items.find((i) => i.c.inboundId === inboundId);
  if (!job || !it || job.state !== "finished") return;
  const { [inboundId]: _gone, ...rest } = job.runs;
  void _gone;
  put({ ...job, runs: rest, done: job.done - 1, state: "running" });
  void (async () => {
    const ok = await runOne(
      ctx,
      it.c,
      true,
      port,
      (patch) => {
        const j = jobs.get(key);
        if (j) put({ ...j, runs: { ...j.runs, [inboundId]: { ...({ leg: "waiting", path: "waiting" } satisfies Run), ...j.runs[inboundId], ...patch } } });
      },
      existing ?? it.existing,
    );
    const j = jobs.get(key)!;
    put({ ...j, done: j.done + 1, on: j.on + (ok ? 1 : 0), state: "finished" });
    await ctx.qc.invalidateQueries({ queryKey: ["relays"] });
    onEnd?.(jobs.get(key)!);
  })();
}

/** "Stop": the server that runs is finished, the ones after it are left as they were. */
export function stopJob(key: string): void {
  const job = jobs.get(key);
  if (!job || job.state !== "running") return;
  stops.add(key);
  put({ ...job, state: "stopping" });
}

/** The window was closed over a run that is over, or the run was heard of in a toast: it goes. */
export function dismissJob(key: string): void {
  const job = jobs.get(key);
  if (!job || job.state === "running" || job.state === "stopping") return;
  jobs.delete(key);
  emit();
}

// ---- the queue of an entry: several exits through one entry, one after another

/** One exit of the queue: its servers, and whether they go over a bridge. */
export type BatchPart = { exit: { id: string; name: string; cc: string }; items: readonly JobItem[]; bridge: boolean };

/**
 * The entry's wizard ("Carry more nodes through…") sends several exits through one entry. The exits go strictly one by one, each as a `Job` of its own
 * (the next starts when the one before it has ended: the entry's forward settings are not changed two at a time). The queue lives here like the jobs, by
 * the entry, so the window may be closed over it; how far it is comes from the jobs of the parts before `at`.
 */
export type Batch = {
  entry: Entry;
  parts: readonly BatchPart[];
  /** The part that goes now; `parts.length` when every one has gone. */
  at: number;
  /** "stopping": the server that runs is finished, the parts after it do not start. */
  state: "running" | "stopping" | "finished" | "stopped";
  /** The exits that did not start: a run of their own through this entry (from the exit's wizard) was going. */
  skipped: readonly string[];
};

const batches = new Map<string, Batch>();
const putBatch = (b: Batch) => {
  batches.set(b.entry.id, b);
  emit();
};

export const batchOf = (entryId: string): Batch | undefined => batches.get(entryId);

/** The queue of an entry, now. It re-reads when a job of it moves too: read `jobOf` for the parts while drawing. */
export function useBatch(entryId: string): Batch | undefined {
  useSyncExternalStore(
    (cb) => {
      listeners.add(cb);
      return () => listeners.delete(cb);
    },
    () => version,
    () => 0,
  );
  return batches.get(entryId);
}

/** The job a part of the queue has now: none while it waits for its turn (an old job of the same exit is not its). */
export const partJob = (b: Batch, i: number): Job | undefined => (i <= b.at && !b.skipped.includes(b.parts[i]!.exit.id) ? jobs.get(batchKey(b.entry.id, b.parts[i]!.exit.id)) : undefined);

/** How far the queue is: the servers in all, the ones finished and the ones on, and the exits with something on. */
export function batchStats(b: Batch): { n: number; done: number; on: number; exitsOn: number } {
  let n = 0;
  let done = 0;
  let on = 0;
  let exitsOn = 0;
  b.parts.forEach((p, i) => {
    const j = partJob(b, i);
    if (!b.skipped.includes(p.exit.id)) n += p.items.length;
    done += j?.done ?? 0;
    on += j?.on ?? 0;
    if ((j?.on ?? 0) > 0) exitsOn++;
  });
  return { n, done, on, exitsOn };
}

/**
 * Starts the queue: the parts go one after another, each through `startJob`. A second queue for the same entry is refused while one goes. `onEnd` is told
 * once, when the last part has ended or after "Stop"; the queue stays until `dismissBatch`. A part whose exit has a run of its own going (started in the
 * exit's wizard) is passed by.
 */
export function startBatch(ctx: RunCtx, parts: readonly BatchPart[], onEnd?: (b: Batch) => void): void {
  const id = ctx.entry.id;
  const live = batches.get(id);
  if (live && (live.state === "running" || live.state === "stopping")) return;
  putBatch({ entry: ctx.entry, parts, at: 0, state: "running", skipped: [] });
  const advance = (): void => {
    const b = batches.get(id);
    if (!b) return;
    const over = b.at >= b.parts.length;
    if (over || b.state === "stopping") {
      // the last part cut short by "Stop" is a stop too
      putBatch({ ...b, state: over && (b.state !== "stopping" || partJob(b, b.at - 1)?.state !== "stopped") ? "finished" : "stopped" });
      onEnd?.(batches.get(id)!);
      return;
    }
    const p = b.parts[b.at]!;
    const step = () => {
      const c = batches.get(id);
      if (c) putBatch({ ...c, at: c.at + 1 });
      advance();
    };
    const own = jobs.get(p.exit.id);
    const busy = !!own && own.entry.id === id && (own.state === "running" || own.state === "stopping");
    if (busy || !startJob(ctx, p.exit, p.items, p.bridge, step, batchKey(id, p.exit.id))) {
      putBatch({ ...b, skipped: [...b.skipped, p.exit.id] });
      step();
    }
  };
  advance();
}

/** "Stop" of the queue: the server that runs is finished, the queue is dropped (the parts after it never start). */
export function stopBatch(entryId: string): void {
  const b = batches.get(entryId);
  if (!b || b.state !== "running") return;
  putBatch({ ...b, state: "stopping" });
  const p = b.parts[b.at];
  if (p) stopJob(batchKey(entryId, p.exit.id));
}

/**
 * The window was closed over a queue that is over, or it was heard of in a toast: it goes, with the runs of its parts. A server run again after the end
 * ("Check once more") keeps the queue: it is left until that run is over (its end says the news and dismisses it then).
 */
export function dismissBatch(entryId: string): void {
  const b = batches.get(entryId);
  if (!b || b.state === "running" || b.state === "stopping") return;
  if (b.parts.some((_, i) => partJob(b, i)?.state === "running")) return;
  b.parts.forEach((p, i) => partJob(b, i) && dismissJob(batchKey(entryId, p.exit.id)));
  batches.delete(entryId);
  emit();
}

/** Development and tests: a queue in the state a scene wants (its jobs through `setJob`), or none. */
export function setBatch(batch: Batch | undefined, entryId?: string): void {
  if (batch) batches.set(batch.entry.id, batch);
  else if (entryId) batches.delete(entryId);
  else batches.clear();
  emit();
}

/** Development and tests: a run in the state a scene wants, or none. */
export function setJob(job: Job | undefined, key?: string): void {
  if (job) jobs.set(job.key ?? job.exitId, job);
  else if (key) jobs.delete(key);
  else jobs.clear();
  stops.clear();
  emit();
}
