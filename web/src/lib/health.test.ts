import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { AlertKind, AlertSeverity, CheckStatus, CountryVerdict, DoctorStatus } from "@/gen/mistgate/admin/v1/health_pb";
import { dictionaries, fill, langs, pickForm, type T } from "@/i18n";
import { en } from "@/i18n/en";
import { ru } from "@/i18n/ru";
import { zh } from "@/i18n/zh";
import { healthKind } from "./fleet";
import { factWords } from "./integrations";
import { makeFmt } from "./format";
import {
  alertFix,
  alertIsAbout,
  countryColumn,
  countryIn,
  countryLook,
  countryReason,
  alertTitle,
  alertWhy,
  barsOf,
  cellLook,
  checkError,
  doctorTotals,
  fixErrorText,
  fixLabel,
  fleetIssues,
  alertNetworks,
  groupAlerts,
  groupDoctor,
  groupFact,
  groupHistory,
  groupSeverity,
  groupTitle,
  networksByOperator,
  networkSources,
  networksShort,
  hasKey,
  isIssue,
  isLoud,
  isPeopleAlert,
  itemFix,
  itemTitle,
  itemWhy,
  listOf,
  lookup,
  manualSteps,
  muteChoices,
  peopleOrder,
  resolutionWord,
  restartConsequence,
  type Alert,
  type CheckCell,
  type CountryCheck,
  type DoctorItem,
  type NodeDoctor,
} from "./health";

const t = Object.assign((key: keyof typeof en, vars?: Record<string, string | number>) => fill(en[key], vars), { n: () => "" });
const tRu = Object.assign((key: keyof typeof en, vars?: Record<string, string | number>) => fill(ru[key], vars), { n: () => "" });
// with plurals, as useT() makes it
const plural = (dict: Record<string, string>, lang: string) =>
  Object.assign((key: string, vars?: Record<string, string | number>) => fill(dict[key]!, vars), {
    n: (key: string, count: number, vars?: Record<string, string | number>) => fill(pickForm(dict[key]!, count, lang), { n: count, ...vars }),
  }) as unknown as T;
const tPlural = plural(en, "en");
const tRuPlural = plural(ru, "ru");
const fmt = makeFmt("en", t as unknown as T);
const fmtRu = makeFmt("ru", tRu as unknown as T);
// the kinds the node checks and the integrations status raise (backend-checks-plan.md, PR0)
const nodeCheckKinds = ["ip_country_mismatch", "ip_service_flag_lost", "backup_failed", "admin_bot_down", "people_bot_down", "sub_host_down", "reach_source_down"];

const alert = (over: Partial<Alert> = {}): Alert => ({
  id: "alt_1",
  severity: AlertSeverity.WARNING,
  kind: AlertKind.CHECK_FAILED,
  nodeId: "nod_1",
  nodeName: "de1",
  subject: "",
  titleKey: "health.alert.check_failed.title",
  params: {},
  whyKey: "",
  firstSeenUnix: 100,
  openedUnix: 100,
  lastSeenUnix: 100,
  resolvedAtUnix: 0,
  resolution: "",
  mutedUntilUnix: 0,
  actions: [],
  ...over,
});

const item = (over: Partial<DoctorItem> = {}): DoctorItem => ({
  id: "disk_space",
  status: DoctorStatus.OK,
  titleKey: "doctor.disk_space.title",
  detail: "",
  detailCode: "",
  params: {},
  whyKey: "",
  fixId: "",
  measuredUnix: 1,
  acceptedUnix: 0,
  acceptedBy: "",
  acceptedByName: "",
  addressHidden: false,
  ...over,
});

const cell =(over: Partial<CheckCell> = {}): CheckCell => ({ deployed: true, inboundId: "inb_1", failStreak: 0, history: [], latencyHourMs: 0, responseHourMs: 0, connectHourMs: 0, udpSentHour: 0, udpLostHour: 0, nodeSentHour: 0, nodeLostHour: 0, daily: [], ...over });
const at = (status: CheckStatus, latencyMs = 0, errorCode = "") => ({ status, atUnix: 1, latencyMs, exitIp: "", exitCountry: "", errorCode, errorDetail: "", connectMs: 0, responseMs: 0, udpSent: 0, udpLost: 0, addressHidden: false });

describe("lookup", () => {
  it("fills the placeholders of a known key", () => {
    expect(lookup(t, "health.alert.check_failed.why.timeout", { profile: "hy2 · 443", port: 443 })).toContain("“hy2 · 443” does not complete the handshake on port 443");
  });
  it("falls back from an unknown variant to .unknown, then to the plain key, then to null", () => {
    expect(lookup(t, "health.alert.no_traffic.why.brand_new_code")).toBe(en["health.alert.no_traffic.why.unknown"]);
    expect(lookup(t, "health.doctor.dstate_tasks.why.some_hint")).toBe(fill(en["health.doctor.dstate_tasks.why"], {}));
    expect(lookup(t, "health.doctor.future_check.why")).toBeNull();
    expect(lookup(t, "")).toBeNull();
  });
});

