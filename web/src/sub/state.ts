import type { Dict } from "./i18n";
import type { AwgConfig, Lang, MgData, Platform, TgInfo, Theme } from "./types";

// What the page remembers while it is open, and what its parts may do. The data (MgData) is the server's; this is the person's.

export type Confirm = { id: string; kind: "remove" | "rotate" } | null;

/**
 * The panes of the "add a device" dialog (the steps of the board): "pick" asks how the device will connect, "link" is the device and
 * the app of the app-with-the-link branch, "conn" its connecting step, "key" the AmneziaVPN key form. The key itself and "no free
 * slot" are not panes: the state of the keys and of the limit says so.
 */
export type AddPane = "pick" | "link" | "conn" | "key";

export type AmzState = {
  /** The device whose key the dialog shows ("Show key"). */
  open: string | null;
  /** The "add a device" dialog is open. */
  adding: boolean;
  /** What the open "add a device" dialog shows: the choice of the way (link app or key), the device and app, the connecting step, or the key form. */
  pane: AddPane;
  /** The device this dialog just created: the dialog then shows its key instead of the form. */
  created: string | null;
  /** The stale device whose new key the dialog shows ("new key needed"). */
  renew: string | null;
  /** The stale device the "new key needed" question (its own small window) is open for. */
  stale: string | null;
  /** "add", a device id, "rename:<id>" or "renew:<id>" while a call is in flight; "" otherwise. */
  busy: string;
  /** The last failure, as the panel's code; "" when none. `errorAt` is the busy key of the call that failed. */
  error: string;
  errorAt: string;
  retryMin: number;
  confirm: Confirm;
  /** The device whose "more" menu is open. */
  menu: string | null;
  /** The device being renamed, with what is typed. */
  rename: { id: string; value: string } | null;
  configs: Record<string, AwgConfig[]>;
  node: Record<string, number>;
  /** The form of a new device; `list`: the servers of the chosen key are unfolded under the choice. */
  form: { profile: string; platform: string; label: string; list: boolean; route: "" | "ru-direct" };
  /** The platform this page is open on ("" unknown): the app the page names first for it. */
  here: string;
};

export const newAmzState = (platform: string, profile: string, here = ""): AmzState => ({
  open: null,
  adding: false,
  pane: "key",
  created: null,
  renew: null,
  stale: null,
  busy: "",
  error: "",
  errorAt: "",
  retryMin: 0,
  confirm: null,
  menu: null,
  rename: null,
  configs: {},
  node: {},
  form: { profile, platform, label: "", list: false, route: "" },
  here,
});

export type DnsState = {
  /** The server whose DNS window is open, or LINK (logic.ts) for the one of the apps that use the link. */
  open: string | null;
  /** The preset picked in it ("" = the default). */
  pick: string;
  /** The window's scope: the choice is made for every server that has a DNS of its keys (true), or for the open one only (false). Not for LINK. */
  all: boolean;
  /** The server (or LINK) whose choice is being saved. */
  busy: string;
  /** The last failure, where it happened. */
  error: { server: string; code: string; retryMin: number; preset: string } | null;
  /** The servers of "all" that do not offer the picked preset: left as they were, and the result says so. */
  skipped: string[];
  /** The target (server id or LINK) whose choice was just saved: the window turns into "DNS changed" and stays open until it is closed. */
  done: Record<string, true>;
};

export const newDnsState = (): DnsState => ({ open: null, pick: "", all: false, busy: "", error: null, skipped: [], done: {} });

/** What the block "Notifications in Telegram" holds while the page is open (notify.ts, notify-actions.ts). */
export type TgState = {
  /** What the panel last said; null until it was read (the block is not drawn then, nor when the read failed). */
  info: TgInfo | null;
  /** The link of the wait: kept in memory only, the panel never says it twice. "" = no wait. */
  url: string;
  /** When the link ends, on this clock (ms); 0 = none. */
  until: number;
  /** The chats the person had when the link was made: a chat that is not among them is the one that was linked. */
  before: string[];
  /** How many minutes a link works, as the panel said it. */
  ttl: number;
  /** The wait ran out without a new chat: "Link expired". */
  expired: boolean;
  /** "link", "cancel", "unlink:<id>" or "mute:<id>" while a call is in flight; "" otherwise. */
  busy: string;
  /** The last failure, as the panel's code. */
  error: { code: string; retryMin: number } | null;
};

export const newTgState = (): TgState => ({ info: null, url: "", until: 0, before: [], ttl: 15, expired: false, busy: "", error: null });

export type TgActions = {
  /** Reads the block (the page does it once when it opens). */
  read(): void;
  /** A new link (the pending one stops working) and the wait for Telegram. */
  link(): void;
  cancel(): void;
  unlink(id: string): void;
  /** The announcements of a chat: `muted` true = off. */
  mute(id: string, muted: boolean): void;
  /** What the timers of the wait call: one look at the panel, one second of the countdown. */
  poll(): Promise<void>;
  tick(): void;
};

