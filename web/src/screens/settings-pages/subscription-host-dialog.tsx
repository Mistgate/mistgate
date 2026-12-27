import { ConnectError } from "@connectrpc/connect";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { AddNodeShell, CloseX, Panel, PanelFoot, PanelHead, Rail } from "@/components/add-node-frame";
import { CopyButton } from "@/components/copy-button";
import { isStepUpCancelled, StepUpCancelled, useStepUp } from "@/components/step-up";
import { Button, type ButtonVariant } from "@/components/ui/button";
import { Icon } from "@/components/ui/icons";
import { Callout } from "@/components/ui/notice";
import { Select } from "@/components/ui/select";
import { TextField } from "@/components/ui/text-field";
import { StatusGlyph } from "@/components/ui/status";
import { SubscriptionHostState as State, type CheckSubscriptionHostDomainResponse, type SubscriptionHost } from "@/gen/mistgate/subhost/v1/subhost_pb";
import { useT } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { subHost } from "@/lib/api";
import { errorCode, errorText, errorVars } from "@/lib/errors";
import { nodesQuery, subHostQuery } from "@/lib/queries";
import { siteNameOf } from "@/lib/site-name";
import { dnsLine, type DnsRecord } from "@/lib/tcpshare";
import { subHostBridgeDown, subHostBridgeReason } from "@/lib/subhost-bridge";
import { CmdRow, Spin } from "./sx-bits";
import { reveal } from "@/lib/private";

type Mode = "enable" | "move" | "disable";
type Step = "enable" | "target" | "preparation" | "dns" | "receipts" | "disable" | "changed";
type Target = { nodeId: string; siteName: string; expectedChangeId: string };
type Action = {
  key: string;
  label: string;
  call?: Mutation;
  target?: Target;
  confirmation?: { title: string; text: string };
  variant?: ButtonVariant;
  disabled?: boolean;
};
type Consent = { key: string; scope: string; step: Step };
type Failure = { action: string; scope: string; code: string; text: string; target?: Target };
type Mutation = () => Promise<{ host?: SubscriptionHost }>;
type WizardKey = Extract<MessageKey, `set.domains.subHost.wizard.${string}`> extends `set.domains.subHost.wizard.${infer K}` ? K : never;
const hostFilter = { queryKey: subHostQuery.queryKey, exact: true };
const moveSteps = ["target", "preparation", "dns", "receipts"] as const;
const hostScope = (host: SubscriptionHost) => JSON.stringify([host.state, host.changeId, host.nodeId, host.nextNodeId, host.nextSiteName, host.domain]);

function mutation(key: string, label: string, call: Mutation, config?: { danger?: boolean; disabled?: boolean; target?: Target }): Action {
  return { key, label, call, target: config?.target, variant: config?.danger ? "danger" : "primary", disabled: config?.disabled };
}

function RecordCheck({ result, includesSite, showSummary = true }: { result: CheckSubscriptionHostDomainResponse; includesSite?: boolean; showSummary?: boolean }) {
  const t = useT();
  return (
    <div role={showSummary ? "status" : undefined} className="rounded-field border border-line bg-step p-3 text-sm leading-5">
      {showSummary && <p className="mb-2 flex items-center gap-2 font-medium">
        <StatusGlyph kind={result.matches ? "ok" : "warn"} />
        {t(result.matches ? "set.domains.subHost.matches" : "set.domains.subHost.mismatch")}
      </p>}
      <div className={`grid gap-1 break-words text-sec ${showSummary ? "ps-[22px]" : ""}`}>
        {includesSite && !result.matches && <p>{t("set.domains.subHost.wizard.dnsFirstMismatch")}</p>}
        <p>{result.found.length ? t("set.domains.subHost.found", { found: result.found.join(", ") }) : t("set.domains.subHost.wizard.noDnsAddresses")}</p>
        <p>{result.expected.length ? t("set.domains.subHost.expected", { expected: result.expected.join(", ") }) : t("set.domains.subHost.wizard.addressUnknown")}</p>
      </div>
    </div>
  );
}

function DnsInstructions({ names, addresses }: { names: string[]; addresses: string[] }) {
  const t = useT();
  if (addresses.length === 0) return <p>{t("set.domains.subHost.wizard.addressUnknown")}</p>;
  const records = names.flatMap((name) => addresses.map((value): DnsRecord => ({ name, value, type: value.includes(":") ? "AAAA" : "A" })));
  return (
    <section className="grid gap-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-medium" id="subhost-dns-records">{t("set.domains.subHost.wizard.dnsRecords")}</h3>
        <CopyButton value={records.map(dnsLine).join("\n")} label={t("set.domains.subHost.wizard.copyDnsRecords")} size="sm" />
      </div>
      <table aria-labelledby="subhost-dns-records" className="w-full table-fixed text-sm [&_td]:px-2 [&_td]:py-1.5 [&_th]:px-2 [&_th]:py-1.5">
        <thead className="border-b border-line text-muted">
          <tr>
            <th scope="col" className="w-14 text-start font-medium">{t("share.dns.type")}</th>
            <th scope="col" className="text-start font-medium">{t("share.dns.name")}</th>
            <th scope="col" className="text-start font-medium">{t("share.dns.value")}</th>
          </tr>
        </thead>
        <tbody className="font-mono break-all">
          {records.map((record) => <tr key={dnsLine(record)} className="border-b border-line">
            <td>{record.type}</td><td>{record.name}</td><td>{record.value}</td>
          </tr>)}
        </tbody>
      </table>
      <p className="text-sm text-sec">{t("set.domains.subHost.wizard.dnsProvider")}</p>
    </section>
  );
}

