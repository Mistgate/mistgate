import type { ReactNode } from "react";
import { Icon } from "@/components/ui/icons";
import type { GetNodeResponse } from "@/gen/mistgate/admin/v1/node_pb";
import { useT, type T } from "@/i18n";
import { cx } from "@/lib/cx";
import { useFmt } from "@/lib/format";
import type { Plain } from "@/lib/plain";

// The silent-port detector's findings on the node's "Servers and ports" (the board "молчащий порт"): people reach the other servers
// of the fleet but not this one. A silent server opens into a card with what says so (people, the app's reports, the server's own
// counters, probes and checks); a suspect or a server the detector does not judge gets one quiet line; the whole address silent is a
// card above the block. The panel only shows: nothing here changes a port. The alert in Health keeps its own words (lib/health.ts).

export type Silent = Plain<GetNodeResponse>["silentPorts"][number];

const notJudged = ["few_devices", "warming_up", "agent_reconnected", "stats_gap", "agent_old"] as const;
const suspectOwn = ["partial", "profile_everywhere", "node_quiet"] as const;
const has = <A extends string>(list: readonly A[], v: string): v is A => (list as readonly string[]).includes(v);

/** A sentence of the Health alert as a line of a list: without its full stop. */
const bare = (s: string) => s.replace(/[.。]$/, "");

/**
 * The findings of a node by what the block shows: the whole-address one, the one of each server, and the reason the detector judges
 * none of the `servers` (inbound ids of the table's rows) when it is the same for all of them: one line for the block, not one a row.
 */
export function silentOf(list: readonly Silent[] | undefined, servers: readonly string[]) {
  const all = list ?? [];
  const by = new Map(all.filter((f) => f.inboundId).map((f) => [f.inboundId, f]));
  const first = by.get(servers[0] ?? "");
  const same = servers.length > 1 && first?.state === "not_judged" && servers.every((id) => by.get(id)?.state === "not_judged" && by.get(id)?.reason === first.reason);
  return { address: all.find((f) => !f.inboundId), by, shared: same ? first : undefined };
}

/** "since 13:00": the hour the server went quiet (the detector counts by the hour); "" when it is not known. */
function useSince() {
  const t = useT();
  const fmt = useFmt();
  return (f: Silent) => (f.sinceUnix > 0 ? t("wy.silent.since", { time: fmt.stamp(f.sinceUnix) }) : "");
}

/** The check column of a silent server: "silent" in amber, or "in doubt" in grey when a probe from people's country sees the port open. */
export function SilentWord({ f }: { f: Silent }) {
  const t = useT();
  const since = useSince();
  const doubt = f.confirm === "refuted";
  const tone = doubt ? "idle" : "warn";
  return (
    <>
      <span className={cx("wy-gs", tone)}>
        <i className={cx("wy-dot", tone)} aria-hidden />
        {t(doubt ? "wy.silent.col.doubt" : "wy.silent.col.silent")}
      </span>
      <span className="dt">{since(f)}</span>
    </>
  );
}

/** Why the detector does not judge: the quiet line under a server, or under the table when every server has the same reason. */
export function notJudgedText(t: T, f: Silent) {
  return f.state === "not_judged" && has(notJudged, f.reason) ? t("wy.silent.nj", { why: t(`wy.silent.nj.${f.reason}`) }) : "";
}

/** The one line under a server that is suspect or not judged; nothing for a reason this build does not know. */
export function SilentLine({ f }: { f: Silent }) {
  const t = useT();
  const since = useSince();
  let text = notJudgedText(t, f);
  if (f.state === "suspect") {
    const probed = f.confirm === "confirmed" || f.confirm === "refuted" ? bare(t(`health.alert.silent_port.extra.${f.confirm}`)) : t("wy.silent.unprobed");
    text = (has(suspectOwn, f.reason) ? [t(`wy.silent.suspect.${f.reason}`), since(f)] : [t.n("wy.silent.moved", f.movedDevices, { baseline: f.baselineDevices }), since(f), probed]).filter(Boolean).join(" · ");
  }
  if (!text) return null;
  return (
    <li className="wy-sub" data-testid="silent-line" data-state={f.state}>
      {text}
    </li>
  );
}

type Row = { key: string; tone: "warn" | "crit" | "idle" | ""; label: string; by?: string; text: string; when: string };

const verdictTone = { closed: "crit", open: "", other: "idle" } as const;
const checkLabel = { own_probe: "probe", port_check: "check", tcp_check: "check", path_probe: "check", country_check: "check", panel_check: "panel" } as const;

