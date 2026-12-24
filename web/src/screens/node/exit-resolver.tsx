import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { CopyButton } from "@/components/copy-button";
import { buttonClass } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { NodeResolverMode, NodeResolverState, type GetNodeResponse } from "@/gen/mistgate/admin/v1/node_pb";
import { useT } from "@/i18n";
import { cx } from "@/lib/cx";
import { useFmt } from "@/lib/format";
import type { Plain } from "@/lib/plain";
import { ADDRESSES, answersNow, NODE_PRESET, queryShare, resolverStateNow, resolverTone, resolverWhy, type ResolverTone } from "@/lib/resolver";
import { useNow } from "@/lib/time";
import { useIsOwner } from "@/lib/updates";
import { BlockingLink, Filled, PresetsLink, serverPath, slidersPath, syncPath, warnPath } from "@/screens/dns/resolver-parts";
import { useResolverSwitch } from "@/screens/dns/resolver-switch";
import { Glyph, glyphs } from "@/screens/overview-parts";
import { dnsPresetsQuery } from "@/screens/subscriptions/queries";
import "@/screens/dns/resolver.css";

const S = NodeResolverState;

/**
 * "Mistgate resolver on this node", the first card of the Exit tab (the board's PnRsExit): the switch, what the node does with people's
 * DNS in a sentence, and how it does. A panel that does not send the state yet (Node.resolver unset) leaves the switch and "on" or "off".
 */
