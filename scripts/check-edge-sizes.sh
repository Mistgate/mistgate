#!/usr/bin/env bash
# Builds every edge entry for js/wasm the way the release does, prints its size and fails when one is over its limit or
# imports a template engine. CI runs it; run it before and after a change that adds a dependency to a role.
#
#   scripts/check-edge-sizes.sh [output dir]
#
# The hard ceiling is Cloudflare's 64 MiB per Worker (design/cloudflare-edition/SPIKE.md). A limit is the size measured when it
# was set plus about 3 MB, in whole MiB. Raising one needs a commit that names the feature and says why it cannot live in
# another Worker; the point of the split is that a feature goes to the Worker that needs it.
set -euo pipefail
cd "$(dirname "$0")/.."

out="${1:-$(mktemp -d)}"
mkdir -p "$out"

# entry:limit in MiB
entries=(
  # The program with every role: no longer in the release bundle (the five entries below are), it is what the Node tests and the e2e
  # bridge run, and the size the roles split. 42 MiB: about 3 MB above its size after the October 2026 diet, so a regression like
  # the 7.9 MB template one fails here. 45 MiB since the external reachability sources (cheburcheck, bsbord): every role's code.
  # 46 MiB in November 2026: closing alerts, the server-side audit filters and retention, the split check rollup and the
  # agent crash-loop alert are admin and jobs code the shipped Workers already carry within their own limits; this entry is
  # their sum and ships nowhere. The node runtime, host history and path loss reads stay out of the edge (no MCP there).
  # 47 MiB with the November 2026 audit fixes (46.01 MiB measured): the sign-in reservations, the cold-link window of
  # subscriptions, the per-node stats budget and the event limits are code of the public, link and admin Workers, each
  # of which stays within its own limit below; this entry is their sum.
  # 48 MiB with the client compatibility catalogue (46.94 MiB measured): its admin service and the devices query are code of
  # the admin Worker, which keeps 1.5 MiB under its own limit; this entry still ships nowhere.
  # 49 MiB with relay keys for AmneziaWG devices (48.02 MiB measured): a key per relay path, the relay twin in subscriptions,
  # the audience and traffic of a relay are code of the public and admin Workers, each within its own limit below.
  # 50 MiB with who a node is handed out to (48.999 MiB measured, 814 bytes under 49): the rule of what a group receives is
  # the subscription's own rule, so it runs in the public Worker, and setting it is the admin Worker's; this entry is their
  # sum and ships nowhere.
  # 51 MiB with group blocks in a Mihomo template (50.002 MiB measured, 1.7 KiB over 50): cutting a template down to a
  # person's group is the subscription's code (the public Worker, 18 KiB under its limit), checking the template on save is
  # the admin Worker's (73 KiB under its limit); this entry is their sum and ships nowhere.
  # 52 MiB with the panel's proposals, a saved node order and the DNS tunnel records (51.048 MiB measured, 49 KiB over 51):
  # the API descriptions and handlers of the admin Worker and the wider agent messages; each deployed Worker is within its
  # own limit below, and this entry is their sum and ships nowhere.
  # 53 MiB with the per-device key-down notice (52.03 MiB measured, 31 KiB over 52): its rule, reads and texts are code of
  # the people's tick, which every role that runs Telegram links; each deployed Worker is within its own limit below, and
  # this entry is their sum and ships nowhere.
  # 54 MiB with a queue for admin messages that Telegram could not be given and held alerts on a failed read (53.0005 MiB
  # measured, 483 bytes over 53): the alert sender and the evaluator's sources are wireCore code that each deployed Worker
  # already carries within its own limit below; this entry is their sum and ships nowhere.
  # The same MiB holds group profiles changed by id, their names in the audit log and the bounds on what a node reports
  # (13.5 KiB over 53 on their own, admin and fleet code).
  # It also holds the snapshots for the subscription mirrors (35 KiB over 53 on their own): keeping an answer is code of the
  # public Worker, revoking it of the jobs Worker, each within its own limit below.
  # 55 with the sealed sync of the Mistgate client through a mirror (54.0 MiB measured, 3 KiB over 54): it is the public Worker's code,
  # which stays within its own limit below; this entry is the sum and ships nowhere.
  # 56 with the remote sign-in to the routers (55.07 MiB measured, 67 KiB over 55): the admin Worker's code, see its limit below;
  # this entry is the sum and ships nowhere.
  "mistgate-edge:56"
  # Hot path: subscriptions, the person's page, devices. Measured 24.7 MiB (fleet + access + subs, no auth service).
  # 29 MiB with the reverse relay (28.23 MiB measured with TrustTunnel and own probes also in, 28.03 MiB for the relay alone):
  # the agent contract grew by the bridge messages, and every Worker that builds an agent's desired state or reads its reports
  # carries the generated code; nothing of the bridge itself runs here.
  # 30 MiB in November 2026 (29.01 MiB measured with group blocks in a Mihomo template also in, 13 KiB over 29): the relay
  # leg's address family (Relay.leg, NodeAddrs.LegHost, the check's family) is subscription code — the relay twin's usability
  # and its target are built in this Worker, so it cannot move to another role.
  # Ordered Mihomo template groups bring the public Worker to 29.8 MiB (228 KiB left): it matches filters against each
  # person's proxy names while serving their subscription.
  # 31 MiB in December 2026 (30.0 MiB measured, 1.8 KiB over 30; the agent and admin messages of the node checks alone had left it
  # 135 bytes over): the seven new alert kinds (the AlertKind enum, their Telegram texts and the health kinds) and the NodeCheck
  # command of the agent contract are generated and panel code that every wireCore Worker links; nothing of the checks runs here.
  # They cannot move to another role: the Telegram texts are one switch for every kind.
  # 32 MiB with the sealed sync of the Mistgate client through a mirror (30.98 MiB measured, 16 KiB left under 31, too little for
  # the next change): crypto/hpke with all its suites, opening the request and sealing the answer, 104 KiB. It cannot move to
  # another role: this Worker answers the sync of the apps, and a sealed one is the same sync.
  "mistgate-edge-public:32"
  # The agent link: wireCore plus the link driver. Measured 26.4 MiB.
  # 31 MiB in November 2026 (30.003 MiB measured, 2.9 KiB over 30): nothing of own probes runs here (the service, its
  # proto package and its health code are VPS-only and are not linked), but the fields a probe point adds to the shared
  # CountryVantage message (why, probe name, port) are part of adminv1, which wireCore links into every Worker, and the
  # previous steps had left this entry 5 KiB of room. The message cannot move: the admin reads it from the same package.
  # With the reverse relay (30.29 MiB measured with TrustTunnel and own probes also in, limit 31 as above): the bridge part of
  # the desired state and of the agents' reports (BridgeServe, BridgeDial, BridgeState) is this Worker's own job; the generated
  # agent messages alone are about 80 KB.
  # 32 MiB in December 2026 (31.06 MiB measured, 69 KiB over 31): the announcement messages and the four announcement RPCs of the
  # subscription service are generated adminv1 code, which wireCore links into every Worker; nothing of the announcements runs here
  # and they cannot move: the admin and the public page read them from the same package.
  "mistgate-edge-link:32"
  # Scheduled work: wireCore, so Telegram, updates and WARP are in it for the work that will move here. Measured 25.1 MiB;
  # 28.1 MiB in November 2026 with the two-sender UDP port check (fleet, in wireCore: the periodic port recheck runs here).
  # 32 MiB with the silent-port detector (30.9 MiB before, 31.03 MiB measured, 35 KiB over 31): the hourly count over the connection
  # statistics, the stored findings and the alert conditions are evaluator code, and the evaluator's cron tick runs only here (only
  # this Worker runs EdgeTick). The admin Worker does not link it: app.Build and app.BuildJobs switch it on (EnableSilentPorts) and
  # BuildAdmin does not, which left the admin 1 KiB smaller.
  # People notices, drafts and both bot polls run on the admin cron (ADR 0019), leaving this Worker room.
  # 33 MiB in December 2026 (32.0 MiB measured, 4 KiB over 32 with 1.1 KiB left before): the silent-port detector reads how each
  # engine counts an attempt that did not finish, so a server whose handshakes all finish is no longer called cut. It is evaluator
  # code, which runs only in this Worker's tick, so it cannot move to another role.
  "mistgate-edge-jobs:33"
  # The admin API and the SPA: the largest role, every admin service. Measured 37.6 MiB; 40.1 MiB with the external reachability
  # sources (cheburcheck, bsbord), whose owner RPCs (settings, sealed keys, the paid-check preview) need the admin's step-up and
  # cannot live in jobs, where their ticks run.
  # 46 MiB in November 2026 (43.0 MiB measured, 4 KiB left): closing alerts, the server-side audit filters, the check
  # rollup, retention settings and the request ids are admin RPCs and their messages, which is this Worker's job and has
  # no other Worker to go to. What the edge does not use stays out: the node runtime, host history, path loss, probes and
  # the panel's logs, export and metrics are VPS-only services (ProbeService, OpsService). Cloudflare's ceiling is 64 MiB;
  # past about 55 MiB the owner-only rare functions move to a Worker of their own. The debug capture's agent messages
  # (DebugCapture, DebugCaptureReport, SEVERITY_DEBUG) cost about 15 KB in every Worker, since each links the generated
  # agentv1 package; its RPCs are the VPS-only OpsService. The Agent update timeout/progress controls are owner-facing
  # admin RPCs and UI state, so they stay here rather than adding another Worker boundary. 47 MiB with the owner's own
  # subscription response headers (46.01 MiB measured, 9 KiB over 46): the settings RPC, its validation and the preview are
  # admin RPCs, and the TrustTunnel and bridge settings merged just before had left 91 KiB of room.
  # 48 MiB with who a node is handed out to (46.97 MiB measured, 28 KiB under 47): SetNodeSharing and the sharing a node
  # carries in every list are admin calls and cannot live in another Worker; the connect handler of one new call is most of it.
  # 49 MiB with the probe of a relay leg over the other address family (48.02 MiB measured, 18 KiB over 48): CheckRelay
  # with other_leg, the leg hints of ListRelayCandidates and the other-leg fields of a relay are admin calls, and the
  # fleet code that runs the probe is what they call.
  # 50 MiB with ordered Mihomo template groups (49.4 MiB measured): the admin Worker needs the same regexp2
  # matching as the public Worker to validate and preview unsaved templates. The public Worker serves saved profiles;
  # sending drafts there would add a new cross-Worker RPC for an owner-only operation.
  # The light people and Telegram tick runs here; health evaluation and stats ingestion stay out (ADR 0019).
  # 51 MiB in December 2026 (50.33 MiB measured, 343 KiB over 50): the announcements (table, store, four owner RPCs) and the
  # people's page feeds (announcements, what's new, the FAQ) are the subscription service's and the public page's code, and the
  # admin Worker serves the subscription service and previews the page; the node-check feed is an interface here and costs nothing.
  # 52 MiB in December 2026 (50.83 MiB measured, 172 KiB left): the node resolver's own steps need about 145 KiB of that, the
  # owner's rules (GetResolverRules, SetResolverRules: about 93 KiB) and the state of the resolvers with its counters
  # (GetResolverFleet: about 52 KiB), with the preset and the domain check still to come. All are owner RPCs with their adminv1
  # messages, which is this Worker's job.
  # 53 MiB with the remote sign-in to the routers (52.40 MiB measured, 414 KiB over 52, 610 left): seven owner RPCs with their
  # messages (about 50 KiB each), the checks of the gate's domain and node, and the role of the gate. The owner's session alone
  # may call them, so they belong to this Worker; no other one links the messages.
  "mistgate-edge-admin:53"
  # The Provisioner: wireCore plus the SSH client. Measured 29.4 MiB; 31.9 MiB in November 2026 with the panel's SSH key, the
  # authorized_keys management and the login by an own private key, which need that SSH client and so cannot live elsewhere.
  # 36 MiB in December 2026 (35.0 MiB measured, 1.6 KiB over 35, with 3 KiB left before this change; the limit had not been raised
  # since 31.9 MiB in November, the code of every wireCore Worker took the rest). The relay reads of the entry's desired state (RelayExitNodes,
  # RelayExitInbounds: one query each instead of two per relay, so that an entry can carry many relays, issue #47) are fleet code
  # that wireCore links into every Worker, the provision one too, though it builds no desired state; nothing of them runs here and
  # they cannot move: the fleet package is one. The reads were written to cost the least (slices, one query text per table).
  "mistgate-edge-provision:36"
)

