import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { DeviceKind } from "@/gen/mistgate/admin/v1/user_pb";
import { Pagination } from "@/components/ui/pagination";
import { connVia, deviceConnParts, userConnectionQuery, type DeviceConn, type Part } from "@/lib/connections";
import { cx } from "@/lib/cx";
import { clampPage } from "@/lib/paging";
import { useFmt } from "@/lib/format";
import { useT } from "@/i18n";
import { deviceName } from "./link-devices";
import type { DeviceN as Device } from "./model";
import { useTx, type Tx } from "./t";
import { CardHead } from "./user-bits";

/**
 * The facts of a counter line, joined by middle dots; trouble in the warning colour. In a narrow column the line breaks only
 * after a dot: a fact ("задержка 182 мс") stays whole and no line starts with the dot.
 */
export function PartsLine({ parts }: { parts: Part[] }) {
  return (
    <p className="text-xs leading-normal text-pretty text-muted">
      {parts.map((p, i) => (
        <span key={i}>
          {i > 0 && " "}
          <span className="whitespace-nowrap">
            <span className={cx(p.warn && "font-medium text-warn-text", p.hint && "cursor-help underline decoration-dotted underline-offset-2")} title={p.hint}>
              {p.text}
            </span>
            {i < parts.length - 1 && " ·"}
          </span>
        </span>
      ))}
    </p>
  );
}

/** A device of the person as a list names it: the shared place and the Telegram key by what they are, the rest by their own name. */
export function deviceLabel(d: Pick<Device, "model" | "platform"> & Partial<Pick<Device, "kind" | "enrolled" | "osVersion">>, t: Tx): string {
  if (d.kind === DeviceKind.LINK_SHARED) return t("users.dev.shared");
  return d.kind === DeviceKind.TELEGRAM_KEY ? t("tgproxy.key") : deviceName(d, t);
}

const connPageSize = 6;

/** The grid cell of a column: a figure, or a dash when the agent counts nothing there. */
const dash = "—";

/**
 * What the nodes counted of the person's connections in the last 24 hours (the board's .up-q table): a line per device and profile,
 * connections, drops (amber from three), the delay, the loss and the time online; what else the node saw (refusals, freezes, the reasons
 * handshakes fail) under the line. While the nodes have counted nothing the card says so.
 */
export function ConnectionCounts({ userId, devices = [], nodeName = (id) => id }: { userId: string; devices?: Device[]; nodeName?: (id: string) => string }) {
  const t = useT();
  const tx = useTx();
  const fmt = useFmt();
  const conn = useQuery(userConnectionQuery(userId)).data;
  const [wanted, setPage] = useState(1);
  if (!conn) return null;
  const page = clampPage(wanted, conn.rows.length, connPageSize);
  const name = (id: string) => {
    const d = devices.find((x) => x.id === id);
    return d ? deviceLabel(d, tx) : t("conn.deviceGone");
  };
  const missing = conn.nodesWithoutCounters.map(nodeName);
  const rows = conn.rows.slice((page - 1) * connPageSize, page * connPageSize);
  const cols = (r: DeviceConn) => [
    { l: t("up.q.connects"), v: String(r.connects), cls: "" },
    { l: t("up.q.drops"), v: String(r.drops), cls: r.drops >= 3 ? "up-warn" : "" },
    { l: t("up.q.rtt"), v: r.rttSamples > 0 ? t("up.q.ms", { n: r.rttMs }) : dash, cls: "" },
    { l: t("up.q.loss"), v: r.pktsSent >= 1000 ? `${(r.lossPermille / 10).toFixed(1)} %` : dash, cls: r.pktsSent >= 1000 && r.lossPermille >= 50 ? "up-warn" : "" },
    { l: t("up.q.online"), v: r.onlineS > 0 ? fmt.duration(r.onlineS) : dash, cls: "" },
  ];
  return (
    <section className="up-card" data-testid="conn-counts">
      <CardHead title={t("conn.title")} />
      {conn.rows.length === 0 && missing.length === 0 && <p className="up-empty">{t("conn.none")}</p>}
      {conn.rows.length > 0 && (
        <div role="table" aria-label={t("conn.title")}>
          <div role="row" className="up-q up-qh">
            <span role="columnheader">{t("up.q.device")}</span>
            <span role="columnheader">{t("up.q.nodeProfile")}</span>
            <span role="columnheader">{t("up.q.connects")}</span>
            <span role="columnheader">{t("up.q.drops")}</span>
            <span role="columnheader">{t("up.q.rtt")}</span>
            <span role="columnheader">{t("up.q.loss")}</span>
            <span role="columnheader">{t("up.q.online")}</span>
          </div>
          {rows.map((r) => {
            const extras = deviceConnParts(t, fmt, r).filter((p) => p.warn || p.hint);
            return (
              <div key={`${r.deviceId}/${r.inboundId}/${r.viaNodeId}`} data-testid="conn-row">
                <div role="row" className="up-q">
                  <b role="cell">{name(r.deviceId)}</b>
                  <span role="cell">
                    <b>{r.nodeName || r.nodeId}</b> {r.profileName}
                    {connVia(t, r) && (
                      <span data-testid="conn-via" className="up-tag up-q-via">
                        {connVia(t, r)}
                      </span>
                    )}
                  </span>
                  {cols(r).map((c) => (
                    <span key={c.l} role="cell" data-l={c.l} className={cx("mono", c.cls)}>
                      {c.v}
                    </span>
                  ))}
                </div>
                {extras.length > 0 && (
                  <div className="up-qx">
                    <PartsLine parts={extras} />
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
      <Pagination total={conn.rows.length} page={page} size={connPageSize} onPage={setPage} label={t("conn.title")} className="pb-3" />
      {missing.length > 0 && <p className="up-empty">{t("conn.oldAgents", { nodes: missing.join(", ") })}</p>}
    </section>
  );
}
