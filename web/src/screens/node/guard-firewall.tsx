import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useEffect, useState, type ReactNode } from "react";
import { CopyButton } from "@/components/copy-button";
import { isStepUpCancelled, useStepUp } from "@/components/step-up";
import { Button, buttonClass } from "@/components/ui/button";
import { IconButton } from "@/components/ui/icon-button";
import { Icon } from "@/components/ui/icons";
import { Modal } from "@/components/ui/modal";
import { Segmented } from "@/components/ui/segmented";
import { StatusPill, type StatusKind } from "@/components/ui/status";
import { fieldClass } from "@/components/ui/text-field";
import { useToast } from "@/components/ui/toast";
import { Glyph, glyphs, Spinner } from "@/components/windows";
import { DoctorStatus } from "@/gen/mistgate/admin/v1/health_pb";
import { useT } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { firewall } from "@/lib/api";
import { cx } from "@/lib/cx";
import { itemParams } from "@/lib/doctor-detail";
import { errorText } from "@/lib/errors";
import {
  closedBy,
  exceptionsOf,
  exceptionsOfJson,
  exceptionText,
  firewallError,
  firewallKey,
  FirewallState,
  guessTotal,
  isRefusal,
  isWaiting,
  maxExceptions,
  planPorts,
  rollbackChoices,
  rowErrors,
  rowsOf,
  type FwPlan,
  type FwRow,
  type FwStatus,
  type Refusal,
  type RowError,
} from "@/lib/firewall";
import { useFmt } from "@/lib/format";
import { isIssue, itemWhy, type DoctorItem } from "@/lib/health";
import { useTick } from "@/lib/integrations";
import { plain } from "@/lib/plain";
import { readPref, writePref } from "@/lib/storage";
import { useIsOwner } from "@/lib/updates";
import { Facts, SvCode, SvRow } from "./server-parts";
import "./guard.css";
import { reveal } from "@/lib/private";
import { useUnsaved } from "@/lib/unsaved";

// Node -> Server -> Protection, the firewall block (issue #82, step 3; the board's PnFw): the whole of closing the server with UFW
// lives in the card. What it shows comes from two places. The doctor's host_firewall item (the last report: UFW, firewalld or
// none, its policy and rules, and whether Mistgate manages it) is all a helper or a reader sees. The owner also gets the node's own
// word, CheckFirewall (firewall.proto): where an enable stands right now, which the countdown and the confirm depend on.
//
//   offer -> plan (PlanFirewall, changes nothing) -> Enable (step-up) -> waiting: the node counts down to its rollback while this
//   screen asks CheckFirewall every 10 s (the panel checks SSH from outside and confirms) or the owner confirms by hand -> managed
//   (the owner's own ports, Stop managing; both step-up). A rollback that ran, a refusal of the node and a stale screen each
//   have a note of their own.

/** The result's code without the check's prefix ("ufw", "off"); "" for a skipped check or an agent that sent no code. */
export const codeOf = (i: DoctorItem | undefined) => (i && i.status !== DoctorStatus.SKIP ? i.detailCode.slice(i.detailCode.indexOf(".") + 1) : "");

export const listOf = (s: string | undefined) => (s ? reveal(s).split(",").filter(Boolean) : []);

/** Ports as plates: each one whole ("20000-30000/udp" never breaks at its dash) and left to right in a Persian line. */
export function Ports({ list }: { list: readonly string[] }) {
  return (
    <span className="fw-pts">
      {list.map((p) => (
        <span key={p} className="fw-pt">
          {p}
        </span>
      ))}
    </span>
  );
}

/** What firewalld needs to let people in on the profile ports (Mistgate never edits it). */
export const firewalldCommand = (ports: string) =>
  `firewall-cmd --permanent ${listOf(ports)
    .map((p) => `--add-port=${p}`)
    .join(" ")} && firewall-cmd --reload`;

const shieldPlain = glyphs.shield;
const paths = {
  globe: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM3 12h18M12 3c2.5 2.7 2.5 15.3 0 18M12 3c-2.5 2.7-2.5 15.3 0 18",
  rules: "M8 7h12M8 12h12M8 17h12M4 7h.01M4 12h.01M4 17h.01",
  signal: "M12 13a1 1 0 1 0 0-2 1 1 0 0 0 0 2zM8.5 15.5a5 5 0 0 1 0-7M15.5 8.5a5 5 0 0 1 0 7M5.6 18.4a9 9 0 0 1 0-12.8M18.4 5.6a9 9 0 0 1 0 12.8",
  back: "M9 14l-4-4 4-4M5 10h9a5 5 0 0 1 0 10h-3",
};

type View = "idle" | "plan" | "edit" | "disable";
type Problem = "stale" | "gone";
type Unreachable = "node_offline" | "agent_too_old";
type Phase = "none" | "offer" | "plan" | "refused" | "waiting" | "watching" | "done" | "managed" | "edit" | "rolling" | "rolled" | Problem;

/** The dev kit and the tests open the card in a state the flow would reach by itself. */
export type FirewallSeed = { view?: View; plan?: FwPlan; rows?: FwRow[]; problem?: Problem; error?: Unreachable; refusal?: Refusal; rules?: string[]; advOpen?: boolean };

