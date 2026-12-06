import { useQuery } from "@tanstack/react-query";
import { Fragment } from "react";
import { CopyButton } from "@/components/copy-button";
import { Button } from "@/components/ui/button";
import { Pending, QueryError } from "@/components/ui/query-error";
import { StatusPill, type StatusKind } from "@/components/ui/status";
import { DoctorStatus } from "@/gen/mistgate/admin/v1/health_pb";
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
import { Facts, SvCard, SvCode, SvRow } from "./server-parts";

// Node -> Server -> Protection (issue #82): what keeps the server safe, as one card. The words come from the doctor's own report
// (host_firewall and ssh_guard, internal/node/doctor/checks_guard.go), so nothing here calls the node except "Run again": the
// firewall (UFW, firewalld or none, its incoming policy, how many rules are Mistgate's and how many someone else's, and the profile
// ports it keeps people from) and the agent's SSH guard (the ports it limits, or why it does not work and the fix that brings it back).
// The card only reads: managing the firewall from the panel is the second step of #82.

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

/** The result's code without the check's prefix ("ufw", "off"); "" for a skipped check or an agent that sent no code. */
const codeOf = (i: DoctorItem | undefined) => (i && i.status !== DoctorStatus.SKIP ? i.detailCode.slice(i.detailCode.indexOf(".") + 1) : "");

const listOf = (s: string | undefined) => (s ? s.split(",").filter(Boolean) : []);

/** Ports as they read in a sentence: "443/tcp, 8443/udp", kept left to right inside a Persian one. */
const portsText = (s: string | undefined) => `⁦${listOf(s).join(", ")}⁩`;

/** A list of ports as a value: each one whole on its line ("20000-30000/udp" never breaks at its dash). */
function PortList({ ports }: { ports: string }) {
  const list = listOf(ports);
  return (
    <span dir="ltr">
      {list.map((p, i) => (
        <Fragment key={p}>
          <span className="whitespace-nowrap">{p}</span>
          {i < list.length - 1 && ", "}
        </Fragment>
      ))}
    </span>
  );
}

/** What firewalld needs to let people in on the profile ports (Mistgate never edits it). */
export const firewalldCommand = (ports: string) =>
  `firewall-cmd --permanent ${listOf(ports)
    .map((p) => `--add-port=${p}`)
    .join(" ")} && firewall-cmd --reload`;

type Verdict = { tone: "ok" | "warn" | "idle"; d: string; title: MessageKey; sub: string };

function useVerdict(nd: Plain<NodeDoctor> | undefined, fw: DoctorItem | undefined, ssh: DoctorItem | undefined): Verdict {
  const t = useT();
  const fmt = useFmt();
  const fwCode = codeOf(fw);
  const sshCode = codeOf(ssh);
  if (!fw && !ssh) return { tone: "idle", d: shieldPlain, title: "gd.v.unknown", sub: nd?.agentSupported && !nd.hasReport ? t("gd.v.wait") : t("gd.v.old") };
  if (fw && isIssue(fw)) return { tone: "warn", d: glyphs.warn, title: "gd.v.blocked", sub: t("gd.v.blockedSub", { ports: portsText(fw.params.blocked) }) };
  if (ssh && isIssue(ssh)) return { tone: "warn", d: glyphs.warn, title: "gd.v.ssh", sub: itemDetail(t, ssh, itemParams(t, fmt, ssh)) ?? ssh.detail };
  if (fwCode === "off" && sshCode === "on") return { tone: "idle", d: shieldPlain, title: "gd.v.open", sub: t("gd.v.openSub") };
  if (sshCode === "on" && (fwCode === "ufw" || fwCode === "managed" || fwCode === "ufw_blocks"))
    return { tone: "ok", d: shieldCheck, title: "gd.v.ok", sub: t("gd.v.okUfw") };
  if (sshCode === "on" && fwCode === "firewalld") return { tone: "ok", d: shieldCheck, title: "gd.v.ok", sub: t("gd.v.okFirewalld") };
  const facts = [fw, ssh].filter((i): i is DoctorItem => !!i).map((i) => itemDetail(t, i, itemParams(t, fmt, i)) ?? i.detail);
  return { tone: "idle", d: shieldPlain, title: "gd.v.unread", sub: facts.join(" · ") };
}

