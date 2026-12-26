import { describe, expect, it } from "vitest";
import { fill, type T } from "@/i18n";
import { ru } from "@/i18n/ru";
import { http3ErrorText, inboundErrorKind, inboundErrorPort, inboundErrorText } from "./inbound-error";

const t = Object.assign((key: keyof typeof ru, vars?: Record<string, string | number>) => fill(ru[key], vars), { n: () => "" }) as unknown as T;

describe("why a profile did not start, in words", () => {
  it("sorts the agent's texts into classes, and leaves an unknown one as 'other'", () => {
    expect(inboundErrorKind("listen udp :8443: bind: address already in use")).toBe("port");
    expect(inboundErrorKind("certs: acme_domain needs a DNS name, got 203.0.113.10")).toBe("cert");
    expect(inboundErrorKind("cannot build inbound: a host name is required for a Let's Encrypt certificate: the node address is an IP, set an SNI")).toBe("cert");
    expect(inboundErrorKind("egress warp: no account on this node")).toBe("warp");
    expect(inboundErrorKind("open /etc/mistgate/x: permission denied")).toBe("permission");
    expect(inboundErrorKind("awgnl: the amneziawg kernel module is not loaded")).toBe("awg");
    expect(inboundErrorKind("reality_target: local")).toBe("target");
    expect(inboundErrorText(t, "reality_target: local")).toBe(ru["node.inbound.err.targetLocal"]);
    expect(inboundErrorKind("something nobody has seen")).toBe("other");
  });

  it("says a node whose agent lacks the protocol's capability (Mist: mist/1) is too old, not that the profile failed for no reason", () => {
    const held = "agent_too_old: this node's agent does not list a capability this inbound needs (its protocol, or sharing a TCP port between services by SNI), update the agent";
    expect(inboundErrorKind(held)).toBe("old");
    expect(inboundErrorText(t, held, { protocol: "mist" })).toBe(ru["err.agent_too_old"]);
  });

  it("plain WireGuard that did not start is WireGuard, with the way to the backend; AmneziaWG keeps its sentence", () => {
    const e = "awgnl: the amneziawg kernel module is not loaded";
    expect(inboundErrorText(t, e, { protocol: "awg", awgVersion: "wg" })).toBe("WireGuard не запустился на ноде: посмотри «Бэкенд AmneziaWG» на вкладке «Сервер»");
    expect(inboundErrorText(t, e, { protocol: "awg", awgVersion: "2.0" })).toBe(ru["node.inbound.err.awg"]);
  });

  it("says that the agent crashed on the profile, by the code in front of its text, and what comes next", () => {
    const stopped = "crash_stopped: the agent crashed twice while applying it; change the profile or restart it";
    const held = "crash_held: skipped after a crash while applying it";
    expect(inboundErrorKind(stopped)).toBe("crash_stopped");
    expect(inboundErrorKind(held)).toBe("crash_held");
    expect(inboundErrorKind(`engine: ${held}`)).toBe("other");
    expect(inboundErrorText(t, stopped, { port: 443, protocol: "vless" })).toBe("Агент дважды аварийно завершился при запуске этого профиля и больше не запускает его сам. Перезапусти профиль. Не поможет — измени его настройки.");
    expect(inboundErrorText(t, held, { port: 443, protocol: "vless" })).toBe("Агент аварийно завершился при запуске этого профиля. Попробует снова через несколько минут.");
  });

  it("puts why HTTP/3 is down inside a sentence: a taken port over UDP, in lower case, and any other text as it came", () => {
    expect(http3ErrorText(t, "listen udp :443: bind: address already in use", 443)).toBe("порт udp/443 занят другой программой");
    expect(http3ErrorText(t, "bind: address already in use", 443)).toBe("порт udp/443 занят другой программой");
    expect(http3ErrorText(t, "quic: TLS config has no certificate.", 443)).toBe("quic: TLS config has no certificate"); // the sentence has its own dot
  });

  it("finds the port in the text when the row does not give one", () => {
    expect(inboundErrorPort("listen udp :8443: bind: address already in use")).toBe(8443);
    expect(inboundErrorPort("listen udp [::]:443: bind: address already in use")).toBe(443);
    expect(inboundErrorPort("port udp/2053 is held")).toBe(2053);
    expect(inboundErrorPort("no port here")).toBeUndefined();
  });

  it("says the port and, when the doctor knows it, the program that holds it", () => {
    const e = "listen udp :8443: bind: address already in use";
    expect(inboundErrorText(t, e)).toBe("Порт udp/8443 занят другой программой");
    expect(inboundErrorText(t, e, { port: 8443, process: "xray" })).toBe("Порт udp/8443 занят другой программой (xray)");
    expect(inboundErrorText(t, "bind: address already in use")).toBe("Порт занят другой программой");
    expect(inboundErrorText(t, "needs a DNS name")).toContain("нужен домен с A-записью");
    expect(inboundErrorText(t, "x")).toBe("Профиль не запустился");
  });

  it("names the port by the network of the protocol, else by the text's own, and guesses udp last", () => {
    const e = "listen tcp :8443: bind: address already in use";
    expect(inboundErrorText(t, e, { port: 8443, protocol: "mtproto" })).toBe("Порт tcp/8443 занят другой программой");
    expect(inboundErrorText(t, "address already in use", { port: 443, protocol: "vless" })).toBe("Порт tcp/443 занят другой программой");
    expect(inboundErrorText(t, "address already in use", { port: 443, protocol: "hysteria2" })).toBe("Порт udp/443 занят другой программой");
    expect(inboundErrorText(t, e, { port: 8443 })).toBe("Порт tcp/8443 занят другой программой");
    expect(inboundErrorText(t, "address already in use", { port: 443 })).toBe("Порт udp/443 занят другой программой");
    expect(inboundErrorText(t, "address already in use", { port: 9443, protocol: "mist" })).toBe("Порт tcp/9443 занят другой программой");
  });
});
