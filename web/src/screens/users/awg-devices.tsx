import { ConnectError } from "@connectrpc/connect";
import { Link } from "@tanstack/react-router";
import { useEffect, useState, type ReactNode } from "react";
import { QrCode } from "@/components/qr-code";
import { Chip } from "@/components/ui/bits";
import { Button, buttonClass } from "@/components/ui/button";
import { FilterChips } from "@/components/ui/chips";
import { Flag } from "@/components/ui/flag";
import { Modal } from "@/components/ui/modal";
import { Callout, Notice } from "@/components/ui/notice";
import { Skeleton } from "@/components/ui/query-error";
import { Segmented } from "@/components/ui/segmented";
import { Select } from "@/components/ui/select";
import { TextField } from "@/components/ui/text-field";
import { useToast } from "@/components/ui/toast";
import type { DeviceConfig } from "@/gen/mistgate/admin/v1/device_pb";
import type { ProfileRef } from "@/gen/mistgate/admin/v1/user_pb";
import { devices as devicesApi, users } from "@/lib/api";
import { configKey, downloadText, guessPlatform, minClientLabel, platforms, wgDevices } from "@/lib/awg";
import { codedError } from "@/lib/coded-error";
import { cx } from "@/lib/cx";
import { errorCode, errorText, isTransient } from "@/lib/errors";
import { useCan } from "@/lib/health";
import { viaLabel } from "@/lib/relay";
import { useTx, type Tx } from "./t";
import { ConfirmModal } from "./ui";
import { CopyBtn, G, P } from "./user-bits";

/** A sentence for a failed device call: the panel's FAILED_PRECONDITION codes get their own words, the rest the usual ones. */
export const deviceError = (e: unknown, t: Tx) => codedError(e, t, "awg.err");

export const platformLabel = (p: string, t: Tx) => t.opt(`awg.platform.${p}`) ?? p;

/** What identifies one AWG device in the dialogs and the lists. */
export type DeviceRef = {
  id: string;
  userId: string;
  profileId: string;
  label: string;
  platform: string;
  profileName: string;
  version: string;
  address: string;
  stale: boolean;
  /** "" = all through the VPN, "ru-direct" = the Russian services around it. */
  route: string;
  /** Plain WireGuard says these two apart from `stale` (the settings of the profile): the DNS and the Russian services its file holds are old. */
  dnsStale?: boolean;
  routeStale?: boolean;
};

// ---- plain WireGuard: the same calls, its own words and its own look (the board's PnWgKeys) ----

type Trouble = { code: string; title?: string; text: string };

/** Why there is no WireGuard key, in its own words: the panel's code ("awg.wgErr.<code>"), else the usual sentence under what failed (`code` is "" then, and trying again makes sense). */
function wgTrouble(e: unknown, t: Tx, { opening, helper }: { opening?: boolean; helper?: boolean }): Trouble {
  const code = errorCode(ConnectError.from(e).rawMessage);
  if (opening && code === "no_inbound") return { code, title: t("awg.wg.noNode"), text: t("awg.err.no_inbound") };
  const text = (helper && t.opt(`awg.wgErr.${code}.helper`)) || t.opt(`awg.wgErr.${code}`);
  if (text) return { code, title: t.opt(`awg.wgErr.${code}.t`), text };
  return { code: "", title: t(opening ? "awg.wg.openFail" : "awg.wg.createFail"), text: isTransient(e) ? t("awg.wg.noAnswer") : deviceError(e, t) };
}

/** The same in one line, for a toast. */
export const wgErrorText = (e: unknown, t: Tx) => {
  const w = wgTrouble(e, t, { opening: true });
  return w.code && w.title ? `${w.title}. ${w.text}` : w.text;
};

