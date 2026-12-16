import { Button } from "@/components/ui/button";
import { useT } from "@/i18n";
import type { Matrix } from "@/lib/nodecheck";
import { useAssistant } from "@/screens/decoys/parts";
import { countryIn } from "@/lib/health";
import { CheckCard, Ico, Reading, StateDot, paths, type Read } from "./parts";
import { neverRun, outboundOf, REACH_COUNTRY } from "./model";
import { Body, type Env } from "./sections";

const verdictWord = { open: "ck.ru.v.open", blocked: "ck.ru.v.blocked", refused: "ck.ru.v.refused", unknown: "ck.ru.v.unknown" } as const;
const verdictDot = { open: "ok", blocked: "crit", refused: "warn", unknown: "off" } as const;

/** A node in the country itself: what is cut on its way out, the DPI seen from it (the board's "Нода в России"). */
export function RussiaSection({ env, read }: { env: Env; read: Read<Matrix | null> }) {
  const t = useT();
  const assistant = useAssistant();
  return (
    <CheckCard label={t("ck.tile.fleet")} title={t("ck.ru.title", { country: countryIn(t, REACH_COUNTRY) })}>
      <Reading read={read}>{(m) => <RussiaBody env={env} m={m} ask={assistant.off ? null : () => assistant.ask(t("ck.ru.q", { name: env.c.name }))} />}</Reading>
    </CheckCard>
  );
}

function RussiaBody({ env, m, ask }: { env: Env; m: Matrix | null; ask: (() => void) | null }) {
  const { t } = env.c;
  const o = outboundOf(m);
  const out = m?.outbound;
  const head = out?.head ?? neverRun("dpi_from_node", 4);
  const refOk = out?.referenceBlocked === "ok" && out?.referenceOpen === "ok";
  const refWhy = out?.referenceOpen === "failed" ? "failed" : (out?.referenceBlocked ?? "");
  return (
    <>
      <Body env={env} head={head} hasData={o.targets.length > 0}>
        <div className="flex flex-col gap-5">
          <div className="ck-big">
            <div>
              <span className={`ck-bv ${o.known.length === 0 ? "mu" : ""}`}>{t("ck.port.of", { open: o.open.length, n: o.known.length })}</span>
              <span className="ck-bl">{t("ck.ru.c1")}</span>
              <span className="ck-bs">{t("ck.ru.c1s", { nodes: o.nodes, ports: o.ports })}</span>
            </div>
            <div>
              <span className={`ck-bv ${o.cut.length > 0 ? "crit" : ""}`}>{o.cut.length}</span>
              <span className="ck-bl">{t("ck.ru.c2")}</span>
              <span className="ck-bs">{o.cut.length > 0 ? o.cut.map((x) => `${x.nodeName} ${x.port}/${x.proto}${x.dpiHop ? `, ${t("ck.ru.hop", { n: x.dpiHop })}` : ""}`).join("; ") : t("ck.ru.c2none")}</span>
            </div>
            <div>
              <span className={`ck-bv ${refOk ? "" : "warn"}`}>{refOk ? t("ck.ru.ref.ok") : t("ck.ru.ref.bad")}</span>
              <span className="ck-bl">{t("ck.ru.c3")}</span>
              <span className="ck-bs">{refOk ? t("ck.ru.c3ok") : t(`ck.ru.why.${["refs_pass", "no_hops", "no_dpi_hop", "failed"].includes(refWhy) ? refWhy : "failed"}` as "ck.ru.why.failed")}</span>
            </div>
          </div>
          <div className="ck-tb out" role="table" aria-label={t("ck.ru.title")}>
            <div className="ck-tr hd" role="row">
              <span>{t("ck.ru.h.node")}</span>
              <span>{t("ck.ru.h.port")}</span>
              <span>{t("ck.ru.h.result")}</span>
              <span>{t("ck.ru.h.hop")}</span>
              <span className="r">{t("ck.ru.h.rtt")}</span>
            </div>
            {o.targets.map((x) => {
              const v = x.verdict in verdictWord ? (x.verdict as keyof typeof verdictWord) : "unknown";
              return (
                <div className="ck-tr" key={`${x.nodeName}-${x.port}-${x.proto}`} role="row">
                  <span className="mono">{x.nodeName}</span>
                  <span className="mono">
                    {x.port}/{x.proto}
                  </span>
                  <span className={`ck-v ${v === "blocked" ? "crit" : v === "open" ? "" : v === "unknown" ? "mu" : "warn"}`}>
                    <StateDot kind={verdictDot[v]} />
                    {t(verdictWord[v])}
                    {x.note && <span className="mu">{t(x.note === "udp_not_supported_by_tspuprobe" ? "ck.ru.n.udp" : x.note === "control_failed" ? "ck.ru.n.control" : "ck.ru.n.other")}</span>}
                  </span>
                  <span className="se">{x.dpiHop ? t("ck.ru.hop", { n: x.dpiHop }) : "-"}</span>
                  <span className="r mono">{x.rttMs ? x.rttMs : "-"}</span>
                </div>
              );
            })}
          </div>
        </div>
      </Body>
      <div className="ck-foot">
        <span className="ck-sp">{t("ck.ru.foot", { targets: o.targets.length, ports: o.ports })}</span>
        {ask && (
          <Button size="md" variant="secondary" onClick={ask}>
            <Ico d={paths.sparkle} />
            {t("hlp.ask.button")}
          </Button>
        )}
      </div>
    </>
  );
}
