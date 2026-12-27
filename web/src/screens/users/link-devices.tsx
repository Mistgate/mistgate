import { Menu } from "@base-ui/react/menu";
import { useState, type ReactNode } from "react";
import { DeviceKind } from "@/gen/mistgate/admin/v1/user_pb";
import { LinkDeviceLimit, SubFormat } from "@/gen/mistgate/admin/v1/subscription_pb";
import { Button } from "@/components/ui/button";
import { TextField } from "@/components/ui/text-field";
import { useToast } from "@/components/ui/toast";
import { Tip } from "@/components/ui/tooltip";
import { devices as devicesApi, users } from "@/lib/api";
import { cx } from "@/lib/cx";
import { useFmt, type Fmt } from "@/lib/format";
import { badgeOf, openRequestOf } from "@/lib/client-debug";
import { subFormatLabel, why as whyLeftOut } from "@/screens/profiles/formats";
import { deviceError, platformLabel } from "./awg-devices";
import { LogsBadge, type LogsCtl } from "./client-logs";
import { agoText, lastOnlineOf } from "./format";
import type { BlockedN, DeviceN as Device } from "./model";
import { useTx, type Tx } from "./t";
import { ConfirmModal } from "./ui";
import { CardHead, G, P } from "./user-bits";
import { reveal } from "@/lib/private";

/** The person's TrustTunnel key among their devices: a KEY device that holds this protocol (an AmneziaVPN key has an AWG profile instead). */
export const isTrustTunnelKey = (d: Pick<Device, "kind" | "protocols" | "awgProfileId">) => d.kind === DeviceKind.KEY && (d.protocols ?? []).includes("trusttunnel") && !d.awgProfileId;

/**
 * A Keenetic router with our client: it holds a key (so its firmware came from the client itself) and named KeeneticOS when it connected.
 * A router without a key (the client API is off) stays among the apps: its older client calls itself Windows there, and what is said
 * of a router here (its page, the logs) is only true of one with a key.
 */
export const isRouter = (d: { enrolled?: boolean; osVersion?: string }) => !!d.enrolled && (d.osVersion ?? "").startsWith("KeeneticOS");

/** The device's client will hear a request for logs. A router whose link has changed stops asking the panel until it is given the new one. */
export const hearsLogs = (d: Pick<Device, "enrolled" | "osVersion" | "enrolLinkStale">) => d.enrolled && !(isRouter(d) && d.enrolLinkStale);

/**
 * The person's devices by what they are: routers (apart: a whole home is behind one), apps on the link with a device ID of their own, the one place the apps without a
 * device ID share, AmneziaVPN keys, the Telegram key (a device of its own kind, shown in the Telegram block) and the TrustTunnel key
 * (a KEY device like an AmneziaVPN one, told apart by its protocol, and shown in the TrustTunnel block). A device of an older panel
 * has no kind: a key has its profile, the rest is the shared place (before device IDs every app on the link was that one device).
 */
export function splitDevices(devices: Device[]) {
  const isTrustTunnel = isTrustTunnelKey;
  const isKey = (d: Device) => !isTrustTunnel(d) && (d.kind === DeviceKind.KEY || d.awgProfileId !== "");
  const isTelegram = (d: Device) => d.kind === DeviceKind.TELEGRAM_KEY;
  const onLink = devices.filter((d) => !isKey(d) && !isTrustTunnel(d) && d.kind === DeviceKind.LINK);
  return {
    routers: onLink.filter(isRouter),
    link: onLink.filter((d) => !isRouter(d)),
    shared: devices.filter((d) => !isKey(d) && !isTelegram(d) && !isTrustTunnel(d) && d.kind !== DeviceKind.LINK),
    keys: devices.filter(isKey),
    telegram: devices.filter(isTelegram),
    trustTunnel: devices.filter(isTrustTunnel),
  };
}

/** The glyph of a device on the board's tile: a router, a phone (iOS, Android), a tablet (an iPad), a screen for the rest. */
export function platformGlyph(d: { platform: string; model: string; osVersion?: string; enrolled?: boolean }): string {
  if (isRouter(d)) return P.router;
  if (d.platform === "ios") return /ipad/i.test(reveal(`${d.model} ${d.osVersion ?? ""}`)) ? P.tablet : P.phone;
  return d.platform === "android" ? P.phone : P.pc;
}