describe("alerts", () => {
  it("names a doctor alert after its check and a blind-panel alert without a profile", () => {
    const warn = alert({ kind: AlertKind.DOCTOR_WARN, titleKey: "health.alert.doctor_warn.title", params: { check: "disk_space" } });
    expect(alertTitle(t, warn)).toBe("Disk space");
    const egress = alert({ subject: "panel_egress", nodeId: "", params: { failed: "5", total: "6", providers: "3" } });
    expect(alertTitle(t, egress)).toBe(en["health.alert.check_failed.title.panel_egress"]);
    const probe = alert({ subject: "probe_path", nodeId: "", params: { nodes: "ee, ru", providers: "2", failed: "3", total: "15" } });
    expect(alertTitle(t, probe)).toBe(en["health.alert.check_failed.title.probe_path"]);
    expect(alertTitle(t, alert({ params: { profile: "hy2 · 443" } }))).toContain("hy2 · 443");
    const flapping = alert({ kind: AlertKind.HOST_BLIP, titleKey: "health.alert.host_blip.title", subject: "flapping", params: { count: "4" } });
    expect(alertTitle(t, flapping)).toBe(en["health.alert.host_blip.title.flapping"]);
    const link = alert({ kind: AlertKind.NODE_DOWN, titleKey: "health.alert.node_down.title", subject: "panel_link", nodeId: "", params: { nodes: "4", total: "4" } });
    expect(alertTitle(t, link)).toBe(en["health.alert.node_down.title.panel_link"]);
  });
  it("shows an unknown title key as it is and no reason for an unknown why key", () => {
    const a = alert({ titleKey: "health.alert.brand_new.title", whyKey: "health.alert.brand_new.why" });
    expect(alertTitle(t, a)).toBe("health.alert.brand_new.title");
    expect(alertWhy(t, fmt, a)).toBe("");
  });
  it("reads the fix action, and restart_inbound names its inbound (inbound_id of a doctor row, else inbound of a check)", () => {
    expect(alertFix(alert({ actions: ["open_node", "mute"] }))).toBeNull();
    expect(alertFix(alert({ actions: ["apply_fix:journald_vacuum", "open_node"] }))).toEqual({ fixId: "journald_vacuum", params: {} });
    expect(alertFix(alert({ actions: ["apply_fix:restart_inbound"], params: { inbound_id: "inb_7" } }))).toEqual({ fixId: "restart_inbound", params: { inbound_id: "inb_7" } });
    expect(alertFix(alert({ actions: ["apply_fix:restart_inbound"], params: { inbound: "inb_8" } }))).toEqual({ fixId: "restart_inbound", params: { inbound_id: "inb_8" } });
    expect(itemFix(item({ fixId: "restart_inbound", params: { inbound_id: "inb_2" } }))).toEqual({ fixId: "restart_inbound", params: { inbound_id: "inb_2" } });
    expect(itemFix(item())).toBeNull();
  });
  it("names the profile a restart restarts", () => {
    expect(fixLabel(t, "restart_inbound", "hy2 · WARP · 8443")).toBe("Restart “hy2 · WARP · 8443”");
    expect(fixLabel(tRu, "restart_inbound", "hy2 · WARP · 8443")).toBe("Перезапустить «hy2 · WARP · 8443»");
    expect(fixLabel(t, "restart_inbound")).toBe(en["health.fix.restart_inbound.label"]);
    expect(fixLabel(t, "journald_vacuum", "x")).toBe(en["health.fix.journald_vacuum.label"]);
  });
  it("says who drops on a restart, and nothing made up when the panel did not count", () => {
    expect(restartConsequence(tRu, "one", "3")).toBe("Подключения через этот профиль (сейчас 3) оборвутся на пару секунд и восстановятся сами.");
    expect(restartConsequence(tRu, "one", "0")).toContain("никто не подключён");
    expect(restartConsequence(t, "all", "12")).toContain("(now 12)");
    expect(restartConsequence(t, "one", undefined)).toBeNull();
  });
  it("words a doctor alert like the doctor row: «не работает», the WARP profiles by name", () => {
    const warp = alert({
      kind: AlertKind.DOCTOR_FAIL,
      whyKey: "health.doctor.warp_path.why",
      params: { check: "warp_path", state: "down", profiles: "hy2 · WARP · 8443" },
    });
    const why = alertWhy(tRu, fmtRu, warp);
    expect(why).toContain("WARP на этой ноде: не работает.");
    expect(why).toContain("Через этот выход работают: «hy2 · WARP · 8443».");
    expect(why).not.toMatch(/[{}]/);
  });
  it("names the profile and the domain of a certificate", () => {
    const cert = alert({ kind: AlertKind.CERT_EXPIRY, whyKey: "health.alert.cert_expiry.why", params: { inbound: "inb_1", profile: "hy2 · 443 · Salamander", server_name: "de2.example.com", days_left: "5" } });
    expect(alertWhy(tRu, fmtRu, cert)).toMatch(/^Сертификат «hy2 · 443 · Salamander» \(de2\.example\.com\) истекает через 5 дн\./);
    // an inbound the panel could not name is still said, by its id
    expect(alertWhy(t, fmt, alert({ kind: AlertKind.CERT_EXPIRY, whyKey: "health.alert.cert_expiry.why.expired", params: { inbound_id: "inb_9", reason: "expired" } }))).toContain("“inb_9” has expired");
  });
  it("reads a site that shows a block page through WARP in words, also when the trace gave no exit", () => {
    const reach = (params: Record<string, string>) => alert({ kind: AlertKind.WARP_REACH, whyKey: "health.alert.warp_reach.why", params: { domain: "example.com", http_status: "403", streak: "3", ...params } });
    expect(alertWhy(t, fmt, reach({ colo: "AMS" }))).toContain("answered with a block page (HTTP 403) at the Cloudflare exit AMS.");
    const unnamed = alertWhy(tRu, fmtRu, reach({ colo: "" }));
    expect(unnamed).toContain("на выходе Cloudflare (не определён).");
    expect(unnamed).not.toMatch(/[{}]/);
  });
  it("says how long a node has been down in the coarsest unit, and a paused rollout's reason once", () => {
    expect(alertWhy(t, fmt, alert({ kind: AlertKind.NODE_DOWN, whyKey: "health.alert.node_down.why", params: { minutes: "185" } }))).toContain("for 3 h and");
    const paused = alert({ kind: AlertKind.UPDATE_FAILED, whyKey: "health.alert.update_failed.why.gate_failed", params: { node: "de2", reason: "probe_failed" } });
    expect(alertWhy(t, fmt, paused)).toContain("de2 did not pass the check after updating: the client-eye check failed. Where possible");
    const unread = alert({ kind: AlertKind.UPDATE_FAILED, whyKey: "health.alert.update_failed.why.gate_failed", params: { node: "de2", reason: "inbounds_unreadable" } });
    expect(alertWhy(tRu, fmtRu, unread)).toContain("de2 не прошла проверку после обновления: панель не смогла прочитать профили ноды. Где получилось");
  });
  it("words the alert of a stopped OS update with the node's own reason, in both languages", () => {
    const stopped = (why: string, params: Record<string, string>) => alert({ kind: AlertKind.OS_UPDATE_FAILED, whyKey: `health.alert.os_update_failed.why.${why}`, params: { node: "fi1", ...params } });
    // the sentence already says "installed, not rebooted": the reason adds the node's own words, not the step's headline again
    expect(alertWhy(t, fmt, stopped("reboot_held", { reason: "reboot_held", code: "boot_default_custom", mode: "security" }))).toMatch(
      /^fi1: the updates are installed, but the server was not rebooted\. The boot menu \(GRUB\) is set to start a chosen or saved entry/,
    );
    // a reboot alone installed nothing: it does not say so, in either language
    const only = stopped("reboot_held", { reason: "reboot_held", code: "too_soon", mode: "reboot_only" });
    expect(alertWhy(t, fmt, only)).toBe(`fi1: the server was not rebooted, the node refused. ${en["os.job.err.too_soon"]} Fix that, then close the update.`);
    expect(alertWhy(tRu, fmtRu, only)).toMatch(/^fi1: сервер не перезагружен, нода отказалась\. Сервер перезагружался меньше 10 минут назад/);
    expect(alertWhy(t, fmt, only)).not.toMatch(/installed/);
    // a node lost during the check does not "come back"
    const lost = stopped("gate_failed", { reason: "node_lost", mode: "security" });
    expect(alertWhy(t, fmt, lost)).toMatch(/^fi1 dropped off the network while the panel was checking it after the update\./);
    expect(alertWhy(t, fmt, lost)).not.toContain("came back");
    expect(alertWhy(tRu, fmtRu, lost)).toMatch(/^fi1 пропала из сети, пока панель проверяла её после обновления\./);
    expect(alertWhy(t, fmt, stopped("step_failed", { reason: "job_failed", code: "install_failed", package: "nginx" }))).toContain("The update failed on the node. Installing the updates failed on nginx.");
    expect(alertWhy(t, fmt, stopped("not_back", { reason: "not_back" }))).toContain("did not come back within 15 minutes");
    expect(alertWhy(tRu, fmtRu, stopped("gate_failed", { reason: "probe_failed" }))).toContain("fi1 вернулась, но не прошла проверку после обновления: Нода вернулась, но проверка глазами клиента не прошла.");
  });
  it("says when access ended and names the protocol people dropped off", () => {
    const ended = alert({ kind: AlertKind.ACCESS_ENDED, whyKey: "health.alert.access_ended.why.expired", params: { user_name: "alice", since: "1700000000" } });
    expect(alertWhy(t, fmt, ended)).toContain(`alice’s subscription ended on ${fmt.stamp(1700000000)}`);
    const gone = alert({ kind: AlertKind.USERS_IMPACTED, subject: "hysteria2", whyKey: "health.alert.users_impacted.why.gone", params: { now: "0", usual: "5", users: "5" } });
    expect(alertWhy(tRu, fmtRu, gone)).toMatch(/^Людей на Hysteria2: сейчас 0, обычно около 5 в этот час, а нода на связи\./);
  });
  it("words a torrent alert with the attempts, the evidence of the last one and the ports, and works without them", () => {
    const torrent = (params: Record<string, string>) =>
      alert({ kind: AlertKind.TORRENT, nodeId: "", subject: "usr_1", whyKey: "health.alert.torrent.why", params: { user_id: "usr_1", user_name: "alice", nodes: "EE, DE", count: "7", ...params } });
    expect(alertWhy(tPlural, fmt, torrent({ evidence: "tracker_connect", ports: "6969" }))).toBe(
      "alice is trying to use torrents on EE, DE: 7 attempts in a day, blocked. Evidence: tracker connect request (the protocol’s magic number), port 6969. It closes after a day without attempts.",
    );
    expect(alertWhy(tPlural, fmt, torrent({ count: "1", evidence: "dht_query", ports: "6881, 6969" }))).toContain(
      "1 attempt in a day, blocked. Evidence: DHT query, ports 6881, 6969.",
    );
    expect(alertWhy(tRuPlural, fmtRu, torrent({ count: "1", evidence: "tcp_handshake", ports: "6881" }))).toBe(
      "alice пытается качать торренты на EE, DE: 1 попытка за сутки, торренты заблокированы. Доказательство: рукопожатие BitTorrent по TCP, порт 6881. Алерт закроется после суток без попыток.",
    );
    expect(alertWhy(tRuPlural, fmtRu, torrent({ count: "22", evidence: "utp_syn", ports: "1, 2, 3" }))).toContain("22 попытки за сутки");
    expect(alertWhy(tRuPlural, fmtRu, torrent({ count: "5", evidence: "utp_syn", ports: "1, 2, 3" }))).toContain("5 попыток за сутки");
    // an agent that predates the evidence, and a code that this panel has no words for
    expect(alertWhy(tPlural, fmt, torrent({}))).toBe("alice is trying to use torrents on EE, DE: 7 attempts in a day, blocked. It closes after a day without attempts.");
    expect(alertWhy(tPlural, fmt, torrent({ evidence: "new_code" }))).toContain("Evidence: new_code.");
    expect(alertTitle(tRu, alert({ kind: AlertKind.TORRENT, titleKey: "health.alert.torrent.title" }))).toBe("Попытки качать торренты");
  });
  it("words a device_limit alert with who is at the limit and what to do", () => {
    const limited = alert({ kind: AlertKind.DEVICE_LIMIT, nodeId: "", subject: "usr_1", titleKey: "health.alert.device_limit.title", whyKey: "health.alert.device_limit.why",
      params: { user_id: "usr_1", user_name: "alice", used: "5", limit: "5", count: "2", last_unix: "1790000000" } });
    expect(alertTitle(t, limited)).toBe("An app was turned away at the device limit");
    expect(alertWhy(t, fmt, limited)).toMatch(/^alice is at the device limit \(5 of 5\) and an app asking for a new place was turned away\./);
    expect(alertWhy(tRu, fmtRu, limited)).toMatch(/^У alice заняты все места для устройств \(5 из 5\)/);
  });
  it("words a port_lossy alert with the loss in percent and who sent the test packets", () => {
    const lossy = (sender: string) =>
      alert({ kind: AlertKind.PORT_LOSSY, subject: "inb_1", titleKey: "health.alert.port_lossy.title", whyKey: "health.alert.port_lossy.why",
        params: { profile: "hy2 · WARP", port: "8443", sent: "300", got: "189", sender, checked_unix: "1790000000" } });
    expect(alertTitle(t, lossy("de2"))).toBe("UDP to port 8443 loses packets");
    expect(alertWhy(t, fmt, lossy("de2"))).toMatch(/^The test packets to port 8443 of “hy2 · WARP” lost 37 % \(checked from de2\)\./);
    expect(alertWhy(tRu, fmtRu, lossy("panel"))).toMatch(/^Тестовые пакеты до порта 8443 профиля «hy2 · WARP» потерялись на 37 % \(проверка с панели\)\./);
  });
  it("words a port_lossy alert confirmed from a second sender with both shares and both senders", () => {
    const both = alert({ kind: AlertKind.PORT_LOSSY, subject: "inb_1", titleKey: "health.alert.port_lossy.title", whyKey: "health.alert.port_lossy.why.confirmed",
      params: { profile: "TUIC · 2083", port: "2083", sent: "300", got: "241", sender: "msk1", confirm_sender: "panel", confirm_sent: "300", confirm_got: "238", checked_unix: "1790000000" } });
    expect(alertWhy(t, fmt, both)).toMatch(/^The test packets to port 2083 of “TUIC · 2083” got lost from both sides: 20 % from msk1, 21 % from the panel, so this node’s port loses them\./);
    expect(alertWhy(tRu, fmtRu, both)).toMatch(/^Тестовые пакеты до порта 2083 профиля «TUIC · 2083» терялись с обеих сторон: 20 % с msk1, 21 % с панели — значит, их теряет порт этой ноды\./);
  });
  it("words a silent_port alert of one port and of the node's whole address, with what a probe or check from the people's country says", () => {
    const port = (extra: Record<string, string> = {}) =>
      alert({ kind: AlertKind.SILENT_PORT, nodeId: "nod_1", subject: "inb_1", titleKey: "health.alert.silent_port.title", whyKey: "health.alert.silent_port.why.port",
        params: { profile: "VLESS · 443", port: "443", network: "tcp", moved: "7", baseline: "19", people: "4", since_unix: "1790000000", variant: "", confirm: "", ...extra } });
    expect(alertTitle(t, port())).toBe("Port “VLESS · 443” is silent");
    expect(alertWhy(t, fmt, port())).toMatch(/^7 of the 19 devices that used “VLESS · 443” on port 443 now connect through other servers of the fleet, but not through this one \(since .+\)\. The node’s agent is online, .* The alert closes when people come back\.$/);
    expect(alertWhy(t, fmt, port({ confirm: "confirmed", variant: "nothing_arrives" }))).toMatch(/come back\. Not one connection attempt reaches the server\. A probe or a check from the people’s country also finds it closed\.$/);
    expect(alertWhy(t, fmt, port({ confirm: "refuted" }))).toMatch(/come back\. A probe or a check from the people’s country finds it open\.$/);
    expect(alertWhy(tRu, fmtRu, port({ confirm: "confirmed" }))).toMatch(/^7 из 19 устройств, которые ходили на «VLESS · 443» \(порт 443\).* Зонд или проверка из страны, где находятся люди, тоже видят порт закрытым\.$/);
    const address = alert({ kind: AlertKind.SILENT_PORT, nodeId: "nod_1", subject: "address", titleKey: "health.alert.silent_port.title", whyKey: "health.alert.silent_port.why.address",
      params: { ports: "443, 8443", moved: "9", baseline: "20", ipv6_entry: "1", relays: "0" } });
    expect(alertTitle(t, address)).toBe("The node takes no connections on any port");
    expect(alertTitle(tRu, address)).toBe("Нода не принимает подключения ни на один порт");
    expect(alertWhy(t, fmt, address)).toMatch(/\(443, 8443\): 9 of the 20 devices.* The alert closes when people come back\. The node has an IPv6 entry: people with IPv6 may still get through it\.$/);
  });
  it("words a path_lossy alert: whose packets get lost on the way to which node, and the sender that got through", () => {
    const path = alert({ kind: AlertKind.PATH_LOSSY, nodeId: "nod_minsk1", nodeName: "minsk1", subject: "nod_nl1", titleKey: "health.alert.path_lossy.title", whyKey: "health.alert.path_lossy.why",
      params: { node: "minsk1", target: "nl1", target_id: "nod_nl1", ports: "2053, 2083", sent: "300", got: "236", other: "de1", other_got: "299", region: "cis", other_region: "other", checked_unix: "1790000000" } });
    expect(alertTitle(t, path)).toBe("Loses UDP on the way to nl1");
    expect(alertWhy(t, fmt, path)).toMatch(/^UDP from minsk1 \(CIS\) to nl1 loses 21 % on ports 2053, 2083, while 299\/300 arrive from de1 \(outside the CIS\)\. The loss is on the way from minsk1, not on nl1: its ports are fine\./);
    expect(alertWhy(tRu, fmtRu, path)).toMatch(/^UDP от minsk1 \(СНГ\) до nl1 теряет 21 % на портах 2053, 2083, а с de1 \(вне СНГ\) доходит 299\/300\. Потери на пути от minsk1, а не на nl1/);
    expect(groupFact(tPlural, [path])).toBe("21 % lost");
    // right to left: the count stays one left-to-right island, never "300/299"
    const tFa = Object.assign((key: keyof typeof en, vars?: Record<string, string | number>) => fill(dictionaries.fa[key], vars, true), { n: () => "" }) as unknown as T;
    expect(alertWhy(tFa, fmt, path)).toContain("⁨299/300⁩");
    expect(alertWhy(tFa, fmt, path)).toContain("⁨minsk1⁩");
  });
  it("words a filtered path_lossy alert: a filter on the way to a node that is fine, the ports that got through, no share lost", () => {
    const params = { node: "de1", target: "fi1", target_id: "nod_fi1", ports: "2053, 8443", open: "443", sent: "300", got: "0", other: "msk1", other_got: "300", region: "other", other_region: "cis", checked_unix: "1790000000" };
    const filtered = alert({ kind: AlertKind.PATH_LOSSY, nodeId: "nod_de1", nodeName: "de1", subject: "nod_fi1", titleKey: "health.alert.path_lossy.title", whyKey: "health.alert.path_lossy.why.filtered", params });
    expect(alertTitle(t, filtered)).toBe("UDP filtered on the way to fi1");
    expect(alertTitle(tRu, filtered)).toBe("Фильтр UDP по пути к fi1");
    expect(alertWhy(t, fmt, filtered)).toBe(
      "UDP from de1 (outside the CIS) reaches fi1 only on 443; ports 2053, 8443 get nothing, while from msk1 (CIS) everything arrives. This is a filter on the way, often the hoster’s DDoS protection against data-centre traffic: fi1 itself is fine and people on home networks usually connect, but port checks (and a relay) from de1 cannot pass.",
    );
    expect(alertWhy(tRu, fmtRu, filtered)).toMatch(/^От de1 \(вне СНГ\) UDP доходит до fi1 только на 443; на порты 2053, 8443 — ничего, а с msk1 \(СНГ\) доходит всё\. Это фильтр по пути, часто защита хостера от DDoS из датацентров: сама fi1 в порядке/);
    expect(groupFact(tPlural, [filtered])).toBe("only 443 gets through");
    // without {open} it stays a lossy line
    const lossy = { ...filtered, whyKey: "health.alert.path_lossy.why", params: { ...params, open: "", got: "206" } };
    expect(alertTitle(t, lossy)).toBe("Loses UDP on the way to fi1");
    expect(groupFact(tPlural, [lossy])).toBe("31 % lost");
  });
  it("offers the mute choices up to the panel's week, «until morning» to the next 08:00", () => {
    const clock = (h: number, m = 0) => new Date(2026, 9, 1, h, m);
    const secs = (d: Date) => muteChoices(d).map((c) => c.seconds);
    expect(secs(clock(22))).toEqual([3600, 10 * 3600, 86_400, 604_800]);
    expect(secs(clock(6, 30))[1]).toBe(90 * 60); // before 08:00: this morning
    expect(secs(clock(8))[1]).toBe(24 * 3600); // at 08:00 sharp: tomorrow's
    expect(muteChoices(clock(12)).map((c) => c.key)).toEqual(["hl.mute.hour", "hl.mute.morning", "hl.mute.day", "hl.mute.week"]);
  });
  it("counts an alert as loud only when it is a warning or worse and not muted", () => {
    expect(isLoud(alert(), 1000)).toBe(true);
    expect(isLoud(alert({ severity: AlertSeverity.INFO }), 1000)).toBe(false);
    expect(isLoud(alert({ mutedUntilUnix: 2000 }), 1000)).toBe(false);
    expect(isLoud(alert({ mutedUntilUnix: 900 }), 1000)).toBe(true);
  });
  it("words a resolution, and an unknown one as plain 'closed'", () => {
    expect(resolutionWord("fix_applied")).toBe("hl.res.fix_applied");
    expect(resolutionWord("something_new")).toBe("hl.res.unknown");
  });
});

describe("healthKind", () => {
  it("is red for a broken node or a critical alert, amber for warnings only, green when quiet", () => {
    expect(healthKind(0, 0, 0)).toBe("ok");
    expect(healthKind(1, 0, 0)).toBe("bad");
    expect(healthKind(0, 2, 1)).toBe("bad");
    expect(healthKind(0, 2, 0)).toBe("warn");
  });
});

