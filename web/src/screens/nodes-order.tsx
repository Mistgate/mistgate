import { Code, ConnectError } from "@connectrpc/connect";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useId, useLayoutEffect, useRef, useState, type PointerEvent } from "react";
import { Button } from "@/components/ui/button";
import { IconButton } from "@/components/ui/icon-button";
import { Icon } from "@/components/ui/icons";
import { useToast } from "@/components/ui/toast";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import type { ListNodesResponse, Node as NodeMsg } from "@/gen/mistgate/admin/v1/node_pb";
import { useT } from "@/i18n";
import { nodes } from "@/lib/api";
import { cx } from "@/lib/cx";
import { errorText } from "@/lib/errors";
import type { Plain } from "@/lib/plain";
import { nodesQuery } from "@/lib/queries";
import { firstSort, sortNodes } from "./nodes-list";
import { move } from "./subscriptions/model";

type Node = Plain<NodeMsg>;
type Snapshot = Plain<ListNodesResponse>;

/** Sort a scratch list in place: nodes not in the saved order follow it by ID, just as in Mihomo. */
export function sortSavedNodes(rows: Node[], saved: readonly string[]): Node[] {
  const ranks = new Map<string, number>();
  for (let i = 0; i < saved.length; i++) ranks.set(saved[i]!, i);
  const rank = (node: Node) => (node.status === NodeStatus.RETIRED ? saved.length : ranks.get(node.id) ?? saved.length);
  return rows.sort((a, b) => rank(a) - rank(b) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
}

function draftOf(data: Snapshot) {
  const previous = data.savedNodeOrder ?? [];
  const live = data.nodes.filter((node) => node.status !== NodeStatus.RETIRED);
  const defaults = sortNodes(live, firstSort);
  return { previous, defaults, rows: previous.length ? sortSavedNodes(live, previous) : defaults, reset: false };
}

type Drag = { pointer: number; from: number };
type MoveControl = "grip" | "up" | "down";

export function NodesOrderEditor({ data, onClose }: { data: Snapshot; onClose: (saved: boolean) => void }) {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const titleId = useId();
  const title = useRef<HTMLHeadingElement>(null);
  const reloadButton = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLOListElement>(null);
  const drag = useRef<Drag | null>(null);
  const focus = useRef<{ index: number; control: MoveControl } | null>(null);
  const [draft, setDraft] = useState(() => draftOf(data)); // Freeze both the full fleet and the CAS value when the editor opens.
  const [drop, setDrop] = useState<{ from: number; to: number } | null>(null);
  const [announcement, setAnnouncement] = useState("");

  const save = useMutation({
    mutationFn: (nodeIds: string[]) => nodes.setNodeOrder({ nodeIds, previousNodeIds: draft.previous }),
    retry: false,
    onSuccess: async (_, nodeIds) => {
      await qc.cancelQueries({ queryKey: nodesQuery.queryKey });
      qc.setQueryData(nodesQuery.queryKey, (current) => current && { ...current, savedNodeOrder: nodeIds });
      void qc.invalidateQueries({ queryKey: nodesQuery.queryKey });
      toast(t("common.saved"));
      onClose(true);
    },
  });
  const reload = useMutation({
    mutationFn: async () => {
      await qc.cancelQueries({ queryKey: nodesQuery.queryKey });
      return qc.fetchQuery({ ...nodesQuery, staleTime: 0 });
    },
    retry: false,
    onSuccess: (latest) => {
      setDraft(draftOf(latest));
      setAnnouncement("");
      save.reset();
      title.current?.focus();
    },
  });
  const conflict = save.error !== null && ConnectError.from(save.error).code === Code.Aborted;
  const busy = save.isPending || reload.isPending;
  const locked = busy || conflict;
  const unchanged = draft.reset
    ? draft.previous.length === 0
    : draft.rows.length === 0 || (draft.rows.length === draft.previous.length && draft.rows.every((node, i) => node.id === draft.previous[i]));

  useLayoutEffect(() => title.current?.focus(), []);
  useLayoutEffect(() => {
    if (conflict) reloadButton.current?.focus();
  }, [conflict]);
  useLayoutEffect(() => {
    const next = focus.current;
    if (!next) return;
    focus.current = null;
    const row = list.current?.children[next.index];
    const control = row?.querySelector<HTMLButtonElement>(`[data-move=${next.control}]:not(:disabled)`);
    (control ?? row?.querySelector<HTMLButtonElement>("[data-move=grip]"))?.focus();
  });

  const moveRow = (from: number, to: number, control: MoveControl) => {
    if (from === to || to < 0 || to >= draft.rows.length) return;
    focus.current = { index: to, control };
    setAnnouncement(t("nv.order.moved", { name: draft.rows[from]!.name, n: to + 1, total: draft.rows.length }));
    setDraft({ ...draft, rows: move(draft.rows, from, to), reset: false });
  };
  const dropIndex = (from: number, y: number) => {
    const rows = list.current!.children;
    let to = 0;
    for (let i = 0; i < rows.length; i++) {
      if (i === from) continue;
      const rect = rows[i]!.getBoundingClientRect();
      if (y <= rect.top + rect.height / 2) break;
      to++;
    }
    return to;
  };
  const startDrag = (from: number, e: PointerEvent<HTMLButtonElement>) => {
    if (e.button !== 0 || drag.current || locked || draft.rows.length < 2) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    drag.current = { pointer: e.pointerId, from };
    setDrop({ from, to: from });
  };
  const trackDrag = (e: PointerEvent<HTMLButtonElement>) => {
    const active = drag.current;
    if (active?.pointer !== e.pointerId) return;
    const to = dropIndex(active.from, e.clientY);
    setDrop((current) => current?.to === to ? current : { from: active.from, to });
  };
  const stopDrag = (pointer: number, y?: number) => {
    const active = drag.current;
    if (active?.pointer !== pointer) return;
    drag.current = null;
    setDrop(null);
    if (y !== undefined) moveRow(active.from, dropIndex(active.from, y), "grip");
  };

  return (
    <section aria-labelledby={titleId} className="rounded-card border border-line bg-surface">
      <header className="space-y-1 px-4 py-4 md:px-6">
        <h2 id={titleId} ref={title} tabIndex={-1} className="font-semibold">{t("nv.order.edit")}</h2>
        <p className="text-sm text-sec">{t("nv.order.hint")}</p>
      </header>
      {draft.rows.length === 0 ? <p className="px-4 pb-4 text-sm text-sec md:px-6">{t("nv.none")}</p> : (
        <ol ref={list} role="list" className="m-0 list-none border-y border-line p-0">
          {draft.rows.map((node, i) => (
            <li key={node.id} className={cx(
              "relative flex min-h-12 items-center gap-2 border-b border-line px-3 last:border-b-0 md:px-5",
              drop?.from === i && "bg-accent-soft",
              drop?.to === i && drop.from !== i && (drop.from > i
                ? "before:absolute before:inset-x-0 before:top-0 before:h-0.5 before:bg-accent"
                : "after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 after:bg-accent"),
            )}>
              <IconButton
                type="button"
                variant="compact"
                data-move="grip"
                aria-label={t("nv.order.drag", { name: node.name })}
                aria-keyshortcuts="ArrowUp ArrowDown"
                className="touch-none cursor-grab select-none active:cursor-grabbing"
                disabled={locked || draft.rows.length < 2}
                onPointerDown={(e) => startDrag(i, e)}
                onPointerMove={trackDrag}
                onPointerUp={(e) => stopDrag(e.pointerId, e.clientY)}
                onPointerCancel={(e) => stopDrag(e.pointerId)}
                onLostPointerCapture={(e) => stopDrag(e.pointerId)}
                onKeyDown={(e) => {
                  const active = drag.current;
                  if (active && e.key === "Escape") {
                    stopDrag(active.pointer);
                    e.currentTarget.releasePointerCapture(active.pointer);
                  } else if (!active && (e.key === "ArrowUp" || e.key === "ArrowDown")) {
                    e.preventDefault();
                    moveRow(i, i + (e.key === "ArrowUp" ? -1 : 1), "grip");
                  }
                }}
              >
                <Icon name="grip" size={18} />
              </IconButton>
              <span className="min-w-0 flex-1 truncate font-mono text-sm" title={node.name}>{node.name}</span>
              <IconButton type="button" variant="compact" data-move="up" aria-label={t("nv.order.up", { name: node.name })} disabled={locked || !!drop || i === 0} onClick={() => moveRow(i, i - 1, "up")}>
                <Icon name="arrowUp" size={16} />
              </IconButton>
              <IconButton type="button" variant="compact" data-move="down" aria-label={t("nv.order.down", { name: node.name })} disabled={locked || !!drop || i === draft.rows.length - 1} onClick={() => moveRow(i, i + 1, "down")}>
                <Icon name="arrowDown" size={16} />
              </IconButton>
            </li>
          ))}
        </ol>
      )}
      <div role="status" className="sr-only">{announcement}</div>
      <footer className="flex flex-col gap-3 px-4 py-4 md:px-6">
        {save.error && <p role="alert" className="text-sm text-danger-text">{conflict ? t("nv.order.conflict") : errorText(save.error, t)}</p>}
        {reload.error && <p role="alert" className="text-sm text-danger-text">{errorText(reload.error, t)}</p>}
        {draft.reset && <p role="status" className="text-sm text-sec">{t("nv.order.resetPending")}</p>}
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="ghost" className="me-auto" disabled={locked || !!drop || draft.reset || (draft.previous.length === 0 && draft.rows === draft.defaults)} onClick={() => {
            setDraft({ ...draft, rows: draft.defaults, reset: true });
            setAnnouncement("");
          }}>
            {t("nv.order.reset")}
          </Button>
          <Button disabled={busy} onClick={() => onClose(false)}>{t("common.cancel")}</Button>
          {conflict ? (
            <Button ref={reloadButton} variant="primary" disabled={busy} onClick={() => reload.mutate()}>{t("nv.order.reload")}</Button>
          ) : (
            <Button variant="primary" disabled={busy || !!drop || unchanged} onClick={() => save.mutate(draft.reset ? [] : draft.rows.map((node) => node.id))}>
              {t("common.save")}
            </Button>
          )}
        </div>
      </footer>
    </section>
  );
}