/** The tile in front of a device row (the board's .g): a 36 px rounded square in the step colour; a dashed ring for the place the apps without an ID share. */
export function Tile({ d, muted }: { d: string; muted?: boolean }) {
  return (
    <span aria-hidden data-muted={muted ? "" : undefined} className="g">
      <G d={d} />
    </span>
  );
}

/**
 * A device row, the same for every kind (the board's .up-dv): the tile, the name (and a badge for a real problem) over one quiet
 * line, then the grid's own cells (`right`: the status, a button), then the ⋯ at the end. `open` is a part under the row (a key's nodes).
 */
export function DeviceRow({ tile, name, badge, line, right, menu, wrapName, className, open }: { tile: ReactNode; name: ReactNode; badge?: ReactNode; line: ReactNode; right?: ReactNode; menu?: ReactNode; wrapName?: boolean; className?: string; open?: ReactNode }) {
  return (
    <li className={cx("up-dv", className)}>
      {tile}
      <div>
        <b className={cx(wrapName && "whitespace-normal")}>
          {name}
          {badge}
        </b>
        {line}
      </div>
      {right}
      {menu !== undefined && menu !== null ? menu : <span aria-hidden />}
      {open}
    </li>
  );
}

const osNames: Record<string, string> = { ios: "iOS", android: "Android", windows: "Windows", macos: "macOS", linux: "Linux" };

/** The app of a User-Agent token, name and version: "Happ/3.4.2" and "Happ/6.0.0/ios/2609301456616" read "Happ 3.4.2", "Happ 6.0.0". */
const appOf = (client: string) => client.split("/").slice(0, 2).join(" ");

/** "iOS 18.1 · Happ 3.4.2": the system with its version and the app, as the device last said them (as the person's page says it). */
const appLine = (d: { platform?: string; osVersion?: string; client: string }) => {
  const v = d.osVersion ?? "";
  // a router without a key stands here as "linux" with its firmware
  const os = v.startsWith("KeeneticOS") ? "" : (osNames[d.platform ?? ""] ?? "");
  const sys = v && os && !v.toLowerCase().startsWith(os.toLowerCase()) ? `${os} ${v}` : v;
  return [sys, appOf(d.client)].filter(Boolean).join(" · ");
};

const leftOutShown = 5;

/**
 * The person's servers that the app does not get because its subscription format does not carry them. `row` is the line under the
 * app: none when all of them are AmneziaWG, which is so by design in every format but Mihomo, unless the app then has no server at
 * all (`none`). `details` name the servers one by one.
 */
function leftOutOf(d: Device, t: Tx): { row?: string; none: boolean; details: string[] } {
  const left = d.leftOut ?? [];
  if (left.length === 0) return { none: false, details: [] };
  const none = d.leftOutAll;
  const why = [...new Set(left.map((s) => whyLeftOut(s.note, t)))].join(t("profiles.fmt.sep"));
  const row = none ? t("users.dev.leftOutAll", { why }) : left.some((s) => s.note !== "awg") ? t.n("users.dev.leftOut", left.length, { why }) : undefined;
  return {
    row,
    none,
    details: [
      t("users.dev.leftOutTip", { format: subFormatLabel(d.subFormat, t) }),
      ...left.slice(0, leftOutShown).map((s) => t("users.dev.leftOutItem", { node: s.nodeName, profile: s.profileName, why: whyLeftOut(s.note, t) })),
      left.length > leftOutShown && t("users.dev.leftOutMore", { n: left.length - leftOutShown }),
      t("users.dev.leftOutRules", { page: t("nav.subscriptions"), tab: t("subs.tab.rules") }),
    ].filter((x): x is string => !!x),
  };
}

/**
 * What a link row keeps out of sight: since when and the last update, all-time traffic, the fingerprint, then the servers the app
 * does not get. One fact per line. A router's card shows its last update itself. `active`: the person has access, so an app of theirs
 * without a known format will have one after its next update.
 */