describe("cellLook", () => {
  const look = (last: CheckCell["last"], status = NodeStatus.ONLINE) => cellLook(t, fmt, cell({ last }), status);
  it("shows a dash for a profile that is not deployed and waits for a first result", () => {
    expect(cellLook(t, fmt, cell({ deployed: false }), NodeStatus.ONLINE)).toMatchObject({ kind: "none", label: "—" });
    expect(look(undefined)).toMatchObject({ kind: "off", label: "…" });
  });
  it("shows latency for ok and degraded, the failure for a failed round", () => {
    expect(look(at(CheckStatus.OK, 42))).toMatchObject({ kind: "ok", label: "42 ms" });
    expect(look(at(CheckStatus.DEGRADED, 120, "http_status"))).toMatchObject({ kind: "warn", label: "120 ms" });
    const failed = look(at(CheckStatus.FAILED, 0, "timeout"));
    expect(failed).toMatchObject({ kind: "bad", label: "✕ fails" });
    expect(failed.state).toBe(en["health.check.err.timeout"]);
  });
  // a round that passed: cold time 2658 ms, as the old panels showed it
  const ok = (over: Partial<CheckCell>, last: Partial<NonNullable<CheckCell["last"]>> = {}, status = CheckStatus.OK) =>
    cellLook(t, fmt, cell({ ...over, last: { ...at(status, 2658), ...last } }), NodeStatus.ONLINE);
  it("shows the hour's response median, else the last round's response, else the old cold time", () => {
    expect(ok({ responseHourMs: 48, latencyHourMs: 2600 }, { responseMs: 51 })).toMatchObject({ kind: "ok", label: "48 ms" });
    expect(ok({ latencyHourMs: 2600 }, { responseMs: 51 })).toMatchObject({ label: "51 ms" });
    expect(ok({ latencyHourMs: 2600 })).toMatchObject({ label: "2600 ms" });
    expect(ok({})).toMatchObject({ label: "2658 ms" });
    // the tooltip says which of the three it is
    expect(ok({ responseHourMs: 48 }).tip[0]).toBe("Response 48 ms, median over the last hour");
    expect(ok({}, { responseMs: 51 }).tip[0]).toBe("Response 51 ms in the last round");
    expect(ok({ latencyHourMs: 2600 }).tip[0]).toBe("2600 ms from scratch: no response time yet");
    expect(ok({ responseHourMs: 48 }, {}, CheckStatus.DEGRADED)).toMatchObject({ kind: "warn", label: "48 ms" });
  });
  it("marks a connect median of 2 s or more on a second line, in the cell's calm tone, and says it to a screen reader", () => {
    expect(ok({ responseHourMs: 48, connectHourMs: 2600 })).toMatchObject({ kind: "ok", label: "48 ms", slow: "2.6 s" });
    expect(ok({ responseHourMs: 48, connectHourMs: 2000 }).slow).toBe("2 s");
    expect(ok({ responseHourMs: 48, connectHourMs: 1999 }).slow).toBe("");
    expect(ok({ responseHourMs: 48 }).slow).toBe("");
    expect(ok({ responseHourMs: 48, connectHourMs: 2600 }).state).toBe("Response 48 ms, median over the last hour · Connect 2.6 s, median over the last hour");
    expect(ok({ responseHourMs: 48, connectHourMs: 300 }).state).toBe("Response 48 ms, median over the last hour");
    expect(cellLook(tRu, fmtRu, cell({ responseHourMs: 48, connectHourMs: 2600, last: at(CheckStatus.OK) }), NodeStatus.ONLINE)).toMatchObject({ label: "48 мс", slow: "2,6 с" });
  });
  it("lists the hour's medians, the last round, the 24 h counts and where it is measured in the tooltip", () => {
    const history = [
      { startUnix: 0, ok: 10, failed: 0, latencyMs: 90 },
      { startUnix: 1800, ok: 5, failed: 2, latencyMs: 2600 },
    ];
    const atUnix = 1_760_000_000;
    expect(ok({ responseHourMs: 48, connectHourMs: 2600, history }, { atUnix, responseMs: 51, connectMs: 2700 }).tip).toEqual([
      "Response 48 ms, median over the last hour",
      "Connect 2.6 s, median over the last hour",
      `Last round ${fmt.clock(atUnix)}: response 51 ms, connect 2.7 s`,
      "24 h: 15 ok, 2 failed",
      "Measured from the panel's server",
    ]);
    // a round before the panel measured them has neither; a degraded round says what failed
    expect(ok({ latencyHourMs: 2600, history }, { atUnix, errorCode: "http_status" }, CheckStatus.DEGRADED).tip.slice(1, 3)).toEqual([
      `Last round ${fmt.clock(atUnix)}: response —, connect —`,
      en["health.check.err.http_status"],
    ]);
    // a failed round: why, the counts and where from, no numbers
    expect(cellLook(t, fmt, cell({ history, last: at(CheckStatus.FAILED, 0, "timeout") }), NodeStatus.ONLINE).tip).toEqual([
      en["health.check.err.timeout"],
      "24 h: 15 ok, 2 failed",
      "Measured from the panel's server",
    ]);
  });
  it("shows a skipped cell as updating while the node updates, else by why it was skipped", () => {
    expect(look(at(CheckStatus.SKIPPED, 0, "node_offline"), NodeStatus.UPDATING)).toMatchObject({ kind: "busy", label: "upd." });
    expect(look(at(CheckStatus.SKIPPED, 0, "node_offline"), NodeStatus.DOWN)).toMatchObject({ kind: "blip", label: "no link" });
    expect(look(at(CheckStatus.SKIPPED, 0, "client_unsupported"))).toMatchObject({ kind: "off", label: "not checked" });
    expect(look(at(CheckStatus.SKIPPED, 0, "inbound_disabled"))).toMatchObject({ kind: "off", label: "off" });
    expect(look(at(CheckStatus.SKIPPED, 0, "inbound_pending"))).toMatchObject({ kind: "busy", label: "starting" });
  });
  it("shows a profile that failed to start in red, never as a calm 'off'", () => {
    const failed = look(at(CheckStatus.SKIPPED, 0, "inbound_failed"));
    expect(failed).toMatchObject({ kind: "bad", label: "✕ not started" });
    expect(failed.state).toBe(en["health.check.err.inbound_failed"]);
    // an older panel says only "not active": it stays the calm "off" it always was
    expect(look(at(CheckStatus.SKIPPED, 0, "inbound_not_active"))).toMatchObject({ kind: "off", label: "off" });
  });
  it("shows an error code it has no sentence for as it is", () => {
    expect(checkError(t, "weird")).toBe("weird");
    expect(checkError(t, "")).toBe("");
  });
});

describe("listOf", () => {
  it("joins names the language's way, with half-width spaces around 和 in zh", () => {
    expect(listOf("en", ["de1", "nl1", "fi1"])).toBe("de1, nl1, and fi1");
    expect(listOf("ru", ["de1", "nl1", "fi1"])).toBe("de1, nl1 и fi1");
    expect(listOf("zh-CN", ["de1", "nl1", "fi1"])).toBe("de1、nl1 和 fi1");
    expect(listOf("ru", ["de1"])).toBe("de1");
  });
});

describe("the check texts", () => {
  it("exist in English, Russian and Chinese", () => {
    const keys = ["hl.legend.ms", "hl.legend.slow", "hl.cell.connect", "hl.tip.response", "hl.tip.responseLast", "hl.tip.cold", "hl.tip.connect", "hl.tip.last", "hl.tip.day", "hl.tip.where", "hl.udp.title", "hl.udp.body", "hl.udp.to", "hl.udp.lost", "hl.hist.sub", "hl.hist.bar"] as const;
    for (const key of keys) {
      expect(en[key], key).toMatch(/[a-z]/i);
      expect(ru[key], key).toMatch(/[а-яё]/i);
      expect(dictionaries.zh[key], key).toMatch(/\p{Script=Han}/u);
    }
    // the bars stay the old cold time, and say so
    expect(en["hl.hist.bar"]).toContain("from scratch");
    expect(ru["hl.hist.bar"]).toContain("с нуля");
  });
});

describe("barsOf", () => {
  const b = (ok: number, failed: number, latencyMs = 0) => ({ startUnix: 0, ok, failed, latencyMs });
  it("makes a failed bucket full-height red, an empty one a faint stub, the rest as tall as their latency", () => {
    const bars = barsOf([b(0, 0), b(0, 2), b(3, 0, 100), b(3, 0, 50), b(2, 1, 50)]);
    expect(bars.map((x) => x.tone)).toEqual(["none", "bad", "ok", "ok", "warn"]);
    expect(bars[1]!.height).toBe(100);
    expect(bars[0]!.height).toBe(8);
    expect(bars[2]!.height).toBe(100);
    expect(bars[3]!.height).toBe(60);
  });
  it("keeps 48 buckets as 48 bars", () => {
    expect(barsOf(Array.from({ length: 48 }, () => b(1, 0, 30)))).toHaveLength(48);
  });
});

describe("doctor", () => {
  const n = (name: string, items: DoctorItem[], over: Partial<NodeDoctor> = {}): NodeDoctor => ({
    nodeId: `nod_${name}`,
    nodeName: name,
    nodeStatus: NodeStatus.ONLINE,
    agentSupported: true,
    hasReport: true,
    receivedUnix: 1,
    ageS: 10,
    stale: false,
    items,
    agentVersion: "0.3.0",
    lastSeenUnix: 1,
    ...over,
  });
  const warn = item({ id: "time_sync", status: DoctorStatus.WARN });
  const fail = item({ id: "resolver", status: DoctorStatus.FAIL });
  const ok = item({ id: "ipv6", status: DoctorStatus.OK });
  const skip = item({ id: "foreign_nft", status: DoctorStatus.SKIP });

  it("groups a node's items: problems first (fail before warn), then fine, then skipped", () => {
    const g = groupDoctor([ok, warn, skip, fail]);
    expect(g.issues.map((i) => i.id)).toEqual(["resolver", "time_sync"]);
    expect(g.ok.map((i) => i.id)).toEqual(["ipv6"]);
    expect(g.skipped.map((i) => i.id)).toEqual(["foreign_nft"]);
    expect(g.accepted).toEqual([]);
  });
  it("puts a warning the owner accepted aside: not a problem, not counted, in a group of its own", () => {
    const accepted = item({ id: "foreign_vpn", status: DoctorStatus.WARN, acceptedUnix: 1_790_000_000, acceptedBy: "adm_1" });
    expect(isIssue(accepted)).toBe(false);
    const g = groupDoctor([warn, accepted, ok]);
    expect(g.issues.map((i) => i.id)).toEqual(["time_sync"]);
    expect(g.accepted.map((i) => i.id)).toEqual(["foreign_vpn"]);
    const nodes = [n("a", [warn, accepted])];
    expect(fleetIssues(nodes).map((x) => x.item.id)).toEqual(["time_sync"]);
    expect(doctorTotals(nodes).issues).toBe(1);
  });
  it("gives the steps by hand for the checks the panel cannot fix itself", () => {
    expect(manualSteps(item({ id: "time_sync", status: DoctorStatus.WARN }))).toEqual([{ text: "hl.manual.time_sync", command: "timedatectl set-ntp true" }]);
    expect(manualSteps(item({ id: "security_updates", status: DoctorStatus.WARN }))).toEqual([{
      text: "hl.manual.security_updates",
      command: "apt-get install unattended-upgrades && dpkg-reconfigure -plow unattended-upgrades",
    }]);
    const port = manualSteps(item({ id: "port_conflicts", status: DoctorStatus.FAIL, params: { network: "udp", port: "8443", inbound_id: "inb_1" } }));
    expect(port.map((s) => s.command)).toEqual(["ss -lupn 'sport = :8443'", undefined]);
    expect(port[1]!.open).toEqual({ tab: "profiles", label: "hl.manual.port_moveBtn" });
    expect(manualSteps(item({ id: "port_conflicts", status: DoctorStatus.FAIL, params: { network: "tcp", port: "443" } }))[0]!.command).toBe("ss -ltpn 'sport = :443'");
    expect(manualSteps(item({ id: "foreign_nft", status: DoctorStatus.WARN }))[0]!.command).toBe("nft list ruleset");
    expect(manualSteps(item({ id: "nftables", status: DoctorStatus.WARN }))).toEqual([{ text: "hl.manual.nftables", command: "apt-get install -y nftables" }]);
    expect(manualSteps(item({ id: "dstate_tasks", status: DoctorStatus.FAIL }))).toEqual([{ text: "hl.manual.reboot" }]);
    expect(manualSteps(item({ id: "memory_pressure", status: DoctorStatus.WARN }))).toEqual([]);
    // the agent that can restart the resolver alone offers the button, and then nobody is told to break the VPN
    expect(manualSteps(item({ id: "node_resolver", status: DoctorStatus.FAIL }))).toEqual([{ text: "hl.manual.node_resolver", command: "systemctl restart mistgate-node" }]);
    expect(manualSteps(item({ id: "node_resolver", status: DoctorStatus.FAIL, fixId: "restart_resolver" }))).toEqual([]);
    expect(manualSteps(item({ id: "node_resolver", status: DoctorStatus.WARN }))).toEqual([]);
  });
  it("lists the fleet's problems worst first and counts what was checked", () => {
    const nodes = [n("a", [ok, warn, skip]), n("b", [fail, ok]), n("c", [], { hasReport: false })];
    expect(fleetIssues(nodes).map((x) => `${x.nodeName}/${x.item.id}`)).toEqual(["b/resolver", "a/time_sync"]);
    expect(doctorTotals(nodes)).toEqual({ nodes: 2, items: 4, issues: 2 });
  });
  it("names an item from its title key, falling back to the check id, and explains only what it has words for", () => {
    expect(itemTitle(t, item())).toBe("Disk space");
    expect(itemTitle(t, item({ id: "x_new", titleKey: "doctor.x_new.title" }))).toBe("doctor.x_new.title");
    const why = itemWhy(t, item({ whyKey: "health.doctor.disk_space.why", params: { mount: "/", used_pct: "91", free_mb: "800" } }));
    expect(why).toContain("91%");
    expect(itemWhy(t, item({ whyKey: "health.doctor.x_new.why" }))).toBe("");
  });
});

describe("fixErrorText", () => {
  it("words the agent's vocabulary and passes a failure message through", () => {
    expect(fixErrorText(t, "busy")).toBe(en["hl.fix.err.busy"]);
    expect(fixErrorText(t, "failed: journalctl exited 1")).toBe("journalctl exited 1");
    expect(fixErrorText(t, "")).toBe(en["hl.fix.err.generic"]);
    expect(fixErrorText(t, "brand_new")).toBe("brand_new");
  });
});