/** Where an enable stands as the doctor's last report has it: all a reader gets, and what the owner sees until the node answers. */
function statusOfReport(p: Record<string, string>, nowS: number): FwStatus {
  const armed = Number(reveal(p.armed_until ?? "")) || 0;
  const base = { armedUntilUnix: 0, rolledBackUnix: 0, sshProbe: "", sshReachable: false, confirmed: false, sshError: "", exceptions: [] };
  if (p.managed === "1") {
    return armed ? { ...base, state: nowS > armed ? FirewallState.ROLLING_BACK : FirewallState.WAITING, armedUntilUnix: armed } : { ...base, state: FirewallState.MANAGED, exceptions: exceptionsOfJson(p.exceptions_json) };
  }
  const rolled = Number(reveal(p.rolled_back ?? "")) || 0;
  return rolled ? { ...base, state: FirewallState.ROLLED_BACK, rolledBackUnix: rolled } : { ...base, state: FirewallState.OFF };
}

/**
 * The node's word on its firewall. While an enable waits this is also the outside SSH check that confirms it. It notes what the
 * API does not carry: how long the countdown is (kept from the enable, else guessed from what is left) and that a confirm just came.
 */
async function checkStatus(qc: QueryClient, nodeId: string, signal: AbortSignal, onChanged?: () => void): Promise<FwStatus> {
  const prev = qc.getQueryData<FwStatus>(firewallKey(nodeId));
  const st: FwStatus = plain((await firewall.checkFirewall({ nodeId, confirmIfReachable: true }, { signal })).status!);
  if (st.state === FirewallState.WAITING) st.total = prev?.total ?? guessTotal(st.armedUntilUnix - Date.now() / 1000);
  if (st.state === FirewallState.MANAGED) {
    const justNow = isWaiting(prev?.state);
    st.confirmedAt = justNow ? Date.now() : prev?.confirmedAt;
    st.by = justNow ? "auto" : prev?.by;
  }
  if (prev && prev.state !== st.state) onChanged?.();
  return st;
}

const doneHoldMs = 2500;

