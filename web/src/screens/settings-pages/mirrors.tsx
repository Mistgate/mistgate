import { useQuery } from "@tanstack/react-query";
import { useId, useLayoutEffect, useRef, useState, type MouseEvent, type ReactNode } from "react";
import { CopyButton } from "@/components/copy-button";
import { Flag } from "@/components/ui/flag";
import { IconButton } from "@/components/ui/icon-button";
import { Icon } from "@/components/ui/icons";
import { Menu, MenuItem } from "@/components/ui/menu";
import { useToast } from "@/components/ui/toast";
import { plainText, useT } from "@/i18n";
import { cx } from "@/lib/cx";
import { useFmt } from "@/lib/format";
import { mirrorsQuery, nodesQuery } from "@/lib/queries";
import { mirrorState, type Mirror } from "@/lib/submirror";
import { useNow } from "@/lib/time";
import { G } from "../users/user-bits";
import { EYE, LINK, MirrorDialog, MirrorOffDialog, type MirrorFormDemo } from "./mirror-dialogs";
import { BusyButton, Sec, Spin } from "./sx-bits";
import "./mirrors.css";

type Asked = { kind: "new" | "rename" | "off"; nodeId?: string };
/** What a dev-kit scene opens: a row, a window. */
export type MirrorsDemo = { open?: string; window?: Asked; form?: MirrorFormDemo };

const CLOCK = "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 7.5V12l3 2";

/**
 * "Subscription mirrors" (the board's PnMrCard): the nodes that serve the subscriptions when the panel cannot be reached, for the owner.
 * `addressed` is whether the panel has a subscription address: without one a mirror has nowhere to pass a request on to.
 */
export function MirrorsCard({ addressed, demo }: { addressed: boolean; demo?: MirrorsDemo }) {
  const t = useT();
  const q = useQuery(mirrorsQuery);
  const mirrors = q.data?.mirrors ?? [];
  const max = q.data?.max ?? 0;
  const full = !!q.data && mirrors.length >= max;
  const [open, setOpen] = useState(demo?.open ?? "");
  const [asked, setAsked] = useState<Asked | null>(demo?.window ?? null);
  const heading = useRef<HTMLSpanElement>(null);
  const trigger = useRef<HTMLElement | null>(null);
  const target = mirrors.find((m) => m.nodeId === asked?.nodeId);
  const shown = asked && (asked.kind === "new" || target) ? asked : null;

  if (asked && asked.kind !== "new" && q.data && !target) setAsked(null); // or the window would open by itself when the mirror is back

  // only the window that asks for it: a slow answer may come when another one is open
  const close = () => setAsked((now) => (now === asked ? null : now));
  const ask = (next: Asked, from: HTMLElement | null) => {
    trigger.current = from;
    setAsked(next);
  };
  useLayoutEffect(() => {
    if (asked || !trigger.current) return;
    const from = trigger.current;
    trigger.current = null;
    // after the window's own focus cleanup; the row of a mirror that was turned off is gone
    queueMicrotask(() => (from.isConnected ? from : heading.current)?.focus({ preventScroll: true }));
  }, [asked]);

  const add = { disabled: full || !addressed, onClick: (e: MouseEvent<HTMLElement>) => ask({ kind: "new" }, e.currentTarget), children: t("set.domains.mirror.add") };

  return (
    <Sec
      tone="sage"
      d="M4 4.5h10v6H4zM10 13.5h10v6H10zM7 7.5h.01M13 16.5h.01M7 10.5v6h3"
      className="mr-c"
      data-card="mirrors"
      title={<span ref={heading} tabIndex={-1}>{t("set.domains.mirror.title")}</span>}
      aside={
        mirrors.length > 0 && (
          <>
            <span className="mr-n mono">{t("set.domains.mirror.count", { n: mirrors.length, max })}</span>
            <BusyButton size="sm" {...add} />
          </>
        )
      }
    >
      {q.isPending && (
        <div className="mr-sk" role="status" aria-busy="true" aria-label={t("set.domains.mirror.loading")}>
          <i className="sk" />
          <i className="sk" />
        </div>
      )}
      {q.isError && !q.data && (
        <div className="mr-er" role="alert">
          <i className="rw-gl bad" aria-hidden />
          <div>
            <b>{t("set.domains.mirror.loadFailed")}</b>
            <span>{t("set.domains.mirror.loadFailedHint")}</span>
          </div>
          <BusyButton size="sm" busy={q.isFetching} onClick={() => void q.refetch()}>{t("sx.err.retry")}</BusyButton>
        </div>
      )}
      {q.data && !addressed && (
        <p className="mr-na"><i className="rw-gl part" aria-hidden /><span>{t("err.sub_mirror_no_public_address")}</span></p>
      )}
      {q.data && addressed && mirrors.length === 0 && <Empty><BusyButton variant="primary" {...add} /></Empty>}
      {mirrors.length > 0 && (
        <>
          {mirrors.map((m) => (
            <MirrorRow key={m.nodeId} mirror={m} open={open === m.nodeId} onToggle={() => setOpen(open === m.nodeId ? "" : m.nodeId)} onAsk={ask} />
          ))}
          <div className="mr-f">
            {mirrors.length === 1 && <p>{t("set.domains.mirror.onlyOne")}</p>}
            {full && <p>{t("err.sub_mirror_limit", { max })}</p>}
            <p>{t("set.domains.mirror.foot")}</p>
          </div>
        </>
      )}
      {shown?.kind === "off" && target && <MirrorOffDialog mirror={target} onClose={close} />}
      {shown && shown.kind !== "off" && <MirrorDialog mirror={shown.kind === "rename" ? target : undefined} mirrors={mirrors} demo={demo?.form} onClose={close} />}
    </Sec>
  );
}

