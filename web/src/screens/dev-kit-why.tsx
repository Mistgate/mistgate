import { useState } from "react";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { meQuery } from "@/lib/session";
import { applyScene, SceneGuard } from "./dev-kit-scene";
import { detailOf } from "./dev-kit-user";
import { Shot } from "./dev-kit-redesign";
import { whyScenes } from "./dev-kit-why-scenes";
import { WhyView } from "./users/user-why";
import "./users/user.css";

// Development only. /dev-kit?only=pn-why[&state=<one of whyScenes>][&lang=en|ru|zh|fa|tr][&theme=light|dark][&role=owner|helper|readonly][&fx=1]:
// the card "Why it doesn't work" in every state; it is as wide as the Overview's column, and the phone's layout comes with a window of 720
// and less. In the whole page, with a "Check" that answers: /dev-kit?only=user-page&state=…&why=<the same names>.

export function WhyKit() {
  const params = new URLSearchParams(location.search);
  useState(() => applyScene(params));
  const one = params.get("state");
  const role = params.get("role") === "helper" ? Role.HELPER : params.get("role") === "readonly" ? Role.READONLY : Role.OWNER;
  return (
    <ToastProvider>
      <SceneGuard>
        {Object.entries(whyScenes)
          .filter(([id]) => !one || id === one)
          .map(([id, s]) => (
            <Shot key={id} id={`why-${id}`} title={s.title} seed={[[meQuery.queryKey, { admin: { id: "adm_1", role } }]]}>
              <div className={params.get("fx") === "1" ? "up up-fx" : "up"} style={{ maxWidth: 680 }}>
                <WhyView state={s.state} alerts={s.alerts ?? []} data={detailOf(s.base ?? "ok")} onTab={() => {}} onCheck={() => {}} countryOf={() => "RU"} />
              </div>
            </Shot>
          ))}
      </SceneGuard>
    </ToastProvider>
  );
}
