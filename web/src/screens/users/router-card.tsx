import type { ReactNode } from "react";
import { Flag } from "@/components/ui/flag";
import { Tip } from "@/components/ui/tooltip";
import { cx } from "@/lib/cx";
import { nearDay, useFmt } from "@/lib/format";
import { useNow } from "@/lib/time";
import { slots } from "@/screens/settings-pages/sx-bits";
import type { LogsCtl } from "./client-logs";
import { DeviceBadges, deviceName, IdleNote, useDeviceActions } from "./link-devices";
import type { DeviceN as Device } from "./model";
import { AppLink } from "./nav";
import { useTx } from "./t";
import { G, P } from "./user-bits";

/** Where a node of the panel stands and what it is called, by its id. */
export type NodeNames = { nodeName: (id: string) => string; nodeCountry: (id: string) => string };

/** A number or a name of a machine: left to right in a right-to-left page too ("0.3.1-beta"). */
export const Mono = ({ children }: { children: ReactNode }) => (
  <span dir="ltr" className="font-mono">
    {children}
  </span>
);

function NoData() {
  const t = useTx();
  return (
    <span className="off">
      <span aria-hidden>—</span>
      <span className="sr-only">{t("up.router.none")}</span>
    </span>
  );
}

/** "KeeneticOS 5.1.8": no box that cannot wrap, in a narrow card the number goes to a line of its own. */
export function Firmware({ os }: { os: string }) {
  const [name, ...version] = os.split(" ");
  return (
    <span dir="ltr">
      {name} {version.length > 0 && <Mono>{version.join(" ")}</Mono>}
    </span>
  );
}

/** The version of Mistgate on a router, out of its client ("Mistgate/0.3.1"). */
export const appVersion = (d: Pick<Device, "client">) => d.client.split("/")[1] ?? "";

export const NodeTag = ({ id, nodeName, nodeCountry, last = true }: { id: string; last?: boolean } & NodeNames) => (
  <span className="nd">
    {nodeCountry(id) && <Flag code={nodeCountry(id)} size={16} />}
    <span className="inline-flex">
      <Mono>{nodeName(id)}</Mono>
      {!last && ","}
    </span>
  </span>
);

/** The servers a router is on now, as the nodes count its sessions. */
export function ServersNow({ d, ...names }: { d: Device } & NodeNames) {
  const t = useTx();
  if (!d.online) return <span className="off">{t("up.router.offline")}</span>;
  const ids = d.onlineNodeIds;
  if (ids.length === 0) return <NoData />;
  const nodes = ids.map((id, i) => <NodeTag key={id} id={id} last={i === ids.length - 1} {...names} />);
  if (ids.length < 2) return nodes;
  const why = t.n("users.dev.twoNodesTip", ids.length);
  return (
    <Tip label={why}>
      <span tabIndex={0} aria-label={`${ids.map(names.nodeName).join(", ")}. ${why}`} className="nds cursor-default rounded-sm">
        {nodes}
      </span>
    </Tip>
  );
}

/** A moment in a phrase ("offline since 14:02"): the time alone today, with the day before that. */
export function useMoment() {
  const fmt = useFmt();
  const now = useNow();
  return (unix: number) => (nearDay(unix, new Date(now)) === "today" ? fmt.clock(unix) : fmt.stamp(unix));
}

/** When a router last took its subscription: "today at 14:20", "yesterday at 14:20", then the date. */
export function UpdatedAt({ unix }: { unix: number }) {
  const t = useTx();
  const fmt = useFmt();
  // "today" of a page left open turns into "yesterday" by itself
  const clock = Math.floor(useNow() / 1000);
  if (unix <= 0) return <NoData />;
  // the server's clock may be a little ahead: before midnight that is still today
  const day = nearDay(Math.min(unix, clock), new Date(clock * 1000));
  if (!day) return fmt.date(unix);
  return slots(t(day === "today" ? "node.banner.today" : "up.router.yesterday"), { time: <Mono>{fmt.clock(unix)}</Mono> });
}

/**
 * A person's Keenetic routers, a card each (the board's .kp-nx): the name (it leads to the router's page) over what it is, the ⋯ of any
 * other device, and four facts: the firmware, our client, the server it is on now and when it last took its subscription. The model is
 * the name until the router is renamed (they share a field), so it is not repeated.
 */
export function RouterCards({ userId, devices, now, onChanged, logs, ...names }: { userId: string; devices: Device[]; now: number; onChanged: () => Promise<unknown>; logs?: LogsCtl } & NodeNames) {
  const t = useTx();
  const { menu, dialogs } = useDeviceActions({ now, onChanged, logs });
  return (
    <>
      {devices.map((d) => (
        <section key={d.id} className={cx("up-card up-rtr", d.idle && "idle")}>
          <header>
            <span aria-hidden className="g">
              <G d={P.router} size={20} />
            </span>
            <div>
              <div>
                <h3>
                  <AppLink to="/users/$id/routers/$device" params={{ id: userId, device: d.id }}>
                    {deviceName(d, t)}
                  </AppLink>
                </h3>
                <DeviceBadges d={d} t={t} logs={logs} />
              </div>
              {d.model && <span>{t("users.dev.router")}</span>}
              <IdleNote d={d} t={t} />
            </div>
            {menu(d)}
          </header>
          <dl>
            <div>
              <dt>{t("up.router.firmware")}</dt>
              <dd>
                <Firmware os={d.osVersion} />
              </dd>
            </div>
            <div>
              <dt>Mistgate</dt>
              <dd>{appVersion(d) ? <Mono>{appVersion(d)}</Mono> : <NoData />}</dd>
            </div>
            <div>
              <dt>{t("up.router.server")}</dt>
              <dd>
                <ServersNow d={d} {...names} />
              </dd>
            </div>
            <div>
              <dt>{t("up.router.updated")}</dt>
              <dd>
                <UpdatedAt unix={d.lastSeenUnix} />
              </dd>
            </div>
          </dl>
        </section>
      ))}
      {dialogs}
    </>
  );
}
