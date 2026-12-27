import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState, type ComponentProps } from "react";
import { isStepUpCancelled, useStepUp } from "@/components/step-up";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { SubscriptionHostState, type SubscriptionHost } from "@/gen/mistgate/subhost/v1/subhost_pb";
import { useT } from "@/i18n";
import { subHost } from "@/lib/api";
import { useEdition } from "@/lib/edition";
import { errorText } from "@/lib/errors";
import { agoOf } from "@/lib/format";
import { instanceQuery } from "@/lib/instance";
import { nodesQuery, subHostQuery } from "@/lib/queries";
import { meQuery } from "@/lib/session";
import { subHostBridgeDown } from "@/lib/subhost-bridge";
import { useNow } from "@/lib/time";
import { MirrorsCard, type MirrorsDemo } from "./mirrors";
import { RouterGateCard, type GateDemo } from "./router-gate";
import { BusyButton, CmdRow, Foot, ICONS, Mono, Pb, Row, Rows, Sec, slots, SxGate } from "./sx-bits";
import { SubscriptionHostDialog } from "./subscription-host-dialog";
import { reveal, veilText } from "@/lib/private";

/**
 * Settings -> Domains (the board's sxIs_dom): where the admin and the subscription links live, and the subscription host that can carry
 * the latter (design/adr/0018-panel-behind-nat.md). `mistgate setup` sets both addresses; a subscription host moves the subscription
 * address onto a node's subdomain once it is ready. The server fills the addresses for the owner only.
 */
export function DomainsPage({ mirrors, gate }: { mirrors?: MirrorsDemo; gate?: GateDemo }) {
  const heading = useRef<HTMLSpanElement>(null);
  const t = useT();
  const owner = useQuery(meQuery).data?.admin?.role === Role.OWNER;
  const hostable = !useEdition().off("subscription_host");
  const q = useQuery({ ...instanceQuery, enabled: owner });
  const sh = useQuery({ ...subHostQuery, enabled: owner && hostable });
  const viaHost = !!sh.data?.ready && sh.data.state !== SubscriptionHostState.OFF;
  const i = q.data?.instance;
  return (
    <SxGate pending={owner && q.isPending} error={owner && q.isError && !i} onRetry={() => void q.refetch()}>
      <div className="sx-one">
        <Sec tone="sky" d={ICONS.globe} title={t("sx.dom")} foot={i ? slots(t("sx.dom.foot"), { cmd: <Mono>mistgate setup</Mono> }) : undefined}>
          {!owner && <p className="sb-emp">{t("set.domains.ownerOnly")}</p>}
          {i && (
            <>
              <Rows>
                <Row label={t("sx.dom.admin")}>
                  <CmdRow value={i.adminUrl} />
                </Row>
                <Row label={t("sx.dom.sub")} hint={viaHost ? t("set.domains.subHost.via") : undefined}>
                  {i.subscriptionBase ? <CmdRow value={i.subscriptionBase} /> : <p className="sx-none">{t("set.domains.subNone")}</p>}
                </Row>
              </Rows>
              <Pb tone="part" className="sx-pbm">
                {t("sx.dom.warn")}
              </Pb>
            </>
          )}
        </Sec>
        {owner && hostable && (
          <Sec tone="mint" d={ICONS.cloud} title={<span ref={heading} tabIndex={-1}>{t("set.domains.subHost.title")}</span>} data-card="subhost">
            {sh.isError && !sh.data && (
              <Pb tone="bad" action={<BusyButton onClick={() => void sh.refetch()}>{t("sx.err.retry")}</BusyButton>}>
                {errorText(sh.error, t)}
              </Pb>
            )}
            {sh.data && <SubHostCard host={sh.data} focusHeading={() => heading.current?.focus({ preventScroll: true })} />}
          </Sec>
        )}
        {owner && i && <MirrorsCard addressed={!!i.subscriptionBase} demo={mirrors} />}
        {owner && i && <RouterGateCard demo={gate} />}
      </div>
    </SxGate>
  );
}

/** The steps of readiness, in the order they come true (SubscriptionHost.not_ready). */
const steps = ["host_offline", "host_error", "site_cert", "bridge", "panel_cert", "caa"] as const;

type Mode = ComponentProps<typeof SubscriptionHostDialog>["mode"];

