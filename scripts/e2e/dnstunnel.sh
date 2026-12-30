# The DNS tunnel stand (scripts/e2e-wsl.sh --dnstunnel, or alone): a real panel, two real agents that serve the DNS tunnel on port
# 53, a fake public resolver that stands in for 1.1.1.1 and 8.8.8.8 AND for the registrar (the records the owner adds are a file the
# stand rewrites), and a device of the Mistgate app made of the tunnel client the agent's engine is built from (the fork of
# MasterDnsVPN, through scripts/e2e/dnstlab). It checks what the owner does and sees, in order:
#
#   profile   the settings the panel refuses (the panel's own domain, a long domain, a resolver that is not public, a session limit
#             out of range) and the profile it takes
#   deploy    the inbound on each node: ACTIVE, port 53 UDP and TCP on the node's public address only (not the wildcard), the node's
#             key reported, the two records the panel asks for (zone, name server, the node's address)
#   records   every verdict of the check the owner runs, by rewriting the registrar's records: no_ns, no_a, wrong_a, wrong_ns, taken
#             (the zone delegated to the other node's server), has_aaaa, ok with the node reached, not_reached (port 53 of the node
#             dropped), lookup_failed (the public resolvers gone)
#   sync      what the app gets: nothing without dnstunnel=1, a path per node with purpose "whitelist" and the resolvers block with
#             it, nothing while the person's Mistgate app is switched off
#   traffic   through the resolver chain: a page, bytes down and up with their sha256, the exit of each node, a second resolver, two
#             devices at once, a device with a wrong key refused
#   remove    the inbound deleted: port 53 closed on the node, the records gone from the panel
#   stored    the last check is kept: a read without one answers it, and says "unchecked" once the zone, the name server or the
#             node's address is another (last, because another base domain restarts the server of the node)
#
# Usage: bash scripts/e2e/dnstunnel.sh [--only <scenario,...>] [--quick] [--keep]
#
# ISOLATION. Like scripts/e2e/sni443.sh: built outside, then everything runs in a private network and mount namespace
# (`unshare -n -m`) with one bridge and documentation addresses; nothing leaves the run, nothing outlives it.
#
# TOPOLOGY (one L2 segment 203.0.113.0/24 on the bridge "dbr"; every namespace has "eth0" on it):
#
#   pan 203.0.113.2     the panel, https://panel.dt.example.test:8443 (a hosts file in every namespace gives the name)
#   a   203.0.113.10    node a, the DNS tunnel on 53
#   b   203.0.113.11    node b, the DNS tunnel on 53 (the other zone: "taken", and a second exit)
#   res 203.0.113.53    the fake public resolver, also 1.1.1.1, 8.8.8.8, 77.88.8.8 and 77.88.8.1 (the panel's check asks the first
#                       two, the app's default list names the last two); the registrar's records are $WORK/records.json
#   cli 203.0.113.50    the devices
#   net 203.0.113.100   the "internet": 198.51.100.100:80, an HTTP server that tells the caller's address, sends and hashes bytes
set -Eeuo pipefail
SELF=$(readlink -f "$0")
ROOT=${MG_DT_ROOT:-$(cd "$(dirname "$SELF")/../.." && pwd)}
ARGS=("$@")

ONLY="" QUICK="" KEEP=""
while [ $# -gt 0 ]; do
  case $1 in
    --only) ONLY=${2:?--only needs a list}; shift ;;
    --quick) QUICK=1 ;;
    --keep) KEEP=1 ;;
    -h|--help) sed -n '2,/^set -E/p' "$SELF" | sed 's/^# \{0,1\}//' | head -n -1; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
  shift
done

if [ "$(uname -s)" != Linux ] || [ "$(id -u)" != 0 ]; then
  if ! command -v wsl.exe >/dev/null 2>&1; then
    echo "scripts/e2e/dnstunnel.sh needs root on Linux (or WSL on Windows: wsl.exe was not found)" >&2
    exit 2
  fi
  distro=${WSL_DISTRO:-Ubuntu}
  here=$(pwd -W 2>/dev/null || pwd)
  repo=$(MSYS_NO_PATHCONV=1 wsl.exe -d "$distro" -u root wslpath -a "$here" | tr -d '\r')
  MSYS_NO_PATHCONV=1 exec wsl.exe -d "$distro" -u root -- bash "$repo/scripts/e2e/dnstunnel.sh" "${ARGS[@]}"
fi

for tool in go curl jq python3 openssl ip nft mount mountpoint unshare setsid ss sed awk; do
  command -v "$tool" >/dev/null || { echo "missing tool: $tool" >&2; exit 2; }
done

# ---------------------------------------------------------------- outer: build, then re-run in a private namespace

if [ "${MG_DT_INNER:-}" != 1 ]; then
  WORK=$(mktemp -d /tmp/mg-dnst.XXXXXX)
  mkdir -p "$WORK/bin"
  # Every process of the run carries MG_DT_MARK in its environment; the outer script sweeps by it, so nothing outlives the run.
  MARK=mgdt$$.$RANDOM
  CHILD=""
  sweep() { # <signal>
    local d pid
    for d in /proc/[0-9]*; do
      pid=${d#/proc/}
      [ "$pid" != "$$" ] || continue
      [ -r "$d/environ" ] || continue
      if { tr '\0' '\n' <"$d/environ" | grep -qx "MG_DT_MARK=$MARK"; } 2>/dev/null; then kill "-$1" "$pid" 2>/dev/null || true; fi
    done
  }
  outer_end() {
    local rc=$? i
    trap - EXIT INT TERM HUP
    if [ -n "$CHILD" ] && kill -0 "$CHILD" 2>/dev/null; then
      kill -TERM "$CHILD" 2>/dev/null || true
      for ((i = 0; i < 100; i++)); do kill -0 "$CHILD" 2>/dev/null || break; sleep 0.1; done
    fi
    sweep TERM
    sleep 0.5
    sweep KILL
    if [ -z "$KEEP" ]; then case "$WORK" in /tmp/mg-dnst.*) rm -rf -- "$WORK";; esac; else echo "work directory kept: $WORK"; fi
    exit "$rc"
  }
  trap outer_end EXIT
  trap 'exit 143' INT TERM HUP
  export GOTOOLCHAIN=${GOTOOLCHAIN:-auto} CGO_ENABLED=0 GOFLAGS="${GOFLAGS:--buildvcs=false -p=2}"
  cd "$ROOT"
  echo '[dnstunnel] building the panel, the agent and the stand tool'
  go build -o "$WORK/bin/mistgate" ./cmd/mistgate
  go build -o "$WORK/bin/mistgate-node" ./cmd/mistgate-node
  go build -o "$WORK/bin/dnstlab" ./scripts/e2e/dnstlab
  env MG_DT_INNER=1 MG_DT_WORK="$WORK" MG_DT_KEEP="$KEEP" MG_DT_MARK="$MARK" unshare -n -m -- bash "$SELF" "${ARGS[@]}" &
  CHILD=$!
  rc=0
  while kill -0 "$CHILD" 2>/dev/null; do wait "$CHILD" && rc=0 || rc=$?; done
  exit "$rc"
