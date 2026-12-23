/** The tabs of /dns in the order of the strip; a tab is a line here, its name ("dn.tab.<id>") and its component in index.tsx. */
export const dnsTabs = ["presets", "resolver", "blocking"] as const;
export type DnsTabId = (typeof dnsTabs)[number];

/** Search-param validation of /dns: only a known tab other than the first is kept in the URL. */
export const validateDnsSearch = (s: Record<string, unknown>): { tab?: DnsTabId } => (dnsTabs.includes(s.tab as DnsTabId) && s.tab !== "presets" ? { tab: s.tab as DnsTabId } : {});
