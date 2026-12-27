import { deviceModal, deviceModalLabel, deviceModalStage } from "./add";
import { confirmHas, confirmWindow, menuHas, menuWindow, renameHas, renameWindow, staleHas, staleWindow, who } from "./dlg-device";
import { dnsHas, dnsLabel, dnsStage, dnsWindow } from "./dlg-dns";
import type { Kid } from "./dom";
import type { Ctx } from "./state";
import { ttHas, ttWindow } from "./trusttunnel";
import { wgHas, wgKey, wgStaleHas, wgStaleWindow, wgWindow } from "./wireguard";
// after the styles of the windows it builds on (add.ts brings sub-a.css): this one may override them
import "./sub-dlg.css";

// Which window is open over the page, what it holds and how it closes. One function each, so main.ts does not know the
// windows: the page's state (the dns, amz parts) decides. The windows, over each other in this order: "New device" (the add form,
// a key, the new key of a stale device), the question of a stale key, the question before removing a device or replacing its
// key, the name of a device, the menu of a device, the DNS choice (and its result), the TrustTunnel key. A WireGuard key has windows of its own (wireguard.ts):
// the key, in the place of "New device", and the question of its old file.

type Which = "add" | "wg" | "wg-stale" | "stale" | "confirm" | "rename" | "menu" | "dns" | "tt";

function which(c: Ctx): Which | null {
  const { d, s } = c;
  if (!s.amz.adding && wgHas(c)) return "wg";
  if (s.amz.adding || (d.amnezia !== null && (s.amz.renew !== null || (s.amz.open !== null && !wgKey(c, s.amz.open))))) return "add";
  if (staleHas(c)) return "stale";
  if (wgStaleHas(c)) return "wg-stale";
  if (confirmHas(c)) return "confirm";
  if (renameHas(c)) return "rename";
  if (menuHas(c)) return "menu";
  if (dnsHas(c)) return "dns";
  if (ttHas(c)) return "tt";
  return null;
}

/** A window is open (the "add a device" window, a key, the new key of a stale device, a device's menu, name or question, the DNS choice, the TrustTunnel key). */
export const dialogOpen = (c: Ctx): boolean => which(c) !== null;

/** The accessible name, the content and the stage of the open window (`stage` changes when the window is another one, which plays its entrance). */
export function dialogView(c: Ctx): { label: string; content: Kid[]; stage: string } {
  const { s, t } = c;
  switch (which(c)) {
    case "wg":
      return { label: t.wgKey, content: wgWindow(c), stage: `wg:${s.amz.open}` };
    case "wg-stale":
      return { label: t.wgStaleT(who(c, s.amz.stale)?.name ?? ""), content: wgStaleWindow(c), stage: `stale:${s.amz.stale}` };
    case "stale":
      return { label: t.dgStaleT(who(c, s.amz.stale)?.name ?? ""), content: staleWindow(c), stage: `stale:${s.amz.stale}` };
    case "confirm":
      return { label: s.amz.confirm!.kind === "rotate" ? t.rotateKey : t.dgDelete, content: confirmWindow(c), stage: `confirm:${s.amz.confirm!.kind}:${s.amz.confirm!.id}` };
    case "rename":
      return { label: t.rename, content: renameWindow(c), stage: `rename:${s.amz.rename!.id}` };
    case "menu":
      return { label: t.dgMenuAria, content: menuWindow(c), stage: `menu:${s.amz.menu}` };
    case "dns":
      return { label: dnsLabel(c), content: dnsWindow(c), stage: dnsStage(c) };
    case "tt":
      return { label: t.ttKey, content: ttWindow(c), stage: "tt" };
    default:
      return { label: deviceModalLabel(c), content: deviceModal(c), stage: deviceModalStage(c) };
  }
}

/** Esc or the backdrop: the state follows the window that was open. */
export function dialogClosed(c: Ctx): void {
  const { a } = c;
  switch (which(c)) {
    case "add":
      return a.amz.add(false);
    case "wg":
      return a.amz.show(null);
    case "stale":
    case "wg-stale":
      return a.amz.stale(null);
    case "confirm":
      return a.amz.ask(null);
    case "rename":
      return a.amz.renameCancel();
    case "menu":
      return a.amz.menu(null);
    case "dns":
      return a.dns.open(null);
    case "tt":
      return a.tt({ open: false });
  }
}