function Empty({ children }: { children: ReactNode }) {
  const t = useT();
  return (
    <div className="mr-e">
      <div>
        <p>{t("set.domains.mirror.intro")}</p>
        <ul>
          {([[CLOCK, "early"], [LINK, "link"], [EYE, "reads"]] as const).map(([d, tip]) => (
            <li key={tip}><G d={d} size={16} stroke={1.5} />{t(`set.domains.mirror.tip.${tip}`)}</li>
          ))}
        </ul>
        {children}
      </div>
      <div className="mr-s" role="img" aria-label={t("set.domains.mirror.fig")}>
        <div className="a">{t("set.domains.mirror.fig.app")}</div>
        <svg viewBox="0 0 56 136" preserveAspectRatio="none" aria-hidden>
          <path className="x" vectorEffect="non-scaling-stroke" d="M4 60C28 60 20 28 52 28" />
          <path className="y" vectorEffect="non-scaling-stroke" d="M4 76C28 76 20 108 50 108" />
          <path className="y" vectorEffect="non-scaling-stroke" d="M46 104l5 4-5 4" />
        </svg>
        <div className="p">{t("set.domains.mirror.fig.panel")}<em>{t("set.domains.mirror.fig.panelDown")}</em></div>
        <div className="m">{t("set.domains.mirror.fig.node")}<em>{t("set.domains.mirror.fig.nodeUp")}</em></div>
      </div>
    </div>
  );
}