function SubHostCard({ host, focusHeading }: { host: SubscriptionHost; focusHeading: () => void }) {
  const t = useT();
  const { data } = useQuery(nodesQuery);
  const nameOf = (id: string) => data?.nodes.find((node) => node.id === id)?.name ?? id;
  const [mode, setMode] = useState<Mode | null>(null);
  const [caaBusy, setCAABusy] = useState(false);
  const caaLock = useRef(false);
  const qc = useQueryClient();
  const trigger = useRef<{ button: HTMLElement; state: SubscriptionHostState } | null>(null);
  const open = (next: Mode, button: HTMLElement) => {
    if (caaLock.current) return;
    trigger.current = { button, state: host.state };
    setMode(next);
  };
  function updateCAALock(busy: boolean) {
    if (busy && caaLock.current) return false;
    caaLock.current = busy;
    setCAABusy(busy);
    return true;
  }
  useLayoutEffect(() => {
    if (mode || !trigger.current) return;
    const { button, state } = trigger.current;
    trigger.current = null;
    // Run after the modal's own focus cleanup. The query observer may not have committed the RPC response yet.
    queueMicrotask(() => {
      const current = qc.getQueryData(subHostQuery.queryKey)?.state;
      if (button.isConnected && current === state) button.focus({ preventScroll: true });
      else focusHeading();
    });
  }, [mode, focusHeading, qc]);
  const on = host.state === SubscriptionHostState.ON;
  const moving = host.state === SubscriptionHostState.MOVING;
  const leaving = host.state === SubscriptionHostState.LEAVING;
  const primaryMode = on || moving ? "move" : leaving ? "disable" : "enable";
  const primaryLabel = on ? "move" : moving ? "continueMove" : leaving ? "continueDisable" : "configure";
  return (
    <>
      <p className="sb-lead">
        {on ? t("set.domains.subHost.onNode", { node: nameOf(host.nodeId) })
          : moving ? t("set.domains.subHost.moving", { from: nameOf(host.nodeId), to: nameOf(host.nextNodeId) })
            : leaving ? t("set.domains.subHost.leaving", { url: host.publicUrl || "—" })
              : t("set.domains.subHost.intro")}
      </p>
      {host.domain && (
        <Rows>
          <Row label={t("set.domains.subHost.domain")}><CmdRow value={host.domain} wrap /></Row>
        </Rows>
      )}
      {on && <HostDiagnostics host={host} busy={caaBusy} updateLock={updateCAALock} />}
      {host.recoveryCleanupPending && (
        <Pb tone="bad" className="sx-pbm" title={t("set.domains.subHost.wizard.cleanup")}>
          {t("set.domains.subHost.recoveryCleanup", { node: nameOf(host.nextNodeId) })}
        </Pb>
      )}
      <Foot>
        <BusyButton key={primaryLabel} variant="primary" disabled={caaBusy} onClick={(event) => open(primaryMode, event.currentTarget)}>
          {t(`set.domains.subHost.wizard.${primaryLabel}`)}
        </BusyButton>
        {on && <BusyButton variant="ghost" disabled={caaBusy} onClick={(event) => open("disable", event.currentTarget)}>{t("set.domains.subHost.turnOff")}</BusyButton>}
      </Foot>
      {mode && <SubscriptionHostDialog mode={mode} host={host} onClose={() => setMode(null)} />}
    </>
  );
}