/** The firewall of a node as the card shows it: the phase, the data of that phase and the actions. `item`: the doctor's host_firewall. */
export function useFirewall(nodeId: string, nodeName: string, item: DoctorItem | undefined, opts: { seed?: FirewallSeed; /** The firewall changed: the doctor should look again. */ onChanged?: () => void } = {}) {
  const { seed, onChanged } = opts;
  const t = useT();
  const toast = useToast();
  const guard = useStepUp();
  const qc = useQueryClient();
  const owner = useIsOwner();
  const key = firewallKey(nodeId);
  const hideKey = `mg.fw.rolled.${nodeId}`;
  const measured = item?.measuredUnix ?? 0;

  const [view, setView] = useState<View>(seed?.view ?? "idle");
  const [plan, setPlan] = useState<FwPlan | null>(seed?.plan ?? null);
  const [rows, setRows] = useState<FwRow[]>(seed?.rows ?? []);
  const [rollback, setRollback] = useState(180);
  const [problem, setProblem] = useState<Problem | null>(seed?.problem ?? null);
  const [unreachable, setUnreachable] = useState<Unreachable | null>(seed?.error ?? null);
  // a refusal the node gave to a plan or an enable holds until the doctor looks again ("fix it and press Run again")
  const [refused, setRefused] = useState<{ why: Refusal; rules: string[]; at: number } | null>(seed?.refusal ? { why: seed.refusal, rules: seed.rules ?? [], at: measured } : null);
  const [hidden, setHidden] = useState(() => Number(readPref(hideKey)) || 0);

  /** Stores the node's word; a change of state means the doctor's report is behind. */
  const apply = (next: FwStatus) => {
    const prev = qc.getQueryData<FwStatus>(key);
    qc.setQueryData(key, next);
    if (prev && prev.state !== next.state) onChanged?.();
    return next;
  };
  const statusQ = useQuery({
    queryKey: key,
    enabled: owner && !!item,
    retry: false,
    staleTime: 30_000,
    // while an enable waits this is the outside SSH check that confirms it: nobody watching means no confirm, and the node rolls back
    queryFn: ({ signal }) => checkStatus(qc, nodeId, signal, onChanged),
    refetchInterval: (q) => (seed ? false : q.state.data?.state === FirewallState.WAITING ? 10_000 : q.state.data?.state === FirewallState.ROLLING_BACK ? 3_000 : false),
  });
  const refresh = () => qc.invalidateQueries({ queryKey: key });

  const p = item?.params ?? {};
  const code = codeOf(item);
  const now = useTick(isWaiting(statusQ.data?.state));
  // "Done" stays for a moment, then the card is the managed one
  const confirmedAt = statusQ.data?.confirmedAt;
  useEffect(() => {
    if (!confirmedAt || seed) return;
    const id = setTimeout(() => qc.setQueryData<FwStatus>(firewallKey(nodeId), (s) => s && { ...s, confirmedAt: undefined }), doneHoldMs);
    return () => clearTimeout(id);
  }, [confirmedAt, seed, qc, nodeId]);
  // only the owner may ask the node: everyone else has the report
  const status = (owner ? statusQ.data : undefined) ?? statusOfReport(p, now / 1000);
  const managedNow = status.state === FirewallState.MANAGED;
  // the SSH ports and the certificate port of a managed firewall: the plan has them even when it refuses ("managed")
  const factsQ = useQuery({
    queryKey: [...key, "facts"],
    enabled: owner && managedNow && !!statusQ.data && !seed,
    retry: false,
    staleTime: 60_000,
    queryFn: async ({ signal }) => plain((await firewall.planFirewall({ nodeId }, { signal })).plan!),
  });

  // the clock ticks only while something waits, so its first value may be old: never more than the whole countdown
  const left = Math.min(status.total ?? 600, Math.max(0, Math.ceil(status.armedUntilUnix - now / 1000)));
  const cannot = unreachable ?? (statusQ.error ? pickUnreachable(firewallError(statusQ.error)) : null);
  const canOffer = (code === "off" && p.ufw === "1") || (code === "ufw" && p.policy === "allow");
  // firewalld has the row's own words and the command; an agent that cannot be asked may be too old to say whether UFW is there
  const reportRefusal: Refusal | "" = code === "ufw" && p.policy !== "allow" ? "already_closed" : code === "off" && p.ufw !== "1" && statusQ.isSuccess ? "no_ufw" : "";
  const heldRefusal = refused && refused.at === measured ? refused : null;
  const refusal = heldRefusal?.why ?? reportRefusal;

  const off = (): Phase => {
    if (view === "plan" && plan) return "plan";
    if (heldRefusal) return "refused";
    if (!owner) return canOffer ? "offer" : refusal ? "refused" : "none";
    if (cannot && (canOffer || code === "off")) return "offer";
    return refusal ? "refused" : canOffer ? "offer" : "none";
  };
  const phase: Phase = (() => {
    if (problem) return problem;
    switch (status.state) {
      case FirewallState.WAITING:
        return !owner ? "watching" : left > 0 ? "waiting" : "rolling";
      case FirewallState.ROLLING_BACK:
        return owner ? "rolling" : "watching";
      case FirewallState.MANAGED:
        return status.confirmedAt ? "done" : view === "edit" ? "edit" : "managed";
      case FirewallState.ROLLED_BACK:
        return owner && status.rolledBackUnix !== hidden && view !== "plan" ? "rolled" : off();
      default:
        return off();
    }
  })();

  const fail = (e: unknown) => {
    if (isStepUpCancelled(e)) return;
    const c = firewallError(e);
    if (c === "stale") setProblem("stale");
    else if (c === "not_managed" || c === "rolled_back") setProblem("gone");
    else if ((c === "node_offline" || c === "agent_too_old") && !managedNow) {
      setUnreachable(c);
      setView("idle");
    } else if (isRefusal(c)) {
      setRefused({ why: c, rules: [], at: measured });
      setView("idle");
    } else toast.error(errorText(e, t));
  };

  const toPlan = useMutation({
    mutationFn: async () => plain((await firewall.planFirewall({ nodeId })).plan!),
    onSuccess: (next) => {
      setUnreachable(null);
      if (isRefusal(next.refusal)) return setRefused({ why: next.refusal, rules: next.conflicts, at: measured });
      if (next.refusal) return void refresh(); // "managed": someone enabled it meanwhile
      setPlan(next);
      setRows(rowsOf(next.exceptions).map((r) => ({ ...r, orig: undefined })));
      setView("plan");
    },
    onError: fail,
  });
  const enable = useMutation({
    mutationFn: async () =>
      plain(await guard(() => firewall.enableFirewall({ nodeId, exceptions: exceptionsOf(rows), rollbackS: rollback }), t("gd.fw.what.enable", { node: nodeName }))),
    onSuccess: (r) => {
      if (r.plan) setPlan(r.plan);
      setView("idle");
      if (r.status) apply({ ...r.status, total: rollback });
      void refresh(); // the first outside check at once, not in 10 s
    },
    onError: fail,
  });
  const confirm = useMutation({
    mutationFn: async () => plain((await firewall.confirmFirewall({ nodeId, armedUntilUnix: BigInt(status.armedUntilUnix) })).status!),
    onSuccess: (st) => {
      if (st.state === FirewallState.MANAGED) return void apply({ ...st, confirmedAt: Date.now(), by: "manual" });
      apply(st); // the rollback ran before the confirm reached the node
      setProblem("gone");
    },
    onError: fail,
  });
  const save = useMutation({
    mutationFn: async () => {
      const closed = closedBy(rows);
      const what = closed.length ? t("gd.fw.what.close", { port: closed.join(", "), node: nodeName }) : t("gd.fw.what.ports", { node: nodeName });
      const exceptions = exceptionsOf(rows);
      await guard(() => firewall.setFirewallExceptions({ nodeId, exceptions }), what);
      return exceptions;
    },
    onSuccess: (exceptions) => {
      setView("idle");
      apply({ ...status, exceptions });
      onChanged?.();
    },
    onError: fail,
  });
  const disable = useMutation({
    mutationFn: () => guard(() => firewall.disableFirewall({ nodeId }), t("gd.fw.what.stop", { node: nodeName })),
    onSuccess: () => {
      setView("idle");
      apply({ ...status, state: FirewallState.OFF, exceptions: [], confirmedAt: undefined });
      void refresh();
    },
    onError: fail,
  });

  const noChecker = status.sshError === "no_checker" || status.sshError === "no_address";
  return {
    phase,
    owner,
    status,
    plan,
    facts: factsQ.data ?? (managedNow ? plan : null),
    rows,
    setRows,
    rollback,
    setRollback,
    cannot,
    refusal,
    refusedRules: heldRefusal?.rules ?? [],
    left,
    total: status.total ?? guessTotal(left),
    noChecker,
    checkedAgo: statusQ.dataUpdatedAt ? Math.max(0, Math.round((now - statusQ.dataUpdatedAt) / 1000)) : 0,
    disabling: view === "disable",
    advOpen: seed?.advOpen ?? false,
    busy: { plan: toPlan.isPending, enable: enable.isPending, confirm: confirm.isPending, save: save.isPending, disable: disable.isPending },
    openPlan: () => toPlan.mutate(),
    closePlan: () => setView("idle"),
    enable: () => enable.mutate(),
    confirm: () => confirm.mutate(),
    startEdit: () => {
      setRows(rowsOf(status.exceptions));
      setView("edit");
    },
    cancelEdit: () => setView("idle"),
    save: () => save.mutate(),
    askDisable: (open: boolean) => setView(open ? "disable" : "idle"),
    disable: () => disable.mutate(),
    hideRolled: () => {
      writePref(hideKey, String(status.rolledBackUnix));
      setHidden(status.rolledBackUnix);
    },
    /** A stale screen reads the node again. */
    reload: () => {
      setProblem(null);
      void refresh();
    },
  };
}
export type Firewall = ReturnType<typeof useFirewall>;

