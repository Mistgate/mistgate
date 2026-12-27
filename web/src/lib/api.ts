import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { AuthService } from "@/gen/mistgate/admin/v1/auth_pb";
import { BackupService } from "@/gen/mistgate/admin/v1/backup_pb";
import { BlocklistService } from "@/gen/mistgate/admin/v1/blocklist_pb";
import { FirewallService } from "@/gen/mistgate/firewall/v1/firewall_pb";
import { RouterGateService } from "@/gen/mistgate/routergate/v1/routergate_pb";
import { BsbordService } from "@/gen/mistgate/admin/v1/bsbord_pb";
import { CheburcheckService } from "@/gen/mistgate/admin/v1/cheburcheck_pb";
import { ClientApiService } from "@/gen/mistgate/admin/v1/client_api_pb";
import { ClientCompatService } from "@/gen/mistgate/admin/v1/client_compat_pb";
import { ClientProbeService } from "@/gen/mistgate/admin/v1/client_probe_pb";
import { CountryReachabilityService } from "@/gen/mistgate/admin/v1/country_reachability_pb";
import { AwgService } from "@/gen/mistgate/admin/v1/awg_pb";
import { DeviceService } from "@/gen/mistgate/admin/v1/device_pb";
import { RouterService } from "@/gen/mistgate/admin/v1/router_pb";
import { DnsService } from "@/gen/mistgate/admin/v1/dns_pb";
import { FleetService } from "@/gen/mistgate/admin/v1/fleet_pb";
import { GlobalpingService } from "@/gen/mistgate/admin/v1/globalping_pb";
import { GroupService } from "@/gen/mistgate/admin/v1/group_pb";
import { HealthService } from "@/gen/mistgate/admin/v1/health_pb";
import { InstanceService } from "@/gen/mistgate/admin/v1/instance_pb";
import { AssistantService } from "@/gen/mistgate/admin/v1/assistant_pb";
import { ApiTokenService, ApprovalService, IntegrationStatusService } from "@/gen/mistgate/admin/v1/integrations_pb";
import { NodeService } from "@/gen/mistgate/admin/v1/node_pb";
import { ProfileService } from "@/gen/mistgate/admin/v1/profile_pb";
import { ProvisioningService } from "@/gen/mistgate/admin/v1/provisioning_pb";
import { RelayService } from "@/gen/mistgate/admin/v1/relay_pb";
import { SubscriptionService } from "@/gen/mistgate/admin/v1/subscription_pb";
import { TelegramService } from "@/gen/mistgate/admin/v1/telegram_pb";
import { DecoySiteService } from "@/gen/mistgate/decoysite/v1/decoysite_pb";
import { SubscriptionHostService } from "@/gen/mistgate/subhost/v1/subhost_pb";
import { SubscriptionMirrorService } from "@/gen/mistgate/submirror/v1/submirror_pb";
import { TrustTunnelService } from "@/gen/mistgate/trusttunnel/v1/trusttunnel_pb";
import { TspuProbeService } from "@/gen/mistgate/admin/v1/tspu_probe_pb";
import { UpdateService } from "@/gen/mistgate/admin/v1/update_pb";
import { UserService } from "@/gen/mistgate/admin/v1/user_pb";
import { WarpService } from "@/gen/mistgate/admin/v1/warp_pb";
import { OpsService } from "@/gen/mistgate/ops/v1/ops_pb";
import { NodeCheckService } from "@/gen/mistgate/nodecheck/v1/nodecheck_pb";
import { OwnProbeService } from "@/gen/mistgate/ownprobe/v1/own_probe_pb";
import { ProbeService } from "@/gen/mistgate/probe/v1/probe_pb";
import { TasksService } from "@/gen/mistgate/tasks/v1/tasks_pb";
import { WarpReachService } from "@/gen/mistgate/warpreach/v1/warpreach_pb";
import { UserNotifyService } from "@/gen/mistgate/usernotify/v1/usernotify_pb";
import type { MessageKey } from "@/i18n/en";
import { privateInterceptor, warmWith } from "./private";
import { versionInterceptor } from "./stale";
import type { QrBits } from "./qr-path";

