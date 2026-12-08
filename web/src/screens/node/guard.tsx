import { useQuery } from "@tanstack/react-query";
import { CopyButton } from "@/components/copy-button";
import { Flourish } from "@/components/fx/flourish";
import { Button } from "@/components/ui/button";
import { Pending, QueryError } from "@/components/ui/query-error";
import { StatusPill, type StatusKind } from "@/components/ui/status";
import { Spinner } from "@/components/windows";
import { useT } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { cx } from "@/lib/cx";
import { itemDetail, itemParams } from "@/lib/doctor-detail";
import { useFmt } from "@/lib/format";
import { doctorQuery, isIssue, itemFix, itemWhy, useCan, type DoctorItem } from "@/lib/health";
import type { Plain } from "@/lib/plain";
import type { NodeDoctor } from "@/gen/mistgate/admin/v1/health_pb";
import { useRunDoctor } from "@/screens/health/doctor-parts";
import { FixControl, useFixFlow, type FixFlow, type FixSeed, type FixTarget } from "@/screens/health/fix";
import { Glyph, glyphs } from "@/screens/overview-parts";
import { codeOf, firewallHead, FirewallPart, listOf, useFirewall, type FirewallSeed } from "./guard-firewall";
import { SvCard, SvCode, SvRow } from "./server-parts";

// Node -> Server -> Protection (issue #82): what keeps the server safe, as one card. The words come from the doctor's own report
// (host_firewall and ssh_guard, internal/node/doctor/checks_guard.go): the firewall (UFW, firewalld or none, its incoming policy,
// how many rules are Mistgate's and how many someone else's, and the profile ports it keeps people from) and the agent's SSH guard
// (the ports it limits, or why it does not work and the fix that brings it back). The firewall block is also where the owner closes
// the server with UFW and manages it afterwards: guard-firewall.tsx.

const shieldPlain = "M12 3l7 3v5c0 4.5-3 8-7 10-4-2-7-5.5-7-10V6z";
const shieldCheck = `${shieldPlain}M9 12l2 2 4-4`;

export const guardChecks = ["host_firewall", "ssh_guard"] as const;

/** The two items of a node's report (undefined: the agent does not send that check). */
export function guardItems(nd: Plain<NodeDoctor> | undefined) {
  return { fw: nd?.items.find((i) => i.id === "host_firewall"), ssh: nd?.items.find((i) => i.id === "ssh_guard") };
}

/** Whether the Protection section wants a look (the menu's "!"): one of its checks warns and nobody accepted that as normal. */
export const guardNeedsLook = (nd: Plain<NodeDoctor> | undefined) => {
  const { fw, ssh } = guardItems(nd);
  return (fw ? isIssue(fw) : false) || (ssh ? isIssue(ssh) : false);
};

/** Ports as they read in a sentence: "443/tcp, 8443/udp", kept left to right inside a Persian one. */
const portsText = (s: string | undefined) => `\u2066${listOf(s).join(", ")}\u2069`;

/** `run`: something is being changed, a ring turns in place of the shield. */
type Verdict = { tone: "ok" | "warn" | "idle" | "run"; d: string; title: MessageKey; sub: string };

function useVerdict(nd: Plain<NodeDoctor> | undefined, fw: DoctorItem | undefined, ssh: DoctorItem | undefined): Verdict {
  const t = useT();
  const fmt = useFmt();
  const fwCode = codeOf(fw);
  const sshCode = codeOf(ssh);
  if (!fw && !ssh) return { tone: "idle", d: shieldPlain, title: "gd.v.unknown", sub: nd?.agentSupported && !nd.hasReport ? t("gd.v.wait") : t("gd.v.old") };
  if (fw && isIssue(fw)) return { tone: "warn", d: glyphs.warn, title: "gd.v.blocked", sub: t("gd.v.blockedSub", { ports: portsText(fw.params.blocked) }) };
  if (ssh && isIssue(ssh)) return { tone: "warn", d: glyphs.warn, title: "gd.v.ssh", sub: itemDetail(t, ssh, itemParams(t, fmt, ssh)) ?? ssh.detail };
  if (fwCode === "off" && sshCode === "on") return { tone: "idle", d: shieldPlain, title: "gd.v.open", sub: t("gd.v.openSub") };
  // UFW that lets in everything no rule denies closes nothing: not "protected"
  if (fwCode === "ufw" && sshCode === "on" && fw?.params.policy === "allow" && fw.params.managed !== "1") return { tone: "idle", d: shieldPlain, title: "gd.v.openUfw", sub: t("gd.v.openSub") };
  if (sshCode === "on" && (fwCode === "ufw" || fwCode === "managed" || fwCode === "ufw_blocks"))
    return { tone: "ok", d: shieldCheck, title: "gd.v.ok", sub: t("gd.v.okUfw") };
  if (sshCode === "on" && fwCode === "firewalld") return { tone: "ok", d: shieldCheck, title: "gd.v.ok", sub: t("gd.v.okFirewalld") };
  const facts = [fw, ssh].filter((i): i is DoctorItem => !!i).map((i) => itemDetail(t, i, itemParams(t, fmt, i)) ?? i.detail);
  return { tone: "idle", d: shieldPlain, title: "gd.v.unread", sub: facts.join(" · ") };
}

