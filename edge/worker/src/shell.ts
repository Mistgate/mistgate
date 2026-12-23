// The pure parts of the Worker shell: the fetch contract of mgPanel.fetch (cmd/mistgate-edge), the static-asset reader
// and the init de-duplication. Nothing here touches the wasm, so it runs under plain Node in the tests.

import type { Limiter } from "./limiter";
import type { LimitReply } from "./limitmath";
import type { NodeLink } from "./nodelink";
import type { Provisioner } from "./provisioner";

/** Header pairs keep repeated names (Set-Cookie) as separate entries. */
export type HeaderPairs = [string, string][];

export interface FetchRequest {
  method: string;
  url: string;
  headers: HeaderPairs;
  body: Uint8Array | null;
}

export interface FetchResponse {
  status: number;
  headers: HeaderPairs;
  body: Uint8Array;
  waitUntil: Promise<void>;
}

/** A Go panel link result may carry work that must outlive the current request. */
export type WaitUntilOutput = Record<string, unknown> & { waitUntil?: Promise<void> };

/** Moves after-response work to the Worker context without sending its promise over the PanelLink RPC. */
export function detachWaitUntil<T extends WaitUntilOutput>(out: T, ctx: Pick<ExecutionContext, "waitUntil">): Omit<T, "waitUntil"> {
  const { waitUntil, ...result } = out;
  if (waitUntil !== undefined) ctx.waitUntil(waitUntil);
  return result;
}

/**
 * The panel only accepts absolute https URLs. Cloudflare terminates TLS, so a Worker request is https in production;
 * a local `wrangler dev` may be plain http, and the panel (cookies, origin checks) must see the same shape.
 */
export function panelURL(raw: string): string {
  const url = new URL(raw);
  url.protocol = "https:";
  return url.href;
}

/**
 * The most body any panel route reads (the agent's 4 MiB frame cap is the largest Go limit; a decoy upload is 3 MiB). A
 * longer body is refused while it streams in, before the isolate holds it twice (JS, then Go).
 */
export const MAX_BODY_BYTES = 4 << 20;

export class BodyTooLarge extends Error {
  constructor() {
    super("request body too large");
  }
}

async function readBody(body: ReadableStream<Uint8Array>): Promise<Uint8Array> {
  const chunks: Uint8Array[] = [];
  let size = 0;
  for await (const chunk of body) {
    size += chunk.byteLength;
    if (size > MAX_BODY_BYTES) throw new BodyTooLarge(); // leaving the loop cancels the stream
    chunks.push(chunk);
  }
  const out = new Uint8Array(size);
  let at = 0;
  for (const chunk of chunks) {
    out.set(chunk, at);
    at += chunk.byteLength;
  }
  return out;
}

/** Throws BodyTooLarge for a body over MAX_BODY_BYTES. */
export async function toFetchRequest(request: Request): Promise<FetchRequest> {
  if (Number(request.headers.get("Content-Length") ?? 0) > MAX_BODY_BYTES) throw new BodyTooLarge();
  return {
    method: request.method,
    url: panelURL(request.url),
    headers: Array.from(request.headers.entries()),
    body: request.body === null ? null : await readBody(request.body),
  };
}

const NULL_BODY_STATUS = new Set([101, 204, 205, 304]);

export function toResponse(response: FetchResponse): Response {
  const headers = new Headers();
  for (const [name, value] of response.headers) headers.append(name, value);
  const body = NULL_BODY_STATUS.has(response.status) ? null : response.body;
  // The panel already encodes what it compresses (Connect answers gzip when the client accepts it) and says so in
  // Content-Encoding; "manual" stops the Workers runtime from encoding that body a second time.
  return new Response(body, { status: response.status, headers, encodeBody: "manual" });
}

/** The header of the panel's answer to an agent link upgrade (fleet.LinkMarkerHeader). */
export const LINK_MARKER = "x-mistgate-link";
const NODE_ID_PATTERN = /^nod_[a-z2-7]{26}$/;

/**
 * The panel cannot hold a WebSocket, so it answers an agent link upgrade with 204 and the node's id instead of upgrading.
 * The original request, upgrade headers and all, then goes to the NodeLink object named by that id; the object takes the
 * node id from its own name, never from the request. Its response (the 101) is the answer, and the marker never reaches
 * the client. Undefined for any other panel answer.
 */
