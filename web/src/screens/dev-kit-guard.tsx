import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { ConfirmWindow, StepUpProvider } from "@/components/step-up";
import { SectionLabel } from "@/components/ui/bits";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { DoctorStatus } from "@/gen/mistgate/admin/v1/health_pb";
import { isLang, setLang, useT } from "@/i18n";
import { firewallKey, FirewallState, type FwPlan, type FwStatus } from "@/lib/firewall";
import { doctorQuery } from "@/lib/health";
import { meQuery } from "@/lib/session";
import { GuardCard } from "@/screens/node/guard";
import type { FirewallSeed } from "@/screens/node/guard-firewall";

// Development only, /dev-kit?only=guard: a node's Protection card (Server tab, issue #82) in each state, on made-up doctor reports
// and firewall answers. First the 15 states of the firewall flow as the board numbers them (PnFw: offer, plan, plan with remarks,
// step-up, waiting, nothing to check from, done, managed, own ports, stop managing, rolling back, rolled back, cannot enable,
// errors, read-only; the last three in each of their variants), then what the card read before the flow: UFW that keeps people
// from profile ports, the SSH guard missing, nft missing, an agent older than the checks. ?lang=ru|fa|zh|tr. The two states that
// are windows over the page (step-up, stop managing) open alone: ?only=guard&scene=<id>.

const query = new URLSearchParams(location.search);
const wantedLang = query.get("lang");
if (isLang(wantedLang)) setLang(wantedLang);
const only = query.get("scene");

const now = Math.floor(Date.now() / 1000);
const item = (id: string, status: DoctorStatus, code: string, params: Record<string, string> = {}, over: Record<string, unknown> = {}) => ({
  id, status, titleKey: `doctor.${id}.title`, detail: code, params, whyKey: status === DoctorStatus.WARN ? `health.doctor.${id}.why${params.hint ? `.${params.hint}` : ""}` : "",
  fixId: "", measuredUnix: now - 240, detailCode: `${id}.${code}`, acceptedUnix: 0, acceptedBy: "", acceptedByName: "", ...over,
});
const ports = "443/tcp,8443/udp,20000-30000/udp";
const sshOn = item("ssh_guard", DoctorStatus.OK, "on", { ports: "22,2222" });
const ufw = item("host_firewall", DoctorStatus.OK, "ufw", { policy: "deny", ours: "3", foreign: "4", ports });
// the reports the flow starts from and ends at
const off = item("host_firewall", DoctorStatus.OK, "off", { ports, ufw: "1" });
const managed = item("host_firewall", DoctorStatus.OK, "managed", { policy: "deny", ours: "8", foreign: "4", ports, managed: "1" });

const own = [
  { protocol: "tcp", from: 8080, to: 8080, note: "мой веб-сервер" },
  { protocol: "udp", from: 5000, to: 5010, note: "игровой сервер" },
];
const st = (state: FirewallState, over: Partial<FwStatus> = {}): FwStatus => ({ state, armedUntilUnix: 0, rolledBackUnix: 0, sshProbe: "", sshReachable: false, confirmed: false, sshError: "", exceptions: [], ...over });
const probe = "203.0.113.7:22,2222";
const waiting = st(FirewallState.WAITING, { armedUntilUnix: now + 161, total: 180, sshProbe: probe });
const managedNow = st(FirewallState.MANAGED, { exceptions: own });
const plan: FwPlan = {
  refusal: "", ufwEnabled: false, policy: "allow", ssh: [22, 2222], tcp: ["443"], udp: ["8443", "20000:30000"], web80: true,
  foreign: ["allow 51820/udp", "allow from 198.51.100.0/24", "deny 25/tcp", "limit 2222/tcp"], conflicts: [], forward: ["awg", "relay"], exceptions: [], sshProbe: probe, sshReachable: true,
};
const planRows = [
  { id: 0, protocol: "tcp" as const, port: "8080", note: "мой веб-сервер" },
  { id: 1, protocol: "udp" as const, port: "5000-5010", note: "игровой сервер" },
];
const planSeed: FirewallSeed = { view: "plan", plan, rows: planRows };