export type AmzActions = {
  /** Opens (true) the "add a device" dialog, at `pane` or where the person's ways say (the choice, or the only way), or closes (false) whichever dialog is open. */
  add(open: boolean, pane?: AddPane): void;
  /** Moves the open "add a device" dialog to another pane (a choice made, "Back"). */
  pane(pane: AddPane): void;
  /** Form fields change without a re-render: the page would drop what is being typed. */
  form(patch: Partial<AmzState["form"]>, draw?: boolean): void;
  create(): void;
  /** "Show key": fetches the key of a device and shows it in the dialog (null closes it). */
  show(id: string | null): void;
  /** "New key needed": fetches the key of a stale device and shows it in the dialog. */
  renew(id: string): void;
  /** Opens (id) or closes (null) the "new key needed" question of a stale device. */
  stale(id: string | null): void;
  node(id: string, i: number): void;
  ask(c: Confirm): void;
  rotate(id: string): void;
  remove(id: string): void;
  menu(id: string | null): void;
  renameStart(id: string): void;
  /** What is typed: no re-render (it would drop the cursor). */
  renameInput(value: string): void;
  renameSave(): void;
  renameCancel(): void;
};

export type DnsActions = {
  open(server: string | null): void;
  pick(preset: string): void;
  apply(): void;
  /** Saves a choice again after a failure. */
  retry(): void;
  /** The scope of the open window: every server with a DNS of its keys (true) or the open one only (false). */
  scope(all: boolean): void;
};

/**
 * What the page offers its parts: copy and download. `done` runs when the clipboard took the text (the control's own "copied"
 * state); `message` is a toast above `from`, for a control that has no state of its own to say it.
 */
export type Tools = { copy(text: string, done?: () => void, message?: string, from?: HTMLElement): void; download(filename: string, text: string): void };

/** The tabs under the status: the servers, the Telegram proxies, the devices (the TrustTunnel key is among the devices). */
export type Tab = "servers" | "telegram" | "devices";
/** What the list of the devices shows: every kind, or one (the apps on the link, the AmneziaVPN keys, WireGuard, TrustTunnel, the Telegram proxy). */
export type DevFilter = "all" | "link" | "key" | "wg" | "tt" | "tg";

export type State = {
  lang: Lang;
  /** The open tab (the one that is not there for this person is never open: view.ts falls back to the first). */
  tab: Tab;
  /** The device step: the chosen platform. */
  platform: Platform;
  /** What the browser says it is (null = could not tell). */
  detected: Platform | null;
  /** The chosen app of the platform (appKey), "" = the first. */
  app: string;
  theme: Theme;
  /** The kinds of device whose long list is unfolded (it shows three rows otherwise). */
  devicesOpen: DevFilter[];
  /** The kind of device the list shows. */
  devicesFilter: DevFilter;
  annClosed: boolean;
  /** What the server picker is on ("any" = nothing is dimmed) and the server whose checks are unfolded ("" = none). */
  need: string;
  open: string;
  /** The question that is open in the FAQ ("" = none) and what is typed in its search (feed.ts changes both without drawing the page again). */
  faq: string;
  faqQ: string;
  /** A returning visitor (computed once when the page opens: the page does not reorder itself while it is read). */
  returning: boolean;
  amz: AmzState;
  dns: DnsState;
  tg: TgState;
  /** The window of the TrustTunnel key: open or not, the chosen server (its place in the links; null: none was picked), a phone's QR code unfolded. */
  tt: TtState;
};

export type TtState = { open: boolean; at: number | null; qr: boolean };
export const newTtState = (): TtState => ({ open: false, at: null, qr: false });

/** What every section of the page draws from: the data, the person's state, what it may do, the words, and the support link ("" = none). */
export type Ctx = { d: MgData; s: State; a: Actions; t: Dict; support: string };

export type Actions = {
  lang(l: Lang): void;
  tab(t: Tab): void;
  platform(p: Platform): void;
  app(key: string): void;
  theme(t: Theme): void;
  /** Unfolds or folds the long list of one kind of device. */
  devicesOpen(kind: DevFilter, open: boolean): void;
  devicesFilter(f: DevFilter): void;
  closeAnn(): void;
  /** The picker's need; closes the unfolded server (the dimmed rows change). */
  need(n: string): void;
  /** Unfolds the checks of a server (a second press, or "", folds them). */
  server(id: string): void;
  /** This device set a connection up: remembered (the "returning" mark). */
  mark(): void;
  amz: AmzActions;
  dns: DnsActions;
  tg: TgActions;
  /** Changes the window of the TrustTunnel key; without `draw` it is only remembered (what the page shows is already so). */
  tt(patch: Partial<TtState>, draw?: boolean): void;
} & Tools;
