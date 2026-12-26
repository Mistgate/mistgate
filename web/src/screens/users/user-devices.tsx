import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { wgGlyph } from "@/components/ui/protocol-glyphs";
import type { DeviceConfig } from "@/gen/mistgate/admin/v1/device_pb";
import { LinkDeviceLimit } from "@/gen/mistgate/admin/v1/subscription_pb";
import { UserStatus, type ProfileRef } from "@/gen/mistgate/admin/v1/user_pb";
import { ProtocolTag } from "@/components/ui/protocol-tag";
import { useToast } from "@/components/ui/toast";
import { devices as devicesApi } from "@/lib/api";
import { cx } from "@/lib/cx";
import { onlyWireGuard, shownAs } from "@/lib/series";
import { useReadonly, type Actions } from "./user-actions";
import { useLinkAppNames, settingsQuery } from "@/screens/subscriptions/queries";
import { AddDeviceModal, DeviceConfigsModal, platformLabel, wgErrorText, type DeviceRef } from "./awg-devices";
import { useClientLogs } from "./client-logs";
import { BlockedList, DeviceRow, IdleBadge, IdleNote, LinkDeviceRows, RowMenu, Secondary, Seen, SharedRow, Tile, splitDevices } from "./link-devices";
import { nowSec } from "./format";
import type { BlockedN, DeviceN as Device, UserN as User } from "./model";
import { RouterCards } from "./router-card";
import { TelegramSection, telegramShown } from "./telegram-proxy";
import { useTx } from "./t";
import { TrustTunnelSection, trustTunnelShown } from "./trusttunnel-key";
import { ConfirmModal } from "./ui";
import { ConnectionCounts } from "./user-connection";
import { CardHead, P } from "./user-bits";

/**
 * The Devices tab: the places taken (dots and the sentence), a card for each router (router-card.tsx), the apps on the link, the AmneziaVPN keys, the WireGuard keys, TrustTunnel, the blocked ones,
 * the Telegram proxy and what the nodes saw (user-connection.tsx). Every device row is alike (link-devices.tsx: the tile, the name over
 * one quiet line, the status, the ⋯). A way the person does not have and has nothing in is left out; "in the only count mode" a person
 * over the limit gets one quiet line on why nothing is refused. Logs for support live on their own tab, but a device of the Mistgate app
 * can still be asked for them from its menu here.
 */