function detailsOf(d: Device, t: Tx, fmt: Fmt, now: number, active?: boolean): string[] {
  const router = isRouter(d);
  return [
    [d.firstSeenUnix > 0 && t("users.dev.since", { date: fmt.date(d.firstSeenUnix) }), !router && d.lastSeenUnix > 0 && t("users.dev.updated", { when: agoText(d.lastSeenUnix, t, now) })].filter(Boolean).join(" · "),
    t("common.labeled", { label: t("users.dev.traffic"), value: fmt.bytes(d.usedBytes) }),
    d.fingerprint && t(router ? "users.dev.routerFp" : "users.dev.fp", { fp: d.fingerprint }),
    active && !d.enrolled && d.subFormat === SubFormat.UNSPECIFIED && t("users.dev.formatUnknown"),
    ...leftOutOf(d, t).details,
  ].filter((x): x is string => !!x);
}

const Lines = ({ lines }: { lines: string[] }) => (
  <span className="flex flex-col gap-0.5">
    {lines.map((l) => (
      <span key={l}>{l}</span>
    ))}
  </span>
);

/**
 * The quiet second line of a row. Its details show on hover and keyboard focus (the row menu repeats them, for a touch
 * screen); a screen reader hears the line and the details at once.
 */
export function Secondary({ text, details = [], className }: { text: ReactNode; details?: string[]; className?: string }) {
  if (details.length === 0) return <span>{text}</span>;
  return (
    <Tip label={<Lines lines={details} />}>
      <span tabIndex={0} aria-label={[text, ...details].filter(Boolean).join(". ")} className={cx("cursor-default rounded-sm", className)}>
        {text || "—"}
      </span>
    </Tip>
  );
}

/**
 * The status on the right of a row (the board's .up-seen): the dot and "online" with the servers (two of them are the sign of a
 * copied config, which the tooltip says), or how long ago, quiet. In a narrow row the word steps aside for the servers.
 * A link device passes `sync` (its last subscription fetch): its `lastSeen` is then the last time the nodes counted a connection
 * ("was online 3 h ago", "never online"), and the fetch, which is not a connection, stays in the tooltip.
 */
export function Seen({ online, nodes = [], lastSeen, sync, never, t, now }: { online: boolean; nodes?: string[]; lastSeen: number; sync?: number; never?: string; t: Tx; now: number }) {
  if (!online) {
    const link = sync !== undefined;
    const text = lastSeen > 0 ? (link ? t("users.dev.wasOnline", { when: agoText(lastSeen, t, now) }) : agoText(lastSeen, t, now)) : link ? t("users.dev.neverOnline") : (never ?? "—");
    const quiet = (
      <span className={cx("up-seen", lastSeen <= 0 && !never && !link && "none")}>
        <i aria-hidden />
        {text}
      </span>
    );
    if (!link || sync <= 0) return quiet;
    const why = t("users.dev.syncTip", { when: agoText(sync, t, now) });
    return (
      <Tip label={why}>
        <span tabIndex={0} aria-label={`${text}. ${why}`} className="cursor-default rounded-sm">
          {quiet}
        </span>
      </Tip>
    );
  }
  const status = (
    <span className="up-seen on">
      <i aria-hidden />
      <span>
        {t("users.devKeyOnline")}
        {nodes.length > 0 && <> · {nodes.join(", ")}</>}
      </span>
    </span>
  );
  if (nodes.length < 2) return status;
  const why = t.n("users.dev.twoNodesTip", nodes.length);
  return (
    <Tip label={why}>
      <span tabIndex={0} aria-label={`${t("users.devKeyOnline")} · ${nodes.join(", ")}. ${why}`} className="cursor-default rounded-sm">
        {status}
      </span>
    </Tip>
  );
}

type Item = { label: string; onClick: () => void; danger?: boolean; icon?: string };

/** The ⋯ of a row (the board's menu): the row's details on top (quiet, for a touch screen), then its actions with their glyphs. */
export function RowMenu({ label, details = [], items }: { label: string; details?: string[]; items: Item[] }) {
  return (
    <div className="up-mw">
      <Menu.Root>
        <Menu.Trigger aria-label={label} className="up-dotsb">
          <G d={P.dots} stroke={2.8} />
        </Menu.Trigger>
        <Menu.Portal>
          <Menu.Positioner sideOffset={6} align="end" className="z-50 outline-none">
            <Menu.Popup className="up-mn">
              {details.map((l, i) => (
                <p key={l} className={cx(i === details.length - 1 && "last")}>
                  {l}
                </p>
              ))}
              {items.map((i) => (
                <Menu.Item key={i.label} className={cx(i.danger && "risk")} onClick={i.onClick}>
                  {i.icon && <G d={i.icon} size={16} />}
                  {i.label}
                </Menu.Item>
              ))}
            </Menu.Popup>
          </Menu.Positioner>
        </Menu.Portal>
      </Menu.Root>
    </div>
  );
}

