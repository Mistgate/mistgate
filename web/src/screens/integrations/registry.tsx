import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { Button, buttonClass } from "@/components/ui/button";
import { useT, type T } from "@/i18n";
import { accessQuery, askAssistant } from "@/lib/assistant";
import { cx } from "@/lib/cx";
import { useFmt } from "@/lib/format";
import {
  attention,
  descKey,
  fixKey,
  fixTargetOf,
  groupColumns,
  groupKey,
  isBad,
  isBroken,
  kindKey,
  kindOf,
  knownGroups,
  nameKey,
  reasonKey,
  statusTool,
  targetOf,
  toolsOf,
  type IgRow,
  type Kind,
  type Target,
} from "@/lib/igstatus";
import { Dlg, Gl } from "../ai/bits";

// The registry of the Integrations screen, as the board draws it (PnIg): what needs a look on top, then the groups, each with the rows that are
// broken and the rest folded into one line. One status model for every row; a row opens its details, the details lead to where it is set up.

/** The state of a row as a coloured dot (the board's .ck-d0): green is the accent, ring is "nothing to see". */
const dotOf: Record<Kind, string> = { ok: "ok", warn: "warn", crit: "crit", wait: "sky", off: "off", none: "off", edge: "off", blind: "off", no: "off", owner: "off" };
const toneOf: Record<Kind, string> = { ok: "ok", warn: "warn", crit: "crit", wait: "sky", off: "mu", none: "mu", edge: "mu", blind: "mu", no: "mu", owner: "mu" };

export const Dot = ({ kind }: { kind: Kind }) => <i className={cx("ck-d0", dotOf[kind])} aria-hidden="true" />;

/** The words of a row's reason; a code the SPA has no words for is shown as is (the server's codes are a fixed dictionary, never free text). */
export function reasonText(t: T, r: Pick<IgRow, "reason" | "count">): string {
  if (!r.reason) return "";
  const key = reasonKey(r.reason);
  return key ? t.n(key, r.count) : t("igr.r.other", { code: r.reason });
}

/** The line under a row's name: why it is in its state, or what it is. A non-owner's row says only that the owner sees it. */
export function lineOf(t: T, r: IgRow, kind: Kind): string {
  if (kind === "owner") return t("igr.d.owner");
  return reasonText(t, r) || t(descKey(r.id));
}

const nameOf = (t: T, id: string) => (knownRow(id) ? t(nameKey(id)) : id);
const knownRow = (id: string) => id in toolsOf || id === "sso";

function Glyph({ kind }: { kind: "ok" | "bad" | "crit" | "sky" }) {
  return (
    <span className={cx("ck-gl", kind)} aria-hidden="true">
      <svg viewBox="0 0 12 12">
        <path d={kind === "ok" ? "M2.5 6.2l2.3 2.3 4.7-5" : "M6 3v3.5M6 8.6h.01"} />
      </svg>
    </span>
  );
}

/** A link to a place of the panel; the server's `page` is a path with a query. */
function Go({ target, className, onClick, children }: { target: Target; className?: string; onClick?: () => void; children: React.ReactNode }) {
  return (
    <Link to={target.to as never} search={target.search as never} className={className} onClick={onClick}>
      {children}
    </Link>
  );
}

/** The question the assistant gets for a broken row: its name, state and reason, nothing else. */
export function questionOf(t: T, r: IgRow, kind: Kind): string {
  const name = nameOf(t, r.id);
  const state = t(kindKey(kind));
  const why = reasonText(t, r);
  return why ? t("igr.ask.q", { name, state, reason: why }) : t("igr.ask.q0", { name, state });
}

function useCanAsk(): boolean {
  const access = useQuery(accessQuery).data;
  return (access?.available ?? false) || access?.reason === "no_provider";
}

// ---------------------------------------------------------------------------------------------------
// What needs a look

function Tags({ ids, rows, empty }: { ids: string[]; rows: Map<string, IgRow>; empty: string }) {
  const t = useT();
  if (ids.length === 0) return <span className="ir-none">{empty}</span>;
  return (
    <>
      {ids.map((id) => {
        const row = rows.get(id);
        return (
          <span key={id} className={cx("tag", row && isBad(kindOf(row)) && "crit")}>
            {nameOf(t, id)}
          </span>
        );
      })}
    </>
  );
}