/** "Protection" of a node: absent for a retired node (the page does not show the section). */
export function GuardCard({
  nodeId,
  nodeName,
  seed,
  firewall,
}: {
  nodeId: string;
  nodeName: string;
  /** The dev kit opens the fix window. */
  seed?: FixSeed;
  /** The dev kit opens the firewall block in a state of its flow. */
  firewall?: FirewallSeed;
}) {
  const q = useQuery(doctorQuery(nodeId));
  const flow = useFixFlow({ seed });
  if (q.isPending) return <Pending />;
  if (q.isError) return <QueryError error={q.error} onRetry={() => void q.refetch()} />;
  const nd = q.data.nodes.find((n) => n.nodeId === nodeId);
  return (
    <>
      <GuardBody nd={nd} nodeId={nodeId} nodeName={nodeName} flow={flow} now={q.data.nowUnix} firewall={firewall} />
      {flow.modal}
    </>
  );
}

function GuardBody({ nd, nodeId, nodeName, flow, now, firewall }: { nd: Plain<NodeDoctor> | undefined; nodeId: string; nodeName: string; flow: FixFlow; now: number; firewall?: FirewallSeed }) {
  const t = useT();
  const fmt = useFmt();
  const can = useCan();
  const run = useRunDoctor(nodeId);
  const { fw, ssh } = guardItems(nd);
  const report = useVerdict(nd, fw, ssh);
  // the firewall changed under the report: the doctor looks again, quietly (the dev kit has no node to ask)
  const m = useFirewall(nodeId, nodeName, fw, { seed: firewall, onChanged: firewall ? undefined : () => run.mutate() });
  const head = firewallHead(m);
  // a warning of the report (the SSH guard is gone) is not covered by "the firewall is on"
  const v: Verdict = head && !(head.tone === "ok" && report.tone === "warn") ? { tone: head.tone, d: shieldCheck, title: head.title, sub: t(head.sub) } : report;
  const target = (item: DoctorItem | undefined): FixTarget | null => {
    const fix = item && isIssue(item) ? itemFix(item) : null;
    return fix && item ? { ...fix, nodeId, nodeName, item, key: `${nodeId}/${item.id}/` } : null;
  };
  // no nft: the nftables check offers the install when the agent can do it; the SSH guard comes back at the next sweep
  const nftItem = nd?.items.find((i) => i.id === "nftables");
  const reported = !!(fw || ssh);
  return (
    <SvCard className={cx("sv-os sv-guard", v.tone)} aria-label={t("gd.title")}>
      {m.phase === "done" && <Flourish x={48} y={44} />}
      <div className="sv-oh">
        <span className={cx("dr-ic", v.tone !== "ok" && v.tone)} aria-hidden>
          {v.tone === "run" ? <Spinner className="size-[18px]" /> : <Glyph d={v.d} size={24} stroke={1.5} />}
        </span>
        <div className="dr-h">
          <h3>{t(v.title)}</h3>
          <span>{v.sub}</span>
        </div>
      </div>
      {fw && <FirewallPart item={fw} sshPorts={codeOf(ssh) === "on" ? (ssh?.params.ports ?? "") : ""} m={m} />}
      {ssh && <SSHGuardPart item={ssh} target={target(ssh) ?? (codeOf(ssh) === "no_nft" ? target(nftItem) : null)} flow={flow} />}
      {nd && (reported || can.run) && (
        <div className="sv-foot">
          <span>
            {nd.hasReport ? t("hl.doctor.checkedAgo", { ago: fmt.ago(nd.receivedUnix || now) }) : ""}
            {nd.stale && <span className="block text-[12px] text-muted">{t("hl.doctor.stale", { age: fmt.ago(nd.receivedUnix) })}</span>}
          </span>
          {can.run && nd.agentSupported && (
            <Button variant="secondary" size="sm" disabled={run.isPending} onClick={() => run.mutate()}>
              {run.isPending ? t("hl.doctor.rerunning") : t("hl.doctor.rerun")}
            </Button>
          )}
        </div>
      )}
    </SvCard>
  );
}

const sshPill: Record<string, { kind: StatusKind; label: MessageKey }> = {
  on: { kind: "ok", label: "gd.ssh.state.on" },
  off: { kind: "warn", label: "gd.ssh.state.off" },
  no_nft: { kind: "warn", label: "gd.ssh.state.no_nft" },
};

function SSHGuardPart({ item, target, flow }: { item: DoctorItem; target: FixTarget | null; flow: FixFlow }) {
  const t = useT();
  const fmt = useFmt();
  const can = useCan();
  const code = codeOf(item);
  const issue = isIssue(item);
  const ports = item.params.ports ?? "";
  const hint = issue ? itemWhy(t, item, itemParams(t, fmt, item)) || t("gd.ssh.hint") : code === "unreadable" ? t("gd.ssh.unreadable") : t("gd.ssh.hint");
  const pill = sshPill[code] ?? { kind: "off" as const, label: "gd.ssh.state.unreadable" as const };
  return (
    <>
      <SvRow
        title={t("doctor.ssh_guard.title")}
        hint={
          code === "on" && ports ? (
            <>
              {hint}
              <span className="mt-1 block">{t("gd.ssh.ports", { ports: portsText(ports) })}</span>
            </>
          ) : (
            hint
          )
        }
      >
        {target && (can.fix || flow.phase(target.key) !== "idle") ? <FixControl flow={flow} target={target} /> : (
          <span className="justify-self-start">
            <StatusPill sm kind={pill.kind} label={t(pill.label)} />
          </span>
        )}
      </SvRow>
      {issue && code === "no_nft" && !target && (
        <SvCode command="apt-get install -y nftables" note={t("gd.fw.firewalldNote")}>
          <CopyButton value="apt-get install -y nftables" />
        </SvCode>
      )}
    </>
  );
}