export function forwardLink(ns: DurableObjectNamespace<NodeLink>, request: Request, answer: FetchResponse): Promise<Response> | undefined {
  const id = answer.status === 204 ? answer.headers.find(([name]) => name.toLowerCase() === LINK_MARKER)?.[1] : undefined;
  if (!id) return undefined;
  if (!NODE_ID_PATTERN.test(id)) return Promise.resolve(new Response("Not Found", { status: 404 }));
  return ns.get(ns.idFromName(id)).fetch(request);
}

const LOOPBACK_HOSTS = new Set(["127.0.0.1", "localhost", "[::1]"]);
const RELEASE_HOSTS = new Set(["github.com", "api.github.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com"]);
const MAX_ASSET_REDIRECTS = 3;

function isReleaseURL(url: URL): boolean {
  return url.protocol === "https:" && url.username === "" && url.password === "" && (!url.port || url.port === "443") && RELEASE_HOSTS.has(url.hostname.toLowerCase());
}

function isLoopbackURL(url: URL): boolean {
  return url.protocol === "http:" && LOOPBACK_HOSTS.has(url.hostname);
}

function isRedirect(status: number): boolean {
  return status === 301 || status === 302 || status === 303 || status === 307 || status === 308;
}

/** The header of the panel's answer to a node update download (fleet.AssetMarkerHeader): the release asset's URL. */
export const ASSET_MARKER = "x-mistgate-asset";

/**
 * The panel checked a node's download token and answers a node update download with 204 and the release asset's URL instead
 * of the bytes. The Worker fetches that URL (following GitHub's redirect to the signed asset host) and returns the stream
 * unchanged: no JS touches the bytes and nothing is buffered. Upstream gets only Range (resume), User-Agent and
 * Accept-Encoding: identity (so ranges are byte ranges of the file itself); no Authorization, no cookies. 200 and 206 pass
 * with their length headers, 416 stays 416, anything else is 502. The node checks size and SHA-256 itself. Redirects are
 * followed manually and only to the GitHub hosts accepted by the panel. The marker never reaches the client. Undefined for
 * any other panel answer.
 */
export function forwardAsset(request: FetchRequest, answer: FetchResponse, fetchUpstream: (url: URL, init: RequestInit) => Promise<Response> = fetch): Promise<Response> | undefined {
  const marker = answer.status === 204 ? answer.headers.find(([name]) => name.toLowerCase() === ASSET_MARKER)?.[1] : undefined;
  if (!marker) return undefined;
  return (async () => {
    let url: URL;
    try {
      url = new URL(marker);
    } catch {
      return new Response("Bad Gateway", { status: 502 });
    }
    // The local e2e fake release uses loopback HTTP; deployed release downloads use the hosts trusted by the panel.
    if (!isReleaseURL(url) && !isLoopbackURL(url)) return new Response("Bad Gateway", { status: 502 });
    const headers = new Headers({ "Accept-Encoding": "identity" });
    for (const [name, value] of request.headers) {
      const lower = name.toLowerCase();
      if (lower === "range" || lower === "user-agent") headers.set(lower, value);
    }
    if (!headers.has("user-agent")) headers.set("User-Agent", "mistgate-edge");
    let upstream: Response;
    try {
      const method = request.method === "HEAD" ? "HEAD" : "GET";
      let redirects = 0;
      for (;;) {
        upstream = await fetchUpstream(url, { method, headers, redirect: "manual" });
        if (!isRedirect(upstream.status)) break;
        const location = upstream.headers.get("Location");
        await upstream.body?.cancel();
        if (!location || redirects >= MAX_ASSET_REDIRECTS) return new Response("Bad Gateway", { status: 502 });
        let next: URL;
        try {
          next = new URL(location, url);
        } catch {
          return new Response("Bad Gateway", { status: 502 });
        }
        // GitHub may only send us on to its own hosts; the e2e's loopback fake release may redirect within loopback, never out of it
        if (!isReleaseURL(next) && !(isLoopbackURL(url) && isLoopbackURL(next))) return new Response("Bad Gateway", { status: 502 });
        url = next;
        redirects++;
      }
    } catch (error) {
      console.error("asset fetch failed:", error instanceof Error ? error.message : String(error));
      return new Response("Bad Gateway", { status: 502 });
    }
    if (upstream.status !== 200 && upstream.status !== 206) {
      await upstream.body?.cancel();
      return upstream.status === 416 ? new Response(null, { status: 416, headers: contentRangeOf(upstream) }) : new Response("Bad Gateway", { status: 502 });
    }
    const out = contentRangeOf(upstream);
    for (const name of ["Content-Length", "Accept-Ranges"]) {
      const value = upstream.headers.get(name);
      if (value !== null) out.set(name, value);
    }
    out.set("Content-Type", "application/octet-stream");
    out.set("Cache-Control", "no-store, no-transform");
    // The body is the upstream stream itself; "manual": the runtime must not encode it again.
    return new Response(upstream.body, { status: upstream.status, headers: out, encodeBody: "manual" });
  })();
}