// The panel rewrites <base href> to the admin prefix (e.g. "/4hbx.../");
// everything below derives from document.baseURI, nothing is hard-coded.
export const basepath = new URL(document.baseURI).pathname;

const transport = createConnectTransport({
  baseUrl: new URL("api", document.baseURI).href,
  useBinaryFormat: false,
  interceptors: [privateInterceptor, versionInterceptor],
});
// past the hiding, for the hiding itself: which country each node is in
warmWith(() => createClient(NodeService, createConnectTransport({ baseUrl: new URL("api", document.baseURI).href, useBinaryFormat: false })).listNodes({}));

export const auth = createClient(AuthService, transport);
export const backups = createClient(BackupService, transport);
export const instance = createClient(InstanceService, transport);
export const fleet = createClient(FleetService, transport);
export const nodes = createClient(NodeService, transport);
export const profiles = createClient(ProfileService, transport);
export const provisioning = createClient(ProvisioningService, transport);
export const users = createClient(UserService, transport);
export const groups = createClient(GroupService, transport);
export const subscriptions = createClient(SubscriptionService, transport);
// The panel's public address on a node subdomain (subhost.proto, design/adr/0018-panel-behind-nat.md); the VPS edition only.
export const subHost = createClient(SubscriptionHostService, transport);
// The nodes that serve subscriptions when the panel cannot be reached (submirror.proto, design/adr/0020-subscription-mirrors.md).
export const subMirror = createClient(SubscriptionMirrorService, transport);
// The owner's remote sign-in to the page of a person's router (routergate.proto).
export const routerGate = createClient(RouterGateService, transport);
export const dns = createClient(DnsService, transport);
export const health = createClient(HealthService, transport);
export const updates = createClient(UpdateService, transport);
export const devices = createClient(DeviceService, transport);
export const routers = createClient(RouterService, transport);
export const awg = createClient(AwgService, transport);
export const warp = createClient(WarpService, transport);
export const apiTokens = createClient(ApiTokenService, transport);
export const approvals = createClient(ApprovalService, transport);
export const integrationStatus = createClient(IntegrationStatusService, transport);
export const assistant = createClient(AssistantService, transport);
export const telegram = createClient(TelegramService, transport);
// The tt:// keys of the official TrustTunnel apps (a package of its own: the Cloudflare edition answers unavailable_in_edition).
export const trustTunnel = createClient(TrustTunnelService, transport);
// The library of decoy sites (a package of its own: the Cloudflare edition keeps none and answers unavailable_in_edition: feature=decoy_own).
export const decoySites = createClient(DecoySiteService, transport);
export const globalping = createClient(GlobalpingService, transport);
export const countryReach = createClient(CountryReachabilityService, transport);
export const blocklist = createClient(BlocklistService, transport);
// the server firewall of a node (firewall/v1): the owner only
export const firewall = createClient(FirewallService, transport);
// TestTspuProbe runs for minutes: no call here sets a deadline (timeoutMs), and the transport has none of its own.
export const tspuProbe = createClient(TspuProbeService, transport);
export const clientProbe = createClient(ClientProbeService, transport);
// What a node looks like from outside: its IP region, the sites it opens, the port from Russia, the latencies, the fleet table (nodecheck.proto). The VPS edition only.
export const nodeCheck = createClient(NodeCheckService, transport);
// The owner's own probes (routers and servers in a country that check the nodes); a package of its own, the edge edition has none.
export const ownProbe = createClient(OwnProbeService, transport);
// The owner's switch for the Mistgate desktop app's direct connection (client_api.proto); both editions.
export const clientApi = createClient(ClientApiService, transport);
// Which apps and versions send a post-quantum key share in the REALITY handshake, and the devices that do not (client_compat.proto).
export const clientCompat = createClient(ClientCompatService, transport);
export const cheburcheck = createClient(CheburcheckService, transport);
export const bsbord = createClient(BsbordService, transport);
// The panel's own logs, retention, export and metrics settings (the VPS edition; the edge answers UNIMPLEMENTED).
export const ops = createClient(OpsService, transport);
// The probes between the owner's own nodes (the VPS edition; the edge answers UNIMPLEMENTED): the node page uses the channel measure of it.
export const probe = createClient(ProbeService, transport);
// The owner's scheduled tasks (the VPS edition; the edge answers UNIMPLEMENTED).
export const tasks = createClient(TasksService, transport);
// The sites each node's WARP is checked against (a package of its own, owner only: the Cloudflare edition answers unavailable_in_edition: feature=health_checks).
export const warpReach = createClient(WarpReachService, transport);
// CheckRelay and switching a relay on wait for probes and for the entry to install the forward (up to ~40 s): no deadline here either.
export const relays = createClient(RelayService, transport);
// The people's bot and what it tells people (a package of its own: only the admin API and the VPS panel serve it).
export const userNotify = createClient(UserNotifyService, transport);