status=0
# The assistant's messages are the VPS edition's only: a Worker links every message of the package, used or not, and these are about
# 365 KiB in each. The build line at the top of assistant.proto keeps their files out.
files="$(GOOS=js GOARCH=wasm go list -f '{{range .GoFiles}}{{$.ImportPath}}/{{.}}{{"\n"}}{{end}}' ./gen/mistgate/admin/v1/...)"
grep -q '/user\.pb\.go$' <<<"$files" || { echo "::error::the files of the admin messages were not listed"; status=1; }
if grep -E '/assistant\.[a-z.]+$' <<<"$files"; then
  echo "::error::the Workers would carry the assistant's messages; see the comment above this check"
  status=1
fi
for entry in "${entries[@]}"; do
  name="${entry%%:*}"
  limit=$(( ${entry##*:} * 1048576 ))
  wasm="$out/$name.wasm"
  GOOS=js GOARCH=wasm go build -tags nethttpomithttp2 -ldflags="-s -w" -trimpath -o "$wasm" "./cmd/$name"
  bytes=$(stat -c%s "$wasm")
  printf '%-26s %9d bytes  %5.1f MiB  limit %9d  headroom %8d bytes (%d KiB)\n' \
    "$name" "$bytes" "$(echo "$bytes" | awk '{print $1/1048576}')" "$limit" $((limit - bytes)) $(( (limit - bytes) / 1024 ))
  if [ "$bytes" -gt "$limit" ]; then
    echo "::error::$name.wasm is $bytes bytes, over its limit of $limit"
    status=1
  fi
  # text/template looks methods up by name, which makes the linker keep every exported method of every type (7.9 MB of the
  # wasm). The install page is Go code (internal/panel/provision/ui_page.go) for that reason.
  if GOOS=js GOARCH=wasm go list -deps "./cmd/$name" | grep -Ex 'text/template|html/template'; then
    echo "::error::cmd/$name imports a template engine; see the comment above this check"
    status=1
  fi
  # The subscription host's bridge (and the uTLS it dials with) is the VPS edition's only: the panel imports it from //go:build
  # !js files (internal/panel/subhost), and a Worker that linked it would carry a TLS stack it can never use.
  if GOOS=js GOARCH=wasm go list -deps "./cmd/$name" | grep -Ex 'github.com/refraction-networking/utls|github.com/mistgate/mistgate/internal/node/(bridge|subhost)'; then
    echo "::error::cmd/$name links the node bridge or uTLS; see the comment above this check"
    status=1
  fi
  # The assistant and its memory (a WebAssembly core and the wazero that runs it) are the VPS edition's only.
  deps="$(GOOS=js GOARCH=wasm go list -deps "./cmd/$name")"
  if grep -E '^(github.com/limeflash/quipu-embed|github.com/tetratelabs/wazero)(/|$)|/assistant/memorycore$' <<<"$deps"; then
    echo "::error::cmd/$name links the assistant's memory; see the comment above this check"
    status=1
  fi
done
exit $status
