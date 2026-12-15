# Experimental Mist v1

A VPS panel built with `-tags mistv1` provides a Mist profile for managed devices with capability `mist=1`. A node must advertise `mist/1` before the panel can assign that profile. The default builds of both the panel and the node exclude Mist: the default panel offers no Mist profile, and the default node has no engine. A client or agent without the capability must stay on its existing protocols.

## Local build

Use trusted sibling checkouts named `mistgate`, `mist` and `mistgate-client`. Each application has its own local Go workspace. Keep go.work and go.work.sum out of the commits. From a fresh panel root with Go 1.27.5 and dependencies available, run

```sh
go work init . ../mist
go test -tags mistv1 ./internal/node/mist ./internal/agentcap ./internal/panel/...
go build -tags mistv1 ./cmd/mistgate ./cmd/mistgate-node
```

Build the Windows client with the same tag and Mist revision. See `results/issue4-interop.md` in the Mist checkout for the three-repository test. For a production release, pin a reviewed version of the private module and configure private module access first.

## Scope

- Enable only on a test node. Reserve a dedicated TCP port (default 9443; 8443 is where the panel suggests VLESS), a valid certificate name and the node certificate source. Never share the port with another inbound.
- The panel issues a distinct key for each device. Only the device receives its secret. Treat settings and rendered subscription bodies as private. Keep secrets out of logs.
- Direct and relay addresses for one profile must reach the same live inbound. Any relay must preserve end-to-end TLS to the node. Paths terminating on different owners cannot resume.
- The node handles access expiry, revocation, per-device and per-user limits, byte accounting and routing through the normal egress policy. Connected UDP requires an IP destination to check reply sources.
- A session survives a path loss while the node retains the outgoing sockets. Restarting the process, changing the listener or revoking a device can end the session. A new connection cannot restore the old sockets.
- The test runs on loopback with local certificates and echo services. Real ACME issuance, public relay routing, client TUN traffic and field performance still need validation. Health currently reports listener state. An end-to-end scheduled health probe is pending.
