// The page data the server embeds as <script type="application/json" id="mg-data">.
// logic.ts reads it defensively: a field the server forgot must not blank the page.

export type Lang = "ru" | "en" | "zh" | "fa" | "tr";
export type Platform = "ios" | "android" | "windows" | "macos" | "linux";
export type Kind = "happ" | "amnezia";
export type Status = "active" | "expired" | "limited" | "disabled";
export type Theme = "auto" | "light" | "dark";

/** One app of the settings. Several may share a platform and a kind; the page lists them in the settings' order. */
export type AppEntry = { platform: Platform; kind: Kind; name: string; download_url: string; add_url: string; description: string; recommended: boolean };

/** The mode of the device limit for the apps on the link: counted only, refused over the limit, or also refused without a device ID. */
export type LinkMode = "track" | "enforce" | "strict";

/**
 * One link of the page to a server (a tg://proxy or a tt:// one): the server as the page names it (country, place; `node_id` is its id in
 * `servers[]`), its marks, and the link itself. A twin of a server goes to another address than the server's: the node's IPv6 entry
 * (`ipv6`), or a relay of a node in the country `via` (`relay`).
 */
export type ServerLink = {
  label: string;
  node_id: string;
  country_code: string;
  place: string;
  /** As in ServerEntry, only when the owner shows them; `host` is the address of this very link, so a twin has none. */
  node_name?: string;
  host?: string;
  ipv6: boolean;
  relay: boolean;
  via: string;
  url: string;
  qr: Qr | null;
};
/** One tt:// link: a server whose certificate is self-signed has a `note` ("self_signed") and no url. */
export type TrustTunnelLink = ServerLink & { note: string };

export type Device = {
  id: string;
  platform: string;
  /** The model the app reported, or the name the person gave the device. */
  model: string;
  app: string;
  last_seen_unix: number;
  online: boolean;
  /** "link": an app that reports a device ID; "shared": the one place of the apps that report none; "key": an AmneziaVPN key;
   * "telegram": the Telegram proxy key; "trusttunnel": the TrustTunnel key (the owner issues and revokes it). */
  kind: "link" | "shared" | "key" | "telegram" | "trusttunnel";
  /** The person may remove or rename it on this page (never the shared place, never in the admin's preview). */
  can_remove: boolean;
  can_rename: boolean;
  /** What the app said about itself: the OS version ("18.1") and the app ("Happ/3.4.2"); "" when it said nothing. */
  os_version: string;
  client: string;
};

/** How busy a node's channel is, coarsely (subs/page.go loadLevel); the page never gets the rates. */
export type LoadLevel = "low" | "medium" | "high";
export type ServerLoad = { name: string; level: LoadLevel };

/** One way a server is reachable: the subscription link (as an app names it) or a key (an AmneziaWG profile), direct or by the spare exit. */
export type ServerConn = {
  way: "link" | "key";
  exit: "direct" | "warp";
  app_name: string;
  profile_id: string;
  /** A link only the Mihomo apps (kl!ck, Clash Verge, FlClash) can use: Happ and the other link-list apps do not get it. */
  mihomo_only?: boolean;
  /** A twin of the server through a relay node; `via` is that node's country code ("" when it has none). */
  relay?: boolean;
  via?: string;
  /** The server at its node's IPv6 entry. */
  ipv6?: boolean;
  /** A key: the address it connects to, only when the owner shows it; none for a key that goes only through a relay or the IPv6 entry. */
  host?: string;
};
/** The DNS choice of one server: what the person picked ("" = nothing), what applies, what the owner allows. */
export type ServerDns = {
  choice: string;
  effective: string;
  options: string[];
  /** The owner's default for the server, when the page data says it ("" = not told). */
  default: string;
  /** Key devices on this server that still need a key with the new DNS. */
  keys_to_refresh: string[];
};
/** One service on one server: what the node's checks found. `state` is the check's; `text` is the state in the page's language, as the server words it. */
export type CheckService = { id: string; name: string; state: "open" | "partial" | "closed" | "unknown"; detail: "" | "originals_only" | "captcha"; text: string };
/**
 * What the checks of the nodes say of one server (subs/page_checks.go): the services, the one line the row folds to, "from Russia" and
 * the speed to Moscow. There is no address in it: the node's own is never sent here.
 */