const pickUnreachable = (c: string): Unreachable | null => (c === "node_offline" || c === "agent_too_old" ? c : null);

/** What the card's header says while the firewall is being changed; null leaves the doctor's verdict. */
export function firewallHead(m: Firewall): { tone: "ok" | "run"; title: MessageKey; sub: MessageKey } | null {
  switch (m.phase) {
    case "waiting":
      return m.noChecker ? { tone: "run", title: "gd.fw.h.confirm", sub: "gd.fw.h.confirmSub" } : { tone: "run", title: "gd.fw.h.wait", sub: "gd.fw.h.waitSub" };
    case "rolling":
      return { tone: "run", title: "gd.fw.h.rolling", sub: "gd.fw.h.rollingSub" };
    case "done":
      return { tone: "ok", title: "gd.fw.h.done", sub: "gd.v.okUfw" };
    case "managed":
    case "edit":
      return { tone: "ok", title: "gd.v.ok", sub: "gd.v.okUfw" };
    default:
      return null;
  }
}

type Policy = "deny" | "reject" | "allow";
const policyWord: Record<Policy, MessageKey> = { deny: "gd.policy.deny", reject: "gd.policy.reject", allow: "gd.policy.allow" };
const policyFact: Record<Policy, MessageKey> = { deny: "gd.f.policy.deny", reject: "gd.f.policy.reject", allow: "gd.f.policy.allow" };

const fwPill: Record<string, { kind: StatusKind; label: MessageKey }> = {
  ufw: { kind: "ok", label: "gd.fw.state.ufw" },
  managed: { kind: "ok", label: "gd.fw.state.ufw" },
  firewalld: { kind: "ok", label: "gd.fw.state.firewalld" },
  off: { kind: "off", label: "gd.fw.state.off" },
  ufw_blocks: { kind: "warn", label: "gd.fw.state.blocks" },
};