function MirrorRow({ mirror: m, open, onToggle, onAsk }: { mirror: Mirror; open: boolean; onToggle: () => void; onAsk: (next: Asked, from: HTMLElement | null) => void }) {
  const t = useT();
  const id = useId();
  const toast = useToast();
  const menu = useRef<HTMLButtonElement>(null);
  const node = useQuery(nodesQuery).data?.nodes.find((n) => n.id === m.nodeId);
  const state = mirrorState(t, m);

  async function copy() {
    try {
      await navigator.clipboard.writeText(plainText(m.url));
      toast(t("common.copied"));
    } catch {
      toast(t("common.copyFailed"));
    }
  }

  return (
    <div className="mr-w">
      {/* a wide target for the mouse; the arrow at the end is the control */}
      <div className="mr-r" onClick={onToggle}>
        <div className="mr-nd">
          <Flag code={node?.countryCode ?? ""} size={14} />
          <b className="mono" dir="ltr">{m.nodeName}</b>
          <span className="mr-ci">{node?.location}</span>
        </div>
        <span className="mr-ad mono"><bdi dir="ltr" title={m.name}>{m.name}</bdi></span>
        <div className={cx("mr-st", state.tone)}>
          {state.tone === "busy" ? <Spin /> : <i className={cx("rw-gl", state.tone)} aria-hidden />}
          <div>
            <b>{state.title}</b>
            {state.sub && <span className="mr-ss">{state.sub}</span>}
          </div>
        </div>
        <div className="mr-mw" onClick={(e) => e.stopPropagation()}>
          <Menu narrow trigger={<IconButton ref={menu} aria-label={`${t("set.domains.mirror.actions")} ${m.nodeName}`}><Icon name="ellipsis" size={18} strokeWidth={2.5} /></IconButton>}>
            {m.url && (
              <MenuItem onClick={() => void copy()}>
                <G d="M9 9h10v11H9zM15 9V4H5v11h4" size={16} stroke={1.5} />
                {t("set.domains.mirror.copyAddress")}
              </MenuItem>
            )}
            <MenuItem onClick={() => onAsk({ kind: "rename", nodeId: m.nodeId }, menu.current)}>
              <G d="M4 20h4L19 9l-4-4L4 16z" size={16} stroke={1.5} />
              {t("set.domains.mirror.rename")}
            </MenuItem>
            <MenuItem danger onClick={() => onAsk({ kind: "off", nodeId: m.nodeId }, menu.current)}>
              <G d="M12 4v8M7.5 6.8a7 7 0 1 0 9 0" size={16} stroke={1.5} />
              {t("set.domains.mirror.turnOff")}
            </MenuItem>
          </Menu>
        </div>
        <IconButton
          className="mr-x"
          aria-label={`${t("set.domains.mirror.details")} ${m.nodeName}`}
          aria-expanded={open}
          aria-controls={open ? id : undefined}
          onClick={(e) => {
            e.stopPropagation();
            onToggle();
          }}
        >
          <Icon name="chevronDown" />
        </IconButton>
      </div>
      {open && <Details id={id} mirror={m} />}
    </div>
  );
}

function Details({ id, mirror: { url, status: s } }: { id: string; mirror: Mirror }) {
  const t = useT();
  const fmt = useFmt();
  const now = useNow();
  const cert = !s ? "certNo" : s.certPublic ? "certYes" : s.certError && s.certError !== "rateLimited" ? "certBad" : "certNo";
  return (
    <div className="mr-d" id={id}>
      {url && (
        <div className="mr-a">
          <span>{t("set.domains.mirror.address")}</span>
          <div className="an-code">
            <code className="mono" dir="ltr">{url}</code>
            <CopyButton value={url} />
          </div>
          <small>{t("set.domains.mirror.addressHint")}</small>
        </div>
      )}
      <dl className="mr-dl">
        <div>
          <dt>{t("set.domains.mirror.keeps")}</dt>
          <dd>{s?.snapshots ? t.n("set.domains.mirror.keepsLists", s.snapshots, { size: fmt.bytes(s.bytes) }) : t("set.domains.mirror.keepsNone")}</dd>
        </div>
        {s?.error !== "role_not_saved" && ( // then it is about the name the mirror had before
          <div>
            <dt>{t("set.domains.mirror.cert")}</dt>
            <dd>{t(`set.domains.mirror.${cert}`)}</dd>
          </div>
        )}
        <div>
          <dt>{t("set.domains.mirror.lastPass")}</dt>
          <dd>{s?.lastPassUnix ? fmt.ago(s.lastPassUnix, now) : t("set.domains.mirror.never")}</dd>
        </div>
        <div className="h"><dt>{t("set.domains.mirror.sinceStart")}</dt></div>
        <div>
          <dt>{t("set.domains.mirror.served")}</dt>
          <dd>{s ? fmt.num(s.served) : "—"}</dd>
        </div>
        <div>
          <dt>{t("set.domains.mirror.refused")}</dt>
          <dd>{s ? fmt.num(s.refusedDevices) : "—"}</dd>
        </div>
      </dl>
    </div>
  );
}