export type ServerChecks = {
  /** When the site check finished; 0 when it did not (the page then says nothing about the time). */
  checked_unix: number;
  /** The country the sites see the server in (ISO code), "" when the address databases disagree; may differ from the server's own. */
  seen_country: string;
  services: CheckService[];
  summary: { kind: string; tone: "ok" | "warn" | "ru" | "unknown"; text: string; missing: string[] };
  ru: { state: "ok" | "part" | "bad" | "unknown"; text: string };
  speed: { state: "ok" | "none"; mbit_s: number; at_unix: number };
};
/** The servers that fit one need of "pick a server for ...", best first (server ids of `servers[]`). `need`: any | youtube | discord | telegram | chatgpt | netflix | ru. */
export type ServerPick = { need: string; node_ids: string[] };
/** One announcement of the owner, in the language of the page (pinned ones come first, then the newest). `tag`: new | work | important | servers | update. */
export type Announcement = { id: string; date_unix: number; tag: string; pinned: boolean; title: string; text: string };
/** One line of a release: `kind` is new | chg | fix. */
export type ReleaseChange = { kind: "new" | "chg" | "fix"; text: string };
export type Release = { version: string; published_unix: number; title: string; changes: ReleaseChange[] };
/** Questions and answers, as the server cut them to this panel's settings: an answer is plain text, "\n" between lines, "- " starts a bullet. */
export type FaqItem = { id: string; q: string; a: string };
export type FaqGroup = { id: string; title: string; items: FaqItem[] };

/** A server of the person, as the page may name it: the panel's node name only when the owner shows it. `id` is only what the DNS call needs. */
export type ServerEntry = {
  id: string;
  country_code: string;
  place: string;
  label: string;
  app_names: string[];
  connections: ServerConn[];
  online: boolean;
  load: LoadLevel | null;
  dns: ServerDns | null;
  /** What opens on this server; null when nothing fresh is known of it ("not checked"). */
  checks: ServerChecks | null;
  /** The panel's short name of the node ("de1") and the address the person's apps connect to; both only when the owner shows them. */
  node_name?: string;
  host?: string;
};
/**
 * A preset the page names. `name` and `description` are in the language of the browser; `names` and `descriptions` hold the
 * stock words of a built-in preset in every page language (absent for an owner's own text), so a page switched to another
 * language than the browser's shows its own.
 */
export type DnsPreset = { id: string; name: string; description: string; category: string; names?: Partial<Record<Lang, string>>; descriptions?: Partial<Record<Lang, string>> };
/**
 * The DNS of the apps that use the link: one for all servers. `effective` is what they get, `choice` the person's pick ("" =
 * none), `default` what they get without one, `options` what the owner offers (empty: no choice).
 */
export type LinkDns = { effective: string; choice: string; default: string; options: string[] };
export type DnsInfo = {
  enabled: boolean;
  /** Where the choice is posted ("" in the admin's preview and when the choice is off). */
  endpoint: string;
  refresh_hours: number;
  link: LinkDns;
};

/**
 * Amnezia part of the page (subs/devices.go pageAmnezia): the user's AmneziaWG devices and what
 * "add a device" can pick from. There is no key material in it: configs are asked for, one device at a time
 * (`endpoints`), and held in memory only. `null` for a user without the Amnezia app.
 */
export type MinClient = { client: string; app: string; min: string };
export type AwgDevice = {
  id: string;
  platform: string;
  label: string;
  profile_id: string;
  profile_name: string;
  version: string; // "3.1" | "2.0"
  address: string;
  last_handshake_unix: number;
  online: boolean;
  stale: boolean; // fetch the config again and re-import it
  /** Why: the profile changed, or the DNS of one of its servers did, or the list of a "Russian services direct" key (the key itself stays the same). */
  stale_reason: "profile" | "dns" | "routes";
  /** How the key routes: "" = all through the VPN, "ru-direct" = the Russian services around it (no QR code, no IPv6). */
  route: "" | "ru-direct";
  min_clients: MinClient[];
};
/** A plain WireGuard key: `stale` = the settings of a server changed, the device needs its file again. */
export type WgKey = { id: string; platform: string; label: string; last_handshake_unix: number; online: boolean; stale: boolean };
/** The notifications block (subs/notify_tg.go): where it talks to. null when there is no bot to link to, self-service is off or the page cannot write. */
export type TgNotifyData = { endpoint: string };
/** One chat of the person, by its row id (never the Telegram chat id). */
export type TgChat = { id: string; lang: string; muted: boolean; linked_unix: number };
/**
 * What the endpoint answers: the bot ("" = none, the block goes away), the chat limit, the person's chats, the seconds the pending link
 * still works (counted by the panel; 0 = none) and, for a new link only, the t.me address.
 */