/** The firewall block of the card. `sshPorts`: the ports the SSH guard reports ("22,2222"), for a reader who has no plan. */
export function FirewallPart({ item, sshPorts, m }: { item: DoctorItem; sshPorts: string; m: Firewall }) {
  const t = useT();
  const fmt = useFmt();
  const code = codeOf(item);
  const p = item.params;
  const { phase } = m;
  const ours = phase === "done" || phase === "managed" || phase === "edit";
  const ufw = code === "ufw" || code === "managed" || code === "ufw_blocks";
  // a firewall Mistgate has just taken over drops what no rule allows, whatever the older report says
  const policy: Policy = ours && !ufw ? "deny" : p.policy === "allow" || p.policy === "reject" ? p.policy : "deny";
  const open = ufw && policy === "allow" && !ours;
  const pill: { kind: StatusKind; label: MessageKey } = ours
    ? fwPill.ufw!
    : phase === "watching"
      ? { kind: "busy", label: "gd.fw.state.waiting" }
      : phase === "rolling"
        ? { kind: "busy", label: "gd.fw.state.rolling" }
        : open
          ? { kind: "off", label: "gd.fw.state.open" }
          : (fwPill[code] ?? { kind: "off", label: "gd.fw.state.unreadable" });
  const hint = ours
    ? t("gd.fw.managed")
    : phase === "watching"
      ? t("gd.fw.waiting")
      : phase === "rolling"
        ? t("gd.fw.rolling")
        : code === "ufw_blocks" && isIssue(item)
          ? itemWhy(t, item, itemParams(t, fmt, item)) || t("gd.fw.ufw", { policy: t(policyWord[policy]) })
          : ufw
            ? open
              ? t("gd.fw.ufwOpen")
              : t("gd.fw.ufw", { policy: t(policyWord[policy]) })
            : code === "off"
              ? t("gd.fw.off")
              : code === "firewalld"
                ? t("gd.fw.firewalld")
                : code === "unreadable"
                  ? t("gd.fw.unreadable")
                  : item.detail;

  const ports = p.ports ? <Ports list={listOf(p.ports)} /> : t("gd.f.noPorts");
  const ssh = (m.facts?.ssh.length ? m.facts.ssh.map(String) : listOf(sshPorts)).map((x) => `${x}/tcp`);
  const counted = ufw
    ? [
        { l: t("gd.f.ours"), v: fmt.num(Number(p.ours ?? 0)), key: "ours" },
        { l: t("gd.f.foreign"), v: fmt.num(Number(p.foreign ?? 0)), key: "foreign" },
      ]
    : [];
  const facts = ours
    ? [
        { l: t("gd.f.policy"), v: t(policyFact[policy]), key: "policy" },
        ...counted,
        ...(ssh.length ? [{ l: t("gd.f.ssh"), v: <Ports list={ssh} />, key: "ssh" }] : []),
        { l: t("gd.f.ports"), v: ports, key: "ports" },
        ...(m.facts?.web80 ? [{ l: t("gd.f.cert"), v: <Ports list={["80/tcp"]} />, key: "cert" }] : []),
      ]
    : ufw
      ? [
          { l: t("gd.f.policy"), v: t(policyFact[policy]), key: "policy" },
          ...counted,
          { l: t("gd.f.ports"), v: ports, key: "ports" },
          ...(p.blocked ? [{ l: t("gd.f.blocked"), v: <Ports list={listOf(p.blocked)} />, tone: "warn" as const, key: "blocked" }] : []),
        ]
      : code === "off" || code === "firewalld"
        ? [{ l: t("gd.f.ports"), v: ports, key: "ports" }]
        : [];
  const row = phase !== "waiting" && phase !== "done";
  const body = <FirewallBody m={m} />;
  return (
    <>
      {row && (
        <SvRow
          title={
            <>
              {t("doctor.host_firewall.title")}
              {ours && <span className="fw-tag">{t("gd.fw.managedTag")}</span>}
            </>
          }
          hint={hint}
        >
          <span className="justify-self-start">
            <StatusPill sm kind={pill.kind} label={t(pill.label)} />
          </span>
        </SvRow>
      )}
      {row && facts.length > 0 && <Facts className="sv-facts" items={facts} />}
      {row && code === "firewalld" && p.ports && (
        <SvCode command={firewalldCommand(p.ports)} note={t("gd.fw.firewalldNote")}>
          <CopyButton value={firewalldCommand(p.ports)} />
        </SvCode>
      )}
      {phase !== "none" && phase !== "watching" && <div className={cx("fw-body", !row && "top")}>{body}</div>}
      <StopDialog m={m} />
    </>
  );
}

const refusalText: Record<Refusal, MessageKey> = {
  no_ufw: "gd.fw.refusal.no_ufw",
  firewalld: "gd.fw.refusal.firewalld",
  already_closed: "gd.fw.refusal.already_closed",
  no_ssh_port: "gd.fw.refusal.no_ssh_port",
  ssh_denied: "gd.fw.refusal.ssh_denied",
};

const forwardText: Record<string, MessageKey> = {
  awg: "gd.fw.fwd.awg",
  relay: "gd.fw.fwd.relay",
  warp: "gd.fw.fwd.warp",
};

function Why({ icon, warn, children }: { icon: "info" | "eye"; warn?: boolean; children: ReactNode }) {
  return (
    <p className={cx("fw-why", warn && "warn")}>
      <Icon name={icon} />
      <span>{children}</span>
    </p>
  );
}

function Note({ tone, glyph, title, children, actions }: { tone?: "warn" | "sky"; glyph: ReactNode; title: string; children: ReactNode; actions?: ReactNode }) {
  return (
    <div className={cx("fw-note", tone)}>
      <span className="g" aria-hidden>
        {glyph}
      </span>
      <div>
        <b>{title}</b>
        <p>{children}</p>
        {actions && <div className="fw-wa">{actions}</div>}
      </div>
    </div>
  );
}

