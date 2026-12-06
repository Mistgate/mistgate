import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { StepUpProvider } from "@/components/step-up";
import { SectionLabel } from "@/components/ui/bits";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { DoctorStatus } from "@/gen/mistgate/admin/v1/health_pb";
import { isLang, setLang } from "@/i18n";
import { doctorQuery } from "@/lib/health";
import { meQuery } from "@/lib/session";
import { GuardCard } from "@/screens/node/guard";

// Development only, /dev-kit?only=guard: a node's Protection card (Server tab, issue #82) in each state, on made-up doctor reports:
// UFW with the profile ports open, UFW that keeps people from two of them, firewalld (with the command), no firewall at all, the SSH
// guard missing (the owner's fix), nft missing (the nftables install), and an agent older than the checks. ?lang=ru|fa|zh|tr.

const wantedLang = new URLSearchParams(location.search).get("lang");
if (isLang(wantedLang)) setLang(wantedLang);

const now = Math.floor(Date.now() / 1000);
const item = (id: string, status: DoctorStatus, code: string, params: Record<string, string> = {}, over: Record<string, unknown> = {}) => ({
  id, status, titleKey: `doctor.${id}.title`, detail: code, params, whyKey: status === DoctorStatus.WARN ? `health.doctor.${id}.why${params.hint ? `.${params.hint}` : ""}` : "",
  fixId: "", measuredUnix: now - 240, detailCode: `${id}.${code}`, acceptedUnix: 0, acceptedBy: "", acceptedByName: "", ...over,
});
const ports = "443/tcp,8443/udp,20000-30000/udp";
const sshOn = item("ssh_guard", DoctorStatus.OK, "on", { ports: "22,2222" });
const ufw = item("host_firewall", DoctorStatus.OK, "ufw", { policy: "deny", ours: "3", foreign: "4", ports });
const scenes: { id: string; title: string; items: unknown[]; node?: Record<string, unknown> }[] = [
  { id: "guard-ufw", title: "UFW drops what no rule allows, the profile ports are open; the SSH guard limits 22 and 2222", items: [ufw, sshOn] },
  {
    id: "guard-blocks",
    title: "UFW keeps people from two profile ports: one denied by someone's rule, the hop range never opened",
    items: [item("host_firewall", DoctorStatus.WARN, "ufw_blocks", { policy: "deny", ours: "1", foreign: "3", ports, denied: "8443/udp", closed: "20000-30000/udp", blocked: "8443/udp,20000-30000/udp" }), sshOn],
  },
  { id: "guard-firewalld", title: "firewalld runs: Mistgate does not edit it, so the card gives the command", items: [item("host_firewall", DoctorStatus.OK, "firewalld", { ports }), sshOn] },
  { id: "guard-open", title: "No firewall: the profiles work, everything that listens is reachable", items: [item("host_firewall", DoctorStatus.OK, "off", { ports }), sshOn] },
  { id: "guard-ssh-off", title: "The SSH guard is gone: the owner restores the base settings", items: [ufw, item("ssh_guard", DoctorStatus.WARN, "off", {}, { fixId: "apply_baseline" })] },
  {
    id: "guard-no-nft",
    title: "No nft on the server: the nftables check's install brings the guard back",
    items: [ufw, item("ssh_guard", DoctorStatus.WARN, "no_nft", { hint: "no_nft" }), item("nftables", DoctorStatus.WARN, "missing", {}, { fixId: "install_nftables" })],
  },
  { id: "guard-old", title: "An agent older than the checks", items: [item("disk_space", DoctorStatus.OK, "ok")] },
];

const owner = { admin: { id: "adm_1", login: "owner", role: Role.OWNER }, edition: "vps", unavailable: [] };

function Shot({ id, title, items, node, children }: { id: string; title: string; items: unknown[]; node?: Record<string, unknown>; children: ReactNode }) {
  const [qc] = useState(() => {
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false, refetchOnWindowFocus: false, refetchInterval: false } } });
    client.setQueryData(meQuery.queryKey, owner as never);
    client.setQueryData(doctorQuery("nod_de1").queryKey, {
      nowUnix: now,
      nodes: [{ nodeId: "nod_de1", nodeName: "de1", agentSupported: true, hasReport: true, receivedUnix: now - 240, ageS: 240, stale: false, items, agentVersion: "", lastSeenUnix: now, ...node }],
    } as never);
    return client;
  });
  return (
    <section data-shot={id} className="flex w-full max-w-[760px] flex-col gap-3">
      <SectionLabel>{title}</SectionLabel>
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <StepUpProvider>
            <div className="sv" style={{ gridTemplateColumns: "minmax(0, 1fr)" }}>
              <div className="sv-main">{children}</div>
            </div>
          </StepUpProvider>
        </ToastProvider>
      </QueryClientProvider>
    </section>
  );
}

export function GuardKit() {
  return (
    <div className="flex flex-col items-start gap-10">
      {scenes.map((s) => (
        <Shot key={s.id} id={s.id} title={s.title} items={s.items} node={s.node}>
          <GuardCard nodeId="nod_de1" nodeName="de1" />
        </Shot>
      ))}
    </div>
  );
}