/** The trouble in the window, with the button that leads to where it is put right (the profile is the owner's). */
function WgTrouble({ trouble: w, userId, profileId, onLeave, onRetry }: { trouble: Trouble; userId: string; profileId: string; onLeave: () => void; onRetry: () => void }) {
  const t = useTx();
  const owner = useCan().fix;
  const btn = buttonClass("secondary", "md");
  const action =
    w.code === "" ? (
      <Button onClick={onRetry}>{t("common.retry")}</Button>
    ) : w.code === "device_limit" || w.code === "app_disabled" ? (
      <Link to="/users/$id" params={{ id: userId }} search={{ tab: "access" }} className={btn} onClick={onLeave}>
        {t(w.code === "device_limit" ? "awg.wg.raise" : "up.tab.access")}
      </Link>
    ) : (w.code === "no_inbound" || w.code === "subnet_full") && owner && profileId ? (
      <Link to="/profiles/$id" params={{ id: profileId }} className={btn} onClick={onLeave}>
        {t("tt.toProfile")}
      </Link>
    ) : undefined;
  return (
    <Callout kind={w.code === "" ? "bad" : "warn"} alert action={action}>
      <div className="flex flex-col gap-0.5">
        {w.title && <b className="font-medium">{w.title}</b>}
        <span className={cx(w.title && "text-sec")}>{w.text}</span>
      </div>
    </Callout>
  );
}

/** The board's pills of one choice (.up-tp): the chosen one has the accent's line and wash. */
const pills = "gap-1.5 *:data-checked:border-accent-line! *:data-checked:bg-[color-mix(in_srgb,var(--accent-mark)_8%,transparent)]!";

function Labeled({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-2">
      <span className="text-[13px] text-sec">{label}</span>
      {children}
    </div>
  );
}

// ---- add ----

/**
 * "Add a device": the profile (when the group has several), the platform, a name. The configs come back at once.
 * `wg` is the window of a plain WireGuard key: its own words and kinds of device, and what stands in the way is said in the window.
 */
