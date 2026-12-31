#!/usr/bin/env bash
# The upgrade lab: what a person on the previous release meets when they move to this tree. Runs as root inside WSL
# or any Linux box, in a private network namespace and mount namespace (`unshare -n -m`, loopback only: nothing leaves the
# machine, nothing of the host is touched), and removes its work directory when it ends.
#
#   MSYS_NO_PATHCONV=1 wsl -d Ubuntu -u root -- bash scripts/e2e/upgrade.sh --old DIR --new DIR [--key FILE] [--signbundle FILE] [--fakerouter FILE] [--only a,b] [--keep] [--work DIR]
#
# --old DIR   holds `mistgate` and `mistgate-node` of the previous release (built from its tag, linux/amd64). The checks ask the
#             old programs what they can do (version, the agent's capabilities) and skip with a note what they cannot
# --new DIR   the same two from this tree. Both pairs are stamped with ONE throwaway release public key (-X
#             github.com/mistgate/mistgate/internal/buildinfo.ReleaseKey=...), --key is its private half (made by
#             `mistgate release keygen`); --signbundle is scripts/e2e/signbundle built for this machine. Without them the
#             node-update step (E) is skipped. --fakerouter is scripts/e2e/fakerouter built the same way; without it the router
#             step (F) is skipped.
#             Build each pair with CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags "-s -w -X BI.Version=vX
#             -X BI.Built=$(git log -1 --format=%ct) -X BI.ReleaseKey=<public key>" ./cmd/mistgate (and ./cmd/mistgate-node), BI being the
#             package above, in a checkout of the old tag and in this tree. No web build is needed: without web/dist the panel runs
#             (only the user's own page, a browser view of the subscription link, is not served; this lab does not compare it).
# --only      stages to run, comma separated, always in the order below. Default: all. With --keep, a later run can take up only
#             some stages again (the work directory keeps the data of the seed; use --work DIR with a directory that survives).
#
# The stages (the letters are those of the upgrade check list):
#   seed       the old panel (set up, one admin with a password and an authenticator code), an old agent on one node, two more nodes
#              that never connect, groups, profiles of the protocols of the old release, people with limits and terms, devices,
#              a WARP account, DNS presets, subscription settings, an own decoy site, a scheduled task, a NODE_DOWN alert, a backup file,
#              the node resolver on in Russia (an agent that has it), a device silent for 40 days of a person with no free place.
#              Then everything the old panel shows is captured (admin API, subscription links in every format, the tables of the
#              database) and the data directory is kept as data-old/.
#   upgrade    A: the new panel on the old data directory: migrations, start, the same captures, the difference; the rows of
#              people, devices, nodes and traffic are still there, release 187 (device parking) parks nothing,
#              release 188 keeps the subscription format of a device once its app comes.
#   oldnode    D: the old agent against the new panel: session, state, what the panel says about it.
#   parking    A: the old agent reports to the new panel, a day is simulated: the silent device is still not parked (about 3 min).
#   resolver   D: the node resolver on a node with the old agent: in Russia it cannot be switched on, what was on stays.
#   rollback   B: the old binary on a migrated database (a copy), as an owner would start it after a failed update.
#   router     F: a router bound to the new panel, on the old binary and back: it is told to be silent, it polls on, its binding, a
#              command and remote sign-ins of before (about 3 min).
#   restore    C: the backup the old panel made, restored by the new binary (command line) and checked by the new panel.
#   prefix     A: a default install (the admin under a secret path): does the owner's session survive?
#   volume     A: the new panel on a copy of the data with millions of event and audit rows: how long the migrations take.
#   nodeupdate E: a signed bundle of the new agent is rolled out to the old agent. A lab without internet cannot pass the panel's
#              gate (a client through every profile to the internet): the agent's side is what this checks. Then the new agent
#              (started by hand, with or without a rollout) gets the node resolver switched on in Russia.
#   rollback2  B: the same as rollback, after the new panel's features were used (TrustTunnel, plain WireGuard, new settings).
#
# Everything the lab writes is under the work directory; names and addresses are invented (example.com, 192.0.2.0/24, 2001:db8::/32).
# Secrets (admin password, authenticator secret, session cookie, enrollment token) are never printed.

set -Eeuo pipefail

OLD="" NEW="" KEY="" SIGNBUNDLE="" FAKEROUTER="" ONLY="" KEEP="" WORK=""
while [ $# -gt 0 ]; do
  case $1 in
    --old) OLD=${2:?--old needs a directory}; shift ;;
    --new) NEW=${2:?--new needs a directory}; shift ;;
    --key) KEY=${2:?--key needs a file}; shift ;;
    --signbundle) SIGNBUNDLE=${2:?--signbundle needs a file}; shift ;;
    --fakerouter) FAKEROUTER=${2:?--fakerouter needs a file}; shift ;;
    --only) ONLY=${2:?--only needs a list}; shift ;;
    --work) WORK=${2:?--work needs a directory}; shift ;;
    --keep) KEEP=1 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
  shift
done
[ -d "$OLD" ] && [ -d "$NEW" ] || { echo "--old and --new are required (directories with mistgate and mistgate-node)" >&2; exit 2; }
[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 2; }
for tool in jq curl python3 openssl unshare ip mount tar; do
  command -v "$tool" >/dev/null || { echo "missing tool: $tool" >&2; exit 2; }
done

# ---------------------------------------------------------------- outer: a private network and mount namespace, re-run inside

if [ "${MG_UP_INNER:-}" != 1 ]; then
  OLD=$(cd "$OLD" && pwd) NEW=$(cd "$NEW" && pwd)
  [ -z "$KEY" ] || KEY=$(realpath "$KEY")
  [ -z "$SIGNBUNDLE" ] || SIGNBUNDLE=$(realpath "$SIGNBUNDLE")
  [ -z "$FAKEROUTER" ] || FAKEROUTER=$(realpath "$FAKEROUTER")
  args=(--old "$OLD" --new "$NEW")
  [ -z "$KEY" ] || args+=(--key "$KEY")
  [ -z "$SIGNBUNDLE" ] || args+=(--signbundle "$SIGNBUNDLE")
  [ -z "$FAKEROUTER" ] || args+=(--fakerouter "$FAKEROUTER")
  [ -z "$ONLY" ] || args+=(--only "$ONLY")
  [ -z "$WORK" ] || args+=(--work "$WORK")
  [ -z "$KEEP" ] || args+=(--keep)
  exec env MG_UP_INNER=1 unshare -n -m bash "$(realpath "${BASH_SOURCE[0]}")" "${args[@]}"
fi

ip link set lo up
# the agent writes sysctl and journald drop-ins: hide the real directories behind memory
mkdir -p /etc/sysctl.d /etc/systemd/journald.conf.d
mount -t tmpfs tmpfs /etc/sysctl.d
mount -t tmpfs tmpfs /etc/systemd/journald.conf.d

: "${WORK:=$(mktemp -d /tmp/mg-upgrade.XXXXXX)}"
mkdir -p "$WORK"
chmod 700 "$WORK"
BIN=$WORK/bin
mkdir -p "$BIN/old" "$BIN/new"
cp "$OLD/mistgate" "$OLD/mistgate-node" "$BIN/old/"
cp "$NEW/mistgate" "$NEW/mistgate-node" "$BIN/new/"
chmod +x "$BIN"/old/* "$BIN"/new/*
OLD_VER=$("$BIN/old/mistgate" version | awk 'NR == 1 {print $2}')
T0=$(date +%s)
PUB=18443 ADM=18444 # a private namespace: nothing else listens here
ADMIN=http://localhost:$ADM
PANEL_URL=https://localhost:$PUB
NODE_NAME=de1
RESULTS=() PIDS=() CURL_INSECURE="" COOKIE="" LAST_PID="" PANEL_PID="" NODE_PID="" TOTP_LAST=0 STEPUP_UNTIL=0
STATE=$WORK/state.env
RU_SEEDED="" PARK_DEV="" # set by the seed when the old programs allow it
VOLUME_EVENTS=${VOLUME_EVENTS:-3000000} VOLUME_AUDIT=${VOLUME_AUDIT:-500000}

say() { printf '[%3ds] %s\n' $(($(date +%s) - T0)) "$*"; }
step() { printf '\n=== %s\n' "$*"; }
ok() { say "OK    $*"; RESULTS+=("OK    $*"); }
finding() { say "FIND  $*"; RESULTS+=("FIND  $*"); }
note() { say "note  $*"; RESULTS+=("note  $*"); }
die() { say "FAIL  $*"; RESULTS+=("FAIL  $*"); exit 1; }

spawn() { "$@" & LAST_PID=$!; PIDS+=("$LAST_PID"); }
alive() { local st; [ -n "${1:-}" ] && st=$(ps -o stat= -p "$1" 2>/dev/null) && [ -n "$st" ] && [ "${st:0:1}" != Z ]; }
stop_pid() {
  local pid=$1 i
  alive "$pid" || { wait "$pid" 2>/dev/null || true; return 0; }
  kill -TERM "$pid" 2>/dev/null || true
  for ((i = 0; i < 150; i++)); do alive "$pid" || break; sleep 0.1; done
  alive "$pid" && kill -KILL "$pid" 2>/dev/null || true
  wait "$pid" 2>/dev/null || true
}
cleanup() {
  local rc=$? p n
  trap - ERR
  set +e
  for ((p = ${#PIDS[@]} - 1; p >= 0; p--)); do stop_pid "${PIDS[$p]}"; done
  if [ -n "$KEEP" ]; then say "work directory kept: $WORK"; else rm -rf "$WORK"; fi
  echo
  echo "================ summary"
  printf '%s\n' "${RESULTS[@]}"
  # exit 0 before the last stage ran (a stray signal, an exit inside a stage) is not a pass
  if [ "$rc" = 0 ] && [ -z "${FINISHED:-}" ]; then rc=1; echo "UPGRADE LAB INTERRUPTED: the script exited before its last stage"; fi
  n=$(printf '%s\n' "${RESULTS[@]}" | grep -c '^FIND')
  echo "findings: $n"
  [ "$rc" != 0 ] || [ "$n" = 0 ] || rc=1
  [ "$rc" = 0 ] && echo "UPGRADE LAB DONE in $(($(date +%s) - T0)) s" || echo "UPGRADE LAB FAILED (exit $rc)"
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
trap 'say "FAIL  unexpected error at line $LINENO"; RESULTS+=("FAIL  unexpected error at line $LINENO")' ERR

wait_for() { local n=$1 what=$2 i; shift 2; for ((i = 0; i < n; i++)); do if "$@" >/dev/null 2>&1; then return 0; fi; sleep 1; done; say "timeout after ${n} s waiting for: $what"; return 1; }

# ---------------------------------------------------------------- admin API (Connect, JSON)

api() { # <Service/Method> [json] -> body; non-200 is an error (the body goes to stderr)
  local out code pkg=mistgate.admin.v1
  case $1 in TasksService/*) pkg=mistgate.tasks.v1 ;; esac
  out=$(curl -sS -m 60 ${CURL_INSECURE:+-k} -w $'\n%{http_code}' -X POST "$ADMIN/api/$pkg.$1" -H 'Content-Type: application/json' ${COOKIE:+-H "Cookie: $COOKIE"} -d "${2:-{\}}") || return 1
  code=${out##*$'\n'}
  out=${out%$'\n'*}
  if [ "$code" != 200 ]; then echo "api $1 -> HTTP $code: $out" >&2; return 1; fi
  printf '%s' "$out"
}
totp_code() {
  python3 - "$TOTP_SECRET" <<'PY'
import base64, hashlib, hmac, struct, sys, time
b32 = sys.argv[1].upper()
key = base64.b32decode(b32 + "=" * (-len(b32) % 8))
h = hmac.new(key, struct.pack(">Q", int(time.time()) // 30), hashlib.sha1).digest()
o = h[-1] & 15
print("%06d" % ((struct.unpack(">I", h[o:o + 4])[0] & 0x7FFFFFFF) % 10**6))
PY
}
fresh_totp() { # waits for a 30 s step newer than the last one used (a code is single use); the step is kept in a file, as this runs in $(...)
  local step last=0
  [ ! -f "$WORK/totp.last" ] || last=$(<"$WORK/totp.last")
  while step=$(($(date +%s) / 30)); [ "$step" -le "$last" ]; do sleep 1; done
  echo "$step" >"$WORK/totp.last"
  totp_code
}
stepup() {
  local out now
  now=$(date +%s)
  [ "$STEPUP_UNTIL" -gt $((now + 90)) ] && return 0
  out=$(api AuthService/FinishStepUp "$(jq -nc --arg c "$(fresh_totp)" '{totpCode:$c}')") || return 1
  STEPUP_UNTIL=$(jq -r '.stepUpUntilUnix | tonumber' <<<"$out")
}
mutate() { stepup && api "$@"; }
panel_up() { curl -sf -m 3 ${CURL_INSECURE:+-k} -o /dev/null "$ADMIN/api/mistgate.admin.v1.AuthService/GetLoginInfo" -H 'Content-Type: application/json' -d '{}'; }

# session_cookie <header file>: the session cookie a response set (the name is __Host-sid, or sid on the plain-HTTP admin listener of a newer panel)
session_cookie() { sed -n 's/^[Ss]et-[Cc]ookie: \(\(__Host-\)\{0,1\}sid=[^;]*\).*/\1/p' "$1" | tr -d '\r'; }

# sign in with the password and an authenticator code (a new session; the old cookie is not needed)
login() {
  local hdr=$WORK/login.hdr out
  out=$(curl -sS -m 40 -D "$hdr" -X POST "$ADMIN/api/mistgate.admin.v1.AuthService/PasswordLogin" -H 'Content-Type: application/json' \
    -d "$(jq -nc --arg l owner --arg p "$ADMIN_PASSWORD" --arg c "$(fresh_totp)" '{login:$l, password:$p, totpCode:$c}')") || return 1
  grep -q '^HTTP/[0-9.]* 200' "$hdr" || { echo "PasswordLogin: $(head -1 "$hdr") $out" >&2; return 1; }
  COOKIE=$(session_cookie "$hdr")
  [ -n "$COOKIE" ] || { echo "PasswordLogin: no session cookie in the answer" >&2; return 1; }
  STEPUP_UNTIL=$(($(date +%s) + 280))
}

# ---------------------------------------------------------------- processes

# start_panel <old|new> [env assignments...]: serves $DATA on the public listener (TLS) and the admin one (plain HTTP)
start_panel() {
  local which=$1
  shift
  spawn env MISTGATE_HEALTH_BLIP_WINDOW=3s "$@" "$BIN/$which/mistgate" serve --data-dir "$DATA" --listen "127.0.0.1:$PUB" \
    --tls-cert "$WORK/pub.crt" --tls-key "$WORK/pub.key" --agent-addr "127.0.0.1:$PUB" >>"$WORK/panel-$which.log" 2>&1
  PANEL_PID=$LAST_PID
  wait_for 90 "the $which panel to answer" panel_up || { tail -n 15 "$WORK/panel-$which.log"; die "the $which panel did not start"; }
}
stop_panel() { [ -z "$PANEL_PID" ] || stop_pid "$PANEL_PID"; PANEL_PID=""; }
start_node() { spawn "$BIN/$1/mistgate-node" run --state-dir "$NODE_STATE" >>"$WORK/node-$1.log" 2>&1; NODE_PID=$LAST_PID; }
stop_node() { [ -z "$NODE_PID" ] || stop_pid "$NODE_PID"; NODE_PID=""; }