fi

# ---------------------------------------------------------------- inner: everything below runs in the private namespace

WORK=${MG_DT_WORK:?missing work directory}
KEEP=${MG_DT_KEEP:-}
BIN=$WORK/bin
T0=$(date +%s)
PFX=dt$$
PIDS=() RESULTS=() FAILED=0 COOKIE="" TOTP_SECRET="" OWNER_STEP=-1 OWNER_STEPUP_UNTIL=0 STEP=start SCN=stand
PANEL_IP=203.0.113.2 A_IP=203.0.113.10 B_IP=203.0.113.11 RES_IP=203.0.113.53 CLI_IP=203.0.113.50 NET_IP=203.0.113.100
FAR=198.51.100.100
PUBLIC_RESOLVERS=(1.1.1.1 8.8.8.8 77.88.8.8 77.88.8.1)
PANEL_NAME=panel.dt.example.test BASE=t.example.test
ADMIN=http://127.0.0.1:8081 PUBLIC=https://$PANEL_NAME:8443
RECORDS=$WORK/records.json
declare -A NODE_ID=() NODE_NS=() INB=() ZONE=() NSN=()
if [ -n "$QUICK" ]; then DOWN=262144 UP=65536; else DOWN=1048576 UP=262144; fi

say() { printf '[%4ds] %s\n' $(($(date +%s) - T0)) "$*"; }
die() { say "FAIL  $*  (step: $STEP)"; RESULTS+=("FAIL|setup|stand|$*"); exit 1; }
alive() { local state; state=$(ps -o stat= -p "${1:-0}" 2>/dev/null) && [ -n "$state" ] && [ "${state:0:1}" != Z ]; }
stop_pid() {
  local pid=$1 i
  alive "$pid" || { wait "$pid" 2>/dev/null || true; return 0; }
  kill -TERM "$pid" 2>/dev/null || true
  for ((i = 0; i < 50; i++)); do alive "$pid" || break; sleep 0.1; done
  alive "$pid" && kill -KILL "$pid" 2>/dev/null || true
  wait "$pid" 2>/dev/null || true
}

# rec <PASS|FAIL|SKIP|NOTE> <scenario> <cell> <detail>: one row of the final table
rec() {
  RESULTS+=("$1|$2|$3|$4")
  say "$1  $2 / $3: $4"
  [ "$1" != FAIL ] || FAILED=1
}
ok() { rec PASS "$SCN" "$1" "$2"; }
bad() { rec FAIL "$SCN" "$1" "$2"; }
skip() { rec SKIP "$SCN" "$1" "$2"; }
note() { rec NOTE "$SCN" "$1" "$2"; }
# is <cell> <text> <command...>: PASS when the command succeeds, FAIL otherwise
is() {
  local cell=$1 text=$2
  shift 2
  if "$@" >/dev/null 2>&1; then ok "$cell" "$text"; else bad "$cell" "$text"; fi
}

table() {
  local row n=0
  printf '\n%-5s %-10s %-18s %s\n' result scenario cell detail
  printf '%-5s %-10s %-18s %s\n' ----- ---------- ------------------ ------
  for row in "${RESULTS[@]}"; do
    IFS='|' read -r r s c d <<<"$row"
    printf '%-5s %-10s %-18s %s\n' "$r" "$s" "$c" "$d"
    n=$((n + 1))
  done
  printf '\n%d rows: %d PASS, %d FAIL, %d SKIP\n' "$n" \
    "$(printf '%s\n' "${RESULTS[@]}" | grep -c '^PASS|' || true)" "$(printf '%s\n' "${RESULTS[@]}" | grep -c '^FAIL|' || true)" \
    "$(printf '%s\n' "${RESULTS[@]}" | grep -c '^SKIP|' || true)"
}

