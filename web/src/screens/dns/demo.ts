import type { Rules, Side } from "./rules-model";

/** Development only (the dev kit's scenes, dev-kit-dns-page.tsx): what "Your own rules" starts with besides the panel's answer. Empty in the product. */
export type RulesDemo = {
  /** What is typed and not saved yet. */
  draft?: Partial<Record<Side, string>>;
  /** The rules the draft started from, when they are not the panel's any more. */
  from?: Rules;
  busy?: boolean;
};

export const rulesDemo: RulesDemo = {};

export function setRulesDemo(d: RulesDemo) {
  for (const k of Object.keys(rulesDemo) as (keyof RulesDemo)[]) delete rulesDemo[k];
  Object.assign(rulesDemo, d);
}
