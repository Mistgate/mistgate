import { useQuery } from "@tanstack/react-query";
import { useRef } from "react";
import { Flag } from "@/components/ui/flag";
import { Pending, QueryError } from "@/components/ui/query-error";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { NodeResolverState, type Node } from "@/gen/mistgate/admin/v1/node_pb";
import { adblockListsQuery } from "@/lib/adblock";
import { cx } from "@/lib/cx";
import { useFmt } from "@/lib/format";
import type { Plain } from "@/lib/plain";
import { nodesQuery } from "@/lib/queries";
import { NODE_PRESET } from "@/lib/resolver";
import { useDnsRole } from "@/screens/subscriptions/dns-parts";
import { presetName } from "@/screens/subscriptions/model";
import { path, Svg } from "@/screens/subscriptions/parts";
import { dnsPresetsQuery } from "@/screens/subscriptions/queries";
import { useTx } from "@/screens/users/t";
import { DomainCheck } from "./domain-check";
import { ListsCard } from "./lists";
import { RulesCard, type RulesHandle } from "./rules";
import { resolverRulesQuery } from "./rules-model";
import "./blocking.css";

/** "Ad blocking": the two lists with their state, the owner's own rules, the check of a domain, and who gets it all. Everybody reads it, the owner changes the rules. */
export function BlockingTab({ onPresets }: { onPresets: () => void }) {
  const t = useTx();
  const q = useQuery(resolverRulesQuery);
  const { owner } = useDnsRole();
  const presets = useQuery(dnsPresetsQuery).data?.presets;
  const preset = presets?.find((p) => p.id === NODE_PRESET);
  // null: the panel has neither the state of the lists nor the check of a domain. The count of errors stays while a failed read is tried again:
  // the card must not go away with the name in it
  const lists = useQuery(adblockListsQuery);
  const form = useRef<RulesHandle>(null);
  const check = lists.data !== null && (lists.data !== undefined || lists.errorUpdateCount > 0);

  // a later read that fails keeps what is on the screen: the form must not go away with what is typed in it
  if (!q.data) return q.isError ? <QueryError error={q.error} onRetry={() => void q.refetch()} /> : <Pending />;
  if (!q.data.supported) return <NoBlocking />;
  return (
    <div className="bk-tab">
      <p className="sb-intro">{t("dn.bk.intro")}</p>
      {presets && !preset && <p className="sb-intro">{t("dn.bk.nobody")}</p>}
      <ListsCard owner={owner} />
      <div className={cx("bk-2", (preset || check) && "two")}>
        <RulesCard ref={form} rules={q.data} owner={owner} />
        {(preset || check) && (
          <div className="bk-2">
            {check && <DomainCheck version={q.data.version} ready={!lists.data || lists.data.lists.some((l) => l.updatedUnix > 0)} onRule={owner ? (side, name) => form.current?.put(side, name) : undefined} />}
            {preset && <WhoCard preset={presetName(preset, t.lang)} onPresets={onPresets} />}
          </div>
        )}
      </div>
    </div>
  );
}

/** The Cloudflare edition builds and hands out no lists. */
function NoBlocking() {
  const t = useTx();
  return (
    <section className="card bk-no">
      <span className="bk-ic" aria-hidden="true">
        <Svg d={path.noFile} />
      </span>
      <div>
        <h2>{t("dn.bk.edgeT")}</h2>
        <p>{t("dn.bk.edgeS")}</p>
      </div>
    </section>
  );
}

/** Whom the blocking reaches, and, once the nodes report their resolver, what each of them holds. */
function WhoCard({ preset, onPresets }: { preset: string; onPresets: () => void }) {
  const t = useTx();
  const nodes = (useQuery(nodesQuery).data?.nodes ?? []).filter((n) => n.resolver && n.status !== NodeStatus.RETIRED);
  return (
    <section className="card" aria-labelledby="bk-who">
      <div className="bk-h">
        <h3 id="bk-who">{t("dn.bk.who")}</h3>
      </div>
      <p className="bk-p">{t("dn.bk.whoText", { preset, ads: t("subs.dns.blockAds") })}</p>
      {nodes.length > 0 && (
        <ul>
          {nodes.map((n) => (
            <NodeRow key={n.id} node={n} />
          ))}
        </ul>
      )}
      <p className="bk-ft">{t("dn.bk.whoApps")}</p>
      <button type="button" className="bk-go" onClick={onPresets}>
        {t("dn.bk.openPresets")}
        <Svg d={path.arrowR} />
      </button>
    </section>
  );
}

/** What a node blocks now. The names it holds say so only while it answers everybody; the fallback path blocks like the usual one. */
function NodeRow({ node }: { node: Plain<Node> }) {
  const t = useTx();
  const fmt = useFmt();
  const r = node.resolver!;
  const old = r.state === NodeResolverState.AGENT_OLD || (node.nodeResolverEnabled && !r.blockSupported);
  const text = old
    ? t("dn.bk.nodeOld")
    : !node.nodeResolverEnabled
      ? t("dn.bk.nodeOff")
      : r.state === NodeResolverState.DOWN
        ? t("rsv.st.down") // whether it still blocks is not known: the list may answer while nothing else does
        : r.state === NodeResolverState.UNKNOWN
          ? t("rsv.st.unknown")
          : r.blockNames === 0
            ? t("dn.bk.nodeNone")
            : r.state === NodeResolverState.DEGRADED
              ? t("dn.bk.nodePart")
              : t.n("dn.bk.names", r.blockNames, { n: fmt.num(r.blockNames, 0), ago: fmt.ago(r.blockUpdatedUnix) });
  return (
    <li className="bk-nd">
      <Flag code={node.countryCode} size={14} />
      <b className="mono">{node.name}</b>
      <span>{text}</span>
    </li>
  );
}