node_json() { api NodeService/ListNodes '{"includeRetired":true}' | jq -c --arg n "$1" '.nodes[] | select(.name == $n)'; }
node_status() { node_json "$1" | jq -r .status; }
node_online() { [ "$(node_status "$NODE_NAME")" = NODE_STATUS_ONLINE ]; }
# a node with no internet shows NO_TRAFFIC once its synthetic checks have failed: connected is what an agent test needs
node_connected() { api NodeService/GetNodeRuntime "{\"nodeId\":\"${DE1:-}\"}" | jq -e '.nodes[0].connected == true'; }
node_offline() { [ "$(node_status "$NODE_NAME")" != NODE_STATUS_ONLINE ]; }

save_state() { { for v in "$@"; do printf '%s=%q\n' "$v" "${!v}"; done; } >>"$STATE"; chmod 600 "$STATE"; }
load_state() { [ ! -f "$STATE" ] || . "$STATE"; }

DATA=$WORK/data NODE_STATE=$WORK/node-state
mkdir -p "$WORK/cap"

# ---------------------------------------------------------------- the database and the agent's state, for what the API does not say

# db <sql> [params...]: the panel's database (also while the panel runs); rows as col|col
db() {
  python3 - "$DATA/mistgate.db" "$@" <<'PY'
import sqlite3, sys
con = sqlite3.connect(sys.argv[1], timeout=30)
for r in con.execute(sys.argv[2], sys.argv[3:]).fetchall():
    print("|".join("" if v is None else str(v) for v in r))
con.commit()
PY
}
node_db() { db "select $1 from node where id = ?" "$DE1"; } # <columns> of de1
# has_cap <capability>: the connected or last seen agent of de1 lists it
has_cap() { local caps; caps=$(node_db agent_caps) || return 1; [[ " $caps " == *" $1 "* ]]; }
has_column() { [ "$(db 'select count(*) from pragma_table_info(?) where name = ?' "$1" "$2")" = 1 ]; }
# agent_resolver_is <true|false> and agent_country_is <code>: the node settings in the desired state the agent holds on disk
agent_resolver_is() { [ "$(jq -r '.settings.nodeResolverEnabled // false' "$NODE_STATE/state.json" 2>/dev/null)" = "$1" ]; }
agent_country_is() { [ "$(jq -r '.settings.countryCode // ""' "$NODE_STATE/state.json" 2>/dev/null)" = "$1" ]; }

# ---------------------------------------------------------------- captures: what the panel shows, before and after

# the compare tool: flattens two JSON documents to path = value and prints what is only in one and what differs. Keys that
# change by themselves (clocks, counters, uptime) are not compared.
cat >"$WORK/jdiff.py" <<'PY'
import json, re, sys
VOLATILE = re.compile(r"(?i)(^|\.)(nowUnix|lastSeen\w*|uptime\w*|rtt\w*|ageS|at\w*Unix|\w*Unix|startedAt|connectedSince|updatedAt|checkedAt|cpu\w*|mem\w*|load\w*|rx\w*|tx\w*|sessionId|session\w*|elapsed\w*|pid|goroutines|rss\w*|heap\w*|latency\w*)$")
def flat(o, p=""):
    if isinstance(o, dict):
        for k, v in o.items():
            yield from flat(v, f"{p}.{k}" if p else k)
    elif isinstance(o, list):
        # a list of objects with a unique id (or name) is keyed by it: a new element in the middle does not shift the rest
        key = next((k for k in ("id", "name", "code") if o and all(isinstance(i, dict) and isinstance(i.get(k), str) for i in o)
                    and len({i[k] for i in o}) == len(o)), None)
        for i, v in enumerate(o):
            yield from flat(v, f"{p}[{v[key] if key else i}]")
    else:
        yield p, o
def load(f):
    try:
        return dict(flat(json.load(open(f))))
    except Exception as e:
        return {"<unreadable>": str(e)}
a, b = load(sys.argv[1]), load(sys.argv[2])
def leaf(p): return re.sub(r"\[[^\]]*\]", "", p).split(".")[-1]
added = sorted(k for k in b if k not in a)
removed = sorted(k for k in a if k not in b)
changed = sorted(k for k in a if k in b and a[k] != b[k] and not VOLATILE.search(leaf(k)))
for k in removed: print("  - %s = %s" % (k, json.dumps(a[k])[:90]))
for k in changed: print("  ~ %s: %s -> %s" % (k, json.dumps(a[k])[:60], json.dumps(b[k])[:60]))
# a newer panel has fields the old one did not send, on every element of a list: one line per field, after what is gone or differs
new = {}
for k in added: new.setdefault(re.sub(r"\[[^\]]*\]", "[*]", k), []).append(k)
for ks in new.values():
    print("  + %s = %s%s" % (ks[0], json.dumps(b[ks[0]])[:90], " (and %d more like it)" % (len(ks) - 1) if len(ks) > 1 else ""))
PY

# cap <label>: the admin API as one JSON file per call under $WORK/cap/<label>/, ids and names as they are
cap() {
  local d=$WORK/cap/$1 id name did
  mkdir -p "$d"
  api UserService/ListUsers '{}' | jq -S . >"$d/users.json"
  for id in $(jq -r '.users[].id' "$d/users.json"); do
    name=$(jq -r --arg i "$id" '.users[] | select(.id == $i) | .name' "$d/users.json")
    api UserService/GetUser "{\"userId\":\"$id\"}" | jq -S . >"$d/user-$name.json"
    for did in $(jq -r '.devices[]?.id' "$d/user-$name.json"); do
      api DeviceService/GetDeviceConfigs "{\"deviceId\":\"$did\"}" 2>/dev/null | jq -S . >"$d/devcfg-$name-$did.json" || true
    done
    api UserService/GetSubscriptionLink "{\"userId\":\"$id\"}" 2>/dev/null | python3 -c 'import hashlib, json, sys; d = json.load(sys.stdin); p = d.pop("pagePassword", ""); d["pagePasswordSha"] = hashlib.sha256(p.encode()).hexdigest()[:10] if p else ""; print(json.dumps(d, sort_keys=True))' | jq -S . >"$d/sublink-$name.json" || true
  done
  api GroupService/ListGroups '{}' | jq -S . >"$d/groups.json"
  api ProfileService/ListProfiles '{}' | jq -S . >"$d/profiles.json"
  for id in $(jq -r '.profiles[].id' "$d/profiles.json"); do
    api ProfileService/GetProfile "{\"profileId\":\"$id\"}" | jq -S . >"$d/profile-$id.json"
  done
  api NodeService/ListNodes '{"includeRetired":true}' | jq -S . >"$d/nodes.json"
  for id in $(jq -r '.nodes[].id' "$d/nodes.json"); do
    name=$(jq -r --arg i "$id" '.nodes[] | select(.id == $i) | .name' "$d/nodes.json")
    api NodeService/GetNode "{\"nodeId\":\"$id\"}" | jq -S . >"$d/node-$name.json"
    api WarpService/GetWarp "{\"nodeId\":\"$id\"}" | jq -S . >"$d/warp-$name.json"
  done
  api SubscriptionService/GetSubscriptionSettings '{}' | jq -S . >"$d/subscription-settings.json"
  api DnsService/ListDnsPresets '{}' | jq -S . >"$d/dns-presets.json"
  api InstanceService/GetInstance '{}' | jq -S . >"$d/instance.json"
  api BackupService/GetBackupSettings '{}' | jq -S . >"$d/backup-settings.json"
  api TelegramService/GetTelegram '{}' | jq -S . >"$d/telegram.json"
  api HealthService/ListAlerts '{}' | jq -S . >"$d/alerts.json"
  api FleetService/ListEvents '{"limit":200}' | jq -S . >"$d/events.json"
  api AuthService/GetSecuritySettings '{}' | jq -S . >"$d/security.json"
  api ClientApiService/GetClientApi '{}' | jq -S . >"$d/client-api.json" 2>/dev/null || true
  api ClientCompatService/GetClientCompat '{}' | jq -S . >"$d/client-compat.json" 2>/dev/null || true
  api UpdateService/GetUpdates '{}' | jq -S . >"$d/updates.json"
  api TasksService/ListTasks '{}' | jq -S . >"$d/tasks.json" 2>/dev/null || true
  api AuthService/ListSessions '{}' | jq -S . >"$d/sessions.json" 2>/dev/null || true
}

# subs <label>: every person's subscription link fetched as the apps do. One file per person and client: the headers (sorted,
# without the clock) and the body. The panel takes a device id of 10 to 64 characters; with a shorter one the app gets the shared place.
SUB_CLIENTS=("browser|Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36|"
  "curl|curl/8.5.0|" "happ|Happ/2.7.0/ios|" "mihomo|mihomo/1.19.31|" "xrayjson|v2rayNG/1.9.0|?format=xray-json" "singbox|sing-box/1.12.0|?format=sing-box")
subs() {
  local d=$WORK/cap/$1/subs c name ua q url user f
  mkdir -p "$d"
  for user in $(jq -r '.users[].name' "$WORK/cap/$1/users.json"); do
    url=$(jq -r .url "$WORK/cap/$1/sublink-$user.json" 2>/dev/null) || continue
    [ -n "$url" ] && [ "$url" != null ] || continue
    for c in "${SUB_CLIENTS[@]}"; do
      IFS='|' read -r name ua q <<<"$c"
      f=$d/$user-$name
      sleep 0.1 # the public listener takes 60 requests at once from one address, then 10 a second
      # the link points at the public listener (TLS, the lab's own certificate)
      curl -sS -m 30 -k -D "$f.hdr" -o "$f.body" -A "$ua" -H "X-HWID: lab-hwid-$user" -H "X-Device-OS: Linux" -H "X-Device-Model: lab" \
        "$url$q" 2>"$f.err" || echo "curl failed: $(cat "$f.err")" >"$f.hdr"
      # the headers without the date, sorted: they are part of what an app sees
      sed -i 's/\r$//; /^[Dd]ate:/d; /^[Cc]ontent-[Ll]ength:/d' "$f.hdr"
      sort -f -o "$f.hdr" "$f.hdr"
    done
  done
}

# dbdump <label> <data dir>: the tables of the database as they are on disk: row counts and a hash of each table's content
dbdump() {
  python3 - "$2/mistgate.db" "$WORK/cap/$1/db.json" <<'PY'
import hashlib, json, sqlite3, sys
con = sqlite3.connect("file:%s?mode=ro" % sys.argv[1], uri=True)
out = {"tables": {}, "schema_version": con.execute("select coalesce(max(version_id),0) from goose_db_version").fetchone()[0]}
for (t,) in con.execute("select name from sqlite_master where type='table' and name not like 'sqlite_%' order by 1").fetchall():
    cols = [c[1] for c in con.execute('pragma table_info("%s")' % t)]
    n = con.execute('select count(*) from "%s"' % t).fetchone()[0]
    h = hashlib.sha256()
    for row in con.execute('select * from "%s" order by %s' % (t, ",".join('"%s"' % c for c in cols))):
        h.update(repr(row).encode())
    out["tables"][t] = {"rows": n, "cols": cols, "sha": h.hexdigest()[:12]}
json.dump(out, open(sys.argv[2], "w"), indent=1, sort_keys=True)
PY
}

# ---------------------------------------------------------------- stage seed

make_profile() { api ProfileService/CreateProfile "$(jq -nc --arg p "$1" --arg n "$2" --arg s "$3" '{protocol:$p, name:$n, settingsJson:$s}')" | jq -r .profile.id; }
make_inbound() { api ProfileService/CreateInbound "{\"profileId\":\"$1\",\"nodeId\":\"$2\"}" >/dev/null; }
default_settings() { api ProfileService/ListProtocols '{}' | jq -c --arg p "$1" '.protocols[] | select(.id == $p) | .defaultSettingsJson | fromjson'; }
mutate_ok() { mutate "$@" >/dev/null || die "$1 failed"; }