function HostDiagnostics({ host, busy, updateLock }: {
  host: SubscriptionHost; busy: boolean; updateLock: (busy: boolean) => boolean;
}) {
  const t = useT();
  const now = Math.floor(useNow(30_000) / 1000);
  const guard = useStepUp();
  const qc = useQueryClient();
  const [askFor, setAskFor] = useState<string | null>(null);
  const [failure, setFailure] = useState<{ id: string; text: string } | null>(null);
  const bridge = host.bridges.find((b) => b.nodeId === host.nodeId);
  const ago = bridge?.sinceUnix ? agoOf(t, Number(bridge.sinceUnix), now) : "";
  const bridgeDown = bridge && !bridge.up;
  const caaAction = !host.ready && host.notReady.includes("caa") && host.caaStatus !== "account_pending";
  const caaStatus = host.caaStatus === "present" || host.caaStatus === "absent" || host.caaStatus === "account_pending" ? host.caaStatus : "unknown";
  const caaFound = reveal(host.caaRecord).match(/ CAA 0 issue "([^"]+)"$/)?.[1];
  const caaValue = caaFound && veilText(caaFound);
  const ask = askFor === host.changeId;
  const missing = steps.filter((step) => host.notReady.includes(step) && !(step === "bridge" && bridge && !bridge.up));

  async function waiveCAA() {
    if (!updateLock(true)) return;
    setFailure(null);
    setAskFor(null);
    try {
      const r = await guard(() => subHost.waiveSubscriptionHostCAA({ expectedChangeId: host.changeId }), t("set.domains.subHost.caaWaive"));
      if (r.host) {
        await qc.cancelQueries({ queryKey: subHostQuery.queryKey, exact: true });
        qc.setQueryData(subHostQuery.queryKey, r.host);
      } else {
        await qc.invalidateQueries({ queryKey: subHostQuery.queryKey, exact: true });
      }
      void qc.invalidateQueries({ queryKey: ["instance"] });
    } catch (e) {
      if (!isStepUpCancelled(e)) {
        await qc.invalidateQueries({ queryKey: subHostQuery.queryKey, exact: true });
        setFailure({ id: host.changeId, text: errorText(e, t) });
      }
    } finally {
      updateLock(false);
    }
  }

  const diagnostics = (
    <Rows>
      {host.siteName && <Row label={t("set.domains.subHost.siteName")}><Mono>{host.siteName}</Mono></Row>}
      {bridge?.up && <span className="text-ok-text">{t("set.domains.subHost.bridgeUp", { ago })}</span>}
      {host.caaRecord ? (
        <Row label={t("set.domains.subHost.caa")} hint={caaValue ? t("set.domains.subHost.caaFields", { name: host.domain }) : undefined}>
          <CmdRow value={caaValue ?? host.caaRecord} wrap />
          {!caaAction && <p className="text-xs text-muted">{t(`set.domains.subHost.caa.${caaStatus}`)}</p>}
        </Row>
      ) : caaStatus === "account_pending" ? <p className="text-xs text-muted">{t("set.domains.subHost.caa.account_pending")}</p> : null}
    </Rows>
  );
  return (
    <>
      {bridgeDown && <Pb tone="bad" className="sx-pbm">{subHostBridgeDown(t, bridge.downReason, "current", ago)}</Pb>}
      {host.ready && !bridgeDown && <Pb tone="ok" className="sx-pbm">{t("set.domains.subHost.readyYes")}</Pb>}
      {!host.ready && (
        <Pb tone="part" className="sx-pbm" title={t("set.domains.subHost.readyNo")}>
          {missing.length > 0 && (
            <>
              <p>{t("set.domains.subHost.wizard.missing")}</p>
              <ul className="sx-steps">
                {missing.map((step) => <li key={step}>○ {t(`set.domains.subHost.step.${step}`)}</li>)}
              </ul>
            </>
          )}
          {host.lackingLink.length > 0 && (
            <ul className="list-disc ps-5">
              {host.lackingLink.map((n) => <li key={n.nodeId}>{t("set.domains.subHost.updateAgent", { node: n.name || n.nodeId })}</li>)}
            </ul>
          )}
        </Pb>
      )}
      {host.caaWaived && <Pb tone="part" className="sx-pbm">{t("set.domains.subHost.caaWaived")}</Pb>}
      {host.ready ? (
        <details>
          <summary className="sx-disclosure cursor-pointer text-sm font-medium">{t("set.domains.subHost.wizard.diagnostics")}</summary>
          {diagnostics}
        </details>
      ) : diagnostics}
      {caaAction && (
        <Pb tone="part" className="sx-pbm" action={
          <BusyButton variant={ask ? "danger" : "secondary"} busy={busy} disabled={busy} onClick={() => ask ? void waiveCAA() : setAskFor(host.changeId)}>
            {t("set.domains.subHost.caaWaive")}
          </BusyButton>
        }>
          {ask ? t("set.domains.subHost.caaWaiveAsk") : t(`set.domains.subHost.caa.${caaStatus}`)}
        </Pb>
      )}
      {failure?.id === host.changeId && <Pb tone="bad" className="sx-pbm">{failure.text}</Pb>}
    </>
  );
}