function contentRangeOf(upstream: Response): Headers {
  const out = new Headers();
  const range = upstream.headers.get("Content-Range");
  if (range !== null) out.set("Content-Range", range);
  return out;
}

/**
 * Reads one file of the SPA build from the Workers static assets, for the panel's `assets` init option. A path that is
 * not an exact 200 hit (missing, redirected) is null. Errors reject: the panel treats them as a failed read, not as a
 * missing file.
 */
export async function readAsset(assets: Fetcher, path: string): Promise<Uint8Array | null> {
  const encoded = path.split("/").map(encodeURIComponent).join("/");
  const response = await assets.fetch(`https://assets.invalid/${encoded}`, { redirect: "manual" });
  if (response.status !== 200) {
    await response.body?.cancel();
    return null;
  }
  return new Uint8Array(await response.arrayBuffer());
}

/**
 * Sends one security-limit call (the panel's `limit` init option) to the Durable Object of its (name, key) pair
 * (name, NUL, key). Names are fixed constants of the panel and never contain a NUL, so the pair maps to one object name without
 * ambiguity. A key too long for an object name makes idFromName throw: the call rejects and the panel refuses the
 * guarded request, as for any limiter failure.
 */
export async function routeLimit(ns: DurableObjectNamespace<Limiter>, request: { name: string; key: string }): Promise<LimitReply> {
  // async on purpose: a synchronous throw would reach Go as a js.Invoke panic instead of a rejected promise.
  return ns.get(ns.idFromName(`${request.name}\u0000${request.key}`)).limit(request);
}

export type AskNodeResult = { reply: Uint8Array | null } | { error: "timeout" | "lost" };

/** Routes one panel request to its node and turns every failure into the result shape expected by Go. */
export async function askNode(
  ns: DurableObjectNamespace<NodeLink>,
  nodeId: string,
  requestId: string,
  frame: Uint8Array,
  deadlineAt: number,
): Promise<AskNodeResult> {
  try {
    const reply = await ns.get(ns.idFromName(nodeId)).ask(requestId, frame, deadlineAt);
    return { reply };
  } catch (error) {
    return { error: error instanceof Error && error.message === "timeout" ? "timeout" : "lost" };
  }
}

/**
 * Sends one recorded request frame to the node's session and does not wait for the node (NodeLink.send). Never rejects: an
 * object that cannot be reached is "not sent", which the Go side maps to an offline node.
 */
export async function sendNode(ns: DurableObjectNamespace<NodeLink>, nodeId: string, requestId: string, frame: Uint8Array, deadlineAt: number): Promise<boolean> {
  try {
    return (await ns.get(ns.idFromName(nodeId)).send(requestId, frame, deadlineAt)) === true;
  } catch (error) {
    console.error("node send failed:", error instanceof Error ? error.message : String(error));
    return false;
  }
}

/** Closes the node's current link session, if it has one. */
export function closeNode(ns: DurableObjectNamespace<NodeLink>, nodeId: string, reason: string): Promise<void> {
  return ns.get(ns.idFromName(nodeId)).close(4000, reason);
}

/** Pokes all named nodes and returns how many object calls failed. */
export async function pokeNodes(ns: DurableObjectNamespace<NodeLink>, nodeIds: string[]): Promise<number> {
  const results = await Promise.allSettled(nodeIds.map(async (nodeId) => ns.get(ns.idFromName(nodeId)).poke()));
  return results.filter((result) => result.status === "rejected").length;
}