export type TgInfo = { bot: string; limit: number; chats: TgChat[]; expires_in: number; url: string };

/** An AmneziaWG profile a device can be added on; the page names it by its countries and exit, never by `name`. */
export type AwgProfile = { id: string; name: string; version: string; egress: "direct" | "warp"; countries: string[] };
export type AmneziaData = {
  devices: AwgDevice[];
  profiles: AwgProfile[];
  can_add: boolean;
  /** The owner offers the key "Russian services direct" next to the ordinary one. */
  ru_direct: boolean;
  self_service: boolean; // false: the page only shows the devices
  endpoints: string; // base URL of the self-service calls ("" = none)
};
/** One config of a device on one node, as the endpoints answer. */
/**
 * A QR code the server drew (internal/qr): `n` modules a side, `bits` the modules row by row (eight to a byte, the first in the high
 * bit) as base64, `window` the side in modules of the clear square for the logo in the middle (0: no logo).
 */
export type Qr = { n: number; bits: string; window: number };

export type AwgConfig = {
  node_id: string;
  /** A config through an entry node (a relay): that node's id and country code ("" for the direct config, which shares node_id). */
  via_node_id: string;
  via_country: string;
  /** A config to the node's IPv6 entry (a key of its own); the page names it by `label` ("Germany · IPv6"). */
  ipv6: boolean;
  /** The server as the page names it ("Germany · Frankfurt", "Server"), never the panel's node name. It is also what the connection is called in the app. */
  label: string;
  country_code: string;
  version: string;
  conf: string;
  vpn_key: string;
  filename: string;
  stale: boolean;
  warnings: string[];
  min_clients: MinClient[];
  /** The code of `conf`; null when the text is too long for a QR code. */
  qr: Qr | null;
};

export type MgData = {
  v: number;
  lang: Lang;
  brand: { parts: [string, string]; logo_svg: string; accent: string };
  title: string;
  subscription_url: string;
  /** The code of `subscription_url` (null when the owner has the QR code off, or there is no link). */
  qr: Qr | null;
  /** Servers (nodes) the link carries ("all your servers (3) are already there"); 0 when unknown. */
  server_count: number;
  /** Nodes with a set capacity and a fresh sample, in subscription order: the level only. The old way to list servers. */
  server_loads: ServerLoad[];
  /** Every server of the person, in subscription order. Empty on an older panel: the cards then come from `server_loads`. */
  servers: ServerEntry[];
  /** The DNS choice; null on an older panel (no DNS part on the page at all). */
  dns: DnsInfo | null;
  tg_notify: TgNotifyData | null;
  dns_presets: DnsPreset[];
  user: {
    name: string;
    status: Status;
    expires_unix: number; // 0 = no expiry
    used_bytes: number;
    quota_bytes: number; // 0 = unlimited
    quota_reset: "none" | "day" | "week" | "month" | "rolling_month";
    next_reset_unix: number; // 0 = none
    device_limit: number; // 0 = unlimited
    devices_used: number;
  };
  announcement: string;
  /** The owner's announcements that are on now (empty: the block is not drawn). */
  announcements: Announcement[];
  /** The panel's release notes as short text, newest first (empty: no block). */
  whats_new: Release[];
  /** The questions and answers (empty: no block). */
  faq: FaqGroup[];
  /** Which servers fit each need; empty while no server has fresh checks. */
  server_picker: ServerPick[];
  support_url: string;
  options: { show_announcement: boolean; show_support: boolean; show_qr: boolean };
  apps: AppEntry[];
  access: { happ: boolean; amnezia: boolean; telegram?: boolean; trust_tunnel?: boolean };
  /** The tg://proxy links of the person, when Telegram is on; null when it is off. */
  telegram?: { links: ServerLink[] } | null;
  /** The tt:// links of the person for the official TrustTunnel apps, when it is on; null when it is off. None while the subscription is not active. */
  trust_tunnel?: { links: TrustTunnelLink[] } | null;
  devices: Device[];
  /** Where a device of the link is removed and renamed (POST <it>/<id>/revoke, /rename); "" in the admin's preview and with self-service off. */
  devices_endpoint: string;
  link_device_limit: LinkMode;
  amnezia: AmneziaData | null;
  /** The plain WireGuard keys the owner gave (subs/page.go pageWireGuard); their calls go to `devices_endpoint`. Empty without them and on an older panel. */
  wireguard: WgKey[];
  /** The page asks for its password: only `brand`, `title`, `lang` and `unlock_url` are real (subs/unlock.go). */
  locked: boolean;
  unlock_url: string;
};