type Scene = { id: string; title: string; items: unknown[]; node?: Record<string, unknown>; role?: Role; status?: FwStatus; firewall?: FirewallSeed; /** A window over the page: shown only alone. */ window?: "stepup" | "stop" };
const scenes: Scene[] = [
  { id: "fw-offer", title: "1 Offer: UFW is installed and off, Mistgate can close the extra ports", items: [off, sshOn], firewall: {} },
  { id: "fw-plan", title: "2 Plan: what stays open, what closes, the owner's own ports, the rollback time", items: [off, sshOn], firewall: planSeed },
  {
    id: "fw-plan-warn",
    title: "3 Plan with remarks: a rule denies a profile port, SSH does not answer from outside, four rows of the editor are wrong",
    items: [off, sshOn],
    firewall: {
      view: "plan",
      advOpen: true,
      plan: { ...plan, foreign: ["deny 8443/udp", "allow 51820/udp", "allow from 198.51.100.0/24", "deny 25/tcp"], conflicts: ["deny 8443/udp"], sshReachable: false },
      rows: [
        planRows[0]!,
        { id: 1, protocol: "udp", port: "5010-5000", note: "игровой сервер" },
        { id: 2, protocol: "tcp", port: "70000", note: "" },
        { id: 3, protocol: "tcp", port: "8080", note: "" },
        { id: 4, protocol: "udp", port: "51820", note: "запасной туннель для домашнего роутера на даче, не удалять" },
      ],
    },
  },
  { id: "fw-stepup", title: "4 Step-up: Enable asks to confirm the sign-in", items: [off, sshOn], firewall: planSeed, window: "stepup" },
  { id: "fw-waiting", title: "5 Waiting for SSH: the node counts down, the panel checks from outside every 10 s", items: [managed, sshOn], status: waiting, firewall: {} },
  { id: "fw-no-checker", title: "6 Nothing to check from outside: the owner's confirm is the main button", items: [managed, sshOn], status: { ...waiting, sshError: "no_checker" }, firewall: {} },
  { id: "fw-done", title: "7 Done: SSH answered, the rollback is off (the wave plays once)", items: [managed, sshOn], status: { ...managedNow, confirmedAt: Date.now(), by: "auto" }, firewall: { plan } },
  { id: "fw-managed", title: "8 Managed: the facts, the owner's own ports, Stop managing", items: [managed, sshOn], status: managedNow, firewall: { plan } },
  {
    id: "fw-edit",
    title: "9 Own ports: a saved one struck out closes at once when saved",
    items: [managed, sshOn],
    status: managedNow,
    firewall: { view: "edit", plan, rows: [{ ...planRows[0]!, orig: "8080/tcp", del: true }, { ...planRows[1]!, orig: "5000-5010/udp" }] },
  },
  { id: "fw-stop", title: "10 Stop managing: what is now and what comes back", items: [managed, sshOn], status: managedNow, firewall: { view: "disable", plan }, window: "stop" },
  { id: "fw-rolling", title: "11 Rolling back: the time ran out, the node has not reported yet", items: [managed, sshOn], status: st(FirewallState.ROLLING_BACK, { armedUntilUnix: now - 4 }), firewall: {} },
  { id: "fw-rolled", title: "12 Rolled back: nobody confirmed SSH in time", items: [off, sshOn], status: st(FirewallState.ROLLED_BACK, { rolledBackUnix: now - 600 }), firewall: {} },
  { id: "fw-no-ufw", title: "13 Cannot enable: no UFW on the server", items: [item("host_firewall", DoctorStatus.OK, "off", { ports }), sshOn], firewall: {} },
  { id: "fw-firewalld", title: "13 Cannot enable: firewalld runs, Mistgate does not edit it, so the card gives the command", items: [item("host_firewall", DoctorStatus.OK, "firewalld", { ports }), sshOn], firewall: {} },
  { id: "fw-closed", title: "13 Cannot enable: UFW is on already and drops what no rule allows", items: [ufw, sshOn], firewall: {} },
  { id: "fw-no-ssh-port", title: "13 Cannot enable: the SSH port is unknown", items: [off, sshOn], firewall: { refusal: "no_ssh_port" } },
  {
    id: "fw-ssh-denied",
    title: "13 Cannot enable: UFW lets everything in, and one of its rules denies SSH",
    items: [item("host_firewall", DoctorStatus.OK, "ufw", { policy: "allow", ours: "0", foreign: "4", ports }), sshOn],
    firewall: { refusal: "ssh_denied", rules: ["deny 22/tcp"] },
  },
  { id: "fw-offline", title: "14 Error: the node is offline", items: [off, sshOn], firewall: { error: "node_offline" } },
  { id: "fw-old-agent", title: "14 Error: the agent is older than firewall management", items: [off, sshOn], firewall: { error: "agent_too_old" } },
  { id: "fw-stale", title: "14 Error: another enable started while the owner was looking", items: [managed, sshOn], status: waiting, firewall: { problem: "stale" } },
  { id: "fw-gone", title: "14 Error: the rollback ran before the confirm arrived", items: [off, sshOn], firewall: { problem: "gone" } },
  { id: "fw-ro-off", title: "15 Read-only: the firewall is off, only the owner can enable", items: [off, sshOn], role: Role.READONLY },
  {
    id: "fw-ro-managed",
    title: "15 Read-only: a managed firewall, as the doctor's report has it",
    items: [item("host_firewall", DoctorStatus.OK, "managed", { policy: "deny", ours: "8", foreign: "4", ports, managed: "1", exceptions_json: JSON.stringify(own) }), sshOn],
    role: Role.READONLY,
  },
  {
    id: "guard-blocks",
    title: "UFW keeps people from two profile ports: one denied by someone's rule, the hop range never opened",
    items: [item("host_firewall", DoctorStatus.WARN, "ufw_blocks", { policy: "deny", ours: "1", foreign: "3", ports, denied: "8443/udp", closed: "20000-30000/udp", blocked: "8443/udp,20000-30000/udp" }), sshOn],
    firewall: {},
  },
  { id: "guard-ssh-off", title: "The SSH guard is gone: the owner restores the base settings", items: [ufw, item("ssh_guard", DoctorStatus.WARN, "off", {}, { fixId: "apply_baseline" })], firewall: {} },
  {
    id: "guard-no-nft",
    title: "No nft on the server: the nftables check's install brings the guard back",
    items: [ufw, item("ssh_guard", DoctorStatus.WARN, "no_nft", { hint: "no_nft" }), item("nftables", DoctorStatus.WARN, "missing", {}, { fixId: "install_nftables" })],
    firewall: {},
  },
  { id: "guard-old", title: "An agent older than the checks", items: [item("disk_space", DoctorStatus.OK, "ok")] },
];