stage_seed() {
  step "seed: the previous release ($("$BIN/old/mistgate" version | head -1)) set up and filled through its API"
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 2 -subj /CN=localhost \
    -addext subjectAltName=DNS:localhost,IP:127.0.0.1 -keyout "$WORK/pub.key" -out "$WORK/pub.crt" 2>/dev/null
  local out token
  out=$("$BIN/old/mistgate" setup --data-dir "$DATA" --public-url "$PANEL_URL" --admin-listen "127.0.0.1:$ADM")
  token=$(sed -n 's|^Setup link: .*/setup#\(.*\)$|\1|p' <<<"$out")
  [ -n "$token" ] || die "no setup link in the output of setup"
  start_panel old
  ADMIN_PASSWORD=$(openssl rand -hex 14)
  local begin ceremony
  begin=$(api AuthService/BeginSetup "$(jq -nc --arg t "$token" --arg p "$ADMIN_PASSWORD" '{setupToken:$t, displayName:"Owner", method:"SETUP_METHOD_PASSWORD", login:"owner", password:$p}')")
  ceremony=$(jq -r .ceremonyId <<<"$begin")
  TOTP_SECRET=$(jq -r .totpSecret <<<"$begin")
  save_state ADMIN_PASSWORD TOTP_SECRET
  curl -sS -m 40 -D "$WORK/setup.hdr" -o /dev/null -X POST "$ADMIN/api/mistgate.admin.v1.AuthService/FinishSetup" -H 'Content-Type: application/json' \
    -d "$(jq -nc --arg t "$token" --arg c "$ceremony" --arg code "$(fresh_totp)" '{setupToken:$t, ceremonyId:$c, totpCode:$code}')"
  grep -q '^HTTP/[0-9.]* 200' "$WORK/setup.hdr" || die "FinishSetup failed"
  COOKIE=$(sed -n 's/^[Ss]et-[Cc]ookie: \(\(__Host-\)\{0,1\}sid=[^;]*\).*/\1/p' "$WORK/setup.hdr" | tr -d '\r')
  STEPUP_UNTIL=$(($(date +%s) + 280))
  save_state COOKIE
  ok "old panel up, owner created (password + authenticator code), signed in"

  # ---- nodes: de1 gets a real (old) agent; nl1 and fi1 are enrolled but never connect
  local enroll cmd
  enroll=$(mutate NodeService/CreateEnrollment '{"name":"de1","address":"127.0.0.1"}') || die "CreateEnrollment de1"
  DE1=$(jq -r .node.id <<<"$enroll")
  cmd=$(jq -r .installCommand <<<"$enroll" | grep -m1 ' enroll ')
  flag() { sed -n "s/.* --$1 \([^ ]*\).*/\1/p" <<<"$cmd"; }
  "$BIN/old/mistgate-node" enroll --panel "$(flag panel)" --sni "$(flag sni)" --ca-sha256 "$(flag ca-sha256)" --token "$(flag token)" \
    --state-dir "$NODE_STATE" >"$WORK/node-enroll.log" 2>&1 || { sed 's/--token [^ ]*/--token [x]/' "$WORK/node-enroll.log" | tail -5; die "enroll failed"; }
  NL1=$(mutate NodeService/CreateEnrollment '{"name":"nl1","address":"192.0.2.10","sharing":{"mode":"NODE_SHARE_MODE_ALL"}}' | jq -r .node.id)
  FI1=$(mutate NodeService/CreateEnrollment '{"name":"fi1","address":"2001:db8::5","sharing":{"mode":"NODE_SHARE_MODE_ALL"}}' | jq -r .node.id)
  mutate_ok NodeService/UpdateNode "$(jq -nc --arg n "$DE1" '{nodeId:$n, countryCode:"DE", location:"Falkenstein", provider:"ExampleHost", notes:"main exit"}')"
  mutate_ok NodeService/UpdateNode "$(jq -nc --arg n "$NL1" '{nodeId:$n, countryCode:"NL", location:"Amsterdam", provider:"ExampleHost", bandwidthMbps:1000, publicLabel:"Amsterdam"}')"
  mutate_ok NodeService/UpdateNode "$(jq -nc --arg n "$FI1" '{nodeId:$n, countryCode:"FI", location:"Helsinki", provider:"SampleCloud", notes:"spare"}')"
  start_node old
  wait_for 90 "the old agent ONLINE" node_online || die "the old agent never came ONLINE"
  ok "nodes de1 (old agent ONLINE), nl1 and fi1 (enrolled, never connected)"

  # ---- DNS and the subscription settings
  local dns
  dns=$(mutate DnsService/CreateDnsPreset '{"name":"lab-resolvers","description":"two resolvers and a split","servers":[{"kind":"DNS_SERVER_KIND_PLAIN","address":"192.0.2.53"},{"kind":"DNS_SERVER_KIND_DOH","address":"https://dns.example.com/dns-query"}],"split":[{"suffixes":[".example.net"],"servers":[{"kind":"DNS_SERVER_KIND_PLAIN","address":"192.0.2.54"}]}],"ipv4Only":true,"blockAds":true}') \
    || die "CreateDnsPreset"
  DNS1=$(jq -r .preset.id <<<"$dns")
  local set
  set=$(api SubscriptionService/GetSubscriptionSettings '{}' | jq -c '.settings
    | .title = "Lab VPN" | .announcement = "Maintenance on Sunday" | .supportUrl = "https://support.example.com/help"
    | .updateIntervalHours = 6 | .serverNameTemplate = "{flag} {node} / {profile}"
    | .rules += [{uaContains:"labclient", format:"SUB_FORMAT_MIHOMO_YAML"}]')
  mutate_ok SubscriptionService/UpdateSubscriptionSettings "$(jq -nc --argjson s "$set" --arg d "$DNS1" '{settings: ($s | .defaultDnsPresetId = $d)}')"
  ok "DNS preset and subscription settings (title, announcement, support link, name template, own serving rule)"

  # ---- profiles of every protocol the old release has
  local p
  p=$(default_settings hysteria2 | jq -c '.tls_mode = "self_signed" | .port = 18701 | .hop = {from: 18710, to: 18719} | .obfs.password = "$generate"')
  HY2=$(make_profile hysteria2 lab-hy2 "$p")
  p=$(default_settings hysteria2 | jq -c '.tls_mode = "self_signed" | .port = 18702 | .obfs = {type: "none"} | .masquerade = {type: "decoy"}')
  HY2B=$(make_profile hysteria2 lab-hy2-plain "$p")
  p=$(default_settings vless | jq -c '.port = 18703 | .reality.target_kind = "site" | .reality.target = "www.example.com:443" | .reality.server_names = ["www.example.com"] | .reality.short_ids = ["a1b2c3d4"]')
  VLESS=$(make_profile vless lab-vless-reality "$p") || VLESS=""
  p=$(default_settings awg | jq -c 'del(.subnet4, .subnet6) | .port = 18704')
  AWG31=$(make_profile awg lab-awg31 "$p") || AWG31=""
  p=$(default_settings mtproto | jq -c '.port = 18705 | .fake_tls = {kind: "site", domain: "www.example.com"}')
  MTP=$(make_profile mtproto lab-telegram "$p") || MTP=""
  for p in HY2 HY2B VLESS AWG31 MTP; do [ -n "${!p}" ] && [ "${!p}" != null ] || note "profile $p was not created"; done
  make_inbound "$HY2" "$DE1"; make_inbound "$HY2B" "$DE1"; make_inbound "$HY2" "$NL1"; make_inbound "$HY2" "$FI1"
  [ -z "$VLESS" ] || { make_inbound "$VLESS" "$DE1" || true; make_inbound "$VLESS" "$NL1" || true; }
  [ -z "$AWG31" ] || { make_inbound "$AWG31" "$DE1" || true; make_inbound "$AWG31" "$NL1" || true; }
  [ -z "$MTP" ] || { make_inbound "$MTP" "$DE1" || true; }
  save_state DE1 NL1 FI1 DNS1 HY2 HY2B VLESS AWG31 MTP
  ok "profiles hysteria2 x2, vless, awg, mtproto with inbounds on de1, nl1, fi1"

  # ---- groups and people
  local g1 g2
  g1=$(api GroupService/CreateGroup "$(jq -nc --arg a "$HY2" --arg b "$VLESS" --arg c "$AWG31" --arg d "$MTP" '{name:"Friends", color:"sky", profileIds:([$a,$b,$c,$d]|map(select(length>0)))}')" | jq -r .group.id)
  g2=$(api GroupService/CreateGroup "$(jq -nc --arg a "$HY2" --arg b "$HY2B" --arg d "$DNS1" --arg n "$FI1" '{name:"Family", color:"sand", profileIds:[$a,$b], dnsPresetId:$d, disabledNodeIds:[$n]}')" | jq -r .group.id)
  api GroupService/CreateGroup '{"name":"Spare"}' >/dev/null
  GRP1=$g1 GRP2=$g2
  mk_user() { api UserService/CreateUser "$1" | jq -r .user.id; }
  ALICE=$(mk_user "$(jq -nc --arg g "$g1" '{name:"alice", groupId:$g, quotaBytes:53687091200, quotaReset:"QUOTA_RESET_MONTH", termDays:90, deviceLimit:3, speedLimitBps:5000000, deviceSpeedLimitBps:2500000}')")
  BOB=$(mk_user "$(jq -nc --arg g "$g2" --arg n "$DE1" '{name:"bob", groupId:$g, nodes:{all:false, nodeIds:[$n]}}')")
  CAROL=$(mk_user "$(jq -nc --arg g "$g1" '{name:"carol", groupId:$g, termDays:7, apps:{happ:true, amnezia:false, telegram:true}}')")
  DAVE=$(mk_user "$(jq -nc --arg g "$g2" '{name:"dave", groupId:$g, quotaBytes:1073741824, quotaReset:"QUOTA_RESET_WEEK"}')")
  ERIN=$(mk_user "$(jq -nc --arg g "$g2" '{name:"erin", groupId:$g}')")
  mutate_ok UserService/UpdateUser "$(jq -nc --arg u "$BOB" --arg d "$DNS1" '{userId:$u, subscriptionName:"Bob laptop", dnsPresetId:$d}')"
  mutate_ok UserService/SetUsersEnabled "$(jq -nc --arg u "$CAROL" '{userIds:[$u], enabled:false}')"
  mutate_ok UserService/UpdateUser "$(jq -nc --arg u "$DAVE" '{userId:$u, expiresUnix:1700000000}')"
  save_state GRP1 GRP2 ALICE BOB CAROL DAVE ERIN
  ok "three groups, five people (limits, terms, a speed limit, a node choice, a DNS choice, one disabled, one expired)"

  # ---- devices: AmneziaWG keys of the old panel
  if [ -n "$AWG31" ]; then
    api DeviceService/CreateAwgDevice "$(jq -nc --arg u "$ALICE" --arg p "$AWG31" '{userId:$u, profileId:$p, platform:"ios", label:"alice-phone"}')" >"$WORK/dev-alice-phone.json" \
      && ok "AmneziaWG device of alice created" || note "CreateAwgDevice of alice failed"
    api DeviceService/CreateAwgDevice "$(jq -nc --arg u "$ALICE" --arg p "$AWG31" '{userId:$u, profileId:$p, platform:"linux", label:"alice-laptop"}')" >"$WORK/dev-alice-laptop.json" || true
  fi

  # ---- WARP: an imported account (the panel keeps it; the agent cannot reach anything here)
  local wk conf
  wk=$(python3 -c 'import base64, os; print(base64.b64encode(os.urandom(32)).decode()); print(base64.b64encode(os.urandom(32)).decode())')
  conf=$(printf '[Interface]\nPrivateKey = %s\nAddress = 172.16.0.2/32\nMTU = 1280\n\n[Peer]\nPublicKey = %s\nAllowedIPs = 0.0.0.0/0\nEndpoint = 192.0.2.99:2408\n' "$(sed -n 1p <<<"$wk")" "$(sed -n 2p <<<"$wk")")
  if mutate WarpService/ImportWarp "$(jq -nc --arg n "$DE1" --arg c "$conf" '{nodeId:$n, profileConf:$c}')" >"$WORK/warp-import.json"; then ok "WARP account imported on de1"; else note "ImportWarp failed: $(head -c 200 "$WORK/warp-import.json")"; fi

  # ---- an own decoy site on two nodes (the same bundle: one site after the migration of the decoy library), a scheduled task
  python3 - "$WORK/decoy.zip" <<'PYZ'
import sys, zipfile
with zipfile.ZipFile(sys.argv[1], "w") as z:
    z.writestr("index.html", "<!doctype html><title>Lab studio</title><h1>Lab studio</h1>")
    z.writestr("style.css", "body{font-family:sans-serif}")
PYZ
  local dn
  for dn in "$DE1" "$NL1"; do
    mutate NodeService/SetNodeDecoyMode "$(jq -nc --arg n "$dn" --arg b "$(base64 -w0 "$WORK/decoy.zip")" '{nodeId:$n, mode:"own", bundleArchive:$b}')" >/dev/null       && ok "own decoy site set on a node" || note "SetNodeDecoyMode failed on a node"
  done
  mutate TasksService/CreateTask '{"task":{"name":"Fleet digest","kind":"TASK_KIND_CHECK","enabled":true,"schedule":{"kind":"SCHEDULE_KIND_DAILY","minuteOfDay":450},"steps":[{"tool":"fleet_digest","argsJson":"{\"hours\":24}","conditions":[{"path":"totals.nodes_problem_now","op":"gt","value":"0"}]}]}}' >"$WORK/task.json"     && ok "scheduled task created" || note "CreateTask failed: $(head -c 200 "$WORK/task.json")"

  # ---- the node's inbounds settle
  inbounds_settled() { api NodeService/GetNode "{\"nodeId\":\"$DE1\"}" | jq -e '[.inbounds[] | select(.state == "INBOUND_STATE_PENDING" or .state == "INBOUND_STATE_APPLYING")] | length == 0'; }
  wait_for 90 "the inbounds of de1 to settle" inbounds_settled || note "inbounds of de1 still not settled"
  api NodeService/GetNode "{\"nodeId\":\"$DE1\"}" | jq -r '.inbounds[] | "    inbound \(.protocol) \(.state) \(.lastError // "")"' | cut -c1-160

  # ---- a release with the node resolver: it is on, on a node in Russia, before the upgrade
  RU_SEEDED=""
  if has_cap node-resolver/2; then
    stepup
    if api NodeService/UpdateNode "$(jq -nc --arg n "$DE1" '{nodeId:$n, countryCode:"RU", nodeResolverEnabled:true, nodeResolverCountryConfirmed:true}')" >"$WORK/resolver-ru.json" 2>&1; then
      wait_for 60 "the old agent to get the resolver switch" agent_resolver_is true || die "the old agent never got the resolver switch of the old panel"
      RU_SEEDED=1
      ok "the node resolver switched on at de1, now in Russia, by the old panel"
    else
      note "the old panel does not switch the node resolver on in Russia: $(mask <"$WORK/resolver-ru.json" | cut -c1-200)"
    fi
  else
    note "no node resolver in this old release (no node-resolver/2): nothing of it is seeded"
  fi

  # ---- a person whose server is only de1, for the device parking of release 187 (idle_device below)
  local g4
  g4=$(api GroupService/CreateGroup "$(jq -nc --arg a "$HY2B" '{name:"Lab idle", profileIds:[$a]}')" | jq -r .group.id)
  FRANK=$(mk_user "$(jq -nc --arg g "$g4" '{name:"frank", groupId:$g}')")
  save_state RU_SEEDED FRANK
  # ---- a note of the assistant and the panel's SSH key, for the check that nothing new starts by itself (stays_off below)
  mutate AssistantService/SaveMemory '{"text":"de1 is a lab node"}' >/dev/null 2>"$WORK/w.err" || note "no assistant note seeded: $(mask <"$WORK/w.err" | cut -c1-160)"
  mutate ProvisioningService/GetPanelSSHKey '{}' >/dev/null 2>"$WORK/w.err" || note "no panel SSH key seeded: $(mask <"$WORK/w.err" | cut -c1-160)"
  ok "seed data in place"
}

# frank's second device, silent for 40 days, and his one place taken by the first, which the captures keep fetching. "Silent for
# 40 days" and hours of traffic cannot be made through the API: they are written into the database (as the volume stage does).
idle_device() {
  local url dev mode set then_s hour code
  url=$(jq -r '.url // empty' "$WORK/cap/prime/sublink-frank.json" 2>/dev/null) || url=""
  [ -n "$url" ] || { note "parking: no subscription link of frank: not seeded"; return 0; }
  code=$(curl -sS -m 30 -k --retry 5 -o /dev/null -w '%{http_code}' -A "Happ/2.7.0/ios" -H "X-HWID: lab-frank-idle" -H "X-Device-OS: Linux" -H "X-Device-Model: lab-idle" "$url") || true
  dev=$(api UserService/GetUser "{\"userId\":\"$FRANK\"}" | jq -r 'first(.devices[]? | select(.model == "lab-idle") | .id) // empty')
  [ -n "$dev" ] || { note "parking: the second device of frank did not appear (HTTP $code): not seeded: $(api UserService/GetUser "{\"userId\":\"$FRANK\"}" | jq -c '[.devices[]? | {model, platform, idle}]')"; return 0; }
  then_s=$(($(date +%s) - 40 * 86400))
  db "update device set created_at = ?, last_seen_at = ? where id = ?" "$then_s" "$then_s" "$dev"
  ! has_column device last_connected_at || db "update device set last_connected_at = 0 where id = ?" "$dev"
  mutate_ok UserService/UpdateUser "$(jq -nc --arg u "$FRANK" '{userId:$u, deviceLimit:1}')"
  # parking happens only where the limit refuses
  mode=$(db "select v from setting where k = 'link_device_limit'")
  if [ "$mode" != enforce ] && [ "$mode" != strict ]; then
    set=$(api SubscriptionService/GetSubscriptionSettings '{}' | jq -c '.settings | .linkDeviceLimit = "LINK_DEVICE_LIMIT_ENFORCE"')
    mutate_ok SubscriptionService/UpdateSubscriptionSettings "$(jq -nc --argjson s "$set" '{settings:$s}')"
    mode=$(db "select v from setting where k = 'link_device_limit'")
  fi
  hour=$((($(date +%s) / 3600 - 2) * 3600))
  db "insert or replace into traffic_bucket (user_id, node_id, protocol, hour_start, bytes_up, bytes_down) values (?, ?, 'hysteria2', ?, 1111, 2222)" "$ALICE" "$DE1" "$hour"
  db "insert or replace into node_traffic_hour (node_id, protocol, hour_start, bytes_up, bytes_down) values (?, 'hysteria2', ?, 3333, 4444)" "$NL1" "$hour"
  if api UserService/GetUser "{\"userId\":\"$FRANK\"}" | jq -e --arg d "$dev" 'any(.devices[]; .id == $d and .idle == true)' >/dev/null; then
    PARK_DEV=$dev
    ok "frank: one place, taken by one device, and another silent for 40 days (the limit mode is $mode); two hours of traffic written"
  else
    note "parking: the old panel does not call the silent device idle: not seeded"
  fi
  save_state PARK_DEV
}

# capture_all <label> <data dir>: the admin API, the subscription links in every format, the tables of the database
capture_all() {
  cap "$1"
  subs "$1"
  dbdump "$1" "$2"
}

# backup_download <file>: the encrypted archive the panel makes for "File on this computer", with a passphrase
BACKUP_PASSPHRASE="lab passphrase of the backup"
backup_download() {
  local code
  stepup
  code=$(curl -sS -m 120 -o "$1" -w '%{http_code}' -X POST "$ADMIN/api/backup/download" -H 'Content-Type: application/json' -H "Cookie: $COOKIE" \
    -d "$(jq -nc --arg p "$BACKUP_PASSPHRASE" '{passphrase:$p}')")
  [ "$code" = 200 ] && [ -s "$1" ]
}

stage_seed_finish() {
  local f
  # the apps fetch the links twice: the first fetch of a new device is not the one that settles its credentials
  cap prime; subs prime; subs prime
  idle_device
  # the apps fetch the links: devices of Happ and the others are made by this (one HWID each)
  api UserService/ListUsers '{}' | jq -r '.users[].name' >"$WORK/names.txt"
  # a backup of the panel as it is, made by the old panel
  if backup_download "$WORK/backup-old.tar.gz.age"; then ok "backup made by the old panel ($(stat -c %s "$WORK/backup-old.tar.gz.age") bytes, passphrase)"; else note "the old panel's backup download failed (HTTP $(head -c 200 "$WORK/backup-old.tar.gz.age"))"; fi
  api NodeService/GetNodeRuntime "{\"nodeId\":\"$DE1\"}" | jq -S . >"$WORK/runtime-before.json"
  # the agent goes away: NODE_DOWN opens and stays open when the panel stops
  stop_node
  node_down_active() { api HealthService/ListAlerts "{\"nodeId\":\"$DE1\"}" | jq -e '[(.active // [])[] | select(.kind == "ALERT_KIND_NODE_DOWN")] | length == 1'; }
  wait_for 90 "NODE_DOWN to open" node_down_active || note "no NODE_DOWN alert in 90 s"
  # a second pass of the links with a link to every client, then capture
  capture_all old "$DATA"
  ok "everything the old panel shows is captured ($(find "$WORK/cap/old" -type f | wc -l) files)"
  stop_panel
  sleep 1
  rm -rf "$WORK/data-old"
  cp -a "$DATA" "$WORK/data-old"
  ok "data directory of the old panel kept ($(du -sk "$DATA" | cut -f1) KiB)"
}

# ---------------------------------------------------------------- compare two captures

# mask: tokens, keys and ids that are long are hidden in what the lab prints (the lab's secrets are throwaway, but the habit is free)
mask() { sed -E 's/[A-Za-z0-9+\/=_-]{28,}/<long>/g'; }

# compare_caps <from> <to>: prints the differences; sets CMP_DIFFS to the number of files that differ
CMP_DIFFS=0
compare_caps() {
  local a=$WORK/cap/$1 b=$WORK/cap/$2 f out n
  CMP_DIFFS=0
  for f in "$a"/*.json; do
    f=$(basename "$f")
    [ "$f" = db.json ] && continue
    if [ ! -f "$b/$f" ]; then echo "  [$f] only before"; CMP_DIFFS=$((CMP_DIFFS + 1)); continue; fi
    out=$(python3 "$WORK/jdiff.py" "$a/$f" "$b/$f" | mask)
    if [ -n "$out" ]; then n=$(wc -l <<<"$out"); echo "  [$f] $n difference(s)"; head -n 14 <<<"$out" | sed 's/^/    /'; [ "$n" -le 14 ] || echo "    ... ($((n - 14)) more)"; CMP_DIFFS=$((CMP_DIFFS + 1)); fi
  done
  for f in "$b"/*.json; do f=$(basename "$f"); [ -f "$a/$f" ] || echo "  [$f] only after"; done
  # subscriptions: byte for byte
  local same=0 diff=0
  for f in "$a"/subs/*.body; do
    f=$(basename "$f" .body)
    if cmp -s "$a/subs/$f.body" "$b/subs/$f.body" && cmp -s "$a/subs/$f.hdr" "$b/subs/$f.hdr"; then same=$((same + 1)); else
      diff=$((diff + 1))
      echo "  [subs/$f] differs: body $(cmp -s "$a/subs/$f.body" "$b/subs/$f.body" && echo same || echo "$(wc -c <"$a/subs/$f.body") -> $(wc -c <"$b/subs/$f.body") bytes"), headers $(cmp -s "$a/subs/$f.hdr" "$b/subs/$f.hdr" && echo same || echo differ)"
    fi
  done
  echo "  subscriptions: $same identical, $diff differ"
  CMP_DIFFS=$((CMP_DIFFS + diff))
  # tables
  python3 - "$a/db.json" "$b/db.json" <<'PY'
import json, sys
a, b = (json.load(open(f)) for f in sys.argv[1:3])
ta, tb = a["tables"], b["tables"]
print("  schema version %s -> %s" % (a["schema_version"], b["schema_version"]))
print("  tables only before: %s" % (", ".join(sorted(set(ta) - set(tb))) or "none"))
new = sorted(set(tb) - set(ta))
print("  tables only after (%d): %s" % (len(new), ", ".join("%s(%d)" % (t, tb[t]["rows"]) for t in new)))
for t in sorted(set(ta) & set(tb)):
    x, y = ta[t], tb[t]
    ncol = [c for c in y["cols"] if c not in x["cols"]]
    gone = [c for c in x["cols"] if c not in y["cols"]]
    note = []
    if x["rows"] != y["rows"]: note.append("rows %d -> %d" % (x["rows"], y["rows"]))
    if ncol: note.append("new columns " + ",".join(ncol))
    if gone: note.append("DROPPED columns " + ",".join(gone))
    if not ncol and not gone and x["rows"] == y["rows"] and x["sha"] != y["sha"]: note.append("content changed")
    if note: print("  table %-28s %s" % (t, "; ".join(note)))
PY
}

# ---------------------------------------------------------------- stage upgrade (A)

# data_kept: right after the start of the new panel, every row of the old database is still there; what it changed is named
data_kept() {
  local out lost changed
  out=$(python3 - "$WORK/data-old/mistgate.db" "$DATA/mistgate.db" <<'PY'
import sqlite3, sys
old, new = (sqlite3.connect("file:%s?mode=ro" % p, uri=True) for p in sys.argv[1:3])
lost, changed, counts = [], [], []
for t in ("user", "device", "device_credential", "node", "inbound", "inbound_traffic", "traffic_bucket", "node_traffic_hour"):
    info = old.execute('pragma table_info("%s")' % t).fetchall()
    if not info: continue # an older release without this table
    cols = [c[1] for c in info]
    key = [cols.index(c[1]) for c in info if c[5]]
    def rows(con):
        q = 'select %s from "%s"' % (",".join('"%s"' % c for c in cols), t)
        return {tuple(r[i] for i in key): r for r in con.execute(q)}
    a, b = rows(old), rows(new)
    counts.append("%s %d" % (t, len(a)))
    if a.keys() - b.keys(): lost.append("%s: %d of %d" % (t, len(a.keys() - b.keys()), len(a)))
    diff = sorted({cols[i] for k in a.keys() & b.keys() for i in range(len(cols)) if a[k][i] != b[k][i]})
    if diff: changed.append("%s(%s)" % (t, ",".join(diff)))
print("ROWS " + ", ".join(counts))
print("LOST " + "; ".join(lost))
print("CHANGED " + " ".join(changed))
PY
)
  lost=$(sed -n 's/^LOST //p' <<<"$out") changed=$(sed -n 's/^CHANGED //p' <<<"$out")
  if [ -z "$lost" ]; then ok "A: every row of the old database is still there ($(sed -n 's/^ROWS //p' <<<"$out"))"; else finding "A: rows are gone after the upgrade: $lost"; fi
  [ -z "$changed" ] || note "A: columns of the old database changed by the start of the new panel: $changed"
}

# parked_nothing <time before the start of the new panel>: migration 00187 marked every node blind, and no device was parked
parked_nothing() {
  if ! has_column device parked_at; then note "A: parking: skipped, this new release does not park devices"; return 0; fi
  if [ -n "$(python3 - "$WORK/data-old/mistgate.db" <<'PY'
import sqlite3, sys
print("".join(c[1] for c in sqlite3.connect("file:%s?mode=ro" % sys.argv[1], uri=True).execute("pragma table_info(node)") if c[1] == "stats_blind_at"))
PY
)" ]; then note "A: parking: skipped, the old release already parks devices"; return 0; fi
  local unmarked nodes parked
  nodes=$(db "select count(*) from node")
  unmarked=$(db "select count(*) from node where stats_blind_at < cast(? as integer)" "$1")
  if [ "$unmarked" = 0 ] && [ "$nodes" -gt 0 ]; then ok "A: stats_blind_at of all $nodes existing nodes is the time of the upgrade"; else finding "A: $unmarked of $nodes nodes have no stats_blind_at from the upgrade"; fi
  parked=$(db "select count(*) from device where parked_at <> 0")
  if [ "$parked" = 0 ]; then ok "A: no device was parked by the start of the new panel${PARK_DEV:+ (frank has one silent for 40 days and no free place)}"; else finding "A: $parked device(s) parked right after the upgrade"; fi
}

# formats: the devices whose subscription format the panel knows (migration 00188), "id=format" each
formats() { db "select id || '=' || sub_format from device where sub_format <> '' order by id"; }
# formats_kept: a device of the old release gets the format its app fetches, and the next one when the app changes
formats_kept() {
  if ! has_column device sub_format; then note "A: formats: skipped, this new release does not keep the format of a device"; return 0; fi
  local url dev c want ua q
  url=$(jq -r .url "$WORK/cap/post/sublink-alice.json")
  dev=$(db "select id from device where user_id = ? and kind = 'link' and hwid_hash is not null and model = 'lab'" "$ALICE")
  [ -n "$dev" ] || { finding "A: formats: alice has no device of her own from the old release"; return 0; }
  sleep 11 # a fetch repeated within 10 s is answered from memory and leaves nothing on the device: the captures have just made these
  for c in "mihomo-yaml|mihomo/1.19.31|" "singbox|sing-box/1.12.0|?format=sing-box"; do
    IFS='|' read -r want ua q <<<"$c"
    curl -sS -m 30 -k -o /dev/null -A "$ua" -H "X-HWID: lab-hwid-alice" -H "X-Device-OS: Linux" -H "X-Device-Model: lab" "$url$q" || true
    format_is() { [ "$(db "select sub_format from device where id = ?" "$dev")" = "$want" ]; }
    if wait_for 20 "alice's device in $want" format_is; then ok "A: a device of the old release is kept with the format its app took: $want"; else finding "A: alice's app took $want and her device has '$(db "select sub_format from device where id = ?" "$dev")'"; fi
  done
}

# stays_off <label>: what is new since the old release (migrations 00189-00193) has done nothing by itself: no router, command,
# gate or sign-in, no replacement of the panel's SSH key, no new memory of the assistant and none of its old notes carried over
stays_off() {
  local out
  out=$(python3 - "$WORK/data-old/mistgate.db" "$DATA/mistgate.db" <<'PY'
import sqlite3, sys
old, new = (sqlite3.connect("file:%s?mode=ro" % p, uri=True) for p in sys.argv[1:3])
bad, seen = [], []
def has(con, t): return con.execute("select count(*) from sqlite_master where type = 'table' and name = ?", (t,)).fetchone()[0]
for t in ("router", "router_command", "router_gate", "router_login", "assistant_memory_state", "assistant_memory_count", "panel_ssh_key_rotation", "panel_ssh_key_rotation_node"):
    if not has(new, t): bad.append("no table " + t); continue
    if has(old, t): continue
    n = new.execute('select count(*) from "%s"' % t).fetchone()[0]
    seen.append(t)
    if n: bad.append("%s has %d rows" % (t, n))
# every setting of the assistant the old release knows
settings = ", ".join(c[1] for c in old.execute("pragma table_info(assistant_settings)") if c[1] != "updated_at")
for what, q in (("the panel's SSH key", "select fingerprint, public_key from panel_ssh_key"), ("the assistant's settings", "select %s from assistant_settings" % settings),
                ("the assistant's old notes", "select id, admin_id, text_enc from assistant_memory order by id")):
    a, b = old.execute(q).fetchall(), new.execute(q).fetchall()
    if a != b: bad.append(what + " changed")
    elif not a: print("NOTE nothing seeded for " + what)
if any(c[1] == "memory_audience" for c in new.execute("pragma table_info(assistant_settings)")) and new.execute("select count(*) from assistant_settings where memory_audience <> 1").fetchone()[0]:
    bad.append("the new memory is open to everybody")
if any(c[1] == "moved_id" for c in new.execute("pragma table_info(assistant_memory)")) and new.execute("select count(*) from assistant_memory where moved_id <> 0").fetchone()[0]:
    bad.append("old notes were carried over")
if not seen: print("NOTE the old release has the tables of routers, the new memory and the key replacement already: they are not looked at")
print("SEEN %d" % len(seen))
print("BAD " + "; ".join(bad))
PY
) || { finding "$1: stays off: the check itself failed"; return 0; }
  while IFS= read -r l; do note "$1: ${l#NOTE }"; done < <(grep '^NOTE ' <<<"$out" || true)
  if grep -qx 'BAD ' <<<"$out"; then ok "$1: nothing new has started by itself ($(sed -n 's/^SEEN //p' <<<"$out") new tables are empty, the SSH key and the assistant's settings are as before)"
  else finding "$1: something new started by itself: $(sed -n 's/^BAD //p' <<<"$out")"; fi
}

stage_upgrade() {
  step "A. the new panel ($("$BIN/new/mistgate" version | head -1)) on the data directory of the old one"
  rm -rf "$DATA"
  cp -a "$WORK/data-old" "$DATA"
  : >"$WORK/panel-new.log"
  local t0 t1 db_before
  db_before=$(python3 - "$DATA/mistgate.db" <<'PY'
import sqlite3, sys
print(sqlite3.connect("file:%s?mode=ro" % sys.argv[1], uri=True).execute("select max(version_id) from goose_db_version").fetchone()[0])
PY
)
  t0=$(date +%s.%N)
  start_panel new
  t1=$(date +%s.%N)
  data_kept
  ok "the new panel answers $(python3 -c "print(round($t1 - $t0, 1))") s after its start (database at migration $db_before before)"
  grep -iE 'level=(WARN|ERROR)' "$WORK/panel-new.log" | grep -v 'api.github.com\|GitHub' | mask | cut -c1-260 | sed 's/^/    log: /' | head -20 || true
  grep -iE 'migrat' "$WORK/panel-new.log" | cut -c1-200 | head -5 | sed 's/^/    log: /' || true
  # the old session: still good?
  if me=$(api AuthService/Me 2>&1); then ok "the session cookie of the old panel works on the new one"; else
    finding "the session cookie of the old panel is refused by the new panel (everyone has to sign in again): $(mask <<<"$me" | cut -c1-200)"
    login || die "cannot sign in to the new panel with the password and a code"
    ok "sign-in with password + authenticator code works on the new panel"
  fi
  capture_all post "$DATA"
  echo "--- differences between what the old panel showed and what the new one shows"
  compare_caps old post | tee "$WORK/report-A.txt"
  parked_nothing "${t0%.*}"
  stays_off A
  formats_kept
  # the scheduled task of the old panel runs on the new one
  local tid out
  tid=$(api TasksService/ListTasks '{}' | jq -r '.tasks[0].id // empty')
  if [ -n "$tid" ]; then
    out=$(mutate TasksService/RunTaskNow "$(jq -nc --arg t "$tid" '{id:$t}')" 2>&1) || note "A: RunTaskNow was refused: $(mask <<<"$out" | cut -c1-200)"
    task_ran() { api TasksService/ListTaskRuns "$(jq -nc --arg t "$tid" '{taskId:$t}')" | jq -e '[.runs[] | select(.status != "RUN_STATUS_RUNNING")] | length >= 1'; }
    if wait_for 60 "the task run" task_ran; then ok "A: the scheduled task made on the old panel runs on the new one: $(api TasksService/ListTaskRuns "$(jq -nc --arg t "$tid" '{taskId:$t}')" | jq -c '.runs[0] | {status, reason}')"; else finding "A: the scheduled task does not finish a run on the new panel"; fi
  else
    note "A: no scheduled task to run"
  fi
}

# ---------------------------------------------------------------- stage oldnode (D)

# ensure_new_panel: the new panel on the migrated data directory, signed in
ensure_new_panel() {
  if ! alive "$PANEL_PID"; then
    [ -f "$DATA/mistgate.db" ] || cp -a "$WORK/data-old" "$DATA"
    start_panel new
  fi
  api AuthService/Me >/dev/null 2>&1 || login || die "cannot sign in to the new panel"
}

stage_oldnode() {
  step "D. the old agent ($("$BIN/old/mistgate-node" version | head -1)) on the new panel"
  ensure_new_panel
  mkdir -p "$WORK/obs"
  local t0 t1
  node_status_now() { node_status "$NODE_NAME"; }
  ok "before the agent starts the new panel shows de1 as $(node_status_now)"
  t0=$(date +%s.%N)
  start_node old
  wait_for 120 "the old agent ONLINE on the new panel" node_online || { tail -n 20 "$WORK/node-old.log" | cut -c1-240; die "the old agent did not come ONLINE on the new panel"; }
  t1=$(date +%s.%N)
  ok "the old agent is ONLINE $(python3 -c "print(round($t1 - $t0, 1))") s after its start"
  active() { api NodeService/GetNode "{\"nodeId\":\"$DE1\"}" | jq -e '[.inbounds[] | select(.state != "INBOUND_STATE_ACTIVE")] | length == 0'; }
  wait_for 90 "all inbounds of de1 ACTIVE" active || note "not all inbounds are ACTIVE: $(api NodeService/GetNode "{\"nodeId\":\"$DE1\"}" | jq -c '[.inbounds[] | {protocol, state, lastError}]' | cut -c1-300)"
  sleep 20
  api NodeService/GetNode "{\"nodeId\":\"$DE1\"}" | jq -S . >"$WORK/obs/node-de1.json"
  api NodeService/GetNodeRuntime "{\"nodeId\":\"$DE1\"}" | jq -S . >"$WORK/obs/runtime-de1.json"
  local rb ra
  rb=$(jq -c '.nodes[0] | {appliedHash, desiredHash, appliedRevision, desiredRevision}' "$WORK/runtime-before.json")
  ra=$(jq -c '.nodes[0] | {appliedHash, desiredHash, appliedRevision, desiredRevision, inSync}' "$WORK/obs/runtime-de1.json")
  if [ "$(jq -r .desiredHash <<<"$rb")" = "$(jq -r .desiredHash <<<"$ra")" ]; then
    ok "D: what the new panel wants the node to run hashes the same as what the old panel wanted ($(jq -r .desiredHash <<<"$ra")); revision $(jq -r .desiredRevision <<<"$rb") -> $(jq -r .desiredRevision <<<"$ra"), in sync: $(jq -r .inSync <<<"$ra")"
  else
    finding "D: the desired state of the node changed with the panel: before $rb, after $ra"
  fi
  stays_off D # with an old agent connected
  api UpdateService/GetUpdates '{}' | jq -S . >"$WORK/obs/updates.json"
  api HealthService/GetDoctor "{\"nodeId\":\"$DE1\"}" | jq -S . >"$WORK/obs/doctor-de1.json"
  api HealthService/ListAlerts "{\"nodeId\":\"$DE1\"}" | jq -S . >"$WORK/obs/alerts-de1.json"
  api FleetService/ListEvents "{\"nodeId\":\"$DE1\",\"limit\":100}" | jq -S . >"$WORK/obs/events-de1.json"
  api WarpService/GetWarp "{\"nodeId\":\"$DE1\"}" | jq -S . >"$WORK/obs/warp-de1.json"
  api NodeService/GetNodeJournal "{\"nodeId\":\"$DE1\",\"hours\":1}" | jq -S . >"$WORK/obs/journal-de1.json" 2>/dev/null || true
}

# ---------------------------------------------------------------- stage parking (A, a day after the upgrade)

# Right after the upgrade a node has not reported for a day, which alone holds parking back. That day is simulated (stats_gap_at
# and enabled_at of the inbounds written back): what still holds it is stats_blind_at of the migration. An old release that parks
# devices itself has none on a fresh node: a gap of now is written for it. The control takes stats_blind_at away and the device is
# parked, so the check is not empty. The panel looks every minute.
stage_parking() {
  step "A. a simulated day after the upgrade: the silent device of frank and the node's reports"
  ensure_new_panel
  if ! has_column device parked_at; then note "parking: skipped, this new release does not park devices"; return 0; fi
  if [ -z "$PARK_DEV" ]; then finding "A: parking is NOT proven: the seed made no silent device"; return 0; fi
  stop_node
  start_node old
  wait_for 90 "the old agent connected" node_connected || die "the old agent does not connect"
  heard() { [ $(($(date +%s) - $(node_db stats_at))) -le 30 ]; }
  wait_for 90 "a report of the old agent" heard || { finding "A: parking: no statistics from the old agent reach the new panel"; return 0; }
  local blind gap day_ago
  blind=$(node_db stats_blind_at) gap=$(node_db stats_gap_at) day_ago=$(($(date +%s) - 2 * 86400))
  parked() { [ "$(db 'select parked_at <> 0 from device where id = ?' "$PARK_DEV")" = 1 ]; }
  db "update inbound set enabled_at = min(enabled_at, cast(? as integer)) where node_id = ?" "$day_ago" "$DE1"
  [ "$blind" != 0 ] || db "update node set stats_blind_at = ? where id = ?" "$(date +%s)" "$DE1"
  db "update node set stats_gap_at = 0 where id = ?" "$DE1"
  sleep 75
  if parked; then finding "A: a day of reports after the upgrade is enough to park a device that was silent before it"; else ok "A: a day after the upgrade (simulated) the silent device is still not parked"; fi
  db "update node set stats_blind_at = 0 where id = ?" "$DE1"
  if wait_for 90 "the control: the device parked" parked; then ok "A: control: without stats_blind_at the same device is parked"; else finding "A: parking is NOT proven: the control (no stats_blind_at) parked nothing either"; fi
  db "update node set stats_blind_at = ?, stats_gap_at = ? where id = ?" "$blind" "$gap" "$DE1"
  db "update device set parked_at = 0 where id = ?" "$PARK_DEV"
  stop_node
}

# ---------------------------------------------------------------- stage resolver (D)

# What UpdateNode says (internal/panel/fleet/admin_node.go): the switch needs an agent with node-resolver/2, in Russia (the
# country after the request) node-resolver/3 ("agent too old") and the owner's confirmation; switching off is always allowed.
node_row() { node_db "country_code, node_resolver, notes, location"; }
up_node() { api NodeService/UpdateNode "$(jq -nc --arg n "$DE1" --argjson f "$1" '{nodeId:$n} + $f')"; } # <fields as JSON>
prep() { stepup; up_node "$1" >/dev/null || die "UpdateNode $1 failed"; }
takes() { # <label> <fields>
  local out
  stepup
  if out=$(up_node "$2" 2>&1); then ok "$1"; else finding "$1: refused: $(mask <<<"$out" | cut -c1-200)"; fi
}
refuses() { # <label> <message> <fields>: FAILED_PRECONDITION with this message, and the database as before
  local out before
  before=$(node_row)
  stepup
  if out=$(up_node "$3" 2>&1); then finding "$1: accepted"
  elif ! grep -qF '"code":"failed_precondition"' <<<"$out" || ! grep -qF "\"message\":\"$2\"" <<<"$out"; then finding "$1: another answer: $(mask <<<"$out" | cut -c1-200)"
  elif [ "$(node_row)" != "$before" ]; then finding "$1: refused, but the node changed in the database: $before -> $(node_row)"
  else ok "$1: refused (failed_precondition, $2), nothing written"; fi
}
agent_holds() { # <label> <true|false>
  if wait_for 60 "the agent's resolver switch = $2" agent_resolver_is "$2"; then ok "$1"; else finding "$1: the agent's desired state says otherwise"; fi
}

stage_resolver() {
  step "D. the node resolver on a node with the old agent ($OLD_VER), new panel"
  ensure_new_panel
  stop_node
  start_node old
  wait_for 90 "the old agent connected" node_connected || die "the old agent does not connect"
  if ! has_cap node-resolver/2; then note "D: resolver: skipped, the old agent has no node resolver (no node-resolver/2)"; stop_node; return 0; fi
  local cc on notes loc third="" want
  cc=$(node_db country_code) on=$(node_db node_resolver) notes=$(node_db notes) loc=$(node_db location)
  ! has_cap node-resolver/3 || { third=1; note "D: resolver: the old agent lists node-resolver/3, so nothing is refused to it for its age"; }

  if [ -n "$RU_SEEDED" ]; then
    if [ "$cc|$on" = "RU|1" ] && [ "$(node_json "$NODE_NAME" | jq -r '.nodeResolverEnabled // false')" = true ]; then
      ok "D: the resolver the old panel switched on in Russia is still on after the upgrade"
    else
      finding "D: the resolver switched on in Russia by the old panel: the node is now country $cc, switch $on"
    fi
    agent_holds "D: the old agent still holds the switch on" true
    takes "D: notes and location of that node change" '{"notes":"edited with the resolver on","location":"Elsewhere"}'
    takes "D: it moves out of Russia" '{"countryCode":"DE"}'
    # the switch is judged on the settings that came with the new country, not on what the agent had on disk from before
    wait_for 60 "the agent to get the country DE" agent_country_is DE || finding "D: the old agent did not get the new country"
    agent_holds "D: abroad the old agent is still told the switch is on" true
    refuses "D: it does not move back without the confirmation" node_resolver_country_unconfirmed '{"countryCode":"RU"}'
    takes "D: it moves back into Russia, confirmed" '{"countryCode":"RU","nodeResolverCountryConfirmed":true}'
    [ "$(node_db node_resolver)" = 1 ] || finding "D: the resolver went off through these changes"
    wait_for 60 "the agent to get the country RU" agent_country_is RU || finding "D: the old agent did not get the country back"
    agent_holds "D: back in Russia the old agent is still told the switch is on" true
    takes "D: it is switched off in Russia" '{"nodeResolverEnabled":false}'
    agent_holds "D: the old agent is told the switch is off" false
  fi

  prep '{"nodeResolverEnabled":false}'
  prep '{"countryCode":"RU"}'
  [ -n "$third" ] || refuses "D: switching it on in Russia, old agent" "agent too old" '{"nodeResolverEnabled":true,"nodeResolverCountryConfirmed":true,"notes":"must not be written"}'
  prep '{"nodeResolverEnabled":false}'
  prep '{"countryCode":"DE"}'
  [ -n "$third" ] || refuses "D: the same with the country set by the request itself" "agent too old" '{"countryCode":"RU","nodeResolverEnabled":true,"nodeResolverCountryConfirmed":true}'
  prep '{"nodeResolverEnabled":false}'
  prep '{"countryCode":"DE"}'
  takes "D: switching it on outside Russia, old agent" '{"nodeResolverEnabled":true}'
  agent_holds "D: the old agent is told the switch is on" true
  takes "D: switching it off again" '{"nodeResolverEnabled":false}'
  agent_holds "D: the old agent is told it is off" false

  # back as it was. An old agent cannot be switched on in Russia: on outside it first, then the node moves back
  [ "$on" != 1 ] || prep '{"nodeResolverEnabled":true}'
  prep "$(jq -nc --arg c "$cc" --arg n "$notes" --arg l "$loc" '{countryCode:$c, notes:$n, location:$l, nodeResolverCountryConfirmed:true}')"
  want=false
  [ "$on" != 1 ] || want=true
  wait_for 60 "the agent back to the switch it had" agent_resolver_is "$want" || finding "D: the old agent did not get the switch it had back ($want)"
  stop_node
}

# the new build of the agent (by hand: the rollout of the nodeupdate stage may have rolled it back) takes the switch in Russia
resolver_after_update() {
  step "E. the new agent: the node resolver in Russia"
  ensure_new_panel
  stop_node
  mkdir -p "$BIN/upd"
  rm -f "$BIN/upd/mistgate-node.prev"
  cp "$BIN/new/mistgate-node" "$BIN/upd/mistgate-node"
  start_node upd
  local ver
  ver=$("$BIN/new/mistgate-node" version | awk 'NR == 1 {print $2}')
  new_here() { node_connected && [ "$(upd_node | jq -r .version)" = "$ver" ]; }
  wait_for 120 "the new agent ($ver) connected" new_here || { finding "E: the new agent, started by hand, does not connect as $ver"; stop_node; return 0; }
  if ! has_cap node-resolver/3; then note "E: resolver: skipped, the new agent does not list node-resolver/3"; stop_node; return 0; fi
  local cc on
  cc=$(node_db country_code) on=$(node_db node_resolver)
  prep '{"nodeResolverEnabled":false}'
  prep '{"countryCode":"RU"}'
  # off on the agent first: a switch left on its disk from before would pass the check below
  wait_for 60 "the new agent to get the switch off" agent_resolver_is false || finding "E: the new agent did not get the switch off"
  refuses "E: in Russia it still needs the owner's confirmation" node_resolver_country_unconfirmed '{"nodeResolverEnabled":true}'
  takes "E: the new agent ($ver): the resolver is switched on in Russia" '{"nodeResolverEnabled":true,"nodeResolverCountryConfirmed":true}'
  agent_holds "E: the new agent is told the switch is on" true
  prep '{"nodeResolverEnabled":false}'
  prep "$(jq -nc --arg c "$cc" '{countryCode:$c}')"
  [ "$on" != 1 ] || prep '{"nodeResolverEnabled":true,"nodeResolverCountryConfirmed":true}'
  stop_node
}

# ---------------------------------------------------------------- stage rollback (B)

# rollback_try <label> <data dir to copy>: the OLD binary on a copy of an already migrated database
rollback_try() {
  local label=$1 src=$2 d=$WORK/data-$1 t0 t1 v
  rm -rf "$d"
  cp -a "$src" "$d"
  local saved=$DATA had=""
  DATA=$d
  ! has_column device sub_format || had=$(formats)
  : >"$WORK/panel-old-$label.log"
  t0=$(date +%s.%N)
  spawn env MISTGATE_HEALTH_BLIP_WINDOW=3s "$BIN/old/mistgate" serve --data-dir "$DATA" --listen "127.0.0.1:$PUB" \
    --tls-cert "$WORK/pub.crt" --tls-key "$WORK/pub.key" --agent-addr "127.0.0.1:$PUB" >>"$WORK/panel-old-$label.log" 2>&1
  PANEL_PID=$LAST_PID
  if ! wait_for 40 "the old panel on the migrated database" panel_up; then
    finding "$label: the $OLD_VER binary does not start on the migrated database: $(grep -iE 'level=(ERROR|WARN)|panic|error' "$WORK/panel-old-$label.log" | grep -v github | head -3 | mask | cut -c1-300 | tr '\n' ' ')"
    stop_pid "$PANEL_PID"; PANEL_PID=""; DATA=$saved
    return 0
  fi
  t1=$(date +%s.%N)
  ok "$label: the $OLD_VER binary starts on the migrated database ($(python3 -c "print(round($t1 - $t0, 1))") s); schema at migration $(python3 - "$DATA/mistgate.db" <<'PY'
import sqlite3, sys
print(sqlite3.connect("file:%s?mode=ro" % sys.argv[1], uri=True).execute("select max(version_id) from goose_db_version").fetchone()[0])
PY
)"
  grep -iE 'level=(WARN|ERROR)' "$WORK/panel-old-$label.log" | grep -v 'api.github.com\|GitHub\|sub.html' | mask | cut -c1-260 | sed 's/^/    log: /' | head -10 || true
  login || { finding "$label: cannot sign in to the old binary on the migrated database"; stop_pid "$PANEL_PID"; PANEL_PID=""; DATA=$saved; return 0; }
  # what the old binary shows, against what it showed before
  capture_all "rb-$label" "$DATA" 2>"$WORK/cap-rb-$label.err" || note "$label: some captures failed: $(mask <"$WORK/cap-rb-$label.err" | head -3 | tr '\n' ' ' | cut -c1-300)"
  echo "--- $label: the old binary on the migrated database, against what it showed on its own database"
  compare_caps old "rb-$label" >"$WORK/report-B-$label.txt"; grep -v '^      ' "$WORK/report-B-$label.txt" | head -40
  # writes: do the old binary's INSERTs and UPDATEs fit the new schema?
  local fails=""
  w() { local what=$1; shift; "$@" >/dev/null 2>"$WORK/w.err" || fails+=" $what($(mask <"$WORK/w.err" | head -c 120))"; }
  mutate_ok UserService/UpdateUser "$(jq -nc --arg u "$ALICE" '{userId:$u, deviceLimit:6}')"
  w CreateUser mutate UserService/CreateUser "$(jq -nc --arg g "$GRP1" '{name:"zed", groupId:$g}')"
  w CreateGroup mutate GroupService/CreateGroup '{"name":"Rollback group"}'
  w UpdateUser mutate UserService/UpdateUser "$(jq -nc --arg u "$ALICE" '{userId:$u, quotaBytes:64424509440}')"
  w CreateEnrollment mutate NodeService/CreateEnrollment '{"name":"se1","address":"192.0.2.77"}'
  w CreateProfile mutate ProfileService/CreateProfile "$(jq -nc --arg s "$(default_settings hysteria2 | jq -c '.tls_mode = "self_signed" | .port = 18777 | .obfs.password = "$generate"')" '{protocol:"hysteria2", name:"rb-hy2", settingsJson:$s}')"
  w CreateDnsPreset mutate DnsService/CreateDnsPreset '{"name":"rb-resolvers","servers":[{"kind":"DNS_SERVER_KIND_PLAIN","address":"192.0.2.60"}]}'
  w CreateAwgDevice mutate DeviceService/CreateAwgDevice "$(jq -nc --arg u "$ALICE" --arg p "$AWG31" '{userId:$u, profileId:$p, platform:"android", label:"alice-tablet"}')"
  w UpdateSubscriptionSettings mutate SubscriptionService/UpdateSubscriptionSettings "$(api SubscriptionService/GetSubscriptionSettings '{}' | jq -c '{settings: (.settings | .announcement = "after rollback")}')"
  w CreateBackup backup_download "$WORK/backup-rb-$label.age"
  if [ -n "$fails" ]; then finding "$label: writes of the old binary on the migrated database failed:$fails"; else ok "$label: nine writes of the old binary (user, group, node, profile, DNS preset, device, settings, backup) work on the migrated database"; fi
  # the old agent is still told what to do
  start_node old
  wait_for 90 "the old agent ONLINE on the old panel" node_online && ok "$label: the old agent connects to the old binary on the migrated database" || finding "$label: the old agent does not come ONLINE on the old binary"
  local idle_in
  sleep 20
  idle_in=$(api NodeService/GetNode "{\"nodeId\":\"$DE1\"}" | jq -c '[.inbounds[] | select(.state != "INBOUND_STATE_ACTIVE") | {protocol, state, lastError}]') || idle_in="GetNode failed"
  [ "$idle_in" = "[]" ] || note "$label: inbounds of de1 not ACTIVE on the old binary: $(mask <<<"$idle_in" | cut -c1-300)"
  python3 - "$DATA/mistgate.db" <<'PY'
import sqlite3, sys
c = sqlite3.connect("file:%s?mode=ro" % sys.argv[1], uri=True)
print("    integrity_check:", c.execute("pragma integrity_check").fetchone()[0], "; foreign_key_check rows:", len(c.execute("pragma foreign_key_check").fetchall()),
      "; goose max version:", c.execute("select max(version_id) from goose_db_version").fetchone()[0])
PY
  stop_node
  stop_pid "$PANEL_PID"; PANEL_PID=""
  # and forward again: the new panel on what the old binary wrote
  : >"$WORK/panel-new-$label.log"
  spawn env MISTGATE_HEALTH_BLIP_WINDOW=3s "$BIN/new/mistgate" serve --data-dir "$DATA" --listen "127.0.0.1:$PUB"     --tls-cert "$WORK/pub.crt" --tls-key "$WORK/pub.key" --agent-addr "127.0.0.1:$PUB" >>"$WORK/panel-new-$label.log" 2>&1
  PANEL_PID=$LAST_PID
  if wait_for 60 "the new panel again" panel_up && login && api UserService/ListUsers '{}' | jq -e '[.users[].name] | index("zed") != null' >/dev/null; then
    ok "$label: the new panel starts again on the database the old binary wrote to, and shows what the old binary added"
    if has_column device sub_format; then
      if [ -n "$had" ] && [ "$(formats)" = "$had" ]; then ok "$label: every device has the format it had before the old binary ($(wc -l <<<"$had") devices)"
      else finding "$label: the formats of the devices: before the old binary '$(tr '\n' ' ' <<<"$had")', after '$(formats | tr '\n' ' ')'"; fi
    fi
  else
    finding "$label: the new panel does not come back on the database the old binary wrote to"
  fi
  stop_pid "$PANEL_PID"; PANEL_PID=""
  DATA=$saved
}

stage_rollback() {
  step "B. the old binary ($("$BIN/old/mistgate" version | head -1)) on a database the new panel has migrated"
  stop_node
  if alive "$PANEL_PID"; then stop_panel; fi
  [ -f "$DATA/mistgate.db" ] || die "no migrated database to roll back: run the upgrade stage first"
  rm -rf "$WORK/data-migrated"
  cp -a "$DATA" "$WORK/data-migrated"
  rollback_try rb1 "$WORK/data-migrated"
}

# use_new_features: what an owner may do with the new panel before deciding to go back, and what the old agent says to it
use_new_features() {
  ensure_new_panel
  start_node old
  wait_for 90 "the old agent connected to the new panel" node_connected || die "the old agent does not connect to the new panel"
  local tt set out need wg
  tt=$(default_settings trusttunnel | jq -c '.tls_mode = "self_signed" | .port = 18706')
  need=trusttunnel/1
  [ "$(jq -r '.h3 // false' <<<"$tt")" != true ] || need=trusttunnel-h3/1
  TT=$(make_profile trusttunnel lab-tt "$tt") || die "cannot create a TrustTunnel profile on the new panel"
  make_inbound "$TT" "$NL1" || true
  make_inbound "$TT" "$DE1" || die "cannot add a TrustTunnel inbound to a node with an old agent"
  # a TCP port shared by two services: refused for an agent that cannot share it
  V443=$(make_profile vless lab-v443 "$(default_settings vless | jq -c '.port = 443 | .reality.target_kind = "site" | .reality.target = "www.example.com:443" | .reality.server_names = ["www.example.com"] | .reality.short_ids = ["a1b2c3d4"]')") || true
  M443=$(make_profile mtproto lab-m443 "$(default_settings mtproto | jq -c '.port = 443 | .fake_tls = {kind: "site", domain: "www.example.org"}')") || true
  make_inbound "$V443" "$DE1" || true
  if out=$(api ProfileService/CreateInbound "$(jq -nc --arg p "$M443" --arg n "$DE1" '{profileId:$p, nodeId:$n}')" 2>&1); then
    if has_cap tcp-share/1; then ok "D: a second service on TCP 443 is accepted: the old agent lists tcp-share/1"; else finding "D: a second service on TCP 443 was accepted for an agent without tcp-share/1"; fi
  else
    if ! has_cap tcp-share/1; then ok "D: a second service on a TCP port is refused for the old agent: $(grep -o '"message":"[^"]*"' <<<"$out" | cut -c1-80)"
    elif grep -q share_agent_old <<<"$out"; then finding "D: the old agent lists tcp-share/1 and is refused a shared port for its age"
    else note "D: the old agent lists tcp-share/1; a second service on TCP 443 is refused for another reason: $(grep -o '"message":"[^"]*"' <<<"$out" | cut -c1-120)"; fi
  fi
  tt_state() { api NodeService/GetNode "{\"nodeId\":\"$DE1\"}" | jq -r --arg p "$TT" '.inbounds[] | select(.profileId == $p) | "\(.state) \(.lastError // "")"'; }
  tt_active() { [[ "$(tt_state)" == INBOUND_STATE_ACTIVE* ]]; }
  if has_cap "$need"; then
    if wait_for 60 "the TrustTunnel inbound ACTIVE" tt_active; then ok "D: the old agent lists $need and runs the TrustTunnel inbound of the new panel"; else finding "D: the old agent lists $need, but the TrustTunnel inbound is: $(tt_state | cut -c1-200)"; fi
  else
    sleep 20
    out=$(tt_state)
    case $out in
      INBOUND_STATE_FAILED*agent_too_old*) ok "D: a TrustTunnel inbound on the old agent (no $need) is FAILED with a plain reason: $(cut -c1-120 <<<"$out")..." ;;
      *) finding "D: a TrustTunnel inbound on the old agent (no $need) is: $out" ;;
    esac
  fi
  # plain WireGuard: an awg profile of version wg, which a release without it cannot know after a rollback
  wg=$(default_settings awg | jq -c 'del(.subnet4, .subnet6, .obfuscation) | .version = "wg" | .port = 18707')
  if WG=$(make_profile awg lab-wg "$wg" 2>"$WORK/wg.err") && [ -n "$WG" ] && [ "$WG" != null ]; then
    make_inbound "$WG" "$NL1" || true
    make_inbound "$WG" "$DE1" || note "B2: no plain WireGuard inbound on de1"
  else
    WG=""
    note "B2: no plain WireGuard profile: $(mask <"$WORK/wg.err" | cut -c1-200)"
  fi
  mutate_ok GroupService/UpdateGroup "$(jq -nc --arg g "$GRP1" --arg p "$TT" --arg w "$WG" --arg a "$HY2" --arg b "$VLESS" --arg c "$AWG31" --arg d "$MTP" '{groupId:$g, profileIds:{values:([$a,$b,$c,$d,$p,$w]|map(select(length>0)))}}')"
  mutate_ok UserService/UpdateUser "$(jq -nc --arg u "$ALICE" '{userId:$u, deviceLimit:6, apps:{happ:true, amnezia:true, telegram:true, trustTunnel:true}}')"
  set=$(api SubscriptionService/GetSubscriptionSettings '{}' | jq -c --arg g "$GRP1" '.settings
    | .responseHeaders = [{name:"x-lab-name", value:"Lab", formats:[]}]
    | .mihomoTemplates = [{name:"lab", yaml:"proxies: []
proxy-groups: []
rules:
  - MATCH,DIRECT
", groupIds:[$g]}]')
  mutate_ok SubscriptionService/UpdateSubscriptionSettings "$(jq -nc --argjson s "$set" '{settings:$s}')"
  mutate_ok NodeService/UpdateNode "$(jq -nc --arg n "$NL1" '{nodeId:$n, notes:"edited on the new panel"}')"
  stop_node
  ok "new features used on the new panel: TrustTunnel${WG:+ and plain WireGuard} profiles and inbounds in a group, the app switched on for a person, response headers, a Mihomo template"
}

stage_rollback2() {
  step "B2. the same, after the new panel's features were used"
  stop_node
  use_new_features
  stop_panel
  rm -rf "$WORK/data-migrated2"
  cp -a "$DATA" "$WORK/data-migrated2"
  rollback_try rb2 "$WORK/data-migrated2"
}

# ---------------------------------------------------------------- stage router (F)

# rt <name> [options] <command>: the made-up router <name>; what it keeps is in router-<name>.json
rt() { local who=$1; shift; "$FAKEROUTER" --state "$WORK/router-$who.json" "$@"; }
rt_dev() { jq -r .device_id "$WORK/router-$1.json"; }
router_panel() { # <old|new> <data dir>: that panel on that data, signed in
  stop_panel
  DATA=$2
  start_panel "$1"
  api AuthService/Me >/dev/null 2>&1 || login || die "F: cannot sign in to the $1 panel"
}
rt_given() { jq -r '.answer.cmd.act // "nothing"' <<<"$1"; }

stage_router() {
  step "F. a router that is bound to the new panel, the old binary, and the new panel again"
  [ -n "$FAKEROUTER" ] || { note "F: skipped, no --fakerouter"; return 0; }
  stop_node
  stop_panel
  [ -f "$DATA/mistgate.db" ] || die "no migrated database: run the upgrade stage first"
  local saved=$DATA d=$WORK/data-router out codes link late who a b now url addr
  rm -rf "$d" "$d-control" "$d-day"
  cp -a "$DATA" "$d"
  router_panel new "$d"
  mutate_ok ClientApiService/UpdateClientApi '{"enabled":true}'
  link=$(mutate UserService/CreateUser "$(jq -nc --arg g "$GRP1" '{name:"router-home", groupId:$g}')" | jq -r .subscriptionUrl) || die "F: no person for the routers"
  for who in a b; do
    rt "$who" enrol "$link" >/dev/null || die "F: router $who cannot connect by the link"
    out=$(rt "$who" sync) || die "F: sync of router $who"
    jq -e '.status == 200 and .router' <<<"$out" >/dev/null || die "F: the new panel does not say in sync that it talks to routers: $out"
    out=$(rt "$who" hello) || die "F: hello of router $who"
    jq -e '.status == 200' <<<"$out" >/dev/null || die "F: hello of router $who: $out"
    out=$(rt "$who" --times 2 --every 1s poll) || die "F: the first polls of router $who"
    # the first poll after hello has no number yet: it only brings one (stale), the second is taken
    jq -se 'length == 2 and all(.answer != null) and .[0].answer.stale and (.[1].answer.stale | not)' <<<"$out" >/dev/null || die "F: the first polls of router $who: $out"
  done
  a=$(rt_dev a) b=$(rt_dev b)
  mutate_ok RouterService/SendRouterCommand "$(jq -nc --arg d "$a" '{deviceId:$d, act:"subs.refresh"}')"
  stop_panel
  # Two remote sign-ins, written by hand as there is no gate in the lab: a's goes on, b's waits for the router to take it.
  now=$(date +%s)
  db "insert into router_gate (one, node_id, domain, caa_required, set_at, pin_sha256, status_at) values (1, ?, 'gate.example.com', 0, ?, ?, ?)" "$NL1" "$now" "$(printf 'ab%.0s' {1..32})" "$now"
  db "insert into router_command (id, device_id, seq, act, args_json, state, created_at, taken_at, closed_at) values ('rcm_lab_a', ?, 1, 'login.open', '{\"id\":\"lgn_laba\"}', 'done', ?, ?, ?)" "$a" "$now" "$now" "$now"
  db "insert into router_command (id, device_id, act, args_json, created_at) values ('rcm_lab_b', ?, 'login.open', '{\"id\":\"lgn_labb\"}', ?)" "$b" "$now"
  db "insert into router_login (id, device_id, public_key, command_id, addrs_json, state, created_at, asked_at, ready_at) select 'lgn_laba', device_id, public_key, 'rcm_lab_a', '[\"192.0.2.10\"]', 'active', cast(? as integer), cast(? as integer), cast(? as integer) from router where device_id = ?" "$now" "$now" "$now" "$a"
  db "insert into router_login (id, device_id, public_key, command_id, addrs_json, state, created_at, asked_at) select 'lgn_labb', device_id, public_key, 'rcm_lab_b', '[\"192.0.2.10\"]', 'asking', cast(? as integer), cast(? as integer) from router where device_id = ?" "$now" "$now" "$b"
  db "update router set last_seq = 1 where device_id = ?" "$a"
  jq -c '.last = 1' "$WORK/router-a.json" >"$WORK/router-a.tmp" && mv "$WORK/router-a.tmp" "$WORK/router-a.json"

  # the control: without a rollback both are handed out, so that "nothing came" below says something
  cp -a "$d" "$d-control"
  for who in a b; do cp "$WORK/router-$who.json" "$WORK/router-$who-control.json"; done
  router_panel new "$d-control"
  out="$(rt_given "$(rt a-control poll)") $(rt_given "$(rt b-control poll)")"
  if [ "$out" = "subs.refresh login.open" ]; then ok "F: control: without a rollback the router gets the command and the sign-in that wait for it"
  else finding "F: control: without a rollback the routers get '$out' instead of 'subs.refresh login.open'; what is said of them below proves nothing"; fi

  # ---- the old binary: the router that keeps to the contract, and one that does not
  router_panel old "$d"
  out=$(rt a --times 3 --every 5s poll) || die "F: router a does not reach the old panel"
  if jq -se 'length == 1 and .[0].answer != null' <<<"$(head -1 <<<"$out")" >/dev/null; then
    note "F: skipped from here, the $OLD_VER panel talks to routers itself"
    stop_panel; DATA=$saved STEPUP_UNTIL=0; return 0
  fi
  echo "    the answer of the $OLD_VER panel to a poll:"
  jq . <<<"$(head -1 <<<"$out")" | sed 's/^/      /'
  if [ "$(wc -l <<<"$out")" = 1 ] && jq -e '.silent' "$WORK/router-a.json" >/dev/null; then ok "F: the answer of the $OLD_VER panel ($(jq -r '.status' <<<"$out")) has no code of a panel: a router that keeps to the contract asks once and is silent"
  else finding "F: a router that keeps to the contract goes on after the answer of the $OLD_VER panel: $(wc -l <<<"$out") polls"; fi
  out=$(rt a sync) || die "F: sync on the old panel"
  if jq -e '.status == 200 and (.router | not)' <<<"$out" >/dev/null; then ok "F: sync goes on with the same key, and the $OLD_VER panel does not say that it talks to routers"; else finding "F: sync on the $OLD_VER panel: $out"; fi
  # The most a router can send: the shortest pause, every poll by both ways from one address. That is over the 20 misses a minute after
  # which the old panel closes the door to unknown links from this address for 15 minutes. That it is closed does not show from outside
  # (an unknown link gets the same answer before and after): what is checked is what goes on working.
  out=$(rt b --deaf --times 12 --every 5s --ways 2 poll) || die "F: router b does not reach the old panel"
  if jq -se 'length == 24 and (map([.status, .sha256]) | unique | length == 1)' <<<"$out" >/dev/null; then ok "F: 24 polls in a minute from a router that does not stop: the same answer to each"
  else finding "F: the answers to 24 polls in a minute differ: $(jq -c '[.n, .status, .bytes]' <<<"$out" | tr '\n' ' ')"; fi
  local shut=""
  out=$(rt b sync) && jq -e '.status == 200' <<<"$out" >/dev/null || shut+=" sync-of-this-router"
  late=$(mutate UserService/CreateUser "$(jq -nc --arg g "$GRP1" '{name:"router-late", groupId:$g}')" | jq -r .subscriptionUrl) || shut+=" admin-api"
  for url in "$link" "$late"; do
    for addr in 127.0.0.1 127.0.0.2; do # the router's address, another one
      [ "$(curl -s -m 30 -k -4 --interface "$addr" -A curl/8.5.0 -o /dev/null -w '%{http_code}' "$url")" = 200 ] || shut+=" link-from-$addr"
    done
  done
  rt late enrol "$late" >/dev/null || shut+=" connecting-a-device"
  login || shut+=" sign-in-of-the-owner"
  start_node old
  wait_for 90 "the old agent ONLINE beside the polling router" node_online || shut+=" node"
  stop_node
  if [ -z "$shut" ]; then ok "F: after more misses than the $OLD_VER panel allows in a minute the same address and another one are served as before: sync of this router, a known link, a new link, a new device, the owner's sign-in, a node"
  else finding "F: after 24 polls in a minute the $OLD_VER panel does not serve:$shut"; fi

  # ---- the new panel again: a few minutes later, and a day later (the same data with the clocks of the rows moved back)
  stop_panel
  cp -a "$d" "$d-day"
  for who in a b; do cp "$WORK/router-$who.json" "$WORK/router-$who-day.json"; done
  router_panel new "$d"
  back() { # <label> <suffix of the routers>: sync wakes them, the poll goes without a new hello
    local who out
    GIVEN=""
    for who in a b; do
      out=$(rt "$who$2" sync) || die "F: $1: sync of router $who"
      jq -e '.status == 200 and .router' <<<"$out" >/dev/null || { finding "F: $1: sync of router $who: $out"; GIVEN=""; return 0; }
      out=$(rt "$who$2" poll) || die "F: $1: poll of router $who"
      jq -e '.answer != null and (.answer.stale | not)' <<<"$out" >/dev/null || { finding "F: $1: the poll of router $who is not taken: $out"; GIVEN=""; return 0; }
      GIVEN+="$(rt_given "$out") "
    done
    ok "F: $1: the binding is alive: the first sync wakes the routers and the first poll is taken without a new hello"
  }
  back "back after minutes" ""
  case "$GIVEN" in
    "") ;;
    "subs.refresh "*) ok "F: back after minutes: the command that waited before the rollback is handed out: the panel keeps it for 24 hours" ;;
    *) finding "F: back after minutes: the command that waited before the rollback is lost: router a and b got: $GIVEN" ;;
  esac
  # 15 minutes for a sign-in the router has not taken, and only while the node's word of its gate is not older than 5
  [ -z "$GIVEN" ] || note "F: back after minutes: router b, whose sign-in was waiting, got: ${GIVEN#* }"
  out=$(db "select state || ' ' || code from router_login where id = 'lgn_laba'")
  if [ "${out%% *}" = closed ]; then ok "F: back after minutes: a sign-in from before the rollback ends once the router polls and does not have it ($out)"; else finding "F: back after minutes: the sign-in from before the rollback is still '$out'"; fi

  stop_panel
  DATA=$d-day
  db "update router_command set created_at = created_at - 90000, taken_at = max(taken_at - 90000, 0), closed_at = max(closed_at - 90000, 0)"
  db "update router_login set created_at = created_at - 90000, asked_at = max(asked_at - 90000, 0), ready_at = max(ready_at - 90000, 0)"
  db "update router_gate set status_at = status_at - 90000"
  router_panel new "$d-day"
  back "back after a day" "-day"
  case "$GIVEN" in
    *subs.refresh* | *login.open*) finding "F: back after a day: an old command came alive: $GIVEN" ;;
    "") ;;
    *) ok "F: back after a day: no old command is handed out (router a and b got: $GIVEN)" ;;
  esac
  out=$(db "select act || '=' || state from router_command where id = 'rcm_lab_b' or act = 'subs.refresh' order by act" | tr '\n' ' ')
  # the reasons say that the time ended them, not that the made-up routers say nothing of them
  codes=$(db "select code from router_login where id in ('lgn_laba', 'lgn_labb') and closed_at > 0 order by id" | tr '\n' ' ')
  if [ "$codes" = "max_time no_answer " ] && [ "$(db "select count(*) from router_command where closed_at = 0 and act <> 'login.close'")" = 0 ]; then ok "F: back after a day: both sign-ins are over by their time, the commands too ($out)"
  else finding "F: back after a day: the sign-ins ended with: ${codes:-nothing}, commands: $out"; fi
  stop_panel
  DATA=$saved STEPUP_UNTIL=0 # the step-up belonged to the copies
}

# ---------------------------------------------------------------- stage restore (C)

stage_restore() {
  step "C. the backup the old panel made, restored by the new one"
  [ -s "$WORK/backup-old.tar.gz.age" ] || die "no backup file of the old panel: run the seed stage first"
  stop_node
  alive "$PANEL_PID" && stop_panel
  local f=$WORK/backup-old.tar.gz.age pf=$WORK/backup.pass d=$WORK/data-restored out
  (umask 077; printf '%s' "$BACKUP_PASSPHRASE" >"$pf")

  # C1: the command line, as the installer does it on a new server (--restore)
  rm -rf "$d"
  if out=$("$BIN/new/mistgate" backup restore --passphrase-file "$pf" --file "$f" --data-dir "$d" 2>&1); then
    ok "C1: mistgate backup restore (new binary) opened the archive of the old panel: $(tail -n 2 <<<"$out" | tr '\n' ' ' | mask | cut -c1-200)"
  else
    finding "C1: mistgate backup restore of the old panel's archive failed: $(mask <<<"$out" | tail -n 4 | tr '\n' ' ')"
    return 0
  fi
  DATA_SAVE=$DATA
  DATA=$d
  : >"$WORK/panel-new-restored.log"
  spawn env MISTGATE_HEALTH_BLIP_WINDOW=3s "$BIN/new/mistgate" serve --data-dir "$DATA" --listen "127.0.0.1:$PUB" \
    --tls-cert "$WORK/pub.crt" --tls-key "$WORK/pub.key" --agent-addr "127.0.0.1:$PUB" >>"$WORK/panel-new-restored.log" 2>&1
  PANEL_PID=$LAST_PID
  wait_for 60 "the new panel on the restored data" panel_up || { tail -n 8 "$WORK/panel-new-restored.log" | mask; die "the new panel does not start on the restored data"; }
  login || die "C1: cannot sign in to the restored panel with the old password and code"
  ok "C1: the new panel starts on the restored data (schema $(python3 - "$DATA/mistgate.db" <<'PY'
import sqlite3, sys
print(sqlite3.connect("file:%s?mode=ro" % sys.argv[1], uri=True).execute("select max(version_id) from goose_db_version").fetchone()[0])
PY
)); the owner signs in with the old password and authenticator code"
  capture_all restored "$DATA"
  echo "--- C1: the panel restored from the old backup, against the old panel's captures (the alert and the node state came after the backup)"
  compare_caps old restored | grep -v '^      ' | head -40 | tee "$WORK/report-C.txt"
  stays_off C1
  # the node (it enrolled before the backup was made) reconnects to the restored panel
  start_node old
  if wait_for 90 "the old agent ONLINE on the restored panel" node_online; then ok "C1: the old agent reconnects to the restored panel by itself"; else finding "C1: the old agent does not reconnect to the restored panel"; fi
  stop_node

  # C2: in the panel: upload and check (the swap itself needs the systemd helper, which this lab does not have)
  local up id
  stepup
  up=$(curl -sS -m 60 -X POST "$ADMIN/api/backup/upload" -H 'Content-Type: application/octet-stream' -H 'X-Mistgate-Filename: backup-old.tar.gz.age' -H "Cookie: $COOKIE" --data-binary "@$f") || true
  id=$(jq -r '.upload_id // empty' <<<"$up" 2>/dev/null || true)
  if [ -n "$id" ]; then
    if out=$(mutate BackupService/PrepareRestore "$(jq -nc --arg i "$id" --arg p "$BACKUP_PASSPHRASE" '{uploadId:$i, passphrase:$p}')" 2>&1); then
      ok "C2: the panel's own check of the old backup passes: $(jq -c '.summary | {madeByVersion, backupNodes, backupUsers, backupProfiles, currentNodes, currentUsers}' <<<"$out")"
    else
      finding "C2: the panel's check of the old backup fails: $(mask <<<"$out" | cut -c1-300)"
    fi
  else
    finding "C2: the upload of the old backup to the new panel failed: $(mask <<<"$up" | cut -c1-200)"
  fi

  # C3: a backup made after the upgrade, restored by the same version
  local people after
  people=$(api UserService/ListUsers '{}' | jq -c '[.users[] | {id, name}] | sort')
  f=$WORK/backup-new.tar.gz.age d=$WORK/data-restored-new
  backup_download "$f" || { finding "C3: the new panel makes no backup"; stop_panel; DATA=$DATA_SAVE; return 0; }
  stop_panel
  rm -rf "$d"
  if ! out=$("$BIN/new/mistgate" backup restore --passphrase-file "$pf" --file "$f" --data-dir "$d" 2>&1); then
    finding "C3: the backup of the new panel cannot be restored: $(mask <<<"$out" | tail -n 4 | tr '\n' ' ')"
    DATA=$DATA_SAVE
    return 0
  fi
  DATA=$d
  start_panel new
  login || die "C3: cannot sign in to the panel restored from the new backup"
  after=$(api UserService/ListUsers '{}' | jq -c '[.users[] | {id, name}] | sort')
  if [ "$(jq length <<<"$people")" -gt 0 ] && [ "$people" = "$after" ]; then ok "C3: a backup made after the upgrade is restored with the same $(jq length <<<"$people") people"; else finding "C3: the people differ after a restore of the new backup"; fi
  stays_off C3
  stop_panel
  DATA=$DATA_SAVE
}

# ---------------------------------------------------------------- stage volume (A, a database with a lot of history)

# A copy of the old data directory with millions of events and audit rows added in bulk (the one thing here not made through the
# API: the point is the size), then the new panel started on it. The migrations that read whole tables are the cost.
stage_volume() {
  step "A+. the new panel on a database with a lot of history (bulk rows: $VOLUME_EVENTS events, $VOLUME_AUDIT audit rows)"
  local d=$WORK/data-big saved=$DATA t0 t1
  stop_node
  if alive "$PANEL_PID"; then stop_panel; fi
  rm -rf "$d"
  cp -a "$WORK/data-old" "$d"
  python3 - "$d/mistgate.db" "$DE1" "$VOLUME_EVENTS" "$VOLUME_AUDIT" <<'PY'
import random, sqlite3, sys, time
db, node, n_ev, n_au = sys.argv[1], sys.argv[2], int(sys.argv[3]), int(sys.argv[4])
c = sqlite3.connect(db)
c.execute("pragma synchronous=off")
now = int(time.time())
codes = ["engine_started", "state_applied", "profile_added", "warp_state", "node_blip", "agent_started", "bandwidth_measured"]
def ev():
    for i in range(n_ev):
        yield (now - random.randrange(0, 90 * 86400), 1, codes[random.randrange(len(codes))] if i % 50 else "bandwidth_measured", "agent", node, "{}")
def au():
    acts = ["user.update", "user.create", "node.update", "login", "node.bandwidth_measure"]
    for i in range(n_au):
        yield (now - random.randrange(0, 365 * 86400), "adm_lab", acts[random.randrange(len(acts))], "{}" if i % 7 else '{"node_id":"%s"}' % node, "ok")
c.executemany("insert into event (ts, severity, code, source, node_id, params_json) values (?,?,?,?,?,?)", ev())
c.executemany("insert into audit (ts, actor, action, params, result) values (?,?,?,?,?)", au())
c.commit()
c.execute("pragma wal_checkpoint(truncate)")
print("events", c.execute("select count(*) from event").fetchone()[0], "audit", c.execute("select count(*) from audit").fetchone()[0])
PY
  note "volume: database file $(du -m "$d/mistgate.db" | cut -f1) MiB before the migrations"
  DATA=$d
  : >"$WORK/panel-new.log"
  t0=$(date +%s.%N)
  spawn env "MISTGATE_HEALTH_BLIP_WINDOW=3s" "$BIN/new/mistgate" serve --data-dir "$DATA" --listen "127.0.0.1:$PUB" \
    --tls-cert "$WORK/pub.crt" --tls-key "$WORK/pub.key" --agent-addr "127.0.0.1:$PUB" >>"$WORK/panel-new.log" 2>&1
  PANEL_PID=$LAST_PID
  wait_for 600 "the new panel on the big database" panel_up || { tail -n 8 "$WORK/panel-new.log" | mask; die "the new panel does not start on the big database"; }
  t1=$(date +%s.%N)
  ok "volume: the new panel answers $(python3 -c "print(round($t1 - $t0, 1))") s after its start on $(du -m "$DATA/mistgate.db" | cut -f1) MiB of database ($VOLUME_EVENTS events, $VOLUME_AUDIT audit rows)"
  stop_panel
  DATA=$saved
  rm -rf "$d"
}

# ---------------------------------------------------------------- stage nodeupdate (E)

# bundle <dir> <version> <built> <binary...>: a node bundle signed with the lab's release key (not `release sign`: no rebuild check)
sign_bundle() {
  local out=$1 v=$2 b=$3
  shift 3
  "$SIGNBUNDLE" --key "$KEY" --version "$v" --built "$b" --out "$out" "$@" >"$WORK/signbundle.log" 2>&1 || { cat "$WORK/signbundle.log"; die "signing the bundle failed"; }
}
ro_status() { api UpdateService/GetUpdates '{}' | jq -r '.rollout.status // ""'; }
ro_settled() { [ "$(ro_status)" != ROLLOUT_STATUS_RUNNING ]; }
upd_node() { api UpdateService/GetUpdates '{}' | jq -c --arg n "$NODE_NAME" '.nodes[] | select(.name == $n)'; }

stage_nodeupdate() {
  step "E. the old agent updated to the new one by a rollout from the new panel"
  if [ -z "$KEY" ] || [ -z "$SIGNBUNDLE" ]; then note "E: skipped: needs --key and --signbundle"; return 0; fi
  cp "$KEY" "$WORK/release.key"; chmod 600 "$WORK/release.key"; KEY=$WORK/release.key
  cp "$SIGNBUNDLE" "$BIN/signbundle"; chmod +x "$BIN/signbundle"; SIGNBUNDLE=$BIN/signbundle
  ensure_new_panel
  stop_node
  # the agent replaces its own file: a copy, so that the later stages still have the old build
  mkdir -p "$BIN/upd"
  rm -f "$BIN/upd/mistgate-node.prev"
  cp "$BIN/old/mistgate-node" "$BIN/upd/mistgate-node"
  : >"$WORK/node-upd.log"
  start_node upd
  wait_for 90 "the old agent connected" node_connected || die "the old agent does not connect"
  local built ver
  built=$("$BIN/new/mistgate-node" version | awk '/^built/ {print $2}')
  ver=$("$BIN/new/mistgate-node" version | awk 'NR == 1 {print $2}')
  mkdir -p "$WORK/bundle-src"
  cp "$BIN/new/mistgate-node" "$WORK/bundle-src/mistgate-node-linux-amd64"
  # a release also carries the network table: the manifest of the old agent's panel has such a file next to the binaries
  head -c 4096 /dev/urandom >"$WORK/bundle-src/mistgate-asndb-data-any"
  rm -rf "$WORK/bundle-new"
  sign_bundle "$WORK/bundle-new" "$ver" "$built" "$WORK/bundle-src/mistgate-node-linux-amd64" "$WORK/bundle-src/mistgate-asndb-data-any"
  rm -rf "$DATA/dist.new" "$DATA/dist"
  cp -r "$WORK/bundle-new" "$DATA/dist.new" && mv "$DATA/dist.new" "$DATA/dist"
  mutate_ok UpdateService/RescanBundle
  local gu
  gu=$(api UpdateService/GetUpdates '{}')
  echo "    bundle: $(jq -c '.bundle | {status, version, built, files: (.files | length)}' <<<"$gu")"
  echo "    node:   $(upd_node | jq -c '{version, built, state, supportsUpdate, crashGuard}')"
  jq -e '.bundle.status == "BUNDLE_STATUS_TRUSTED"' <<<"$gu" >/dev/null || die "E: the panel does not trust the signed bundle"
  # the rollout, as the owner presses "Update"
  local pin out id i
  for i in $(seq 30); do
    pin=$(api UpdateService/GetUpdates '{}' | jq -c '{expectedVersion: .bundle.version, expectedBuilt: .bundle.built}')
    if out=$(mutate UpdateService/StartRollout "$pin" 2>&1); then id=$(jq -r .rollout.id <<<"$out"); break; fi
    grep -q 'is being installed' <<<"$out" || { finding "E: StartRollout refused: $(mask <<<"$out" | cut -c1-250)"; return 0; }
    sleep 2
  done
  [ -n "${id:-}" ] || { finding "E: StartRollout never accepted"; return 0; }
  say "rollout started"
  # the agent's side: it takes the bundle, replaces itself, starts as the new build and commits
  agent_committed() { grep -q "update committed.*to=$ver" "$WORK/node-upd.log"; }
  if wait_for 180 "the old agent to replace itself and commit" agent_committed; then
    ok "E: the old agent ($OLD_VER) downloaded, verified and installed the signed bundle of $ver, ran it and committed ($(grep -m1 'binary replaced' "$WORK/node-upd.log" | grep -o 'from=[^ ]* to=[^ ]*'))"
  else
    finding "E: the old agent did not commit the update to $ver: $(grep -iE 'update|bundle|refus' "$WORK/node-upd.log" | tail -n 4 | mask | cut -c1-250 | tr '
' ' ')"
    return 0
  fi
  seen_new() { [ "$(upd_node | jq -r .version)" = "$ver" ]; }
  if wait_for 60 "the panel to show the new version of the node" seen_new; then ok "E: the panel shows de1 on $ver"; else note "E: the panel still shows $(upd_node | jq -r .version) for de1 (it may already have rolled the node back)"; fi
  synced() { api NodeService/GetNodeRuntime "{\"nodeId\":\"$DE1\"}" | jq -e '.nodes[0].inSync == true and ([.nodes[0].inbounds[] | select(.liveState != "active")] | length == 0)'; }
  if wait_for 60 "the new agent in sync" synced; then ok "E: the new agent holds the state of the panel (in sync, every inbound active)"; else note "E: the new agent is not in sync / not all inbounds live: $(api NodeService/GetNodeRuntime "{\"nodeId\":\"$DE1\"}" | jq -c '.nodes[0] | {inSync, lastApplyStatus, bad: [.inbounds[] | select(.liveState != "active") | {profileName, liveState}]}' | cut -c1-300)"; fi
  # the panel's gate (a client through every profile out to the internet) cannot pass in a lab with no internet: say what it says
  wait_for 420 "the rollout to settle" ro_settled || note "E: the rollout is still running after 7 minutes"
  gu=$(api UpdateService/GetUpdates '{}')
  note "E: the rollout ended $(jq -r '.rollout.status' <<<"$gu") (the lab has no internet: the gate's probe through the tunnel cannot pass): $(jq -c '.rollout | {pauseKey, steps: [(.steps // [])[] | {state, errorKey}]}' <<<"$gu" | cut -c1-300)"
  echo "    node now: $(upd_node | jq -c '{version, built, state}')"
}

# ---------------------------------------------------------------- stage prefix (A, the default install)

# A panel set up as the installer does by default (the admin under a secret path of the public address, no separate listener):
# its session cookie is __Host-sid in both versions, so the owner stays signed in across the upgrade.
stage_prefix() {
  step "A. the default install (the admin under a secret path of the public address): is the session kept?"
  stop_node
  if alive "$PANEL_PID"; then stop_panel; fi
  local d=$WORK/data-prefix out token url saved_admin=$ADMIN saved_data=$DATA saved_cookie=$COOKIE
  rm -rf "$d"
  DATA=$d
  out=$("$BIN/old/mistgate" setup --data-dir "$DATA" --public-url "$PANEL_URL")
  url=$(sed -n 's|^Admin URL: *\(https\{0,1\}://[^ ]*\)$|\1|p' <<<"$out" | head -1)
  token=$(sed -n 's|^Setup link: .*/setup#\(.*\)$|\1|p' <<<"$out")
  [ -n "$url" ] && [ -n "$token" ] || { finding "A: cannot read the admin URL from setup: $(mask <<<"$out" | head -4 | tr '\n' ' ')"; DATA=$saved_data; return 0; }
  ADMIN=${url%/}
  CURL_INSECURE=1
  : >"$WORK/panel-old-prefix.log"
  spawn env "MISTGATE_HEALTH_BLIP_WINDOW=3s" "$BIN/old/mistgate" serve --data-dir "$DATA" --listen "127.0.0.1:$PUB" \
    --tls-cert "$WORK/pub.crt" --tls-key "$WORK/pub.key" --agent-addr "127.0.0.1:$PUB" >>"$WORK/panel-old-prefix.log" 2>&1
  PANEL_PID=$LAST_PID
  wait_for 60 "the old panel (default install)" panel_up || die "the old panel of the default install does not start"
  local pw begin ceremony
  pw=$(openssl rand -hex 14)
  begin=$(api AuthService/BeginSetup "$(jq -nc --arg t "$token" --arg p "$pw" '{setupToken:$t, displayName:"Owner", method:"SETUP_METHOD_PASSWORD", login:"owner", password:$p}')")
  ceremony=$(jq -r .ceremonyId <<<"$begin")
  local saved_totp=$TOTP_SECRET
  TOTP_SECRET=$(jq -r .totpSecret <<<"$begin")
  curl -sk -m 40 -D "$WORK/setup2.hdr" -o /dev/null -X POST "$ADMIN/api/mistgate.admin.v1.AuthService/FinishSetup" -H 'Content-Type: application/json' \
    -d "$(jq -nc --arg t "$token" --arg c "$ceremony" --arg code "$(fresh_totp)" '{setupToken:$t, ceremonyId:$c, totpCode:$code}')"
  COOKIE=$(session_cookie "$WORK/setup2.hdr")
  api AuthService/Me >/dev/null || die "A: the session of the old panel (default install) does not work"
  local cname=${COOKIE%%=*}
  stop_panel
  : >"$WORK/panel-new-prefix.log"
  spawn env "MISTGATE_HEALTH_BLIP_WINDOW=3s" "$BIN/new/mistgate" serve --data-dir "$DATA" --listen "127.0.0.1:$PUB" \
    --tls-cert "$WORK/pub.crt" --tls-key "$WORK/pub.key" --agent-addr "127.0.0.1:$PUB" >>"$WORK/panel-new-prefix.log" 2>&1
  PANEL_PID=$LAST_PID
  wait_for 60 "the new panel (default install)" panel_up || die "the new panel does not start on the default install"
  if api AuthService/Me >/dev/null 2>&1; then ok "A: default install: the owner's session ($cname) survives the upgrade"; else finding "A: default install: the owner's session ($cname) does not survive the upgrade"; fi
  stop_panel
  ADMIN=$saved_admin DATA=$saved_data COOKIE=$saved_cookie TOTP_SECRET=$saved_totp
  CURL_INSECURE=""
}

# ---------------------------------------------------------------- run

want() { [ -z "$ONLY" ] || [[ ",$ONLY," == *",$1,"* ]]; }
load_state
if want seed; then stage_seed; stage_seed_finish; fi
if want upgrade; then stage_upgrade; fi
if want oldnode; then stage_oldnode; fi
if want parking; then stage_parking; fi
if want resolver; then stage_resolver; fi
if want rollback; then stage_rollback; fi
if want router; then stage_router; fi
if want restore; then stage_restore; fi
if want prefix; then stage_prefix; fi
if want volume; then stage_volume; fi
if want nodeupdate; then stage_nodeupdate; resolver_after_update; fi
if want rollback2; then stage_rollback2; fi
FINISHED=1