export type RecoveryLoginResult = {
  adminDisplayName: string;
  login: string;
  password: string;
  totpUri: string;
  totpSecret: string;
  /** The code of the new secret, drawn by the card (the route is plain JSON: the bits come as base64). */
  totpQr?: QrBits;
  created: boolean;
  sessionsEnded: number;
};

/** The fragment token is sent only in the same-origin request body, never in the URL. */
export async function recoverLogin(recoveryToken: string, login: string): Promise<RecoveryLoginResult> {
  const response = await fetch(new URL("api/recover-login", document.baseURI), {
    method: "POST",
    credentials: "same-origin",
    cache: "no-store",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ recoveryToken, login }),
  });
  const body = (await response.json().catch(() => ({}))) as Record<string, unknown>;
  if (!response.ok) {
    const error = new Error(typeof body.message === "string" ? body.message : "recovery request failed") as Error & { code?: string };
    error.code = typeof body.code === "string" ? body.code : "unknown"; // no code at all means the request never got an answer
    throw error;
  }
  const q = body.totpQr as { n?: unknown; bits?: unknown; window?: unknown } | undefined;
  let totpQr: QrBits | undefined;
  try {
    if (q && typeof q.bits === "string") totpQr = { n: q.n as number, bits: Uint8Array.from(atob(q.bits), (c) => c.charCodeAt(0)), window: q.window as number };
  } catch {
    // not base64: no code, the secret is still shown
  }
  return { ...(body as Omit<RecoveryLoginResult, "totpQr">), totpQr };
}

/** URL of a file next to the admin UI (respects the secret prefix), e.g. assetUrl("brand/logo.svg"). */
export const assetUrl = (path: string) => new URL(path, document.baseURI).href;

export function isUnauthenticated(e: unknown): boolean {
  return ConnectError.from(e).code === Code.Unauthenticated;
}

export type AuthContext = "setup" | "login";

export function webauthnSupported(): boolean {
  return (
    typeof window.PublicKeyCredential === "function" &&
    typeof PublicKeyCredential.parseCreationOptionsFromJSON === "function" &&
    typeof PublicKeyCredential.parseRequestOptionsFromJSON === "function"
  );
}

/** Turnstile refused a sign-in or setup call: no token, a used or expired one, or Cloudflare unreachable. */
export function isCaptchaError(e: unknown): boolean {
  const c = ConnectError.from(e);
  return c.code === Code.PermissionDenied && c.rawMessage.startsWith("captcha");
}

/** Maps a failure from a WebAuthn ceremony or an auth RPC to a message key. */
export function errorKey(e: unknown, ctx: AuthContext): MessageKey {
  if (e instanceof DOMException) {
    switch (e.name) {
      case "NotAllowedError":
      case "AbortError":
        return "err.cancelled";
      case "InvalidStateError":
        return "err.alreadyRegistered";
      case "SecurityError":
        return "err.origin";
      default:
        return "err.generic";
    }
  }
  const c = ConnectError.from(e);
  if (isCaptchaError(c)) return "err.captcha";
  switch (c.code) {
    case Code.Unavailable:
    case Code.DeadlineExceeded:
      return "err.network";
    case Code.ResourceExhausted:
      return "err.rateLimited";
    case Code.Unauthenticated:
    case Code.PermissionDenied:
    case Code.NotFound:
      return ctx === "setup" ? "err.setupLink" : "err.notRecognised";
    default:
      return "err.generic";
  }
}
