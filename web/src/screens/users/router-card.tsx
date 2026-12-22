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
import { useTx } from "./t";
import { G, P } from "./user-bits";

/** A number or a name of a machine: left to right in a right-to-left page too ("0.3.1-beta"). */
const Mono = ({ children }: { children: ReactNode }) => (
  <span dir="ltr" className="font-mono">
    {children}
  </span>
);

/**
 * A person's Keenetic routers, a card each (the board's .kp-nx): the name over what it is, the ⋯ of any other device, and four facts:
 * the firmware, our client, the server it is on now and when it last took its subscription. When it was last online is not said: it has
 * no page yet to go and look at. The model is the name until the router is renamed (they share a field), so it is not repeated.
 */
export function RouterCards({ devices, nodeName, nodeCountry, now, onChanged, logs }: { devices: Device[]; nodeName: (id: string) => string; nodeCountry: (id: string) => string; now: number; onChanged: () => Promise<unknown>; logs?: LogsCtl }) {
  const t = useTx();
  const fmt = useFmt();
  // "today" of a page left open turns into "yesterday" by itself
  const clock = Math.floor(useNow() / 1000);
  const { menu, dialogs } = useDeviceActions({ now, onChanged, logs });

  const none = (
    <span className="off">
      <span aria-hidden>—</span>
      <span className="sr-only">{t("up.router.none")}</span>
    </span>
  );
  const firmware = (d: Device) => {
    const [os, ...version] = d.osVersion.split(" ");
    // no box that cannot wrap: in a narrow card the number goes to a line of its own
    return (
      <span dir="ltr">
        {os} {version.length > 0 && <Mono>{version.join(" ")}</Mono>}
      </span>
    );
  };
  const server = (d: Device) => {
    if (!d.online) return <span className="off">{t("up.router.offline")}</span>;
    const ids = d.onlineNodeIds;
    if (ids.length === 0) return none;
    const nodes = ids.map((id, i) => (
      <span key={id} className="nd">
        {nodeCountry(id) && <Flag code={nodeCountry(id)} size={16} />}
        <span className="inline-flex">
          <Mono>{nodeName(id)}</Mono>
          {i < ids.length - 1 && ","}
        </span>
      </span>
    ));
    if (ids.length < 2) return nodes;
    const why = t.n("users.dev.twoNodesTip", ids.length);
    return (
      <Tip label={why}>
        <span tabIndex={0} aria-label={`${ids.map(nodeName).join(", ")}. ${why}`} className="nds cursor-default rounded-sm">
          {nodes}
        </span>
      </Tip>
    );
  };
  const updated = (unix: number) => {
    if (unix <= 0) return none;
    // the server's clock may be a little ahead: before midnight that is still today
    const day = nearDay(Math.min(unix, clock), new Date(clock * 1000));
    if (!day) return fmt.date(unix);
    return slots(t(day === "today" ? "node.banner.today" : "up.router.yesterday"), { time: <Mono>{fmt.clock(unix)}</Mono> });
  };

  return (
    <>
      {devices.map((d) => {
        const client = d.client.split("/")[1];
        return (
          <section key={d.id} className={cx("up-card up-rtr", d.idle && "idle")}>
            <header>
              <span aria-hidden className="g">
                <G d={P.router} size={20} />
              </span>
              <div>
                <div>
                  <h3>{deviceName(d, t)}</h3>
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
                <dd>{firmware(d)}</dd>
              </div>
              <div>
                <dt>Mistgate</dt>
                <dd>{client ? <Mono>{client}</Mono> : none}</dd>
              </div>
              <div>
                <dt>{t("up.router.server")}</dt>
                <dd>{server(d)}</dd>
              </div>
              <div>
                <dt>{t("up.router.updated")}</dt>
                <dd>{updated(d.lastSeenUnix)}</dd>
              </div>
            </dl>
          </section>
        );
      })}
      {dialogs}
    </>
  );
}