/** "Protection" of a node: absent for a retired node (the page does not show the section). */
export function GuardCard({ nodeId, nodeName, seed }: { nodeId: string; nodeName: string; /** The dev kit opens the fix window. */ seed?: FixSeed }) {
  const q = useQuery(doctorQuery(nodeId));
  const flow = useFixFlow({ seed });
  if (q.isPending) return <Pending />;
  if (q.isError) return <QueryError error={q.error} onRetry={() => void q.refetch()} />;
  const nd = q.data.nodes.find((n) => n.nodeId === nodeId);
  return (
    <>
      <GuardBody nd={nd} nodeId={nodeId} nodeName={nodeName} flow={flow} now={q.data.nowUnix} />
      {flow.modal}
    </>
  );
}

function GuardBody({ nd, nodeId, nodeName, flow, now }: { nd: Plain<NodeDoctor> | undefined; nodeId: string; nodeName: string; flow: FixFlow; now: number }) {
  const t = useT();
  const fmt = useFmt();
  const can = useCan();
  const run = useRunDoctor(nodeId);
  const { fw, ssh } = guardItems(nd);
  const v = useVerdict(nd, fw, ssh);
  const target = (item: DoctorItem | undefined): FixTarget | null => {
    const fix = item && isIssue(item) ? itemFix(item) : null;
    return fix && item ? { ...fix, nodeId, nodeName, item, key: `${nodeId}/${item.id}/` } : null;
  };
  // no nft: the nftables check offers the install when the agent can do it; the SSH guard comes back at the next sweep
  const nftItem = nd?.items.find((i) => i.id === "nftables");
  const reported = !!(fw || ssh);
  return (
    <SvCard className={cx("sv-os sv-guard", v.tone)} aria-label={t("gd.title")}>
      <div className="sv-oh">
        <span className={cx("dr-ic", v.tone !== "ok" && v.tone)} aria-hidden>
          <Glyph d={v.d} size={24} stroke={1.5} />
        </span>
        <div className="dr-h">
          <h3>{t(v.title)}</h3>
          <span>{v.sub}</span>
        </div>
      </div>
      {fw && <FirewallPart item={fw} />}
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

function FirewallPart({ item }: { item: DoctorItem }) {
  const t = useT();
  const fmt = useFmt();
  const code = codeOf(item);
  const p = item.params;
  const policy: Policy = p.policy === "allow" || p.policy === "reject" ? p.policy : "deny";
  const pill = fwPill[code] ?? { kind: "off" as const, label: "gd.fw.state.unreadable" as const };
  const ufw = code === "ufw" || code === "managed" || code === "ufw_blocks";
  const hint =
    code === "ufw_blocks" && isIssue(item)
      ? itemWhy(t, item, itemParams(t, fmt, item)) || t("gd.fw.ufw", { policy: t(policyWord[policy]) })
      : ufw
        ? policy === "allow"
          ? t("gd.fw.ufwOpen")
          : t("gd.fw.ufw", { policy: t(policyWord[policy]) })
        : code === "off"
          ? t("gd.fw.off")
          : code === "firewalld"
            ? t("gd.fw.firewalld")
            : code === "unreadable"
              ? t("gd.fw.unreadable")
              : item.detail;
  const ports = p.ports ? <PortList ports={p.ports} /> : t("gd.f.noPorts");
  const facts = ufw
    ? [
        { l: t("gd.f.policy"), v: t(policyFact[policy]), key: "policy" },
        { l: t("gd.f.ours"), v: fmt.num(Number(p.ours ?? 0)), key: "ours" },
        { l: t("gd.f.foreign"), v: fmt.num(Number(p.foreign ?? 0)), key: "foreign" },
        { l: t("gd.f.ports"), v: ports, mono: !!p.ports, key: "ports" },
        ...(p.blocked ? [{ l: t("gd.f.blocked"), v: <PortList ports={p.blocked} />, mono: true, tone: "warn" as const, key: "blocked" }] : []),
      ]
    : code === "off" || code === "firewalld"
      ? [{ l: t("gd.f.ports"), v: ports, mono: !!p.ports, key: "ports" }]
      : [];
  return (
    <>
      <SvRow title={t("doctor.host_firewall.title")} hint={hint}>
        <span className="justify-self-start">
          <StatusPill sm kind={pill.kind} label={t(pill.label)} />
        </span>
      </SvRow>
      {facts.length > 0 && <Facts className="sv-facts" items={facts} />}
      {code === "firewalld" && p.ports && (
        <SvCode command={firewalldCommand(p.ports)} note={t("gd.fw.firewalldNote")}>
          <CopyButton value={firewalldCommand(p.ports)} />
        </SvCode>
      )}
    </>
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
