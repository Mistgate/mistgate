import { existsSync, readFileSync } from "node:fs";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { describe, expect, it, vi } from "vitest";
import { UserService } from "@/gen/mistgate/admin/v1/user_pb";
import { dictionaries as dict, fill, langs, type Lang, type T } from "@/i18n";
import { en } from "@/i18n/en";
import { ru } from "@/i18n/ru";
import { errorCodes, errorText, errorVars, noAnswer } from "./errors";

const tOf = (lang: Lang) => Object.assign((key: keyof typeof en, vars?: Record<string, string | number>) => fill(dict[lang][key], vars), { n: () => "" }) as unknown as T;
const say = (msg: string, code: Code, lang: Lang = "en") => errorText(new ConnectError(msg, code), tOf(lang));

describe("the panel's refusal codes", () => {
  it("have a sentence in every language", () => {
    for (const c of errorCodes) {
      for (const lang of langs) expect(dict[lang][`err.${c}`], `${lang} ${c}`).toBeTruthy();
      for (const lang of langs.filter((l) => l !== "en")) expect(dict[lang][`err.${c}`], `${lang} ${c}`).not.toBe(en[`err.${c}`]);
    }
  });

  it("tell which node and which target stand in the way of a profile that goes to TLS, and what the target must not be", () => {
    for (const lang of langs) {
      const text = say("reality_target_unsupported: target=shop.example.com%3A443&node=de1", Code.InvalidArgument, lang);
      expect(text, lang).toContain("de1");
      expect(text, lang).toContain("shop.example.com:443");
    }
    expect(say("reality_target_unsupported: target=shop.example.com%3A443&node=de1", Code.InvalidArgument, "ru")).toContain("сначала сбрось цель на de1");
    expect(say("reality_target_own: target=nl1.example.com%3A443&node=de1", Code.InvalidArgument, "ru")).toContain("«nl1.example.com:443»");
  });

  it("say what would stop a subscription mirror, in words and never as the server's reason code", () => {
    for (const lang of langs) {
      for (const reason of ["names_invalid", "reality_foreign_target", "hysteria2_site_443", "port_443_unshareable", "name_taken"] as const) {
        const text = say(`sub_mirror_inbound_unfit: node=de1&reason=${reason}`, Code.FailedPrecondition, lang);
        expect(text, `${lang} ${reason}`).toContain("de1");
        expect(text, `${lang} ${reason}`).toContain(dict[lang][`subhost.unfit.${reason}`]);
      }
      expect(say("sub_mirror_relay_conflict: node=de1", Code.FailedPrecondition, lang), lang).toContain("de1");
      for (const reason of ["names_invalid", "reality_foreign_target", "hysteria2_site_443", "port_443_unshareable", "name_taken", "site_name_required"] as const) {
        const text = say(`router_gate_inbound_unfit: node=de1&reason=${reason}`, Code.FailedPrecondition, lang);
        expect(text, `${lang} ${reason}`).toContain("de1");
        expect(text, `${lang} ${reason}`).toContain(dict[lang][`subhost.unfit.${reason}`]);
      }
    }
    expect(say("sub_mirror_inbound_unfit: node=de1&reason=reality_foreign_target", Code.FailedPrecondition, "ru")).toBe(
      "На de1 работает зеркало подписок, и это изменение его остановит: профиль REALITY на её порту 443 заимствует чужой сайт. Выбери другой порт или сначала выключи зеркало.",
    );
    expect(say("sub_mirror_name_taken", Code.AlreadyExists)).toBe("This name is already taken");
  });

  it("read as our sentence, with the values the server put after the code", () => {
    expect(say("name_taken", Code.AlreadyExists, "ru")).toBe("Это имя уже занято — выбери другое.");
    expect(say("group_not_empty: users=3", Code.FailedPrecondition, "ru")).toBe("В группе ещё 3 чел. — перенеси их в другую группу, потом удаляй.");
    expect(say("profile_deployed: nodes=de1%2C+nl1", Code.FailedPrecondition, "ru")).toBe("Профиль стоит на нодах de1, nl1 — сначала убери его с них.");
    expect(say("stale_version", Code.Aborted)).toBe(en["err.stale_version"]);
    for (const lang of langs) expect(say("stale_inbound", Code.Aborted, lang), lang).not.toBe("stale_inbound"); // the refusal of an inbound edit over a newer one reads in every language
    for (const lang of langs) expect(say("stale_user", Code.Aborted, lang), lang).not.toBe("stale_user"); // the refusal of an edit of a person over a newer state
    expect(say("agent too old", Code.FailedPrecondition)).toBe(en["err.agent_too_old"]); // the older spelling of the code
    expect(errorVars("device_limit: 5/5").detail).toBe("5/5"); // the older "code: detail" keeps its detail
  });

  it("word a channel the root update policy does not allow, with a command built from the channel word only", () => {
    const cmd = "sudo sh -c 'install -d -o root -g root -m 0755 /etc/mistgate && tmp=$(mktemp /etc/mistgate/.panel-update-channel.XXXXXX) && printf \"%s\\n\" testing > \"$tmp\" && chmod 0644 \"$tmp\" && mv -f \"$tmp\" /etc/mistgate/panel-update-channel'";
    expect(say("panel_update_channel_not_allowed: allowed=stable&channel=testing", Code.FailedPrecondition)).toBe(`The update helper installs only from stable, but this panel follows testing. To allow testing, run on the server: ${cmd}`);
    expect(say("panel_update_channel_not_allowed: allowed=stable&channel=testing", Code.FailedPrecondition, "ru")).toContain(cmd);
    expect(say("panel_update_channel_not_allowed: allowed=stable&channel=%3B+rm+-rf", Code.FailedPrecondition)).not.toContain("rm -rf"); // an unknown word reads as stable
    expect(say("panel_update_channel_config_invalid: x+must+be+owned+by+root", Code.FailedPrecondition)).toContain("/etc/mistgate/panel-update-channel");
  });

  it("word the relay refusals: a port a relay holds, a server that cannot be relayed, a check that is missing, old or failed", () => {
    expect(say("port_taken: free=8444&node=msk1&port=8443&profile=relay+to+de1", Code.AlreadyExists, "ru")).toBe("Порт 8443 на msk1 уже занят ретрансляцией.");
    expect(say("port_taken: node=msk1&port=8443&profile=relay", Code.AlreadyExists)).toBe("Port 8443 on msk1 is already taken by a relay.");
    expect(say("port_taken: node=msk1&port=443&profile=hy2", Code.AlreadyExists)).toBe("Port 443 on msk1 is already taken by the profile “hy2”."); // a profile stays a profile
    expect(say("relay_unsupported: reason=cdn", Code.FailedPrecondition, "ru")).toBe("Этот сервер нельзя пустить через ретрансляцию. Идёт через CDN: люди подключаются к CDN, а не к ноде.");
    expect(say("relay_unsupported: reason=acme_ip", Code.FailedPrecondition)).toBe("This server cannot go through a relay. Its certificate is for the node’s IP; apps would reject it on another address.");
    expect(say("relay_unchecked", Code.FailedPrecondition, "ru")).toBe(ru["err.relay_unchecked"]);
    expect(say("relay_check_stale", Code.FailedPrecondition)).toBe(en["err.relay_check_stale"]);
    expect(say("relay_check_failed: code=timeout&stage=path", Code.FailedPrecondition, "ru")).toBe("Ретрансляция не прошла проверку (снаружи через вход). Почему — на странице ноды входа.");
    expect(say("relay_check_failed: code=refused&stage=leg", Code.FailedPrecondition)).toBe("The relay did not pass its check (from the entry to the exit). The entry node’s page says why.");
    // a bridge for a server whose path cannot be proven: said plainly, not as a failed check
    expect(say("relay_check_failed: code=unverifiable&stage=path", Code.FailedPrecondition)).toBe(en["err.relay_bridge_unverifiable"]);
    expect(say("relay_check_failed: code=unverifiable&stage=path", Code.FailedPrecondition, "ru")).toBe("Для этого сервера мост недоступен: его путь нельзя проверить.");
    expect(say("relay_exists: exit=de1&node=msk1", Code.AlreadyExists, "ru")).toBe("msk1 уже ретранслирует этот сервер de1.");
    expect(say("relay_forwards_full: max=64&node=msk1", Code.FailedPrecondition)).toBe("msk1 already has the most relays an entry can carry (64). Remove one first.");
    expect(say("relay_forwards_full: max=64&node=msk1", Code.FailedPrecondition, "ru")).toBe("На msk1 уже предельное число ретрансляций (64). Сначала удали одну.");
    expect(say("agent_old: node=msk1", Code.FailedPrecondition)).toBe("The agent of msk1 is too old for relays. Update it on the Updates page.");
    expect(say("leg_conflict: exit=de1", Code.FailedPrecondition, "ru")).toContain("с этого входа на de1");
    expect(say("same_node: node=de1", Code.InvalidArgument, "ru")).toBe("Сервер стоит на самой de1: ретранслировать можно только сервер другой ноды.");
  });

  it("words why an OS update cannot start and why a node is being updated", () => {
    expect(say("os_blocked: reason=node_busy", Code.FailedPrecondition)).toBe("The OS update cannot start: Another job is running on the server, for example a check for updates you have just started. Wait until it ends.");
    expect(say("os_blocked: reason=offline", Code.FailedPrecondition, "ru")).toBe("Нельзя начать обновление ОС: Нода не в сети.");
    expect(say("os_blocked: reason=from_the_future", Code.FailedPrecondition)).toBe("The OS update cannot start: from_the_future");
    expect(say("node_updating", Code.FailedPrecondition, "ru")).toBe("На ноде идёт обновление, подожди его конца.");
    for (const c of ["os_blocked", "node_updating"]) expect(errorCodes).toContain(c);
  });

  it("words a split server that is also a main server, with the rule and the address", () => {
    expect(say("split_server_same: rule=2&server=1.1.1.1", Code.InvalidArgument)).toBe("Rule 2: 1.1.1.1 is also a main server. Give the country's sites a resolver of their own, or its queries leave through the VPN together with everything else.");
    expect(say("split_server_same: rule=2&server=1.1.1.1", Code.InvalidArgument, "ru")).toContain("Правило 2: 1.1.1.1 уже есть среди основных серверов");
    expect(errorCodes).toContain("split_server_same");
  });

  it("name the feature an edition cannot run, in the page's language", () => {
    const refused = "unavailable_in_edition: feature=backups"; // internal/panel/edition.Refuse
    expect(say(refused, Code.FailedPrecondition)).toBe("Not available in the Cloudflare edition yet: Backups.");
    expect(say(refused, Code.FailedPrecondition, "ru")).toBe("Пока недоступно в Cloudflare-версии: Резервные копии.");
    expect(say("unavailable_in_edition: feature=agent_logs", Code.FailedPrecondition, "ru")).toContain(ru["edition.feature.agent_logs"]);
    expect(say("unavailable_in_edition: feature=brand_new", Code.FailedPrecondition)).toBe("Not available in the Cloudflare edition yet: brand_new."); // an id from a newer panel reads as sent
  });

  it("word a refused own decoy archive, with the path it names (url-decoded)", () => {
    expect(say("decoy_bundle_bad_path: path=assets%2F..%2Fetc%2Fjob", Code.InvalidArgument)).toBe(
      "The archive has an unsafe path: assets/../etc/job. Paths with “..”, absolute paths, backslashes and colons are refused.",
    );
    expect(say("decoy_bundle_duplicate: path=about%2Findex.html", Code.InvalidArgument, "ru")).toBe("Путь повторяется, либо файл стоит на месте папки: about/index.html.");
    expect(say("decoy_bundle_no_index", Code.InvalidArgument)).toBe(en["err.decoy_bundle_no_index"]); // no path: nothing to fill
    expect(say("decoy_bundle_not_static", Code.InvalidArgument)).toContain("?"); // a path that did not arrive reads as a question mark, not as a hole
    for (const r of ["empty", "bad_archive", "too_large", "too_many_files", "bad_path", "not_static", "no_index", "duplicate"]) expect(errorCodes).toContain(`decoy_bundle_${r}`);
  });

  it("word the panel's own decoy site that cannot be used", () => {
    for (const c of ["panel_unavailable", "panel_too_large", "panel_no_index", "panel_invalid"] as const) {
      expect(say(c, Code.FailedPrecondition)).toBe(en[`err.${c}`]);
      expect(say(c, Code.FailedPrecondition, "ru")).toBe(ru[`err.${c}`]);
    }
    expect(say("own decoy bundle is not uploaded", Code.FailedPrecondition)).toBe("own decoy bundle is not uploaded"); // the server's own words stay
    expect(say("unavailable_in_edition: feature=decoy_own", Code.FailedPrecondition, "ru")).toBe("Пока недоступно в Cloudflare-версии: Свой сайт-ширма.");
  });

  it("localizes known API-token denial reasons and keeps role denial separate", () => {
    const cases = [
      ["this call is not available to API tokens", "err.apiTokenCallUnavailable"],
      ["this token's profile cannot do this", "err.apiTokenProfileDenied"],
      ["this needs the owner's approval; it is not available over the API", "err.apiOwnerApprovalRequired"],
    ] as const;

    for (const [message, key] of cases) {
      expect(say(message, Code.PermissionDenied)).toBe(en[key]);
      expect(say(message, Code.PermissionDenied, "ru")).toBe(ru[key]);
      expect(ru[key]).not.toBe(en[key]);
    }
    expect(say("your role cannot do this", Code.PermissionDenied)).toBe(en["err.denied"]);
    expect(say("your role cannot do this", Code.PermissionDenied, "ru")).toBe(ru["err.denied"]);
    expect(say("mihomo_templates_owner_only: only the owner can change the Mihomo templates", Code.PermissionDenied)).toBe(en["err.mihomo_templates_owner_only"]);
    expect(say("mihomo_templates_owner_only: only the owner can change the Mihomo templates", Code.PermissionDenied, "ru")).toBe(ru["err.mihomo_templates_owner_only"]);
    expect(say("routing_profiles_owner_only: only the owner can change the routing profiles", Code.PermissionDenied)).toBe(en["err.routing_profiles_owner_only"]);
    expect(say("routing_profiles_owner_only: only the owner can change the routing profiles", Code.PermissionDenied, "ru")).toBe(ru["err.routing_profiles_owner_only"]);
    expect(say("unknown denial", Code.PermissionDenied)).toBe(en["err.permissionDenied"]);
    expect(say("unknown denial", Code.PermissionDenied, "ru")).toBe(ru["err.permissionDenied"]);
  });

  it("take a fetch that failed for no answer, and a listed code for an answer whatever its status", () => {
    expect(errorText(ConnectError.from(new TypeError("Failed to fetch")), tOf("en"))).toBe(en["err.network"]);
    expect(errorText(ConnectError.from(new Error("boom")), tOf("en"))).toBe(en["err.generic"]);
    expect(errorText(new TypeError("x is not a function"), tOf("en"))).toBe(en["err.generic"]); // a fault of the page itself
    expect([Code.Unavailable, Code.DeadlineExceeded, Code.Internal, Code.PermissionDenied].map((c) => noAnswer(new ConnectError("x", c)))).toEqual([true, true, false, false]);
    expect(noAnswer(new ConnectError("sub_address_missing", Code.Unavailable))).toBe(false);
  });

  // through the transport the admin uses: only a request that got no answer is one
  it("tell a lost connection from an error of the panel and from a slow answer", async () => {
    let answer: () => Promise<Response>;
    const client = createClient(UserService, createConnectTransport({ baseUrl: "https://panel.example.com", fetch: () => answer() }));
    const text = async () => errorText(await client.getSubscriptionLink({ userId: "usr_1" }).then(() => null, (e: unknown) => e), tOf("en"));
    const refuse = (status: number, code: string, message: string) => async () => new Response(JSON.stringify({ code, message }), { status, headers: { "content-type": "application/json" } });

    answer = async () => Promise.reject(new TypeError("Failed to fetch"));
    expect(await text()).toBe(en["err.network"]);
    answer = refuse(500, "internal", "rotate token");
    expect(await text()).toBe(en["err.generic"]);
    answer = refuse(500, "unknown", "boom");
    expect(await text()).toBe(en["err.generic"]);
    answer = refuse(400, "failed_precondition", "page_password_removed");
    expect(await text()).toBe(en["err.page_password_removed"]);

    vi.useFakeTimers();
    try {
      const ok = async () => new Response(JSON.stringify({ url: "https://sub.example.com/s/x" }), { status: 200, headers: { "content-type": "application/json" } });
      answer = () => new Promise((r) => setTimeout(() => void ok().then(r), 600_000));
      const slow = client.getSubscriptionLink({ userId: "usr_1" });
      await vi.advanceTimersByTimeAsync(600_000);
      expect((await slow).url).toBe("https://sub.example.com/s/x");
    } finally {
      vi.useRealTimers();
    }
  });

  it("leave a code they do not know as the server wrote it, as before", () => {
    expect(say("brand_new_code: x=1", Code.FailedPrecondition)).toBe("brand_new_code: x=1");
    expect(say("a rollout is already active", Code.FailedPrecondition)).toBe("a rollout is already active");
    expect(say("slow down", Code.ResourceExhausted)).toBe(en["err.rateLimited"]);
    expect(say("the node link dropped", Code.Unavailable)).toBe(en["err.network"]);
    expect(say("node_offline", Code.Internal)).toBe(en["err.generic"]); // only a refusal is worded
  });

  it("cover every code the server writes (read from the Go source, so a new one cannot ship as a bare code)", () => {
    const files = ["access/user_rpc.go", "access/group_rpc.go", "access/profile_rpc.go", "access/host_guard.go", "fleet/admin_node.go", "dns/dns.go"].map((f) => `${process.cwd()}/../internal/panel/${f}`); // vitest runs in web/
    if (!files.every(existsSync)) return; // the web tree built on its own: nothing to compare with
    const go = files.map((f) => readFileSync(f, "utf8")).join("\n");
    const codes = new Set([...go.matchAll(/coded\(connect\.Code\w+, "([a-z_]+)"|errors\.New\("([a-z]+(?:_[a-z]+)+)"\)/g)].map((m) => m[1] ?? m[2]!));
    expect(codes.size).toBeGreaterThan(5);
    for (const c of codes) expect(errorCodes, `no sentence for the server's code ${c}`).toContain(c);
  });
  it("cover every refusal of a decoy bundle and of the panel's decoy site (read from the Go source)", () => {
    const bundle = `${process.cwd()}/../internal/decoy/bundle.go`;
    const fleet = `${process.cwd()}/../internal/panel/fleet/decoy.go`;
    if (!existsSync(bundle) || !existsSync(fleet)) return;
    const reasons = [...readFileSync(bundle, "utf8").matchAll(/Reason\w+\s+= "([a-z_]+)"/g)].map((m) => `decoy_bundle_${m[1]}`);
    const panel = [...readFileSync(fleet, "utf8").matchAll(/return "(panel_[a-z_]+)"/g)].map((m) => m[1]!);
    expect(reasons.length).toBeGreaterThan(6);
    expect(panel.length).toBeGreaterThan(2);
    for (const c of [...reasons, ...panel]) expect(errorCodes, `no sentence for the server's code ${c}`).toContain(c);
  });
});

describe("a session that has ended", () => {
  it("is named, not 'something went wrong'", () => {
    expect(say("not signed in", Code.Unauthenticated)).toBe(en["sess.ended"]);
    expect(say("step-up failed", Code.Unauthenticated)).toBe(en["err.generic"]);
  });
});