/**
 * A small label after the name of a device the Mistgate app connected through its own API (it holds a key of its own, so the
 * servers come to the app, not by the link): quiet grey; amber when the person's link has changed since and the app will
 * connect again on its own. The tooltip says what each means; the label is also the focusable text a screen reader reads.
 * A router always has a key, so only the change of the link is worth a label; it waits for the new link on its own page.
 */
export function EnrolBadge({ d, t }: { d: Pick<Device, "enrolled" | "enrolLinkStale" | "osVersion">; t: Tx }) {
  const stale = d.enrolLinkStale;
  const router = isRouter(d);
  if (!d.enrolled || (router && !stale)) return null;
  const label = t(stale ? "users.dev.linkChanged" : "users.dev.byKey");
  const tip = t(!stale ? "users.dev.byKeyTip" : router ? "users.dev.routerLinkChangedTip" : "users.dev.linkChangedTip");
  return (
    <Tip label={tip}>
      <span
        tabIndex={0}
        aria-label={`${label}. ${tip}`}
        className={cx("up-badge cursor-default", stale && "warn")}
      >
        {label}
      </span>
    </Tip>
  );
}

/**
 * "Inactive since 12 Oct": the device has not connected for the number of days Subscriptions sets, so it takes no place in the
 * limit. Not an alarm: the grey-blue pill of a state that is only quiet, with the whole explanation in its tooltip.
 */
export function IdleBadge({ d, t }: { d: Pick<Device, "idle" | "idleSinceUnix">; t: Tx }) {
  const fmt = useFmt();
  if (!d.idle) return null;
  const label = t("users.dev.idleSince", { date: fmt.date(d.idleSinceUnix) });
  const tip = t("users.dev.idleTip");
  return (
    <Tip label={tip}>
      <span tabIndex={0} aria-label={`${label}. ${tip}`} className="up-badge idle cursor-default">
        {label}
      </span>
    </Tip>
  );
}

/** The line under an inactive device's details: it takes no place (visible, not only in the tooltip). */
export const IdleNote = ({ d, t }: { d: Pick<Device, "idle">; t: Tx }) => (d.idle ? <span>{t("users.dev.idleNote")}</span> : null);

/** The line under an app that does not get some of the person's servers; its tooltip names them. */
function LeftOut({ d, t }: { d: Device; t: Tx }) {
  const { row, none, details } = leftOutOf(d, t);
  return row ? <Secondary text={row} details={details} className={cx("wraps", none && "warn")} /> : null;
}

/** What is out of the ordinary about a device, after its name: inactive, connected by a key or its link has changed, its logs asked for. */
export const DeviceBadges = ({ d, t, logs }: { d: Device; t: Tx; logs?: LogsCtl }) => (
  <>
    <IdleBadge d={d} t={t} />
    <EnrolBadge d={d} t={t} />
    {logs && d.enrolled && <LogsBadge log={badgeOf(logs.logs, d.id)} ctl={logs} />}
  </>
);

/** The name a device goes by: its label (a rename writes it over the model), else the model, else the platform (a router says what it is, not "Linux"). */
export const deviceName = (d: { model: string; platform: string; enrolled?: boolean; osVersion?: string }, t: Tx) => d.model || (isRouter(d) ? t("users.dev.router") : platformLabel(d.platform || "other", t));

type Doing = { what: "rename" | "delete" | "block"; d: Device };

/**
 * What can be done with a device on the link, the same for an app's row and a router's card: `menu` draws its ⋯, `dialogs` the questions,
 * once for all of them. The menu renames, deletes (the app may come back with new keys) or blocks (it may not, until unblocked). For
 * the owner on the VPS edition (`logs` is set), a device of the Mistgate app (it holds a key) can also be asked for its logs there.
 * A router is asked about in its own words: the VPN of a whole home hangs on it.
 */
