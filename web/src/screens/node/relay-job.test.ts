import { QueryClient } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Candidate } from "@/lib/relay";
import { batchKey, batchOf, batchStats, dismissBatch, jobOf, partJob, setBatch, setJob, startBatch, startJob, stopBatch } from "./relay-job";
import { runOne } from "./relay-run";

// The store of the runs: the queue of an entry and the run of an exit's own wizard do not share a slot, and a part that did not start is said so.

vi.mock("./relay-run", () => ({ runOne: vi.fn() }));
const run = vi.mocked(runOne);

const entry = (id: string) => ({ id, name: id.slice(4), cc: "RU" });
const exit = (id: string) => ({ id, name: id.slice(4), cc: "DE" });
const item = (exitId: string, n = 1) => Array.from({ length: n }, (_, i) => ({ c: { inboundId: `inb_${exitId}_${i}`, nodeId: exitId, nodeName: exitId.slice(4), network: "tcp", port: 2053 } as unknown as Candidate }));
const ctx = (id: string) => ({ t: ((k: string) => k) as never, qc: new QueryClient(), entry: entry(id), hours: 12, way: "auto" as const });
const hold = () => {
  let release: (ok: boolean) => void = () => {};
  const p = new Promise<boolean>((r) => (release = r));
  return { p, release };
};
const settle = () => new Promise((r) => setTimeout(r, 0));

afterEach(() => {
  run.mockReset();
  setJob(undefined);
  setBatch(undefined);
});

describe("the queues of two entries over one exit", () => {
  it("each keeps its own results; the exit's own run is another slot", async () => {
    const a = hold();
    const b = hold();
    run.mockImplementationOnce(() => a.p).mockImplementationOnce(() => b.p);
    startBatch(ctx("nod_e1"), [{ exit: exit("nod_x"), items: item("nod_x"), bridge: false }]);
    startBatch(ctx("nod_e2"), [{ exit: exit("nod_x"), items: item("nod_x"), bridge: false }]);
    expect(batchStats(batchOf("nod_e1")!).n).toBe(1);
    expect(batchStats(batchOf("nod_e2")!).n).toBe(1);
    expect(partJob(batchOf("nod_e1")!, 0)?.entry.id).toBe("nod_e1");
    expect(partJob(batchOf("nod_e2")!, 0)?.entry.id).toBe("nod_e2");
    expect(jobOf("nod_x")).toBeUndefined();
    a.release(true);
    await settle();
    expect(batchStats(batchOf("nod_e1")!)).toMatchObject({ done: 1, on: 1 });
    expect(batchStats(batchOf("nod_e2")!)).toMatchObject({ done: 0, on: 0 });
    b.release(false);
    await settle();
    expect(batchStats(batchOf("nod_e1")!)).toMatchObject({ done: 1, on: 1 });
    expect(batchStats(batchOf("nod_e2")!)).toMatchObject({ done: 1, on: 0 });
    // the window of one entry going away takes nothing of the other
    dismissBatch("nod_e1");
    expect(partJob(batchOf("nod_e2")!, 0)?.done).toBe(1);
  });

  it("the exit's own wizard run and a queue over the same exit go side by side", async () => {
    const a = hold();
    const b = hold();
    run.mockImplementationOnce(() => a.p).mockImplementationOnce(() => b.p);
    expect(startJob(ctx("nod_e1"), exit("nod_x"), item("nod_x"), false)).toBe(true);
    startBatch(ctx("nod_e2"), [{ exit: exit("nod_x"), items: item("nod_x"), bridge: false }]);
    expect(jobOf("nod_x")?.entry.id).toBe("nod_e1");
    expect(partJob(batchOf("nod_e2")!, 0)?.entry.id).toBe("nod_e2");
    expect(batchOf("nod_e2")!.skipped).toEqual([]);
    a.release(true);
    b.release(true);
    await settle();
    expect(jobOf("nod_x")?.state).toBe("finished");
    expect(batchOf("nod_e2")!.state).toBe("finished");
  });
});

describe("a part that did not start", () => {
  it("is passed by when the exit's own run through this entry goes, named, and not counted among the servers", async () => {
    const a = hold();
    run.mockImplementationOnce(() => a.p).mockResolvedValue(true);
    expect(startJob(ctx("nod_e1"), exit("nod_x"), item("nod_x", 2), false)).toBe(true);
    startBatch(ctx("nod_e1"), [
      { exit: exit("nod_x"), items: item("nod_x", 2), bridge: false },
      { exit: exit("nod_y"), items: item("nod_y", 1), bridge: false },
    ]);
    await settle();
    const b = batchOf("nod_e1")!;
    expect(b.skipped).toEqual(["nod_x"]);
    expect(b.state).toBe("finished");
    expect(partJob(b, 0)).toBeUndefined();
    // only y's server counts, and it is all done: the bar can reach its end
    expect(batchStats(b)).toMatchObject({ n: 1, done: 1, on: 1, exitsOn: 1 });
    a.release(true);
    await settle();
  });

  it("Stop of the queue stops the part's own slot", async () => {
    const a = hold();
    run.mockImplementationOnce(() => a.p);
    startBatch(ctx("nod_e1"), [{ exit: exit("nod_x"), items: item("nod_x", 2), bridge: false }]);
    stopBatch("nod_e1");
    expect(partJob(batchOf("nod_e1")!, 0)?.state).toBe("stopping");
    a.release(true);
    await settle();
    expect(batchOf("nod_e1")!.state).toBe("stopped");
    expect(run).toHaveBeenCalledTimes(1);
    expect(jobOf(batchKey("nod_e1", "nod_x"))).toBeDefined();
  });
});
