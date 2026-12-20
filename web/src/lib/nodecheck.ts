import { Code, ConnectError } from "@connectrpc/connect";
import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import type {
  CheckSource as NodeCheckSource,
  CheckState,
  GetFleetChecksResponse,
  GetIpRegionResponse,
  GetLatencyMapResponse,
  GetNodeSpeedResponse,
  GetSiteAccessResponse,
  GetTspuMatrixResponse,
  RunNodeCheckResponse,
} from "@/gen/mistgate/nodecheck/v1/nodecheck_pb";
import { nodeCheck } from "./api";
import { plain, type Plain } from "./plain";

// What a node looks like from outside (nodecheck.proto): the IP region, the sites it opens, the port from Russia, the latencies and the
// fleet table. Every read answers a `CheckState` head; a check that is not built yet answers Unimplemented, and the page reads that as
// "never run" (a result of null), the way the panel's own fleet summary does. Query keys sit under "nodecheck".

export type Head = Plain<CheckState>;
export type IpRegion = Plain<GetIpRegionResponse>;
export type SiteAccess = Plain<GetSiteAccessResponse>;
export type Matrix = Plain<GetTspuMatrixResponse>;
export type Latency = Plain<GetLatencyMapResponse>;
export type Speed = Plain<GetNodeSpeedResponse>;
export type SpeedRun = Speed["history"][number];
export type Fleet = Plain<GetFleetChecksResponse>;
export type FleetRow = Fleet["rows"][number];
export type Vantage = Matrix["sites"][number];
export type PortSummary = Matrix["summary"][number];
export type LatencyGroup = Latency["groups"][number];

/** The address family of a check: IPv4 is the first and the default. */
export type Family = 4 | 6;
/** The checks a hand can start (RunNodeCheck); the others come on the panel's schedule. */
export type RunnableCheck = "ip_region" | "site_reach" | "node_speed";

/** The window of the latency map, in hours: 1 h, 24 h, 7 d. */
export const latencyWindows = [1, 24, 168] as const;
export type LatencyWindow = (typeof latencyWindows)[number];

/** A read the panel does not answer yet (Unimplemented) is "not built": null, not an error. */
async function orNull<T>(call: Promise<T>): Promise<Plain<T> | null> {
  try {
    return plain(await call);
  } catch (e) {
    if (ConnectError.from(e).code === Code.Unimplemented) return null;
    throw e;
  }
}

/** A check that is queued or running is looked at again soon; a settled one on the slow beat of the page. */
const every = (settled: number) => (q: { state: { data?: { head?: Head } | { results: { head?: Head }[] } | { rows: FleetRow[] } | null } }) => {
  const d = q.state.data;
  const heads = d && "head" in d ? [d.head] : d && "results" in d ? d.results.map((r) => r.head) : [];
  return heads.some((h) => h && (h.state === "queued" || h.state === "running")) ? 4_000 : settled;
};

export const ipRegionQuery = (nodeId: string) =>
  queryOptions({
    queryKey: ["nodecheck", nodeId, "ip"],
    queryFn: ({ signal }) => orNull(nodeCheck.getIpRegion({ nodeId }, { signal })),
    refetchInterval: every(60_000),
    retry: false,
  });

export const siteAccessQuery = (nodeId: string) =>
  queryOptions({
    queryKey: ["nodecheck", nodeId, "sites"],
    queryFn: ({ signal }) => orNull(nodeCheck.getSiteAccess({ nodeId }, { signal })),
    refetchInterval: every(60_000),
    retry: false,
  });

export const matrixQuery = (nodeId: string, family: Family) =>
  queryOptions({
    queryKey: ["nodecheck", nodeId, "tspu", family],
    queryFn: ({ signal }) => orNull(nodeCheck.getTspuMatrix({ nodeId, family }, { signal })),
    refetchInterval: every(60_000),
    retry: false,
  });

export const latencyQuery = (nodeId: string, family: Family, hours: LatencyWindow) =>
  queryOptions({
    queryKey: ["nodecheck", nodeId, "ping", family, hours],
    queryFn: ({ signal }) => orNull(nodeCheck.getLatencyMap({ nodeId, family, hours }, { signal })),
    refetchInterval: every(60_000),
    retry: false,
  });

/** The weekly speed to the fleet's own node in Russia and its history (GetNodeSpeed); a run that is queued or going is looked at every 4 s. */
export const nodeSpeedQuery = (nodeId: string, weeks = 12) =>
  queryOptions({
    queryKey: ["nodecheck", nodeId, "speed", weeks],
    queryFn: ({ signal }) => orNull(nodeCheck.getNodeSpeed({ nodeId, weeks }, { signal })),
    refetchInterval: every(60_000),
    retry: false,
  });

export const fleetChecksQuery = queryOptions({
  queryKey: ["nodecheck", "fleet"],
  queryFn: ({ signal }) => orNull(nodeCheck.getFleetChecks({}, { signal })),
  refetchInterval: 60_000,
  retry: false,
});

/** What RunNodeCheck answers: queued or running, or why not (the error is one of the proto's codes). */
export type RunResult = Plain<RunNodeCheckResponse>;

/** "Check": the owner starts one check of one node (RunNodeCheck is the owner's; an API token cannot). The reads of the node are asked again. */
export function useRunCheck(nodeId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (check: RunnableCheck): Promise<RunResult> => {
      try {
        return plain(await nodeCheck.runNodeCheck({ nodeId, check }));
      } catch (e) {
        // a panel that does not run the check yet says so with Unimplemented: the same word as a check the proto names but does not run
        if (ConnectError.from(e).code === Code.Unimplemented) return { state: "", error: "unsupported_check", retryAfterS: 0 };
        throw e;
      }
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: ["nodecheck"] }),
  });
}

export type CheckSource = Plain<NodeCheckSource>;

/** The external services the checks call, each with the owner's switch (GetCheckSources: every admin reads it). */
export const checkSourcesQuery = queryOptions({
  queryKey: ["nodecheck", "sources"],
  queryFn: async ({ signal }) => plain(await nodeCheck.getCheckSources({}, { signal })),
  retry: false,
});

/**
 * Switches one service on or off (SetCheckSource: the owner's, no step-up). The list takes the answer as it is; the reads of the checks are
 * asked again, since the panel lays the switches over the stored results at once. Use mutateAsync: several switches may be in flight together.
 */
export function useSetCheckSource() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (s: { check: string; id: string; enabled: boolean }) => plain(await nodeCheck.setCheckSource(s)),
    onSuccess: ({ source }) => {
      if (!source) return;
      qc.setQueryData(checkSourcesQuery.queryKey, (old) => old && { ...old, sources: old.sources.map((x) => (x.check === source.check && x.id === source.id ? source : x)) });
      void qc.invalidateQueries({ queryKey: ["nodecheck"], predicate: (q) => q.queryKey[1] !== "sources" });
    },
  });
}

/** The newest finish among the heads: when the page last had a result. 0 for none. */
export const lastFinished = (heads: readonly (Head | undefined)[]) => Math.max(0, ...heads.map((h) => h?.finishedUnix ?? 0));