// Every key the panel and the agent send has a sentence in both languages (agent.proto "CHECK IDS" and "FIX IDS").
describe("the server's vocabulary is covered", () => {
  const checks = ["disk_space", "journald_size", "dstate_tasks", "time_sync", "resolver", "ipv6", "foreign_vpn", "foreign_nft", "port_conflicts", "net_baseline", "cert_expiry", "memory_pressure", "cpu_softirq", "kernel_headers", "awg_backend", "warp_path", "unit_generation", "security_updates", "nftables", "cpu_steal", "conntrack_fill", "agent_fds", "reality_target", "host_firewall", "ssh_guard", "node_resolver"];
  const fixes = ["journald_vacuum", "apply_baseline", "restart_inbound", "set_resolver", "reconnect_warp", "refresh_unit", "allow_forwarding", "enable_security_updates", "awg_module_repair", "install_nftables", "restart_resolver"];
  const errors = ["timeout", "auth", "tls", "refused", "http_status", "exit_unreachable", "client_unsupported", "node_offline", "inbound_not_active", "inbound_failed", "inbound_disabled", "inbound_pending"];
  const kinds = ["node_down", "host_blip", "no_traffic", "check_failed", "doctor_warn", "doctor_fail", "state_drift", "cert_expiry", "quota", "subscription_shared_suspect",
    "access_ended", "user_connection", "users_impacted", "country_blocked", ...nodeCheckKinds];
  const whyNoTraffic = ["udp_blocked", "udp_all_blocked", "mixed", "auth", "tls", "refused", "exit_unreachable", "http_status", "unknown"];
  const whyCheck = ["udp_blocked", "panel_udp_path", "warp_path", "timeout", "auth", "tls", "refused", "exit_unreachable", "http_status", "unknown", "panel_egress", "probe_path", "via_cdn", "not_started"];
  const expected = [
    ...checks.flatMap((c) => [`doctor.${c}.title`, `health.doctor.${c}.why`]),
    "health.doctor.dstate_tasks.why.qxl_ttm",
    "health.doctor.ssh_guard.why.no_nft",
    "health.doctor.node_resolver.why.fallback",
    "health.doctor.node_resolver.why.tunnels_down",
    ...["no_tun", "unit_outdated", "no_module", "docker_forward_drop", "fallback"].map((h) => `health.doctor.awg_backend.why.${h}`),
    ...["not_configured", "no_backend", "paused", "table_in_use", "rule_pref_in_use", "interface_in_use"].map((h) => `health.doctor.warp_path.why.${h}`),
    ...fixes.flatMap((f) => [`health.fix.${f}.label`, `health.fix.${f}.plan`]),
    "hl.fix.disruptiveWarp",
    "hl.fix.disruptiveUnit",
    "hl.fix.securityUpdates",
    "hl.fix.nftables",
    "hl.fix.disruptiveAwg",
    ...errors.map((e) => `health.check.err.${e}`),
    ...kinds.map((k) => `health.alert.${k}.title`),
    "health.alert.check_failed.title.panel_egress",
    "health.alert.check_failed.title.probe_path",
    "health.alert.host_blip.title.flapping",
    "health.alert.node_down.title.panel_link",
    "health.alert.node_down.why.panel_link",
    "health.alert.host_blip.why.flapping",
    ...whyNoTraffic.map((v) => `health.alert.no_traffic.why.${v}`),
    ...whyCheck.map((v) => `health.alert.check_failed.why.${v}`),
    "health.alert.node_down.why",
    "health.alert.host_blip.why",
    "health.alert.state_drift.why",
    "health.alert.cert_expiry.why",
    "health.alert.cert_expiry.why.expired",
    "health.alert.cert_expiry.why.san_mismatch",
    "health.alert.access_ended.why.expired",
    "health.alert.access_ended.why.quota",
    ...["never_connected", "stale_key", "silent"].map((v) => `health.alert.user_connection.why.${v}`),
    "health.alert.users_impacted.why.gone",
    "health.alert.country_blocked.why.tcp_blocked",
    "health.alert.country_blocked.why.blocked",
    "health.alert.country_blocked.why.tspu",
    "health.alert.country_blocked.why.conflict.tcp_blocked",
    "health.alert.country_blocked.why.conflict.blocked",
    "health.alert.country_blocked.why.reached_through_relays",
    "health.alert.country_blocked.title.partial",
    "health.alert.country_blocked.why.partial",
    ...nodeCheckKinds.map((k) => `health.alert.${k}.why`),
    ...["revoked", "unreachable", "conflict"].map((r) => `health.alert.bot.reason.${r}`),
    ...["bridge_down", "caa_lost", "cert"].map((r) => `health.alert.sub_host_down.reason.${r}`),
    ...["parser_broken", "no_answer", "limited", "needs_key"].map((r) => `health.alert.reach_source_down.reason.${r}`),
    ...["spotify_signup", "reddit_guest", "search_captcha"].map((f) => `health.alert.ip_service_flag_lost.flag.${f}`),
    "hl.res.accepted",
    "hl.res.superseded",
    "hl.fix.err.unknown_fix",
    "hl.fix.err.bad_params",
    "hl.fix.err.not_applicable",
    "hl.fix.err.unsupported_host",
    "hl.fix.err.busy",
    "hl.fix.err.unit_refresh_invalid",
    "hl.manual.security_updates",
    "hl.manual.nftables",
    "hl.manual.node_resolver",
    "node.reason.no_traffic",
    "node.reason.doctor_fail",
  ];
  it("has a sentence in every language for each", () => {
    for (const k of expected) {
      expect(hasKey(k), k).toBe(true);
      for (const lang of langs) expect(dictionaries[lang][k as keyof typeof ru], `${lang} ${k}`).toBeTruthy();
    }
  });
  it("words every error code a check can end with, in every language", () => {
    // the codes the Go scan finds in internal/panel/health (error_codes_test.go pins the file); the update screens word the code of
    // a profile that did not pass from these too
    const codes = JSON.parse(readFileSync(`${process.cwd()}/../internal/panel/health/testdata/error_codes.json`, "utf8")) as string[];
    expect(codes.length).toBeGreaterThan(8);
    for (const c of codes) for (const lang of langs) expect((dictionaries[lang] as Record<string, string>)[`health.check.err.${c}`], `${lang} ${c}`).toBeTruthy();
  });
  it("has every placeholder of the why texts among the params the node or the panel sends", () => {
    const sent: Record<string, string[]> = {
      disk_space: ["mount", "used_pct", "free_mb", "inode_pct", "journal_mb", "btmp_mb"],
      journald_size: ["journal_mb", "cap_mb"],
      dstate_tasks: ["stuck", "tasks", "hint", "load_idle"],
      time_sync: ["offset_s", "ntp_synced"],
      resolver: ["failed", "median_ms", "resolver"],
      ipv6: ["ipv6", "connect", "warp_inbounds"],
      foreign_vpn: ["names", "count", "on_our_ports"],
      foreign_nft: ["tables", "nat_tables", "ports"],
      port_conflicts: ["inbound_id", "port", "network", "process", "hop_holders"],
      net_baseline: ["differs"],
      cert_expiry: ["reason", "days_left", "inbound_id", "server_name", "subject"],
      memory_pressure: ["avail_pct", "swap_pct", "oom_kills", "psi_some", "psi_full", "oom_victims"],
      cpu_softirq: ["softirq_pct", "cpu_pct"],
      kernel_headers: ["kernel", "missing"],
      awg_backend: ["backend", "version", "mode", "reason", "hint", "unit_gen", "kernel"],
      warp_path: ["state", "backend", "colo", "hint", "error", "inbounds"],
      unit_generation: ["unit_gen", "current"],
      security_updates: [],
      nftables: ["reason"],
      cpu_steal: ["steal_pct", "steal_max_pct", "samples"],
      conntrack_fill: ["count", "max", "fill_pct"],
      agent_fds: ["fds", "limit", "used_pct"],
      reality_target: ["hint", "inbound_id", "inbounds", "target", "server_name", "days_left", "checked"],
      host_firewall: ["policy", "ours", "foreign", "ports", "denied", "closed", "blocked", "ufw", "managed", "exceptions_json", "armed_until", "rolled_back"],
      ssh_guard: ["ports", "hint"],
      node_resolver: ["mode", "latency_ms", "error_code", "hint"],
    };
    // what itemParams makes from them (doctor-detail.ts): the profile names and the optional pieces of a sentence
    const derived = ["profile", "profiles", "profiles_part", "server_part", "via", "colo_part", "left"];
    for (const c of checks) {
      const text = en[`health.doctor.${c}.why` as keyof typeof en];
      for (const m of text.matchAll(/\{(\w+)\}/g)) expect([...sent[c]!, ...derived], `${c}: {${m[1]}}`).toContain(m[1]);
    }
  });
  it("fills every placeholder of the alert texts the panel words with the params it sends", () => {
    // eval.go: no_traffic {failed, total, ports, port}, check_failed {inbound, profile, port, error_code, error_detail, cdn_host for via_cdn},
    // cert_expiry {inbound|inbound_id, profile, server_name, days_left, reason}, node_down {minutes} worded as {duration}
    const sent: Record<string, string[]> = {
      no_traffic: ["failed", "total", "ports", "port"],
      check_failed: ["inbound", "profile", "port", "error_code", "error_detail", "failed", "total", "providers", "nodes", "cdn_host"],
      cert_expiry: ["inbound", "inbound_id", "profile", "server_name", "days_left", "reason", "server_part"],
      node_down: ["duration", "nodes", "total"],
      host_blip: ["count"],
      device_limit: ["user_name", "used", "limit"],
      country_blocked: ["country", "networks", "ports", "probes"], // probes: the names of the networks' sources (alertWhy)
      // PR0 of the node checks fixes these (notes/backend-checks-plan.md): family, seen, declared and flag are worded by alertWhy
      ip_country_mismatch: ["family", "seen", "declared", "votes", "answered"],
      ip_service_flag_lost: ["flag", "family"],
      backup_failed: ["error_code"],
      admin_bot_down: ["reason"],
      people_bot_down: ["reason"],
      sub_host_down: ["reason"],
      reach_source_down: ["source", "reason"],
    };
    for (const [kind, params] of Object.entries(sent)) {
      for (const key of Object.keys(en).filter((k) => k.startsWith(`health.alert.${kind}.why`))) {
        for (const m of en[key as keyof typeof en].matchAll(/\{(\w+)\}/g)) expect(params, `${key}: {${m[1]}}`).toContain(m[1]);
      }
    }
  });
});

describe("alerts about people", () => {
  const ended = alert({ kind: AlertKind.ACCESS_ENDED, nodeId: "", subject: "usr_1", params: { user_id: "usr_1", user_name: "alice" } });
  const device = alert({ kind: AlertKind.USER_CONNECTION, nodeId: "", severity: AlertSeverity.INFO, subject: "dev_9", params: { user_id: "usr_2", user_name: "bob" } });
  const silent = alert({ kind: AlertKind.USER_CONNECTION, nodeId: "", severity: AlertSeverity.INFO, subject: "usr_3", params: { user_id: "usr_3" } });
  const impacted = alert({ kind: AlertKind.USERS_IMPACTED, subject: "hysteria2" });
  const torrent = alert({ kind: AlertKind.TORRENT, nodeId: "", subject: "usr_4", params: { user_id: "usr_4", user_name: "alice" } });
  const limit = alert({ kind: AlertKind.DEVICE_LIMIT, nodeId: "", subject: "usr_5", params: { user_id: "usr_5", user_name: "bob" } });

  it("tells them from the alerts about nodes: the dropped connections of a node are a node alert", () => {
    expect([ended, device, silent, impacted, alert(), torrent, limit].map(isPeopleAlert)).toEqual([true, true, true, false, false, true, true]);
    expect(alertIsAbout(limit, "usr_5")).toBe(true);
    expect(alertIsAbout(torrent, "usr_4")).toBe(true);
    expect(alertIsAbout(torrent, "usr_1")).toBe(false);
  });
  it("puts warnings before info and leaves the node alerts out", () => {
    expect(peopleOrder([device, impacted, ended, silent]).map((a) => a.subject)).toEqual(["usr_1", "dev_9", "usr_3"]);
  });
  it("finds the alerts of one user by params.user_id or the user-keyed subject, never by a device id", () => {
    expect([ended, device, silent].map((a) => alertIsAbout(a, "usr_2"))).toEqual([false, true, false]);
    expect(alertIsAbout({ ...silent, params: {} }, "usr_3")).toBe(true);
    expect(alertIsAbout({ ...device, params: {} }, "usr_2")).toBe(false);
    expect(alertIsAbout(impacted, "hysteria2")).toBe(false);
  });
});
// ---------------------------------------------------------------------------------------------------
// Reachability from a country

