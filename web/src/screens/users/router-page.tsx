import { Code } from "@connectrpc/connect";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import type { ReactNode } from "react";
import type { Tone } from "@/components/ui/icons";
import { buttonClass } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/notice";
import { Pending, QueryError } from "@/components/ui/query-error";
import { Tip } from "@/components/ui/tooltip";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import type { RouterStatus } from "@/gen/mistgate/admin/v1/router_pb";
import { cx } from "@/lib/cx";
import { useEffectsEnabled } from "@/lib/effects";
import { minutesText, useFmt } from "@/lib/format";
import type { Plain } from "@/lib/plain";
import { protocolName } from "@/lib/series";
import { meQuery } from "@/lib/session";
import { useNow } from "@/lib/time";
import { slots } from "@/screens/settings-pages/sx-bits";
import { useClientLogs } from "./client-logs";
import { agoText } from "./format";
import { DeviceBadges, deviceName, IdleNote, isRouter, useDeviceActions } from "./link-devices";
import type { DetailN, DeviceN as Device } from "./model";
import { AppLink } from "./nav";
import { appVersion, Firmware, Mono, NodeTag, ServersNow, UpdatedAt, useMoment, type NodeNames } from "./router-card";
import { RouterCommands } from "./router-commands";
import { RouterLogin } from "./router-login";
import { isCode, routerQuery, userDetailQuery } from "./rpc";
import { useTx } from "./t";
import { G, P } from "./user-bits";
import { NoUser } from "./user-detail";
import "./user.css";

type Router = Plain<RouterStatus>;
type State = NonNullable<Router["state"]>;

/** /users/$id/routers/$device: what one router of a person said of itself, and the commands to it. */
export function RouterScreen() {
  const { id = "", device = "" } = useParams({ strict: false }) as { id?: string; device?: string };
  return <RouterPage userId={id} deviceId={device} />;
}

export function RouterPage({ userId, deviceId }: { userId: string; deviceId: string }) {
  const t = useTx();
  const q = useQuery({ ...userDetailQuery(userId), enabled: userId !== "" });
  if (isCode(q.error, Code.NotFound)) return <NoUser />;
  // a refresh that failed leaves the last answer on the screen: it says itself how old it is
  if (!q.data) return q.isError ? <QueryError error={q.error} onRetry={() => void q.refetch()} /> : <Pending />;
  const device = q.data.devices.find((d) => d.id === deviceId && isRouter(d));
  if (device) return <RouterDetail key={device.id} data={q.data} d={device} old={q.isError} />;
  return (
    <EmptyState
      title={t("rtr.gone")}
      action={
        <AppLink to="/users/$id" params={{ id: userId }} search={{ tab: "devices" }} className={buttonClass("secondary", "lg")}>
          {t("rtr.goneBack")}
        </AppLink>
      }
    >
      {t("rtr.goneBody")}
    </EmptyState>
  );
}

/** `old`: the person could not be refreshed, so what the nodes see of the device may be over. */
function RouterDetail({ data, d, old }: { data: DetailN; d: Device; old: boolean }) {
  const t = useTx();
  const fx = useEffectsEnabled();
  const qc = useQueryClient();
  const now = Math.floor(useNow() / 1000);
  const q = useQuery(routerQuery(d.id));
  const owner = useQuery(meQuery).data?.admin?.role === Role.OWNER;
  const { ctl: logs, dialogs: logDialogs } = useClientLogs(data.user.id);
  const { menu, dialogs } = useDeviceActions({ now, onChanged: () => qc.invalidateQueries({ queryKey: ["users"] }), logs });
  const names: NodeNames = {
    nodeName: (id) => data.nodeAccess.find((n) => n.nodeId === id)?.nodeName ?? id,
    nodeCountry: (id) => data.nodeAccess.find((n) => n.nodeId === id)?.countryCode ?? "",
  };
  const router = q.data?.router;
  const state = router?.state;
  const name = deviceName(d, t);
  const model = state?.model ?? "";
  const os = state?.os || d.osVersion;
  const app = state?.app || appVersion(d);
  return (
    <div className={cx("up rt", fx && "up-fx")}>
      <AppLink to="/users/$id" params={{ id: data.user.id }} search={{ tab: "devices" }} className="up-back">
        <G d={P.back} size={16} />
        {t("rtr.back", { name: data.user.name })}
      </AppLink>
      <header className="up-h">
        <span aria-hidden className="rt-g">
          <G d={P.router} size={26} />
        </span>
        <div className="up-ht">
          <div className="up-h1">
            <h1>{name}</h1>
            {router !== undefined && <LinkPill router={router} d={d} names={names} stale={q.isError || old} />}
            {router && router.seenUnix > 0 && <LevelPill level={router.level} />}
            <DeviceBadges d={d} t={t} logs={logs} />
          </div>
          <div className="up-meta">
            {model && model !== name && <bdi>{model}</bdi>}
            <Firmware os={os} />
            {app && (
              <span dir="ltr">
                Mistgate <Mono>{app}</Mono>
              </span>
            )}
            {router?.online && router.seenUnix > 0 && <span>{t("rtr.seen", { when: agoText(router.seenUnix, t, now) })}</span>}
            <IdleNote d={d} t={t} />
          </div>
        </div>
        {menu(d)}
      </header>
      {router === undefined ? q.isError ? <QueryError error={q.error} onRetry={() => void q.refetch()} /> : <Pending /> : (
        <>
          <StateCard router={router} d={d} names={names} />
          {owner && router && <RouterLogin deviceId={d.id} name={name} level={router.level} />}
          <RouterCommands deviceId={d.id} router={router} commands={q.data!.commands} stale={q.isError} />
        </>
      )}
      {dialogs}
      {logDialogs}
    </div>
  );
}