function AttentionItem({ row, rows, open, onToggle, canAsk }: { row: IgRow; rows: Map<string, IgRow>; open: boolean; onToggle: () => void; canAsk: boolean }) {
  const t = useT();
  const fmt = useFmt();
  const kind = kindOf(row);
  const name = nameOf(t, row.id);
  const target = fixTargetOf(row);
  const hasMore = row.dependsOn.length + row.affects.length > 0;
  const why = reasonText(t, row) || t(descKey(row.id));
  return (
    <div className="ir-ai" data-row={row.id}>
      <Glyph kind={kind === "crit" ? "crit" : kind === "wait" ? "sky" : "bad"} />
      <div className="ir-ait">
        <b>{t(`igr.att.${kind === "crit" ? "crit" : kind === "wait" ? "wait" : "warn"}`, { name })}</b>
        <span>{why}</span>
      </div>
      <div className="ir-aa">
        {hasMore && (
          <Button size="sm" aria-expanded={open} onClick={onToggle}>
            {open ? t("igr.att.hide") : t("igr.att.why")}
          </Button>
        )}
        {canAsk && isBroken(kind) && (
          <Button size="sm" onClick={() => askAssistant(questionOf(t, row, kind))}>
            {t("igr.att.assist")}
          </Button>
        )}
        {target && (
          <Go target={target} className={buttonClass(kind === "crit" ? "primary" : "secondary", "sm")}>
            {t(fixKey(row))}
          </Go>
        )}
      </div>
      {open && (
        <dl className="ir-dep">
          <div>
            <dt>{t("igr.dep.what")}</dt>
            <dd>{[why, row.lastOkUnix > 0 ? t("igr.dep.lastOk", { when: fmt.ago(row.lastOkUnix) }) : t("igr.dep.noOk")].join(". ")}</dd>
          </div>
          <div>
            <dt>{t("igr.dep.needs")}</dt>
            <dd>
              <Tags ids={row.dependsOn} rows={rows} empty={t("igr.dep.none")} />
            </dd>
          </div>
          <div>
            <dt>{t("igr.dep.affects")}</dt>
            <dd>
              <Tags ids={row.affects} rows={rows} empty={t("igr.dep.none")} />
            </dd>
          </div>
        </dl>
      )}
    </div>
  );
}

function AttentionCard({ list, rows, checkedUnix }: { list: IgRow[]; rows: Map<string, IgRow>; checkedUnix: number }) {
  const t = useT();
  const fmt = useFmt();
  // the first one that is broken is open, as the board opens the first (what it breaks is the news)
  const [open, setOpen] = useState<string | null>(list.find((r) => kindOf(r) === "crit")?.id ?? null);
  const canAsk = useCanAsk();
  return (
    <section className="card ir-att" aria-label={t("igr.att.t")}>
      <div className="ch">
        <h3>
          {t("igr.att.t")}
          <span className="ck-n">{list.length}</span>
        </h3>
        {checkedUnix > 0 && <span className="ck-meta">{t("igr.checked", { when: fmt.ago(checkedUnix) })}</span>}
      </div>
      {list.map((r) => (
        <AttentionItem key={r.id} row={r} rows={rows} open={open === r.id} onToggle={() => setOpen(open === r.id ? null : r.id)} canAsk={canAsk} />
      ))}
    </section>
  );
}

// ---------------------------------------------------------------------------------------------------
// Everything works

/** The counts of the calm card, said in words: what works, what is off, what the panel cannot see, what only the owner sees. */
export function calmLine(t: T, rows: IgRow[], checkedUnix: number, ago: (unix: number) => string): string {
  const kinds = rows.map(kindOf);
  const count = (f: (k: Kind) => boolean) => kinds.filter(f).length;
  const parts: string[] = [];
  const ok = count((k) => k === "ok");
  const idle = count((k) => k === "off" || k === "none" || k === "edge");
  const blind = count((k) => k === "blind");
  const owner = count((k) => k === "owner");
  if (ok) parts.push(t("igr.calm.ok", { n: ok }));
  if (idle) parts.push(t("igr.calm.idle", { n: idle }));
  if (blind) parts.push(t("igr.calm.blind", { n: blind }));
  if (owner) parts.push(t("igr.calm.owner", { n: owner }));
  const tail = checkedUnix > 0 ? ` ${t("igr.calm.checked", { when: ago(checkedUnix) })}` : "";
  return `${parts.join(", ")}.${tail}`;
}

