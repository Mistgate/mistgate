# Experimental Mist v1

The VPS panel offers an experimental Mist profile for managed devices with capability `mist=1`. A node must advertise `mist/1` before the panel can assign that profile; every node built from this repository has the engine. A client or agent without the capability stays on its existing protocols. The protocol lives in the public module [`github.com/mistgate/mist`](https://github.com/Mistgate/mist); the edge (Cloudflare) panel does not offer it.

## Build

Mist is part of the ordinary build:

```sh
go test ./internal/node/mist ./internal/agentcap ./internal/panel/...
go build ./cmd/mistgate ./cmd/mistgate-node
```

To test against a local Mist checkout, use a Go workspace (`go work init . ../mist`) and keep go.work and go.work.sum out of the commits. See `results/issue4-interop.md` in the Mist repository for the three-repository test.

## Scope

- Enable only on a test node. Reserve a dedicated TCP port (default 9443; 8443 is where the panel suggests VLESS), a valid certificate name and the node certificate source. Never share the port with another inbound.
- The panel issues a distinct key for each device. Only the device receives its secret. Treat settings and rendered subscription bodies as private. Keep secrets out of logs.
- Direct and relay addresses for one profile must reach the same live inbound. Any relay must preserve end-to-end TLS to the node. Paths terminating on different owners cannot resume.
- The node handles access expiry, revocation, per-device and per-user limits, byte accounting and routing through the normal egress policy. Connected UDP requires an IP destination to check reply sources.
- A session survives a path loss while the node retains the outgoing sockets. Restarting the process, changing the listener or revoking a device can end the session. A new connection cannot restore the old sockets.
- The test runs on loopback with local certificates and echo services. Real ACME issuance, public relay routing, client TUN traffic and field performance still need validation. Health currently reports listener state. An end-to-end scheduled health probe is pending.
