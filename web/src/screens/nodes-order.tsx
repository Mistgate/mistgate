import { Code, ConnectError } from "@connectrpc/connect";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useCallback, useId, useLayoutEffect, useRef, useState, type PointerEvent, type ReactNode, type RefObject } from "react";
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

/** Rank the saved nodes first, leaving unranked nodes in the supplied default list order. */
export function sortSavedNodes(rows: Node[], saved: readonly string[]): Node[] {
  const ranks = new Map<string, number>();
  for (let i = 0; i < saved.length; i++) ranks.set(saved[i]!, i);
  const rank = (node: Node) => (node.status === NodeStatus.RETIRED ? saved.length : ranks.get(node.id) ?? saved.length);
  return rows.sort((a, b) => rank(a) - rank(b));
}

type Draft = { previous: string[]; defaults: Node[]; initialPositions: Map<string, number>; rows: Node[]; reset: boolean };

function draftOf(data: Snapshot): Draft {
  const previous = data.savedNodeOrder ?? [];
  const live = data.nodes.filter((node) => node.status !== NodeStatus.RETIRED);
  const defaults = sortNodes(live, firstSort);
  const rows = previous.length ? sortSavedNodes([...defaults], previous) : defaults;
  const initialPositions = new Map<string, number>();
  for (const [i, node] of rows.entries()) initialPositions.set(node.id, i + 1);
  return { previous, defaults, initialPositions, rows, reset: false };
}

type RowPosition = { element: HTMLElement; top: number; height: number };
type Drag = { pointer: number; from: number; to: number; startY: number; list: HTMLElement; rows: RowPosition[] };
type Slide = { moved: HTMLElement; tops: Map<HTMLElement, number> };

const orderRows = (list: HTMLElement) => list.querySelectorAll<HTMLElement>(":scope > [data-order-row]");

function dragPosition(drag: Drag, clientY: number) {
  const { from, rows } = drag;
  const first = rows[0]!, source = rows[from]!, last = rows[rows.length - 1]!;
  const dy = clientY - drag.list.getBoundingClientRect().top - drag.startY;
  // Clamp only the visual translation. A tall row must still be able to cross a short last row.
  const translate = Math.min(Math.max(dy, first.top - source.top), last.top + last.height - source.top - source.height);
  const middle = source.top + source.height / 2 + dy;
  let to = from;
  while (to < rows.length - 1 && middle > rows[to + 1]!.top + rows[to + 1]!.height / 2) to++;
  while (to > 0 && to <= from && middle < rows[to - 1]!.top + rows[to - 1]!.height / 2) to--;
  return { to, translate };
}

function clearDrag(drag: Drag) {
  for (const { element } of drag.rows) element.style.translate = "";
}

type MoveControl = "grip" | "up" | "down";

export type NodeOrderList = {
  rows: Node[];
  list: RefObject<HTMLElement | null>;
  titleId: string;
  grip: (node: Node, index: number) => ReactNode;
  arrows: (node: Node, index: number) => ReactNode;
  previousPosition: (node: Node, index: number) => number | undefined;
  rowClass: (index: number) => string;
  toolbar: ReactNode;
};