function CalmCard({ rows, checkedUnix }: { rows: IgRow[]; checkedUnix: number }) {
  const t = useT();
  const fmt = useFmt();
  return (
    <section className="card ir-calm">
      <Glyph kind="ok" />
      <div>
        <b>{t("igr.calm.t")}</b>
        <span>{calmLine(t, rows, checkedUnix, fmt.ago)}</span>
      </div>
    </section>
  );
}

// ---------------------------------------------------------------------------------------------------
// The groups

type Item = { id: string; row: IgRow | null; kind: Kind };

/** The row of what the panel has no state for: SSO is not in Mistgate, and the board says so (an empty place would say nothing). */
const ssoItem: Item = { id: "sso", row: null, kind: "no" };

function Row({ item, onOpen }: { item: Item; onOpen: (id: string) => void }) {
  const t = useT();
  const r = item.row;
  const where = r ? targetOf(r)?.where : null;
  const body = (
    <>
      <div className="ir-rn">
        <b>{nameOf(t, item.id)}</b>
        <span>{r ? lineOf(t, r, item.kind) : t(descKey(item.id))}</span>
      </div>
      <span className={cx("ir-st", toneOf[item.kind])}>
        <Dot kind={item.kind} />
        {t(kindKey(item.kind))}
      </span>
    </>
  );
  // a row the panel has no state for is not a button: there is nothing behind it
  if (!r) return <div className={cx("ir-r", "still")}>{body}</div>;
  return (
    <button type="button" className={cx("ir-r", item.kind === "crit" && "hot")} data-row={item.id} title={where ? t(where) : undefined} onClick={() => onOpen(item.id)}>
      {body}
      <span className="ir-go" aria-hidden="true">
        <Gl d="M9 6l6 6-6 6" />
      </span>
    </button>
  );
}

function Group({ id, items, onOpen }: { id: string; items: Item[]; onOpen: (id: string) => void }) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const bad = items.filter((x) => isBad(x.kind));
  const hid = items.filter((x) => !isBad(x.kind));
  const ok = items.filter((x) => x.kind === "ok").length;
  const meta = bad.length ? t.n("igr.g.bad", bad.length) : ok ? t("igr.g.ok", { ok, n: items.length }) : t("igr.g.none");
  const shown = open ? items : bad;
  return (
    <section className="card ir-g" data-group={id}>
      <div className="ch">
        <h3>{knownGroups.has(id) ? t(groupKey(id)) : id}</h3>
        <span className="ck-meta">{meta}</span>
      </div>
      {shown.map((x) => (
        <Row key={x.id} item={x} onOpen={onOpen} />
      ))}
      {hid.length > 0 && (
        <button type="button" className="ir-fold" aria-expanded={open} onClick={() => setOpen(!open)}>
          <span className="ir-fl">
            {hid.map((x) => (
              <span key={x.id} className="ir-fc">
                <Dot kind={x.kind} />
                {nameOf(t, x.id)}
              </span>
            ))}
          </span>
          <span className="ir-fm">{open ? t("igr.fold.less") : bad.length ? t("igr.fold.more", { n: hid.length }) : t("igr.fold.details")}</span>
        </button>
      )}
    </section>
  );
}

/** The rows by the server's group, in the board's order of columns; a group the SPA does not know goes to the end of the second column. */
function columnsOf(rows: IgRow[]): { id: string; items: Item[] }[][] {
  const by = new Map<string, Item[]>();
  for (const r of rows) {
    const list = by.get(r.group) ?? [];
    list.push({ id: r.id, row: r, kind: kindOf(r) });
    by.set(r.group, list);
  }
  by.set("updates", [...(by.get("updates") ?? []), ssoItem]);
  const known = new Set(groupColumns.flat());
  const extra = [...by.keys()].filter((g) => !known.has(g));
  return groupColumns.map((col, i) =>
    [...col, ...(i === groupColumns.length - 1 ? extra : [])].flatMap((g) => {
      const items = by.get(g);
      return items ? [{ id: g, items }] : [];
    }),
  );
}

// ---------------------------------------------------------------------------------------------------
// The details of one row