function Shot({ scene, children }: { scene: Scene; children: ReactNode }) {
  const [qc] = useState(() => {
    const client = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false, refetchOnWindowFocus: false, refetchInterval: false } } });
    client.setQueryData(meQuery.queryKey, { admin: { id: "adm_1", login: "owner", role: scene.role ?? Role.OWNER }, edition: "vps", unavailable: [] } as never);
    client.setQueryData(doctorQuery("nod_de1").queryKey, {
      nowUnix: now,
      nodes: [{ nodeId: "nod_de1", nodeName: "de1", agentSupported: true, hasReport: true, receivedUnix: now - 240, ageS: 240, stale: false, items: scene.items, agentVersion: "", lastSeenUnix: now, ...scene.node }],
    } as never);
    // the node's own word, so nothing here asks a panel that is not there
    if (scene.role === undefined) client.setQueryData(firewallKey("nod_de1"), scene.status ?? st(FirewallState.OFF));
    return client;
  });
  return (
    <section data-shot={scene.id} className="flex w-full max-w-[920px] flex-col gap-3">
      <SectionLabel>{scene.title}</SectionLabel>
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

const nothing = () => {};

export function GuardKit() {
  const t = useT();
  const shown = scenes.filter((s) => (only ? s.id === only : true));
  return (
    <div className="flex flex-col items-start gap-10">
      {shown.map((s) =>
        s.window && !only ? (
          <a key={s.id} className="text-[13px] text-sec underline" href={`?only=guard&scene=${s.id}${wantedLang ? `&lang=${wantedLang}` : ""}`}>
            {s.title} (a window: opens alone)
          </a>
        ) : (
          <Shot key={s.id} scene={s}>
            <GuardCard nodeId="nod_de1" nodeName="de1" firewall={s.firewall} />
            {s.window === "stepup" && <ConfirmWindow view="idle" what={t("gd.fw.what.enable", { node: "de1" })} code="" onCode={nothing} canKey canCode onKey={nothing} onSubmitCode={nothing} onSwap={nothing} onCancel={nothing} />}
          </Shot>
        ),
      )}
    </div>
  );
}