describe("reachability from a country", () => {
  const tZhPlural = plural(zh, "zh");
  const fmtZh = makeFmt("zh", tZhPlural);
  const roundAt = Math.floor(Date.now() / 1000) - 240;
  const probe = (network: string, city: string, icmpMs: number, tcp: [number, boolean][], valid = true) => ({
    network,
    asn: 1,
    city,
    icmpOk: icmpMs > 0,
    icmpMs,
    tcp: tcp.map(([port, ok]) => ({ port, ok, ms: ok ? 40 : 0 })),
    valid,
    dark: false,
    eyeball: true,
  });
  const check = (over: Partial<CountryCheck> = {}): CountryCheck => ({
    nodeId: "nod_1",
    country: "RU",
    verdict: CountryVerdict.OK,
    atUnix: roundAt,
    eyeball: true,
    reason: "",
    confidence: "eyeball",
    noProbe: [],
    vantages: [],
    sourceVerdicts: [],
    listedBy: [],
    cdnProvider: "",
    cdnRegion: "",
    sources: [],
    globalpingVerdict: CountryVerdict.UNSPECIFIED,
    tspuVerdict: CountryVerdict.UNSPECIFIED,
    tspuPorts: [],
    dpiHop: 0,
    tspuVantageId: "",
    tspuVantageName: "",
    tspuAtUnix: 0,
    probes: [probe("Rostelecom", "Moscow", 42, [[443, true], [8443, true]]), probe("Beeline", "Kazan", 47, [[443, true], [8443, true]])],
    ...over,
  });
  const tcpCut = check({
    verdict: CountryVerdict.TCP_BLOCKED,
    probes: [
      probe("Rostelecom", "Moscow", 51, [[443, false], [8443, false]]),
      probe("Beeline", "", 55, [[443, false], [8443, false]]),
      probe("MegaFon", "Kazan", 0, [[443, true], [8443, false]], false),
    ],
  });
  const cut = check({ verdict: CountryVerdict.BLOCKED, probes: [probe("Rostelecom", "Moscow", 0, [[443, false]]), probe("MTS", "Omsk", 0, [])] });
  const none = check({ verdict: CountryVerdict.UNKNOWN, reason: "too_few_probes", eyeball: false, confidence: "", probes: [probe("Selectel", "Moscow", 38, [[443, true]])] });

  it("says each verdict in a word, calm for OK and no data, in a problem tone only for the two blocks", () => {
    const looks = [check(), tcpCut, cut, none].map((c) => countryLook(tPlural, fmt, c));
    expect(looks.map((l) => [l.kind, l.label])).toEqual([
      ["ok", "reachable"],
      ["warn", "TCP blocked"],
      ["bad", "unreachable"],
      ["unknown", "no data"],
    ]);
    expect(looks.map((l) => l.head)).toEqual(["Reachable from Russia", "TCP is blocked, ICMP passes", "Neither ICMP nor TCP gets through", "No data: too few probes answered"]);
    // the quiet line of a row: who saw it and when; TCP blocked adds that ICMP passes; no data says why
    expect(looks.map((l) => l.line)).toEqual([
      "Rostelecom, Beeline · 4 min ago",
      "ICMP passes · Rostelecom, Beeline · 4 min ago",
      "Rostelecom, MTS · 4 min ago",
      "too few probes answered · 4 min ago",
    ]);
  });

  it("words the same in Russian, the country in the genitive, and in Chinese", () => {
    const inRu = [check(), tcpCut, cut, none].map((c) => countryLook(tRuPlural, fmtRu, c));
    expect(inRu.map((l) => l.label)).toEqual(["доступна", "TCP режут", "недоступна", "нет данных"]);
    expect(inRu.map((l) => l.head)).toEqual(["Доступна из России", "TCP режут, ICMP проходит", "Не проходят ни ICMP, ни TCP", "Нет данных: ответило слишком мало зондов"]);
    const inZh = [check(), tcpCut, cut, none].map((c) => countryLook(tZhPlural, fmtZh, c));
    expect(inZh.map((l) => l.label)).toEqual(["可访问", "TCP 被封锁", "无法连接", "无数据"]);
    expect(inZh.map((l) => l.head)).toEqual(["从俄罗斯可以访问", "TCP 被封锁，ICMP 可通", "ICMP 和 TCP 都不通", "无数据：响应的探测点太少"]);
  });

  it("fills the tooltip: each probe with its network and city, ICMP and TCP per port, the time, how the probes were picked", () => {
    const l = countryLook(tPlural, fmt, tcpCut);
    expect(l.probes).toEqual([
      { where: "Rostelecom, Moscow", result: "ICMP 51 ms · TCP 443, 8443 ✕", counted: true, dark: false },
      { where: "Beeline", result: "ICMP 55 ms · TCP 443, 8443 ✕", counted: true, dark: false },
      // ports that differ get a mark each; a probe thrown away for the round is shown, and says so
      { where: "MegaFon, Kazan (not counted)", result: "ICMP ✕ · TCP 443 ✓, 8443 ✕", counted: false, dark: false },
    ]);
    expect(l.at).toBe(`Last round: ${fmt.stamp(roundAt)}`);
    expect(l.via).toBe("Checked via Globalping from home and mobile networks");
    // a node without TCP ports has ICMP alone; probes from any network are said to be data centers
    expect(countryLook(tPlural, fmt, cut).probes[1]).toEqual({ where: "MTS, Omsk", result: "ICMP ✕", counted: true, dark: false });
    expect(countryLook(tPlural, fmt, none).via).toBe("Checked via Globalping from data centers");
    expect(countryLook(tRuPlural, fmtRu, none).via).toBe("Проверено через Globalping из датацентров");
    expect(countryLook(tRuPlural, fmtRu, check()).via).toBe("Проверено через Globalping из домашних и мобильных сетей");
    expect(countryLook(tRuPlural, fmtRu, tcpCut).probes[2]!.where).toBe("MegaFon, Kazan (не учтён)");
    expect(countryLook(tZhPlural, fmtZh, tcpCut).probes[2]!.where).toBe("MegaFon, Kazan（未计入）");
    expect(countryLook(tZhPlural, fmtZh, none).via).toBe("通过 Globalping 从数据中心检测");
    expect(countryLook(tZhPlural, fmtZh, check()).probes[0]!.result).toBe("ICMP 42 ms · TCP 443, 8443 ✓");
  });

  it("has no reason for a code it does not know, and names an unknown country by its code", () => {
    expect(countryReason(tPlural, "brand_new")).toBe("");
    expect(countryReason(tPlural, "")).toBe("");
    expect(countryLook(tPlural, fmt, check({ verdict: CountryVerdict.UNKNOWN, reason: "brand_new" })).head).toBe("No data");
    expect(["RU", "BY", "KZ", "CN", "IR", "TR"].map((c) => countryIn(tRuPlural, c))).toEqual(["России", "Беларуси", "Казахстана", "Китая", "Ирана", "Турции"]);
    expect(countryIn(tPlural, "KZ")).toBe("Kazakhstan");
    expect(countryIn(tZhPlural, "CN")).toBe("中国");
    expect(countryIn(tRuPlural, "UZ")).toBe("страны UZ");
    expect(countryIn(tPlural, "UZ")).toBe("UZ");
  });

  // the block lists: a node in the registry that nobody checked live, a row of the lists alone, a live verdict with their detail
  const listsOnly = (over: Partial<CountryCheck> = {}) =>
    check({ verdict: CountryVerdict.LISTED, confidence: "listed", eyeball: false, probes: [], listedBy: ["antifilter_ipsum", "antifilter_community"], cdnProvider: "Hetzner", cdnRegion: "DE", ...over });

  it("says LISTED in its own word: in the registry, not checked live, from the lists only, with the lists and the subnet", () => {
    const l = countryLook(tPlural, fmt, listsOnly());
    expect([l.kind, l.label, l.head, l.state, l.alsoListed]).toEqual(["listed", "listed", "In the RKN registry, not checked live", "In the RKN registry, not checked live", false]);
    expect(l.probes).toEqual([]);
    expect(l.at).toBe(""); // no live round
    expect(l.lists).toEqual(["Lists: RKN registry (antifilter ipsum), community list (antifilter)", "Hetzner subnet, DE", `Lists compared: ${fmt.stamp(roundAt)}`]);
    expect(l.via).toBe("From the block lists only");
    expect(l.line).toBe("RKN registry (antifilter ipsum), community list (antifilter) · Hetzner subnet, DE · 4 min ago");
    // a list the dictionary does not know keeps its code; a subnet without a region has none
    expect(countryLook(tPlural, fmt, listsOnly({ listedBy: ["brand_new"], cdnRegion: "" })).lists.slice(0, 2)).toEqual(["Lists: brand_new", "Hetzner subnet"]);
  });

  it("says LISTED in Russian and Chinese", () => {
    const ruL = countryLook(tRuPlural, fmtRu, listsOnly());
    expect([ruL.label, ruL.head, ruL.via]).toEqual(["в реестре", "В реестре РКН, живьём не проверено", "Только по спискам блокировок"]);
    expect(ruL.lists).toEqual(["Списки: реестр РКН (antifilter ipsum), список сообщества (antifilter)", "Подсеть Hetzner, DE", `Сверено со списками: ${fmtRu.stamp(roundAt)}`]);
    const zhL = countryLook(tZhPlural, fmtZh, listsOnly());
    expect([zhL.label, zhL.head, zhL.via]).toEqual(["在名录中", "在 RKN 封锁名录中，未经实测", "仅依据封锁名单"]);
    expect(zhL.lists.slice(0, 2)).toEqual(["名单：RKN 封锁名录（antifilter ipsum）、社区名单（antifilter）", "Hetzner 网段（DE）"]);
  });

  it("says why an unknown live round left the lists to decide", () => {
    const l = countryLook(tPlural, fmt, listsOnly({ reason: "too_few_probes", probes: [probe("Selectel", "Moscow", 38, [[443, true]])] }));
    expect(l.kind).toBe("listed");
    expect(l.at).toBe(`Last round: ${fmt.stamp(roundAt)}`);
    expect(l.lists[0]).toBe("No live verdict: too few probes answered");
    expect(l.lists).not.toContain(`Lists compared: ${fmt.stamp(roundAt)}`);
  });

  it("calls a row of the lists alone that holds no hit not listed, without a live verdict", () => {
    const l = countryLook(tPlural, fmt, listsOnly({ verdict: CountryVerdict.UNKNOWN, confidence: "", listedBy: [] }));
    expect([l.kind, l.label, l.head, l.via]).toEqual(["unknown", "no data", "Not in the block lists, not checked live", ""]);
    expect(l.line).toBe("not in the block lists · Hetzner subnet, DE · 4 min ago");
    expect(countryLook(tRuPlural, fmtRu, listsOnly({ verdict: CountryVerdict.UNKNOWN, confidence: "", listedBy: [] })).head).toBe("Нет в списках блокировок, живьём не проверено");
  });

  it("keeps a live verdict and adds what the lists say", () => {
    const l = countryLook(tPlural, fmt, { ...tcpCut, listedBy: ["antifilter_ipsum"], cdnProvider: "Hetzner", cdnRegion: "DE" });
    expect([l.kind, l.label, l.head, l.alsoListed]).toEqual(["warn", "TCP blocked", "TCP is blocked, ICMP passes", true]);
    expect(l.state).toBe("TCP is blocked, ICMP passes · in the RKN registry");
    expect(l.probes).toHaveLength(3);
    expect(l.lists).toEqual(["Lists: RKN registry (antifilter ipsum)", "Hetzner subnet, DE"]);
    expect(l.via).toBe("Checked via Globalping from home and mobile networks");
    expect(l.line).toBe("ICMP passes · Rostelecom, Beeline · in the RKN registry · Hetzner subnet, DE · 4 min ago");
    // the subnet alone rides along with any verdict, without the list mark
    const ok = countryLook(tPlural, fmt, check({ cdnProvider: "Hetzner", cdnRegion: "DE" }));
    expect([ok.alsoListed, ok.lists, ok.line]).toEqual([false, ["Hetzner subnet, DE"], "Rostelecom, Beeline · Hetzner subnet, DE · 4 min ago"]);
    expect(countryLook(tPlural, fmt, check({ confidence: "dc_only", eyeball: false })).via).toBe("Checked via Globalping from data centers");
  });

  // a block on some networks: MTS gets nothing from the node while it reaches the others, Beeline reaches it. The probes are
  // Globalping's round (the tooltip); the vantages are what every source saw (the server builds Globalping's from the same probes)
  const dark = (network: string, asn: number, city: string) => ({ ...probe(network, city, 0, [[443, false], [8443, false]]), asn, dark: true });
  type Vantage = CountryCheck["vantages"][number];
  const vantage = (source: string, network: string, state: string, over: Partial<Vantage> = {}): Vantage => ({
    source,
    key: `${source}:${network}`,
    network,
    region: "",
    asn: "",
    kind: source === "bsbord" ? "mobile" : "unknown",
    state,
    atUnix: roundAt,
    dpiHop: 0,
    icmpOk: state === "reach",
    tcpOk: state === "reach",
    why: "",
    probeName: "",
    port: 0,
    ...over,
  });
  const gpDark = (network: string, asn: string, region: string) => vantage("globalping", network, "dark", { key: `AS${asn}`, asn, region });
  const some = check({
    verdict: CountryVerdict.PARTIAL,
    probes: [dark("MTS", 8359, "Novosibirsk"), { ...probe("Beeline", "Moscow", 44, [[443, true], [8443, true]]), asn: 3216 }],
    noProbe: ["MegaFon", "T2"],
    vantages: [gpDark("MTS", "8359", "Novosibirsk"), vantage("globalping", "Beeline", "reach", { asn: "3216", region: "Moscow" })],
  });

  it("says PARTIAL apart from TCP blocked: its own kind and word, the networks that get nothing, the operators nobody asked", () => {
    const l = countryLook(tPlural, fmt, some);
    expect([l.kind, l.label, l.note, l.head]).toEqual(["partial", "some networks", "MTS", "Reachable from Russia, but not from every network"]);
    expect(l.dark).toBe("Blocked on some networks: MTS (AS8359, Novosibirsk)");
    expect(l.state).toBe("Reachable from Russia, but not from every network · Blocked on some networks: MTS (AS8359, Novosibirsk)");
    expect(l.noProbe).toBe("No home/mobile probe this round: MegaFon, T2");
    // the dark probe says what it means; the one that reached the node is a plain row
    expect(l.probes).toEqual([
      { where: "MTS, Novosibirsk (reaches your other nodes, not this one)", result: "ICMP ✕ · TCP 443, 8443 ✕", counted: true, dark: true },
      { where: "Beeline, Moscow", result: "ICMP 44 ms · TCP 443, 8443 ✓", counted: true, dark: false },
    ]);
    // the phone's line names the networks in full instead of every network asked
    expect(l.line).toBe("Blocked on some networks: MTS (AS8359, Novosibirsk) · 4 min ago");
    expect(l.via).toBe("Checked via Globalping from home and mobile networks");
  });

  it("names each dark network once, from every source, with its AS and region when it has them", () => {
    const l = countryLook(tPlural, fmt, {
      ...some,
      vantages: [
        gpDark("MTS", "8359", "Novosibirsk"),
        gpDark("MTS", "8359", "Novosibirsk"),
        gpDark("Beeline", "3216", ""),
        vantage("globalping", "Rostelecom", "uncertain", { asn: "12389", region: "Kazan" }),
        vantage("bsbord", "MTS", "dark", { region: "КРЫМ" }),
        vantage("globalping", "Beeline", "reach", { asn: "3216", region: "Moscow" }),
      ],
    });
    expect(l.dark).toBe("Blocked on some networks: MTS (AS8359, Novosibirsk), Beeline (AS3216), MTS (КРЫМ)");
    expect(l.note).toBe("MTS, Beeline");
    // names from a third party stay text: nothing in them is read as markup or as a placeholder
    expect(countryLook(tPlural, fmt, { ...some, vantages: [gpDark("<b>MTS</b> {country}", "8359", "Novosibirsk")] }).dark).toBe(
      "Blocked on some networks: <b>MTS</b> {country} (AS8359, Novosibirsk)",
    );
  });

  it("breaks a verdict with dark vantages down: who does not see the node, who does, under a white list, unclear, each with its source", () => {
    expect(countryLook(tPlural, fmt, some).breakdown).toEqual({
      dark: [{ name: "MTS", tag: "AS8359 · Novosibirsk · Globalping" }],
      seen: [{ name: "Beeline", tag: "AS3216 · Moscow · Globalping" }],
      white: [],
      unsure: [],
      noProbe: "Not checked this round: MegaFon, T2",
      at: "Checked: Globalping 4 min ago",
    });
    // by source (the server's order), then region, then name; one network of a source once with its count; the kind when known
    const b = countryLook(tPlural, fmt, {
      ...some,
      noProbe: [],
      vantages: [
        vantage("bsbord", "MTS", "dark", { region: "КРЫМ", atUnix: roundAt - 3 * 3600 }),
        vantage("bsbord", "Volna", "whitelist", { region: "КРЫМ", atUnix: roundAt - 3 * 3600 }),
        gpDark("MTS", "8359", "Novosibirsk"),
        gpDark("MTS", "8359", "Novosibirsk"),
        gpDark("Beeline", "3216", ""),
        vantage("globalping", "Rostelecom", "uncertain", { asn: "12389", region: "Kazan" }),
        vantage("globalping", "Beeline", "reach", { asn: "3216", region: "Kazan" }),
        vantage("cheburcheck", "Rostelecom", "reach", { key: "probe:7", asn: "12389", region: "Moscow", atUnix: roundAt - 2 * 3600 }),
        vantage("tspu", "probe1", "reach", { key: "nod_probe1", kind: "dc" }),
      ],
    }).breakdown!;
    expect(b.dark).toEqual([
      { name: "Beeline", tag: "AS3216 · Globalping" },
      { name: "MTS", tag: "AS8359 · Novosibirsk · Globalping · ×2" },
      { name: "MTS", tag: "КРЫМ · mobile · bsbord" },
    ]);
    expect(b.seen).toEqual([
      { name: "Beeline", tag: "AS3216 · Kazan · Globalping" },
      { name: "probe1", tag: "data center · TSPU probe" },
      { name: "Rostelecom", tag: "AS12389 · Moscow · cheburcheck" },
    ]);
    expect(b.white).toEqual([{ name: "Volna", tag: "КРЫМ · mobile · bsbord" }]);
    expect(b.unsure).toEqual([{ name: "Rostelecom", tag: "AS12389 · Kazan · Globalping" }]);
    expect([b.noProbe, b.at]).toEqual(["", "Checked: Globalping 4 min ago · TSPU probe 4 min ago · cheburcheck 2 h ago · bsbord 3 h ago"]);
    const ruB = countryLook(tRuPlural, fmtRu, some).breakdown!;
    expect([ruB.seen[0]!.tag, ruB.noProbe, ruB.at]).toEqual(["AS3216 · Moscow · Globalping", "Не проверены в этом круге: MegaFon, T2", "Проверено: Globalping 4 мин назад"]);
    expect(countryLook(tZhPlural, fmtZh, some).breakdown!.noProbe).toBe("本轮未检测：MegaFon、T2");
    // a white-list unit that reaches the node is a plain reach; one without a dark vantage has no breakdown at all
    expect(countryLook(tPlural, fmt, check({ vantages: [vantage("bsbord", "MTS", "reach", { region: "КРЫМ" })] })).breakdown).toBeNull();
  });

  it("does not call a full block a block on some networks, but still breaks it down", () => {
    const l = countryLook(
      tPlural,
      fmt,
      check({
        verdict: CountryVerdict.BLOCKED,
        probes: [dark("MTS", 8359, "Omsk"), dark("Beeline", 3216, "Moscow")],
        vantages: [gpDark("MTS", "8359", "Omsk"), gpDark("Beeline", "3216", "Moscow")],
      }),
    );
    expect([l.kind, l.head, l.dark, l.note]).toEqual(["bad", "Neither ICMP nor TCP gets through", "", ""]);
    expect(l.probes.map((p) => [p.where, p.dark])).toEqual([
      ["MTS, Omsk", false],
      ["Beeline, Moscow", false],
    ]);
    expect(l.line).toBe("MTS, Beeline · 4 min ago");
    expect(l.state).not.toContain("some networks");
    expect(l.breakdown!.dark.map((n) => n.name)).toEqual(["Beeline", "MTS"]);
    expect(l.breakdown!.seen).toEqual([]);
    expect(countryLook(tPlural, fmt, check()).breakdown).toBeNull();
  });

  it("says which named operators had no probe on any verdict, and nothing when every one had", () => {
    expect(countryLook(tPlural, fmt, check({ noProbe: ["MegaFon"] })).noProbe).toBe("No home/mobile probe this round: MegaFon");
    expect(countryLook(tPlural, fmt, check()).noProbe).toBe("");
    // two sources that disagree word a partial Globalping verdict in full
    const mixed = { ...some, confidence: "conflict", sources: ["globalping", "tspu"], globalpingVerdict: CountryVerdict.PARTIAL, tspuVerdict: CountryVerdict.OK };
    expect(countryLook(tPlural, fmt, mixed).conflict).toBe("Globalping: blocked on some networks · probe: reachable");
  });

  it("lists what every source said with its reason and age, words a conflict from them, and names them all as where it comes from", () => {
    const said = (source: string, verdict: CountryVerdict, ago: number, reason = "", eyeball = true) => ({ source, verdict, eyeball, atUnix: roundAt - ago, reason });
    const c = check({
      verdict: CountryVerdict.BLOCKED,
      confidence: "conflict",
      sources: ["globalping", "cheburcheck", "bsbord"],
      sourceVerdicts: [
        said("globalping", CountryVerdict.BLOCKED, 0),
        said("cheburcheck", CountryVerdict.OK, 2 * 3600),
        said("bsbord", CountryVerdict.UNKNOWN, 3 * 3600, "no_tcp_port"),
      ],
    });
    const l = countryLook(tPlural, fmt, c);
    expect(l.said).toEqual([
      "Globalping: unreachable · 4 min ago",
      "cheburcheck: reachable · 2 h ago",
      "bsbord: no data, the node has no TCP port to test · 3 h ago",
    ]);
    // the source that had nothing to say is not part of the disagreement
    expect(l.conflict).toBe("Globalping: unreachable · cheburcheck: reachable");
    expect(l.via).toBe("Checked by Globalping, cheburcheck, and bsbord");
    // a reason this page does not know stays its code; Russian and Chinese
    expect(countryLook(tPlural, fmt, check({ sourceVerdicts: [said("bsbord", CountryVerdict.UNKNOWN, 0, "brand_new")] })).said).toEqual([
      "bsbord: no data, brand_new · 4 min ago",
    ]);
    expect(countryLook(tRuPlural, fmtRu, c).said[2]).toBe("bsbord: нет данных, у ноды нет TCP-порта для проверки · 3 ч назад");
    expect(countryLook(tZhPlural, fmtZh, c).via).toBe("检测来源：Globalping、cheburcheck 和 bsbord");
    // a row of Globalping and the probe only keeps their words and says nothing of the others
    expect(countryLook(tPlural, fmt, check()).said).toEqual([]);
  });

  it("says PARTIAL in Russian and Chinese", () => {
    const ruL = countryLook(tRuPlural, fmtRu, some);
    expect([ruL.label, ruL.head, ruL.dark, ruL.noProbe]).toEqual([
      "часть сетей",
      "Доступна из России, но не из всех сетей",
      "Недоступна из части сетей: MTS (AS8359, Novosibirsk)",
      "В этом круге нет домашнего или мобильного зонда: MegaFon, T2",
    ]);
    expect(ruL.probes[0]!.where).toBe("MTS, Novosibirsk (до других нод доходит, до этой нет)");
    const zhL = countryLook(tZhPlural, fmtZh, some);
    expect([zhL.label, zhL.head, zhL.dark, zhL.noProbe]).toEqual([
      "部分网络",
      "从俄罗斯可以访问，但并非所有网络都能访问",
      "部分网络无法连接：MTS (AS8359, Novosibirsk)",
      "本轮没有家庭或移动网络的探测点：MegaFon、T2",
    ]);
    expect(zhL.probes[0]!.where).toBe("MTS, Novosibirsk（能到达你的其他节点，但到不了这个节点）");
  });

  it("makes a column only when there are checks, named by the country of the newest round", () => {
    expect(countryColumn(undefined)).toBeNull();
    expect(countryColumn([])).toBeNull();
    const col = countryColumn([check({ nodeId: "nod_1", country: "RU", atUnix: roundAt }), check({ nodeId: "nod_2", country: "KZ", atUnix: roundAt + 60 })])!;
    expect(col.code).toBe("KZ");
    expect(col.byNode.get("nod_1")?.country).toBe("RU");
    expect(col.byNode.has("nod_3")).toBe(false);
  });

  it("words the country_blocked alert with the country after “from” and the ports as a list", () => {
    const base = { kind: AlertKind.COUNTRY_BLOCKED, nodeName: "nl1", titleKey: "health.alert.country_blocked.title" };
    const tcp = alert({
      ...base,
      whyKey: "health.alert.country_blocked.why.tcp_blocked",
      params: { node: "nl1", country: "RU", verdict: "tcp_blocked", networks: "Beeline, Rostelecom", ports: "443, 8443" },
    });
    const one = { ...tcp, params: { ...tcp.params, ports: "443" } };
    const blocked = alert({ ...base, whyKey: "health.alert.country_blocked.why.blocked", params: { node: "fi1", country: "RU", verdict: "blocked", networks: "MTS", ports: "" } });
    expect(alertTitle(tPlural, tcp)).toBe("Looks unreachable from Russia");
    expect(alertTitle(tRuPlural, tcp)).toBe("Похоже, недоступна из России");
    expect(alertTitle(tZhPlural, tcp)).toBe("从俄罗斯似乎无法连接");
    expect(alertWhy(tPlural, fmt, tcp)).toBe(
      "Probes inside Russia (Beeline, Rostelecom) reach the node’s address, but TCP to ports 443 and 8443 does not connect: the connection requests are dropped on the way. Two checks in a row saw it. It closes after two clean checks.",
    );
    expect(alertWhy(tPlural, fmt, one)).toContain("but TCP to port 443 does not connect");
    expect(alertWhy(tRuPlural, fmtRu, tcp)).toBe(
      "Зонды внутри России (Beeline, Rostelecom) достают до адреса ноды, но TCP на порты 443 и 8443 не соединяется: запросы на соединение режут по дороге. Так показали две проверки подряд. Алерт закроется после двух чистых проверок.",
    );
    expect(alertWhy(tRuPlural, fmtRu, one)).toContain("но TCP на порт 443 не соединяется");
    expect(alertWhy(tZhPlural, fmtZh, tcp)).toBe(
      "俄罗斯境内的探测点（Beeline, Rostelecom）能到达节点地址，但 TCP 端口 443 和 8443 连不上：连接请求在途中被丢弃。连续两次检测都是如此。连续两次正常后，告警会关闭。",
    );
    // a node with nothing but UDP profiles has no TCP port to name
    expect(alertWhy(tPlural, fmt, blocked)).toBe(
      "Probes inside Russia (MTS) cannot reach the node at all: no answer to ping, no TCP connection. Two checks in a row saw it. It closes after two clean checks. This looks like a ban of the node’s address: such bans are usually lifted on their own within 4 days to 2 weeks. Move people to other nodes or through a relay and leave this address without traffic: reports say a ban without traffic is lifted sooner. If you cannot wait, change the IP at your host.",
    );
    expect(alertWhy(tRuPlural, fmtRu, blocked)).toBe(
      "Зонды внутри России (MTS) совсем не достают до ноды: нет ответа ни на ping, ни по TCP. Так показали две проверки подряд. Алерт закроется после двух чистых проверок. Похоже на бан адреса ноды: обычно его снимают сами через 4 дня – 2 недели. Переведи людей на другие ноды или через реле, а этот адрес оставь без трафика: судя по отчётам, без трафика бан снимают быстрее. Если ждать нельзя, смени IP у хостера.",
    );
    expect(alertWhy(tZhPlural, fmtZh, blocked)).toBe(
      "俄罗斯境内的探测点（MTS）完全无法到达节点：ping 和 TCP 都没有响应。连续两次检测都是如此。连续两次正常后，告警会关闭。这看起来像是节点地址被封：这类封锁通常会在 4 天到 2 周内自行解除。请把用户转到其他节点或通过中继连接，让这个地址保持无流量：据报告，无流量时解封更快。如果等不了，请在主机商处更换 IP。",
    );
  });

  it("words the partial alert by its subject: some networks in the title, the dark networks as the server named them", () => {
    const partial = alert({
      kind: AlertKind.COUNTRY_BLOCKED,
      nodeName: "de1",
      subject: "partial",
      titleKey: "health.alert.country_blocked.title",
      whyKey: "health.alert.country_blocked.why.partial",
      params: { node: "de1", country: "RU", verdict: "partial", confidence: "eyeball", sources: "globalping", networks: "MTS (AS8359, Novosibirsk)" },
    });
    expect(alertTitle(tPlural, partial)).toBe("Unreachable from some networks in Russia");
    expect(alertTitle(tRuPlural, partial)).toBe("Недоступна из части сетей России");
    expect(alertTitle(tZhPlural, partial)).toBe("从俄罗斯的部分网络无法连接");
    expect(alertWhy(tPlural, fmt, partial)).toBe(
      "Home or mobile probes on MTS (AS8359, Novosibirsk) get no answer from this node, though they reach your other nodes; other networks in Russia reach it. Two checks in a row saw it. It closes once these networks reach the node again.",
    );
    expect(alertWhy(tRuPlural, fmtRu, partial)).toBe(
      "Домашние и мобильные зонды в сетях MTS (AS8359, Novosibirsk) не получают ответа от этой ноды, хотя до других твоих нод доходят; из остальных сетей России она доступна. Так показали две проверки подряд. Алерт закроется, когда эти сети снова увидят ноду.",
    );
    expect(alertWhy(tZhPlural, fmtZh, partial)).toBe(
      "位于 MTS (AS8359, Novosibirsk) 的家庭或移动网络探测点收不到这个节点的任何响应，但能到达你的其他节点；俄罗斯境内的其他网络可以访问它。连续两次检测都是如此。这些网络重新能访问节点后，告警会关闭。",
    );
    // the full block keeps its own title; the network names stay text
    expect(alertTitle(tRuPlural, { ...partial, subject: "" })).toBe("Похоже, недоступна из России");
    expect(alertWhy(tPlural, fmt, { ...partial, params: { ...partial.params, networks: "<i>MTS</i> {country}" } })).toContain("probes on <i>MTS</i> {country} get no answer");
  });

  it("reads the IPv6 alert's subjects like the IPv4 ones: \"ipv6/partial\" is the partial alert, \"ipv6\" the full one", () => {
    const base = {
      kind: AlertKind.COUNTRY_BLOCKED,
      nodeName: "de1",
      titleKey: "health.alert.country_blocked.title",
      whyKey: "health.alert.country_blocked.why.partial",
      params: { node: "de1", country: "RU", verdict: "partial", confidence: "eyeball", sources: "globalping", networks: "MTS (AS8359, Novosibirsk)", family: "6" },
    };
    expect(alertTitle(tPlural, alert({ ...base, subject: "ipv6/partial" }))).toBe("Unreachable from some networks in Russia");
    expect(alertTitle(tPlural, alert({ ...base, subject: "ipv6" }))).toBe("Looks unreachable from Russia");
    expect(alertTitle(tPlural, alert({ ...base, subject: "partial" }))).toBe("Unreachable from some networks in Russia");
    expect(alertTitle(tPlural, alert({ ...base, subject: "" }))).toBe("Looks unreachable from Russia");
  });

  it("names the alert in an approval, where there is no country to fill in", () => {
    const fact = { key: "alert", value: "", untrusted: false, code: "alert", params: { kind: "country_blocked", severity: "warning" }, untrustedParams: [] };
    expect(factWords(tPlural, fmt, fact)).toEqual(["A node is unreachable from the chosen country · Warning"]);
    expect(factWords(tRuPlural, fmtRu, fact)).toEqual(["Нода недоступна из выбранной страны · Внимание"]);
    expect(factWords(tZhPlural, fmtZh, fact)).toEqual(["从所选国家无法连接节点 · 警告"]);
  });
  // the TSPU probe: one of the owner's nodes in the country; a verdict of its own, or one that agrees or disagrees with Globalping
  const runAt = roundAt - 600;
  const probeRow = {
    tspuVantageId: "nod_probe1",
    tspuVantageName: "probe1",
    tspuAtUnix: runAt,
    dpiHop: 6,
    tspuPorts: [
      { port: 443, verdict: "blocked" },
      { port: 8443, verdict: "blocked" },
    ],
  };
  // the probe alone: no Globalping round, no probes, the row's time is the run's
  const tspuOnly = (over: Partial<CountryCheck> = {}) =>
    check({ verdict: CountryVerdict.TCP_BLOCKED, confidence: "dc_only", eyeball: false, probes: [], atUnix: runAt, sources: ["tspu"], tspuVerdict: CountryVerdict.TCP_BLOCKED, ...probeRow, ...over });
  // Globalping's home networks connect, the probe node sees TCP die at the box: the worse is shown
  const conflict = check({
    verdict: CountryVerdict.TCP_BLOCKED,
    confidence: "conflict",
    sources: ["globalping", "tspu"],
    globalpingVerdict: CountryVerdict.OK,
    tspuVerdict: CountryVerdict.TCP_BLOCKED,
    ...probeRow,
  });

  it("says a block the probe alone saw without a word on ICMP, which it never looks at, and names the probe as the source", () => {
    const l = countryLook(tPlural, fmt, tspuOnly());
    expect([l.kind, l.label, l.note, l.head]).toEqual(["warn", "TCP blocked", "TSPU probe", "TCP is blocked"]);
    expect(l.state).toBe("TCP is blocked · TSPU probe");
    expect(l.probes).toEqual([]);
    expect(l.at).toBe("");
    expect(l.tspu).toEqual({ where: "Probe node probe1 · TSPU after hop 6", ports: "TCP 443, 8443: blocked", at: `Probe run: ${fmt.stamp(runAt)}` });
    expect(l.lists).toEqual([]); // no "Lists compared": this row is the probe's
    expect(l.via).toBe("Checked by your TSPU probe from a data center, TCP only");
    expect(l.line).toBe("TCP 443, 8443: blocked · probe node probe1 · 14 min ago");
    expect(l.line).not.toContain("ICMP");
    // the probe that sees the node through is quiet, as any OK
    const ok = countryLook(tPlural, fmt, tspuOnly({ verdict: CountryVerdict.OK, tspuVerdict: CountryVerdict.OK, tspuPorts: [{ port: 443, verdict: "open" }] }));
    expect([ok.kind, ok.note, ok.line]).toEqual(["ok", "", "TCP 443: open · probe node probe1 · 14 min ago"]);
  });

  it("says the same in Russian and Chinese", () => {
    const r = countryLook(tRuPlural, fmtRu, tspuOnly());
    expect([r.label, r.note, r.head, r.via]).toEqual(["TCP режут", "ТСПУ-зонд", "TCP режут", "Проверено твоим ТСПУ-зондом из датацентра, только TCP"]);
    expect(r.tspu?.where).toBe("Нода-зонд probe1 · ТСПУ за 6-м хопом");
    expect(r.line).toBe("TCP 443, 8443: режут · нода-зонд probe1 · 14 мин назад");
    const z = countryLook(tZhPlural, fmtZh, tspuOnly());
    expect([z.label, z.note, z.head]).toEqual(["TCP 被封锁", "TSPU 探测", "TCP 被封锁"]);
    expect(z.tspu?.where).toBe("探测节点 probe1 · TSPU 位于第 6 跳之后");
    expect(z.tspu?.ports).toBe("TCP 443, 8443：被封锁");
    expect(z.via).toBe("由你的 TSPU 探测从数据中心检测，仅测 TCP");
  });

  it("says plainly that the sources disagree, and what each of them said", () => {
    const l = countryLook(tPlural, fmt, conflict);
    expect([l.kind, l.label, l.note, l.head]).toEqual(["warn", "TCP blocked", "sources disagree", "TCP is blocked"]);
    expect(l.conflict).toBe("Globalping: reachable · probe: TCP blocked");
    expect(l.state).toBe("TCP is blocked · The sources disagree · Globalping: reachable · probe: TCP blocked");
    expect(l.probes).toHaveLength(2); // Globalping's probes stay in the tooltip
    expect(l.at).toBe(`Last round: ${fmt.stamp(roundAt)}`);
    expect(l.tspu?.ports).toBe("TCP 443, 8443: blocked");
    expect(l.via).toBe("Checked by Globalping (home and mobile networks) and your TSPU probe (a data center)");
    expect(l.line).toBe("sources disagree · Globalping: reachable · probe: TCP blocked · 4 min ago");
    expect(countryLook(tRuPlural, fmtRu, conflict).conflict).toBe("Globalping: доступна · зонд: TCP режут");
    expect(countryLook(tRuPlural, fmtRu, conflict).note).toBe("источники расходятся");
    expect(countryLook(tZhPlural, fmtZh, conflict).conflict).toBe("Globalping：可访问 · TSPU 探测：TCP 被封锁");
    // Globalping saw the TCP block and the probe went through: ICMP is still Globalping's word, the note says they disagree
    const other = countryLook(tPlural, fmt, { ...conflict, globalpingVerdict: CountryVerdict.TCP_BLOCKED, tspuVerdict: CountryVerdict.OK });
    expect([other.head, other.note, other.conflict]).toEqual(["TCP is blocked, ICMP passes", "sources disagree", "Globalping: TCP blocked · probe: reachable"]);
  });

  it("names both sources when they agree, and Globalping's reason when the probe decided alone", () => {
    const both = countryLook(tPlural, fmt, check({ sources: ["globalping", "tspu"], globalpingVerdict: CountryVerdict.OK, tspuVerdict: CountryVerdict.OK, ...probeRow, tspuPorts: [{ port: 443, verdict: "open" }] }));
    expect([both.kind, both.note, both.conflict]).toEqual(["ok", "", ""]);
    expect(both.line).toBe("Rostelecom, Beeline · probe node probe1 · 4 min ago");
    expect(countryLook(tPlural, fmt, check({ eyeball: false, sources: ["globalping", "tspu"], ...probeRow })).via).toBe(
      "Checked by Globalping (data centers) and your TSPU probe (a data center)",
    );
    // a Globalping round with too few probes, and the probe's verdict: the round's networks are not the verdict's
    const alone = countryLook(tPlural, fmt, tspuOnly({ reason: "too_few_probes", atUnix: roundAt, probes: [probe("Selectel", "Moscow", 38, [[443, true]])] }));
    expect(alone.gpNone).toBe("Globalping: no data, too few probes answered");
    expect(alone.line).toBe("TCP 443, 8443: blocked · probe node probe1 · 4 min ago");
    expect(alone.via).toBe("Checked by your TSPU probe from a data center, TCP only");
  });

  it("has no data when no port got a verdict in time, and does not call it the lists' row", () => {
    const l = countryLook(tPlural, fmt, tspuOnly({ verdict: CountryVerdict.UNKNOWN, confidence: "", sources: [], tspuVerdict: CountryVerdict.UNKNOWN, tspuPorts: [{ port: 443, verdict: "timeout" }] }));
    expect([l.kind, l.head]).toEqual(["unknown", "No data: no port got a verdict in time"]);
    expect(l.tspu?.ports).toBe("TCP 443: timed out");
    expect(l.lists).toEqual([]);
  });

  it("words a country_blocked alert of the probe alone: no networks, TCP only, a data-center view", () => {
    const base = { kind: AlertKind.COUNTRY_BLOCKED, nodeName: "se1", titleKey: "health.alert.country_blocked.title", whyKey: "health.alert.country_blocked.why.tcp_blocked" };
    const a = alert({ ...base, params: { node: "se1", country: "RU", verdict: "tcp_blocked", confidence: "dc_only", sources: "tspu", networks: "", ports: "443, 8443" } });
    expect(alertTitle(tPlural, a)).toBe("Looks unreachable from Russia");
    expect(alertWhy(tPlural, fmt, a)).toBe(
      "Your probe node inside Russia sees TCP to ports 443 and 8443 die at the filtering box (TSPU) on its path. That is a data-center view: home networks may differ. Two runs in a row saw it. It closes after two clean checks.",
    );
    expect(alertWhy(tRuPlural, fmtRu, a)).toBe(
      "Твоя нода-зонд внутри России видит, что TCP на порты 443 и 8443 обрывается на коробке фильтрации (ТСПУ) по пути. Это взгляд из датацентра: в домашних сетях может быть иначе. Так показали два запуска подряд. Алерт закроется после двух чистых проверок.",
    );
    expect(alertWhy(tZhPlural, fmtZh, a)).toBe(
      "你在俄罗斯境内的探测节点发现，到 TCP 端口 443 和 8443 的连接在途中的过滤设备（TSPU）处被切断。这是数据中心视角，家庭网络的情况可能不同。连续两次运行都是如此。连续两次正常后，告警会关闭。",
    );
    expect(alertWhy(tPlural, fmt, a)).not.toContain("()");
  });

  it("words a country_blocked alert of two sources that disagree", () => {
    const params = { node: "nl1", country: "RU", confidence: "conflict", sources: "globalping,tspu", networks: "Beeline, Rostelecom", ports: "443, 8443" };
    const tcp = alert({ kind: AlertKind.COUNTRY_BLOCKED, whyKey: "health.alert.country_blocked.why.tcp_blocked", params: { ...params, verdict: "tcp_blocked" } });
    const gone = alert({ kind: AlertKind.COUNTRY_BLOCKED, whyKey: "health.alert.country_blocked.why.blocked", params: { ...params, verdict: "blocked" } });
    expect(alertWhy(tPlural, fmt, tcp)).toBe(
      "The sources disagree: the probes of Globalping inside Russia (Beeline, Rostelecom) find TCP to ports 443 and 8443 cut, while other checks there see the node differently. The worse result is shown. Two checks in a row saw it. It closes after two clean checks.",
    );
    expect(alertWhy(tRuPlural, fmtRu, tcp)).toBe(
      "Источники расходятся: зонды Globalping внутри России (Beeline, Rostelecom) видят, что TCP на порты 443 и 8443 режут, а другие проверки там видят ноду иначе. Показан худший результат. Так показали две проверки подряд. Алерт закроется после двух чистых проверок.",
    );
    expect(alertWhy(tZhPlural, fmtZh, tcp)).toBe(
      "各来源的结果不一致：俄罗斯境内的 Globalping 探测点（Beeline, Rostelecom）发现 TCP 端口 443 和 8443 被封锁，而那里的其他检测看到的情况不同。此处显示较差的结果。连续两次检测都是如此。连续两次正常后，告警会关闭。",
    );
    expect(alertWhy(tPlural, fmt, gone)).toBe(
      "The sources disagree: the probes of Globalping inside Russia (Beeline, Rostelecom) cannot reach the node at all, no answer to ping, no TCP connection, while other checks there see it differently. The worse result is shown. Two checks in a row saw it. It closes after two clean checks.",
    );
    expect(alertWhy(tRuPlural, fmtRu, gone)).toBe(
      "Источники расходятся: зонды Globalping внутри России (Beeline, Rostelecom) совсем не достают до ноды, нет ответа ни на ping, ни по TCP, а другие проверки там видят иначе. Показан худший результат. Так показали две проверки подряд. Алерт закроется после двух чистых проверок.",
    );
    expect(alertWhy(tZhPlural, fmtZh, gone)).toBe(
      "各来源的结果不一致：俄罗斯境内的 Globalping 探测点（Beeline, Rostelecom）完全无法到达节点，ping 和 TCP 都没有响应，而那里的其他检测看到的情况不同。此处显示较差的结果。连续两次检测都是如此。连续两次正常后，告警会关闭。",
    );
    // both sources that agree keep Globalping's words: its probes saw it
    const agree = alert({ kind: AlertKind.COUNTRY_BLOCKED, whyKey: "health.alert.country_blocked.why.tcp_blocked", params: { ...params, confidence: "eyeball", verdict: "tcp_blocked" } });
    expect(alertWhy(tPlural, fmt, agree)).toMatch(/^Probes inside Russia \(Beeline, Rostelecom\) reach the node’s address/);
  });

  it("words a country_blocked alert that people get around through relays by its own sentence, whoever saw the block", () => {
    const base = { kind: AlertKind.COUNTRY_BLOCKED, severity: AlertSeverity.INFO, whyKey: "health.alert.country_blocked.why.reached_through_relays" };
    const params = { node: "de1", country: "RU", why: "reached_through_relays", verdict: "tcp_blocked", networks: "", ports: "443" };
    for (const extra of [{ sources: "globalping" }, { sources: "tspu" }, { sources: "globalping,tspu", confidence: "conflict" }] as Record<string, string>[]) {
      const a = alert({ ...base, params: { ...params, ...extra } });
      expect(alertWhy(tPlural, fmt, a)).toMatch(/^People reach this node through relays: every server of it they are given has a healthy relay, so the block in Russia/);
      expect(alertWhy(tRuPlural, fmtRu, a)).toMatch(/^До ноды доходят через реле:/);
      expect(alertWhy(tZhPlural, fmtZh, a)).toMatch(/^用户通过中继到达这个节点/);
    }
  });
});