export function ResolverCard({ node }: { node: NonNullable<Plain<GetNodeResponse>["node"]> }) {
  const t = useT();
  const fmt = useFmt();
  const now = useNow();
  const owner = useIsOwner();
  const dns = useQuery(dnsPresetsQuery).data;
  const preset = dns?.presets.find((p) => p.id === NODE_PRESET);
  const sw = useResolverSwitch({ id: node.id, name: node.name, countryCode: node.countryCode, enabled: node.nodeResolverEnabled });
  const { on } = sw;
  const state = resolverStateNow(node.resolver, on);
  const r = node.resolver && { ...node.resolver, state };
  const tone = resolverTone(state);
  const old = r ? state === S.AGENT_OLD : !node.nodeResolverSupported;
  const counted = state === S.OK || state === S.FALLBACK;
  const address = answersNow(node.resolver, on) && dns?.resolverReadiness?.address;
  const day = counted ? r?.day : undefined;
  // the preset is there and nobody was given this node's address in any way
  const unused = counted && preset?.userCount === 0 && !r?.addressGiven && !day?.queries;

  const sentences = (...list: (string | false)[]) => list.filter(Boolean).join(t("rsv.sep"));
  const why = resolverWhy(t, fmt, r, { enabled: on, now });
  const lead = (): string => {
    switch (state) {
      case S.OFF:
        return r?.addressGiven ? t("rsv.ex.standby") : t("rsv.why.off");
      case S.OK:
      case S.FALLBACK:
        return t(r?.mode === NodeResolverMode.SERVERS ? "rsv.ex.servers" : "rsv.ex.self");
      case S.DOWN: {
        const time = r?.stateSinceUnix ? fmt.stamp(r.stateSinceUnix) : "";
        return sentences(time ? t(on ? "rsv.ex.downSince" : "rsv.ex.downOffSince", { time }) : t(on ? "rsv.ex.down" : "rsv.ex.downOff"), why);
      }
      case S.DEGRADED:
        return sentences(t("rsv.ex.awg"), why);
      case S.AGENT_OLD:
        return t(on ? "rsv.ex.on" : "rsv.why.off");
    }
    return t(on ? "rsv.ex.on" : "rsv.ex.off");
  };

  const notes = [
    // said only where it does forward: not by an agent without the resolver, not by a node that does not answer
    state === S.OFF && r?.addressGiven && t("rsv.ex.standbyNote"),
    owner && state === S.OFF && !r?.addressGiven && t("rsv.ex.offNote"),
    // a node whose agent has never come has nothing to update yet
    old && !node.agentVersion && t("node.status.pending"),
    !owner && t("rsv.ownerOnly"),
  ].filter((x): x is string => !!x);

  return (
    <section className="relative overflow-hidden rounded-card border border-line bg-surface" aria-labelledby="rsv-ex-title">
      <div className={cx("rsv-sw", tone)}>
        <span className={cx("rsv-ic", tone === "bad" ? "bad" : on && !old && state !== S.UNKNOWN && "ok")} aria-hidden>
          <Glyph d={tone === "bad" ? warnPath : serverPath} size={20} stroke={1.5} />
        </span>
        <div className="nd-wt">
          <h3 id="rsv-ex-title">{t("rsv.ex.title")}</h3>
          <span>
            <span id="rsv-ex-lead">{lead()}</span>
            {tone === "bad" && (
              <Link to="/nodes/$id" params={{ id: node.id }} search={{ tab: "doctor" }} className="rsv-lk">
                {t("rsv.ex.doctor")}
              </Link>
            )}
          </span>
        </div>
        {/* an old agent cannot be told to start; one that already runs the resolver can still be told to stop */}
        {owner && <Switch checked={on} onCheckedChange={sw.press} disabled={old && !on} aria-labelledby="rsv-ex-title" aria-describedby="rsv-ex-lead" />}
      </div>
      {notes.map((x) => (
        <p key={x} className="rsv-p">
          {x}
        </p>
      ))}
      {unused && (
        <p className="rsv-u">
          <Glyph d={slidersPath} size={16} stroke={1.5} />
          <span>{t("rsv.ex.unused")}</span>
          <PresetsLink />
        </p>
      )}
      {address && (
        <p className="rsv-ad">
          <span>
            <Filled say={(hole) => t("rsv.adr.node", { address: hole })}>
              <bdi className="rsv-m">{address}</bdi>
            </Filled>
          </span>
          <CopyButton value={address} iconOnly label={t("common.labeled", { label: t("common.copy"), value: address })} />
          <Link to="/dns" search={{ tab: "resolver" }} hash={ADDRESSES} className="rsv-lk">
            {t("rsv.adr.more")}
          </Link>
        </p>
      )}
      {state === S.OK && (
        <Block tone="ok" icon={glyphs.check} title={t(r?.mode === NodeResolverMode.SERVERS ? "rsv.ex.ok.servers" : "rsv.ex.ok.self")}>
          {!r?.checkedUnix ? t("rsv.ex.first") : r.latencyMs > 0 ? t("rsv.ex.took", { ms: fmt.num(r.latencyMs, 0), ago: fmt.ago(r.checkedUnix, now) }) : t("rsv.why.checked", { ago: fmt.ago(r.checkedUnix, now) })}
        </Block>
      )}
      {state === S.FALLBACK && (
        <Block tone="warn" icon={warnPath} title={r?.stateSinceUnix ? t("rsv.ex.fallbackSince", { time: fmt.stamp(r.stateSinceUnix) }) : t("rsv.ex.fallback")}>
          {why}
        </Block>
      )}
      {state === S.UNKNOWN && (
        <Block tone="off" icon="M6 12h12" title={t("rsv.ex.unknown")}>
          {why}
        </Block>
      )}
      {old && node.agentVersion && (
        <Block
          tone="warn"
          icon={syncPath}
          title={t(on ? "rsv.ex.oldOn" : "rsv.ex.old")}
          action={
            owner && (
              <Link to="/updates" className={buttonClass("secondary", "md")}>
                {t("rsv.ex.updates")}
              </Link>
            )
          }
        >
          <Filled say={(hole) => t(on ? "rsv.ex.oldOnText" : "rsv.ex.oldText", { version: hole })}>
            <bdi className="rsv-m">{node.agentVersion}</bdi>
          </Filled>
        </Block>
      )}
      {day && (
        <p className="rsv-d">
          {day.queries > 0
            ? sentences(t("rsv.ex.day", { cache: queryShare(t, fmt, day.cacheHits, day.queries), blocked: queryShare(t, fmt, day.blocked, day.queries) }), t("rsv.plus.nolog"))
            : t("rsv.ex.dayNone")}
        </p>
      )}
      {on && !old && (
        <p className="rsv-ft">
          <Filled say={(hole) => t("rsv.ex.lists", { link: hole })}>
            <BlockingLink />
          </Filled>
        </p>
      )}
      {sw.dialog}
    </section>
  );
}

/** The framed line of the card: how the node answers, or what to do first. */
function Block({ tone, icon, title, action, children }: { tone: ResolverTone; icon: string; title: string; action?: ReactNode; children: ReactNode }) {
  return (
    <div className="rsv-b">
      <span className={cx("rsv-ic", tone)} aria-hidden>
        <Glyph d={icon} size={16} stroke={1.5} />
      </span>
      <div>
        <b>{title}</b>
        <span>{children}</span>
      </div>
      {action}
    </div>
  );
}