/** Whether the router is reached now, and how. One that never talked to the panel is known only by its sessions on the nodes. */
function LinkPill({ router, d, names, stale }: { router: Router | null; d: Device; names: NodeNames; stale: boolean }) {
  const t = useTx();
  const moment = useMoment();
  const throughVpn = (id: string | undefined) => {
    const node = id ? names.nodeName(id) : "";
    // a node that is gone has no name here, only its id
    return node && node !== id ? t("rtr.onVpnNode", { node }) : t("rtr.onVpn");
  };
  let tone = "ok";
  let text: string;
  // the panel does not answer any more: whether the router is reached now is not known
  if (stale) return null;
  // a router that stopped asking the panel may still be on the nodes: they see it
  if (!router || (!router.online && d.online)) {
    if (!d.online) return null;
    text = throughVpn(d.onlineNodeIds.length === 1 ? d.onlineNodeIds[0] : "");
  } else if (!router.online) {
    [tone, text] = router.seenUnix > 0 ? ["crit", t("rtr.off", { time: moment(router.seenUnix) })] : ["", t("rtr.never")];
  } else if (router.stateUnix < router.seenUnix) text = t("rtr.on"); // it came with an older request: the way may have changed since
  else if (router.state?.via === "vpn") text = throughVpn(router.state.nodeId);
  else text = t(router.state?.via === "direct" ? "rtr.onDirect" : "rtr.on");
  return (
    <span className={cx("up-pill", tone)}>
      <i aria-hidden />
      {text}
    </span>
  );
}

const levels: Record<string, { cls: string; glyph: string }> = {
  full: { cls: "ok", glyph: P.check },
  consent: { cls: "ask", glyph: P.person },
  subscription: { cls: "", glyph: P.lock },
  unset: { cls: "", glyph: P.lock },
};

/** What the router's owner lets the panel do. Shown only: it is chosen on the router, so the pill is no button. */
function LevelPill({ level }: { level: string }) {
  const t = useTx();
  const label = t.opt(`rtr.level.${level}`);
  const look = levels[level];
  if (!label || !look) return null;
  const tip = t("rtr.levelTip");
  return (
    <Tip label={tip}>
      <span tabIndex={0} role="note" aria-label={`${label}. ${tip}`} className={cx("up-pill cursor-default", look.cls)}>
        <G d={look.glyph} size={16} />
        {label}
      </span>
    </Tip>
  );
}

type Tile = { id: string; glyph: string; tone?: Tone | "crit"; label: string; value: ReactNode; off?: boolean; sub?: ReactNode; alert?: string };

function StateCard({ router, d, names }: { router: Router | null; d: Device; names: NodeNames }) {
  const t = useTx();
  const moment = useMoment();
  const state = router?.state;
  const old = !!state && !router.online;
  const tiles = useTiles(state, router?.stateUnix ?? 0, d, names);
  // before its first request the level is not the router's word yet
  const few = !router?.seenUnix ? "" : router.level === "subscription" ? t("rtr.fewSubscription") : router.level === "unset" ? t("rtr.fewUnset") : "";
  return (
    <>
      {router && !router.trusted && <Note glyph={P.lock} title={t("rtr.trust.t")} line={t("rtr.trust.b")} />}
      {!router && <Note glyph={P.info} title={t("rtr.none.t")} line={t("rtr.none.b")} />}
      {router && !state && <Note glyph={P.clock} title={t("rtr.wait.t")} line={t("rtr.wait.b")} />}
      <section className={cx("up-card rt-st", old && "old")} aria-labelledby="rt-state">
        <div className="up-chd">
          <h2 id="rt-state">{t("rtr.state")}</h2>
          {router && state && router.stateUnix > 0 && <p>{t(old ? "rtr.asOfOld" : "rtr.asOf", { time: moment(router.stateUnix) })}</p>}
        </div>
        <dl data-n={tiles.length}>
          {tiles.map((x) => (
            <div key={x.id}>
              <dt>
                <span aria-hidden className={cx("g", x.tone === "crit" && "crit")} data-tone={x.tone === "crit" ? undefined : x.tone}>
                  <G d={x.glyph} size={20} />
                </span>
                {x.label}
              </dt>
              <dd className={cx("v", x.off && "off")}>{x.value}</dd>
              {x.sub && <dd>{x.sub}</dd>}
              {x.alert && <dd className="alert">{x.alert}</dd>}
            </div>
          ))}
        </dl>
        {few && <p className="rt-few">{few}</p>}
      </section>
    </>
  );
}