export function useNodesOrder(phone: boolean, onClose: (saved: boolean) => void) {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const titleId = useId();
  const hint = useRef<HTMLHeadingElement>(null);
  const list = useRef<HTMLElement>(null);
  const drag = useRef<Drag | null>(null);
  const slide = useRef<Slide | null>(null);
  const animations = useRef<Animation[]>([]);
  const focus = useRef<{ index: number; control: MoveControl } | null>(null);
  const [draft, setDraft] = useState<Draft | null>(null);
  const [dragging, setDragging] = useState<number | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const open = draft !== null;
  const cancelSlides = () => {
    for (const animation of animations.current) animation.cancel();
    animations.current = [];
  };
  const close = (saved: boolean) => {
    if (drag.current) clearDrag(drag.current);
    drag.current = null;
    setDragging(null);
    cancelSlides();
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
  const focusReload = useCallback((button: HTMLButtonElement | null) => {
    if (conflict && !busy) button?.focus();
  }, [conflict, busy]);
  useLayoutEffect(() => {
    const before = slide.current;
    slide.current = null;
    if (before) {
      for (const [row, top] of before.tops) {
        const dy = top - row.getBoundingClientRect().top;
        if (!dy) continue;
        const lead = row === before.moved;
        const zIndex = lead ? 30 : 1;
        const animation = row.animate?.([
          { transform: `translateY(${dy}px)`, zIndex, ...(lead && { backgroundColor: "var(--accent-soft)" }) },
          { transform: "none", zIndex },
        ], { duration: 240, easing: "cubic-bezier(.22,1,.36,1)" });
        if (animation) animations.current.push(animation);
      }
    }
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
  const previousPosition = (node: Node, i: number) => {
    const initial = draft.initialPositions.get(node.id);
    return initial !== i + 1 ? initial : undefined;
  };
  const movedCount = draft.rows.reduce((count, node, i) => count + Number(previousPosition(node, i) !== undefined), 0);
  const changed = draft.reset || movedCount > 0;

  const moveRow = (from: number, to: number, control: MoveControl, animate = true) => {
    if (from === to || to < 0 || to >= draft.rows.length) return;
    if (animate && !window.matchMedia?.("(prefers-reduced-motion: reduce)").matches) {
      const rows = orderRows(list.current!);
      slide.current = { moved: rows[from]!, tops: new Map(Array.from(rows, (row) => [row, row.getBoundingClientRect().top])) };
    }
    cancelSlides();
    focus.current = { index: to, control };
    setAnnouncement(t("nv.order.moved", { name: draft.rows[from]!.name, n: to + 1, total: draft.rows.length }));
    setDraft({ ...draft, rows: move(draft.rows, from, to), reset: false });
  };
  // Keep the DOM order until drop. Only translations change while the pointer is down.
  const startDrag = (from: number, e: PointerEvent<HTMLButtonElement>) => {
    if (e.button !== 0 || drag.current || locked || draft.rows.length < 2) return;
    e.preventDefault();
    cancelSlides();
    const box = list.current!;
    const top = box.getBoundingClientRect().top;
    const rows = Array.from(orderRows(box), (element) => {
      const rect = element.getBoundingClientRect();
      return { element, top: rect.top - top, height: rect.height };
    });
    e.currentTarget.setPointerCapture(e.pointerId);
    e.currentTarget.focus({ preventScroll: true });
    drag.current = { pointer: e.pointerId, from, to: from, startY: e.clientY - top, list: box, rows };
    setDragging(from);
  };
  const trackDrag = (e: PointerEvent<HTMLButtonElement>) => {
    const active = drag.current;
    if (active?.pointer !== e.pointerId) return;
    const { to, translate } = dragPosition(active, e.clientY);
    const { from, rows } = active;
    const picked = rows[from]!;
    picked.element.style.translate = `0 ${translate}px`;
    if (to === active.to) return;
    active.to = to;
    for (const [i, { element }] of rows.entries()) {
      if (i === from) continue;
      const shift = i > from && i <= to ? -picked.height : i < from && i >= to ? picked.height : 0;
      element.style.translate = shift ? `0 ${shift}px` : "";
    }
  };
  const stopDrag = (pointer: number, y?: number) => {
    const active = drag.current;
    if (active?.pointer !== pointer) return;
    drag.current = null;
    clearDrag(active);
    setDragging(null);
    if (y !== undefined) moveRow(active.from, dragPosition(active, y).to, "grip", false);
  };

  const grip = (node: Node, i: number) => (
    <IconButton
      type="button"
      variant="compact"
      data-move="grip"
      aria-label={t("nv.order.drag", { name: node.name })}
      aria-keyshortcuts="ArrowUp ArrowDown"
      className={cx("touch-none cursor-grab select-none bg-step text-fg hover:bg-(--step-hover) [&_svg]:stroke-[2.6] active:cursor-grabbing", dragging === i && "cursor-grabbing bg-accent-soft text-accent-text")}
      disabled={locked || draft.rows.length < 2}
      onPointerDown={(e) => startDrag(i, e)}
      onPointerMove={trackDrag}
      onPointerUp={(e) => stopDrag(e.pointerId, e.clientY)}
      onPointerCancel={(e) => stopDrag(e.pointerId)}
      onLostPointerCapture={(e) => stopDrag(e.pointerId)}
      onKeyDown={(e) => {
        const active = drag.current;
        if (active && e.key === "Escape") {
          e.preventDefault();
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
    <span className="flex justify-end gap-0.5 @max-[600px]/fzt:col-start-3 @max-[600px]/fzt:row-[1/span_2]">
      <IconButton type="button" variant="compact" data-move="up" aria-label={t("nv.order.up", { name: node.name })} disabled={locked || dragging !== null || i === 0} onClick={() => moveRow(i, i - 1, "up")}>
        <Icon name="arrowUp" size={16} />
      </IconButton>
      <IconButton type="button" variant="compact" data-move="down" aria-label={t("nv.order.down", { name: node.name })} disabled={locked || dragging !== null || i === draft.rows.length - 1} onClick={() => moveRow(i, i + 1, "down")}>
        <Icon name="arrowDown" size={16} />
      </IconButton>
    </span>
  );
  const actions = (
    <div className="flex flex-wrap items-center justify-end gap-2">
      <Button variant="ghost" className="me-auto" aria-label={phone ? t("nv.order.reset") : undefined} disabled={locked || dragging !== null || draft.reset || (!draft.previous.length && !movedCount)} onClick={() => {
        cancelSlides();
        setDraft({ ...draft, rows: draft.defaults, reset: draft.previous.length > 0 });
        setAnnouncement("");
      }}>
        {t(phone ? "nv.order.resetShort" : "nv.order.reset")}
      </Button>
      <Button disabled={busy} onClick={() => close(false)}>{t("common.cancel")}</Button>
      {conflict ? (
        <Button ref={focusReload} variant="primary" disabled={busy} onClick={() => reload.mutate()}>{t("nv.order.reload")}</Button>
      ) : (
        <Button variant="primary" disabled={busy || dragging !== null || !changed} onClick={() => save.mutate({ nodeIds: draft.reset ? [] : draft.rows.map((node) => node.id), previousNodeIds: draft.previous })}>
          {t("common.save")}
        </Button>
      )}
    </div>
  );
  const messages = (
    <>
      {save.error && <p role="alert" className={cx("px-4 py-2 text-sm md:px-6", conflict ? "bg-warn-soft text-warn-text" : "text-danger-text")}>{conflict ? t("nv.order.conflict") : errorText(save.error, t)}</p>}
      {reload.error && <p role="alert" className="px-4 py-2 text-sm text-danger-text md:px-6">{errorText(reload.error, t)}</p>}
    </>
  );
  const toolbar = (
    <div className="sticky top-[calc(var(--shell-bar-height,0px)+1px)] z-40 rounded-t-card bg-surface">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-t-card border-b border-accent-line bg-accent-soft px-4 py-3 md:px-6">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <h2 id={titleId} ref={hint} tabIndex={-1} className="text-sm font-semibold text-accent-text">{t("nv.order.title")}</h2>
            {movedCount > 0 && <span className="text-xs font-medium text-accent-text">{t("nv.order.changed", { n: movedCount })}</span>}
          </div>
          <p className="mt-0.5 text-sm text-sec">{t("nv.order.hint")}</p>
          {draft.reset && <p role="status" className="mt-1 text-sm text-sec">{t("nv.order.resetPending")}</p>}
        </div>
        {actions}
      </div>
      <div role="status" className="sr-only">{announcement}</div>
      {messages}
    </div>
  );
  const rowClass = (i: number) => dragging === i
    ? "z-30 rounded-ctl bg-accent-soft shadow-(--shadow-pop)"
    : dragging === null ? "" : "motion-safe:transition-[translate,background-color] motion-safe:duration-200";
  const edit: NodeOrderList = { rows: draft.rows, list, titleId, grip, arrows, previousPosition, rowClass, toolbar };
  return { start, edit };
}