export function AddDeviceModal({
  open,
  onOpenChange,
  userId,
  userName,
  profiles,
  onCreated,
  wg,
  blocked,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  userId: string;
  userName: string;
  profiles: ProfileRef[];
  onCreated: (device: DeviceRef, configs: DeviceConfig[]) => void;
  wg?: boolean;
  /** WireGuard only: the code of what is already known to refuse a key ("device_limit"). */
  blocked?: string;
}) {
  const t = useTx();
  const toast = useToast();
  const helper = !useCan().fix;
  const [failed, setFailed] = useState<unknown>(null);
  const [profileId, setProfileId] = useState("");
  const [platform, setPlatform] = useState<string>(() => (wg ? "router" : guessPlatform(navigator.userAgent, navigator.maxTouchPoints)));
  const [label, setLabel] = useState("");
  const [route, setRoute] = useState("");
  const [busy, setBusy] = useState(false);
  const chosen = profiles.find((p) => p.id === profileId)?.id ?? profiles[0]?.id ?? "";
  const problem = blocked ?? failed;
  const trouble = wg && problem != null ? wgTrouble(problem, t, { helper }) : null;
  const stuck = !!trouble?.code; // the panel said no: the same call again says the same
  const setOpen = (o: boolean) => {
    if (!o) setFailed(null);
    onOpenChange(o);
  };

  async function submit() {
    if (!chosen || busy || stuck) return;
    setBusy(true);
    setFailed(null);
    try {
      const res = await devicesApi.createAwgDevice({ userId, profileId: chosen, platform, label: label.trim(), route });
      const d = res.device!;
      setOpen(false);
      setLabel("");
      onCreated({ id: d.id, userId, profileId: d.awgProfileId, label: d.model, platform: d.platform, profileName: d.awgProfileName, version: d.awgVersion, address: d.address, stale: d.stale, route: d.awgRoute }, res.configs);
    } catch (e) {
      if (wg) setFailed(e);
      else toast.error(deviceError(e, t));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal
      open={open}
      onOpenChange={setOpen}
      title={wg ? t("awg.wg.newTitle") : t("awg.add.title", { name: userName })}
      description={wg ? undefined : t("awg.add.body")}
      className={wg ? "md:max-w-[560px]" : undefined}
      closeLabel={wg ? t("common.close") : undefined}
      footer={
        <>
          <Button variant="ghost" size="md" onClick={() => setOpen(false)}>
            {t("users.cancel")}
          </Button>
          <Button variant="primary" size="md" disabled={busy || !chosen || stuck} onClick={() => void submit()}>
            {t("awg.add.do")}
          </Button>
        </>
      }
    >
      {trouble && <WgTrouble trouble={trouble} userId={userId} profileId={chosen} onLeave={() => setOpen(false)} onRetry={() => void submit()} />}
      <form
        className={cx("flex flex-col", wg ? "gap-5" : "gap-3.5")}
        onSubmit={(e) => {
          e.preventDefault();
          void submit();
        }}
      >
        {wg ? (
          <>
            <TextField label={t("awg.add.label")} value={label} onChange={(e) => setLabel(e.target.value)} maxLength={40} placeholder={t("awg.wg.namePh")} autoComplete="off" spellCheck={false} />
            <Labeled label={t("up.q.device")}>
              <FilterChips aria-label={t("up.q.device")} className={pills} value={platform} onValueChange={setPlatform} options={wgDevices.map((p) => ({ value: p, label: platformLabel(p, t) }))} />
            </Labeled>
            {profiles.length > 1 && (
              <Labeled label={t("awg.add.profile")}>
                <FilterChips
                  aria-label={t("awg.add.profile")}
                  className={pills}
                  value={chosen}
                  onValueChange={(id) => {
                    setProfileId(id);
                    setFailed(null); // another profile, another network and other nodes
                  }}
                  options={profiles.map((p) => ({ value: p.id, label: p.name }))}
                />
              </Labeled>
            )}
            <Labeled label={t("awg.add.route")}>
              <Segmented wrap aria-label={t("awg.add.route")} className="self-start max-md:w-full max-md:*:h-auto max-md:*:min-h-7 max-md:*:flex-1" value={route} onValueChange={setRoute} options={[{ value: "", label: t("awg.add.routeAll") }, { value: "ru-direct", label: t("awg.add.routeRu") }]} />
            </Labeled>
            <p className="text-[13px] leading-5 text-muted">{t("awg.wg.oneKey")}</p>
          </>
        ) : (
          <>
            {profiles.length === 0 ? (
              <Notice>{t("awg.add.noProfiles")}</Notice>
            ) : (
              profiles.length > 1 && (
                <div className="flex flex-col gap-1.5">
                  <span className="text-[11px] font-bold tracking-[0.1em] text-muted uppercase">{t("awg.add.profile")}</span>
                  <Select aria-label={t("awg.add.profile")} value={chosen} onValueChange={setProfileId} options={profiles.map((p) => ({ value: p.id, label: p.name }))} />
                  <span className="text-xs leading-snug text-muted">{t("awg.add.profileHint")}</span>
                </div>
              )
            )}
            <div className="flex flex-col gap-1.5">
              <span className="text-[11px] font-bold tracking-[0.1em] text-muted uppercase">{t("awg.add.platform")}</span>
              <Select aria-label={t("awg.add.platform")} value={platform} onValueChange={setPlatform} options={platforms.map((p) => ({ value: p, label: platformLabel(p, t) }))} />
            </div>
            <div className="flex flex-col gap-1.5">
              <span className="text-[11px] font-bold tracking-[0.1em] text-muted uppercase">{t("awg.add.route")}</span>
              <Select aria-label={t("awg.add.route")} value={route} onValueChange={setRoute} options={[{ value: "", label: t("awg.add.routeAll") }, { value: "ru-direct", label: t("awg.add.routeRu") }]} />
              {route !== "" && <span className="text-xs leading-snug text-muted">{t("awg.add.routeHint")}</span>}
            </div>
            <TextField label={t("awg.add.label")} hint={t("awg.add.labelHint")} value={label} onChange={(e) => setLabel(e.target.value)} maxLength={40} placeholder={platformLabel(platform, t)} autoComplete="off" />
          </>
        )}
        {/* a form with one text field submits on Enter only with a submit button in it */}
        <button type="submit" hidden />
      </form>
    </Modal>
  );
}

// ---- configs ----

type Loaded = { state: "loading" } | { state: "error"; error: unknown } | { state: "ready"; configs: DeviceConfig[] };

const loadConfigs = (deviceId: string): Promise<Loaded> =>
  devicesApi.getDeviceConfigs({ deviceId }).then(
    (r) => ({ state: "ready", configs: r.configs }),
    (error: unknown) => ({ state: "error", error }),
  );

/**
 * The configs of one device: a QR code of the .conf (one code for AmneziaWG and AmneziaVPN), the file, the vpn:// key,
 * the client versions and notes of that node. Read once when the dialog opens (the panel notes that the device got the
 * current epoch) and kept in this component only: the private key never enters the query cache.
 * A plain WireGuard key has the file and the QR code only, and looks as its board does (WgKey).
 */
export function DeviceConfigsModal({
  device,
  initial,
  onClose,
  onChanged,
  nodeName,
}: {
  device: DeviceRef | null;
  /** Configs the call that opened the dialog already holds (a new or rotated device). */
  initial?: DeviceConfig[];
  onClose: () => void;
  /** The device was rotated or revoked: the lists behind the dialog refresh. */
  onChanged: () => void;
  /** The name of a node by its id, for "through nl1" (WireGuard). */
  nodeName?: (id: string) => string;
}) {
  const t = useTx();
  // kept after the dialog closes so its text does not go blank while it fades out
  const [last, setLast] = useState(device);
  if (device && device !== last) setLast(device);
  const d = device ?? last;
  return (
    <Modal open={!!device} onOpenChange={(o) => !o && onClose()} title={d ? d.label || platformLabel(d.platform, t) : ""} description={d && d.version !== "wg" ? `${d.profileName} · AWG ${d.version}` : undefined} className={d?.version === "wg" ? "md:max-w-[560px]" : "md:max-w-[640px]"} closeLabel={t("common.close")}>
      {device && <ConfigsBody key={device.id} device={device} initial={initial} onClose={onClose} onChanged={onChanged} nodeName={nodeName} />}
    </Modal>
  );
}

function ConfigsBody({ device, initial, onClose, onChanged, nodeName }: { device: DeviceRef; initial?: DeviceConfig[]; onClose: () => void; onChanged: () => void; nodeName?: (id: string) => string }) {
  const t = useTx();
  const wg = device.version === "wg";
  const toast = useToast();
  const [data, setData] = useState<Loaded>(initial ? { state: "ready", configs: initial } : { state: "loading" });
  const [node, setNode] = useState("");
  const [qrFailed, setQrFailed] = useState(false);
  const [rotateOpen, setRotateOpen] = useState(false);
  const [revokeOpen, setRevokeOpen] = useState(false);
  const [rotated, setRotated] = useState(false);

  useEffect(() => {
    if (initial) return;
    let live = true;
    void loadConfigs(device.id).then((d) => live && setData(d));
    return () => {
      live = false;
    };
  }, [device.id, initial]);

  const configs = data.state === "ready" ? data.configs : [];
  // a config through an entry has the node id of the direct one: the pick is the node and the entry together
  const cfg = configs.find((c) => configKey(c) === node) ?? configs[0];

  async function copy(text: string) {
    try {
      await navigator.clipboard.writeText(text);
      toast(t("common.copied"));
    } catch {
      toast(t("common.copyFailed"));
    }
  }

  async function rotate() {
    try {
      const r = await devicesApi.rotateDeviceKeys({ deviceId: device.id });
      setData({ state: "ready", configs: r.configs });
      setQrFailed(false);
      setRotated(true);
      onChanged();
      toast(t("awg.cfg.rotated"));
    } catch (e) {
      toast.error(wg ? wgErrorText(e, t) : deviceError(e, t));
      throw e;
    }
  }

  async function revoke() {
    try {
      await users.revokeDevice({ deviceId: device.id });
    } catch (e) {
      toast.error(errorText(e, t));
      throw e;
    }
    onChanged();
    toast(t("users.revoked"));
    onClose();
  }

  const confirms = (
    <>
      <ConfirmModal open={rotateOpen} onOpenChange={setRotateOpen} title={t("awg.rotate.title")} description={t(wg ? "awg.wg.replaceBody" : "awg.rotate.body")} confirmLabel={t(wg ? "users.swYes" : "awg.cfg.rotate")} onConfirm={rotate} />
      <ConfirmModal
        open={revokeOpen}
        onOpenChange={setRevokeOpen}
        title={t(wg ? "awg.wg.deleteT" : "users.revokeT")}
        description={wg ? t("awg.wg.deleteBody") : t("users.revokeBody", { model: device.label || platformLabel(device.platform, t) })}
        confirmLabel={t("users.revoke")}
        danger
        onConfirm={revoke}
      />
    </>
  );

  if (wg)
    return (
      <>
        {data.state === "loading" ? (
          <div role="status" aria-label={t("common.loading")} className="flex flex-col gap-4">
            <Skeleton className="h-8 w-2/3" />
            <Skeleton className="h-24" />
          </div>
        ) : cfg ? (
          <WgKey
            device={device}
            configs={configs}
            cfg={cfg}
            fresh={rotated}
            qrFailed={qrFailed}
            onQrFail={() => setQrFailed(true)}
            onPick={(v) => {
              setNode(v);
              setQrFailed(false);
            }}
            nodeName={nodeName}
          />
        ) : (
          // an empty answer is the same as "no node may serve it"
          <WgTrouble
            trouble={wgTrouble(data.state === "error" ? data.error : "no_inbound", t, { opening: true })}
            userId={device.userId}
            profileId={device.profileId}
            onLeave={onClose}
            onRetry={() => {
              setData({ state: "loading" });
              void loadConfigs(device.id).then(setData);
            }}
          />
        )}
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-4">
          <Button onClick={() => setRotateOpen(true)}>{t("awg.cfg.rotate")}</Button>
          <Button variant="ghostDanger" onClick={() => setRevokeOpen(true)}>
            {t("users.revoke")}
          </Button>
        </div>
        {confirms}
      </>
    );
  if (data.state === "loading") return <p className="py-6 text-center text-sm text-muted">{t("common.loading")}</p>;
  if (data.state === "error") return <Notice tone="danger">{deviceError(data.error, t)}</Notice>;
  if (!cfg) return <Notice>{t("awg.cfg.none")}</Notice>;

  // the path through an entry sits right under the direct config of its node, named "de1 · via RU"; the IPv6 one is "de1 · IPv6"
  const pathOf = (c: DeviceConfig) => (c.viaNodeId ? viaLabel(t, c.viaCountry) : c.ipv6 ? "IPv6" : "");
  const via = pathOf(cfg);
  const direct = device.route === "ru-direct";
  const nameOf = (c: DeviceConfig) => (pathOf(c) ? `${c.nodeName} · ${pathOf(c)}` : c.nodeName);
  const nodeOptions = configs.map((c) => ({ value: configKey(c), label: nameOf(c), icon: c.countryCode ? <Flag code={c.countryCode} /> : undefined }));
  return (
    <div className="flex flex-col gap-3.5">
      <div className="flex flex-wrap gap-1.5">
        <Chip mono>{device.address || "—"}</Chip>
        <Chip>{t("awg.cfg.keyInside")}</Chip>
        {direct && <Chip>{t("awg.route.ru")}</Chip>}
      </div>
      {cfg.stale && <Notice>{t("awg.cfg.stale")}</Notice>}
      {via && <Notice tone="quiet">{t("awg.cfg.viaNote", { via })}</Notice>}
      {direct && <Notice tone="quiet">{t("awg.cfg.qrDirect")}</Notice>}

      <div className="flex flex-col items-center gap-4 md:flex-row md:items-start">
        {direct ? null : (
          <div className="flex flex-none flex-col items-center gap-2">
            {qrFailed ? (
              <p className="max-w-[220px] rounded-xl bg-surface-2 p-3 text-center text-xs leading-snug text-muted">{t("awg.cfg.qrTooLong")}</p>
            ) : (
              <QrCode value={cfg.conf} label={t("awg.cfg.qrLabel")} size={252} onFail={() => setQrFailed(true)} />
            )}
            <span className="max-w-[240px] text-center text-[11px] leading-snug text-muted">{t("awg.cfg.qrHint")}</span>
          </div>
        )}
        <div className="flex w-full min-w-0 flex-1 flex-col gap-2.5">
          {nodeOptions.length > 1 ? (
            <div className="flex flex-col gap-1.5">
              <span className="text-[11px] font-bold tracking-[0.1em] text-muted uppercase">{t("awg.cfg.node")}</span>
              <Select aria-label={t("awg.cfg.node")} value={configKey(cfg)} onValueChange={(v) => { setNode(v); setQrFailed(false); }} options={nodeOptions} />
            </div>
          ) : (
            <span className="flex items-center gap-2 text-[13px] font-bold">
              {cfg.countryCode && <Flag code={cfg.countryCode} />}
              {nameOf(cfg)}
            </span>
          )}
          <Button variant="primary" size="md" full onClick={() => downloadText(cfg.confFilename || "awg.conf", cfg.conf)}>
            {t("awg.cfg.download")}
          </Button>
          <Button variant="secondary" size="md" full onClick={() => void copy(cfg.vpnKey)}>
            {t("awg.cfg.copyKey")}
          </Button>
          <Button variant="ghost" size="md" full onClick={() => void copy(cfg.conf)}>
            {t("awg.cfg.copyConf")}
          </Button>
          <span className="text-[11px] leading-snug text-muted">{t("awg.cfg.keyHint")}</span>
        </div>
      </div>

      {cfg.warnings.map((w) => (
        <Notice key={w}>{t.opt(`awg.cfgWarn.${w}`) ?? w}</Notice>
      ))}
      {cfg.minClients.length > 0 && (
        <div className="flex flex-col gap-1.5">
          <span className="text-[11px] font-bold tracking-[0.1em] text-muted uppercase">{t("awg.cfg.minClients")}</span>
          <div className="flex flex-wrap gap-1.5">
            {cfg.minClients.map((c) => (
              <Chip key={c.app} mono>
                {minClientLabel(c.app, c.minVersion, t("awg.clients.only20"))}
              </Chip>
            ))}
          </div>
        </div>
      )}

      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-3">
        <div className="flex gap-1.5">
          <Button variant="secondary" size="sm" onClick={() => setRotateOpen(true)}>
            {t("awg.cfg.rotate")}
          </Button>
          <Button variant="danger" size="sm" onClick={() => setRevokeOpen(true)}>
            {t("users.revoke")}
          </Button>
        </div>
        <Button variant="ghost" size="md" onClick={onClose}>
          {t("common.close")}
        </Button>
      </div>

      {confirms}
    </div>
  );
}

/** The button that asked for the code is gone once it shows: the focus goes to what came instead. */
const takeFocus = (el: HTMLElement | null) => el?.focus();

/**
 * What a plain WireGuard key gives: the .conf as a file and as a QR code, no vpn:// and no list of clients. A phone scans, so its QR code
 * comes first; anything else takes the file and may ask for the code. Each path of a node (IPv6, through another node) is a file of its own.
 */
function WgKey({ device, configs, cfg, fresh, qrFailed, onQrFail, onPick, nodeName }: { device: DeviceRef; configs: DeviceConfig[]; cfg: DeviceConfig; fresh: boolean; qrFailed: boolean; onQrFail: () => void; onPick: (key: string) => void; nodeName?: (id: string) => string }) {
  const t = useTx();
  const [asked, setAsked] = useState(false);
  const phone = device.platform === "phone";
  const direct = device.route === "ru-direct"; // the list of networks does not fit in a code
  const qr = !direct && (phone || asked);
  const pathOf = (c: DeviceConfig) => {
    if (!c.viaNodeId) return c.ipv6 ? "IPv6" : "";
    const entry = nodeName?.(c.viaNodeId);
    return entry && entry !== c.viaNodeId ? t("relay.via", { cc: entry }) : viaLabel(t, c.viaCountry);
  };
  const server = (c: DeviceConfig) => (
    <span className="inline-flex items-center gap-2">
      {c.countryCode && <Flag code={c.countryCode} />}
      <b className="font-mono font-medium">{c.nodeName}</b>
      {pathOf(c) && <span className="text-xs text-muted">{pathOf(c)}</span>}
    </span>
  );
  // the panel notes the new file as taken when it hands it out, so what was old is read from the list as it was before
  const old = fresh ? [] : [(device.stale || cfg.stale) && t("awg.wg.stale"), device.dnsStale && t("awg.wg.staleDns"), device.routeStale && t("awg.wg.staleRoute")].filter((x) => !!x);
  const via = pathOf(cfg);
  const file = (
    <div className="flex flex-col gap-3 rounded-xl border border-line p-3">
      <div className="flex items-center gap-3 max-md:flex-wrap">
        <span aria-hidden className="grid size-9 flex-none place-items-center rounded-lg bg-step text-sec">
          <G d={P.file} />
        </span>
        <b dir="ltr" className="min-w-0 flex-1 truncate font-mono text-sm font-medium rtl:text-end">
          {cfg.confFilename}
        </b>
        <Button variant={qr && phone && !qrFailed ? "secondary" : "primary"} className="max-md:w-full" onClick={() => downloadText(cfg.confFilename, cfg.conf)}>
          <G d={P.download} size={16} />
          {t("awg.cfg.download")}
        </Button>
      </div>
      <div className="flex flex-wrap gap-2 max-md:*:flex-auto">
        <CopyBtn value={cfg.conf} label={t("awg.cfg.copyConf")} />
        {!direct && !qr && (
          <Button onClick={() => setAsked(true)}>
            <G d={P.qr} size={16} />
            {t("up.tt.qr")}
          </Button>
        )}
      </div>
    </div>
  );
  const code =
    qr &&
    (qrFailed ? (
      <p ref={asked ? takeFocus : undefined} tabIndex={-1} className="text-[13px] leading-5 text-muted outline-none">{t("awg.wg.qrTooLong")}</p>
    ) : (
      <div ref={asked ? takeFocus : undefined} tabIndex={-1} className="flex flex-col items-center gap-3 text-center outline-none">
        <QrCode value={cfg.conf} label={t("awg.cfg.qrLabel")} size={264} onFail={onQrFail} />
        <p className="max-w-[320px] text-[13px] leading-5 text-pretty text-sec">{t("awg.wg.qrHint")}</p>
      </div>
    ));
  return (
    <>
      {old.length > 0 && (
        <Callout kind="warn">
          <ul className="flex flex-col gap-1">
            {old.map((x) => (
              <li key={String(x)}>{x}</li>
            ))}
          </ul>
        </Callout>
      )}
      <Labeled label={t("up.router.server")}>
        {configs.length > 1 ? (
          <FilterChips aria-label={t("up.router.server")} className={pills} value={configKey(cfg)} onValueChange={onPick} options={configs.map((c) => ({ value: configKey(c), label: server(c) }))} />
        ) : (
          <span className="text-[13px]">{server(cfg)}</span>
        )}
      </Labeled>
      {via && <Notice tone="quiet">{t("awg.wg.viaNote", { via })}</Notice>}
      {/* in the order it is read, not only seen */}
      {phone && code}
      {file}
      {!phone && code}
      {direct && <p className="text-[13px] leading-5 text-muted">{t("awg.wg.qrDirect")}</p>}
      {cfg.warnings.map((w) => (
        <Notice key={w}>{t.opt(`awg.wgWarn.${w}`) ?? t.opt(`awg.cfgWarn.${w}`) ?? w}</Notice>
      ))}
      <p className="flex items-center gap-2 text-[13px] leading-5 text-warn-text">
        <G d={P.lock} size={14} />
        {t("awg.wg.keyInside")}
      </p>
    </>
  );
}