function Note({ glyph, title, line }: { glyph: string; title: string; line: string }) {
  return (
    <div className="up-ban rt-note" role="status">
      <span className="g" aria-hidden>
        <G d={glyph} size={20} />
      </span>
      <div>
        <b>{title}</b>
        <span>{line}</span>
      </div>
    </div>
  );
}

/** The tiles, only of what was told: a field that is empty has no tile. What the subscription knows stands in for the server and the refresh. */
function useTiles(state: State | undefined, stateUnix: number, d: Device, names: NodeNames): Tile[] {
  const t = useTx();
  const fmt = useFmt();
  const moment = useMoment();
  const tiles: Tile[] = [];

  const first: Tile = state?.vpn
    ? vpnTile(state, t, names)
    : { id: "vpn", glyph: P.server, tone: "mint", label: t("up.router.server"), value: <ServersNow d={d} {...names} />, sub: t("rtr.byNodes") };
  // only the router's own word: neither its setting nor a blocked VPN says it
  tiles.push(state?.netClosed ? { ...first, tone: "crit", alert: t("rtr.netClosed") } : first);

  if (state) {
    const { cpu, startedUnix, memMb, memFreeMb, check, killSwitch } = state;
    // by the time of the state, not by the clock: a router that is gone does not go on running
    const up = startedUnix > 0 && stateUnix >= startedUnix ? t("rtr.up", { time: minutesText(t, (stateUnix - startedUnix) / 60) }) : "";
    if (cpu !== undefined || up)
      tiles.push({ id: "cpu", glyph: P.gauge, tone: "rose", label: t("rtr.cpu"), ...(cpu === undefined ? { value: t("rtr.notTold"), off: true } : { value: <Mono>{cpu}%</Mono> }), sub: up });
    if (memMb > 0) {
      const mb = (n: number) => `${fmt.num(n, 0)} ${t("unit.MB")}`;
      const told = memFreeMb > 0 && memFreeMb <= memMb;
      tiles.push({ id: "mem", glyph: P.box, tone: "sky", label: t("rtr.mem"), value: <bdi>{mb(told ? memMb - memFreeMb : memMb)}</bdi>, sub: told ? t("rtr.memOf", { total: mb(memMb) }) : t("rtr.memTotal") });
    }
    if (check) {
      const at = check.atUnix > 0 ? moment(check.atUnix) : "";
      const why = check.code ? (t.opt(`rtr.why.${check.code}`) ?? slots(t("rtr.whyOther"), { code: <Mono>{check.code}</Mono> })) : t("rtr.whyNone");
      tiles.push(
        check.ok
          ? { id: "check", glyph: P.check, tone: "mint", label: t("rtr.check"), value: t("rtr.checkOk"), sub: at && <bdi>{at}</bdi> }
          : { id: "check", glyph: P.warn, tone: "crit", label: t("rtr.check"), value: t("rtr.checkBad"), sub: at ? slots(t("rtr.checkLine"), { why, time: <bdi>{at}</bdi> }) : why },
      );
    }
    if (killSwitch !== undefined) tiles.push({ id: "kill", glyph: P.shield, tone: "sage", label: t("rtr.kill"), value: t(killSwitch ? "rtr.killOn" : "rtr.killOff") });
  }

  tiles.push({ id: "sub", glyph: P.replace, tone: "lavender", label: t("up.router.updated"), value: <UpdatedAt unix={Math.max(state?.refreshedUnix ?? 0, d.lastSeenUnix)} /> });
  return tiles;
}

function vpnTile(state: State, t: ReturnType<typeof useTx>, names: NodeNames): Tile {
  const { vpn, nodeId } = state;
  const protocol = state.protocol && <bdi>{protocolName(state.protocol)}</bdi>;
  if (vpn === "other_subscription") return { id: "vpn", glyph: P.link, tone: "sand", label: t("rtr.sub"), value: t("rtr.subOther"), sub: t("rtr.subOtherLine") };
  // a node that is gone has no name here, only its id
  if (vpn === "connected" && nodeId && names.nodeName(nodeId) !== nodeId) return { id: "vpn", glyph: P.server, tone: "mint", label: t("up.router.server"), value: <NodeTag id={nodeId} {...names} />, sub: protocol };
  const value = t.opt(`rtr.vpn.${vpn}`);
  if (!value) return { id: "vpn", glyph: P.power, label: "VPN", value: t("rtr.vpnUnknown"), sub: <Mono>{vpn}</Mono> };
  const tone = ({ connected: "mint", connecting: "sand", error: "crit", blocked: "crit" } as const)[vpn];
  return { id: "vpn", glyph: P.power, tone, label: "VPN", value, sub: protocol };
}