function Detail({ row, rows, onClose }: { row: IgRow; rows: Map<string, IgRow>; onClose: () => void }) {
  const t = useT();
  const fmt = useFmt();
  const kind = kindOf(row);
  const canAsk = useCanAsk();
  const target = kind === "owner" ? null : targetOf(row);
  const tools = kind === "owner" ? [] : [statusTool, ...(toolsOf[row.id] ?? [])];
  const why = reasonText(t, row);
  return (
    <Dlg
      title={nameOf(t, row.id)}
      onClose={onClose}
      className="ir-dlg"
      footer={
        <>
          {canAsk && isBroken(kind) && (
            <Button
              size="lg"
              onClick={() => {
                askAssistant(questionOf(t, row, kind));
                onClose();
              }}
            >
              {t("igr.att.assist")}
            </Button>
          )}
          {target && (
            <Go target={target} className={buttonClass("primary", "lg")} onClick={onClose}>
              {t("igr.dlg.open", { where: target.where ? t(target.where) : target.to })}
            </Go>
          )}
        </>
      }
    >
      <p className="ir-dd">{kind === "owner" ? t("igr.dlg.owner") : t(descKey(row.id))}</p>
      <dl className="ir-dl">
        <div>
          <dt>{t("igr.dlg.status")}</dt>
          <dd className={cx("ir-st", toneOf[kind])}>
            <Dot kind={kind} />
            {t(kindKey(kind))}
          </dd>
        </div>
        {kind !== "owner" && (
          <>
            {why && (
              <div>
                <dt>{t("igr.dlg.reason")}</dt>
                <dd>{why}</dd>
              </div>
            )}
            <div>
              <dt>{t("igr.dlg.last")}</dt>
              <dd>{row.lastOkUnix > 0 ? fmt.ago(row.lastOkUnix) : t("igr.dlg.never")}</dd>
            </div>
            {target?.where && (
              <div>
                <dt>{t("igr.dlg.where")}</dt>
                <dd>{t(target.where)}</dd>
              </div>
            )}
            {row.dependsOn.length > 0 && (
              <div>
                <dt>{t("igr.dep.needs")}</dt>
                <dd className="ir-tags">
                  <Tags ids={row.dependsOn} rows={rows} empty="" />
                </dd>
              </div>
            )}
            {row.affects.length > 0 && (
              <div>
                <dt>{t("igr.dep.affects")}</dt>
                <dd className="ir-tags">
                  <Tags ids={row.affects} rows={rows} empty="" />
                </dd>
              </div>
            )}
            <div>
              <dt>{t("igr.dlg.tools")}</dt>
              <dd className="ir-tags">
                {tools.map((x) => (
                  <code key={x} className="tag mono">
                    {x}
                  </code>
                ))}
              </dd>
              <dd className="ir-note">{t("igr.dlg.toolsNote")}</dd>
            </div>
          </>
        )}
      </dl>
    </Dlg>
  );
}

// ---------------------------------------------------------------------------------------------------
// The tab

export function RegistryTab({ rows, checkedUnix, rowId, onRow }: { rows: IgRow[]; checkedUnix: number; rowId?: string; onRow: (id: string | null) => void }) {
  const byId = new Map(rows.map((r) => [r.id, r]));
  const needs = attention(rows);
  const open = rowId ? byId.get(rowId) : undefined;
  const cols = columnsOf(rows);
  const bad = needs.length > 0;
  return (
    <div className="ir-tab">
      {bad ? <AttentionCard list={needs} rows={byId} checkedUnix={checkedUnix} /> : <CalmCard rows={rows} checkedUnix={checkedUnix} />}
      <div className="ir-grid">
        {cols.map((col, i) => (
          <div className="col" key={i}>
            {col.map((g) => (
              <Group key={g.id} id={g.id} items={g.items} onOpen={onRow} />
            ))}
          </div>
        ))}
      </div>
      {open && <Detail row={open} rows={byId} onClose={() => onRow(null)} />}
    </div>
  );
}

/** The number of rows of every kind, for the page's summary and the tests. */
export function summaryOf(t: T, rows: IgRow[]): string {
  const needs = attention(rows);
  const head = t.n("igr.sum.n", rows.length);
  if (needs.length === 0) return `${head} · ${t("igr.sum.calm")}`;
  const first = needs.find((r) => kindOf(r) === "crit");
  return [head, t.n("igr.sum.att", needs.length), first ? t("igr.sum.down", { name: nameOf(t, first.id) }) : ""].filter(Boolean).join(" · ");
}