/**
 * How long a request waits for the panel to start. Cloudflare cancels the I/O of a request whose client left, and a start that
 * was begun by such a request never settles; every later request of the isolate would wait on it for ever. Longer than a
 * healthy cold start (seconds), longer than the Go side's own deadline (initTimeout in edge/bridge), shorter than a client waits.
 */
export const PANEL_START_BOUND_MS = 20_000;

/**
 * Runs start() once and shares the promise between concurrent callers. A failure is not remembered: the next call
 * starts again, so a transient error (D1 not reachable yet) does not wedge the isolate. A start that has not settled
 * boundMs after it began is given up on the same way: every waiter fails and the next call starts a new one.
 */
export function memoizeRetry<A extends unknown[], T>(start: (...args: A) => Promise<T>, boundMs = PANEL_START_BOUND_MS): (...args: A) => Promise<T> {
  let current: Promise<T> | undefined;
  let began = 0;
  let ready = false; // the current attempt succeeded: every later call is the hot path and needs no timer
  return (...args) => {
    if (!current) {
      began = Date.now();
      ready = false;
      current = start(...args);
    }
    const attempt = current;
    attempt.then(
      () => {
        if (current === attempt) ready = true;
      },
      () => {
        if (current === attempt) current = undefined;
      },
    );
    if (ready) return attempt;
    return new Promise<T>((resolve, reject) => {
      const timer = setTimeout(() => {
        if (current === attempt) {
          current = undefined;
          console.error(`panel start gave up after ${boundMs} ms`); // once per attempt, not per waiter
        }
        reject(new Error(`the panel did not start within ${boundMs / 1000} s`));
      }, Math.max(0, boundMs - (Date.now() - began)));
      attempt.then(
        (value) => (clearTimeout(timer), resolve(value)),
        (error: unknown) => (clearTimeout(timer), reject(error)),
      );
    });
  };
}

/** How often a request that waits for Go shows the platform that it is alive. */
const BEAT_MS = 1_000;

/**
 * Every call into the Go panel goes through this. It does two things until `work` settles.
 *
 * It lets `work` run to its end after the client of the request is gone (Cloudflare keeps waitUntil work for up to 30 s). Work
 * that a cancelled request started and others share (the panel's start, a Go handler holding a lock) would otherwise never settle.
 *
 * It holds a timer of the request's own. One Go program serves every request of the isolate, and a request that waits for a
 * lock held by another has no I/O of its own: the platform takes it for hung and cancels it.
 *
 * A failure is the caller's to handle; here it is only not an unhandled rejection of the kept-alive copy. Returns `work`.
 */
export function keepAlive<T>(ctx: Pick<ExecutionContext, "waitUntil">, work: Promise<T>): Promise<T> {
  const beat = setInterval(() => {}, BEAT_MS);
  const stop = () => clearInterval(beat);
  ctx.waitUntil(work.then(stop, stop));
  return work;
}

/** The header of the panel's answer to an SSH-install request (provision.ForwardHeader): "provision;v=<build>". */
export const PROVISION_MARKER = "x-mistgate-forward";
/** The header that carries the main script's build to the Provisioner (cmd/mistgate-edge: requireBuild). */
export const BUILD_HEADER = "x-mistgate-build";
/** The one Provisioner object: SSH installs are serialized by the process anyway. */
export const PROVISIONER_NAME = "provisioner";

function provisionerUnavailable(): Response {
  return new Response(JSON.stringify({ code: "unavailable", message: "provisioner_unavailable" }), {
    status: 503,
    headers: { "Content-Type": "application/json", "Retry-After": "5" },
  });
}

/**
 * The panel of the main script cannot hold an SSH socket, so it answers an SSH-install request (the ProvisioningService
 * and the install page, behind the sign-in check) with 204 and the marker. The request, whose body the panel has already
 * read, then goes to the Provisioner object of the second script, with the build named by the marker in X-Mistgate-Build (a
 * header the client sent is dropped). The object's answer is the answer; the marker never reaches the client. Undefined for
 * any other panel answer. With no binding, or when the object cannot be reached, the answer is 503 (the Provisioner script
 * is not deployed, or being deployed: Connect clients read it as "unavailable").
 */
