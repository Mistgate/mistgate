import { ConnectError } from "@connectrpc/connect";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { isStepUpCancelled, useStepUp } from "@/components/step-up";
import { Button } from "@/components/ui/button";
import { FilterChips } from "@/components/ui/chips";
import { Flag } from "@/components/ui/flag";
import { Switch } from "@/components/ui/switch";
import { useToast } from "@/components/ui/toast";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { useT } from "@/i18n";
import { routerGate } from "@/lib/api";
import { cx } from "@/lib/cx";
import { errorCode, errorText, errorVars, gateDns, gateUnfit, isTransient, listVar } from "@/lib/errors";
import { plain } from "@/lib/plain";
import { nodesQuery, routerGateQuery } from "@/lib/queries";
import { lostGateSave, type Gate, type GateCheck } from "@/lib/routergate";
import { dnsRecord, shareName, validShareName } from "@/lib/tcpshare";
import { G } from "../users/user-bits";
import { DnsRecords, Failure, Ltr } from "./mirror-dialogs";
import { BusyButton, ICONS, Pb, slots, Spin, Swr } from "./sx-bits";
import { SxWindow } from "./sx-dlg";
import { reveal } from "@/lib/private";
import "./mirrors.css";

/** What a dev-kit scene opens the window with. */
export type GateFormDemo = { nodeId?: string; domain?: string; caa?: boolean };

/** The panel looks the domain up after the typing has paused this long. */
const PAUSE_MS = 600;

type Choice = { nodeId: string; domain: string };
const same = (a: Choice, b: Choice) => a.nodeId === b.nodeId && a.domain === b.domain;
const PLUG = "M9 3v5M15 3v5M6 8h12v3a6 6 0 0 1-12 0zM12 17v4";
/** What the node says that is about the domain: it stands at that field. */
const ofDomain = ["names_invalid", "name_taken"];

/** What a refusal is about; a mismatch of the DNS is a check with other values. */
type Refusal = { of: Choice; node?: string; domain?: string; dns?: Pick<GateCheck, "found" | "expected"> };

