import { ConnectError } from "@connectrpc/connect";
import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { Icon } from "@/components/ui/icons";
import { Modal } from "@/components/ui/modal";
import { useToast } from "@/components/ui/toast";
import { useT } from "@/i18n";
import { nodes as nodesApi } from "@/lib/api";
import { errorCode, errorText } from "@/lib/errors";
import { nodeQuery, nodesQuery } from "@/lib/queries";
import { resolverFleetQuery } from "@/lib/resolver";
import "./resolver.css";

/** The panel asks the owner first: the resolver would be on at a node in Russia (UpdateNode, node_resolver_country_confirmed). */
export const needsRuConfirm = (e: unknown) => errorCode(ConnectError.from(e).rawMessage) === "node_resolver_country_unconfirmed";

/** The question before the resolver works in Russia: it is being switched on there ("switch"), or the node it is on moves there ("move"). */
export function RuConfirm({ kind, node, onClose, onConfirm }: { kind: "switch" | "move"; node: string; onClose: () => void; onConfirm: () => void }) {
  const t = useT();
  const k = kind === "switch" ? "rsv.ru" : "rsv.mv";
  return (
    <Modal
      open
      onOpenChange={(o) => !o && onClose()}
      title={t(`${k}.title`, { node })}
      closeLabel={t("common.close")}
      shot="resolver-ru"
      className="md:max-w-[560px]!"
      footer={
        <>
          <span className="me-auto text-xs text-muted max-[480px]:basis-full">{t(`${k}.note`)}</span>
          <Button size="lg" onClick={onClose} className="max-[480px]:flex-1">
            {t("common.cancel")}
          </Button>
          <Button
            size="lg"
            variant="primary"
            className="max-[480px]:flex-1"
            onClick={() => {
              onClose();
              onConfirm();
            }}
          >
            {t(`${k}.go`)}
          </Button>
        </>
      }
    >
      <p className="text-sm leading-5 text-pretty text-sec">{t(`${k}.text`)}</p>
      <div className="rsv-warn">
        <Icon name="warn" size={16} aria-hidden />
        <div>
          <b>{t(`${k}.tip`)}</b>
          <span>{t(`${k}.tipText`, { node })}</span>
        </div>
      </div>
    </Modal>
  );
}

/** Is the screen still there when an answer comes? A question can only be asked on it. */
function useMounted() {
  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    return () => void (mounted.current = false);
  }, []);
  return mounted;
}

/**
 * A form that changes a node's country: the panel refuses to move a node with the resolver on into Russia until the owner confirms it.
 * `refused` takes that refusal: the owner gets the question (`dialog`, then `confirm` sends the change again), a helper, who cannot
 * confirm it, the reason. With the form gone (Undo in a note, pressed on another page) there is nowhere to ask: the refusal is an error
 * like any other.
 */
export function useMoveToRussia({ name, owner, confirm }: { name: string; owner: boolean; confirm: () => void }) {
  const t = useT();
  const toast = useToast();
  const mounted = useMounted();
  const [asking, setAsking] = useState(false);
  return {
    refused: (e: unknown) => {
      if (!needsRuConfirm(e) || !mounted.current) return false;
      if (owner) setAsking(true);
      else toast.error(t("rsv.mv.owner"));
      return true;
    },
    dialog: asking && <RuConfirm kind="move" node={name} onClose={() => setAsking(false)} onConfirm={confirm} />,
  };
}

/**
 * The switch of one node's resolver. What was pressed shows at once and stays over every poll until the panel has answered; presses made
 * meanwhile are not lost: one call goes at a time and the last press wins. A refusal puts the switch back and says why. `dialog` has to be
 * drawn beside the switch: the question about a node in Russia, asked before the call or when the panel asks for it.
 */
export function useResolverSwitch(node: { id: string; name: string; countryCode: string; enabled: boolean }) {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const [want, setWant] = useState<boolean | null>(null);
  const [asking, setAsking] = useState(false);
  const last = useRef({ on: node.enabled, confirmed: false });
  const busy = useRef(false);
  const mounted = useMounted();
  const reads = [resolverFleetQuery.queryKey, nodesQuery.queryKey, nodeQuery(node.id).queryKey] as const;

  /** The caches take the new value: a read that began before the change would bring the old one back, so those are dropped first. */
  async function keep(enabled: boolean) {
    await Promise.all(reads.map((queryKey) => qc.cancelQueries({ queryKey })));
    qc.setQueryData(resolverFleetQuery.queryKey, (d) => d && { ...d, nodes: d.nodes.map((n) => (n.nodeId === node.id ? { ...n, enabled } : n)) });
    qc.setQueryData(nodesQuery.queryKey, (d) => d && { ...d, nodes: d.nodes.map((n) => (n.id === node.id ? { ...n, nodeResolverEnabled: enabled } : n)) });
    qc.setQueryData(nodeQuery(node.id).queryKey, (d) => (d?.node ? { ...d, node: { ...d.node, nodeResolverEnabled: enabled } } : d));
  }

  async function put(on: boolean, confirmed = false) {
    last.current = { on, confirmed };
    setWant(on);
    if (busy.current) return; // the call on its way looks at `last` when it is back
    busy.current = true;
    try {
      let sent;
      do {
        sent = last.current;
        await nodesApi.updateNode({ nodeId: node.id, nodeResolverEnabled: sent.on, ...(sent.confirmed ? { nodeResolverCountryConfirmed: true } : {}) });
        await keep(sent.on);
      } while (last.current.on !== sent.on);
    } catch (e) {
      if (!needsRuConfirm(e) || !mounted.current) toast.error(errorText(e, t));
      else if (last.current.on) setAsking(true); // the country changed since this page read it
    } finally {
      busy.current = false;
      setWant(null);
      for (const queryKey of reads) void qc.invalidateQueries({ queryKey });
    }
  }

  return {
    on: want ?? node.enabled,
    press: (on: boolean) => (on && node.countryCode === "RU" ? setAsking(true) : void put(on)),
    dialog: asking && <RuConfirm kind="switch" node={node.name} onClose={() => setAsking(false)} onConfirm={() => void put(true, true)} />,
  };
}