export function useDeviceActions({ now, active, onChanged, logs }: { now: number; active?: boolean; onChanged: () => Promise<unknown>; logs?: LogsCtl }) {
  const t = useTx();
  const fmt = useFmt();
  const toast = useToast();
  // the device stays set while a dialog fades out, so its text does not go blank
  const [doing, setDoing] = useState<Doing | null>(null);
  const [open, setOpen] = useState(false);
  const [label, setLabel] = useState("");
  const start = (what: Doing["what"], d: Device) => {
    setDoing({ what, d });
    setLabel(d.model);
    setOpen(true);
  };

  async function run(call: () => Promise<unknown>, done: string) {
    try {
      await call();
      await onChanged();
      toast(done);
    } catch (e) {
      toast.error(deviceError(e, t));
      throw e;
    }
  }
  const name = doing ? deviceName(doing.d, t) : "";
  const asksRouter = !!doing && isRouter(doing.d);
  const trimmed = label.trim();

  const menu = (d: Device) => {
    const n = deviceName(d, t);
    const details = detailsOf(d, t, fmt, now, active);
    const nodes = d.online ? d.onlineNodeIds.length : 0;
    const asked = logs && d.enrolled ? openRequestOf(logs.logs, d.id) : undefined;
    const logItem = !logs || !d.enrolled ? [] : asked ? [{ label: t("clientlogs.cancelAsk"), onClick: () => logs.cancel(asked.id) }] : hearsLogs(d) ? [{ label: t("clientlogs.ask"), onClick: () => logs.ask({ id: d.id, name: n, router: isRouter(d) }) }] : [];
    return (
      <RowMenu
        label={t("users.dev.menu", { name: n })}
        details={nodes >= 2 ? [t.n("users.dev.twoNodesTip", nodes), ...details] : details}
        items={[
          ...logItem,
          { label: t("users.dev.rename"), onClick: () => start("rename", d), icon: P.pencil },
          { label: t("users.dev.delete"), onClick: () => start("delete", d), icon: P.trash },
          { label: t("users.dev.block"), onClick: () => start("block", d), danger: true, icon: P.ban },
        ]}
      />
    );
  };

  const dialogs = (
    <>
      <ConfirmModal
        open={open && doing?.what === "rename"}
        onOpenChange={setOpen}
        title={t("users.dev.renameT")}
        confirmLabel={t("users.dev.renameDo")}
        confirmDisabled={trimmed === "" || trimmed === doing?.d.model}
        onConfirm={() => run(() => devicesApi.renameDevice({ deviceId: doing!.d.id, label: trimmed }), t("users.dev.renamed"))}
      >
        <TextField label={t("users.dev.renameLabel")} hint={t("users.dev.renameHint")} value={label} onChange={(e) => setLabel(e.target.value)} maxLength={40} autoComplete="off" autoFocus />
      </ConfirmModal>
      <ConfirmModal
        open={open && doing?.what === "delete"}
        onOpenChange={setOpen}
        title={t("users.dev.deleteT", { name })}
        description={t(asksRouter ? "users.dev.routerDeleteBody" : "users.dev.deleteBody")}
        confirmLabel={t("users.revoke")}
        danger
        onConfirm={() => run(() => users.revokeDevice({ deviceId: doing!.d.id }), t("users.revoked"))}
      />
      <ConfirmModal
        open={open && doing?.what === "block"}
        onOpenChange={setOpen}
        title={t("users.dev.blockT", { name })}
        description={t(asksRouter ? "users.dev.routerBlockBody" : "users.dev.blockBody")}
        confirmLabel={t("users.dev.blockDo")}
        danger
        onConfirm={() => run(() => users.revokeDevice({ deviceId: doing!.d.id, block: true }), t("users.dev.blocked"))}
      />
    </>
  );
  return { menu, dialogs };
}

/**
 * The apps on the link, one row per device: the tile of its platform, the name over "iOS 18.1 · Happ 3.4.2", and online on
 * which servers (or how long ago) on the right. Since when, all-time traffic and the fingerprint wait in a tooltip and in
 * the menu. A line under the app says when its subscription format leaves servers of the person out.
 */