const clock = (s: number) => `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;

function FirewallBody({ m }: { m: Firewall }) {
  const t = useT();
  const fmt = useFmt();
  switch (m.phase) {
    case "offer":
      if (!m.owner) return <Why icon="eye">{t("gd.fw.offer.owner")}</Why>;
      return (
        <div className="fw-offer">
          <div>
            <b>{t("gd.fw.offer.title")}</b>
            <p>{m.cannot === "node_offline" ? t("gd.fw.offer.offline") : m.cannot === "agent_too_old" ? t("gd.fw.offer.old") : t("gd.fw.offer.body")}</p>
          </div>
          {m.cannot === "agent_too_old" ? (
            <a className={buttonClass()} href={new URL("updates", document.baseURI).href}>
              {t("gd.fw.offer.update")}
            </a>
          ) : (
            <Button disabled={m.cannot === "node_offline" || m.busy.plan} onClick={m.openPlan}>
              {m.busy.plan ? <Spinner /> : <Glyph d={shieldPlain} />}
              {t("gd.fw.offer.go")}
            </Button>
          )}
        </div>
      );
    case "refused":
      return (
        <>
          {m.refusal && (
            <Why icon="info" warn={m.refusal === "no_ssh_port" || m.refusal === "ssh_denied"}>
              {t(refusalText[m.refusal])}
            </Why>
          )}
          {m.refusedRules.length > 0 && <Ports list={m.refusedRules} />}
        </>
      );
    case "plan":
      return <Plan m={m} />;
    case "waiting":
      return (
        <>
          <div className={cx("fw-wait", m.left <= 30 && "warn")}>
            <div className="fw-tm" role="timer" aria-label={t("gd.fw.wait.timer")}>
              <b>{clock(m.left)}</b>
              <span>{t("gd.fw.wait.left")}</span>
            </div>
            <div className="fw-ws">
              <p>
                {m.noChecker ? <i aria-hidden /> : <Spinner />}
                {m.status.sshProbe && <b>{m.status.sshProbe}</b>}
                <span>{t(m.noChecker ? "gd.fw.wait.noChecker" : "gd.fw.wait.noAnswer")}</span>
              </p>
              <span>{m.noChecker ? t("gd.fw.wait.manual") : t("gd.fw.wait.every", { n: 10, ago: m.checkedAgo })}</span>
            </div>
            {/* the main button only when nothing can check from outside: otherwise the screen confirms by itself */}
            <Button variant={m.noChecker ? "primary" : "secondary"} disabled={m.busy.confirm} onClick={m.confirm}>
              {m.busy.confirm ? <Spinner /> : <Icon name="check" />}
              {t("gd.fw.wait.keep")}
            </Button>
            <i className="fw-bar" aria-hidden>
              <i style={{ width: `${Math.min(100, (100 * m.left) / m.total).toFixed(1)}%` }} />
            </i>
          </div>
          {!m.noChecker && <p className="fw-leave">{t("gd.fw.wait.leave")}</p>}
        </>
      );
    case "done":
      return (
        <p className="fw-donel">
          <span className="fw-ok" aria-hidden>
            <Icon name="check" size={18} />
          </span>
          <span>{t(m.status.by === "manual" ? "gd.fw.doneManual" : "gd.fw.done")}</span>
        </p>
      );
    case "managed":
    case "edit":
      return <Managed m={m} />;
    case "rolling":
      return (
        <Note tone="sky" glyph={<Spinner />} title={t("gd.fw.rollingNote.title")}>
          {t("gd.fw.rollingNote.body")}
        </Note>
      );
    case "rolled":
      return (
        <Note
          tone="warn"
          glyph={<Glyph d={paths.back} size={18} />}
          title={t("gd.fw.rolled.title")}
          actions={
            <>
              <Button size="sm" disabled={m.busy.plan} onClick={m.openPlan}>
                {m.busy.plan && <Spinner />}
                {t("gd.fw.rolled.retry")}
              </Button>
              <Button size="sm" onClick={m.hideRolled}>
                {t("gd.fw.rolled.hide")}
              </Button>
            </>
          }
        >
          {t("gd.fw.rolled.body", { time: fmt.clock(m.status.rolledBackUnix) })}
        </Note>
      );
    case "stale":
    case "gone":
      return (
        <Note
          glyph={<Icon name="info" size={18} />}
          title={t(m.phase === "stale" ? "gd.fw.stale.title" : "gd.fw.gone.title")}
          actions={
            <Button size="sm" onClick={m.reload}>
              {t("gd.fw.refresh")}
            </Button>
          }
        >
          {t(m.phase === "stale" ? "gd.fw.stale.body" : "gd.fw.gone.body")}
        </Note>
      );
    default:
      return null;
  }
}

function Li({ tone, d, title, bare, children }: { tone?: "ok" | "warn"; d?: string; title?: string; bare?: boolean; children?: ReactNode }) {
  return (
    <div className={cx("fw-li", bare && "bare")}>
      {d && (
        <span className={cx("g", tone)} aria-hidden>
          <Glyph d={d} />
        </span>
      )}
      <div>
        {title && <b>{title}</b>}
        {children}
      </div>
    </div>
  );
}

const rowErrorText: Partial<Record<RowError, MessageKey>> = { port: "gd.fw.ex.err.port", order: "gd.fw.ex.err.order", duplicate: "gd.fw.ex.err.duplicate", note: "gd.fw.ex.err.note" };
const protocols = [
  { value: "tcp", label: "tcp" },
  { value: "udp", label: "udp" },
] as const;

/** The owner's own open ports as rows: tcp or udp, a port or a range, a note. A saved one is struck out, not dropped, so it can be brought back. */
function Editor({ rows, onRows }: { rows: FwRow[]; onRows: (next: FwRow[]) => void }) {
  const t = useT();
  const [first] = useState(rows);
  useUnsaved(JSON.stringify(rows) !== JSON.stringify(first));
  const errors = rowErrors(rows);
  const kept = rows.filter((r) => !r.del).length;
  const set = (id: number, patch: Partial<FwRow>) => onRows(rows.map((r) => (r.id === id ? { ...r, ...patch } : r)));
  const input = cx(fieldClass, "h-10 px-3");
  return (
    <div className="fw-ex">
      {rows.map((r, i) => {
        const err = errors[i];
        const text = err && rowErrorText[err];
        return (
          <div key={r.id} className={cx("fw-exr", r.del && "del")}>
            <Segmented aria-label={t("gd.fw.ex.protocol")} value={r.protocol} onValueChange={(protocol) => set(r.id, { protocol })} options={protocols} disabled={r.del} />
            <input
              className={cx(input, "font-mono text-[13px]")}
              dir="ltr"
              inputMode="numeric"
              spellCheck={false}
              value={r.port}
              disabled={r.del}
              placeholder={t("gd.fw.ex.portPh")}
              aria-label={t("gd.fw.ex.port")}
              aria-invalid={!!text && err !== "note"}
              data-invalid={text && err !== "note" ? "" : undefined}
              onChange={(e) => set(r.id, { port: e.target.value })}
            />
            <input
              className={input}
              value={r.note}
              disabled={r.del}
              placeholder={t("gd.fw.ex.notePh")}
              aria-label={t("gd.fw.ex.note")}
              aria-invalid={err === "note"}
              data-invalid={err === "note" ? "" : undefined}
              onChange={(e) => set(r.id, { note: e.target.value })}
            />
            <IconButton
              aria-label={t(r.del ? "gd.fw.ex.restore" : "gd.fw.ex.remove")}
              onClick={() => (r.orig ? set(r.id, { del: !r.del }) : onRows(rows.filter((x) => x.id !== r.id)))}
            >
              {r.del ? <Glyph d={paths.back} /> : <Icon name="trash" />}
            </IconButton>
            {text && <p className="fw-err">{t(text)}</p>}
          </div>
        );
      })}
      <div className="fw-exf">
        <Button size="sm" disabled={kept >= maxExceptions} onClick={() => onRows([...rows, { id: Math.max(-1, ...rows.map((r) => r.id)) + 1, protocol: "tcp", port: "", note: "" }])}>
          <Icon name="plus" />
          {t("gd.fw.ex.add")}
        </Button>
        <span>{t("gd.fw.ex.count", { n: kept, max: maxExceptions })}</span>
      </div>
    </div>
  );
}

/** "What will change": what stays open, what closes, what the panel checks afterwards, and the rollback the node arms. */
function Plan({ m }: { m: Firewall }) {
  const t = useT();
  const plan = m.plan!;
  const [rulesOpen, setRulesOpen] = useState(false);
  const [advOpen, setAdvOpen] = useState(m.advOpen);
  const profile = [...planPorts(plan.tcp, "tcp"), ...planPorts(plan.udp, "udp")];
  const others = plan.foreign.filter((r) => !plan.conflicts.includes(r));
  const invalid = rowErrors(m.rows).some(Boolean);
  const minutes = (s: number) => t("gd.fw.plan.min", { n: s / 60 });
  const rules = (list: readonly string[], cf?: boolean) => (
    <ul className="fw-fr">
      {list.map((r) => (
        <li key={r} className={cf ? "cf" : undefined}>
          <code>{r}</code>
        </li>
      ))}
    </ul>
  );
  const toggle = (label: string) => (
    <button type="button" className="fw-lk" aria-expanded={rulesOpen} onClick={() => setRulesOpen((v) => !v)}>
      {rulesOpen ? t("gd.fw.plan.hide") : label}
    </button>
  );
  return (
    <div className="fw-plan">
      <div className="fw-ph">
        <b>{t("gd.fw.plan.title")}</b>
        <span>{t("gd.fw.plan.sub")}</span>
      </div>
      <div className="fw-pg">
        <div>
          <Li tone="ok" d={glyphs.terminal} title={t("gd.fw.plan.ssh")}>
            <Ports list={plan.ssh.map((x) => `${x}/tcp`)} />
            <p>{t("gd.fw.plan.sshNote")}</p>
          </Li>
          {profile.length > 0 && (
            <Li tone="ok" d={glyphs.host} title={t("gd.fw.plan.ports")}>
              <Ports list={profile} />
            </Li>
          )}
          {plan.web80 && (
            <Li tone="ok" d={paths.globe} title={t("gd.fw.plan.cert")}>
              <Ports list={["80/tcp"]} />
              <p>{t("gd.fw.plan.certNote")}</p>
            </Li>
          )}
          {plan.forward.length > 0 && (
            <Li tone="ok" d={glyphs.host} title={t("gd.fw.plan.forward")}>
              <p>{t("gd.fw.plan.forwardNote", { kinds: plan.forward.map((k) => (forwardText[k] ? t(forwardText[k]) : k)).join(", ") })}</p>
            </Li>
          )}
          <Li d={glyphs.plus} title={t("gd.fw.own")}>
            <p>{t("gd.fw.plan.ownNote")}</p>
            <Editor rows={m.rows} onRows={m.setRows} />
          </Li>
        </div>
        <div>
          <Li d={glyphs.lock} title={t("gd.fw.plan.rest")}>
            <p>{t("gd.fw.plan.restNote")}</p>
          </Li>
          {plan.foreign.length > 0 && (
            <Li tone={plan.conflicts.length ? "warn" : undefined} d={paths.rules} title={t("gd.fw.plan.foreign")}>
              {plan.conflicts.length ? (
                <>
                  {/* a rule that denies a port kept open is never folded away */}
                  <p>{t("gd.fw.plan.foreignConflict", { n: plan.foreign.length })}</p>
                  {rules(plan.conflicts, true)}
                  <p>{t("gd.fw.plan.conflictNote")}</p>
                  {rulesOpen && rules(others)}
                  {others.length > 0 && toggle(t("gd.fw.plan.showRest", { n: others.length }))}
                </>
              ) : (
                <>
                  <p>{t("gd.fw.plan.foreignN", { n: plan.foreign.length })}</p>
                  {rulesOpen && rules(plan.foreign)}
                  {toggle(t("gd.fw.plan.show"))}
                </>
              )}
            </Li>
          )}
          <Li tone={plan.sshReachable ? "ok" : "warn"} d={paths.signal} title={t("gd.fw.plan.probe")}>
            {plan.sshProbe && <Ports list={plan.sshProbe.split(" ")} />}
            <p>{t(plan.sshReachable ? "gd.fw.plan.probeOk" : "gd.fw.plan.probeNo")}</p>
          </Li>
        </div>
      </div>
      <div className="fw-adv">
        <Icon name="clock" />
        <span>{t("gd.fw.plan.rollback")}</span>
        <b>{minutes(m.rollback)}</b>
        {advOpen ? (
          <>
            <Segmented
              aria-label={t("gd.fw.plan.rollbackLabel")}
              value={String(m.rollback)}
              onValueChange={(v) => m.setRollback(Number(v))}
              options={rollbackChoices.map((s) => ({ value: String(s), label: minutes(s) }))}
            />
            <p>{t("gd.fw.plan.rollbackNote")}</p>
          </>
        ) : (
          <button type="button" className="fw-lk" aria-expanded={false} onClick={() => setAdvOpen(true)}>
            {t("gd.fw.change")}
          </button>
        )}
      </div>
      <div className="fw-pf">
        <span>{t("gd.fw.stepup")}</span>
        <Button disabled={m.busy.enable} onClick={m.closePlan}>
          {t("common.cancel")}
        </Button>
        <Button variant="primary" disabled={invalid || m.busy.enable} onClick={m.enable}>
          {m.busy.enable ? <Spinner /> : <Glyph d={shieldPlain} />}
          {t("gd.fw.enable")}
        </Button>
      </div>
    </div>
  );
}

/** A managed firewall: the owner's own ports, read or being edited, and the way out. */
function Managed({ m }: { m: Firewall }) {
  const t = useT();
  const list = m.status.exceptions;
  if (m.phase === "edit") {
    const invalid = rowErrors(m.rows).some(Boolean);
    const same = JSON.stringify(exceptionsOf(m.rows)) === JSON.stringify(list.map((e) => ({ protocol: e.protocol, from: e.from, to: e.to || e.from, note: e.note })));
    return (
      <div className="fw-plan">
        <div className="fw-ph">
          <b>{t("gd.fw.own")}</b>
        </div>
        <Li bare>
          <Editor rows={m.rows} onRows={m.setRows} />
          {/* removing or changing a saved port closes it the moment this is saved */}
          {closedBy(m.rows).map((port) => (
            <p key={port} className="fw-dl">
              <Icon name="warn" />
              <span>{t("gd.fw.ex.closes", { port: `⁦${port}⁩` })}</span>
            </p>
          ))}
        </Li>
        <div className="fw-pf">
          <span>{t("gd.fw.stepup")}</span>
          <Button disabled={m.busy.save} onClick={m.cancelEdit}>
            {t("common.cancel")}
          </Button>
          <Button variant="primary" disabled={invalid || same || m.busy.save} onClick={m.save}>
            {m.busy.save && <Spinner />}
            {t("common.save")}
          </Button>
        </div>
      </div>
    );
  }
  return (
    <>
      <div className="fw-plan">
        <div className="fw-ph">
          <b>{t("gd.fw.own")}</b>
          <span className="mono">{t("gd.fw.ex.count", { n: list.length, max: maxExceptions })}</span>
          {m.owner && (
            <Button size="sm" onClick={m.startEdit}>
              {t("gd.fw.change")}
            </Button>
          )}
        </div>
        {list.length > 0 && (
          <Li bare>
            <ul className="fw-exl">
              {list.map((e) => (
                <li key={exceptionText(e)}>
                  <span className="fw-pt">{exceptionText(e)}</span>
                  <span>{e.note}</span>
                </li>
              ))}
            </ul>
          </Li>
        )}
      </div>
      {m.owner ? (
        <div className="fw-wa">
          <button type="button" className="fw-lk" onClick={() => m.askDisable(true)}>
            {t("gd.fw.stop")}
          </button>
        </div>
      ) : (
        <Why icon="eye">{t("gd.fw.ownerOnly")}</Why>
      )}
    </>
  );
}

/** "Stop managing the firewall": what is now and what comes back, then the step-up. */
function StopDialog({ m }: { m: Firewall }) {
  const t = useT();
  return (
    <Modal
      open={m.disabling}
      onOpenChange={(open) => !open && !m.busy.disable && m.askDisable(false)}
      title={t("gd.fw.stop.title")}
      closeLabel={t("common.cancel")}
      footer={
        <>
          <span className="me-auto text-xs text-muted">{t("gd.fw.stepup")}</span>
          <Button disabled={m.busy.disable} onClick={() => m.askDisable(false)}>
            {t("common.cancel")}
          </Button>
          <Button disabled={m.busy.disable} onClick={m.disable}>
            {m.busy.disable && <Spinner />}
            {t("gd.fw.stop")}
          </Button>
        </>
      }
    >
      <p className="fw-dlg-p">{t("gd.fw.stop.body")}</p>
      <div className="fw-cmp">
        <div>
          <span>{t("gd.fw.stop.now")}</span>
          <b>{t("gd.fw.stop.nowValue")}</b>
        </div>
        <div>
          <span>{t("gd.fw.stop.then")}</span>
          <b>{t("gd.fw.stop.thenValue")}</b>
        </div>
      </div>
    </Modal>
  );
}