/** What says the server is silent, one row a source: people, the app's reports, the server's own attempts, then each probe and check. */
function useEvidence(f: Silent): Row[] {
  const t = useT();
  const fmt = useFmt();
  const since = useSince();
  const rows: Row[] = [{ key: "people", tone: "warn", label: t("wy.silent.src.people"), text: t("wy.silent.ev.people"), when: since(f) }];
  if (f.variant === "nothing_arrives" || f.variant === "handshakes_fail")
    rows.push({ key: "server", tone: "warn", label: t("wy.silent.src.server"), text: t(`wy.silent.ev.${f.variant}`), when: t("wy.silent.ev.lastHour") });
  f.evidence.forEach((e, i) => {
    const when = e.atUnix > 0 ? fmt.ago(e.atUnix) : "";
    if (e.source === "client_report") {
      const ok = e.verdict === "ok";
      // the app's reports stand right after the people, before the server's own word
      rows.splice(1, 0, { key: `e${i}`, tone: ok ? "" : "warn", label: t("wy.silent.src.app"), text: t.n(ok ? "wy.silent.ev.appOk" : "wy.silent.ev.app", e.count), when });
    } else if (e.source in checkLabel && e.verdict in verdictTone) {
      const v = e.verdict as keyof typeof verdictTone;
      const word = t(`wy.silent.v.${v}`);
      rows.push({
        key: `e${i}`,
        tone: verdictTone[v],
        label: t(`wy.silent.src.${checkLabel[e.source as keyof typeof checkLabel]}`),
        by: e.by,
        text: e.source === "country_check" ? t("wy.silent.ev.country", { verdict: word }) : word,
        when,
      });
    }
  });
  return rows;
}

function Head({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="wy-silh">
      <Icon name="warn" size={20} />
      <div>
        <b>{title}</b>
        {children && <span>{children}</span>}
      </div>
    </div>
  );
}

function Foot({ note, action }: { note: string; action?: ReactNode }) {
  return (
    <div className="wy-silf">
      <span>{note}</span>
      {action}
    </div>
  );
}

/**
 * The card a silent server's row opens into: how many devices went elsewhere, the evidence, and the port check as the one action.
 * With a probe that sees the port open (confirm "refuted") it is grey and says the port is probably not cut. An install with no
 * probes, reports or attempt counters still gets the whole card: the title, the people's row, the action.
 */
export function SilentCard({ f, action }: { f: Silent; action?: ReactNode }) {
  const t = useT();
  const rows = useEvidence(f);
  const refuted = f.confirm === "refuted";
  const moved = { baseline: f.baselineDevices };
  // an alert held open while the server stays empty may have nobody left to count: the alert's own title then
  const title = refuted ? t("wy.silent.refuted.title") : f.movedDevices > 0 ? t.n("wy.silent.moved", f.movedDevices, moved) : t("health.alert.silent_port.title", { profile: f.profileName });
  return (
    <li className={cx("wy-sil", refuted && "q")} data-testid="silent-card" data-state={refuted ? "refuted" : "silent"}>
      <Head title={title}>{refuted ? t.n("wy.silent.refuted.sub", f.movedDevices, moved) : t("wy.silent.sub")}</Head>
      {/* the networks of the people who moved: empty until the panel counts networks, then a plain "name count" each */}
      {f.networks.length > 0 && (
        <div className="flex flex-wrap gap-x-4 gap-y-1 text-[13px]" data-testid="silent-networks">
          {f.networks.map((n) => (
            <span key={n.name}>
              {n.name} <b className="font-mono font-medium">{n.people}</b>
            </span>
          ))}
        </div>
      )}
      <div>
        {rows.map((r) => (
          <div key={r.key} className="wy-ev" data-testid="silent-ev">
            <span className={cx("wy-gs", r.tone || "ok")} title={r.by ? `${r.label} ${r.by}` : undefined}>
              <i className={cx("wy-dot", r.tone)} aria-hidden />
              <span className="truncate">
                {r.label}
                {r.by && <bdi className="font-mono"> {r.by}</bdi>}
              </span>
            </span>
            <b>{r.text}</b>
            <em>{r.when}</em>
          </div>
        ))}
      </div>
      <Foot note={t(refuted ? "wy.silent.refuted.foot" : "wy.silent.foot")} action={action} />
    </li>
  );
}

/**
 * The whole address is silent: the card above "Servers and ports", about the node and not a port. It names the ports, and the two
 * ways people may still get in: the IPv6 entry and relays through other entry nodes.
 */
export function SilentAddress({ data, action }: { data: Plain<GetNodeResponse>; action?: ReactNode }) {
  const t = useT();
  const since = useSince();
  const all = data.silentPorts ?? [];
  const f = all.find((x) => !x.inboundId);
  if (!f) return null;
  // the finding lists port numbers; the network of each is the one of the server that listens there
  const net = (port: number) => all.find((x) => x.inboundId && x.port === port)?.network || (data.inbounds.find((i) => (i.publicPort || i.port) === port)?.protocol === "vless" ? "tcp" : "udp");
  const hints = [f.ipv6Entry ? t("wy.silent.addr.ipv6") : "", f.relayEntries.length > 0 ? bare(t.n("health.alert.silent_port.extra.relays", f.relayEntries.length)) : ""].filter(Boolean);
  return (
    <div className="wy-sil a" data-testid="silent-address">
      <Head title={t("health.alert.silent_port.title.address")}>{[t("wy.silent.addr.sub"), since(f)].filter(Boolean).join(" · ")}</Head>
      {f.ports.length > 0 && (
        <ul className="flex flex-wrap gap-2">
          {f.ports.map((p) => (
            <li key={p} dir="ltr" className="inline-flex h-[26px] items-center rounded-xl border border-line bg-surface px-2.5 font-mono text-[11px] font-bold">
              {net(p)}/{p}
            </li>
          ))}
        </ul>
      )}
      {hints.length > 0 && (
        <ul className="wy-rs">
          {hints.map((h) => (
            <li key={h}>{h}</li>
          ))}
        </ul>
      )}
      <Foot note={t("wy.silent.foot")} action={action} />
    </div>
  );
}