describe("alert groups", () => {
  const lossy = (id: string, nodeId: string, port: string, got: string, opened = 1000) =>
    alert({ id, kind: AlertKind.PORT_LOSSY, nodeId, nodeName: nodeId.slice(4), subject: `inb_${id}`, titleKey: "health.alert.port_lossy.title", openedUnix: opened, params: { port, profile: `p${port}`, sent: "300", got } });

  it("puts the per-profile alerts of one node and kind on one card, in the server's order; every other alert stays its own", () => {
    const down = alert({ id: "down", kind: AlertKind.NODE_DOWN, nodeId: "nod_nl1", titleKey: "health.alert.node_down.title" });
    const blip = alert({ id: "blip", kind: AlertKind.HOST_BLIP, nodeId: "nod_nl1", titleKey: "health.alert.host_blip.title" });
    const panel = alert({ id: "egress", nodeId: "", subject: "panel_egress" });
    const probe = alert({ id: "probe", nodeId: "", subject: "probe_path" });
    const groups = groupAlerts([down, lossy("a", "nod_nl1", "2083", "207"), blip, lossy("b", "nod_msk1", "443", "243"), lossy("c", "nod_nl1", "4443", "276"), panel, probe]);
    expect(groups.map((g) => g.map((a) => a.id))).toEqual([["down"], ["a", "c"], ["blip"], ["b"], ["egress"], ["probe"]]);
  });

  it("titles a card of several by what they share, else by the count, and shows the worst loss", () => {
    const three = [lossy("a", "nod_nl1", "2083", "207"), lossy("b", "nod_nl1", "33183", "264"), lossy("c", "nod_nl1", "4443", "276")];
    expect(groupTitle(tPlural, three)).toBe("UDP loses packets on 3 ports");
    expect(groupTitle(tRuPlural, three)).toBe("UDP теряет пакеты на 3 портах");
    expect(groupFact(tPlural, three)).toBe("up to 31 % lost");
    expect(groupFact(tPlural, three.slice(0, 1))).toBe("31 % lost");
    // two profiles on one port say the same title
    const same = [lossy("d", "nod_msk1", "443", "243"), lossy("e", "nod_msk1", "443", "249")];
    expect(groupTitle(tPlural, same)).toBe("UDP to port 443 loses packets");
    const failing = [alert({ id: "x", params: { profile: "VLESS" } }), alert({ id: "y", params: { profile: "Trojan" } })];
    expect(groupTitle(tPlural, failing)).toBe("2 profiles fail the client-eye check");
    expect(groupTitle(tRuPlural, failing)).toBe("2 профиля не проходят проверку глазами клиента");
    expect(groupSeverity([alert(), alert({ severity: AlertSeverity.CRITICAL }), alert({ severity: AlertSeverity.INFO })])).toBe(AlertSeverity.CRITICAL);
  });

  it("joins the closed episodes of one event: the same kind and title opened within a minute, across nodes and ports", () => {
    const closed = (id: string, nodeName: string, opened: number, over: Partial<Alert> = {}) =>
      alert({ id, nodeId: `nod_${nodeName}`, nodeName, openedUnix: opened, resolvedAtUnix: opened + 360, resolution: "cleared", params: { profile: "MTProto · 443" }, ...over });
    const blip = (id: string, nodeName: string, opened: number) => closed(id, nodeName, opened, { kind: AlertKind.HOST_BLIP, titleKey: "health.alert.host_blip.title", subject: "agent" });
    const rows = [
      closed("a", "sg1", 5033),
      closed("b", "nl1", 5021),
      closed("c", "fi1", 5009),
      blip("d", "fi1", 5000), // another kind in the same minute: its own row
      closed("e", "de1", 5000),
      closed("f", "de1", 4000), // the same check an hour earlier: another event
      alert({ id: "g", kind: AlertKind.DOCTOR_WARN, subject: "disk_space", titleKey: "health.alert.doctor_warn.title", openedUnix: 3990 }),
      alert({ id: "h", kind: AlertKind.DOCTOR_WARN, subject: "time_sync", titleKey: "health.alert.doctor_warn.title", openedUnix: 3990 }), // another check
    ];
    expect(groupHistory(rows).map((g) => g.map((a) => a.id))).toEqual([["a", "b", "c", "e"], ["d"], ["f"], ["g"], ["h"]]);
  });

  it("reads the networks of a country alert, by operator, and cuts a long list in the sentence", () => {
    const list = "Beeline (AS8402, Moscow, cheburcheck), MTS (AS8359, Kazan, bsbord), MTS (AS8359, Moscow), Rostelecom (AS12389, Moscow), Tele2, MTS (AS8359, Novosibirsk)";
    const nets = alertNetworks(list);
    expect(nets).toEqual([
      { name: "Beeline", asn: "8402", region: "Moscow", source: "cheburcheck" },
      { name: "MTS", asn: "8359", region: "Kazan", source: "bsbord" },
      { name: "MTS", asn: "8359", region: "Moscow", source: "globalping" },
      { name: "Rostelecom", asn: "12389", region: "Moscow", source: "globalping" },
      { name: "Tele2", asn: "", region: "", source: "globalping" },
      { name: "MTS", asn: "8359", region: "Novosibirsk", source: "globalping" },
    ]);
    expect(networksByOperator(nets).map((o) => [o.name, o.n])).toEqual([["MTS", 3], ["Beeline", 1], ["Rostelecom", 1], ["Tele2", 1]]);
    expect(networksShort(tPlural, list)).toBe("MTS, Beeline, Rostelecom and 1 more");
    expect(networksShort(tRuPlural, list)).toBe("MTS, Beeline, Rostelecom и ещё 1");
    // a short list stays as the server wrote it
    expect(networksShort(tPlural, "MTS (AS8359, Novosibirsk), Tele2")).toBe("MTS (AS8359, Novosibirsk), Tele2");
    const a = alert({ kind: AlertKind.COUNTRY_BLOCKED, subject: "partial", titleKey: "health.alert.country_blocked.title", whyKey: "health.alert.country_blocked.why.partial", params: { country: "RU", networks: list } });
    expect(alertWhy(tPlural, fmt, a)).toMatch(/^Home or mobile probes on MTS, Beeline, Rostelecom and 1 more get no answer/);
    expect(groupFact(tPlural, [a])).toBe("6 networks");
  });

  it("keeps a region with brackets or commas whole, and a network cut off at the end of the list", () => {
    const list =
      "MTS (AS30881, Республика Саха (Якутия), cheburcheck), MTS, Rostelecom (AS12389, Республика Саха (Якутия), cheburcheck), " +
      "Svyaz (AS1, Moscow, Zelenograd, bsbord), A (B) (AS2, X (Y, Z)), ER-Telecom Holding";
    expect(alertNetworks(list)).toEqual([
      { name: "MTS", asn: "30881", region: "Республика Саха (Якутия)", source: "cheburcheck" },
      { name: "MTS", asn: "", region: "", source: "globalping" }, // a full alert names Globalping's networks without details
      { name: "Rostelecom", asn: "12389", region: "Республика Саха (Якутия)", source: "cheburcheck" },
      { name: "Svyaz", asn: "1", region: "Moscow, Zelenograd", source: "bsbord" },
      { name: "A (B)", asn: "2", region: "X (Y, Z)", source: "globalping" },
      { name: "ER-Telecom Holding", asn: "", region: "", source: "globalping" },
    ]);
    // a long list cut short: the whole details stay, the half one goes, and its source is not guessed
    expect(alertNetworks("Beeline (AS8402, Moscow), MTS (AS8359, Республика Саха (Яку…")).toEqual([
      { name: "Beeline", asn: "8402", region: "Moscow", source: "globalping" },
      { name: "MTS", asn: "8359", region: "", source: "" },
    ]);
    expect(alertNetworks("Beeline (AS8402, Moscow, cheburcheck), MTS (AS83")).toEqual([
      { name: "Beeline", asn: "8402", region: "Moscow", source: "cheburcheck" },
      { name: "MTS", asn: "", region: "", source: "" },
    ]);
    expect(alertNetworks("Beeline (AS8402, Moscow, cheburcheck), Rostel…")).toEqual([
      { name: "Beeline", asn: "8402", region: "Moscow", source: "cheburcheck" },
      { name: "Rostel…", asn: "", region: "", source: "" },
    ]);
    expect(alertNetworks("Beeline (AS8402, Moscow, cheburcheck), …").map((n) => n.name)).toEqual(["Beeline"]);
    expect(alertNetworks("")).toEqual([]);
  });

  it("groups the networks by operator: AS numbers once, regions by source, a source named only where it says something", () => {
    const cc = (op: string, asn: number, region: string) => `${op} (AS${asn}, ${region}, cheburcheck)`;
    const list = [
      cc("Rostelecom", 12389, "Пермский край"), cc("Rostelecom", 12389, "Республика Саха (Якутия)"), cc("Rostelecom", 42610, "Москва"), cc("Rostelecom", 12389, "Кировская область"),
      cc("MTS", 8359, "Кировская область"), cc("MTS", 30881, "Республика Саха (Якутия)"), "MTS (AS8359, Москва, bsbord)", "MTS",
      cc("TTK", 15774, "Республика Саха (Якутия)"), "Miranda (Крым, bsbord)", "ER-Telecom Holding", cc("Ufanet", 24955, "Республика Башкортостан"),
    ].join(", ");
    const nets = alertNetworks(list);
    expect(networkSources(nets)).toEqual([{ value: "cheburcheck", n: 8 }, { value: "globalping", n: 2 }, { value: "bsbord", n: 2 }]);
    const ops = networksByOperator(nets, "ru");
    expect(ops.map((o) => o.name)).toEqual(["MTS", "Rostelecom", "ER-Telecom Holding", "Miranda", "TTK", "Ufanet"]);
    expect(ops[0]).toEqual({
      name: "MTS",
      n: 4,
      asns: ["8359", "30881"],
      groups: [
        { source: "cheburcheck", regions: ["Кировская область", "Республика Саха (Якутия)"], marked: true },
        { source: "globalping", regions: [], marked: true },
        { source: "bsbord", regions: ["Москва"], marked: true },
      ],
    });
    // one source, the list's main one: nothing to say; regions in the alphabet of the page, each once
    expect(ops[1]).toEqual({
      name: "Rostelecom",
      n: 4,
      asns: ["12389", "42610"],
      groups: [{ source: "cheburcheck", regions: ["Кировская область", "Москва", "Пермский край", "Республика Саха (Якутия)"], marked: false }],
    });
    // one source that is not the main one: named; a network without details has no region to show
    expect(ops[2]!.groups).toEqual([{ source: "globalping", regions: [], marked: true }]);
    expect(ops[3]!.groups).toEqual([{ source: "bsbord", regions: ["Крым"], marked: true }]);
    expect(ops[4]!.groups).toEqual([{ source: "cheburcheck", regions: ["Республика Саха (Якутия)"], marked: false }]);
    // the sentence names operators, never a region, and counts the networks it leaves out
    expect(networksShort(tPlural, list)).toBe("MTS, Rostelecom, ER-Telecom Holding and 3 more");
  });

  it("says whose probes got nothing when the sources disagree, never Globalping alone", () => {
    const conflict = (networks: string, sources: string, verdict = "blocked") =>
      alert({
        kind: AlertKind.COUNTRY_BLOCKED,
        titleKey: "health.alert.country_blocked.title",
        whyKey: `health.alert.country_blocked.why.${verdict}`,
        params: { country: "RU", verdict, confidence: "conflict", sources, networks, ports: verdict === "tcp_blocked" ? "443" : "" },
      });
    const nets = "Beeline (AS8402, Moscow, cheburcheck), MTS, Miranda (Крым, bsbord), Rostelecom (AS12389, Kirov, cheburcheck), Tele2 (AS15378, Omsk, cheburcheck)";
    expect(alertWhy(tPlural, fmt, conflict(nets, "globalping,tspu,cheburcheck,bsbord"))).toMatch(
      /^The sources disagree: the probes of cheburcheck, Globalping, and bsbord inside Russia \(Beeline, Miranda, MTS and 2 more\) cannot reach the node at all/,
    );
    expect(alertWhy(tRuPlural, fmtRu, conflict(nets, "globalping,tspu,cheburcheck,bsbord"))).toMatch(/^Источники расходятся: зонды cheburcheck, Globalping и bsbord внутри России/);
    // Persian: each name its own isolate, so the list reads right to left with its "و"
    const tFa = Object.assign((key: keyof typeof en, vars?: Record<string, string | number>) => fill(dictionaries.fa[key], vars, true), { n: () => "" }) as unknown as T;
    const fmtFa = makeFmt("fa", tFa);
    expect(alertWhy(tFa, fmtFa, conflict(nets, "globalping,tspu,cheburcheck,bsbord"))).toMatch(/⁨⁨cheburcheck⁩\S*\s⁨Globalping⁩\S*\sو ⁨bsbord⁩⁩/);
    // no networks to read the sources from: the alert's live sources but the TSPU probe
    expect(alertWhy(tPlural, fmt, conflict("", "globalping,tspu", "tcp_blocked"))).toMatch(/^The sources disagree: the probes of Globalping inside Russia \(\) find TCP to port 443 cut/);
  });
});

