export const igTabs = ["all", "src", "ext", "telegram"] as const;
export type IgTab = (typeof igTabs)[number];

/** Search-param validation of /integrations: only a tab other than the first stays in the URL; `row` opens the details of one connection on the first tab. */
export const validateIntegrationsSearch = (s: Record<string, unknown>): { tab?: "src" | "ext" | "telegram"; row?: string } => {
  const tab = s.tab === "src" || s.tab === "ext" || s.tab === "telegram" ? s.tab : undefined;
  const row = !tab && typeof s.row === "string" && /^[a-z0-9_]{1,40}$/.test(s.row) ? s.row : undefined;
  return { ...(tab ? { tab } : {}), ...(row ? { row } : {}) };
};