export function DevicesPanel({
  user,
  devices,
  blocked = [],
  nodeName = (id) => id,
  nodeCountry = () => "",
  profiles,
  actions,
  onEditGroup,
  autoAdd,
  onAutoAddDone,
  onAskReset,
}: {
  user: User;
  devices: Device[];
  blocked?: BlockedN[];
  /** The name of a node by its id, for "online · de1". */
  nodeName?: (id: string) => string;
  /** The country code of a node by its id, for the flag of a link. */
  nodeCountry?: (id: string) => string;
  profiles: ProfileRef[];
  actions: Actions;
  onEditGroup: () => void;
  /** Open "Add device" on mount (the link window sends the owner here). */
  autoAdd?: boolean;
  onAutoAddDone?: () => void;
  /** The quota fix of the TrustTunnel card opens the page's "reset traffic" question. */
  onAskReset?: () => void;
}) {
  const t = useTx();
  const apps = useLinkAppNames();
  const toast = useToast();
  const readonly = useReadonly();
  const mode = useQuery(settingsQuery).data?.settings.linkDeviceLimit;
  // logs for support: the owner's, on the VPS edition (ctl is undefined for anyone else and where there are none)
  const { ctl: logs, dialogs: logDialogs } = useClientLogs(user.id);
  // the device stays set while the dialog fades out, so its text does not go blank
  const [asking, setAsking] = useState<Device | null>(null);
  const [askOpen, setAskOpen] = useState<"" | "revoke" | "rotate">("");
  const [opened, setOpened] = useState<{ device: DeviceRef; initial?: DeviceConfig[] } | null>(null);
  const used = user.devicesUsed;
  const limit = user.deviceLimit;
  const full = limit > 0 && used >= limit;
  const over = limit > 0 && used > limit;
  const awgProfiles = profiles.filter((p) => shownAs(p) === "awg");
  const wgProfiles = profiles.filter((p) => shownAs(p) === "wg");
  const canAdd = !readonly && !!user.apps?.amnezia && awgProfiles.length > 0;
  const canAddWg = !readonly && wgProfiles.length > 0; // what else stands in the way is said in the window, with the way to put it right
  const [adding, setAdding] = useState<"" | "awg" | "wg">(!autoAdd ? "" : canAdd && !full ? "awg" : canAddWg && awgProfiles.length === 0 ? "wg" : "");
  // the key just made glows once in the list (the board's .fresh)
  const [fresh, setFresh] = useState("");
  const now = nowSec();
  const { routers, link, shared, keys, trustTunnel } = splitDevices(devices);
  const showSub = !!user.apps?.happ || link.length > 0 || shared.length > 0;
  const wgKeys = keys.filter((d) => d.awgVersion === "wg");
  const awgKeys = keys.filter((d) => d.awgVersion !== "wg");
  const showKeys = awgKeys.length > 0 || (!!user.apps?.amnezia && !onlyWireGuard(profiles)); // nobody can make an AmneziaVPN key from WireGuard profiles alone
  const showWg = wgProfiles.length > 0 || wgKeys.length > 0;
  const showTg = telegramShown(user, profiles, devices);
  const showTt = trustTunnelShown(user, profiles, devices);
  const nameOf = (d: Device) => d.model || platformLabel(d.platform, t);
  const refOf = (d: Device): DeviceRef => ({ id: d.id, userId: user.id, profileId: d.awgProfileId, label: d.model, platform: d.platform, profileName: d.awgProfileName, version: d.awgVersion, address: d.address, stale: d.stale, dnsStale: d.dnsStale, routeStale: d.routeStale, route: d.awgRoute });
  const ask = (d: Device, what: "revoke" | "rotate" = "revoke") => {
    setAsking(d);
    setAskOpen(what);
  };
  const askingSub = asking !== null && !keys.includes(asking);
  const askingWg = asking?.awgVersion === "wg";
  const dots = Math.min(limit, 12);

  // a new key opens at once: the device has nothing that works until its file is on it
  async function rotate(d: Device) {
    try {
      const r = await devicesApi.rotateDeviceKeys({ deviceId: d.id });
      setOpened({ device: { ...refOf(d), stale: false, dnsStale: false, routeStale: false }, initial: r.configs });
      void actions.refresh();
      toast(t("awg.cfg.rotated"));
    } catch (e) {
      toast.error(wgErrorText(e, t));
      throw e;
    }
  }

  // the AmneziaVPN keys and the WireGuard keys: one card each, with its own button and only its own profiles
  const keyGroup = (wg: boolean) => {
    const list = wg ? wgKeys : awgKeys;
    const add = t(wg ? "awg.wg.addKey" : "awg.dev.add");
    const missing = wg ? wgProfiles.length === 0 : !!user.apps?.amnezia && awgProfiles.length === 0;
    return (
      <section className="up-card" data-testid={wg ? "keys-wg" : "keys-awg"}>
        <CardHead title={t(wg ? "awg.wg.keys" : "users.devKeys")}>
          {!wg && full && canAdd && <span className="up-lc">{t("awg.dev.full")}</span>}
          {(wg ? canAddWg : canAdd) && (
            <Button size="md" className="up-r" data-testid={wg ? "add-wg-key" : "add-key"} disabled={!wg && full} aria-label={add} onClick={() => setAdding(wg ? "wg" : "awg")}>
              {add}
            </Button>
          )}
        </CardHead>
        {missing && (
          <div className="tq-msg warn">
            <p>{wg ? t("awg.wgErr.profile_not_in_group") : t("users.awgMissing", { name: user.groupName })}</p>
            {!(wg && readonly) && (
              <Button size="md" onClick={onEditGroup}>
                {t("users.groupEdit")}
              </Button>
            )}
          </div>
        )}
        {list.length === 0 ? (
          <p className="up-empty">{t(wg ? "awg.wg.none" : "up.keysNone")}</p>
        ) : (
          <ul>
            {list.map((d) => (
              <DeviceRow
                key={d.id}
                className={cx("up-key", wg && "up-wg", d.idle && "idle", d.id === fresh && "fresh")}
                tile={<Tile d={wg ? wgGlyph : P.key} />}
                name={nameOf(d)}
                badge={
                  <>
                    <IdleBadge d={d} t={t} />
                    {(d.stale || (wg && (d.dnsStale || d.routeStale))) && <span className="up-badge warn">{t("awg.dev.stale")}</span>}
                    {d.awgRoute === "ru-direct" && <span className="up-badge ru">{t("awg.route.ru")}</span>}
                  </>
                }
                line={
                  <>
                    <Secondary
                      text={
                        <>
                          {platformLabel(d.platform, t)} ·{" "}
                          <Link to="/profiles/$id" params={{ id: d.awgProfileId }} className="text-fg hover:text-accent-text hover:underline">
                            {d.awgProfileName}
                          </Link>
                        </>
                      }
                    />
                    <IdleNote d={d} t={t} />
                  </>
                }
                right={
                  <>
                    {d.awgVersion ? <ProtocolTag protocol={wg ? "wg" : d.awgVersion.startsWith("2") ? "awg-old" : "awg"} label={wg ? undefined : `AWG ${d.awgVersion}`} className={wg ? "max-[860px]:hidden" : undefined} /> : <span aria-hidden />}
                    <Seen online={d.online} lastSeen={d.lastHandshakeUnix} never={t("users.devKeyNever")} t={t} now={now} />
                    {/* an observer may not read a key: the panel would refuse */}
                    {!(wg && readonly) && (
                      <Button size="md" aria-label={t("users.devKeyShow")} onClick={() => setOpened({ device: refOf(d) })}>
                        {t("users.devKeyShow")}
                      </Button>
                    )}
                  </>
                }
                menu={
                  wg && readonly ? undefined : (
                    <RowMenu
                      label={t("users.dev.menu", { name: nameOf(d) })}
                      items={
                        wg
                          ? [
                              { label: t("awg.cfg.rotate"), onClick: () => ask(d, "rotate"), icon: P.replace },
                              { label: t("users.revoke"), onClick: () => ask(d), danger: true, icon: P.trash },
                            ]
                          : [{ label: t("users.dev.delete"), onClick: () => ask(d), danger: true, icon: P.trash }]
                      }
                    />
                  )
                }
              />
            ))}
          </ul>
        )}
      </section>
    );
  };

  return (
    <div className="up-one">
      <div className={cx("up-sum", full && "full")}>
        {limit > 0 && (
          <span aria-hidden className="up-dots">
            {Array.from({ length: dots }, (_, i) => (
              <i key={i} className={i < used ? (full ? "full" : "on") : ""} />
            ))}
          </span>
        )}
        <b>
          <span className="font-mono">{limit > 0 ? t("users.devCount", { n: used, limit }) : used}</span> {t("up.slotsTaken")}
        </b>
        <span>
          {limit > 0 && (full ? t("up.slotsNone") : t("up.slotsFree", { n: limit - used }))} {t(routers.length > 0 ? "up.slotsNoteRouter" : "up.slotsNote")}
          {user.devicesIdle > 0 && <> {t.n("users.devIdle", user.devicesIdle)}.</>}
        </span>
        {/* in the "only count" mode nothing is refused at the limit: the line says why */}
        {over && mode === LinkDeviceLimit.TRACK && (
          <span>
            {t("users.devTrack")}{" "}
            <Link to="/subscriptions" search={{ tab: "rules" }} hash="device-limit" className="up-lk">
              {t("users.devTrackLink")}
            </Link>
          </span>
        )}
      </div>

      {routers.length === 0 && !showSub && !showKeys && !showWg && !showTg && !showTt && (
        <section className="up-card">
          <p className="up-empty pt-4">{t("users.noDevices")}</p>
        </section>
      )}

      <RouterCards userId={user.id} devices={routers} nodeName={nodeName} nodeCountry={nodeCountry} now={now} onChanged={actions.refresh} logs={logs} />

      {showSub && (
        <section className="up-card">
          <CardHead title={t("users.devSubApps")}>
            <span className="up-lc up-r">{apps}</span>
          </CardHead>
          {link.length === 0 && shared.length === 0 ? (
            <p className="up-empty">{t("up.appsNone")}</p>
          ) : (
            <ul>
              <LinkDeviceRows devices={link} active={user.status === UserStatus.ACTIVE} nodeName={nodeName} now={now} onChanged={actions.refresh} logs={logs} />
              {shared.map((d) => (
                <SharedRow key={d.id} d={d} mode={mode} now={now} onDisconnect={() => ask(d)} />
              ))}
            </ul>
          )}
        </section>
      )}

      {showKeys && keyGroup(false)}
      {showWg && keyGroup(true)}

      {showTt && (
        <TrustTunnelSection
          user={user}
          hasKeyDevice={trustTunnel.length > 0}
          countryOf={nodeCountry}
          onToggle={(on) => actions.update({ apps: { happ: !!user.apps?.happ, amnezia: !!user.apps?.amnezia, telegram: !!user.apps?.telegram, trustTunnel: on } }).catch(() => {})}
          onChanged={() => void actions.refresh()}
          actions={readonly ? undefined : actions}
          saving={actions.savingApps}
          onAskReset={onAskReset}
        />
      )}

      <BlockedList blocked={blocked} onChanged={actions.refresh} />

      {showTg && (
        <TelegramSection
          user={user}
          countryOf={nodeCountry}
          onTurnOn={() => void actions.update({ apps: { happ: !!user.apps?.happ, amnezia: !!user.apps?.amnezia, telegram: true } }).catch(() => {})}
          saving={actions.savingApps}
          onChanged={() => void actions.refresh()}
        />
      )}

      <ConnectionCounts userId={user.id} devices={devices} nodeName={nodeName} />
      {logDialogs}

      <ConfirmModal
        open={askOpen === "revoke"}
        onOpenChange={(o) => !o && setAskOpen("")}
        title={t(askingSub ? "users.devSubOffT" : askingWg ? "awg.wg.deleteT" : "users.revokeT")}
        description={askingSub ? t("users.devSubOffBody") : askingWg ? t("awg.wg.deleteBody") : t("users.revokeBody", { model: asking ? nameOf(asking) : "" })}
        confirmLabel={askingSub ? t("users.devSubOff") : t("users.revoke")}
        danger
        onConfirm={() => actions.revoke(asking!.id, askingSub ? t("users.devSubOffDone") : undefined)}
      />
      <ConfirmModal
        open={askOpen === "rotate"}
        onOpenChange={(o) => !o && setAskOpen("")}
        title={t("awg.rotate.title")}
        description={t("awg.wg.replaceBody")}
        confirmLabel={t("users.swYes")}
        onConfirm={() => rotate(asking!)}
      />
      {(["awg", "wg"] as const).map((kind) => (
        <AddDeviceModal
          key={kind}
          wg={kind === "wg"}
          blocked={kind === "awg" ? undefined : !user.apps?.amnezia ? "app_disabled" : full ? "device_limit" : undefined}
          open={adding === kind}
          onOpenChange={(o) => {
            setAdding(o ? kind : "");
            if (!o) onAutoAddDone?.();
          }}
          userId={user.id}
          userName={user.name}
          profiles={kind === "wg" ? wgProfiles : awgProfiles}
          onCreated={(device, configs) => {
            void actions.refresh();
            setOpened({ device, initial: configs });
            setFresh(device.id);
          }}
        />
      ))}
      <DeviceConfigsModal device={opened?.device ?? null} initial={opened?.initial} onClose={() => setOpened(null)} onChanged={() => void actions.refresh()} nodeName={nodeName} />
    </div>
  );
}
