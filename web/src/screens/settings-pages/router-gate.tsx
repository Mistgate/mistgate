import { useQuery } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState } from "react";
import { CopyButton } from "@/components/copy-button";
import { useT } from "@/i18n";
import { cx } from "@/lib/cx";
import { useFmt } from "@/lib/format";
import { routerGateQuery } from "@/lib/queries";
import { gateState, type Gate } from "@/lib/routergate";
import { P } from "../users/user-bits";
import { GateDialog, GateOffDialog, type GateFormDemo } from "./router-gate-dialogs";
import { BusyButton, CmdRow, Foot, Row, Rows, Sec, Spin } from "./sx-bits";
import "./mirrors.css";

type Asked = "set" | "off";
/** What a dev-kit scene opens: a window and what was typed in it. */
export type GateDemo = { window?: Asked; form?: GateFormDemo };

/** "Remote sign-in to the routers", for the owner: the node it goes through, its domain, and the CAA records of the routers. */
export function RouterGateCard({ demo }: { demo?: GateDemo }) {
  const t = useT();
  const q = useQuery(routerGateQuery);
  const gate = q.data;
  const [asked, setAsked] = useState<Asked | null>(demo?.window ?? null);
  const heading = useRef<HTMLSpanElement>(null);
  const trigger = useRef<HTMLElement | null>(null);
  const ask = (next: Asked, from: HTMLElement) => {
    trigger.current = from;
    setAsked(next);
  };
  const close = () => setAsked(null);
  useLayoutEffect(() => {
    if (asked || !trigger.current) return;
    const from = trigger.current;
    trigger.current = null;
    // after the window's own focus cleanup; the buttons of a gate that was turned off are gone
    queueMicrotask(() => (from.isConnected ? from : heading.current)?.focus({ preventScroll: true }));
  }, [asked]);

  return (
    <Sec tone="lav" d={P.router} data-card="routergate" title={<span ref={heading} tabIndex={-1}>{t("set.domains.gate.title")}</span>}>
      {q.isPending && (
        <div className="mr-sk" role="status" aria-busy="true" aria-label={t("set.domains.gate.loading")}>
          <i className="sk" />
          <i className="sk" />
        </div>
      )}
      {q.isError && !gate && (
        <div className="mr-er" role="alert">
          <i className="rw-gl bad" aria-hidden />
          <div>
            <b>{t("set.domains.gate.loadFailed")}</b>
            <span>{t("set.domains.mirror.loadFailedHint")}</span>
          </div>
          <BusyButton size="sm" busy={q.isFetching} onClick={() => void q.refetch()}>{t("sx.err.retry")}</BusyButton>
        </div>
      )}
      {gate && !gate.nodeId && (
        <>
          <p className="sb-lead">{t("set.domains.gate.intro")}</p>
          <Foot><BusyButton variant="primary" onClick={(e) => ask("set", e.currentTarget)}>{t("rtr.login.setUp")}</BusyButton></Foot>
        </>
      )}
      {gate?.nodeId && (
        <>
          <Facts gate={gate} />
          <Records gate={gate} />
          <Foot>
            <BusyButton onClick={(e) => ask("set", e.currentTarget)}>{t("set.domains.gate.edit")}</BusyButton>
            <BusyButton variant="ghost" onClick={(e) => ask("off", e.currentTarget)}>{t("set.domains.mirror.turnOff")}</BusyButton>
          </Foot>
        </>
      )}
      {gate && asked === "set" && <GateDialog gate={gate} demo={demo?.form} onClose={close} />}
      {gate?.nodeId && asked === "off" && <GateOffDialog onClose={close} />}
    </Sec>
  );
}

function Facts({ gate }: { gate: Gate }) {
  const t = useT();
  const fmt = useFmt();
  const state = gateState(t, gate);
  return (
    <Rows>
      <Row label={t("set.domains.gate.state")}>
        <div className={cx("mr-st gt-v", state.tone)}>
          {state.tone === "busy" ? <Spin /> : <i className={cx("rw-gl", state.tone)} aria-hidden />}
          <div>
            <b>{state.title}</b>
            {state.sub && <span className="mr-ss">{state.sub}</span>}
          </div>
        </div>
      </Row>
      <Row label={t("set.domains.mirror.fig.node")}>
        <b className="mono gt-v" dir="ltr">{gate.nodeName}</b>
      </Row>
      <Row label={t("set.domains.gate.domain")}>
        <CmdRow value={gate.domain} />
      </Row>
      {gate.nodeOnline && gate.status && !gate.status.error && (
        <Row label={t("set.domains.gate.routers")}>
          <span className="mono gt-v">{fmt.num(gate.status.routers)}</span>
        </Row>
      )}
      <Row label={t("set.domains.gate.caa")}>
        <span className="gt-v">{t(gate.caaRequired ? "set.domains.gate.caaOn" : "set.domains.gate.caaOff")}</span>
      </Row>
    </Rows>
  );
}

const looks: Record<string, { tone: string; key: "present" | "absent" | "unknown" }> = {
  present: { tone: "ok", key: "present" },
  absent: { tone: "part", key: "absent" },
};

/** The CAA record of every router that has made its account with the certificate authority. */
function Records({ gate }: { gate: Gate }) {
  const t = useT();
  return (
    <div className="gt-r">
      <b>{t("set.domains.gate.records")}</b>
      <p>{t(gate.caa.length ? "set.domains.gate.recordsHint" : "set.domains.gate.recordsNone")}</p>
      <ul>
        {gate.caa.map((c) => {
          const look = looks[c.state] ?? { tone: "none", key: "unknown" };
          return (
            <li key={c.deviceId}>
              <div className="gt-h">
                <i className={cx("rw-gl", look.tone)} aria-hidden />
                <span>{t(`set.domains.gate.caa.${look.key}`)}</span>
                <bdi>{c.userName}, {c.model || t("users.dev.router")}</bdi>
              </div>
              <div className="an-code an-cw">
                <code className="mono" dir="ltr">{c.record}</code>
                <CopyButton value={c.record} />
              </div>
            </li>
          );
        })}
      </ul>
      {gate.caaExtra.length > 0 && (
        <div className="gt-x">
          <p className="mr-m part">
            <i className="rw-gl part" aria-hidden />
            <span>
              <b>{t("set.domains.gate.extra")}</b>
              {t("set.domains.gate.extraHint")}
            </span>
          </p>
          {/* anybody's text from the DNS */}
          {gate.caaExtra.map((record, i) => (
            <div key={i} className="an-code an-cw">
              <code className="mono" dir="ltr">{record}</code>
              <CopyButton value={record} />
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