cleanup() {
  local rc=$? i f
  trap - EXIT INT TERM HUP ERR
  set +e
  for ((i = ${#PIDS[@]} - 1; i >= 0; i--)); do stop_pid "${PIDS[$i]}"; done
  if { [ "$rc" != 0 ] || [ "$FAILED" != 0 ]; } && [ -z "$KEEP" ]; then
    for f in "$WORK"/panel.log "$WORK"/node-*.log "$WORK"/resolver.log; do
      [ -s "$f" ] || continue
      echo "--- tail $(basename "$f")"
      tail -n 12 "$f" | cut -c1-300
    done
  fi
  if [ -n "$KEEP" ]; then say "work directory kept: $WORK"; else case "$WORK" in /tmp/mg-dnst.*) rm -rf -- "$WORK" ;; esac; fi
  table
  say "finished in $(($(date +%s) - T0)) s: $([ "$rc" = 0 ] && [ "$FAILED" = 0 ] && echo ALL-PASS || echo FAILED)"
  [ "$rc" != 0 ] || [ "$FAILED" = 0 ] || rc=1
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP
trap 'say "unexpected error at line $LINENO (step: $STEP)"' ERR

# ---------------------------------------------------------------- namespaces, one bridge, addresses, one hosts file

mount --make-rprivate /run 2>/dev/null || true
mkdir -p /run/netns
mountpoint -q /run/netns || mount -t tmpfs -o mode=755 tmpfs /run/netns
mount --make-rprivate /run/netns
mkdir -p /etc/netns && mount -t tmpfs tmpfs /etc/netns # the hosts files `ip netns exec` puts over /etc/hosts: private, gone with the run
ns() { printf '%s-%s' "$PFX" "$1"; }
nsx() { local n=$1; shift; ip netns exec "$(ns "$n")" "$@"; }
ipa() { local n=$1; shift; ip -n "$(ns "$n")" "$@"; }
ip link add dbr type bridge
ip link set dbr up
attach() { # <name> <addr/len>...: a namespace with eth0 on the bridge and the panel's name in its hosts file
  local n=$1 a
  shift
  ip netns add "$(ns "$n")"
  mkdir -p "/etc/netns/$(ns "$n")"
  printf '127.0.0.1 localhost\n%s %s\n' "$PANEL_IP" "$PANEL_NAME" >"/etc/netns/$(ns "$n")/hosts"
  ipa "$n" link set lo up
  ip link add "v$n" type veth peer name "p$n"
  ip link set "v$n" netns "$(ns "$n")" name eth0
  ip link set "p$n" master dbr up
  ipa "$n" link set eth0 up
  for a in "$@"; do ipa "$n" addr add "$a" dev eth0; done
}
attach pan "$PANEL_IP/24"
attach a "$A_IP/24"
attach b "$B_IP/24"
attach res "$RES_IP/24" "${PUBLIC_RESOLVERS[@]/%//32}"
attach cli "$CLI_IP/24"
attach net "$NET_IP/24" "$FAR/32"
for n in pan cli; do
  for r in "${PUBLIC_RESOLVERS[@]}"; do ipa "$n" route add "$r/32" dev eth0; done
done
for n in a b; do
  ipa "$n" route add "$FAR/32" dev eth0
  ipa "$n" route add default via "$NET_IP"
done

# ---------------------------------------------------------------- processes

spawn_in() { # <ns name> <logfile> <command...>
  local n=$1 log=$2
  shift 2
  ip netns exec "$(ns "$n")" setsid "$@" >>"$log" 2>&1 </dev/null &
  LAST_PID=$!
  PIDS+=("$LAST_PID")
}
wait_for() { # <seconds> <what> <command...>: 0 when it held in time, 1 when not
  local n=$1 what=$2 i
  shift 2
  for ((i = 0; i < n; i++)); do
    if "$@" >/dev/null 2>&1; then return 0; fi
    sleep 1
  done
  say "timeout after ${n} s waiting for: $what"
  return 1
}
need() { # <seconds> <what> <command...>: wait_for, and die when it did not hold
  local n=$1 what=$2
  shift 2
  wait_for "$n" "$what" "$@" || die "timeout waiting for $what"
}
listening_tcp() { [ -n "$(nsx "$1" ss -Hltn "sport = :$2")" ]; } # <ns> <port>
listening_udp() { [ -n "$(nsx "$1" ss -Hlun "sport = :$2")" ]; } # <ns> <port>

# ---------------------------------------------------------------- the internet and the public resolver

RES_PID=""
start_resolver() {
  local listen r
  listen=$(for r in "${PUBLIC_RESOLVERS[@]}"; do printf '%s:53,' "$r"; done)
  spawn_in res "$WORK/resolver.log" "$BIN/dnstlab" resolver -listen "${listen%,}" -records "$RECORDS" -log "$WORK/resolver-queries.log"
  RES_PID=$LAST_PID
  wait_for 10 "the public resolver" listening_udp res 53
}
stop_resolver() { [ -z "$RES_PID" ] || stop_pid "$RES_PID"; RES_PID=""; }
# set_records <TYPE name value>...: what the registrar holds now (nothing when no argument)
set_records() {
  local out='[]'
  while [ $# -ge 3 ]; do
    out=$(jq -c --arg t "$1" --arg n "$2" --arg v "$3" '. + [{type:$t,name:$n,value:$v}]' <<<"$out")
    shift 3
  done
  printf '%s\n' "$out" >"$RECORDS.tmp"
  mv "$RECORDS.tmp" "$RECORDS"
}

# ---------------------------------------------------------------- the panel

api() { # <Service/Method> [JSON]
  local out code body=${2:-}
  [ -n "$body" ] || body='{}'
  out=$(nsx pan curl -skS -m 120 -w $'\n%{http_code}' -X POST "$ADMIN/api/mistgate.admin.v1.$1" \
    -H 'Content-Type: application/json' ${COOKIE:+-H "Cookie: $COOKIE"} -d "$body") || return 1
  code=${out##*$'\n'}
  out=${out%$'\n'*}
  if [ "$code" != 200 ]; then
    echo "api $1 -> HTTP $code: $(jq -c '{code, message, details}' <<<"$out" 2>/dev/null || echo "$out")" >&2
    return 1
  fi
  printf '%s' "$out"
}
api_err() { api "$@" 2>&1 || true; } # the error text of a call that is expected to be refused

totp_code() {
  python3 - "$TOTP_SECRET" <<'PY'
import base64, hashlib, hmac, struct, sys, time
k = base64.b32decode(sys.argv[1].upper() + "=" * ((8 - len(sys.argv[1]) % 8) % 8))
h = hmac.new(k, struct.pack(">Q", int(time.time()) // 30), hashlib.sha1).digest(); o = h[-1] & 15
print("%06d" % ((struct.unpack(">I", h[o:o + 4])[0] & 0x7fffffff) % 1000000))
PY
}
owner_stepup() {
  local now step code result
  now=$(date +%s)
  [ "$now" -lt "$OWNER_STEPUP_UNTIL" ] && return 0
  step=$((now / 30))
  while [ "$step" -le "$OWNER_STEP" ]; do sleep 1; now=$(date +%s); step=$((now / 30)); done
  code=$(totp_code)
  result=$(api AuthService/FinishStepUp "$(jq -nc --arg c "$code" '{totpCode:$c}')")
  OWNER_STEP=$step
  OWNER_STEPUP_UNTIL=$(jq -r '.stepUpUntilUnix // 0' <<<"$result")
}
mutate() { owner_stepup && api "$@"; }

start_panel() {
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 2 -subj /CN=dnst-panel \
    -addext "subjectAltName=DNS:$PANEL_NAME,DNS:localhost,IP:127.0.0.1,IP:$PANEL_IP" -keyout "$WORK/panel.key" -out "$WORK/panel.crt" 2>/dev/null
  local out token begin ceremony login=dt-admin password
  out=$(nsx pan "$BIN/mistgate" setup --data-dir "$WORK/data" --public-url "$PUBLIC" --admin-listen 127.0.0.1:8081)
  token=$(sed -n 's|^Setup link: .*/setup#\(.*\)$|\1|p' <<<"$out")
  [ -n "$token" ] || die "panel setup returned no setup token"
  spawn_in pan "$WORK/panel.log" "$BIN/mistgate" serve --data-dir "$WORK/data" --listen "$PANEL_IP:8443" \
    --admin-listen 127.0.0.1:8081 --tls-cert "$WORK/panel.crt" --tls-key "$WORK/panel.key" --agent-addr "$PANEL_IP:8443"
  need 45 "the panel listener" nsx pan curl -skS -m 3 -o /dev/null "$PUBLIC/"
  password=$(openssl rand -hex 16)
  begin=$(api AuthService/BeginSetup "$(jq -nc --arg t "$token" --arg l "$login" --arg p "$password" \
    '{setupToken:$t,displayName:"DNS tunnel stand",method:"SETUP_METHOD_PASSWORD",login:$l,password:$p}')") || die "BeginSetup failed"
  ceremony=$(jq -r .ceremonyId <<<"$begin")
  TOTP_SECRET=$(jq -r .totpSecret <<<"$begin")
  nsx pan curl -skS -m 30 -D "$WORK/setup.hdr" -o /dev/null -X POST "$ADMIN/api/mistgate.admin.v1.AuthService/FinishSetup" \
    -H 'Content-Type: application/json' -d "$(jq -nc --arg t "$token" --arg c "$ceremony" --arg code "$(totp_code)" \
    '{setupToken:$t,ceremonyId:$c,totpCode:$code}')"
  grep -q '^HTTP/[0-9.]* 200' "$WORK/setup.hdr" || die "first-admin setup failed"
  COOKIE=$(sed -n 's/^[Ss]et-[Cc]ookie: \(\(__Host-\)\{0,1\}sid=[^;]*\).*/\1/p' "$WORK/setup.hdr" | tr -d '\r')
  [ -n "$COOKIE" ] || die "no session cookie"
  OWNER_STEP=$(($(date +%s) / 30))
  OWNER_STEPUP_UNTIL=$(api AuthService/Me | jq -r '.stepUpUntilUnix // 0')
  say "the panel is up in $(ns pan)"
}

# ---------------------------------------------------------------- the nodes

node_cmd() { # <name>: the agent, in its namespace, with its own sysctl.d and journald drop-in on private tmpfs
  local name=$1
  spawn_in "${NODE_NS[$name]}" "$WORK/node-$name.log" bash -c \
    'mkdir -p /etc/systemd/journald.conf.d; mount -t tmpfs tmpfs /etc/sysctl.d; mount -t tmpfs tmpfs /etc/systemd/journald.conf.d; exec "$@"' _ \
    "$BIN/mistgate-node" run --state-dir "$WORK/state/$name"
}
make_node() { # <name> <address> <country>
  local name=$1 address=$2 country=$3 out line
  NODE_NS[$name]=$name
  out=$(api NodeService/CreateEnrollment "$(jq -nc --arg n "dt-$name" --arg a "$address" --arg c "$country" '{name:$n,address:$a,countryCode:$c,sharing:{mode:"NODE_SHARE_MODE_ALL"}}')") \
    || die "CreateEnrollment failed for $name"
  NODE_ID[$name]=$(jq -r .node.id <<<"$out")
  line=$(jq -r .installCommand <<<"$out" | grep -m1 ' enroll ')
  flag() { sed -n "s/.* --$1 \([^ ]*\).*/\1/p" <<<"$line"; }
  mkdir -p "$WORK/state/$name"
  nsx "$name" "$BIN/mistgate-node" enroll --panel "$(flag panel)" --sni "$(flag sni)" \
    --ca-sha256 "$(flag ca-sha256)" --token "$(flag token)" --state-dir "$WORK/state/$name" >"$WORK/enroll-$name.log" 2>&1 \
    || die "enrollment of $name failed: $(tail -n 3 "$WORK/enroll-$name.log")"
  node_cmd "$name"
}
node_online() { api NodeService/ListNodes '{}' | jq -e --arg n "dt-$1" '.nodes[] | select(.name == $n and .status == "NODE_STATUS_ONLINE")' >/dev/null; }
nodes_up() { node_online a && node_online b; }
node_get() { api NodeService/GetNode "$(jq -nc --arg n "${NODE_ID[$1]}" '{nodeId:$n}')"; }
inbound_state() { node_get "$1" | jq -r --arg id "$2" '.inbounds[] | select(.id == $id) | .state'; } # <node> <inbound id>
inbound_active() { [ "$(inbound_state "$1" "$2")" = INBOUND_STATE_ACTIVE ]; }

# ---------------------------------------------------------------- the DNS tunnel: profile, records, devices

make_profile() { # <name> <settings json>: the profile id, or the refusal on stderr
  api ProfileService/CreateProfile "$(jq -nc --arg n "$1" --arg s "$2" '{protocol:"dnstunnel",name:$n,settingsJson:$s}')" | jq -r .profile.id
}
records_of() { # <node> [check]: the answer of GetDnsTunnelRecords
  api ProfileService/GetDnsTunnelRecords "$(jq -nc --arg i "${INB[$1]}" --argjson c "${2:-false}" '{inboundId:$i,check:$c}')"
}
public_reported() { records_of "$1" | jq -e '.publicReported == true' >/dev/null; }
# verdict_is <cell> <want verdict> <jq filter that must hold too> <text>: one check of node a's records
verdict_is() {
  local cell=$1 want=$2 filter=$3 text=$4 out got
  out=$(records_of a true 2>&1) || { bad "$cell" "$text: the check failed: $out"; return 0; }
  got=$(jq -r .verdict <<<"$out")
  if [ "$got" = "$want" ] && jq -e "$filter" <<<"$out" >/dev/null; then
    ok "$cell" "$text: verdict $got, $(jq -c '[.records[] | {type, state} + (if .seen then {seen} else {} end) + (if .takenBy != null and .takenBy != "" then {takenBy} else {} end)]' <<<"$out"), reached $(jq -r .reached <<<"$out")"
  else
    bad "$cell" "$text: want $want, got $got: $(jq -c '{verdict, reached, records}' <<<"$out")"
  fi
}

USER_ID="" USER_URL="" GROUP=""
enrol() { # <hwid>: prints the device key and base, "key base"
  local key out
  key=$(python3 -c 'import base64, os; print(base64.urlsafe_b64encode(os.urandom(32)).decode().rstrip("="))')
  out=$(nsx pan curl -sk -m 20 -X POST "$USER_URL/client/enrol" -H 'Content-Type: application/json' \
    -d "$(jq -nc --arg h "$1" --arg k "$key" '{hwid:$h, platform:"windows", model:"dnstunnel-stand", os_version:"", device_key:$k}')") || return 1
  jq -e '.base | type == "string"' <<<"$out" >/dev/null || { echo "enrol: $out" >&2; return 1; }
  printf '%s %s' "$key" "$(jq -r .base <<<"$out")"
}
sync_to() { # <"key base"> <caps header value> <file>: the sync answer of that device
  local key base
  read -r key base <<<"$1"
  nsx pan curl -sk -m 20 -H "Authorization: Bearer $key" -H "X-Mistgate-Caps: $2" "$base/sync" >"$3"
}
DT_CAPS='v=1; dnstunnel=1'
dt_paths() { jq -c '[.servers[]? | .id as $s | .paths[] | select(.protocol == "dnstunnel") | . + {server: $s}]' "$1"; }
server_of_zone() { dt_paths "$1" | jq -r --arg z "$2" '[.[] | select(.settings.domain == $z) | .server][0] // empty'; }
client() { # <sync file> <args...>: a device in the clients' namespace
  local f=$1
  shift
  nsx cli timeout 180 "$BIN/dnstlab" client -sync "$f" -system 1.1.1.1:53 "$@"
}

# ================================================================ the stand comes up

STEP=stand
set_records
start_resolver || die "the public resolver did not start: $(tail -n 3 "$WORK/resolver.log")"
spawn_in net "$WORK/far.log" "$BIN/dnstlab" serve -listen "$FAR:80"
need 10 "the internet's HTTP server" listening_tcp net 80
say "bringing up the panel"
start_panel
make_node a "$A_IP" DE
make_node b "$B_IP" NL
need 120 "two online node agents" nodes_up
say "agents online: a b ($(($(date +%s) - T0)) s)"

# ================================================================ scenarios

PROFILE=""
scn_profile() {
  local out
  out=$(make_profile dt-panel "$(jq -nc --arg d "dt.example.test" '{base_domain:$d}')" 2>&1 || true)
  if grep -q panel_domain <<<"$out"; then ok own-domain "a base domain that holds the panel's own name ($PANEL_NAME) is refused: panel_domain"; else bad own-domain "the panel's own domain was not refused with panel_domain: $out"; fi
  out=$(make_profile dt-long "$(jq -nc --arg d "$(printf 'a%.0s' {1..60}).$(printf 'b%.0s' {1..61}).example.test" '{base_domain:$d}')" 2>&1 || true)
  if grep -q base_domain <<<"$out"; then ok long-domain "a base domain over 134 characters is refused"; else bad long-domain "a 135-character base domain was not refused: $out"; fi
  out=$(make_profile dt-res "$(jq -nc --arg d "$BASE" '{base_domain:$d,client_resolvers:["10.0.0.1"]}')" 2>&1 || true)
  if grep -q client_resolvers <<<"$out"; then ok resolver-private "a private resolver for the app is refused"; else bad resolver-private "client_resolvers [10.0.0.1] was not refused: $out"; fi
  out=$(make_profile dt-ses "$(jq -nc --arg d "$BASE" '{base_domain:$d,max_sessions:256}')" 2>&1 || true)
  if grep -q max_sessions <<<"$out"; then ok sessions-range "max_sessions 256 is refused"; else bad sessions-range "max_sessions 256 was not refused: $out"; fi
  PROFILE=$(make_profile dt "$(jq -nc --arg d "$BASE" '{base_domain:$d,client_resolvers:["system","8.8.8.8"]}')") || die "the DNS tunnel profile was refused"
  [ -n "$PROFILE" ] && [ "$PROFILE" != null ] || die "the DNS tunnel profile was not created"
  ok created "the profile with base domain $BASE and the resolvers system, 8.8.8.8"
}

scn_deploy() {
  [ -n "$PROFILE" ] || scn_profile
  local n out
  for n in a b; do
    out=$(api ProfileService/CreateInbound "$(jq -nc --arg p "$PROFILE" --arg n "${NODE_ID[$n]}" '{profileId:$p,nodeId:$n}')") || die "the inbound on $n was refused"
    INB[$n]=$(jq -r .inbound.id <<<"$out")
  done
  for n in a b; do
    if wait_for 90 "the inbound of $n ACTIVE" inbound_active "$n" "${INB[$n]}"; then ok "active-$n" "the inbound on $n is ACTIVE"; else bad "active-$n" "the inbound on $n: $(node_get "$n" | jq -c '.inbounds[] | {state, lastError}')"; fi
  done
  local want_ip
  for n in a b; do
    want_ip=$([ "$n" = a ] && echo "$A_IP" || echo "$B_IP")
    out="$(nsx "$n" ss -Hlun 'sport = :53' | awk '{print $4}' | sort -u | tr '\n' ' ')|$(nsx "$n" ss -Hltn 'sport = :53' | awk '{print $4}' | sort -u | tr '\n' ' ')"
    if [ "$out" = "$want_ip:53 |$want_ip:53 " ]; then ok "port53-$n" "UDP and TCP 53 on $want_ip only, not the wildcard"; else bad "port53-$n" "the sockets on 53 (UDP|TCP): $out"; fi
    if wait_for 60 "the key of $n" public_reported "$n"; then ok "key-$n" "the node reported its key"; else bad "key-$n" "the node did not report its key"; fi
    out=$(records_of "$n")
    ZONE[$n]=$(jq -r .zone <<<"$out") NSN[$n]=$(jq -r .nsName <<<"$out")
    if [[ ${ZONE[$n]} =~ ^[a-z0-9]{6}\.t\.example\.test$ ]] && [ "${NSN[$n]}" = "ns-${ZONE[$n]}" ] \
      && jq -e --arg z "${ZONE[$n]}" --arg s "${NSN[$n]}" --arg ip "$want_ip" \
        '.verdict == "unchecked" and [.records[] | [.type, .name, .value, .state]] == [["NS", $z, $s, "unchecked"], ["A", $s, $ip, "unchecked"]]' <<<"$out" >/dev/null; then
      ok "records-$n" "NS ${ZONE[$n]} -> ${NSN[$n]}, A ${NSN[$n]} -> $want_ip"
    else
      bad "records-$n" "the records to add: $(jq -c '{zone, nsName, verdict, records}' <<<"$out")"
    fi
  done
  [ "${ZONE[a]}" != "${ZONE[b]}" ] && ok zones-differ "each server has its own zone" || bad zones-differ "both servers got the zone ${ZONE[a]}"
}

ready_records() { # the registrar holds the right records of both nodes
  set_records NS "${ZONE[a]}" "${NSN[a]}" A "${NSN[a]}" "$A_IP" NS "${ZONE[b]}" "${NSN[b]}" A "${NSN[b]}" "$B_IP"
}

scn_records() {
  [ -n "${ZONE[a]:-}" ] || scn_deploy
  set_records
  verdict_is no-ns no_ns '[.records[].state] == ["missing", "missing"]' "nothing at the registrar"
  set_records NS "${ZONE[a]}" "${NSN[a]}"
  verdict_is no-a no_a '[.records[].state] == ["found", "missing"]' "the NS record only"
  set_records NS "${ZONE[a]}" "${NSN[a]}" A "${NSN[a]}" 203.0.113.99
  verdict_is wrong-a wrong_a '.records[1].state == "other_value" and .records[1].seen == ["203.0.113.99"]' "the A record with another address"
  set_records NS "${ZONE[a]}" ns.other.example.test A ns.other.example.test "$A_IP" A "${NSN[a]}" "$A_IP"
  verdict_is wrong-ns wrong_ns '.records[0].state == "other_value" and .records[0].seen == ["ns.other.example.test"]' "the zone delegated to another name"
  set_records NS "${ZONE[a]}" "${NSN[b]}" A "${NSN[b]}" "$B_IP" A "${NSN[a]}" "$A_IP"
  verdict_is taken taken '.records[0].state == "taken" and .records[0].takenBy == "dt-b"' "the zone delegated to node b's server"
  set_records NS "${ZONE[a]}" "${NSN[a]}" A "${NSN[a]}" "$A_IP" AAAA "${NSN[a]}" 2001:db8::10
  verdict_is has-aaaa has_aaaa '[.records[].state] == ["found", "found"]' "the right records and an AAAA record of the name server"
  ready_records
  verdict_is ok ok '.reached == "yes" and [.records[].state] == ["found", "found"] and .checkedUnix > 0' "the right records"
  nsx a nft -f - <<'NFT'
table inet dtblock {
  chain in { type filter hook input priority -10; udp dport 53 drop; tcp dport 53 drop; }
}
NFT
  verdict_is not-reached not_reached '.reached == "no" and [.records[].state] == ["found", "found"]' "the right records, port 53 of the node dropped"
  nsx a nft delete table inet dtblock
  stop_resolver
  verdict_is lookup-failed lookup_failed 'true' "the public resolvers do not answer"
  start_resolver || die "the public resolver did not come back"
  verdict_is ok-again ok '.reached == "yes"' "the resolvers back"
}

DEV1="" DEV2=""
setup_people() {
  [ -z "$USER_ID" ] || return 0
  GROUP=$(api GroupService/CreateGroup "$(jq -nc --arg p "$PROFILE" '{name:"dt-group",profileIds:[$p]}')" | jq -r .group.id)
  [ -n "$GROUP" ] && [ "$GROUP" != null ] || die "the group was not created"
  local out
  out=$(api UserService/CreateUser "$(jq -nc --arg g "$GROUP" '{name:"dt-alice",groupId:$g,apps:{happ:true,amnezia:false,telegram:false,mistgate:true}}')") || die "CreateUser failed"
  USER_ID=$(jq -r .user.id <<<"$out") USER_URL=$(jq -r .subscriptionUrl <<<"$out")
  mutate ClientApiService/UpdateClientApi '{"enabled":true}' >/dev/null || die "the client API did not switch on"
  DEV1=$(enrol stand-hwid-1) || die "device 1 did not enrol"
  DEV2=$(enrol stand-hwid-2) || die "device 2 did not enrol"
}

two_paths() { sync_to "$DEV1" "$DT_CAPS" "$WORK/sync-1.json" && [ "$(dt_paths "$WORK/sync-1.json" | jq length)" = 2 ]; }
scn_sync() {
  [ -n "${ZONE[a]:-}" ] || scn_deploy
  ready_records
  setup_people
  sync_to "$DEV1" 'v=1' "$WORK/sync-old.json"
  if [ "$(dt_paths "$WORK/sync-old.json" | jq length)" = 0 ] && jq -e '.dns_tunnel == null' "$WORK/sync-old.json" >/dev/null; then
    ok old-app "an app without dnstunnel=1 gets no DNS tunnel path and no resolvers block"
  else
    bad old-app "an app without dnstunnel=1: $(dt_paths "$WORK/sync-old.json") $(jq -c .dns_tunnel "$WORK/sync-old.json")"
  fi
  if wait_for 30 "two DNS tunnel paths in the sync" two_paths; then
    ok paths "a path for each node"
  else
    bad paths "the DNS tunnel paths of the sync: $(dt_paths "$WORK/sync-1.json")"
  fi
  if dt_paths "$WORK/sync-1.json" | jq -e --arg a "${ZONE[a]}" --arg b "${ZONE[b]}" \
    '([.[].settings.domain] | sort) == ([$a, $b] | sort) and all(.[]; .purpose == "whitelist" and .via == "direct" and .settings.v == 1 and .settings.udp == false and (.settings.key | test("^[0-9a-f]{16}\\.[A-Za-z0-9_-]{43}$")) and (.settings.server_public_key | length) == 43)' >/dev/null; then
    ok path-shape "purpose whitelist, v 1, the zone as domain, a per-device key, the node's key, udp false"
  else
    bad path-shape "$(dt_paths "$WORK/sync-1.json" | jq -c '[.[] | {purpose, via, v: .settings.v, domain: .settings.domain, udp: .settings.udp}]')"
  fi
  if jq -e '.dns_tunnel.ttl == 86400 and [.dns_tunnel.resolvers[].addr] == ["system", "8.8.8.8:53"]' "$WORK/sync-1.json" >/dev/null; then
    ok resolvers "the resolvers block: system, 8.8.8.8, kept a day"
  else
    bad resolvers "the resolvers block: $(jq -c .dns_tunnel "$WORK/sync-1.json")"
  fi
  sync_to "$DEV2" "$DT_CAPS" "$WORK/sync-2.json"
  local k1 k2
  k1=$(dt_paths "$WORK/sync-1.json" | jq -r '.[0].settings.key | split(".")[0]')
  k2=$(dt_paths "$WORK/sync-2.json" | jq -r '.[0].settings.key | split(".")[0]')
  [ -n "$k2" ] && [ "$k1" != "$k2" ] && ok per-device "each device has its own key" || bad per-device "two devices share the key id $k1"
  mutate UserService/UpdateUser "$(jq -nc --arg u "$USER_ID" '{userId:$u,apps:{happ:true,amnezia:false,telegram:false,mistgate:false}}')" >/dev/null || die "switching the Mistgate app off failed"
  sync_to "$DEV1" "$DT_CAPS" "$WORK/sync-off.json"
  if [ "$(dt_paths "$WORK/sync-off.json" | jq length)" = 0 ]; then ok app-off "the Mistgate app switched off: no DNS tunnel path ($(jq -c '{status, reason}' "$WORK/sync-off.json"))"; else bad app-off "the app switched off still gets $(dt_paths "$WORK/sync-off.json" | jq length) paths"; fi
  mutate UserService/UpdateUser "$(jq -nc --arg u "$USER_ID" '{userId:$u,apps:{happ:true,amnezia:false,telegram:false,mistgate:true}}')" >/dev/null || die "switching the Mistgate app on failed"
  if wait_for 30 "the paths back" two_paths; then ok app-on "switched on again: the same device gets its paths back"; else bad app-on "switched on again: no paths"; fi
}

scn_traffic() {
  [ -n "$DEV1" ] || scn_sync
  ready_records
  sync_to "$DEV1" "$DT_CAPS" "$WORK/sync-1.json"
  sync_to "$DEV2" "$DT_CAPS" "$WORK/sync-2.json"
  local sa sb out t
  sa=$(server_of_zone "$WORK/sync-1.json" "${ZONE[a]}") sb=$(server_of_zone "$WORK/sync-1.json" "${ZONE[b]}")
  [ -n "$sa" ] && [ -n "$sb" ] || { bad servers "the sync has no server for the zones"; return 0; }
  t=$(date +%s)
  out=$(client "$WORK/sync-1.json" -server-id "$sa" -url "http://$FAR/whoami" 2>"$WORK/client-whoami-a.err" || true)
  if [ "$out" = "dnstlab whoami $A_IP" ]; then ok page-a "a page through the resolver chain and node a ($(($(date +%s) - t)) s with the session)"; else bad page-a "got '$out': $(tail -n 3 "$WORK/client-whoami-a.err")"; fi
  out=$(client "$WORK/sync-1.json" -server-id "$sb" -url "http://$FAR/whoami" 2>"$WORK/client-whoami-b.err" || true)
  [ "$out" = "dnstlab whoami $B_IP" ] && ok page-b "the same device through node b: the exit is b" || bad page-b "got '$out': $(tail -n 3 "$WORK/client-whoami-b.err")"
  out=$(client "$WORK/sync-1.json" -server-id "$sa" -url "http://$FAR" -down "$DOWN" 2>"$WORK/client-down.err" || true)
  jq -e .ok <<<"$out" >/dev/null 2>&1 && ok down "$DOWN bytes down, sha256 equal, $(jq -r .kbit_s <<<"$out") kbit/s" || bad down "$out $(tail -n 3 "$WORK/client-down.err")"
  out=$(client "$WORK/sync-1.json" -server-id "$sa" -url "http://$FAR" -up "$UP" 2>"$WORK/client-up.err" || true)
  jq -e .ok <<<"$out" >/dev/null 2>&1 && ok up "$UP bytes up, sha256 equal, $(jq -r .kbit_s <<<"$out") kbit/s" || bad up "$out $(tail -n 3 "$WORK/client-up.err")"
  out=$(client "$WORK/sync-1.json" -server-id "$sa" -resolver 8.8.8.8:53 -url "http://$FAR/whoami" 2>"$WORK/client-8888.err" || true)
  [ "$out" = "dnstlab whoami $A_IP" ] && ok resolver-2 "through the second public resolver alone" || bad resolver-2 "got '$out': $(tail -n 3 "$WORK/client-8888.err")"
  local p1 p2 o1 o2
  client "$WORK/sync-1.json" -server-id "$sa" -url "http://$FAR" -down 131072 >"$WORK/par-1.out" 2>"$WORK/par-1.err" &
  p1=$!
  client "$WORK/sync-2.json" -server-id "$(server_of_zone "$WORK/sync-2.json" "${ZONE[a]}")" -url "http://$FAR" -down 131072 >"$WORK/par-2.out" 2>"$WORK/par-2.err" &
  p2=$!
  wait "$p1" || true
  wait "$p2" || true
  o1=$(cat "$WORK/par-1.out") o2=$(cat "$WORK/par-2.out")
  if jq -e .ok <<<"$o1" >/dev/null 2>&1 && jq -e .ok <<<"$o2" >/dev/null 2>&1; then ok two-devices "two devices at once through node a"; else bad two-devices "device 1: $o1; device 2: $o2"; fi
  jq --arg s "$sa" '(.servers[] | select(.id == $s) | .paths[] | select(.protocol == "dnstunnel") | .settings.key) |= (split(".")[0] + "." + ("A" * 43))' \
    "$WORK/sync-1.json" >"$WORK/sync-bad.json"
  if nsx cli timeout 60 "$BIN/dnstlab" client -sync "$WORK/sync-bad.json" -system 1.1.1.1:53 -server-id "$sa" -url "http://$FAR/whoami" -timeout 40s >"$WORK/bad.out" 2>&1; then
    bad wrong-key "a device with a wrong key got through: $(head -c 200 "$WORK/bad.out")"
  else
    ok wrong-key "a device with a wrong key gets nothing"
  fi
  note resolver-log "$(wc -l <"$WORK/resolver-queries.log") queries through the public resolver, $(grep -c 'fwd ' "$WORK/resolver-queries.log" || true) of them forwarded to a node"
}

scn_remove() {
  [ -n "${INB[b]:-}" ] || scn_deploy
  api ProfileService/DeleteInbound "$(jq -nc --arg i "${INB[b]}" '{inboundId:$i}')" >/dev/null || { bad delete "DeleteInbound failed"; return 0; }
  closed() { ! listening_udp b 53 && ! listening_tcp b 53; }
  if wait_for 60 "port 53 of b closed" closed; then ok closed "the inbound deleted: port 53 closed on b"; else bad closed "port 53 still open on b"; fi
  local out
  out=$(api_err ProfileService/GetDnsTunnelRecords "$(jq -nc --arg i "${INB[b]}" '{inboundId:$i}')")
  grep -q not_found <<<"$out" && ok records-gone "the records of the deleted inbound: not_found" || bad records-gone "$out"
  listening_udp a 53 && ok a-stays "node a still serves its zone" || bad a-stays "port 53 of a closed too"
}

# The last check of an inbound is kept (inbound.dns_check_json, #165): a read without a check answers it while the zone, the name
# server and the node's address are the ones that were checked, and says "unchecked" when one of them is another.
# stored_edit <key> <value>: writes one field of node a's kept check in the panel's database
stored_edit() {
  python3 - "$WORK/data/mistgate.db" "${INB[a]}" "$@" <<'PY'
import json, sqlite3, sys
db, inbound, key, value = sys.argv[1:]
c = sqlite3.connect(db, timeout=10, isolation_level=None)
c.execute("BEGIN IMMEDIATE")  # the panel writes here too
kept = json.loads(c.execute("SELECT dns_check_json FROM inbound WHERE id = ?", (inbound,)).fetchone()[0])
assert key in kept
kept[key] = value
c.execute("UPDATE inbound SET dns_check_json = ? WHERE id = ?", (json.dumps(kept), inbound))
c.execute("COMMIT")
PY
}
# kept_is <cell> <the last check> <text>: a read without a check answers that check
kept_is() {
  local out got want fields='{zone, nsName, verdict, reached, checkedUnix, records}'
  out=$(records_of a)
  got=$(jq -cS "$fields" <<<"$out") want=$(jq -cS "$fields" <<<"$2")
  if [ -n "$got" ] && [ "$got" = "$want" ]; then ok "$1" "$3"; else bad "$1" "$3: got $(jq -c '{zone, verdict, reached, checkedUnix, records}' <<<"$out")"; fi
}
# dropped_is <cell> <jq filter that must hold too> <text>: a read without a check knows nothing
dropped_is() {
  local out
  out=$(records_of a)
  if [ -n "$out" ] && jq -e '.verdict == "unchecked" and .reached == "unchecked" and ((.checkedUnix // 0) | tonumber) == 0 and [.records[].state] == ["unchecked", "unchecked"]' <<<"$out" >/dev/null \
    && jq -e "$2" <<<"$out" >/dev/null; then ok "$1" "$3"; else bad "$1" "$3: got $(jq -c '{zone, verdict, reached, checkedUnix, records}' <<<"$out")"; fi
}
set_base() { # <base domain>
  local cur
  cur=$(api ProfileService/GetProfile "$(jq -nc --arg p "$PROFILE" '{profileId:$p}')") || return 1
  mutate ProfileService/UpdateProfile "$(jq -nc --arg p "$PROFILE" --argjson v "$(jq .profile.version <<<"$cur")" --arg s "$(jq -r .settingsJson <<<"$cur" | jq -c --arg d "$1" '.base_domain = $d')" \
    '{profileId:$p,settingsJson:$s,expectedVersion:$v}')" >/dev/null
}
set_address() { mutate NodeService/UpdateNode "$(jq -nc --arg n "${NODE_ID[a]}" --arg a "$1" '{nodeId:$n,address:$a}')" >/dev/null; } # <address of node a>
serves() { records_of a true | jq -e --arg z "$1" '.zone == $z and .verdict == "ok" and .reached == "yes"' >/dev/null; } # <zone>: node a answers in it
scn_stored() {
  [ -n "${ZONE[a]:-}" ] || scn_deploy
  local last key zone
  set_records NS "${ZONE[a]}" "${NSN[a]}" A "${NSN[a]}" "$A_IP"
  if ! wait_for 60 "node a in its zone" serves "${ZONE[a]}"; then bad stored-ready "node a does not answer in its zone"; return 0; fi
  # the check to keep must differ from the one before it, or a check that is no longer written would look kept
  set_records NS "${ZONE[a]}" "${NSN[a]}"
  last=$(records_of a true) || { bad stored "the check of node a's records failed"; return 0; }
  jq -e '.verdict == "no_a"' <<<"$last" >/dev/null || { bad stored "the A record taken away: want no_a, got $(jq -r .verdict <<<"$last")"; return 0; }
  kept_is stored "$last" "the last check is kept: a read without one answers it"
  # the panel's own calls change the zone and the name server together, so each of the two is also changed alone, in the kept check
  for key in zone ns_name; do
    records_of a true >/dev/null || { bad "stored-$key" "the check of node a's records failed"; return 0; }
    stored_edit "$key" other.example.test || { bad "stored-$key" "the kept check of node a is not in the database"; return 0; }
    dropped_is "stored-$key" true "the kept check is of another $key: unchecked"
  done
  # another base domain, there and back: node a must follow, and a check of the one zone is never told for the other
  last=$(records_of a true) || { bad stored-domain "the check of node a's records failed"; return 0; }
  kept_is stored-again "$last" "a new check takes the place of the changed one"
  set_base u.example.test || { bad stored-domain "the base domain did not change"; return 0; }
  dropped_is stored-domain '.zone | endswith(".u.example.test")' "another base domain: unchecked, the records of the new zone"
  zone=${ZONE[a]%%.*}.u.example.test
  set_records NS "$zone" "ns-$zone" A "ns-$zone" "$A_IP" NS "${ZONE[a]}" "${NSN[a]}" A "${NSN[a]}" "$A_IP"
  if wait_for 60 "node a in the new zone" serves "$zone"; then ok stored-moved "node a answers in the new zone"; else bad stored-moved "node a does not answer in $zone"; fi
  set_base "$BASE" || { bad stored-return "the base domain did not change back"; return 0; }
  dropped_is stored-return ".zone == \"${ZONE[a]}\"" "the first domain again: the check of the other zone is not told"
  if wait_for 60 "node a back in its zone" serves "${ZONE[a]}"; then ok stored-back "node a answers in its first zone again"; else bad stored-back "node a does not answer in ${ZONE[a]}"; return 0; fi
  set_address 203.0.113.12 || { bad stored-address "the address of node a did not change"; return 0; }
  dropped_is stored-address '.records[1].value == "203.0.113.12"' "another address of the node: unchecked, the A record has the new one"
  set_address "$A_IP" || bad stored-address-back "the address of node a did not change back"
}

SCENARIOS=(profile deploy records sync traffic remove stored)
run_scn() {
  local n=$1 t
  if [ -n "$ONLY" ] && ! grep -qw "$n" <<<"${ONLY//,/ }"; then return 0; fi
  STEP=$n SCN=$n
  t=$(date +%s)
  say "=== scenario $n"
  "scn_$n" || bad "$n" "the scenario function returned an error"
  say "=== $n took $(($(date +%s) - t)) s"
}
for s in "${SCENARIOS[@]}"; do run_scn "$s"; done
