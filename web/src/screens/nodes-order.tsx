import { useQueryClient } from "@tanstack/react-query";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import type { ListNodesResponse, Node as NodeMsg } from "@/gen/mistgate/admin/v1/node_pb";
import { useT } from "@/i18n";
import { nodes } from "@/lib/api";
import type { Plain } from "@/lib/plain";
import { nodesQuery } from "@/lib/queries";
import { useInlineOrder, type OrderList } from "./inline-order";
import { firstSort, sortNodes } from "./nodes-list";

type Node = Plain<NodeMsg>;
type Snapshot = Plain<ListNodesResponse>;

/** Rank the saved nodes first, leaving unranked nodes in the supplied default list order. */
export function sortSavedNodes(rows: Node[], saved: readonly string[]): Node[] {
  const ranks = new Map<string, number>();
  for (let i = 0; i < saved.length; i++) ranks.set(saved[i]!, i);
  const rank = (node: Node) => (node.status === NodeStatus.RETIRED ? saved.length : ranks.get(node.id) ?? saved.length);
  return rows.sort((a, b) => rank(a) - rank(b));
}

export type NodeOrderList = OrderList<Node>;

function orderRows(data: Snapshot) {
  const previous = data.savedNodeOrder ?? [];
  const live = data.nodes.filter((node) => node.status !== NodeStatus.RETIRED);
  const defaults = sortNodes(live, firstSort);
  const rows = previous.length ? sortSavedNodes([...defaults], previous) : defaults;
  return { previous, defaults, rows };
}

export function useNodesOrder(phone: boolean, onClose: (saved: boolean) => void) {
  const t = useT();
  const qc = useQueryClient();
  const { start, edit } = useInlineOrder({
    phone,
    onClose,
    title: t("nv.order.title"),
    hint: t("nv.order.hint"),
    conflictMessage: t("nv.order.conflict"),
    persist: async (previousNodeIds, nodeIds) => {
      await nodes.setNodeOrder({ nodeIds, previousNodeIds });
      await qc.cancelQueries({ queryKey: nodesQuery.queryKey });
      qc.setQueryData(nodesQuery.queryKey, (current) => current && { ...current, savedNodeOrder: nodeIds });
      void qc.invalidateQueries({ queryKey: nodesQuery.queryKey });
    },
    fetchLatest: async () => {
      await qc.cancelQueries({ queryKey: nodesQuery.queryKey });
      return orderRows(await qc.fetchQuery({ ...nodesQuery, staleTime: 0 }));
    },
  });
  return { start: (data: Snapshot) => start(orderRows(data)), edit };
}
