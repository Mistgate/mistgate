import { Code, ConnectError } from "@connectrpc/connect";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useId, useLayoutEffect, useRef, useState, type PointerEvent, type ReactNode, type RefObject } from "react";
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

type Draft = { previous: string[]; defaults: Node[]; rows: Node[]; reset: boolean };

function draftOf(data: Snapshot): Draft {
  const previous = data.savedNodeOrder ?? [];
  const live = data.nodes.filter((node) => node.status !== NodeStatus.RETIRED);
  const defaults = sortNodes(live, firstSort);
  return { previous, defaults, rows: previous.length ? sortSavedNodes(live, previous) : defaults, reset: false };
}

type Drag = { pointer: number; from: number };
type MoveControl = "grip" | "up" | "down";

export type NodeOrderList = {
  rows: Node[];
  list: RefObject<HTMLElement | null>;
  titleId: string;
  grip: (node: Node, index: number) => ReactNode;
  arrows: (node: Node, index: number) => ReactNode;
  rowClass: (index: number) => string;
  toolbar: ReactNode;
  footer: ReactNode;
};

export function useNodesOrder(onClose: (saved: boolean) => void) {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const titleId = useId();
  const hint = useRef<HTMLParagraphElement>(null);
  const reloadButton = useRef<HTMLButtonElement>(null);
  const list = useRef<HTMLElement>(null);
  const drag = useRef<Drag | null>(null);
  const focus = useRef<{ index: number; control: MoveControl } | null>(null);
  const [draft, setDraft] = useState<Draft | null>(null);
  const [drop, setDrop] = useState<{ from: number; to: number } | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const open = draft !== null;
  const close = (saved: boolean) => {
    drag.current = null;
    setDrop(null);
    setDraft(null);
    onClose(saved);
  };

  const save = useMutation({
    mutationFn: (request: { nodeIds: string[]; previousNodeIds: string[] }) => nodes.setNodeOrder(request),
    retry: false,
    onSuccess: async (_, { nodeIds }) => {
      await qc.cancelQueries({ queryKey: nodesQuery.queryKey });
      qc.setQueryData(nodesQuery.queryKey, (current) => current && { ...current, savedNodeOrder: nodeIds });
      void qc.invalidateQueries({ queryKey: nodesQuery.queryKey });
      toast(t("common.saved"));
      close(true);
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
      hint.current?.focus();
    },
  });
  const conflict = save.error !== null && ConnectError.from(save.error).code === Code.Aborted;
  const busy = save.isPending || reload.isPending;
  const locked = busy || conflict;
  useLayoutEffect(() => {
    if (open) hint.current?.focus();
  }, [open]);
  useLayoutEffect(() => {
    if (conflict) reloadButton.current?.focus();
  }, [conflict]);
  useLayoutEffect(() => {
    const next = focus.current;
    if (!next) return;
    focus.current = null;
    const row = list.current?.querySelectorAll(":scope > [data-order-row]")[next.index];
    const control = row?.querySelector<HTMLButtonElement>(`[data-move=${next.control}]:not(:disabled)`);
    (control ?? row?.querySelector<HTMLButtonElement>("[data-move=grip]"))?.focus();
  });

  const start = (data: Snapshot) => {
    // Freeze the full fleet and CAS value when editing starts, independent of polling and view filters.
    save.reset();
    reload.reset();
    setAnnouncement("");
    setDraft(draftOf(data));
  };
  if (!draft) return { start, edit: null };
  const unchanged = draft.reset
    ? draft.previous.length === 0
    : draft.rows.length === 0 || (draft.rows.length === draft.previous.length && draft.rows.every((node, i) => node.id === draft.previous[i]));

  const moveRow = (from: number, to: number, control: MoveControl) => {
    if (from === to || to < 0 || to >= draft.rows.length) return;
    focus.current = { index: to, control };
    setAnnouncement(t("nv.order.moved", { name: draft.rows[from]!.name, n: to + 1, total: draft.rows.length }));
    setDraft({ ...draft, rows: move(draft.rows, from, to), reset: false });
  };
  const dropIndex = (from: number, y: number) => {
    const rows = list.current!.querySelectorAll(":scope > [data-order-row]");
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

  const grip = (node: Node, i: number) => (
    <IconButton
      type="button"
      variant="compact"
      data-move="grip"
      aria-label={t("nv.order.drag", { name: node.name })}
      aria-keyshortcuts="ArrowUp ArrowDown"
      className="touch-none cursor-grab select-none bg-accent-soft text-accent-text active:cursor-grabbing @max-[600px]/fzt:col-start-1 @max-[600px]/fzt:row-[1/span_2]"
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
  );
  const arrows = (node: Node, i: number) => (
    <span className="flex justify-end gap-0.5 @max-[600px]/fzt:col-start-4 @max-[600px]/fzt:row-[1/span_2]">
      <IconButton type="button" variant="compact" data-move="up" aria-label={t("nv.order.up", { name: node.name })} disabled={locked || !!drop || i === 0} onClick={() => moveRow(i, i - 1, "up")}>
        <Icon name="arrowUp" size={16} />
      </IconButton>
      <IconButton type="button" variant="compact" data-move="down" aria-label={t("nv.order.down", { name: node.name })} disabled={locked || !!drop || i === draft.rows.length - 1} onClick={() => moveRow(i, i + 1, "down")}>
        <Icon name="arrowDown" size={16} />
      </IconButton>
    </span>
  );
  const toolbar = (
    <p id={titleId} ref={hint} tabIndex={-1} className="text-sm text-sec">
      <b className="font-medium text-accent-text">{t("nv.order.edit")}:</b> {t("nv.order.hint")}
    </p>
  );
  const footer = (
    <footer className="flex flex-col gap-3 border-t border-accent-line px-4 py-3 md:px-6">
      <div role="status" className="sr-only">{announcement}</div>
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
        <Button disabled={busy} onClick={() => close(false)}>{t("common.cancel")}</Button>
        {conflict ? (
          <Button ref={reloadButton} variant="primary" disabled={busy} onClick={() => reload.mutate()}>{t("nv.order.reload")}</Button>
        ) : (
          <Button variant="primary" disabled={busy || !!drop || unchanged} onClick={() => save.mutate({ nodeIds: draft.reset ? [] : draft.rows.map((node) => node.id), previousNodeIds: draft.previous })}>
            {t("common.save")}
          </Button>
        )}
      </div>
    </footer>
  );
  const rowClass = (i: number) => cx(
    drop?.from === i && "bg-accent-soft",
    drop?.to === i && drop.from !== i && (drop.from > i
      ? "before:pointer-events-none before:absolute before:inset-x-0 before:top-0 before:z-20 before:h-0.5 before:bg-accent"
      : "after:pointer-events-none after:absolute after:inset-x-0 after:bottom-0 after:z-20 after:h-0.5 after:bg-accent"),
  );
  const edit: NodeOrderList = { rows: draft.rows, list, titleId, grip, arrows, rowClass, toolbar, footer };
  return { start, edit };
}