/** Setting remote sign-in up, or changing it: the node, the domain, whether a CAA record is a must. What was chosen is checked by itself. */
export function GateDialog({ gate, demo, onClose }: { gate: Gate; demo?: GateFormDemo; onClose: () => void }) {
  const t = useT();
  const id = useId();
  const qc = useQueryClient();
  const guard = useStepUp();
  const nodes = useQuery(nodesQuery);
  const options = (nodes.data?.nodes ?? []).filter((n) => n.status !== NodeStatus.RETIRED);
  const [picked, setPicked] = useState(demo?.nodeId ?? gate.nodeId);
  const nodeId = (options.find((n) => n.id === picked) ?? options[0])?.id ?? "";
  const [text, setText] = useState(demo?.domain ?? gate.domain);
  const domain = shareName(text);
  const [caa, setCaa] = useState(demo?.caa ?? gate.caaRequired);
  const [refusal, setRefusal] = useState<Refusal | null>(null);
  const [failure, setFailure] = useState("");
  const [busy, setBusy] = useState(false);
  const lock = useRef(false);

  const choice: Choice = { nodeId, domain };
  const valid = !!nodeId && validShareName(domain);
  const [asked, setAsked] = useState<Choice>(choice);
  useEffect(() => {
    const timer = setTimeout(() => setAsked({ nodeId, domain }), PAUSE_MS);
    return () => clearTimeout(timer);
  }, [nodeId, domain]);
  const settled = same(asked, choice);
  // keyed by what it asked, so an answer about another choice is never shown for this one
  const check = useQuery({
    queryKey: ["routergate-check", asked.nodeId, asked.domain],
    queryFn: async ({ signal }) => plain(await routerGate.checkRouterGate(asked, { signal })),
    enabled: valid && settled,
    staleTime: 0,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  });
  const checking = valid && (!settled || check.isFetching);
  const answer = settled && !checking ? check.data : undefined;

  /** The code of a refusal and what it is about. Null: it is about neither field. */
  function place(e: unknown): Omit<Refusal, "of"> | null {
    const message = ConnectError.from(e).rawMessage;
    const { reason, found, expected } = errorVars(message);
    switch (errorCode(message)) {
      case "router_gate_domain_invalid":
      case "router_gate_domain_taken":
        return { domain: errorText(e, t) };
      case "router_gate_node_unfit":
        return { [ofDomain.includes(reason ?? "") ? "domain" : "node"]: errorText(e, t) };
      case "router_gate_dns_mismatch":
        return { dns: { found: listVar(found), expected: listVar(expected) } };
    }
    return null;
  }
  const failed = settled && !checking && check.isError ? check.error : null;
  const said = refusal && same(refusal.of, choice) ? refusal : failed ? place(failed) : null;
  const unfit = answer?.unfit ?? "";
  const nodeError = said?.node ?? (unfit && !ofDomain.includes(unfit) ? gateUnfit(t, unfit) : "");
  const domainError = said?.domain ?? (unfit && ofDomain.includes(unfit) ? gateUnfit(t, unfit) : settled && domain && !validShareName(domain) ? t("err.router_gate_domain_invalid") : "");
  const dns = said?.dns ? { dnsMatches: false, ...said.dns } : answer;
  const wrong = dns && !dns.dnsMatches ? gateDns(dns.found, dns.expected) : null;
  const moved = nodeId !== gate.nodeId || domain !== gate.domain;
  const unchanged = !moved && caa === gate.caaRequired;
  const ready = !!dns && !nodeError && !domainError;
  /** The answer lets nothing be saved as it is: the next step is to put it right and look again. */
  const stuck = valid && settled && !checking && (!!wrong || !ready);
  const records = ready ? dns.expected.map((a) => dnsRecord(`*.${domain}`, a)).filter((r) => r !== null) : [];
  const warnings: [string, string][] = [
    [PLUG, t("set.domains.gate.warn.port")],
    ...(gate.nodeId ? [[ICONS.clock, t("set.domains.gate.warn.open")] as [string, string]] : []),
    ...(gate.nodeId && domain !== gate.domain ? [[ICONS.globe, t("set.domains.gate.warn.records")] as [string, string]] : []),
  ];

  const again = () => {
    setRefusal(null);
    setFailure("");
    void check.refetch();
  };

  async function save(skipDns: boolean) {
    if (lock.current || !ready || unchanged) return;
    lock.current = true;
    setBusy(true);
    setFailure("");
    try {
      try {
        await guard(() => routerGate.setRouterGate({ nodeId, domain, caaRequired: caa, skipDns }), t("set.domains.gate.ask.on", { domain }));
      } catch (e) {
        if (isStepUpCancelled(e) || !isTransient(e)) throw e;
        const end = await lostGateSave(qc, (g) => g?.nodeId === nodeId && reveal(g.domain) === reveal(domain) && g.caaRequired === caa);
        if (end !== "saved") return setFailure(t(end === "failed" ? "set.domains.mirror.saveFailed" : "set.domains.mirror.saveUnknown"));
      }
      await qc.invalidateQueries({ queryKey: routerGateQuery.queryKey });
      onClose();
    } catch (e) {
      if (isStepUpCancelled(e)) return;
      const about = place(e);
      if (about) setRefusal({ of: { nodeId, domain }, ...about });
      else setFailure(errorText(e, t));
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (stuck) again();
    else void save(false);
  };

  const failedText = failure || (failed && !place(failed) ? errorText(failed, t) : "");
  return (
    <SxWindow
      open
      onOpenChange={(o) => !o && !busy && onClose()}
      title={t(gate.nodeId ? "set.domains.gate.editTitle" : "set.domains.gate.newTitle")}
      shot="routergate"
      locked={busy}
      footer={
        <>
          {ready && wrong && !unchanged && (
            <Button variant="ghost" size="lg" className="mr-any" disabled={busy} onClick={() => void save(true)}>
              {t("set.domains.gate.anyway")}
            </Button>
          )}
          <Button size="lg" disabled={busy} onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <BusyButton variant="primary" size="lg" type="submit" form={id} busy={busy} disabled={!stuck && (!ready || unchanged)}>
            {t(stuck ? "set.domains.mirror.checkAgain" : "set.domains.gate.save")}
          </BusyButton>
        </>
      }
    >
      <form id={id} onSubmit={submit} className="contents" noValidate>
        <div className={cx("an-f", nodeError && "err")}>
          <span>{t("set.domains.mirror.fig.node")}</span>
          {nodes.isError && !nodes.data ? (
            <Pb tone="bad" action={<BusyButton onClick={() => void nodes.refetch()}>{t("sx.err.retry")}</BusyButton>}>{errorText(nodes.error, t)}</Pb>
          ) : !nodes.data ? (
            <p className="mr-h" role="status">{t("set.domains.subHost.wizard.loadingNodes")}</p>
          ) : !options.length ? (
            <p className="mr-m"><i className="rw-gl part" aria-hidden />{t("set.domains.gate.noNodes")}</p>
          ) : (
            <FilterChips
              aria-label={t("set.domains.mirror.fig.node")}
              className="gap-1.5 *:data-checked:border-accent-line! *:data-checked:bg-[color-mix(in_srgb,var(--accent-mark)_8%,transparent)]!"
              value={nodeId}
              onValueChange={(v) => {
                if (busy) return;
                setPicked(v);
                setFailure("");
              }}
              options={options.map((n) => ({ value: n.id, label: <><Flag code={n.countryCode} size={12} /><span className="mono" dir="ltr">{n.name}</span></> }))}
            />
          )}
          <small className="e" role={nodeError ? "alert" : undefined}>{nodeError}</small>
        </div>

        <div className={cx("an-f", domainError && "err")}>
          <label htmlFor={`${id}-domain`} className="mr-lb">{t("set.domains.gate.domain")}</label>
          <input
            id={`${id}-domain`}
            className="an-i mono"
            dir="ltr"
            value={text}
            placeholder="r.example.com"
            autoCapitalize="none"
            autoComplete="off"
            spellCheck={false}
            readOnly={busy}
            aria-invalid={!!domainError || undefined}
            aria-describedby={`${id}-error ${id}-hint`}
            onChange={(e) => {
              setText(e.target.value);
              setRefusal(null);
              setFailure("");
            }}
          />
          <small id={`${id}-error`} className="e" role={domainError ? "alert" : undefined}>{domainError}</small>
          <small id={`${id}-hint`}>{t("set.domains.gate.domainHint")}</small>
        </div>

        <div className="mr-b">
          <Swr className="gt-sw" label={t("set.domains.gate.caaSwitch")}>
            <Switch className="fz-sw" checked={caa} disabled={busy} onCheckedChange={setCaa} aria-label={t("set.domains.gate.caaSwitch")} aria-describedby={`${id}-caa`} />
          </Swr>
          <p id={`${id}-caa`} className={cx("mr-m", caa ? "gt-q" : "part")}>
            {!caa && <i className="rw-gl part" aria-hidden />}
            <span>{t(caa ? "set.domains.gate.caaOn" : "set.domains.gate.caaOff")}</span>
          </p>
        </div>

        {checking && <p className="mr-m gt-c" role="status"><Spin />{t("set.domains.gate.checking")}</p>}
        {ready && (
          <div className="mr-b">
            {records.length > 0 && <DnsRecords records={records} />}
            <div role="status">
              <p className={cx("mr-m", wrong && "part")}>
                <i className={cx("rw-gl", wrong ? "part" : "ok")} aria-hidden />
                <span>{wrong ? slots(t(wrong.key), Object.fromEntries(Object.entries(wrong.vars).map(([k, v]) => [k, <Ltr key={k}>{v}</Ltr>]))) : t("set.domains.gate.dnsOk")}</span>
              </p>
            </div>
          </div>
        )}
        {ready && moved && (
          <div className="mr-b">
            <b className="mr-bt">{t("set.domains.gate.before")}</b>
            <ul className="mr-q">
              {warnings.map(([d, words]) => (
                <li key={d}><G d={d} size={16} stroke={1.5} />{words}</li>
              ))}
            </ul>
          </div>
        )}
        {failedText && <Failure>{failedText}</Failure>}
      </form>
    </SxWindow>
  );
}

/** Turning remote sign-in off: what is open now ends, and the DNS is left to the owner. */
export function GateOffDialog({ onClose }: { onClose: () => void }) {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const guard = useStepUp();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");

  async function off() {
    setBusy(true);
    setFailure("");
    try {
      try {
        await guard(() => routerGate.removeRouterGate({}), t("set.domains.gate.ask.off"));
      } catch (e) {
        if (isStepUpCancelled(e) || !isTransient(e)) throw e;
        const end = await lostGateSave(qc, (g) => !g?.nodeId);
        if (end !== "saved") return setFailure(t(end === "failed" ? "set.domains.mirror.saveFailed" : "set.domains.mirror.saveUnknown"));
      }
      toast(t("set.domains.gate.off.done"));
      onClose();
      await qc.invalidateQueries({ queryKey: routerGateQuery.queryKey });
    } catch (e) {
      if (!isStepUpCancelled(e)) setFailure(errorText(e, t));
    } finally {
      setBusy(false);
    }
  }

  return (
    <SxWindow
      open
      onOpenChange={(o) => !o && !busy && onClose()}
      title={t("set.domains.gate.off.title")}
      shot="routergate-off"
      locked={busy}
      footer={
        <>
          <Button size="lg" disabled={busy} onClick={onClose}>{t("common.cancel")}</Button>
          <BusyButton variant="primary" size="lg" className="sx-dng" busy={busy} onClick={() => void off()}>{t("set.domains.mirror.turnOff")}</BusyButton>
        </>
      }
    >
      <p className="sx-dp">{t("set.domains.gate.off.body")}</p>
      <p className="sx-dp">{t("set.domains.gate.off.dns")}</p>
      {failure && <Failure>{failure}</Failure>}
    </SxWindow>
  );
}