export function LinkDeviceRows({ devices, active, nodeName, now, onChanged, logs }: { devices: Device[]; active?: boolean; nodeName: (id: string) => string; now: number; onChanged: () => Promise<unknown>; logs?: LogsCtl }) {
  const t = useTx();
  const fmt = useFmt();
  const { menu, dialogs } = useDeviceActions({ now, active, onChanged, logs });
  return (
    <>
      {devices.map((d) => (
        <DeviceRow
          key={d.id}
          className={cx(d.idle && "idle")}
          tile={<Tile d={platformGlyph(d)} />}
          name={deviceName(d, t)}
          badge={<DeviceBadges d={d} t={t} logs={logs} />}
          line={
            <>
              <Secondary text={appLine(d) || platformLabel(d.platform || "other", t)} details={detailsOf(d, t, fmt, now, active)} />
              <LeftOut d={d} t={t} />
              <IdleNote d={d} t={t} />
            </>
          }
          right={<Seen online={d.online} nodes={d.online ? d.onlineNodeIds.map(nodeName) : []} lastSeen={lastOnlineOf(d)} sync={d.lastSeenUnix} t={t} now={now} />}
          menu={menu(d)}
        />
      ))}
      {dialogs}
    </>
  );
}

/**
 * The place the apps without a device ID share, in one row: the link tile, the app that fetched last and what the mode
 * does with such apps (they share one place; in the strict mode they cannot connect), when they were last seen, and
 * "Disconnect" in the menu.
 */
export function SharedRow({ d, mode, now, onDisconnect }: { d: Device; mode: LinkDeviceLimit | undefined; now: number; onDisconnect: () => void }) {
  const t = useTx();
  const name = t("users.dev.shared");
  const what = mode === LinkDeviceLimit.STRICT ? t("users.dev.sharedStrict") : t("users.dev.sharedShare");
  return (
    <DeviceRow
      tile={<Tile d={P.link} />}
      className={cx("anon", d.idle && "idle")}
      name={name}
      wrapName
      badge={<IdleBadge d={d} t={t} />}
      line={
        <>
          <Secondary text={[appOf(d.client), what].filter(Boolean).join(" · ")} />
          <IdleNote d={d} t={t} />
        </>
      }
      right={<Seen online={d.online} lastSeen={lastOnlineOf(d)} sync={d.lastSeenUnix} t={t} now={now} />}
      menu={<RowMenu label={t("users.dev.menu", { name })} items={[{ label: t("users.dev.disconnect"), onClick: onDisconnect }]} />}
    />
  );
}

/**
 * "Blocked": what each blocked device was and since when, its tile in grey; "Unblock" at the end of the row (the app may register
 * again, with new keys). The rows of the card the Devices tab draws; nothing when there are none.
 */
export function BlockedList({ blocked, onChanged }: { blocked: BlockedN[]; onChanged: () => Promise<unknown> }) {
  const t = useTx();
  const fmt = useFmt();
  const toast = useToast();
  if (blocked.length === 0) return null;

  async function unblock(id: string) {
    try {
      await users.unblockDevice({ deviceId: id });
      await onChanged();
      toast(t("users.dev.unblocked"));
    } catch (e) {
      toast.error(deviceError(e, t));
    }
  }

  return (
    <section className="up-card up-blk">
      <CardHead title={t("up.blocked")}>
        <span className="up-lc up-r">{t("up.blockedHint")}</span>
      </CardHead>
      <ul>
        {blocked.map((b) => {
          const n = deviceName(b, t);
          const details = b.fingerprint ? [t("users.dev.fp", { fp: b.fingerprint })] : [];
          return (
            <DeviceRow
              key={b.id}
              tile={<Tile d={P.ban} muted />}
              name={n}
              line={<Secondary text={[appLine(b), b.blockedUnix > 0 && t("users.dev.blockedAt", { date: fmt.date(b.blockedUnix) })].filter(Boolean).join(" · ")} details={details} />}
              right={<span aria-hidden />}
              menu={
                <Button size="md" onClick={() => void unblock(b.id)} aria-label={`${t("users.dev.unblock")}: ${n}`}>
                  {t("users.dev.unblock")}
                </Button>
              }
            />
          );
        })}
      </ul>
    </section>
  );
}