export function SubscriptionHostDialog({ mode, host, onClose }: { mode: Mode; host: SubscriptionHost; onClose: () => void }) {
  const t = useT();
  const w = (key: WizardKey) => t(`set.domains.subHost.wizard.${key}`);
  const qc = useQueryClient();
  const guard = useStepUp();
  const nodes = useQuery(nodesQuery);
  const hostRead = useQuery({ ...subHostQuery, refetchInterval: false, refetchOnMount: false });
  const scope = hostScope(host);
  const { changeId } = host;
  const moving = host.state === State.MOVING;
  const leaving = host.state === State.LEAVING;
  const saved = mode === "move" ? moving : mode === "disable" && leaving;
  const [seenSaved, setSeenSaved] = useState(saved);
  if (saved && !seenSaved) setSeenSaved(true);
  const compatible = saved || (!seenSaved && (mode === "enable" ? host.state === State.OFF || host.state === State.UNSPECIFIED : host.state === State.ON));
  const recovery = moving && host.recovery;
  const cleanup = saved && host.recoveryCleanupPending;
  const oldBridge = host.bridges.find((b) => b.nodeId === host.nodeId && !b.up);
  const nextBridge = moving ? host.bridges.find((b) => b.nodeId === host.nextNodeId) : undefined;
  const nextBridgeUp = nextBridge?.up === true;
  const nodeList = nodes.data?.nodes ?? [];
  const nameOf = (id: string) => nodeList.find((n) => n.id === id)?.name ?? id;
  const options = nodeList.filter((n) => mode === "enable" || n.id !== host.nodeId);
  const [node, setNode] = useState("");
  const [domain, setDomain] = useState("");
  const [site, setSite] = useState("");
  const [siteTyped, setSiteTyped] = useState(false);
  const [url, setUrl] = useState("");
  const [check, setCheck] = useState<{ scope: string; result: CheckSubscriptionHostDomainResponse } | null>(null);
  const [lastFailure, setFailure] = useState<Failure | null>(null);
  const [outdated, setOutdated] = useState<{ scope: string; actions: ReadonlySet<string> } | null>(null);
  const [uncertainSince, setUncertainSince] = useState<number | null>(null);
  const [consent, setConsent] = useState<Consent | null>(null);
  const [advance, setAdvance] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const lock = useRef(false);
  const live = useRef({ scope, allowed: undefined as string | undefined, alternate: undefined as string | undefined });
  const titleRef = useRef<HTMLSpanElement>(null);
  const alertRef = useRef<HTMLDivElement>(null);
  const primaryRef = useRef<HTMLButtonElement>(null);
  const displayedFailure = useRef<Failure | null>(null);
  const [previousScope, setPreviousScope] = useState(scope);
  const previousView = useRef("");

  const uncertain = uncertainSince !== null && hostRead.dataUpdatedAt <= uncertainSince;
  const refusal = lastFailure?.scope === scope ? lastFailure : null;
  const outdatedActions = outdated?.scope === scope ? outdated.actions : undefined;
  const initialPrepareTarget = !moving && (refusal?.action === "start" || refusal?.action === "prepare") ? refusal.target : undefined;
  const prepareTarget = compatible && !cleanup && oldBridge && changeId && (
    recovery && !nextBridgeUp ? { nodeId: host.nextNodeId, siteName: host.nextSiteName, expectedChangeId: changeId }
      : host.ready ? initialPrepareTarget : undefined
  );
  const showDNS = saved && moving && !cleanup && (!recovery || nextBridgeUp);
  const recordKey = ["subhost", "record", changeId, host.nextNodeId, host.domain, host.nextSiteName];
  // A cached match cannot authorize recovery in a new dialog or after the bridge cycles.
  const [dnsGate, setDnsGate] = useState<{ scope: string; reads: number } | null>(null);
  const recoveryDNS = recovery && showDNS;
  const reads = recoveryDNS ? qc.getQueryState(recordKey)?.dataUpdateCount ?? 0 : 0;
  if (recoveryDNS && dnsGate?.scope !== scope) setDnsGate({ scope, reads });
  else if (!recoveryDNS && dnsGate) setDnsGate(null);
  const record = useQuery({
    queryKey: recordKey,
    queryFn: ({ signal }) => subHost.checkSubscriptionHostDomain(
      { nodeId: host.nextNodeId, domain: host.domain, ...(recovery ? { siteName: host.nextSiteName } : {}) },
      { signal },
    ),
    enabled: showDNS && !!host.nextNodeId,
    ...(recovery && { staleTime: 0, refetchOnMount: "always" as const }),
    refetchInterval: 15_000,
  });
  const dnsObserved = showDNS && (!recovery || (dnsGate?.scope === scope && reads > dnsGate.reads)) ? record.data : undefined;
  const dnsResult = record.isSuccess ? dnsObserved : undefined;
  const dnsMatches = dnsResult?.matches === true;
  useLayoutEffect(() => {
    if (recovery && !showDNS) void qc.cancelQueries({ queryKey: ["subhost", "record", changeId, host.nextNodeId, host.domain, host.nextSiteName], exact: true });
  }, [qc, recovery, showDNS, changeId, host.nextNodeId, host.domain, host.nextSiteName]);
  const canRepair = recovery && dnsMatches && !!changeId;
  const previousHostLost = recovery && host.previousHostLost;
  const canSkip = canRepair && previousHostLost && host.pending.length === 1 && host.pending[0]?.nodeId === host.nodeId;
  const staleFinishFailure = refusal?.action === "finish" && (
    refusal.code === "sub_host_nodes_pending" && host.pending.length === 0
    || refusal.code === "sub_host_dns_mismatch" && dnsMatches
  );
  const step: Step = !compatible ? "changed" : cleanup ? "preparation" : leaving ? "receipts"
    : moving ? !showDNS ? "preparation" : dnsMatches || (!recovery && advance === scope) ? "receipts" : "dns"
      : prepareTarget ? "preparation" : mode === "move" ? "target" : mode;
  const heading = step === "enable" ? w("configure") : step === "disable" ? t("set.domains.subHost.turnOff") : cleanup ? w("cleanup") : w(step);
  const dialogTitle = mode === "enable" ? w("configure") : mode === "move" ? w("move") : t("set.domains.subHost.turnOff");
  const selected = options.some((n) => n.id === node);
  const change = changeId ? { expectedChangeId: changeId } : {};
  const cancelLabel = w(mode === "move" ? "cancelMove" : "cancelDisable");
  const edit = () => {
    setFailure(null);
    setConsent(null);
    setCheck(null);
  };
  const close = () => { if (!lock.current) onClose(); };

  async function refreshHost() {
    await qc.invalidateQueries(hostFilter, { throwOnError: true });
    return qc.getQueryData(subHostQuery.queryKey);
  }

  async function run(action: string, what: string, call: Mutation, target?: Target) {
    const stillAllowed = () => live.current.scope === scope && (live.current.allowed === action || live.current.alternate === action);
    if (lock.current || !stillAllowed()) return;
    lock.current = true;
    setBusy(action);
    try {
      const result = await guard(() => {
        if (!stillAllowed()) throw new StepUpCancelled();
        return call();
      }, what);
      let fresh = result.host;
      if (fresh) {
        await qc.cancelQueries(hostFilter);
        qc.setQueryData(subHostQuery.queryKey, fresh);
      } else {
        fresh = (await refreshHost()) ?? undefined;
      }
      void qc.invalidateQueries({ queryKey: ["instance"] });
      if (outdatedActions?.has(action)) {
        const actions = new Set(outdatedActions);
        actions.delete(action);
        setOutdated(actions.size ? { scope, actions } : null);
      }
      setFailure(null);
      setConsent(null);
      setCheck(null);
      if (fresh && ((action === "enable" || action === "enableAnyway") && fresh.state === State.ON
        || (action === "finish" || action === "force" || action === "skip" || action === "cancel" || action === "cleanup" || action === "skipCleanup") && fresh.state !== State.MOVING && fresh.state !== State.LEAVING
        || (action === "disable" || action === "disableUnactivated") && fresh.state === State.OFF)) onClose();
    } catch (error) {
      setConsent(null);
      if (isStepUpCancelled(error)) return;
      const raw = ConnectError.from(error).rawMessage;
      const code = errorCode(raw);
      if (action.startsWith("repair:") && code === "sub_host_recovery_failed" && errorVars(raw).reason === "node_agent_version_unsupported") {
        setOutdated({ scope, actions: new Set(outdatedActions).add(action) });
      }
      const failed: Failure = { action, scope, code, text: errorText(error, t) };
      const before = qc.getQueryState(subHostQuery.queryKey)?.dataUpdatedAt ?? 0;
      try {
        const fresh = await refreshHost();
        if (code === "sub_host_dns_mismatch" && showDNS) await qc.invalidateQueries({ queryKey: recordKey, exact: true });
        if (code === "sub_host_dns_mismatch" && (action === "enable" || action === "enableAnyway")) {
          try {
            setCheck({ scope, result: await subHost.checkSubscriptionHostDomain(setRequest) });
          } catch {
            setCheck(null);
          }
        }
        if (fresh) {
          const refreshedScope = hostScope(fresh);
          const changed = code === "sub_host_changed_since_plan" || code === "sub_host_wrong_state";
          const partialSSH = !changed && action === "prepare" && target && fresh.state === State.MOVING && fresh.recovery
            && fresh.nextNodeId === target.nodeId && reveal(fresh.nextSiteName) === reveal(target.siteName).toLowerCase().replace(/\.$/, "");
          if (partialSSH) failed.scope = refreshedScope;
          if (refreshedScope === failed.scope) {
            if (action === "start" && code === "sub_host_node_unfit" && errorVars(raw).reason === "offline"
              && fresh.bridges.some((b) => b.nodeId === fresh.nodeId && !b.up)) failed.target = target;
            if (!changed && action === "prepare") failed.target = target;
            if (action === "finish" && moving && !recovery && !changed) setAdvance(scope);
            setFailure(failed);
          } else {
            setFailure(null);
          }
        }
      } catch {
        setUncertainSince(before);
        setFailure(failed);
      }
    } finally {
      lock.current = false;
      setBusy(null);
    }
  }

  async function read(action: string, call: () => Promise<unknown>) {
    if (lock.current) return;
    lock.current = true;
    setBusy(action);
    try {
      await call();
    } finally {
      lock.current = false;
      setBusy(null);
    }
  }

  let primary: Action | undefined;
  let secondary: Action[] = [];
  let body: ReactNode;
  const isArmed = (key: string) => consent?.key === key && consent.scope === scope && consent.step === step;
  const confirmAction = (key: string, label: string, text: string, call: Mutation, config?: { confirmLabel?: string; target?: Target }): Action => ({
    key, label, call, target: config?.target, confirmation: { title: config?.confirmLabel ?? t("set.domains.subHost.recoveryConfirm"), text },
  });
  function press(action: Action) {
    if (lock.current || action.disabled) return;
    if (action.confirmation && !isArmed(action.key)) {
      setConsent({ key: action.key, scope, step });
    } else if (action.call) {
      void run(action.key, action.label, action.call, action.target);
    } else if (action.key === "edit") {
      edit();
    } else if (action.key === "advance") {
      setAdvance(scope);
    } else if (action.key === "nodes") {
      void read("nodes", () => nodes.refetch());
    } else if (action.key === "check") {
      void read("check", async () => {
        try {
          const result = await subHost.checkSubscriptionHostDomain(setRequest);
          setCheck({ scope, result });
          setFailure((current) => current?.action === "check" || result.matches && current?.code === "sub_host_dns_mismatch" ? null : current);
        } catch (error) {
          setCheck(null);
          setFailure({ action: "check", scope, code: "", text: errorText(error, t) });
        }
      });
    } else if (action.key === "dns") {
      void read("dns", async () => {
        const result = await record.refetch({ cancelRefetch: false });
        if (result.isError) setFailure({ action: "dns", code: "", scope, text: errorText(result.error, t) });
        else setFailure((current) => current?.action === "dns" ? null : current);
      });
    } else if (action.key === "refresh") {
      void read("refresh", async () => {
        try { await refreshHost(); } catch { /* Keep the original refusal until a read succeeds. */ }
      });
    }
  }
  const cancel = () => subHost.cancelSubscriptionHostChange(change);
  const formTarget = { nodeId: node, siteName: site.trim(), expectedChangeId: changeId };
  const setRequest = { nodeId: node, siteName: site.trim(), domain: domain.trim() };
  const currentDomain = <CmdRow value={host.domain} wrap />;
  const siteDNS = host.nextSiteName && host.nextSiteName !== host.domain && <p>{t("set.domains.subHost.wizard.preparationSiteDns", { site: host.nextSiteName })}</p>;
  const bridgeWarning = oldBridge && <Callout kind="warn">{subHostBridgeDown(t, oldBridge.downReason, moving ? "previous" : "current")}</Callout>;
  const successorBridgeWarning = nextBridge && !nextBridge.up && nextBridge.downReason && <Callout kind="warn">
    {t("set.domains.subHost.wizard.successorBridgeDown", { node: nameOf(nextBridge.nodeId), reason: subHostBridgeReason(t, nextBridge.downReason) })}
  </Callout>;

  if (step === "target" || step === "enable") {
    const enable = step === "enable";
    const nodeLabel = t(enable ? "set.domains.subHost.node" : "set.domains.subHost.moveTo");
    const filled = selected && (!enable || !!setRequest.domain);
    body = (
      <>
        {!enable && <><p>{t("set.domains.subHost.onNode", { node: nameOf(host.nodeId) })}</p>{currentDomain}{bridgeWarning}</>}
        {!enable && oldBridge && initialPrepareTarget && !host.ready && <Callout kind="warn">{t("subhost.recovery.host_never_ready")}</Callout>}
        {nodes.isPending ? <p role="status"><Spin /> {w("loadingNodes")}</p>
          : !nodes.isError && options.length === 0 ? <p>{w("noNodes")}</p> : null}
        <fieldset disabled={!!busy || uncertain} className="grid gap-4">
          {options.length > 0 && (
            <Select aria-label={nodeLabel} value={selected ? node : ""}
              options={[{ value: "", label: t("set.domains.subHost.pickNode") }, ...options.map((n) => ({ value: n.id, label: n.name, hint: n.address }))]}
              onValueChange={(id) => {
                if (lock.current || uncertain) return;
                edit();
                setNode(id);
                if (!siteTyped) setSite(siteNameOf(options.find((n) => n.id === id)?.address ?? "", enable ? domain : host.domain));
              }} />
          )}
          {enable && <TextField label={t("set.domains.subHost.domain")} hint={t("set.domains.subHost.domainHint")} value={domain} onChange={(event) => {
            if (lock.current) return;
            edit();
            setDomain(event.target.value);
            if (!siteTyped) setSite(siteNameOf(options.find((n) => n.id === node)?.address ?? "", event.target.value));
          }} placeholder="sub.example.com" mono maxLength={253} autoComplete="off" />}
          <TextField label={t("set.domains.subHost.siteName")} hint={t("set.domains.subHost.siteNameHint")} value={site} onChange={(event) => {
            if (lock.current) return;
            edit();
            setSiteTyped(true);
            setSite(event.target.value);
          }} placeholder="www.example.com" mono maxLength={253} autoComplete="off" />
        </fieldset>
        {enable && check?.scope === scope && <RecordCheck result={check.result} />}
      </>
    );
    if (nodes.isError && !nodes.data) {
      primary = { key: "nodes", label: t("sx.err.retry"), disabled: nodes.isFetching };
    } else if (enable) {
      const skip = (refusal?.action === "enable" || refusal?.action === "enableAnyway") && refusal.code === "sub_host_dns_mismatch"
        && !(check?.scope === scope && check.result.matches);
      primary = mutation("enable", t("set.domains.subHost.enable"), () => subHost.setSubscriptionHost({ ...setRequest, skipDnsCheck: false }), { disabled: !filled });
      secondary.push({ key: "check", label: t("set.domains.subHost.check"), disabled: !filled });
      if (skip) secondary.push(mutation("enableAnyway", t("set.domains.subHost.saveAnyway"), () => subHost.setSubscriptionHost({ ...setRequest, skipDnsCheck: true }), { danger: true, disabled: !filled }));
    } else {
      primary = mutation("start", t("set.domains.subHost.move"), () => subHost.startSubscriptionHostMove(formTarget), { disabled: !selected, target: formTarget });
    }
  } else if (step === "disable") {
    const label = t("set.domains.subHost.turnOff");
    if (host.ready) {
      body = <TextField label={t("set.domains.subHost.publicUrl")} hint={t("set.domains.subHost.publicUrlHint")} value={url}
        onChange={(event) => { if (!lock.current) { edit(); setUrl(event.target.value); } }} placeholder="https://panel.example.com" mono maxLength={300} autoComplete="off" disabled={!!busy || uncertain} />;
      primary = url.trim() ? mutation("disable", label, () => subHost.disableSubscriptionHost({ ...change, publicUrl: url.trim(), force: false }), { danger: true })
        : confirmAction("disable", label, t("set.domains.subHost.noAddressAsk"), () => subHost.disableSubscriptionHost({ ...change, publicUrl: "", force: true }), { confirmLabel: t("set.domains.subHost.noAddressYes") });
    } else {
      const explanation = w("disableUnactivated");
      body = <p>{explanation}</p>;
      primary = confirmAction("disableUnactivated", label, explanation,
        () => subHost.disableSubscriptionHost({ ...change, publicUrl: "", force: false }), { confirmLabel: label });
    }
  } else if (step === "preparation") {
    body = cleanup ? <Callout kind="warn">{t("set.domains.subHost.recoveryCleanup", { node: nameOf(host.nextNodeId) })}</Callout> : (
      <>
        {bridgeWarning}
        {successorBridgeWarning}
        <Callout kind="warn">{t(moving ? "set.domains.subHost.recoveryWaiting" : "set.domains.subHost.wizard.sshNeeded", { node: nameOf(host.nextNodeId || (prepareTarget ? prepareTarget.nodeId : "")) })}</Callout>
        {moving && siteDNS}
      </>
    );
    if (cleanup && changeId) {
      primary = confirmAction("cleanup", t("set.domains.subHost.recoveryRetryCleanup"), w("recoveryCancelRisk"),
        cancel, { confirmLabel: t("set.domains.subHost.recoveryRetryCleanup") });
      const skipCleanup = confirmAction("skipCleanup", w("skipCleanup"),
        t("set.domains.subHost.wizard.skipCleanupAsk", { node: nameOf(host.nextNodeId) }),
        () => subHost.cancelSubscriptionHostChange({ expectedChangeId: changeId, skipSshCleanup: true }),
        { confirmLabel: w("skipCleanupConfirm") });
      if (isArmed("skipCleanup")) primary = skipCleanup;
      else secondary.push(skipCleanup);
    } else if (prepareTarget) {
      primary = confirmAction("prepare", t(moving || refusal?.action === "prepare" ? "set.domains.subHost.recoveryRetry" : "set.domains.subHost.recoveryPrepare"),
        t("set.domains.subHost.recoveryPrepareAsk", { node: nameOf(prepareTarget.nodeId) }),
        () => subHost.startSubscriptionHostMove({ ...prepareTarget, recoverViaSsh: true }), { confirmLabel: w("prepareConfirm"), target: prepareTarget });
      if (!moving) secondary.push({ key: "edit", label: w("editNode") });
    }
  } else if (step === "dns") {
    const names = recovery && host.nextSiteName ? [host.domain, host.nextSiteName] : [host.domain];
    const addresses = dnsObserved?.expected ?? [];
    body = <>
      {currentDomain}
      {bridgeWarning}
      {dnsObserved && <DnsInstructions names={names} addresses={addresses} />}
      {dnsResult && <RecordCheck result={dnsResult} includesSite={recovery && !!host.nextSiteName} showSummary={false} />}
      <p className="text-sm text-sec">{w("dnsAuto")}</p>
    </>;
    primary = { key: "dns", label: w("checkDns") };
    if (!recovery && (record.isError || record.isSuccess)) secondary.push({ key: "advance", label: w("tryFinish") });
  } else if (step === "receipts") {
    const repairActions = new Map<string, Action>();
    if (canRepair) {
      for (const p of host.pending) {
        if (p.nodeId === host.nodeId || p.nodeId === host.nextNodeId) continue;
        const key = `repair:${p.nodeId}`;
        const name = p.name || p.nodeId;
        repairActions.set(key, confirmAction(key, refusal?.action === key ? t("set.domains.subHost.wizard.retryRepair", { node: name }) : t("set.domains.subHost.recoveryRepair"),
          t("set.domains.subHost.recoveryRepairAsk", { node: name }), () => subHost.recoverSubscriptionHostNode({ nodeId: p.nodeId, expectedChangeId: changeId })));
      }
    }
    const armedRepair = consent && isArmed(consent.key) ? repairActions.get(consent.key) : undefined;
    const retry = armedRepair ?? (refusal && !outdatedActions?.has(refusal.action) ? repairActions.get(refusal.action) : undefined);
    const actionable: SubscriptionHost["pending"] = [];
    const needsUpdate: SubscriptionHost["pending"] = [];
    const waiting: SubscriptionHost["pending"] = [];
    const unavailable: SubscriptionHost["pending"] = [];
    for (const p of host.pending) {
      const key = `repair:${p.nodeId}`;
      if (outdatedActions?.has(key)) needsUpdate.push(p);
      else if (repairActions.has(key)) actionable.push(p);
      else if (previousHostLost && p.nodeId === host.nodeId) unavailable.push(p);
      else waiting.push(p);
    }
    const groups = [
      { id: "ssh", label: w("manualRecovery"), members: actionable },
      { id: "update", label: w("agentNeedsUpdate"), members: needsUpdate },
      { id: "waiting", label: t(moving ? "set.domains.subHost.pendingMove" : "set.domains.subHost.pending"), members: waiting },
      { id: "unavailable", label: w("hostUnavailable"), members: unavailable },
    ];
    body = <>
      {leaving && (host.publicUrl ? (
        <div className="grid gap-2">
          <p className="text-sm text-sec">{t("set.domains.subHost.publicUrl")}</p>
          <CmdRow value={host.publicUrl} wrap />
        </div>
      ) : <Callout kind="warn">{w("leavingNoUrl")}</Callout>)}
      {leaving && !host.publicUrl ? null : host.pending.length === 0 ? (
        <p role="status" className="flex items-center gap-2 rounded-field border border-line bg-step p-3 text-sm">
          <StatusGlyph kind="ok" />{t("set.domains.subHost.pendingNone")}
        </p>
      ) : groups.filter(({ members }) => members.length > 0).map(({ id, label, members }) => (
        <section key={id} className="overflow-hidden rounded-field border border-line" aria-labelledby={`subhost-pending-${id}`}>
          <header className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 border-b border-line bg-step px-3 py-2.5">
            <h3 id={`subhost-pending-${id}`} className="flex items-center gap-2 text-sm font-medium text-fg">
              {(id === "unavailable" || id === "update") && <StatusGlyph kind="warn" />}{label}
            </h3>
            {id === "update" && (
              <a href={w("manualUpdateUrl")} target="_blank" rel="noopener noreferrer"
                className="ms-auto inline-flex items-center gap-1.5 text-xs font-medium text-accent-text underline decoration-dotted underline-offset-2">
                {w("manualUpdateGuide")}<Icon name="externalLink" size={12} aria-hidden />
              </a>
            )}
            <span className="min-w-6 shrink-0 rounded-chip border border-line bg-surface px-1.5 text-center font-mono text-xs leading-5 text-sec">{members.length}</span>
          </header>
          <ul className="divide-y divide-line">
            {members.map((p) => {
              const repair = repairActions.get(`repair:${p.nodeId}`);
              const role = moving && p.nodeId === host.nextNodeId ? w("nextHost")
                : p.nodeId === host.nodeId ? moving ? w("previousHost") : t("set.domains.subHost.title") : null;
              const nameId = `subhost-node-${p.nodeId}`;
              const actionId = `${nameId}-ssh`;
              return (
                <li key={p.nodeId} className="flex min-h-13 flex-wrap items-center justify-between gap-x-2 gap-y-1.5 px-3 py-2">
                  <div className="flex min-w-0 flex-[1_1_6rem] items-center gap-2.5">
                    <span className="flex size-8 shrink-0 items-center justify-center rounded-ctl bg-step text-muted" aria-hidden>
                      <Icon name={role ? "globe" : "server"} size={16} />
                    </span>
                    <div className="grid min-w-0 gap-0.5">
                      <b id={nameId} className="break-all text-sm font-medium text-fg">{p.name || p.nodeId}</b>
                      {role && <span className="text-xs text-muted">{role}</span>}
                    </div>
                  </div>
                  {repair && repair !== retry && (
                    <Button type="button" variant={id === "update" ? "outline" : "primary"} size="sm" className="ms-auto h-auto! min-h-8 max-w-full whitespace-normal! text-start"
                      aria-labelledby={`${actionId} ${nameId}`} disabled={!!busy || uncertain} onClick={() => press(repair)}>
                      <Icon name="terminal" size={14} className="shrink-0" />
                      <span id={actionId}>{id === "update" ? w("retryAfterUpdate") : repair.label}</span>
                    </Button>
                  )}
                </li>
              );
            })}
          </ul>
        </section>
      ))}
      {moving && unavailable.length === 0 && bridgeWarning}
    </>;
    if (retry) primary = retry;
    else if (canSkip) primary = confirmAction("skip", t("set.domains.subHost.recoverySkipPrevious"),
      t("set.domains.subHost.recoverySkipPreviousAsk", { node: nameOf(host.nodeId) }),
      () => subHost.finishSubscriptionHostChange({ skipPreviousHost: true, expectedChangeId: changeId }));
    else if (!recovery || (canRepair && host.pending.length === 0)) {
      primary = mutation("finish", t("set.domains.subHost.finish"), () => subHost.finishSubscriptionHostChange(recovery ? change : { ...change, force: false }));
      if (!recovery && !staleFinishFailure && refusal?.action === "finish" && (
        refusal.code === "sub_host_nodes_pending" || (moving && (refusal.code === "sub_host_dns_mismatch" || refusal.code === "sub_host_next_not_ready"))
      )) {
        const label = t("set.domains.subHost.forceYes");
        const force = confirmAction("force", label, t("set.domains.subHost.forceAsk"),
          () => subHost.finishSubscriptionHostChange({ ...change, force: true }), { confirmLabel: label });
        if (isArmed("force")) primary = force;
        else secondary.push(force);
      }
    }
  }

  if (saved && !cleanup) {
    const cancelText = recovery ? w("recoveryCancelRisk") : w(mode === "move" ? "cancelMoveAsk" : "cancelDisableAsk");
    const cancelAction = confirmAction("cancel", cancelLabel, cancelText, cancel, { confirmLabel: cancelLabel });
    if (isArmed("cancel")) primary = cancelAction;
    else secondary.unshift(cancelAction);
  }
  const warning = primary?.confirmation && isArmed(primary.key) && !uncertain ? primary.confirmation : undefined;
  if (warning) {
    body = <div id="subhost-confirm-warning"><Callout kind="warn">{warning.text}</Callout></div>;
    secondary = [];
  }
  if (uncertain) {
    secondary = [];
    primary = { key: "refresh", label: w("refresh") };
  }
  // A background update may remove an offer while the operation is waiting for step-up.
  const allowed = primary?.call && !primary.disabled && (!primary.confirmation || warning) ? primary.key : undefined;
  const alternate = secondary.find((action) => action.call && !action.confirmation && !action.disabled)?.key;
  const failedRepairNode = refusal?.action.startsWith("repair:") ? refusal.action.slice("repair:".length) : undefined;
  const staleRecoveryFailure = refusal && (
    refusal.action === "prepare" && (moving ? nextBridgeUp : !oldBridge)
    || failedRepairNode && (step !== "receipts" || !host.pending.some((p) => p.nodeId === failedRepairNode))
    || recovery && step !== "receipts" && (refusal.action === "finish" || refusal.action === "skip")
  );
  const staleFailure = staleFinishFailure || staleRecoveryFailure || (refusal?.action === "dns" && record.isSuccess);
  useLayoutEffect(() => {
    live.current.scope = scope;
    live.current.allowed = allowed;
    live.current.alternate = alternate;
  });
  if (previousScope !== scope) {
    setPreviousScope(scope);
    if (!uncertain && lastFailure?.scope === previousScope) setFailure(null);
    if (advance !== null && advance !== scope) setAdvance(null);
    if (check && check.scope !== scope) setCheck(null);
    if (outdated && outdated.scope !== scope) setOutdated(null);
  }
  if (consent && !warning) setConsent(null);
  if (!uncertain && staleFailure) setFailure(null);
  else if (!moving && !oldBridge && lastFailure?.target && lastFailure.scope === scope) setFailure({ ...lastFailure, target: undefined });
  if (uncertainSince !== null && !uncertain) setUncertainSince(null);
  const visibleFailure = uncertain ? lastFailure : step === "changed" || staleFailure ? null : refusal;
  const nodeListError = (step === "target" || step === "enable") && nodes.isError && !nodes.data ? errorText(nodes.error, t) : null;
  const failureText = visibleFailure?.text ?? nodeListError ?? (step === "dns" && record.isError ? errorText(record.error, t) : null);
  const dnsStatus = step === "dns" && !failureText && !warning && (dnsResult ? t("set.domains.subHost.mismatch")
    : record.isFetching && busy !== "dns" ? w("checkingDns") : undefined);
  const view = `${scope}:${step}:${warning?.title ?? ""}`;
  useLayoutEffect(() => {
    if (visibleFailure && visibleFailure !== displayedFailure.current) alertRef.current?.focus();
    else if (previousView.current && previousView.current !== view && (warning || document.activeElement === document.body)) titleRef.current?.focus();
    displayedFailure.current = visibleFailure;
    previousView.current = view;
  }, [view, visibleFailure, warning]);

  const steps = mode === "move" && step !== "changed" ? moveSteps : [step];
  const stepIndex = steps.findIndex((item) => step === item);
  const busyNow = busy !== null;
  return (
    <AddNodeShell open onOpenChange={(open) => { if (!open) close(); }}
      initialFocus={(popup) => popup.querySelector<HTMLElement>(".an-b [role='combobox'], .an-b select, .an-b input") ?? titleRef.current}>
      <Rail title={dialogTitle} stepsLabel={w("steps")} steps={steps.map((item, index) => ({
        label: item === "enable" || item === "disable" ? dialogTitle : w(item), sum: "",
        state: index === stepIndex ? failureText ? "err" : "now" : index < stepIndex ? "done" : "",
      }))} />
      <div className="an-m">
        <CloseX onClose={close} disabled={busyNow} />
        <Panel className="subhost-wizard" onSubmit={(event) => {
          event.preventDefault();
          if (primary) press(primary);
        }}>
          <PanelHead eyebrow={`${stepIndex + 1} / ${steps.length}`} title={<span ref={titleRef} tabIndex={-1} aria-describedby={warning ? "subhost-confirm-warning" : undefined}>{warning?.title ?? heading}</span>} />
          <div className="an-b">{body}</div>
          {dnsStatus && <div role="status" className="subhost-wizard-alert flex items-center gap-2 rounded-field border border-line bg-step px-3 py-2 text-sm">
            {dnsResult && <StatusGlyph kind="warn" />}{dnsStatus}
          </div>}
          {failureText && (
            <div className="subhost-wizard-alert" ref={alertRef} tabIndex={-1} onKeyDown={(event) => {
              if (event.target === event.currentTarget && event.key === "Tab" && !event.shiftKey && primaryRef.current && !primaryRef.current.disabled && !warning) {
                event.preventDefault();
                primaryRef.current.focus();
              }
            }}>
              <Callout kind="bad" alert>
                <strong>{w("failure")}</strong>
                <p>{failureText}</p>
                {visibleFailure?.code === "sub_host_nodes_lack_link" && host.lackingLink.length > 0 && <ul className="list-disc ps-5">
                  {host.lackingLink.map((n) => <li key={n.nodeId}>{t("set.domains.subHost.updateAgent", { node: n.name || n.nodeId })}</li>)}
                </ul>}
              </Callout>
            </div>
          )}
          <PanelFoot>
            <Button type="button" variant="ghost" disabled={busyNow} onClick={() => {
              if (!lock.current && warning) setConsent(null);
              else close();
            }}>{warning ? t("set.domains.subHost.recoveryBack") : w("close")}</Button>
            {secondary.map((action) => <Button key={action.key} type="button" variant={action.variant ?? "outline"}
              disabled={busyNow || action.disabled} aria-busy={busy === action.key || undefined} onClick={() => press(action)}>
              {busy === action.key && <Spin />}{action.label}
            </Button>)}
            {primary && <Button ref={primaryRef} type="submit" disabled={busyNow || primary.disabled} variant={warning ? "danger" : primary.variant ?? "primary"} aria-busy={busy === primary.key || undefined} aria-describedby={warning ? "subhost-confirm-warning" : undefined} className="subhost-wizard-primary">
              {busy === primary.key && <Spin />}{busy === "dns" && primary.key === "dns" ? w("checkingDns") : warning?.title ?? primary.label}
            </Button>}
          </PanelFoot>
        </Panel>
      </div>
    </AddNodeShell>
  );
}