export function forwardProvision(
  ns: DurableObjectNamespace<Provisioner> | undefined,
  request: FetchRequest,
  answer: FetchResponse,
): Promise<Response> | undefined {
  const marker = answer.status === 204 ? answer.headers.find(([name]) => name.toLowerCase() === PROVISION_MARKER)?.[1] : undefined;
  const build = marker?.match(/^provision;v=(.+)$/)?.[1];
  if (!build) return undefined;
  if (!ns) return Promise.resolve(provisionerUnavailable());
  const headers = new Headers();
  for (const [name, value] of request.headers) {
    const lower = name.toLowerCase();
    if (lower !== BUILD_HEADER && lower !== "content-length") headers.append(name, value);
  }
  headers.set("X-Mistgate-Build", build);
  const body = request.method === "GET" || request.method === "HEAD" ? undefined : (request.body ?? undefined);
  return (async () => {
    try {
      // redirect "manual": a page answers a form post with a 303 to the job's page, and that is for the browser to follow (a
      // stub's fetch follows redirects like fetch() does, and the POST would be answered with the page it redirects to)
      return await ns.get(ns.idFromName(PROVISIONER_NAME)).fetch(new Request(request.url, { method: request.method, headers, body, redirect: "manual" }));
    } catch (error) {
      console.error("provisioner request failed:", error instanceof Error ? error.message : String(error));
      return provisionerUnavailable();
    }
  })();
}

/** Wakes the Provisioner (sets its alarm); the panel's `provision.kick` option. Rejects when the object cannot be reached. */
export async function kickProvisioner(ns: DurableObjectNamespace<Provisioner>): Promise<void> {
  await ns.get(ns.idFromName(PROVISIONER_NAME)).kick();
}

/** What `connect()` of cloudflare:sockets is, so that this file runs under plain Node in the tests. */
export type Connect = (address: SocketAddress | string, options?: SocketOptions) => Socket;

/** The socket object the panel's sshConnect hands to Go (edge/bridge/sshconn_js.go). */
export type SshSocket =
  | { ok: true; read(): Promise<Uint8Array | null>; write(bytes: Uint8Array): Promise<void>; close(): void }
  | { ok: false; error: "refused" | "failed" | "timeout" };

/**
 * What a Worker's connect() says when it will not open an address (a Cloudflare, private or loopback address) and, as measured
 * on a local workerd, when nothing listens there. The two cannot be told apart, so Go words both as "refused or unreachable".
 * The text a production Worker gives for a Cloudflare address is still to be seen (design §2.7).
 */
const REFUSED = /proxy request failed|cannot connect to the specified address/i;

class OpenTimeout extends Error {}

/**
 * Opens a TCP socket for the panel's SSH client. Opening is bounded by timeoutMs (Go derives it from its own deadline), so a
 * socket nobody waits for any more does not hold one of the Worker's six outgoing connections: it is closed when the limit
 * passes. read() ends with null at the end of the stream, and neither read nor write throws once close() was called (a closed
 * socket rejects the read that was waiting; that is not news to the caller that closed it).
 */
export async function openSocket(connect: Connect, host: string, port: number, timeoutMs: number): Promise<SshSocket> {
  let socket: Socket | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    socket = connect({ hostname: host, port }, { secureTransport: "off", allowHalfOpen: false });
    const late = new Promise<never>((_, reject) => {
      timer = setTimeout(() => reject(new OpenTimeout()), timeoutMs);
    });
    await Promise.race([socket.opened, late]);
  } catch (error) {
    try {
      void socket?.close().catch(() => {});
    } catch {
      // nothing to close
    }
    if (error instanceof OpenTimeout) return { ok: false, error: "timeout" };
    return { ok: false, error: REFUSED.test(error instanceof Error ? error.message : String(error)) ? "refused" : "failed" };
  } finally {
    if (timer !== undefined) clearTimeout(timer);
  }
  const open = socket;
  const reader = open.readable.getReader();
  const writer = open.writable.getWriter();
  let closed = false;
  return {
    ok: true,
    async read() {
      if (closed) return null;
      try {
        const chunk = await reader.read();
        return chunk.done ? null : chunk.value;
      } catch (error) {
        if (closed) return null;
        throw error;
      }
    },
    async write(bytes) {
      try {
        await writer.write(bytes);
      } catch (error) {
        if (closed) return;
        throw error;
      }
    },
    close() {
      if (closed) return;
      closed = true;
      try {
        void open.close().catch(() => {});
      } catch {
        // already closed
      }
    },
  };
}