describe("the alerts of the node checks and the integrations status", () => {
  const why = (kind: AlertKind, key: string, params: Record<string, string>) => alertWhy(t as unknown as T, fmt, alert({ kind, whyKey: `health.alert.${key}.why`, params }));
  it("words the family, the countries and the flag of an IP alert", () => {
    expect(why(AlertKind.IP_COUNTRY_MISMATCH, "ip_country_mismatch", { family: "6", seen: "NL", declared: "DE", votes: "5", answered: "6" })).toBe(
      "IPv6: 5 of 6 geolocation databases place the node's address in Netherlands, but the node is set to Germany. The alert closes by itself when the databases agree with the node again.",
    );
    expect(why(AlertKind.IP_SERVICE_FLAG_LOST, "ip_service_flag_lost", { flag: "netflix", family: "4" })).toContain("Netflix (IPv4) used to work");
    expect(why(AlertKind.IP_SERVICE_FLAG_LOST, "ip_service_flag_lost", { flag: "search_captcha", family: "4" })).toContain("Search without a captcha (IPv4)");
    expect(why(AlertKind.IP_SERVICE_FLAG_LOST, "ip_service_flag_lost", { flag: "new_flag", family: "6" })).toContain("new_flag (IPv6)");
  });
  it("words the reason of a bot, the subscription host and a source, and keeps a code it does not know", () => {
    expect(why(AlertKind.ADMIN_BOT_DOWN, "admin_bot_down", { reason: "revoked" })).toContain("Telegram rejected the bot's token");
    expect(why(AlertKind.PEOPLE_BOT_DOWN, "people_bot_down", { reason: "conflict" })).toContain("Another program is reading");
    expect(why(AlertKind.SUB_HOST_DOWN, "sub_host_down", { reason: "caa_lost" })).toContain("CAA record");
    expect(why(AlertKind.SUB_HOST_DOWN, "sub_host_down", { reason: "brand_new" })).toContain("brand_new");
    expect(why(AlertKind.REACH_SOURCE_DOWN, "reach_source_down", { source: "ipinfo", reason: "limited" })).toContain("Source ipinfo: it limits our requests.");
    expect(why(AlertKind.BACKUP_FAILED, "backup_failed", { error_code: "disk_full" })).toContain("code: disk_full");
  });
});
