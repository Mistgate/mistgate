import { useQuery } from "@tanstack/react-query";
import { useT } from "@/i18n";
import { useFmt } from "@/lib/format";
import { noticeSettingsQuery } from "@/lib/usernotify";

/**
 * The line under a broadcast an agent proposed, in the assistant's card and in "Waiting for you" alike: "It goes to people, so it needs the
 * owner", and when the next one can go — the pause still on (until `notBefore`, unix seconds), else the pause the settings keep after this one.
 */
export function BroadcastWarn({ notBefore, nowMs }: { notBefore: number; nowMs: number }) {
  const t = useT();
  const fmt = useFmt();
  const gap = useQuery(noticeSettingsQuery).data?.broadcast?.gapMin ?? 0;
  const next = notBefore * 1000 > nowMs ? t("bc.ap.pause", { time: fmt.clock(notBefore) }) : gap > 0 ? t.n("bc.ap.gap", gap) : "";
  return <span>{next ? `${t("bc.ap.warn")}. ${next}` : t("bc.ap.warn")}</span>;
}
