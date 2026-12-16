import { useSyncExternalStore } from "react";
import { readPref, writePref } from "./storage";

// The New Year look (the garland along the top edge and the slow snow, as on mistgate.app): shown from 15 December to
// 14 January, on by default, turned off per device with the snowflake of the top bar or Settings -> Interface. Outside the
// season nothing of it is drawn and its switches are gone, so the choice only matters for these weeks; it is kept anyway.
const listeners = new Set<() => void>();
let chosen = readPref("ny") !== "off";
let clock: () => Date = () => new Date();

/** Whether `d` falls in the season: 15 December to 14 January, local time. */
export function inNewYearSeason(d: Date): boolean {
  const m = d.getMonth();
  const day = d.getDate();
  return (m === 11 && day >= 15) || (m === 0 && day <= 14);
}

export const newYearSeason = () => inNewYearSeason(clock());
export const newYearChosen = () => chosen;

export function setNewYear(on: boolean, remember = true) {
  chosen = on;
  if (remember) writePref("ny", on ? null : "off");
  listeners.forEach((l) => l());
}

/** Tests and the dev kit: a fixed date. */
export function setNewYearClock(now?: () => Date) {
  clock = now ?? (() => new Date());
  listeners.forEach((l) => l());
}

function subscribe(cb: () => void) {
  listeners.add(cb);
  return () => listeners.delete(cb);
}

/** `season`: the switch is offered; `on`: the decoration is drawn. */
export function useNewYear(): { season: boolean; on: boolean } {
  const season = useSyncExternalStore(subscribe, newYearSeason, () => false);
  const on = useSyncExternalStore(subscribe, newYearChosen, () => false);
  return { season, on: season && on };
}
