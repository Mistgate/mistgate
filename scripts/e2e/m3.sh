# Tunnel steps of scripts/e2e-wsl.sh (AmneziaWG, WARP, Mihomo, an old node). Sourced by it, never run alone: it uses the
# helpers, variables and the isolation of the main script (private network namespace, $WORK, $BIN, api, mutate,
# say, pass, die, wait_for, spawn, stop_pid, free_port, SECRETS ...).
#
# TOPOLOGY. Everything runs inside the private namespace of the run. Clients and the fake internet are anonymous
# child namespaces made with `unshare -n` (nothing to name, nothing to leave behind: they vanish with their
# last process), each joined to the run's namespace by a veth pair out of 198.18.0.0/15 with the run's side on .1:
#
#   inet  198.18.51.0/30   the "internet": whoami at 203.0.113.77 (a documentation address) and, with --warp, a
#                          kernel WireGuard peer that plays Cloudflare WARP (answers /cdn-cgi/trace with warp=on)
#   cli1, cli2 ...         198.18.50.0/30 ...: a real amneziawg-go client or mihomo
#
# The panel gives every config the node's address (127.0.0.1 here), so the clients replace the host by their
# veth gateway. All interface names start with mg3, so a stray one is easy to spot; the node's own mgawg*/mgwarp
# links and tables live in the run's namespace and go with it (step 10 checks that retire removed them first).

M3_CACHE=${MG3_TEST_CACHE:-$HOME/.cache/mistgate-tests}
WHOAMI=203.0.113.77
DIRECT_SRC=198.18.51.1 # what the fake internet sees of traffic that leaves the node directly
WARP_SRC=172.16.0.2    # ... of traffic that leaves through WARP (the address of the imported account)
NS_SEQ=0

# ---------------------------------------------------------------- namespaces

# mk_ns <name> <198.18.x base, e.g. 198.18.50>: a namespace joined to this one by a veth. Sets <name>_PID (any
# process in it, for nsenter), <name>_GW (this side, what the namespace dials) and <name>_IP.
mk_ns() {
  local name=$1 base=$2 pid
  NS_SEQ=$((NS_SEQ + 1))
  spawn unshare -n sleep 100000
  pid=$LAST_PID
  # until unshare has run, the pid is still in this namespace (and nsenter into it works): what follows would set up
  # this namespace, and a client started later would find a bare one (lo down: "network is unreachable")
  wait_for 5 "namespace $name" own_netns "$pid" || die "the namespace $name did not start"
  ip link add "mg3v$NS_SEQ" type veth peer name "mg3w$NS_SEQ"
  ip link set "mg3w$NS_SEQ" netns "$pid"
  ip addr add "$base.1/30" dev "mg3v$NS_SEQ"
  ip link set "mg3v$NS_SEQ" up
  nsenter -t "$pid" -n -- ip link set lo up
  nsenter -t "$pid" -n -- ip addr add "$base.2/30" dev "mg3w$NS_SEQ"
  nsenter -t "$pid" -n -- ip link set "mg3w$NS_SEQ" up
  printf -v "${name}_PID" %s "$pid"
  printf -v "${name}_GW" %s "$base.1"
  printf -v "${name}_IP" %s "$base.2"
}
cns() { local pid=$1; shift; nsenter -t "$pid" -n -- "$@"; } # run a command in a namespace made by mk_ns
own_netns() { local n; n=$(readlink "/proc/$1/ns/net") && [ "$n" != "$(readlink /proc/$$/ns/net)" ]; }

# ---------------------------------------------------------------- the fake internet

write_whoami() {
  cat >"$WORK/whoami.py" <<'PY'
# A web server for the fake internet. Answers with the address it saw the request come from, so a test can tell
# which way the traffic left the node. /bytes/N sends N zero bytes, /cdn-cgi/trace and /generate_204 answer the
# WARP health probes of the node (warp=on only for the WARP account's address). Every request is logged:
# "<unix time> <source> <path>".
import http.server, socketserver, sys, time

host, port, log = sys.argv[1], int(sys.argv[2]), sys.argv[3]
WARP = "172.16.0.2"

class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.0"
    def log_message(self, *a): pass
    def do_GET(self):
        src = self.client_address[0]
        with open(log, "a") as f:
            f.write("%.3f %s %s\n" % (time.time(), src, self.path))
        p = self.path.split("?")[0]
        if p.startswith("/bytes/"):
            n = int(p.split("/")[2])
            self.send_response(200); self.send_header("Content-Length", str(n)); self.end_headers()
            chunk = b"\0" * 65536
            try:
                while n > 0:
                    k = min(n, len(chunk)); self.wfile.write(chunk[:k]); n -= k
            except OSError:
                pass
            return
        if p == "/generate_204":
            self.send_response(204); self.end_headers(); return
        if p == "/cdn-cgi/trace":
            body = ("fl=lab\nip=%s\ncolo=TST\nwarp=%s\n" % (src, "on" if src == WARP else "off")).encode()
        else:
            body = (src + "\n").encode()
        self.send_response(200); self.send_header("Content-Length", str(len(body))); self.end_headers()
        self.wfile.write(body)

class S(socketserver.ThreadingMixIn, http.server.HTTPServer):
    daemon_threads = True
    allow_reuse_address = True
    # socketserver's default backlog is 5: with dozens of parallel requests through a tunnel the rest wait for a SYN retry
    # (1, 3, 7, 15 s), which looks like a hang after a successful CONNECT
    request_queue_size = 512

S((host, port), H).serve_forever()
PY
}

m3_lab() {
  step "tunnels.0 lab: the fake internet (whoami at $WHOAMI) behind a veth, clients get namespaces of their own"
  mk_ns inet 198.18.51
  cns "$inet_PID" ip addr add "$WHOAMI/32" dev lo
  ip route add "$WHOAMI/32" via "$inet_IP" # the direct way to it, for traffic that does not go into WARP
  write_whoami
  : >"$WORK/whoami.log"
  spawn nsenter -t "$inet_PID" -n -- python3 "$WORK/whoami.py" "$WHOAMI" 80 "$WORK/whoami.log" >>"$WORK/whoami.out.log" 2>&1
  WHOAMI_PID=$LAST_PID
  local src
  wait_for 10 "whoami" curl -s -m 2 "http://$WHOAMI/lab-check" || die "the fake internet does not answer"
  src=$(curl -s -m 5 "http://$WHOAMI/lab-check" | tr -d '\n')
  [ "$src" = "$DIRECT_SRC" ] || die "whoami saw $src from the run's namespace, expected $DIRECT_SRC"
  pass "fake internet up: $WHOAMI answers through $inet_IP and sees this namespace as $DIRECT_SRC"
}

# who_from <ns pid> <tag>: the address whoami saw for a request made from a namespace ("" = no answer)
who_from() { cns "$1" curl -s -m 10 "http://$WHOAMI/$2" 2>/dev/null | tr -d '\n' || true; }
# who_from_retry: the same, asked again for a few seconds while there is no answer (the first request through a fresh tunnel can be lost)
who_from_retry() { local i out=; for i in 1 2 3 4 5; do out=$(who_from "$1" "$2"); [ -n "$out" ] && break; sleep 1; done; printf '%s' "$out"; }
who_socks() { curl -s -m 15 --socks5-hostname "127.0.0.1:$1" "http://$WHOAMI/$2" 2>/dev/null | tr -d '\n' || true; }
# log_srcs <path prefix>: the distinct sources whoami logged for paths that start with it
log_srcs() { awk -v p="/$1" 'index($3, p) == 1 {print $2}' "$WORK/whoami.log" | sort -u | tr '\n' ' '; }

# ---------------------------------------------------------------- AWG helpers

# awg_go <3.1|2.0>: path of the amneziawg-go client of that generation, built from source once and cached by its version
# (the same cache and versions as internal/node/awg/awgtest, which the node tests use): 3.1 is the version in go.mod, the
# node's own; 2.0 is the last of its line.
awg_go() {
  local f=$1 dir mod ver
  case $f in
    3.1) mod=github.com/amnezia-vpn/amneziawg-go/v3
      ver=$(sed -n 's|^[[:space:]]*github.com/amnezia-vpn/amneziawg-go/v3 \(v[^ ]*\).*|\1|p' "$REPO/go.mod" | head -1) ;;
    2.0) mod=github.com/amnezia-vpn/amneziawg-go ver=v0.2.17 ;;
    *) die "awg_go: unknown generation $f" ;;
  esac
  [ -n "$ver" ] || die "no amneziawg-go version in go.mod"
  dir=$M3_CACHE/awgc-$ver
  if [ ! -x "$dir/amneziawg-go" ]; then
    mkdir -p "$dir"
    (cd "$WORK" && GOBIN=$dir GOFLAGS=-mod=mod GOTOOLCHAIN=auto go install "$mod@$ver") >"$WORK/build-awgc-$f.log" 2>&1 \
      || { tail -n 5 "$WORK/build-awgc-$f.log"; die "building amneziawg-go $ver failed"; }
  fi
  echo "$dir/amneziawg-go"
}

m3_build() {
  if [ -n "$M3_AWG$M3_WARP$M3_MIHOMO" ]; then
    go build -trimpath -o "$BIN/awgclient" ./scripts/e2e/awgclient
    say "amneziawg-go clients:"
    awg_go 3.1 # not in $(...) and not to /dev/null: a build that fails has to say so and end the run
    awg_go 2.0
  fi
  if [ -n "$M3_VLESS" ]; then
    go build -trimpath -o "$BIN/tlsdest" ./scripts/e2e/tlsdest
    go build -trimpath -o "$BIN/cdnfront" ./scripts/e2e/cdnfront
    XRAY=$(xray_bin)
    say "xray client $(basename "$XRAY") and the REALITY target scripts/e2e/tlsdest ($M3_CACHE)"
  fi
  if [ -n "$M3_JSON" ]; then
    singbox_bin 1.12.25 >/dev/null || { tail -n 5 "$WORK/build-singbox-1.12.25.log" 2>/dev/null; die "building sing-box 1.12.25 failed"; }
    if singbox_bin 1.14.4 >/dev/null; then SB_VERSIONS="1.12.25 1.14.4"; else
      tail -n 3 "$WORK/build-singbox-1.14.4.log" 2>/dev/null
      note "sing-box 1.14.4 could not be built: the profiles are run with 1.12.25 only"
      SB_VERSIONS="1.12.25"
    fi
    say "sing-box clients: $SB_VERSIONS ($M3_CACHE)"
  fi
}

# awg_settings <port> [jq filter over the settings]: the default settings of an awg profile (own free networks,
# the panel picks the first free slot when subnet4/6 are absent)
awg_settings() {
  api ProfileService/ListProtocols '{}' | jq -c --argjson p "$1" ".protocols[] | select(.id == \"awg\") | .defaultSettingsJson | fromjson
    | del(.subnet4, .subnet6) | .port = \$p | ${2:-.}"
}

# make_profile <protocol> <name> <settings json>: prints the profile id
make_profile() {
  api ProfileService/CreateProfile "$(jq -nc --arg p "$1" --arg n "$2" --arg s "$3" '{protocol:$p, name:$n, settingsJson:$s}')" | jq -r .profile.id
}
make_inbound() { api ProfileService/CreateInbound "{\"profileId\":\"$1\",\"nodeId\":\"$NODE_ID\"}" >/dev/null; }
make_group() { api GroupService/CreateGroup "$(jq -nc --arg n "$1" --argjson p "$2" '{name:$n, profileIds:$p}')" | jq -r .group.id; }
# mutate_to <variable> <Service/Method> [json]: mutate in THIS shell (inside $(...) the step-up bookkeeping of the call would be
# lost and the next call would reuse a one-time code), with stdout and stderr in the variable; returns mutate's status
mutate_to() {
  local __v=$1 rc=0
  shift
  mutate "$@" >"$WORK/mutate.out" 2>&1 || rc=$?
  printf -v "$__v" %s "$(<"$WORK/mutate.out")"
  return "$rc"
}
inbounds_active_all() { api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -e 'all(.inbounds[]; .state == "INBOUND_STATE_ACTIVE")'; }
inbound_of() { api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -c --arg p "$1" '.inbounds[] | select(.profileId == $p)'; }

# new_user <name> <group id>: sets U_ID, U_URL, U_TOKEN, U_PW (the page password, a secret)
new_user() {
  local out
  out=$(api UserService/CreateUser "{\"name\":\"$1\",\"groupId\":\"$2\"}")
  U_ID=$(jq -r .user.id <<<"$out") U_URL=$(jq -r .subscriptionUrl <<<"$out") U_PW=$(jq -r '.pagePassword // ""' <<<"$out")
  U_TOKEN=${U_URL##*/}
  SECRETS+=("$U_TOKEN")
  [ -z "$U_PW" ] || SECRETS+=("$U_PW")
}
user_of() { api UserService/GetUser "{\"userId\":\"$1\"}"; }
used_of() { user_of "$1" | jq -r '(.user.usedBytes // 0) | tonumber'; }

# add_device <user id> <profile id> <label>: sets D_ID and writes $WORK/dev-<label>.conf (0600) and dev-<label>.vpn; the
# keys of the config join SECRETS
add_device() {
  local out f=$WORK/dev-$3
  out=$(api DeviceService/CreateAwgDevice "$(jq -nc --arg u "$1" --arg p "$2" --arg l "$3" '{userId:$u, profileId:$p, platform:"linux", label:$l}')") || return 1
  save_device "$out" "$f"
}
# save_device <response json> <path prefix>: the first config of a device response goes to <prefix>.conf and .vpn
save_device() {
  D_ID=$(jq -r .device.id <<<"$1")
  (umask 077; jq -r '.configs[0].conf' <<<"$1" >"$2.conf"; jq -r '.configs[0].vpnKey' <<<"$1" >"$2.vpn")
  [ -s "$2.conf" ] && [ "$(head -1 "$2.conf")" = "[Interface]" ] || return 1
  local k
  while read -r k; do SECRETS+=("$k"); done < <(sed -n 's/^\(PrivateKey\|PresharedKey\|HeaderProtectionKey\) = //p' "$2.conf")
}
conf_get() { sed -n "s/^$2 = //p" "$1" | head -1; } # <conf> <key>

# start_awg_client <name> <ns var> <conf> <3.1|2.0> <endpoint host:port>: LAST_PID, 0 once the client is up
start_awg_client() {
  local name=$1 nsvar=$2 conf=$3 flavor=$4 ep=$5 i pid log=$WORK/client-awg-$1.log
  pid=${nsvar}_PID
  : >"$log"
  spawn nsenter -t "${!pid}" -n -- "$BIN/awgclient" -conf "$conf" -bin "$(awg_go "$flavor")" -iface "mg3c$NS_SEQ$name" -endpoint "$ep" -flavor "$flavor" >>"$log" 2>&1
  for ((i = 0; i < 100; i++)); do
    grep -q '^ready ' "$log" && { AWG_SOCK=$(awk '/^ready /{print $3}' "$log"); return 0; }
    alive "$LAST_PID" || return 1
    sleep 0.1
  done
  return 1
}
# hs_of <uapi socket>: the client's last handshake (unix seconds, 0 = none)
hs_of() {
  python3 - "$1" <<'PY'
import socket, sys
s = socket.socket(socket.AF_UNIX); s.settimeout(5); s.connect(sys.argv[1]); s.sendall(b"get=1\n\n")
buf = b""
while not buf.endswith(b"\n\n"):
    d = s.recv(65536)
    if not d:
        break
    buf += d
hs = 0
for l in buf.decode().split("\n"):
    if l.startswith("last_handshake_time_sec="):
        hs = int(l.split("=")[1])
print(hs)
PY
}
# gw_of <profile id>: the node's address inside the tunnel (the first host of the profile's IPv4 network)
gw_of() {
  api ProfileService/GetProfile "{\"profileId\":\"$1\"}" | jq -r .settingsJson | jq -r .subnet4 \
    | python3 -c 'import ipaddress, sys; print(ipaddress.ip_network(sys.stdin.read().strip())[1])'
}
ping_ok() { cns "$1" ping -c1 -W1 "$2" >/dev/null 2>&1; } # <ns pid> <addr>
# decode_vpn <vpn:// key>: what Qt's qUncompress and a JSON parser make of it, as the AmneziaVPN import does:
# prints "<client_priv_key> <server_pub_key> <port>" of the first container's last_config
decode_vpn() {
  python3 - "$1" <<'PY'
import base64, json, struct, sys, zlib
k = sys.argv[1].strip()
assert k.startswith("vpn://"), "no vpn:// prefix"
k = k[6:]
raw = base64.urlsafe_b64decode(k + "=" * (-len(k) % 4))
n = struct.unpack(">I", raw[:4])[0]            # qCompress: big-endian length, then a zlib stream
data = zlib.decompress(raw[4:])
assert n == len(data), "qCompress length %d != %d" % (n, len(data))
j = json.loads(data)
assert j["format_version"] == 1 if "format_version" in j else True
c = j["containers"][0]
assert c["container"] in ("amnezia-awg", "amnezia-awg2"), c["container"]
assert j["defaultContainer"] == c["container"]
lc = json.loads(c["awg"]["last_config"])         # a JSON document inside a string, as Amnezia stores it
assert isinstance(c["awg"]["port"], str) and isinstance(lc["port"], int)
print(lc["client_priv_key"], lc["server_pub_key"], lc["port"])
PY
}

# ================================================================ AWG
m3_awg() {
  step "tunnels.1 AWG: profiles 3.1 and 2.0, an inbound each, a user, devices, real amneziawg-go clients"
  mk_ns cli1 198.18.50
  mk_ns cli2 198.18.52
  AWG31_PORT=$(free_port udp) AWG20_PORT=$(free_port udp)
  AWG31=$(make_profile awg e2e-awg31 "$(awg_settings "$AWG31_PORT")")
  local o20
  local p20
  p20=$(api AwgService/ListMimicryPresets '{}' | jq -r '[.presets[] | select(.versions | index("2.0"))][0].id')
  [ -n "$p20" ] && [ "$p20" != null ] || die "no mimicry preset offers AWG 2.0"
  o20=$(api AwgService/GenerateObfuscation "{\"version\":\"2.0\",\"preset\":\"$p20\",\"mtu\":1280}" | jq -r .obfuscationJson)
  AWG20=$(make_profile awg e2e-awg20 "$(awg_settings "$AWG20_PORT" ".version = \"2.0\" | .obfuscation = ($o20)")")
  [ -n "$AWG31" ] && [ -n "$AWG20" ] || die "CreateProfile(awg) returned no id"
  local want=$(($(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq '.inbounds | length') + 2))
  make_inbound "$AWG31"
  make_inbound "$AWG20"
  wait_for 90 "both awg inbounds ACTIVE" inbounds_active "$want" \
    || die "awg inbounds did not become ACTIVE: $(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -c '.inbounds[] | select(.protocol == "awg") | {port, state, lastError}')"
  # what the agent did on the host, in this namespace
  [ "$(ip -o link show | grep -c ' mgawg')" -ge 2 ] || die "no mgawg* links after two awg inbounds: $(ip -o link show | awk -F': ' '{print $2}' | tr '\n' ' ')"
  ss -Hlun "sport = :$AWG31_PORT" | grep -q . || die "nothing listens on UDP $AWG31_PORT"
  ss -Hlun "sport = :$AWG20_PORT" | grep -q . || die "nothing listens on UDP $AWG20_PORT"
  nft list table inet mistgate_awg >"$WORK/nft-awg.out" 2>&1 || die "the agent installed no nft table mistgate_awg"
  grep -q masquerade "$WORK/nft-awg.out" || die "mistgate_awg has no masquerade"
  awg_up() { inbound_of "$AWG31" | jq -e '.awg.ifaceUp == true and (.awg.backend | length) > 0'; }
  wait_for 90 "AwgHealth of the 3.1 inbound at the panel" awg_up || die "the panel got no AwgHealth: $(inbound_of "$AWG31")"
  pass "3.1 on UDP $AWG31_PORT and 2.0 on UDP $AWG20_PORT ACTIVE: mgawg links, listeners, nft mistgate_awg; AwgHealth '$(inbound_of "$AWG31" | jq -r '.awg.backend')' reached the panel"

  # ---- a user with a device on each profile
  AWG_GROUP=$(make_group e2e-awg "[\"$AWG31\",\"$AWG20\"]")
  new_user carol "$AWG_GROUP"
  CAROL=$U_ID CAROL_URL=$U_URL CAROL_PW=$U_PW
  add_device "$CAROL" "$AWG31" dev31 || die "CreateAwgDevice(3.1) failed"
  DEV31=$D_ID
  add_device "$CAROL" "$AWG20" dev20 || die "CreateAwgDevice(2.0) failed"
  DEV20=$D_ID
  grep -q "^Endpoint = 127.0.0.1:$AWG31_PORT$" "$WORK/dev-dev31.conf" || die "the 3.1 config has an unexpected Endpoint: $(conf_get "$WORK/dev-dev31.conf" Endpoint)"
  grep -q '^HeaderProtectionKey = ' "$WORK/dev-dev31.conf" || die "the 3.1 config has no HeaderProtectionKey"
  ! grep -q '^\(HeaderProtectionKey\|RandomTrailers\|DisableCookies\|ContentPaddingAddition\) ' "$WORK/dev-dev20.conf" || die "the 2.0 config carries 3.x keys"
  local vp
  vp=$(decode_vpn "$(cat "$WORK/dev-dev31.vpn")") || die "the vpn:// key of the 3.1 device does not decode as Qt qCompress + JSON"
  [ "${vp%% *}" = "$(conf_get "$WORK/dev-dev31.conf" PrivateKey)" ] || die "vpn:// and .conf carry different client keys"
  decode_vpn "$(cat "$WORK/dev-dev20.vpn")" >/dev/null || die "the vpn:// key of the 2.0 device does not decode"
  user_of "$CAROL" | jq -e --arg a "$AWG31" --arg b "$AWG20" '[.devices[] | .awgProfileId] | (index($a) != null and index($b) != null)' >/dev/null \
    || die "GetUser does not list both AWG devices: $(user_of "$CAROL" | jq -c '[.devices[] | {id, awgProfileId}]')"
  pass "carol: two devices (3.1, 2.0); .conf has the node endpoint and the right key set per generation; vpn:// = zlib+JSON with the same client key, port string in awg and number in last_config"

  # ---- real clients through the node
  GW31=$(gw_of "$AWG31") GW20=$(gw_of "$AWG20")
  T_HS=$(date +%s) # before the start: the client handshakes at once (keepalive), possibly before start_awg_client returns
  start_awg_client c31 cli1 "$WORK/dev-dev31.conf" 3.1 "$cli1_GW:$AWG31_PORT" || { tail -n 8 "$WORK/client-awg-c31.log" | redact; die "the 3.1 client did not start"; }
  C31=$LAST_PID C31_SOCK=$AWG_SOCK
  wait_for 40 "a ping to the node through the 3.1 tunnel" ping_ok "$cli1_PID" "$GW31" || { tail -n 8 "$WORK/client-awg-c31.log" | redact; die "no handshake: the 3.1 client cannot ping $GW31"; }
  [ "$(hs_of "$C31_SOCK")" -ge "$T_HS" ] || die "the client counts no fresh handshake"
  SRC=$(who_from_retry "$cli1_PID" awg31)
  [ "$SRC" = "$DIRECT_SRC" ] || die "3.1: the fake internet saw '$SRC', expected the node's $DIRECT_SRC (masquerade)"
  pass "3.1 client: handshake in $(($(date +%s) - T_HS)) s, ping to $GW31 through the tunnel, the fake internet sees the node ($SRC)"
  start_awg_client c20 cli2 "$WORK/dev-dev20.conf" 2.0 "$cli2_GW:$AWG20_PORT" || { tail -n 8 "$WORK/client-awg-c20.log" | redact; die "the 2.0 client did not start"; }
  C20=$LAST_PID
  wait_for 40 "a ping through the 2.0 tunnel" ping_ok "$cli2_PID" "$GW20" || { tail -n 8 "$WORK/client-awg-c20.log" | redact; die "no handshake: the 2.0 client (v0.2.17) cannot ping $GW20"; }
  SRC=$(who_from_retry "$cli2_PID" awg20)
  [ "$SRC" = "$DIRECT_SRC" ] || die "2.0: the fake internet saw '$SRC'"
  pass "2.0 client (v0.2.17) on the other profile of the same node: handshake, ping, the fake internet sees the node"
  # the internet itself, as the owner's users would use it: the address a public service sees is the node's
  local via direct
  direct=$(curl -s -m 15 https://api.ipify.org || true)
  via=$(cns "$cli1_PID" curl -s -m 20 https://api.ipify.org || true)
  if [ -n "$direct" ] && [ "$direct" = "$via" ]; then
    pass "public internet through the 3.1 tunnel: a public service sees the node's own address (the same as from the run's namespace)"
  else
    note "public internet check inconclusive (no echo service answered, or the two answers differ)"
  fi
}

m3_awg_traffic() {
  step "tunnels.2 AWG: traffic reaches the panel, a new key, a critical settings change, revoke"
  local before after got ping_pid ts
  before=$(used_of "$CAROL")
  got=$(cns "$cli1_PID" curl -s -m 120 -o /dev/null -w '%{size_download}' "http://$WHOAMI/bytes/20000000")
  [ "$got" = 20000000 ] || die "the transfer through the 3.1 tunnel delivered $got of 20000000 bytes"
  used_gt() { [ "$(used_of "$CAROL")" -ge $((before + 19000000)) ]; }
  wait_for 40 "usedBytes to follow the transfer" used_gt || die "the panel shows $(used_of "$CAROL") bytes for a 20 MB transfer (was $before)"
  sleep 11 # one more stats cycle: a number that is still growing would be a double count
  after=$(($(used_of "$CAROL") - before))
  [ "$after" -le 26000000 ] || die "the panel counted $after bytes for a 20000000 byte transfer"
  user_of "$CAROL" | jq -e --arg d "$DEV31" '.devices[] | select(.id == $d) | .online == true and ((.lastHandshakeUnix // "0") | tonumber) > 0' >/dev/null \
    || die "GetUser: the 3.1 device is not online with a handshake time: $(user_of "$CAROL" | jq -c '.devices[] | {id, online, lastHandshakeUnix}')"
  peers_seen() { inbound_of "$AWG31" | jq -e '.awg.peers >= 1 and .awg.peersHandshaken >= 1'; }
  wait_for 60 "the peer in the inbound status" peers_seen || die "inbound status: $(inbound_of "$AWG31" | jq -c .awg)"
  # the connection counters (agent links/1): the device's first handshake on the 3.1 inbound is a connect
  awg_conn() { api NodeService/GetNodeConnections "{\"nodeId\":\"$NODE_ID\",\"hours\":1}" | jq -c --arg p "$AWG31" '[.inbounds[]? | select(.profileId == $p)][0] // {}'; }
  awg_connected() { [ "$(awg_conn | jq -r '(.connects // 0) | tonumber')" -ge 1 ]; }
  wait_for 30 "an AWG connect in the connection counters" awg_connected || die "GetNodeConnections: no connect on the 3.1 inbound: $(awg_conn)"
  pass "20 MB through the tunnel: the panel counted $after bytes (ratio $(python3 -c "print(round($after / 20000000, 3))")), the device is online with a handshake, the inbound reports the peer and counts the connect"

  # ---- rotate: the old key stops at once, the address stays
  ts=$(date +%s)
  local out
  out=$(api DeviceService/RotateDeviceKeys "{\"deviceId\":\"$DEV31\"}")
  cp "$WORK/dev-dev31.conf" "$WORK/dev-dev31.old.conf"
  save_device "$out" "$WORK/dev-dev31" || die "RotateDeviceKeys returned no config"
  [ "$(conf_get "$WORK/dev-dev31.conf" PrivateKey)" != "$(conf_get "$WORK/dev-dev31.old.conf" PrivateKey)" ] || die "rotation kept the private key"
  [ "$(conf_get "$WORK/dev-dev31.conf" Address)" = "$(conf_get "$WORK/dev-dev31.old.conf" Address)" ] || die "rotation changed the tunnel address"
  cut_old() { ! ping_ok "$cli1_PID" "$GW31" && ! ping_ok "$cli1_PID" "$GW31"; }
  wait_for 30 "the old key to stop working" cut_old || die "after RotateDeviceKeys the old key still passes traffic"
  say "the old key was cut $(($(date +%s) - ts)) s after RotateDeviceKeys"
  stop_pid "$C31"
  start_awg_client c31b cli1 "$WORK/dev-dev31.conf" 3.1 "$cli1_GW:$AWG31_PORT" || die "the client with the new key did not start"
  C31=$LAST_PID C31_SOCK=$AWG_SOCK
  wait_for 40 "the new key to work" ping_ok "$cli1_PID" "$GW31" || die "the new key does not handshake"
  pass "RotateDeviceKeys: the old key stopped passing traffic, same address, the new key handshakes"

  # ---- a critical change of the profile
  local ver cur s1 impact
  ver=$(api ProfileService/GetProfile "{\"profileId\":\"$AWG31\"}" | jq -r '.profile.version')
  cur=$(api ProfileService/GetProfile "{\"profileId\":\"$AWG31\"}" | jq -r .settingsJson)
  s1=$(jq -r '.obfuscation.s1' <<<"$cur")
  NEW=$(jq -c 'if .obfuscation.s1 > 100 then .obfuscation.s1 -= 1 else .obfuscation.s1 += 1 end
                | if .obfuscation.s2 > 100 then .obfuscation.s2 -= 1 else .obfuscation.s2 += 1 end' <<<"$cur")
  mutate_to impact ProfileService/UpdateProfile "$(jq -nc --arg p "$AWG31" --arg s "$NEW" --argjson v "$ver" '{profileId:$p, settingsJson:$s, expectedVersion:$v, dryRun:true}')" \
    || die "UpdateProfile(dry run) failed: $impact"
  jq -e '(.impact.devicesNeedReissue // 0) >= 1 and ((.impact.criticalFields // []) | length) >= 1 and (.impact.inboundsRestarted // 0) >= 1' <<<"$impact" >/dev/null \
    || die "the dry run does not name the impact (devices to reissue, critical fields, restarts): $(jq -c .impact <<<"$impact")"
  say "dry run: $(jq -c '.impact | {inboundsRestarted, usersOnline, devicesNeedReissue, criticalFields}' <<<"$impact")"
  [ "$(inbound_of "$AWG31" | jq -r .state)" = INBOUND_STATE_ACTIVE ] || die "the dry run changed the inbound"
  ts=$(date +%s)
  mutate ProfileService/UpdateProfile "$(jq -nc --arg p "$AWG31" --arg s "$NEW" --argjson v "$ver" '{profileId:$p, settingsJson:$s, expectedVersion:$v}')" >/dev/null || die "UpdateProfile failed"
  cut_old() { ! ping_ok "$cli1_PID" "$GW31" && ! ping_ok "$cli1_PID" "$GW31"; }
  wait_for 60 "the old settings to stop working" cut_old || die "after the critical change the client with the old settings still passes traffic"
  say "the client with the old settings was cut $(($(date +%s) - ts)) s after UpdateProfile"
  wait_for 60 "every inbound ACTIVE" inbounds_active_all || die "an inbound is not ACTIVE after the change"
  stale_now() { user_of "$CAROL" | jq -e --arg d "$DEV31" '.devices[] | select(.id == $d) | .stale == true'; }
  wait_for 20 "the device marked stale" stale_now || die "GetUser does not mark the device stale: $(user_of "$CAROL" | jq -c '.devices[] | {id, stale}')"
  out=$(api DeviceService/GetDeviceConfigs "{\"deviceId\":\"$DEV31\"}")
  cp "$WORK/dev-dev31.conf" "$WORK/dev-dev31.stale.conf"
  save_device "$out" "$WORK/dev-dev31" || die "GetDeviceConfigs returned no config"
  [ "$(conf_get "$WORK/dev-dev31.conf" S1)" != "$s1" ] || die "the reissued config still has S1 = $s1"
  [ "$(conf_get "$WORK/dev-dev31.conf" PrivateKey)" = "$(conf_get "$WORK/dev-dev31.stale.conf" PrivateKey)" ] || die "reissuing for a profile change must keep the device key"
  not_stale() { user_of "$CAROL" | jq -e --arg d "$DEV31" '.devices[] | select(.id == $d) | (.stale // false) == false'; }
  wait_for 20 "the stale mark gone after the configs were fetched" not_stale || die "the stale mark stays after GetDeviceConfigs"
  stop_pid "$C31"
  start_awg_client c31c cli1 "$WORK/dev-dev31.conf" 3.1 "$cli1_GW:$AWG31_PORT" || die "the client with the reissued config did not start"
  C31=$LAST_PID C31_SOCK=$AWG_SOCK
  wait_for 60 "the reissued config to work" ping_ok "$cli1_PID" "$GW31" || die "the reissued config does not handshake"
  pass "critical change (S1/S2): the dry run named the impact, the old settings were cut, the device is marked stale, GetDeviceConfigs clears it and the new config handshakes with the same key"

  # ---- the 2.0 client was not touched by a change of another profile
  ping_ok "$cli2_PID" "$GW20" || die "the 2.0 session died when an unrelated profile changed"

  # ---- revoke
  (cns "$cli1_PID" ping -D -i 0.2 -w 14 "$GW31" >"$WORK/revoke-ping.log" 2>&1 || true) &
  ping_pid=$!
  PIDS+=("$ping_pid")
  sleep 3
  ts=$(date +%s.%N)
  api UserService/RevokeDevice "{\"deviceId\":\"$DEV31\"}" >/dev/null || die "RevokeDevice failed"
  wait "$ping_pid" 2>/dev/null || true
  local last gap
  last=$(sed -n 's/^\[\([0-9.]*\)\] .* bytes from .*/\1/p' "$WORK/revoke-ping.log" | tail -1)
  [ -n "$last" ] || die "the revoke ping saw no answer at all"
  gap=$(python3 -c "print(round(float('$last') - float('$ts'), 1))")
  python3 -c "import sys; sys.exit(0 if float('$last') <= float('$ts') + 8 else 1)" || die "the last answer came ${gap} s after RevokeDevice: the revoked device kept its session"
  user_of "$CAROL" | jq -e --arg d "$DEV31" '[.devices[] | select(.id == $d)] | length == 0' >/dev/null || die "the revoked device is still listed"
  ! ping_ok "$cli1_PID" "$GW31" || die "the revoked client still pings the node"
  ping_ok "$cli2_PID" "$GW20" || die "revoking one device cut another user device (2.0)"
  pass "RevokeDevice: the last answer to a 0.2 s ping came ${gap} s after the call (<= 8 s), the device is gone and the client dead; the 2.0 device is untouched"
}

# ---------------------------------------------------------------- self-service on the public page
# ss_call <path after the link> <json>: a POST to the user's page; sets SS_CODE and SS_BODY (not a subshell: callers read them)
ss_call() {
  local out
  if out=$(curl -sk -m 20 -b "$WORK/ss.jar" -w $'\n%{http_code}' -X POST "$CAROL_URL$1" -H 'Content-Type: application/json' -d "$2" -D "$WORK/ss.hdr"); then
    SS_CODE=${out##*$'\n'} SS_BODY=${out%$'\n'*}
  else
    SS_CODE=000 SS_BODY=""
  fi
}
m3_selfservice() {
  step "tunnels.3 self-service on the user's page: add, configs, rotate, rename, revoke, an unknown token, the limit, the switch"
  local out id
  # The page is locked by default (the page password): without the cookie every call answers 401 locked, a wrong
  # password is refused, the right one sets the cookie that the calls below carry (a browser would do the same).
  : >"$WORK/ss.jar"
  ss_call /devices "{\"profile_id\":\"$AWG31\",\"platform\":\"windows\",\"label\":\"locked\"}"
  [ "$SS_CODE" = 401 ] && grep -q '"locked"' <<<"$SS_BODY" || die "a locked page: POST /devices answered HTTP $SS_CODE, want 401 locked"
  [ "$(curl -sk -m 10 -o /dev/null -w '%{http_code}' -X POST "$CAROL_URL/unlock" -H 'Content-Type: application/json' -d '{"password":"nope-nope"}')" = 401 ] \
    || die "a wrong page password was not refused with 401"
  [ -n "$CAROL_PW" ] || die "CreateUser returned no page password"
  [ "$(curl -sk -m 10 -c "$WORK/ss.jar" -o /dev/null -w '%{http_code}' -X POST "$CAROL_URL/unlock" -H 'Content-Type: application/json' -d "$(jq -nc --arg p "$CAROL_PW" '{password:$p}')")" = 200 ] \
    || die "the page password did not unlock the page"
  grep -q mg_page "$WORK/ss.jar" || die "unlocking set no mg_page cookie"
  ss_call /devices "{\"profile_id\":\"$AWG31\",\"platform\":\"windows\",\"label\":\"ss laptop\"}"
  out=$SS_BODY
  [ "$SS_CODE" = 200 ] || die "POST /devices: HTTP $SS_CODE: $(redact <<<"$out" | head -c 200)"
  id=$(jq -r .device.id <<<"$out")
  jq -r '.configs[0].conf' <<<"$out" | head -1 | grep -q '^\[Interface\]' || die "the self-service answer carries no .conf"
  jq -r '.configs[0].conf' <<<"$out" | sed -n 's/^\(PrivateKey\|PresharedKey\|HeaderProtectionKey\) = //p' | while read -r k; do echo "$k"; done >"$WORK/ss.keys"
  while read -r k; do SECRETS+=("$k"); done <"$WORK/ss.keys"; rm -f "$WORK/ss.keys"
  user_of "$CAROL" | jq -e --arg d "$id" '[.devices[] | select(.id == $d)] | length == 1' >/dev/null || die "the admin API does not list the device the page created"
  # a mutating call without a JSON body or with a foreign type is refused
  curl -sk -m 10 -b "$WORK/ss.jar" -o /dev/null -w '%{http_code}' -X POST "$CAROL_URL/devices" -d 'x=1' | grep -q '^4' || die "a form post to /devices was not refused"
  ss_call "/devices/$id/configs" '{}'
  out=$SS_BODY
  [ "$SS_CODE" = 200 ] && jq -e '.configs | length == 1' <<<"$out" >/dev/null || die "configs: HTTP $SS_CODE"
  ss_call "/devices/$id/rotate" '{}'
  out=$SS_BODY
  [ "$SS_CODE" = 200 ] && jq -e '.configs | length == 1' <<<"$out" >/dev/null || die "rotate: HTTP $SS_CODE"
  ss_call "/devices/$id/rename" '{"label":"ss renamed"}'
  out=$SS_BODY
  [ "$SS_CODE" = 200 ] || die "rename: HTTP $SS_CODE"
  user_of "$CAROL" | jq -e --arg d "$id" '.devices[] | select(.id == $d) | .model == "ss renamed"' >/dev/null || die "the admin API does not show the new label"
  # a device of somebody else answers like one that does not exist
  ss_call "/devices/$DEV20/configs" '{}'
  [ "$SS_CODE" = 200 ] || die "the user's own second device: HTTP $SS_CODE"
  ss_call "/devices/dev_nope/configs" '{}'
  [ "$SS_CODE" = 404 ] || die "an unknown device id: HTTP $SS_CODE, want 404"
  ss_call "/devices/$id/revoke" '{}'
  out=$SS_BODY
  [ "$SS_CODE" = 200 ] && jq -e '.ok == true' <<<"$out" >/dev/null || die "revoke: HTTP $SS_CODE"
  user_of "$CAROL" | jq -e --arg d "$id" '[.devices[] | select(.id == $d)] | length == 0' >/dev/null || die "the revoked device is still listed"
  pass "self-service: add (conf in the answer, device visible to the admin), configs, rotate, rename, revoke, a form post refused, an unknown device 404"

  # an unknown token gets the decoy page and is counted as a miss
  local fake code
  fake=$(openssl rand -hex 16)
  code=$(curl -sk -m 10 -o "$WORK/ss-decoy.body" -w '%{http_code}' -X POST "https://localhost:$PUB/$fake/devices" -H 'Content-Type: application/json' -d '{}')
  [ "$code" = 404 ] || die "an unknown token: HTTP $code, want the decoy 404"
  ! grep -q '"error"' "$WORK/ss-decoy.body" || die "an unknown token got a JSON error instead of the decoy"
  pass "an unknown token: HTTP 404 with the decoy page, no JSON that would tell a real link from a fake one"

  # the switch
  local settings
  settings=$(api SubscriptionService/GetSubscriptionSettings '{}' | jq -c .settings)
  mutate SubscriptionService/UpdateSubscriptionSettings "$(jq -nc --argjson s "$settings" '{settings: ($s | .userPage.allowDeviceSelfService = false)}')" >/dev/null || die "could not switch self-service off"
  ss_call /devices "{\"profile_id\":\"$AWG31\",\"platform\":\"windows\",\"label\":\"off\"}"
  [ "$SS_CODE" = 403 ] || die "with self-service off, POST /devices answered HTTP $SS_CODE, want 403"
  ss_call /devices '{}'
  grep -q self_service_disabled <<<"$SS_BODY" || die "the 403 does not say self_service_disabled"
  mutate SubscriptionService/UpdateSubscriptionSettings "$(jq -nc --argjson s "$settings" '{settings: ($s | .userPage.allowDeviceSelfService = true)}')" >/dev/null || die "could not switch self-service on"
  pass "the admin switch: self-service off -> 403 self_service_disabled; on again"

  # the write budget (20 an hour per token): renames are cheap writes
  local n=0 got429=""
  for ((n = 0; n < 40; n++)); do
    ss_call "/devices/$DEV20/rename" '{"label":"limit"}'
    [ "$SS_CODE" = 429 ] && { got429=$n; break; }
  done
  [ -n "$got429" ] || die "40 self-service writes in a row never hit the limit"
  grep -qi '^retry-after: *[0-9]' "$WORK/ss.hdr" || die "the 429 carries no Retry-After"
  pass "the write limit: HTTP 429 with Retry-After after $got429 further writes (the budget is 20 an hour per token)"
}

# ---------------------------------------------------------------- per-device signature packets
# sig_verdict <conf> <quic|dns>: dissects the I1..I5 of a client config the way a protocol dissector would (tshark is not
# needed in the lab): prints a one-line verdict and fails on anything a real client would not send. quic: one datagram, an
# Initial of QUIC v1 of at least 1200 bytes whose Length field is exactly what follows; dns: three queries (A, AAAA,
# HTTPS) for the same name, each with an EDNS0 OPT record and its own id. The encrypted ClientHello inside the Initial
# (SNI, key share) is parsed by internal/panel/protocols/awg/mimicry TestRealQUICServerAnswersTheInitial against a real
# QUIC server.
sig_verdict() {
  python3 - "$1" "$2" <<'PY'
import re, struct, sys
conf, kind = sys.argv[1], sys.argv[2]
I = {}
for l in open(conf):
    m = re.match(r'(I[1-5]) = (.*)$', l.strip())
    if m:
        I[m.group(1)] = m.group(2)
def expand(s):
    assert re.fullmatch(r'(<[^>]*>)+', s), "text outside the tags: " + s[:40]
    out, ids = b"", 0
    for t in re.findall(r'<([^>]*)>', s):
        k, _, v = t.partition(" ")
        if k == "b":
            out += bytes.fromhex(v[2:])
        elif k in ("r", "rc", "rd"):
            out += b"\0" * int(v)
        elif k == "t":
            out += b"\0\0\0\0"
        else:
            raise SystemExit("unknown tag <%s>" % t)
    return out
def varint(d, i):
    n = 1 << (d[i] >> 6)
    v = d[i] & 0x3f
    for b in d[i + 1:i + n]:
        v = v << 8 | b
    return v, i + n
if kind == "quic":
    assert I.get("I1") and not any(I.get(k) for k in ("I2", "I3", "I4", "I5")), "a QUIC chain is one packet"
    d = expand(I["I1"])
    assert len(d) >= 1200, "the datagram is %d bytes, a client pads an Initial to 1200" % len(d)
    assert d[0] & 0xc0 == 0xc0 and (d[0] >> 4) & 3 == 0, "not a long-header Initial: %#x" % d[0]
    assert d[1:5] == b"\0\0\0\1", "not QUIC v1"
    dl = d[5]; assert 8 <= dl <= 20, "dcid length %d" % dl
    i = 6 + dl; sl = d[i]; assert sl <= 20, "scid length %d" % sl
    i += 1 + sl
    tok, i = varint(d, i); assert tok == 0, "an Initial of a first flight has no token"
    ln, i = varint(d, i)
    assert i + ln == len(d), "Length says %d, %d bytes follow" % (ln, len(d) - i)
    print("QUIC v1 Initial, %d bytes, dcid %d scid %d, Length field exact, one datagram, no malformed field" % (len(d), dl, sl))
else:
    names, types, ids = set(), [], set()
    pk = [I[k] for k in ("I1", "I2", "I3", "I4", "I5") if I.get(k)]
    assert len(pk) == 3, "a DNS chain is three packets, got %d" % len(pk)
    for s in pk:
        d = expand(s)
        ids.add(d[:2])
        assert d[2:12] == bytes([1, 0, 0, 1, 0, 0, 0, 0, 0, 1]), "header is not a standard query with one question and one additional"
        i, labels = 12, []
        while d[i]:
            labels.append(d[i + 1:i + 1 + d[i]].decode()); i += 1 + d[i]
        names.add(".".join(labels))
        qtype, qclass = struct.unpack(">HH", d[i + 1:i + 5]); assert qclass == 1
        types.append(qtype)
        i += 5
        assert d[i] == 0 and struct.unpack(">H", d[i + 1:i + 3])[0] == 41 and len(d) == i + 11, "no well-formed EDNS0 OPT record at the end"
    assert sorted(types) == [1, 28, 65], "types %s, want A, AAAA, HTTPS" % types
    assert len(names) == 1 and len(next(iter(names)).split(".")) >= 2, "names %s" % names
    print("DNS triplet for %s: A, AAAA, HTTPS (order %s), EDNS0 OPT in each, no malformed field" % (next(iter(names)), types))
PY
}

m3_awg_signatures() {
  step "tunnels.3b AWG per-device signature packets: a QUIC Initial (I1) and a DNS triplet (I1-I3), another set for every device; real clients handshake and pass traffic with them"
  mk_ns cli5 198.18.55
  local odns oquic dport qport want out
  # both presets are set explicitly: the default preset of a new profile is dns (its .conf fits a QR code), so a
  # profile that needs the QUIC Initial asks for quic, and the DNS one does not depend on what the default is
  odns=$(api AwgService/GenerateObfuscation '{"version":"3.1","preset":"dns","mtu":1280}' | jq -r .obfuscationJson)
  [ -n "$odns" ] && [ "$odns" != null ] || die "GenerateObfuscation(3.1, dns) returned nothing"
  oquic=$(api AwgService/GenerateObfuscation '{"version":"3.1","preset":"quic","mtu":1280}' | jq -r .obfuscationJson)
  [ -n "$oquic" ] && [ "$oquic" != null ] || die "GenerateObfuscation(3.1, quic) returned nothing"
  dport=$(free_port udp) qport=$(free_port udp)
  SIGDNS=$(make_profile awg e2e-awg-dns "$(awg_settings "$dport" ".obfuscation = ($odns | .per_device_signature = true)")")
  [ -n "$SIGDNS" ] && [ "$SIGDNS" != null ] || die "CreateProfile(awg, dns preset) returned no id"
  SIGQ=$(make_profile awg e2e-awg-quic "$(awg_settings "$qport" ".obfuscation = ($oquic | .per_device_signature = true)")")
  [ -n "$SIGQ" ] && [ "$SIGQ" != null ] || die "CreateProfile(awg, quic preset) returned no id"
  want=$(($(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq '.inbounds | length') + 2))
  make_inbound "$SIGDNS"
  make_inbound "$SIGQ"
  wait_for 90 "the DNS- and QUIC-preset inbounds ACTIVE" inbounds_active "$want" || die "the DNS- and QUIC-preset inbounds did not become ACTIVE"
  new_user frank "$(make_group e2e-awg-sig "[\"$SIGQ\",\"$SIGDNS\"]")"
  FRANK=$U_ID
  add_device "$FRANK" "$SIGQ" sigq1 || die "CreateAwgDevice (QUIC, first) failed"
  SIGQ1=$D_ID
  add_device "$FRANK" "$SIGQ" sigq2 || die "CreateAwgDevice (QUIC, second) failed"
  add_device "$FRANK" "$SIGDNS" sigdns || die "CreateAwgDevice (DNS) failed"
  local v1 v2
  v1=$(sig_verdict "$WORK/dev-sigq1.conf" quic) || die "the QUIC I1 of the first device is not a valid Initial: $v1"
  v2=$(sig_verdict "$WORK/dev-sigq2.conf" quic) || die "the QUIC I1 of the second device is not a valid Initial: $v2"
  local a b c
  a=$(conf_get "$WORK/dev-sigq1.conf" I1) b=$(conf_get "$WORK/dev-sigq2.conf" I1) c=$(conf_get "$WORK/dev-dev31.conf" I1)
  [ -n "$a" ] && [ "$a" != "$b" ] && [ "$a" != "$c" ] && [ "$b" != "$c" ] || die "devices of one profile share an I1: per-device signatures are not in effect"
  out=$(api DeviceService/GetDeviceConfigs "{\"deviceId\":\"$SIGQ1\"}")
  [ "$(jq -r '.configs[0].conf' <<<"$out" | sed -n 's/^I1 = //p')" = "$a" ] || die "showing a device's config again changed its I1"
  v2=$(sig_verdict "$WORK/dev-sigdns.conf" dns) || die "the DNS chain is not a valid triplet: $v2"
  say "first QUIC device: $v1"
  say "DNS device: $v2"
  GWQ=$(gw_of "$SIGQ") GWD=$(gw_of "$SIGDNS")
  T_HS=$(date +%s)
  start_awg_client sigq1 cli5 "$WORK/dev-sigq1.conf" 3.1 "$cli5_GW:$qport" || { tail -n 8 "$WORK/client-awg-sigq1.log" | redact; die "the per-device QUIC client did not start"; }
  SIGPID=$LAST_PID
  wait_for 40 "a ping through the tunnel with the per-device QUIC I1" ping_ok "$cli5_PID" "$GWQ" || { tail -n 8 "$WORK/client-awg-sigq1.log" | redact; die "no handshake with a per-device QUIC I1"; }
  HSD=$(($(date +%s) - T_HS))
  [ "$(hs_of "$AWG_SOCK")" -ge "$T_HS" ] || die "the client with the QUIC I1 counts no fresh handshake"
  got=$(cns "$cli5_PID" curl -s -m 60 -o /dev/null -w '%{size_download}' "http://$WHOAMI/bytes/5000000")
  [ "$got" = 5000000 ] || die "5 MB through the tunnel with the QUIC I1: $got bytes"
  pass "per-device QUIC I1 (profile with preset quic set explicitly): two devices carry two different Initials, both unlike the default profile's I1, each a valid QUIC v1 Initial; the client handshakes in $HSD s and moves 5 MB"
  stop_pid "$SIGPID"
  T_HS=$(date +%s)
  start_awg_client sigdns cli5 "$WORK/dev-sigdns.conf" 3.1 "$cli5_GW:$dport" || { tail -n 8 "$WORK/client-awg-sigdns.log" | redact; die "the per-device DNS client did not start"; }
  SIGPID=$LAST_PID
  wait_for 40 "a ping through the tunnel with the DNS triplet" ping_ok "$cli5_PID" "$GWD" || { tail -n 8 "$WORK/client-awg-sigdns.log" | redact; die "no handshake with a DNS triplet in I1-I3"; }
  HSD=$(($(date +%s) - T_HS))
  [ "$(hs_of "$AWG_SOCK")" -ge "$T_HS" ] || die "the client with the DNS triplet counts no fresh handshake"
  got=$(cns "$cli5_PID" curl -s -m 60 -o /dev/null -w '%{size_download}' "http://$WHOAMI/bytes/5000000")
  [ "$got" = 5000000 ] || die "5 MB through the tunnel with the DNS triplet: $got bytes"
  pass "per-device DNS triplet (I1-I3: A, AAAA, HTTPS for one name): valid queries, the client handshakes in $HSD s and moves 5 MB"
  stop_pid "$SIGPID"
}

# ================================================================ plain WireGuard
# start_wg_client <ns pid> <iface> <conf> <endpoint host:port>: the kernel's WireGuard in that namespace. `wg setconf` reads the
# file itself (minus the lines only wg-quick knows), so a setting stock WireGuard does not know fails here.
start_wg_client() {
  local pid=$1 ifc=$2 conf=$3 ep=$4 a addrs
  (umask 077; sed -e '/^\(Address\|DNS\|MTU\) = /d' -e "s/^Endpoint = .*/Endpoint = $ep/" "$conf" >"$WORK/wg-setconf.conf")
  cns "$pid" ip link add "$ifc" type wireguard && cns "$pid" wg setconf "$ifc" "$WORK/wg-setconf.conf" || return 1
  IFS=', ' read -ra addrs <<<"$(conf_get "$conf" Address)"
  for a in "${addrs[@]}"; do
    case $a in
      *:*) cns "$pid" ip addr add "$a" dev "$ifc" nodad || return 1 ;;
      *) cns "$pid" ip addr add "$a" dev "$ifc" || return 1 ;;
    esac
  done
  cns "$pid" ip link set "$ifc" mtu "$(conf_get "$conf" MTU)" up && cns "$pid" ip route add default dev "$ifc" || return 1
  [ "${#addrs[@]}" -lt 2 ] || cns "$pid" ip -6 route add default dev "$ifc"
}
# panel_sql <statement> [args]: one statement on the panel's database, committed; prints the rows. For what the admin API does
# not say (keys, parking) and for moving time marks: the parking pass reads them from the database every time.
panel_sql() {
  python3 - "$DATA/mistgate.db" "$@" <<'PY'
import sqlite3, sys
c = sqlite3.connect(sys.argv[1], timeout=10)
with c:
    for row in c.execute(sys.argv[2], [int(a) if a.isdigit() else a for a in sys.argv[3:]]):
        print(*row)
c.close()
PY
}

# open_page <link> <page password> <name>: unlocks the person's page and reads it -> $WORK/<name>.jar, .html, .json (its data)
open_page() {
  local f=$WORK/$3
  [ -n "$2" ] || die "CreateUser returned no page password"
  [ "$(curl -sk -m 10 -c "$f.jar" -o /dev/null -w '%{http_code}' -X POST "$1/unlock" -H 'Content-Type: application/json' -d "$(jq -nc --arg p "$2" '{password:$p}')")" = 200 ] \
    || die "the page password did not unlock the page"
  read_page "$1" "$3"
}
read_page() { # <link> <name>: the page again, with the cookie of open_page
  local f=$WORK/$2
  curl -sk -m 15 -b "$f.jar" -A 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36' "$1" -o "$f.html" || die "the user page did not answer"
  python3 -c 'import re, sys; sys.stdout.buffer.write(re.search(rb"id=\"mg-data\">(.*?)</script>", open(sys.argv[1], "rb").read(), re.S).group(1))' "$f.html" >"$f.json" \
    || die "the user page holds no data block"
}
page_call() { # <link> <name> <path> <body>: a call of the page -> its HTTP code, the answer in $WORK/<name>.answer
  curl -sk -m 20 -b "$WORK/$2.jar" -o "$WORK/$2.answer" -w '%{http_code}' -X POST "$1/$3" -H 'Content-Type: application/json' -d "$4"
}
# wg_page_checks <link> <page password> <another person's link> <their page password> <profile> <key id> <its .conf> <new label>: what
# a person may do with the plain WireGuard key the owner gave them (internal/panel/subs/wg_test.go): see it, get its file, rename it.
# Not make one or replace it, and nobody else finds it. A call that must not work answers 404; the public site gives every 404 the
# decoy's page (swapErrors), so the code is all there is to read.
wg_page_checks() {
  local url=$1 other=$3 profile=$5 dev=$6 conf=$7 label=$8 priv psk act body code k
  priv=$(conf_get "$conf" PrivateKey) psk=$(conf_get "$conf" PresharedKey)
  open_page "$url" "$2" wg-page
  open_page "$other" "$4" wg-other
  (umask 077; printf '%s\n' "$priv" "$psk" "$profile" >"$WORK/wg-page.needles")
  ! grep -qF -f "$WORK/wg-page.needles" "$WORK/wg-page.html" "$WORK/wg-other.html" || die "the page itself carries the WireGuard key or names its profile"
  jq -e --arg d "$dev" '.locked == false and .user.devices_used == 1 and ([.wireguard[].id] == [$d]) and (.devices | length) == 0
    and ((.amnezia.devices // []) | length) == 0 and ((.amnezia.profiles // []) | length) == 0' "$WORK/wg-page.json" >/dev/null \
    || die "the page: want the WireGuard key counted and listed under WireGuard alone, no WireGuard profile: $(jq -c '{locked, used: .user.devices_used, wireguard: [.wireguard[]?.id], devices: [.devices[].id], amnezia: (.amnezia | {devices: [.devices[]?.id], profiles: [.profiles[]?.id]})}' "$WORK/wg-page.json")"
  jq -e --arg d "$dev" 'del(.wireguard) | tostring | contains($d) | not' "$WORK/wg-page.json" >/dev/null || die "the page names the WireGuard key outside its WireGuard list"
  jq -e '.locked == false and (has("wireguard") | not)' "$WORK/wg-other.json" >/dev/null && ! grep -qF "$dev" "$WORK/wg-other.html" || die "another person's page has the WireGuard key"

  for act in configs rotate revoke rename; do
    body='{}'
    [ "$act" != rename ] || body='{"label":"x"}'
    code=$(page_call "$other" wg-other "devices/$dev/$act" "$body")
    [ "$code" = 404 ] || die "the page call '$act' on another person's WireGuard key: HTTP $code, want 404"
  done
  code=$(page_call "$url" wg-page "devices/$dev/rotate" '{}')
  [ "$code" = 404 ] || die "the page call 'rotate' on the WireGuard key: HTTP $code, want 404"
  code=$(page_call "$url" wg-page devices "{\"profile_id\":\"$profile\",\"platform\":\"linux\",\"label\":\"mine\"}")
  [ "$code" = 404 ] || die "the page call 'add' on the WireGuard profile: HTTP $code, want 404"

  code=$(page_call "$url" wg-page "devices/$dev/configs" '{}')
  [ "$code" = 200 ] || die "the page call 'configs' on the person's WireGuard key: HTTP $code, want 200"
  jq -e '(.configs | length) == 1 and (.configs[0] | .vpn_key == "" and .qr != null and (.filename | endswith(".conf")))' "$WORK/wg-page.answer" >/dev/null \
    || die "the page call 'configs': want one file, a QR code and no vpn:// key"
  (umask 077; jq -r '.configs[0].conf' "$WORK/wg-page.answer" >"$WORK/wg-page.conf")
  for k in PrivateKey PresharedKey PublicKey Address Endpoint AllowedIPs; do
    [ -n "$(conf_get "$conf" "$k")" ] && [ "$(conf_get "$WORK/wg-page.conf" "$k")" = "$(conf_get "$conf" "$k")" ] || die "the file from the page has another $k than the owner's"
  done
  rm -f "$WORK/wg-page.answer" "$WORK/wg-page.conf"
  code=$(page_call "$url" wg-page "devices/$dev/rename" "$(jq -nc --arg l "$label" '{label:$l}')")
  [ "$code" = 200 ] || die "the page call 'rename' on the person's WireGuard key: HTTP $code, want 200"
  read_page "$url" wg-page
  jq -e --arg d "$dev" --arg l "$label" '[.wireguard[] | {id, label}] == [{id: $d, label: $l}]' "$WORK/wg-page.json" >/dev/null || die "the page does not show the key under its new name: $(jq -c '[.wireguard[]? | {id, label}]' "$WORK/wg-page.json")"
  ! grep -qF -f "$WORK/wg-page.needles" "$WORK/wg-page.html" || die "the page itself carries the WireGuard key or names its profile after the new name"
  rm -f "$WORK/wg-page.needles"
}

m3_wireguard() {
  step "tunnels.3c plain WireGuard: a profile of version wg, a key from the admin, the kernel's own client, the person's page lists the key and their link does not, revoke"
  local port profile inbound group uid url pw dev ins links out f gw got src priv psk other
  mk_ns cli8 198.18.58
  mk_ns cli9 198.18.59
  ins=$(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq '.inbounds | length')
  links=$(ip -o link show | grep -c ' mgawg' || true)
  port=$(free_port udp)
  profile=$(make_profile awg e2e-plain-wg "$(awg_settings "$port" '.version = "wg" | del(.obfuscation)')")
  [ -n "$profile" ] && [ "$profile" != null ] || die "CreateProfile(awg, version wg) returned no id"
  inbound=$(api ProfileService/CreateInbound "{\"profileId\":\"$profile\",\"nodeId\":\"$NODE_ID\"}" | jq -r .inbound.id)
  wait_for 90 "the WireGuard inbound ACTIVE" inbounds_active "$((ins + 1))" || die "the WireGuard inbound did not become ACTIVE: $(inbound_of "$profile" | jq -c '{state, lastError}')"
  [ "$(ip -o link show | grep -c ' mgawg')" = $((links + 1)) ] || die "no new mgawg link for the WireGuard inbound"
  ss -Hlun "sport = :$port" | grep -q . || die "nothing listens on UDP $port"

  group=$(make_group e2e-router "[\"$profile\",\"$PROFILE_ID\"]")
  new_user wendy "$group"
  uid=$U_ID url=$U_URL pw=$U_PW
  add_device "$uid" "$profile" wg || die "CreateAwgDevice on the WireGuard profile failed"
  dev=$D_ID f=$WORK/dev-wg.conf
  got=$(sed -n 's/^\([A-Za-z0-9]*\) *=.*/\1/p' "$f" | LC_ALL=C sort | tr '\n' ' ')
  [ "$got" = "Address AllowedIPs DNS Endpoint MTU PersistentKeepalive PresharedKey PrivateKey PublicKey " ] || die "the WireGuard .conf does not have exactly the keys of WireGuard: $got"
  ! grep -qEv '^(\[Interface\]|\[Peer\]|[A-Za-z0-9]+ = .*)?$' "$f" || die "the WireGuard .conf holds a line that is neither a section nor a setting"
  case $(cat "$WORK/dev-wg.vpn") in "" | null) ;; *) die "a WireGuard key came with a vpn:// key" ;; esac
  [ "$(conf_get "$f" Endpoint)" = "127.0.0.1:$port" ] || die "the WireGuard .conf has an unexpected Endpoint: $(conf_get "$f" Endpoint)"
  user_of "$uid" | jq -e --arg d "$dev" '.devices[] | select(.id == $d) | .awgVersion == "wg"' >/dev/null || die "GetUser does not show the key as wg"
  priv=$(conf_get "$f" PrivateKey) psk=$(conf_get "$f" PresharedKey)
  pass "version wg: inbound ACTIVE on UDP $port; the admin's .conf holds WireGuard's settings only, no vpn:// key"

  start_wg_client "$cli8_PID" mg3wg8 "$f" "$cli8_GW:$port" || die "the kernel WireGuard client did not take the .conf"
  gw=$(gw_of "$profile")
  wait_for 40 "a ping through the WireGuard tunnel" ping_ok "$cli8_PID" "$gw" || die "the kernel WireGuard client cannot ping $gw"
  src=$(who_from_retry "$cli8_PID" wg)
  [ "$src" = "$DIRECT_SRC" ] || die "WireGuard: the fake internet saw '$src', expected the node's $DIRECT_SRC"
  got=$(cns "$cli8_PID" curl -s -m 120 -o /dev/null -w '%{size_download}' "http://$WHOAMI/bytes/20000000")
  [ "$got" = 20000000 ] || die "the transfer through WireGuard delivered $got of 20000000 bytes"
  wg_counted() {
    user_of "$uid" | jq -e --arg d "$dev" '((.user.usedBytes // 0) | tonumber) >= 19000000
      and ([.nodeTraffic[]? | select(.protocol == "wg" and ((.bytes // 0) | tonumber) >= 19000000)] | length) == 1
      and (.devices[] | select(.id == $d) | .online == true and ((.lastHandshakeUnix // "0") | tonumber) > 0)'
  }
  wait_for 40 "the transfer in the panel" wg_counted || die "the panel does not show the WireGuard traffic: $(user_of "$uid" | jq -c '{used: .user.usedBytes, nodeTraffic, devices: [.devices[] | {id, online, lastHandshakeUnix}]}')"
  pass "the kernel's WireGuard client with that file: handshake, 20 MB to the fake internet, seen by it as the node; the panel books it as wg and shows the key online"

  # ---- the person's page and link: the key counts in the limit, the page lists it, the link does not. Before any app fetches the
  # link (that would add a device of its own).
  new_user walter "$group"
  other=$U_ID
  wg_page_checks "$url" "$pw" "$U_URL" "$U_PW" "$profile" "$dev" "$f" wendy-home-router
  wg_line() { curl -sk -m 15 -A 'Happ/3.0' "$url" | base64 -d 2>/dev/null | grep -q '^hysteria2://'; }
  wait_for 40 "wendy's hysteria2 line" wg_line || die "the subscription has no hysteria2 line: the checks of what it leaves out would prove nothing"
  curl -sk -m 15 -A 'Happ/3.0' "$url" -o "$WORK/wg-sub.uris" || die "the subscription did not answer"
  base64 -d "$WORK/wg-sub.uris" >"$WORK/wg-sub.uris-plain" || die "the URI list is not base64"
  curl -sk -m 15 -A 'mihomo/1.19.33' "$url" -o "$WORK/wg-sub.yaml" && grep -q 'hysteria2' "$WORK/wg-sub.yaml" || die "the Mihomo profile did not answer with the hysteria2 server"
  curl -sk -m 15 "$url?format=xray-json" -o "$WORK/wg-sub.xray" && jq -e . "$WORK/wg-sub.xray" >/dev/null || die "the Xray JSON did not answer"
  curl -sk -m 15 "$url?format=sing-box" -o "$WORK/wg-sub.singbox" && jq -e . "$WORK/wg-sub.singbox" >/dev/null || die "the sing-box profile did not answer"
  printf '%s\n' "$priv" "$psk" "$profile" "$dev" e2e-plain-wg wendy-home-router >"$WORK/wg.needles"
  ! grep -qF -f "$WORK/wg.needles" "$WORK"/wg-sub.* || die "a subscription format names or carries the WireGuard key"
  ! grep -qF e2e-plain-wg "$WORK/wg-page.html" || die "the page names the WireGuard profile"
  ! grep -qE 'vpn://|PrivateKey|private-key|wireguard://|type: *wireguard|"(type|protocol)": *"wireguard"' "$WORK"/wg-sub.* "$WORK/wg-page.json" || die "the page data or a subscription format carries a WireGuard or vpn:// entry"
  rm -f "$WORK/wg.needles"
  [ "$(panel_sql 'SELECT count(*) FROM device_credential WHERE profile_id = ? AND revoked_at IS NULL' "$profile")" = 1 ] || die "a fetch or a page call issued another key on the WireGuard profile"
  pass "the person's page counts and lists the key, gives its file and a new name; making or replacing one and another person's calls answer 404; URI list, Mihomo, Xray JSON and sing-box carry neither the key nor the profile, no vpn://"

  # ---- the same file again, and it works when the first client is gone
  out=$(api DeviceService/GetDeviceConfigs "{\"deviceId\":\"$dev\"}")
  jq -e '(.configs | length) == 1 and (.configs[0].vpnKey // "") == ""' <<<"$out" >/dev/null || die "GetDeviceConfigs: want one config without a vpn:// key"
  cp "$f" "$WORK/dev-wg.first.conf"
  save_device "$out" "$WORK/dev-wg" || die "GetDeviceConfigs returned no config"
  [ "$(conf_get "$f" PrivateKey)" = "$priv" ] && [ "$(conf_get "$f" Address)" = "$(conf_get "$WORK/dev-wg.first.conf" Address)" ] \
    || die "the config fetched again has another private key or address"
  cns "$cli8_PID" ip link del mg3wg8 || die "could not remove the first WireGuard client"
  start_wg_client "$cli9_PID" mg3wg9 "$f" "$cli9_GW:$port" || die "the second WireGuard client did not take the .conf"
  wait_for 40 "a ping from the second client" ping_ok "$cli9_PID" "$gw" || die "the file fetched again does not connect"
  src=$(who_from_retry "$cli9_PID" wg-again)
  [ "$src" = "$DIRECT_SRC" ] || die "WireGuard, second client: the fake internet saw '$src'"
  pass "the file fetched again has the same private key and address, and connects from another client after the first is gone"

  # ---- revoke
  api UserService/RevokeDevice "{\"deviceId\":\"$dev\"}" >/dev/null || die "RevokeDevice failed"
  wg_cut() { ! ping_ok "$cli9_PID" "$gw" && ! ping_ok "$cli9_PID" "$gw"; }
  wait_for 30 "the revoked WireGuard key to stop" wg_cut || die "after RevokeDevice the WireGuard client still passes traffic"
  [ -z "$(who_from "$cli9_PID" wg-revoked)" ] || die "after RevokeDevice the WireGuard client still reaches the fake internet"
  pass "RevokeDevice: the WireGuard client gets nothing any more"
  cns "$cli9_PID" ip link del mg3wg9 || die "could not remove the second WireGuard client"

  # ---- the person removes a key of their own, the last call on the page
  add_device "$uid" "$profile" wg2 || die "CreateAwgDevice for the second WireGuard key failed"
  dev=$D_ID
  start_wg_client "$cli9_PID" mg3wg9 "$WORK/dev-wg2.conf" "$cli9_GW:$port" || die "the third WireGuard client did not take the .conf"
  wait_for 40 "a ping with the second key" ping_ok "$cli9_PID" "$gw" || die "the second WireGuard key does not connect"
  # a subshell: a die inside ends one try, not the whole run in silence
  wg_listed() ( read_page "$url" wg-page && jq -e --arg d "$dev" '[.wireguard[]?.id] == [$d]' "$WORK/wg-page.json" )
  wait_for 40 "the second key on the page" wg_listed || die "the page does not list the second WireGuard key: $(jq -c '[.wireguard[]? | {id, label}]' "$WORK/wg-page.json")"
  got=$(page_call "$url" wg-page "devices/$dev/revoke" '{}')
  [ "$got" = 200 ] || die "the page call 'revoke' on the person's WireGuard key: HTTP $got, want 200"
  wait_for 30 "the removed WireGuard key to stop" wg_cut || die "after the person removed the key the WireGuard client still passes traffic"
  read_page "$url" wg-page
  jq -e '.locked == false and (has("wireguard") | not)' "$WORK/wg-page.json" >/dev/null || die "the page still lists the removed WireGuard key"
  rm -f "$WORK"/wg-page.* "$WORK"/wg-other.*
  pass "the person removes a WireGuard key on their page: the client is cut off and the list is empty"

  cns "$cli9_PID" ip link del mg3wg9 || die "could not remove the third WireGuard client"
  mutate UserService/DeleteUsers "{\"userIds\":[\"$uid\",\"$other\"]}" >/dev/null || die "could not delete wendy and walter"
  api GroupService/DeleteGroup "{\"groupId\":\"$group\"}" >/dev/null || die "could not delete the WireGuard group"
  api ProfileService/DeleteInbound "{\"inboundId\":\"$inbound\"}" >/dev/null || die "DeleteInbound of the WireGuard inbound failed"
  api ProfileService/DeleteProfile "{\"profileId\":\"$profile\"}" >/dev/null || die "DeleteProfile of the WireGuard profile failed"
  wg_gone() { [ "$(ip -o link show | grep -c ' mgawg')" = "$links" ] && [ -z "$(ss -Hlun "sport = :$port")" ]; }
  wait_for 40 "the WireGuard link and listener gone" wg_gone || die "the mgawg link or UDP $port is left after the inbound was deleted"
  wait_for 60 "the other inbounds ACTIVE" inbounds_active "$ins" || die "the inbounds did not settle after the WireGuard one went"
}

# ================================================================ device limit: an idle device is parked
# The idle term is days, so the step moves the time marks in the panel's database (internal/panel/store/device_park.go has the
# rules; the panel may keep running, the pass reads the database). What a day of history would give a node and an inbound is set by
# hand too: no gap in the node's reports, the inbound on for long, AmneziaWG traffic seen all along.
m3_device_park() {
  step "tunnels.3d device limit: an idle AmneziaWG key is parked while every place is taken, one in use is not, a freed place brings the same key back"
  local settings group uid a b c now old ta err tfree gap i
  mk_ns cli10 198.18.62
  mk_ns cli11 198.18.63
  settings=$(api SubscriptionService/GetSubscriptionSettings '{}' | jq -c .settings)
  mutate SubscriptionService/UpdateSubscriptionSettings "$(jq -nc --argjson s "$settings" '{settings: ($s | .linkDeviceLimit = "LINK_DEVICE_LIMIT_ENFORCE" | .deviceIdleAfterDays = 30)}')" >/dev/null \
    || die "could not switch the device limit to enforce"
  group=$(make_group e2e-park "[\"$AWG31\"]")
  new_user grace "$group"
  uid=$U_ID
  mutate UserService/UpdateUser "{\"userId\":\"$uid\",\"deviceLimit\":2}" >/dev/null || die "could not set the device limit"
  add_device "$uid" "$AWG31" parka || die "CreateAwgDevice (first) failed"
  a=$D_ID
  add_device "$uid" "$AWG31" parkb || die "CreateAwgDevice (second) failed"
  b=$D_ID
  err=$(api DeviceService/CreateAwgDevice "$(jq -nc --arg u "$uid" --arg p "$AWG31" '{userId:$u, profileId:$p, platform:"linux", label:"third"}')" 2>&1) \
    && die "a third key was issued with a limit of 2: the places are not taken"
  grep -q device_limit <<<"$err" || die "a third key with a limit of 2: expected device_limit, got: $err"
  is_parked() { [ "$(panel_sql 'SELECT parked_at <> 0 FROM device WHERE id = ?' "$1")" = 1 ]; }
  not_parked() { [ "$(panel_sql 'SELECT parked_at FROM device WHERE id = ?' "$1")" = 0 ]; }
  park_marks() {
    echo "devices (id parked created seen connected): $(panel_sql 'SELECT id, parked_at, created_at, last_seen_at, last_connected_at FROM device WHERE user_id = ?' "$uid" | tr '\n' ';')"
    echo "node (stats gap blind): $(panel_sql 'SELECT stats_at, stats_gap_at, stats_blind_at FROM node WHERE id = ?' "$NODE_ID")"
    echo "inbound (enabled used blind): $(panel_sql 'SELECT i.enabled_at, t.used_at, t.blind_at FROM inbound i LEFT JOIN inbound_traffic t ON t.inbound_id = i.id WHERE i.profile_id = ?' "$AWG31")"
  }

  # ---- the first key connects once and goes away; the second stays in use
  start_awg_client pka cli10 "$WORK/dev-parka.conf" 3.1 "$cli10_GW:$AWG31_PORT" || die "the client of the first key did not start"
  local pa=$LAST_PID
  wait_for 40 "the first key to work" ping_ok "$cli10_PID" "$GW31" || die "the first key does not handshake"
  stop_pid "$pa"
  ta=$(date +%s)
  start_awg_client pkb cli11 "$WORK/dev-parkb.conf" 3.1 "$cli11_GW:$AWG31_PORT" || die "the client of the second key did not start"
  local pb=$LAST_PID
  wait_for 40 "the second key to work" ping_ok "$cli11_PID" "$GW31" || die "the second key does not handshake"
  : >"$WORK/park-beat.log"
  # a time is written for every answered ping: the second key's service without a break, to the end of the step
  spawn nsenter -t "$cli11_PID" -n -- bash -c 'while :; do ping -c1 -W1 "$0" >/dev/null 2>&1 && date +%s; sleep 1; done' "$GW31" >"$WORK/park-beat.log"
  local beat=$LAST_PID
  # the second key is as old as the first and was last counted 29 days ago: what keeps it from idling is what the node reports of it
  now=$(date +%s)
  panel_sql 'UPDATE device SET created_at = ?, last_seen_at = ?, last_connected_at = ? WHERE id = ?' $((now - 31 * 86400)) $((now - 31 * 86400)) $((now - 29 * 86400)) "$b"
  b_fresh() { [ "$(panel_sql 'SELECT last_connected_at >= ? FROM device WHERE id = ?' "$now" "$b")" = 1 ]; }
  wait_for 40 "the traffic of the second key to count as use" b_fresh || die "the panel did not move the last use of a device with traffic: $(park_marks)"
  # a node counts a peer as connected for 190 s after its handshake (internal/node/awg onlineWindow), and an open connection is a use:
  # moved back earlier, the marks of the first key would be written again by the next report
  gap=$((ta + 205 - $(date +%s)))
  [ "$gap" -le 0 ] || { say "waiting ${gap} s for the node to stop counting the first key as connected"; sleep "$gap"; }

  # ---- the first key goes idle, a third takes its place
  now=$(date +%s) old=$((now - 31 * 86400))
  panel_sql 'UPDATE node SET stats_gap_at = 0, stats_blind_at = 0 WHERE id = ?' "$NODE_ID"
  panel_sql 'UPDATE inbound SET enabled_at = 0 WHERE profile_id = ?' "$AWG31"
  awg_seen() { [ "$(panel_sql 'SELECT count(*) FROM inbound_traffic t JOIN inbound i ON i.id = t.inbound_id WHERE i.profile_id = ? AND t.used_at >= ?' "$AWG31" "$now")" = 1 ]; }
  wait_for 40 "traffic on the AmneziaWG inbound" awg_seen || die "no traffic is marked on the inbound: $(park_marks)"
  panel_sql 'UPDATE inbound_traffic SET blind_at = 0 WHERE inbound_id IN (SELECT id FROM inbound WHERE profile_id = ?)' "$AWG31"
  panel_sql 'UPDATE device SET created_at = ?, last_seen_at = ?, last_connected_at = ? WHERE id = ?' "$old" "$old" "$old" "$a"
  user_of "$uid" | jq -e --arg a "$a" --arg b "$b" '([.devices[] | select(.id == $a and .idle == true)] | length) == 1 and ([.devices[] | select(.id == $b and (.idle // false) == false)] | length) == 1' >/dev/null \
    || die "GetUser: want the first key idle and the second not: $(user_of "$uid" | jq -c '[.devices[] | {id, idle}]')"
  add_device "$uid" "$AWG31" parkc || die "no third key: the idle device still fills its place"
  c=$D_ID
  wait_for 30 "the idle key to be parked" is_parked "$a" || die "every place is taken and the idle key is not parked: $(park_marks)"
  not_parked "$b" && not_parked "$c" || die "a key in use or a new one was parked: $(park_marks)"
  # the new key answers: the node has the state that was built with the first one parked
  start_awg_client pkc cli10 "$WORK/dev-parkc.conf" 3.1 "$cli10_GW:$AWG31_PORT" || die "the client of the third key did not start"
  local pc=$LAST_PID
  wait_for 40 "the third key to work" ping_ok "$cli10_PID" "$GW31" || die "the third key does not handshake"
  stop_pid "$pc"
  start_awg_client pka2 cli10 "$WORK/dev-parka.conf" 3.1 "$cli10_GW:$AWG31_PORT" || die "the client of the parked key did not start"
  pa=$LAST_PID
  local sock=$AWG_SOCK
  for ((i = 0; i < 10; i++)); do
    ! ping_ok "$cli10_PID" "$GW31" || die "the parked key still passes traffic"
    sleep 1
  done
  alive "$pa" && [ "$(hs_of "$sock")" = 0 ] || die "the client of the parked key is gone or has a handshake: the node still has the key"
  is_parked "$a" || die "the parked key was released while every place was taken: $(park_marks)"
  not_parked "$b" && ping_ok "$cli11_PID" "$GW31" || die "the key in use stopped working when the idle one was parked: $(park_marks)"
  pass "limit 2: the idle key gave its place to a third, was parked and does not handshake; the key with traffic was not parked and works"

  # ---- a place is free again: the same key, the same file, still running
  tfree=$(date +%s)
  api UserService/RevokeDevice "{\"deviceId\":\"$c\"}" >/dev/null || die "RevokeDevice failed"
  wait_for 30 "the parked key to be released" not_parked "$a" || die "a place is free and the key stays parked: $(park_marks)"
  wait_for 100 "the released key to work" ping_ok "$cli10_PID" "$GW31" || die "the released key does not work with its old file: $(park_marks)"
  [ "$(hs_of "$sock")" -ge "$tfree" ] || die "the released key answers without a fresh handshake"
  gap=$(awk -v end="$(date +%s)" 'NR > 1 && $1 - p > g {g = $1 - p} {p = $1} END {if (NR == 0) g = 999; else if (end - p > g) g = end - p; print g + 0}' "$WORK/park-beat.log")
  [ "$gap" -le 5 ] || die "the key in use had no answer for ${gap} s while keys were parked and released"
  not_parked "$b" || die "the key in use is parked: $(park_marks)"
  pass "a freed place: the parked key works again with the file it had, and the key in use answered all along (longest gap ${gap} s)"

  stop_pid "$beat"
  stop_pid "$pa"
  stop_pid "$pb"
  mutate UserService/DeleteUsers "{\"userIds\":[\"$uid\"]}" >/dev/null || die "could not delete grace"
  api GroupService/DeleteGroup "{\"groupId\":\"$group\"}" >/dev/null || die "could not delete the parking group"
  mutate SubscriptionService/UpdateSubscriptionSettings "$(jq -nc --argjson s "$settings" \
    '{settings: ($s | .linkDeviceLimit = (.linkDeviceLimit // "LINK_DEVICE_LIMIT_TRACK") | .deviceIdleAfterDays = (.deviceIdleAfterDays // 30))}')" >/dev/null \
    || die "could not restore the device limit settings"
}

# ================================================================ a failed inbound is started again by the agent
# Three ways an inbound fails: its interface is deleted under it, another process holds its port, the agent dies inside its
# Apply. The last one needs the build of $FAULT_NODE (step 0): while the file crash-<inbound id> is in the state directory, the
# process exits with code 3 inside Apply of that inbound. There is no systemd here: the stand starts the agent again.
# What the node does NOW is read from GetNodeRuntime live_state and from a client's traffic; the panel's Inbound.state follows
# with the statistics and is only noted.
revive_live() { api NodeService/GetNodeRuntime "{\"nodeId\":\"$NODE_ID\"}" | jq -r --arg i "$1" '.nodes[0].inbounds[] | select(.inboundId == $i) | .liveState // ""'; }
revive_live_is() { [ "$(revive_live "$1")" = "$2" ]; }
revive_row() { api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -c --arg i "$1" '.inbounds[] | select(.id == $i) | {state, lastError}'; }
revive_state_is() { [ "$(revive_row "$1" | jq -r .state)" = "$2" ]; }
revive_err() { [[ $(revive_row "$1" | jq -r '.lastError // ""') == *"$2"* ]]; } # <inbound id> <text in its last error>
# node_partly <failed> <text> [inbound id]: the node page and the node list both say "works partly": so many of its servers are down,
# with this reason. The first statistics after a connection bring it, hence the wait.
node_partly() {
  node_partly_now() {
    api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | tee "$WORK/node.json" | jq -c .node >"$WORK/node-said.json" || return 1
    api NodeService/ListNodes '{}' | jq -c --arg n "$NODE_ID" '.nodes[] | select(.id == $n)' >>"$WORK/node-said.json" || return 1
    jq -se --arg f "$1" --arg e "$2" --arg i "${3:-}" 'length == 2 and all(.[]; .status == "NODE_STATUS_ONLINE" and .reason.code == "inbound_failed"
      and (.reason.params | .failed == $f and (.total | tonumber) > ($f | tonumber) and (.profile // "") != "" and (.error | contains($e)) and ($i == "" or .inbound == $i)))' "$WORK/node-said.json"
  }
  wait_for 60 "the node to say that $1 of its servers is down" node_partly_now "$@" || die "the node does not say that $1 of its servers is down ($2): $(jq -c '{status, reason}' "$WORK/node-said.json" | tr '\n' ' ')"
}
# node_well: neither the node page nor the node list says that a server of it is down
node_well() {
  node_well_now() {
    { api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -c .node && api NodeService/ListNodes '{}' | jq -c --arg n "$NODE_ID" '.nodes[] | select(.id == $n)'; } >"$WORK/node-said.json" || return 1
    jq -se 'length == 2 and all(.[]; .status == "NODE_STATUS_ONLINE" and .reason.code != "inbound_failed")' "$WORK/node-said.json"
  }
  wait_for 60 "the node to be well again" node_well_now || die "every server of the node runs and it still says: $(jq -c '{status, reason}' "$WORK/node-said.json" | tr '\n' ' ')"
  sleep 15 # the next statistics (every 10 s) say the same
  node_well_now >/dev/null || die "the node was well for a moment only: $(jq -c '{status, reason}' "$WORK/node-said.json" | tr '\n' ' ')"
  note "the node after the repair: $(jq -c '{status, reason: .reason.code}' "$WORK/node-said.json" | head -1)"
}
revive_start() { start_node; NODE_PID=$LAST_PID; }
# revive_crashed <seconds>: the agent dies within the time, and by the stand's file (exit 3), not by something of its own
revive_crashed() {
  local rc=0
  wait_for "$1" "the agent to die inside Apply" not_alive "$NODE_PID" || return 1
  wait "$NODE_PID" || rc=$?
  [ "$rc" = 3 ] || { say "the agent exited with code $rc, not the 3 of the stand's file"; return 1; }
}

m3_revive() {
  step "tunnels.3e a failed inbound is started again by the agent itself: a deleted interface, a port held by another process, crashes inside Apply"
  local group uid id31 id20 vid saved held el left ifc idx beat t0 gap src port profile inbound holder wgroup wuid gw out c31 c20
  [ -n "$FAULT_NODE" ] || die "step 0 built no agent with the crash switch"
  mk_ns cli12 198.18.67
  mk_ns cli13 198.18.68
  mk_ns cli14 198.18.69
  group=$(make_group e2e-revive "[\"$AWG31\",\"$AWG20\"]")
  new_user rhea "$group"
  uid=$U_ID
  add_device "$uid" "$AWG31" rev31 || die "CreateAwgDevice(3.1) failed"
  add_device "$uid" "$AWG20" rev20 || die "CreateAwgDevice(2.0) failed"
  start_awg_client rv31 cli12 "$WORK/dev-rev31.conf" 3.1 "$cli12_GW:$AWG31_PORT" || die "the 3.1 client did not start"
  c31=$LAST_PID
  start_awg_client rv20 cli13 "$WORK/dev-rev20.conf" 2.0 "$cli13_GW:$AWG20_PORT" || die "the 2.0 client did not start"
  c20=$LAST_PID
  revive_both() { ping_ok "$cli12_PID" "$GW31" && ping_ok "$cli13_PID" "$GW20"; }
  wait_for 40 "both tunnels" revive_both || die "the 3.1 and 2.0 clients do not both reach the node"

  saved=$NODE_BIN
  NODE_BIN=$FAULT_NODE
  restart_node
  wait_for 60 "both tunnels again" revive_both || die "the tunnels did not come back after the agent restarted on the build with the crash switch"
  id31=$(inbound_of "$AWG31" | jq -r .id) id20=$(inbound_of "$AWG20" | jq -r .id)
  vid=$(inbound_of "$PLAIN_ID" | jq -r .id) # the victim of the crashes: the plain Hysteria2 inbound, no neighbor of the checks below
  "$BIN/h3get" "https://127.0.0.1:$HY2_PLAIN/" >/dev/null 2>&1 || die "precondition: the plain Hysteria2 inbound does not answer on UDP $HY2_PLAIN"

  # ---- the first crash. The other checks run inside the 5 minute hold that follows: a restart of the agent would start it anew.
  stop_pid "$NODE_PID"
  : >"$NODE_STATE/crash-$vid"
  revive_start
  revive_crashed 60 || die "the agent did not go down inside Apply of the inbound with the crash file"
  jq -e --arg i "$vid" '.inbounds[$i]' "$NODE_STATE/applying-inbounds.json" >/dev/null || die "the agent left no apply mark of the inbound it died in"
  held=$(date +%s)
  revive_start
  wait_for 90 "crash_held at the panel" revive_err "$vid" crash_held: || die "after one crash the inbound is not held: $(revive_row "$vid")"
  node_partly 1 crash_held: "$vid"
  wait_for 60 "the neighbors after the crash" revive_both || die "the neighbors of the held inbound do not work"
  el=$(($(date +%s) - held))
  alive "$NODE_PID" && [ -z "$(ss -Hlun "sport = :$HY2_PLAIN")" ] || die "the held inbound listens on UDP $HY2_PLAIN, or the agent is gone"
  pass "one crash inside Apply: after the restart that inbound is held (crash_held, nothing on UDP $HY2_PLAIN) and both AWG neighbors pass traffic again $el s after the start"

  # ---- a) the interface of the 3.1 inbound is deleted under it; the 2.0 neighbor is pinged all the time
  ifc=mgawg$AWG31_PORT
  [ "$(inbound_of "$AWG31" | jq -r .port)" = "$AWG31_PORT" ] || die "the 3.1 inbound is not on UDP $AWG31_PORT: its interface would not be $ifc"
  idx=$(ip -o link show dev "$ifc" | cut -d: -f1)
  [ -n "$idx" ] || die "no interface $ifc for the 3.1 inbound"
  : >"$WORK/revive-beat.log"
  spawn nsenter -t "$cli13_PID" -n -- bash -c 'while :; do ping -c1 -W1 "$0" >/dev/null 2>&1 && date +%s; sleep 1; done' "$GW20" >"$WORK/revive-beat.log"
  beat=$LAST_PID
  wait_for 10 "the first answer to the 2.0 client" test -s "$WORK/revive-beat.log" || die "the 2.0 neighbor does not answer"
  t0=$(date +%s)
  ip link del "$ifc" || die "could not delete $ifc"
  revive_link() {
    local i
    i=$(ip -o link show dev "$ifc" 2>/dev/null | cut -d: -f1)
    [ -n "$i" ] && [ "$i" != "$idx" ] && [ -n "$(ss -Hlun "sport = :$AWG31_PORT")" ]
  }
  wait_for 90 "a new $ifc (the agent looks every 30 s)" revive_link || die "the deleted $ifc did not come back by itself: live_state $(revive_live "$id31"), $(grep -a "$id31" "$WORK/node.log" | tail -n 4 | cut -c1-240)"
  el=$(($(date +%s) - t0))
  wait_for 60 "the 3.1 client to get through again" ping_ok "$cli12_PID" "$GW31" || die "$ifc is back and the 3.1 client does not reach the node"
  src=$(who_from_retry "$cli12_PID" revive31)
  [ "$src" = "$DIRECT_SRC" ] || die "3.1 after the revival: the fake internet saw '$src', expected $DIRECT_SRC"
  wait_for 30 "live_state active" revive_live_is "$id31" active || die "3.1 works and its live_state is '$(revive_live "$id31")'"
  gap=$(awk -v end="$(date +%s)" 'NR > 1 && $1 - p > g {g = $1 - p} {p = $1} END {if (NR == 0) g = 999; else if (end - p > g) g = end - p; print g + 0}' "$WORK/revive-beat.log")
  [ "$gap" -le 5 ] || die "the 2.0 neighbor had no answer for ${gap} s while the 3.1 inbound was down"
  stop_pid "$beat"
  grep -aq "inbound_revive.*$id31" "$WORK/node.log" || die "the node log does not say that the agent started $id31 again"
  alive "$NODE_PID" || die "the agent is gone $(($(date +%s) - held)) s into the 5 minute hold"
  pass "ip link del $ifc: the agent made it again in $el s, the 3.1 client passes traffic (no panel action), the 2.0 neighbor answered all along (longest gap ${gap} s)"
  note "panel Inbound.state of the revived 3.1 inbound: $(revive_row "$id31")"

  # ---- b) another process holds the port of a plain WireGuard inbound. The key is made while the inbound works (a failed one
  # takes no new device); the inbound is then switched off, the port taken, and it is switched on.
  port=$(free_port udp)
  profile=$(make_profile awg e2e-revive-wg "$(awg_settings "$port" '.version = "wg" | del(.obfuscation)')")
  inbound=$(api ProfileService/CreateInbound "{\"profileId\":\"$profile\",\"nodeId\":\"$NODE_ID\"}" | jq -r .inbound.id)
  wait_for 90 "the WireGuard inbound ACTIVE" revive_state_is "$inbound" INBOUND_STATE_ACTIVE || die "the WireGuard inbound did not start: $(revive_row "$inbound")"
  wgroup=$(make_group e2e-revive-wg "[\"$profile\"]")
  new_user ramon "$wgroup"
  wuid=$U_ID
  add_device "$wuid" "$profile" revwg || die "CreateAwgDevice on the WireGuard profile failed"
  start_wg_client "$cli14_PID" mg3wg14 "$WORK/dev-revwg.conf" "$cli14_GW:$port" || die "the kernel WireGuard client did not take the .conf"
  gw=$(gw_of "$profile")
  wait_for 40 "a ping through the WireGuard tunnel" ping_ok "$cli14_PID" "$gw" || die "the WireGuard client cannot ping $gw"
  mutate ProfileService/UpdateInbound "{\"inboundId\":\"$inbound\",\"enabled\":false}" >/dev/null || die "could not switch the WireGuard inbound off"
  revive_free() { [ -z "$(ss -Hlun "sport = :$port")" ]; }
  wait_for 40 "UDP $port free" revive_free || die "the switched off inbound still holds UDP $port"
  spawn python3 -c 'import socket, sys, time; s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.bind(("0.0.0.0", int(sys.argv[1]))); time.sleep(900)' "$port"
  holder=$LAST_PID
  revive_held() { ss -Hlun "sport = :$port" | grep -q .; }
  wait_for 10 "the holder bound UDP $port" revive_held || die "the holder never bound UDP $port"
  mutate ProfileService/UpdateInbound "{\"inboundId\":\"$inbound\",\"enabled\":true}" >/dev/null || die "could not switch the WireGuard inbound on"
  wait_for 60 "'address already in use' at the panel" revive_err "$inbound" "address already in use" || die "the inbound on the held port: $(revive_row "$inbound")"
  wait_for 30 "live_state failed" revive_live_is "$inbound" failed || die "the inbound on the held port has live_state '$(revive_live "$inbound")'"
  sleep 35 # a try of the agent against the held port
  revive_live_is "$inbound" failed && alive "$holder" && alive "$NODE_PID" || die "with the port still held: live_state '$(revive_live "$inbound")', holder or agent gone"
  revive_both || die "a neighbor stopped working while the agent retried the held port"
  stop_pid "$holder"
  t0=$(date +%s) # the first tries are 30 s apart for two minutes, then 1, 2, 4 and 5 minutes: this release is inside the first two
  wait_for 100 "the inbound to start by itself" revive_live_is "$inbound" active || die "the port is free and the inbound did not start by itself: live_state '$(revive_live "$inbound")', $(grep -a "$inbound" "$WORK/node.log" | tail -n 4 | cut -c1-240)"
  el=$(($(date +%s) - t0))
  wait_for 60 "the WireGuard client to get through again" ping_ok "$cli14_PID" "$gw" || die "live_state is active and the WireGuard client gets nothing"
  src=$(who_from_retry "$cli14_PID" revivewg)
  [ "$src" = "$DIRECT_SRC" ] || die "WireGuard after the revival: the fake internet saw '$src'"
  alive "$NODE_PID" || die "the agent is gone $(($(date +%s) - held)) s into the 5 minute hold"
  pass "port held by another process: the inbound failed with 'address already in use', the neighbors worked; $el s after the port was freed it ran again and the client passed traffic, with nothing done on the panel"
  note "panel Inbound.state of the inbound that started by itself: $(revive_row "$inbound")"
  cns "$cli14_PID" ip link del mg3wg14 || die "could not remove the WireGuard client"
  mutate UserService/DeleteUsers "{\"userIds\":[\"$wuid\"]}" >/dev/null || die "could not delete ramon"
  api GroupService/DeleteGroup "{\"groupId\":\"$wgroup\"}" >/dev/null || die "could not delete the WireGuard group of this step"
  api ProfileService/DeleteInbound "{\"inboundId\":\"$inbound\"}" >/dev/null || die "DeleteInbound of the WireGuard inbound failed"
  api ProfileService/DeleteProfile "{\"profileId\":\"$profile\"}" >/dev/null || die "DeleteProfile of the WireGuard profile failed"
  revive_gone() { ! ip link show dev "mgawg$port" >/dev/null 2>&1 && revive_free; }
  wait_for 40 "the WireGuard inbound gone" revive_gone || die "mgawg$port or UDP $port is left after the inbound was deleted"

  # ---- c) the second half: when the hold ends the agent tries the inbound again, dies again, and then leaves it alone
  alive "$NODE_PID" || die "the agent is gone $(($(date +%s) - held)) s into the 5 minute hold"
  left=$((held + 360 - $(date +%s)))
  [ "$left" -gt 0 ] || left=1
  say "waiting up to $left s for the 5 minute hold to end and the agent to try again"
  revive_crashed "$left" || die "the agent did not try the held inbound again after the hold: $(revive_row "$vid")"
  el=$(($(date +%s) - held))
  [ "$el" -ge 299 ] || die "the agent tried the inbound again after $el s: the hold is 5 minutes"
  revive_start
  wait_for 90 "crash_stopped at the panel" revive_err "$vid" crash_stopped: || die "after two crashes: $(revive_row "$vid")"
  [ "$(jq -r --arg i "$vid" '[.crashes[$i][]] | max' "$NODE_STATE/inbound-crashes.json")" = 2 ] || die "the count file does not hold two crashes: $(cat "$NODE_STATE/inbound-crashes.json")"
  node_partly 1 crash_stopped: "$vid"
  wait_for 60 "the neighbors after the second crash" revive_both || die "the neighbors of the stopped inbound do not work"
  stop_pid "$NODE_PID" # one more start, the file still there: an Apply of the inbound would take the agent down
  revive_start
  wait_for 60 "the neighbors after the third start" revive_both || die "the neighbors do not work after one more restart"
  sleep 40 # a pass of the agent's own
  alive "$NODE_PID" && [ -z "$(ss -Hlun "sport = :$HY2_PLAIN")" ] && revive_err "$vid" crash_stopped: \
    || die "after one more restart the stopped inbound was tried again: $(revive_row "$vid")"
  pass "a second crash $el s after the first restart: crash_stopped; one more restart and a pass later the agent runs, the neighbors work and nothing listens on UDP $HY2_PLAIN"

  # ---- the restart command starts it again and ends the count
  rm -f "$NODE_STATE/crash-$vid"
  mutate_to out NodeService/RestartInbounds "{\"nodeId\":\"$NODE_ID\",\"inboundId\":\"$vid\"}" || die "RestartInbounds failed: $out"
  jq -e '.restarted == 1' <<<"$out" >/dev/null || die "RestartInbounds restarted: $out"
  wait_for 30 "the inbound to answer" "$BIN/h3get" "https://127.0.0.1:$HY2_PLAIN/" || die "after the restart command nothing answers on UDP $HY2_PLAIN"
  wait_for 30 "live_state active" revive_live_is "$vid" active || die "it answers and its live_state is '$(revive_live "$vid")'"
  ! grep -qF "$vid" "$NODE_STATE/inbound-crashes.json" 2>/dev/null || die "the count of the crashes is still there: $(cat "$NODE_STATE/inbound-crashes.json")"
  node_well
  pass "RestartInbounds: the stopped inbound runs and answers on UDP $HY2_PLAIN, its count of crashes is gone, the node says no more that it works partly"
  note "panel Inbound.state after the restart command: $(revive_row "$vid")"

  # ---- as before: the node on its own build, nothing of this step left
  stop_pid "$c31"
  stop_pid "$c20"
  mutate UserService/DeleteUsers "{\"userIds\":[\"$uid\"]}" >/dev/null || die "could not delete rhea"
  api GroupService/DeleteGroup "{\"groupId\":\"$group\"}" >/dev/null || die "could not delete the group of this step"
  wait_for 90 "every inbound ACTIVE" inbounds_active_all || die "inbounds after the step: $(revive_row "$vid") $(revive_row "$id31") $(revive_row "$id20")"
  NODE_BIN=$saved
  restart_node
}

# ================================================================ Mihomo
# mihomo_bin: the Mihomo core, built from the module source (never downloaded) and cached. `go install ...@version` is refused
# because the go.mod of mihomo has a replace directive, so the module is fetched into the module cache and built from a copy.
mihomo_bin() { # [version, default 1.19.33]
  local v=${1:-1.19.33} p src
  p=$M3_CACHE/mihomo-v$v
  if [ ! -x "$p" ]; then
    mkdir -p "$M3_CACHE"
    src=$(mktemp -d "$M3_CACHE/mihomo-build.XXXXXX")
    (
      cd "$WORK" && export GOFLAGS=-mod=mod GOTOOLCHAIN=auto
      go mod download "github.com/metacubex/mihomo@v$v" || exit 1
      cp -r "$(go list -m -f '{{.Dir}}' "github.com/metacubex/mihomo@v$v")/." "$src/" || exit 1
      chmod -R u+w "$src" && cd "$src" || exit 1
      go build -trimpath -ldflags "-X github.com/metacubex/mihomo/constant.Version=$v" -o "$src/mihomo" .
    ) >"$WORK/build-mihomo.log" 2>&1 && mv "$src/mihomo" "$p" || { rm -rf "$src"; return 1; }
    rm -rf "$src"
  fi
  echo "$p"
}
m3_mihomo() {
  step "tunnels.4 Mihomo: the YAML profile of the panel runs in a real mihomo, one proxy at a time"
  local mh code
  if ! mh=$(mihomo_bin); then
    tail -n 3 "$WORK/build-mihomo.log" 2>/dev/null
    note "mihomo v1.19.33 is not in $M3_CACHE and could not be built: the Mihomo steps are skipped"
    return 0
  fi
  # the user gets the hysteria2 profile as well, so the profile has all three kinds of proxy
  mutate GroupService/UpdateGroup "$(jq -nc --arg g "$AWG_GROUP" --arg a "$AWG31" --arg b "$AWG20" --arg c "$PROFILE_ID" '{groupId:$g, profileIds:{values:[$a,$b,$c]}}')" >/dev/null \
    || die "could not add the hysteria2 profile to carol's group"
  have_yaml() { curl -sk -m 15 -A 'mihomo/1.19.33' -D "$WORK/mh.hdr" "$CAROL_URL" -o "$WORK/mihomo.yaml" && grep -q '^proxies:' "$WORK/mihomo.yaml" && python3 -c "
import sys, yaml
d = yaml.safe_load(open('$WORK/mihomo.yaml'))
sys.exit(0 if len(d.get('proxies') or []) >= 3 else 1)"; }
  wait_for 40 "a Mihomo profile with three proxies" have_yaml || die "no usable Mihomo profile: $(head -c 300 "$WORK/mihomo.yaml" | redact)"
  grep -qi '^content-type: text/yaml' "$WORK/mh.hdr" || die "the Mihomo profile is not served as text/yaml: $(grep -i '^content-type' "$WORK/mh.hdr")"
  grep -qi '^profile-title:' "$WORK/mh.hdr" || die "the Mihomo response has no profile-title"
  # the file holds secrets: its keys join the redaction list
  python3 - "$WORK/mihomo.yaml" >"$WORK/mh.keys" <<'PY'
import sys, yaml
for p in yaml.safe_load(open(sys.argv[1]))["proxies"]:
    for k in ("private-key", "pre-shared-key", "password", "auth"):
        if p.get(k): print(p[k])
    for k in (p.get("amnezia-wg-option") or {}):
        if k == "header-protection-key": print(p["amnezia-wg-option"][k])
PY
  while read -r k; do SECRETS+=("$k"); done <"$WORK/mh.keys"; rm -f "$WORK/mh.keys"
  python3 - "$WORK/mihomo.yaml" <<'PY' || die "the Mihomo profile is not what the clients expect (names, groups, dns, rules)"
import sys, yaml
d = yaml.safe_load(open(sys.argv[1]))
names = [p["name"] for p in d["proxies"]]
assert len(set(names)) == len(names), "duplicate proxy names"
types = sorted(p["type"] for p in d["proxies"])
assert "wireguard" in types and "hysteria2" in types, types
assert any(p["type"] == "wireguard" and (p.get("amnezia-wg-option") or {}).get("version") == 3 for p in d["proxies"]), "no AWG 3.x proxy"
assert any(p["type"] == "wireguard" and "version" not in (p.get("amnezia-wg-option") or {"version": 0}) for p in d["proxies"]), "no AWG 2.0 proxy (amnezia-wg-option without version)"
g = d["proxy-groups"][0]
assert g["type"] == "select" and set(names) <= set(g["proxies"]), g
assert d["dns"]["enable"] and d["rules"] and d["rules"][-1].startswith("MATCH,"), "dns/rules"
PY
  mkdir -p "$WORK/mh-test"
  "$mh" -t -d "$WORK/mh-test" -f "$WORK/mihomo.yaml" >"$WORK/mihomo-t.log" 2>&1 || { redact <"$WORK/mihomo-t.log" | tail -n 5; die "mihomo -t rejects the profile the panel served"; }
  pass "the Mihomo profile: text/yaml, three proxies (hysteria2, AWG 3.x, AWG 2.0), one select group, dns and rules, and \`mihomo -t\` accepts it as served"

  # one proxy at a time through a real mihomo in a namespace of its own: the profile's own hosts are the node's
  # address (127.0.0.1 here), so they are replaced by the veth gateway; everything else stays as served
  mk_ns cli3 198.18.53
  local count i n name port
  count=$(python3 -c "import yaml; print(len(yaml.safe_load(open('$WORK/mihomo.yaml'))['proxies']))")
  for ((i = 0; i < count; i++)); do
    port=$((20000 + i))
    name=$(python3 - "$WORK/mihomo.yaml" "$i" "$WORK/mh-$i.yaml" "$cli3_GW" "$port" <<'PY'
import sys, yaml
src, i, out, gw, port = sys.argv[1], int(sys.argv[2]), sys.argv[3], sys.argv[4], int(sys.argv[5])
d = yaml.safe_load(open(src))
for p in d["proxies"]:
    p["server"] = gw
d.update({"mixed-port": port, "allow-lan": False, "mode": "rule", "log-level": "info"})
d["rules"] = ["MATCH," + d["proxies"][i]["name"]]
yaml.safe_dump(d, open(out, "w"), allow_unicode=True)
print(d["proxies"][i]["type"] + (":awg" + str((d["proxies"][i].get("amnezia-wg-option") or {}).get("version", "")) if d["proxies"][i]["type"] == "wireguard" else ""))
PY
)
    mkdir -p "$WORK/mh-$i"
    spawn nsenter -t "$cli3_PID" -n -- "$mh" -d "$WORK/mh-$i" -f "$WORK/mh-$i.yaml" >"$WORK/client-mihomo-$i.log" 2>&1
    MH=$LAST_PID
    mh_log=$WORK/client-mihomo-$i.log
    mh_ready() { grep -q listening "$mh_log"; }
    wait_for 15 "mihomo to listen" mh_ready || { tail -n 5 "$WORK/client-mihomo-$i.log" | redact; die "mihomo ($name) did not start"; }
    mh_src() { cns "$cli3_PID" curl -s -m 20 --socks5-hostname "127.0.0.1:$port" "http://$WHOAMI/mihomo$i" 2>/dev/null | tr -d '\n'; }
    code=""
    for ((n = 0; n < 6; n++)); do
      code=$(mh_src || true)
      [ "$code" = "$DIRECT_SRC" ] && break
      sleep 2
    done
    if [ "$code" != "$DIRECT_SRC" ]; then
      tail -n 8 "$mh_log" | redact
      die "mihomo through $name: the fake internet saw '$code', expected the node ($DIRECT_SRC)"
    fi
    say "mihomo proxy $i ($name): the fake internet sees the node"
    stop_pid "$MH"
  done
  pass "real mihomo ($(basename "$mh")): all $count proxies of the served profile (hysteria2 with hop and pin, AWG 3.x, AWG 2.0) pass traffic to the fake internet via the node"
}

# ================================================================ WARP
m3_warp() {
  step "tunnels.5 WARP: a fake peer plays Cloudflare, hysteria2 and AWG leave through it, a dead link fails closed"
  local fw_priv fw_pub wn_priv wn_pub
  fw_priv=$(wg genkey) fw_pub=$(wg pubkey <<<"$fw_priv")
  wn_priv=$(wg genkey) wn_pub=$(wg pubkey <<<"$wn_priv")
  SECRETS+=("$fw_priv" "$wn_priv")
  # the peer: kernel WireGuard in the inet namespace, one allowed address (the account's), the probes of the
  # node (any port-80 traffic that arrives through the tunnel) are answered by whoami as Cloudflare's trace
  cns "$inet_PID" ip link add wgfake type wireguard
  cns "$inet_PID" wg set wgfake private-key <(printf %s "$fw_priv") listen-port 2408 peer "$wn_pub" allowed-ips "$WARP_SRC/32"
  cns "$inet_PID" ip link set wgfake up
  cns "$inet_PID" ip route add "$WARP_SRC/32" dev wgfake
  cns "$inet_PID" sysctl -qw net.ipv4.conf.all.rp_filter=0
  cns "$inet_PID" nft -f - <<NFT
table ip mg3lab {
  chain pre {
    type nat hook prerouting priority dstnat; policy accept;
    iifname "wgfake" tcp dport 80 ip daddr != $WHOAMI dnat to $WHOAMI:80
  }
}
NFT

  # the hysteria2 and AWG profiles that leave through WARP, before the account exists: the agent must refuse to
  # start them (no silent fallback to a direct exit)
  local hp ap hport aport want
  hport=$(free_port udp) aport=$(free_port udp)
  hp=$(make_profile hysteria2 e2e-hy2-warp "$(echo "$SETTINGS" | jq -c --argjson p "$hport" '.tls_mode = "self_signed" | .port = $p | .hop = {from: 0, to: 0} | .egress = "warp"')")
  ap=$(make_profile awg e2e-awg-warp "$(awg_settings "$aport" '.egress = "warp"')")
  [ -n "$hp" ] && [ -n "$ap" ] || die "could not create the WARP profiles"
  HY2WARP=$hp AWGWARP=$ap
  want=$(($(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq '.inbounds | length') + 2))
  make_inbound "$hp"
  make_inbound "$ap"
  refused() { inbound_of "$1" | jq -e '.state == "INBOUND_STATE_FAILED" and (.lastError | test("warp"))'; }
  wait_for 60 "the hysteria2 egress=warp inbound to fail without an account" refused "$hp" || die "without a WARP account the hy2 inbound is: $(inbound_of "$hp" | jq -c '{state, lastError}')"
  wait_for 60 "the awg egress=warp inbound to fail without an account" refused "$ap" || die "without a WARP account the awg inbound is: $(inbound_of "$ap" | jq -c '{state, lastError}')"
  node_partly 2 warp
  pass "egress=warp without an account: both inbounds FAILED ($(inbound_of "$hp" | jq -r .lastError | head -c 60)), nothing falls back to a direct exit; the node works partly, on its page and in the list"

  # the account: an imported wgcf profile pointing at the fake peer
  local conf
  conf=$(printf '[Interface]\nPrivateKey = %s\nAddress = %s/32\nMTU = 1280\n\n[Peer]\nPublicKey = %s\nAllowedIPs = 0.0.0.0/0\nEndpoint = %s:2408\n' "$wn_priv" "$WARP_SRC" "$fw_pub" "$inet_IP")
  mutate WarpService/ImportWarp "$(jq -nc --arg n "$NODE_ID" --arg c "$conf" '{nodeId:$n, profileConf:$c}')" >"$WORK/warp-import.json" || die "ImportWarp failed"
  ! grep -qF "$wn_priv" "$WORK/warp-import.json" || die "the ImportWarp answer carries the private key"
  jq -e '.account.source == "WARP_SOURCE_IMPORTED" and .account.addressV4 == "'"$WARP_SRC"'/32"' "$WORK/warp-import.json" >/dev/null || die "ImportWarp answered: $(jq -c .account "$WORK/warp-import.json")"
  warp_up() { api WarpService/GetWarp "{\"nodeId\":\"$NODE_ID\"}" | jq -e '.health.state == "WARP_STATE_UP"'; }
  wait_for 120 "WARP UP" warp_up || die "WARP did not come up: $(api WarpService/GetWarp "{\"nodeId\":\"$NODE_ID\"}" | jq -c '{agentSupports, pendingApply, applyError, health: .health | {state, lastError, lastHandshakeUnix, probeCloudflareOk, probeOtherOk}}')"
  api WarpService/GetWarp "{\"nodeId\":\"$NODE_ID\"}" | jq -e '.agentSupports == true and .health.probeCloudflareOk == true and .health.probeOtherOk == true and .health.warpFlag == "on"' >/dev/null || die "GetWarp: the probes are not both green"
  ip -o link show mgwarp >/dev/null 2>&1 || die "no mgwarp link in the run's namespace"
  ip rule show | grep -q 'lookup 51820' || die "no ip rule into the WARP table"
  nft list table inet mistgate_warp >/dev/null 2>&1 || nft list table ip mistgate_warp >/dev/null 2>&1 || die "no nft table mistgate_warp"
  api NodeService/ListNodes '{}' | jq -e --arg n "$NODE_NAME" '.nodes[] | select(.name == $n) | .warp.state == "WARP_STATE_UP"' >/dev/null || die "the node list does not show WARP UP"
  pass "ImportWarp (private key not echoed): WARP UP, probe A warp=on and probe B ok, mgwarp, ip rule and nft table in place, the node list shows it"
  wait_for 90 "the WARP inbounds to start" inbounds_active_all || die "inbounds after the account: $(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -c '.inbounds[] | select(.state != "INBOUND_STATE_ACTIVE") | {protocol, state, lastError}')"
  node_well
  pass "with the account both refused inbounds run and the node says no more that it works partly"

  # users: bob leaves through WARP, dave directly (control), erin through AWG into WARP
  local g
  g=$(make_group e2e-warp "[\"$hp\"]")
  new_user bob "$g"
  BOB_URL=$U_URL
  g=$(make_group e2e-direct "[\"$PROFILE_ID\"]")
  new_user dave "$g"
  DAVE_URL=$U_URL
  g=$(make_group e2e-awgwarp "[\"$ap\"]")
  new_user erin "$g"
  ERIN=$U_ID
  sub_uri() { curl -sk -m 15 -A 'Happ/3.0' "$1" | base64 -d 2>/dev/null | grep -m1 '^hysteria2://'; }
  have_uri() { [ -n "$(sub_uri "$1")" ]; }
  wait_for 40 "bob's hysteria2 line" have_uri "$BOB_URL" || die "bob's subscription has no hysteria2 line"
  wait_for 40 "dave's hysteria2 line" have_uri "$DAVE_URL" || die "dave's subscription has no hysteria2 line"
  local bob_uri dave_uri
  bob_uri=$(sub_uri "$BOB_URL") dave_uri=$(sub_uri "$DAVE_URL")
  for u in "$bob_uri" "$dave_uri"; do
    SECRETS+=("$(URI=$u python3 -c 'import os; from urllib.parse import urlsplit, unquote; print(unquote(urlsplit(os.environ["URI"]).username or ""))')")
    SECRETS+=("$(URI=$u python3 -c 'import os; from urllib.parse import urlsplit, parse_qs; print(parse_qs(urlsplit(os.environ["URI"]).query).get("obfs-password", [""])[0])')")
  done
  BOB_SOCKS=$(free_port tcp) DAVE_SOCKS=$(free_port tcp)
  URI=$bob_uri start_client bob "$BOB_SOCKS" || { tail -n 8 "$WORK/client-bob.log" | redact; die "bob's hysteria2 client did not connect"; }
  BOB_C=$LAST_PID
  URI=$dave_uri start_client dave "$DAVE_SOCKS" || { tail -n 8 "$WORK/client-dave.log" | redact; die "dave's hysteria2 client did not connect"; }
  DAVE_C=$LAST_PID
  add_device "$ERIN" "$ap" erin || die "CreateAwgDevice for erin failed"
  mk_ns cli4 198.18.54
  start_awg_client erin cli4 "$WORK/dev-erin.conf" 3.1 "$cli4_GW:$aport" || { tail -n 8 "$WORK/client-awg-erin.log" | redact; die "erin's client did not start"; }
  ERIN_C=$LAST_PID
  GWE=$(gw_of "$ap")
  wait_for 40 "erin's tunnel" ping_ok "$cli4_PID" "$GWE" || die "erin's AWG client does not handshake"
  BOB_SRC=$(who_socks "$BOB_SOCKS" bob) DAVE_SRC=$(who_socks "$DAVE_SOCKS" dave) ERIN_SRC=$(who_from "$cli4_PID" erin)
  [ "$BOB_SRC" = "$WARP_SRC" ] || die "hysteria2 egress=warp: the fake internet saw '$BOB_SRC', expected the WARP address $WARP_SRC"
  [ "$DAVE_SRC" = "$DIRECT_SRC" ] || die "hysteria2 direct: the fake internet saw '$DAVE_SRC', expected the node $DIRECT_SRC"
  [ "$ERIN_SRC" = "$WARP_SRC" ] || die "AWG egress=warp: the fake internet saw '$ERIN_SRC', expected the WARP address $WARP_SRC"
  pass "exits: hysteria2 egress=warp -> $BOB_SRC (WARP), hysteria2 direct -> $DAVE_SRC (node), AWG egress=warp -> $ERIN_SRC (WARP)"

  # ---- fail closed: the link of the tunnel goes down
  ip link set mgwarp down
  T_DOWN=$(date +%s)
  sleep 2
  local b e d
  b=$(who_socks "$BOB_SOCKS" bob-down1) e=$(who_from "$cli4_PID" erin-down1) d=$(who_socks "$DAVE_SOCKS" dave-down1)
  [ -z "$b" ] || die "hysteria2 egress=warp with the link down: the fake internet still answered '$b'"
  [ -z "$e" ] || die "AWG egress=warp with the link down: the fake internet still answered '$e'"
  [ "$d" = "$DIRECT_SRC" ] || die "the direct hysteria2 profile broke with the WARP link down (saw '$d')"
  pass "link down: hysteria2 and AWG clients on egress=warp get nothing (no direct exit), the direct profile is unaffected"
  # ... and whatever else was asked meanwhile never left the node directly
  for ((i = 0; i < 3; i++)); do who_socks "$BOB_SOCKS" bob-down2 >/dev/null; who_from "$cli4_PID" erin-down2 >/dev/null; sleep 1; done
  local leaks
  leaks=$(awk '$3 ~ /^\/(bob|erin)/ && $2 != "'"$WARP_SRC"'" {print $3}' "$WORK/whoami.log" | wc -l)
  [ "$leaks" = 0 ] || die "$leaks request(s) of the WARP users reached the fake internet by another way than WARP: $(log_srcs bob) $(log_srcs erin)"
  # the link comes back: the manager (30 s health loop, re-assert after three failures) must restore the route on its own
  ip link set mgwarp up
  T_UP=$(date +%s)
  seen_down=""
  healed() {
    api WarpService/GetWarp "{\"nodeId\":\"$NODE_ID\"}" | jq -e '.health.state == "WARP_STATE_DOWN"' >/dev/null 2>&1 && seen_down=1
    [ "$(who_socks "$BOB_SOCKS" bob-heal)" = "$WARP_SRC" ]
  }
  wait_for 300 "the manager to restore the route after the link came back" healed || die "5 minutes after the link came back, egress=warp still fails closed: $(api WarpService/GetWarp "{\"nodeId\":\"$NODE_ID\"}" | jq -c '.health | {state, lastError}')"
  HEAL=$(($(date +%s) - T_UP))
  wait_for 30 "AWG egress=warp restored" sh -c "[ \"\$(nsenter -t $cli4_PID -n -- curl -s -m 8 http://$WHOAMI/erin-heal | tr -d '\n')\" = $WARP_SRC ]" || die "the AWG client's WARP exit did not come back"
  pass "link up again: the route came back on its own after ${HEAL} s (the panel saw the tunnel DOWN meanwhile: ${seen_down:-no, it healed between two health reports})"

  # ---- pause: the owner switches WARP off, nothing leaks, nothing is lost for good
  mutate WarpService/SetWarpEnabled "{\"nodeId\":\"$NODE_ID\",\"enabled\":false}" >/dev/null || die "SetWarpEnabled(false) failed"
  paused() { [ -z "$(who_socks "$BOB_SOCKS" bob-pause)" ] && ! ip -o link show mgwarp >/dev/null 2>&1; }
  wait_for 60 "the paused tunnel to cut the WARP users" paused || die "after the pause the WARP users still get through or the link is still there"
  [ -z "$(who_from "$cli4_PID" erin-pause)" ] || die "after the pause the AWG user of egress=warp still reaches the fake internet"
  [ "$(who_socks "$DAVE_SOCKS" dave-pause)" = "$DIRECT_SRC" ] || die "the direct profile broke when WARP was paused"
  api WarpService/GetWarp "{\"nodeId\":\"$NODE_ID\"}" | jq -e '.account != null and (.account.enabled // false) == false' >/dev/null || die "GetWarp does not show the pause"
  mutate WarpService/SetWarpEnabled "{\"nodeId\":\"$NODE_ID\",\"enabled\":true}" >/dev/null || die "SetWarpEnabled(true) failed"
  resumed() { [ "$(who_socks "$BOB_SOCKS" bob-resume)" = "$WARP_SRC" ] && [ "$(who_from "$cli4_PID" erin-resume)" = "$WARP_SRC" ]; }
  wait_for 120 "WARP to resume" resumed || die "WARP did not resume after SetWarpEnabled(true)"
  leaks=$(awk '$3 ~ /^\/(bob|erin)/ && $2 != "'"$WARP_SRC"'" {print $3}' "$WORK/whoami.log" | wc -l)
  [ "$leaks" = 0 ] || die "$leaks request(s) of the WARP users left the node by another way than WARP during the whole test"
  pass "pause: link removed, WARP users cut and nothing direct for them; resume: both exits are back; over the whole test no request of a WARP user reached the fake internet except through WARP"
  for p in "$BOB_C" "$DAVE_C"; do stop_pid "$p"; done
  stop_pid "$ERIN_C"
}

# ================================================================ an old node
m3_compat() {
  step "tunnels compatibility: a node that cannot do awg/1 or warp/1 is never sent either"
  local port ap in err
  port=$(free_port udp)
  ap=$(make_profile awg e2e-awg-old "$(awg_settings "$port")")
  [ -n "$ap" ] || die "CreateProfile(awg) failed on a panel with an old node"
  make_inbound "$ap"
  old_refused() { inbound_of "$ap" | jq -e '.state == "INBOUND_STATE_FAILED" and (.lastError | startswith("agent_too_old"))'; }
  wait_for 60 "the awg inbound on the old node to be refused" old_refused || die "the awg inbound on an old node is: $(inbound_of "$ap" | jq -c '{state, lastError}')"
  node_online || die "the old node is not ONLINE after an awg inbound was added"
  api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -e '[.inbounds[] | select(.protocol == "hysteria2")] | all(.state == "INBOUND_STATE_ACTIVE")' >/dev/null || die "the hysteria2 inbounds of the old node are no longer ACTIVE"
  ! grep -qi 'awg' "$WORK/node.log" || die "the old node's log mentions awg: it was sent something: $(grep -i awg "$WORK/node.log" | head -2)"
  pass "old node: the awg inbound is FAILED with agent_too_old ($(inbound_of "$ap" | jq -r .lastError | cut -d: -f1)), the node stays ONLINE, hysteria2 untouched, nothing awg in the node's log"
  g=$(make_group e2e-old "[\"$ap\"]")
  new_user olga "$g"
  err=$(api DeviceService/CreateAwgDevice "$(jq -nc --arg u "$U_ID" --arg p "$ap" '{userId:$u, profileId:$p, platform:"linux", label:"x"}')" 2>&1) && die "CreateAwgDevice succeeded against a node that cannot run awg"
  grep -qi 'failed_precondition' <<<"$err" || die "CreateAwgDevice on an old node: expected failed_precondition, got: $err"
  local tos
  tos=$(api WarpService/GetWarp "{\"nodeId\":\"$NODE_ID\"}" | jq -r .tosUrl)
  mutate_to err WarpService/RegisterWarp "{\"nodeId\":\"$NODE_ID\",\"acceptTos\":true,\"tosUrlShown\":\"$tos\"}" && die "RegisterWarp succeeded for an agent that cannot run warp/1"
  grep -qi 'failed_precondition' <<<"$err" || die "RegisterWarp on an old node: expected failed_precondition, got: $err"
  # a well-formed profile (random keys, an address of the benchmark range): the refusal must be about the agent
  local conf
  conf=$(printf '[Interface]\nPrivateKey = %s\nAddress = 172.16.0.2/32\n\n[Peer]\nPublicKey = %s\nEndpoint = 198.18.0.1:2408\n' "$(openssl rand -base64 32)" "$(openssl rand -base64 32)")
  mutate_to err WarpService/ImportWarp "$(jq -nc --arg n "$NODE_ID" --arg c "$conf" '{nodeId:$n, profileConf:$c}')" && die "ImportWarp succeeded for an agent that cannot run warp/1"
  grep -qi 'failed_precondition' <<<"$err" || die "ImportWarp on an old node: expected failed_precondition, got: $err"
  api WarpService/GetWarp "{\"nodeId\":\"$NODE_ID\"}" | jq -e '(.agentSupports // false) == false and (.account == null)' >/dev/null || die "GetWarp on an old node: $(api WarpService/GetWarp "{\"nodeId\":\"$NODE_ID\"}" | jq -c .)"
  pass "old node: CreateAwgDevice and RegisterWarp are refused (failed_precondition), ImportWarp is refused, GetWarp says agentSupports=false and holds no account"
}

# ================================================================ VLESS
# xray_bin: the xray client, built from the module the node embeds (github.com/xtls/xray-core/main at the version in
# go.mod, through the Go proxy) and cached. With an argument: that module version or commit (the old clients of m3_vless_oldclients)
xray_bin() {
  local ver=${1:-} p tmp
  [ -n "$ver" ] || ver=$(sed -n 's|^[[:space:]]*github.com/xtls/xray-core \(v[^ ]*\).*|\1|p' "$REPO/go.mod" | head -1)
  [ -n "$ver" ] || die "no xray-core version in go.mod"
  p=$M3_CACHE/xray-$ver
  if [ ! -x "$p" ]; then
    mkdir -p "$M3_CACHE"
    tmp=$(mktemp -d "$M3_CACHE/xray-build.XXXXXX")
    (cd "$WORK" && GOBIN=$tmp GOFLAGS=-mod=mod GOTOOLCHAIN=auto go install "github.com/xtls/xray-core/main@$ver") >"$WORK/build-xray.log" 2>&1 \
      && mv "$tmp/main" "$p" || { tail -n 5 "$WORK/build-xray.log"; rm -rf "$tmp"; die "building xray-core $ver failed"; }
    rm -rf "$tmp"
  fi
  echo "$p"
}

# hello_kex <user id>: "<pq> <classic> <unknown>", the sums over the user's devices of the ClientHello counts the nodes keep per
# key (vless-hello-kex/1, UserService/GetUserConnection helloKex): an X25519MLKEM768 share before any X25519 share, a hello
# without it, a hello that could not be read. The counts leave the node with the next stats batch (10 s).
hello_kex() {
  api UserService/GetUserConnection "{\"userId\":\"$1\",\"hours\":1}" \
    | jq -r '[.helloKex[]?] | "\(map(.helloPq // 0) | add // 0) \(map(.helloClassic // 0) | add // 0) \(map(.helloUnknown // 0) | add // 0)"'
}

# write_vless2xray: $WORK/vless2xray.py <vless:// uri> <socks port> <out file> makes an xray client config (a socks inbound and
# one VLESS outbound) from a subscription line and prints "<label> <uuid>" (label: tcp, xhttp-<mode>)
write_vless2xray() {
  cat >"$WORK/vless2xray.py" <<'PY'
import hashlib, json, socket, ssl, sys
from urllib.parse import urlsplit, parse_qs, unquote
u = urlsplit(sys.argv[1])
q = {k: v[0] for k, v in parse_qs(u.query).items()}
assert u.scheme == "vless" and q["encryption"] == "none" and q["security"] in ("reality", "tls"), q
uuid = unquote(u.username)
user = {"id": uuid, "encryption": "none"}
if q.get("flow"):
    user["flow"] = q["flow"]
address, port, prefix = u.hostname, u.port, ""
if q["security"] == "reality":
    stream = {"network": q["type"], "security": "reality", "realitySettings": {
        "serverName": q["sni"], "fingerprint": q["fp"], "publicKey": q["pbk"], "shortId": q["sid"], "spiderX": q.get("spx", "")}}
else:
    # The TLS profiles of this run sit behind a "CDN" that is the node itself: the line names the CDN (host = sni = cdn.edge.test,
    # the CDN port), the client dials the node instead and trusts the node's self-signed certificate by its pin.
    assert q["sni"] == q["host"] == u.hostname == "cdn.edge.test", (q["sni"], q.get("host"), u.hostname)
    address, prefix = "127.0.0.1", "tls-"
    ctx = ssl.create_default_context()
    ctx.check_hostname, ctx.verify_mode = False, ssl.CERT_NONE
    with socket.create_connection((address, port), timeout=10) as raw, ctx.wrap_socket(raw, server_hostname=q["sni"]) as tls:
        pin = hashlib.sha256(tls.getpeercert(binary_form=True)).hexdigest()
    stream = {"network": q["type"], "security": "tls", "tlsSettings": {
        "serverName": q["sni"], "fingerprint": q["fp"], "pinnedPeerCertSha256": pin}}
label = "tcp"
if q["type"] == "xhttp":
    x = {"path": q["path"], "mode": q.get("mode", "auto")}
    if q.get("host"):
        x["host"] = q["host"]
    if q.get("extra"):
        x["extra"] = json.loads(q["extra"])
    stream["xhttpSettings"] = x
    label = prefix + "xhttp-" + x["mode"]
elif q["type"] == "ws":
    assert q["security"] == "tls", q
    stream["wsSettings"] = {"path": q["path"], "host": q["host"]}
    label = "tls-ws"
else:
    assert q["type"] == "tcp", q["type"]
conf = {"log": {"loglevel": "warning"},
        "inbounds": [{"listen": "127.0.0.1", "port": int(sys.argv[2]), "protocol": "socks", "settings": {"auth": "noauth", "udp": False}}],
        "outbounds": [{"protocol": "vless", "settings": {"vnext": [{"address": address, "port": port, "users": [user]}]}, "streamSettings": stream}]}
json.dump(conf, open(sys.argv[3], "w"))
print(label, uuid)
PY
}

# vless_settings <port> <transport> <server name> [jq filter]: the default settings of a vless profile that uses the local target
# (another site: the default target kind is the node's own site, which needs a domain and Let's Encrypt, neither of which this node has)
vless_settings() {
  api ProfileService/ListProtocols '{}' | jq -c --argjson p "$1" --arg t "$2" --arg sn "$3" --arg target "127.0.0.1:$TD_PORT" \
    ".protocols[] | select(.id == \"vless\") | .defaultSettingsJson | fromjson
     | .port = \$p | .transport = \$t | .reality.target_kind = \"site\" | .reality.target = \$target | .reality.server_names = [\$sn] | ${4:-.}"
}
# vless_tls_settings <port> <transport> [jq filter]: a TLS profile behind a CDN. The origin certificate is self-signed (allowed only
# with a CDN host); the CDN host names the "CDN" that the clients dial, and its port is the inbound port because the "CDN" is the node
vless_tls_settings() {
  api ProfileService/ListProtocols '{}' | jq -c --argjson p "$1" --arg t "$2" \
    ".protocols[] | select(.id == \"vless\") | .defaultSettingsJson | fromjson
     | .port = \$p | .transport = \$t | .security = \"tls\" | .tls_mode = \"self_signed\" | .sni = \"origin.edge.test\"
     | .cdn = {host: \"cdn.edge.test\", port: \$p} | ${3:-.}"
}
# vl_get <socks port> <path> [curl args]: prints "<http code> <seconds>" of a GET to the fake internet through a client
vl_get() {
  local p=$1 path=$2
  shift 2
  curl -s -o /dev/null -m "${VL_T:-90}" -w '%{http_code} %{time_total}' --socks5-hostname "127.0.0.1:$p" "$@" "http://$WHOAMI/$path" 2>/dev/null || true
}
listening() { [ -n "$(ss -Hltn "sport = :$1")" ]; }

# start_xray <label> <conf> <socks port>: LAST_PID; 0 once the socks port listens
start_xray() {
  spawn "$XRAY" run -c "$2" >"$WORK/client-xray-$1.log" 2>&1
  wait_for 15 "xray ($1) to listen" listening "$3" && alive "$LAST_PID"
}

# restart_node: stop the agent and start it again (with NODE_SSL_CERT_FILE if set); returns once the panel shows the node
# online and every inbound ACTIVE
restart_node() {
  stop_pid "$NODE_PID"
  start_node
  NODE_PID=$LAST_PID
  wait_for 60 "the node ONLINE again" node_online || die "the node did not come back after its agent restarted (status: $(node_status))"
  sleep 3 # the panel may still show the states from before the restart
  wait_for 90 "every inbound ACTIVE again" inbounds_active_all \
    || die "inbounds after the agent restart: $(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -c '.inbounds[] | select(.state != "INBOUND_STATE_ACTIVE") | {protocol, state, lastError}')"
}

m3_vless() {
  step "tunnels.6 VLESS: REALITY over XHTTP and RAW+Vision behind a local TLS 1.3 target, XHTTP and WebSocket over TLS behind a CDN that is the node itself, real xray and mihomo clients"
  local td_pid i l
  XRAY=$(xray_bin)

  # ---- the REALITY target, and a node agent that trusts it. REALITY's own handshake to its target verifies the target's
  # certificate against the system roots; with an untrusted target the measurement of the post-handshake records fails at once
  # and the first-handshake delay of design/vless.md (REALITY first connections) would not show.
  TD_PORT=$(free_port tcp)
  spawn "$BIN/tlsdest" -listen "127.0.0.1:$TD_PORT" -names www.example.com,www.example.net,www.example.org -cert "$WORK/tlsdest.pem" >"$WORK/tlsdest.out.log" 2>&1
  td_pid=$LAST_PID
  wait_for 10 "the REALITY target" listening "$TD_PORT" && alive "$td_pid" || die "tlsdest did not start: $(cat "$WORK/tlsdest.out.log")"
  [ -s "$WORK/tlsdest.pem" ] || die "tlsdest wrote no certificate"
  cat /etc/ssl/certs/ca-certificates.crt "$WORK/tlsdest.pem" >"$WORK/node-ca.pem" 2>/dev/null || cp "$WORK/tlsdest.pem" "$WORK/node-ca.pem"
  NODE_SSL_CERT_FILE=$WORK/node-ca.pem
  restart_node
  pass "REALITY target tlsdest on 127.0.0.1:$TD_PORT (TLS 1.3, X25519MLKEM768); the node agent restarted with a trust file that holds its certificate"
  # the panel is the only sender of the TCP port check here (one node, on the panel's host): it needs the same trust file
  PANEL_SSL_CERT_FILE=$WORK/node-ca.pem
  stop_pid "$PANEL_PID"
  start_panel
  wait_for 90 "the node ONLINE at the restarted panel" node_online || die "the node did not come back after the panel restart (status: $(node_status))"
  sleep 3
  wait_for 90 "every inbound ACTIVE again" inbounds_active_all || die "inbounds after the panel restart: $(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -c '.inbounds[] | select(.state != "INBOUND_STATE_ACTIVE") | {protocol, state, lastError}')"

  # ---- six inbounds. REALITY: XHTTP, RAW + Vision, XHTTP packet-up with another padding and fingerprint. TLS, each with a CDN
  # host and a self-signed origin (the e2e node has no ACME name and no public name; the "CDN" is the node itself, the client
  # dials the node and pins its certificate): XHTTP with the default mode (packet-up behind a CDN), XHTTP stream-up, WebSocket
  local px pt pp tp ts tw want vports
  px=$(make_profile vless e2e-vless-xhttp "$(vless_settings "$(free_port tcp)" xhttp www.example.com)")
  pt=$(make_profile vless e2e-vless-tcp "$(vless_settings "$(free_port tcp)" tcp www.example.net)")
  pp=$(make_profile vless e2e-vless-packetup "$(vless_settings "$(free_port tcp)" xhttp www.example.org \
    '.xhttp.mode = "packet-up" | .xhttp.x_padding_bytes = "200-400" | .reality.fingerprint = "firefox"')")
  tp=$(make_profile vless e2e-vless-tls-cdn "$(vless_tls_settings "$(free_port tcp)" xhttp)")
  ts=$(make_profile vless e2e-vless-tls-streamup "$(vless_tls_settings "$(free_port tcp)" xhttp '.xhttp.mode = "stream-up"')")
  tw=$(make_profile vless e2e-vless-tls-ws "$(vless_tls_settings "$(free_port tcp)" ws)")
  for i in "$px" "$pt" "$pp" "$tp" "$ts" "$tw"; do [ -n "$i" ] && [ "$i" != null ] || die "CreateProfile(vless) returned no id"; done
  VL_XHTTP=$px VL_TCP=$pt VL_WS=$tw # (m3_json builds a profile document out of these)
  want=$(($(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq '.inbounds | length') + 6))
  for i in "$px" "$pt" "$pp" "$tp" "$ts" "$tw"; do make_inbound "$i"; done
  wait_for 90 "the six vless inbounds ACTIVE" inbounds_active "$want" \
    || die "vless inbounds did not become ACTIVE: $(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -c '.inbounds[] | select(.protocol == "vless") | {port, state, lastError}')"
  T_ACTIVE=$(date +%s.%N)
  vports=$(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -r '[.inbounds[] | select(.protocol == "vless") | .port] | sort | map(tostring) | join(" ")')
  for i in $vports; do listening "$i" || die "nothing listens on TCP $i"; done
  ! grep -q 'REALITY target probe warning' "$WORK/node.log" || die "the node's probe of the REALITY target warns: $(grep 'REALITY target probe warning' "$WORK/node.log" | head -1)"
  pass "six vless inbounds ACTIVE on TCP $vports; the node's probe of the target found TLS 1.3 with X25519MLKEM768 (no warning)"

  # ---- Check ports, the TCP half (design/vless.md §7.4, R4.1). The panel sits on the node's host, so it answers (error_code
  # same_host, as for UDP) and stores nothing. The e2e node has no ACME name, so there is no port 80 row; a REALITY port that
  # forwards to a site with a valid chain, and the Hysteria2 site (self-signed, matched by the pin the node reported), are "ours".
  local pc tcp_rows
  mutate_to pc NodeService/CheckPorts "{\"nodeId\":\"$NODE_ID\"}" || die "CheckPorts failed: $pc"
  jq -e '[.tcp[] | select(.port == 80)] | length == 0' <<<"$pc" >/dev/null || die "a port 80 row on a node without an ACME name: $(jq -c .tcp <<<"$pc")"
  jq -e '[.tcp[] | select(.role == "site" and .port == 443 and .verdict == "ours")] | length == 1' <<<"$pc" >/dev/null \
    || die "the Hysteria2 site on TCP 443 is not ours: $(jq -c .tcp <<<"$pc")"
  for i in $vports; do
    jq -e --argjson p "$i" '[.tcp[] | select(.role == "vless" and .port == $p and .verdict == "ours")] | length == 1' <<<"$pc" >/dev/null \
      || die "VLESS TCP $i is not ours in the port check: $(jq -c .tcp <<<"$pc")"
  done
  tcp_rows=$(jq -r '[.tcp[] | "\(.port) \(.role) \(.verdict)"] | join(", ")' <<<"$pc")
  pass "Check ports (TCP): $tcp_rows"

  # a VLESS inbound on 443 takes the Hysteria2 site's port: the site row goes, the VLESS row says what answers
  local pv iv
  pv=$(make_profile vless e2e-vless-443 "$(vless_settings 443 xhttp www.example.net)")
  [ -n "$pv" ] && [ "$pv" != null ] || die "CreateProfile(vless on 443) returned no id"
  make_inbound "$pv"
  wait_for 60 "the VLESS inbound on 443 ACTIVE" inbounds_active_all || die "the VLESS inbound on 443 did not become ACTIVE"
  iv=$(inbound_of "$pv" | jq -r .state)
  [ "$iv" = INBOUND_STATE_ACTIVE ] || die "the VLESS inbound on 443 is $iv"
  mutate_to pc NodeService/CheckPorts "{\"nodeId\":\"$NODE_ID\"}" || die "CheckPorts failed: $pc"
  jq -e '[.tcp[] | select(.port == 443)] | length == 1 and .[0].role == "vless" and .[0].verdict == "ours"' <<<"$pc" >/dev/null \
    || die "with VLESS on 443 the row is not a vless row that is ours: $(jq -c .tcp <<<"$pc")"
  pass "Check ports (TCP): VLESS on 443 claims the site port and answers (443 vless ours, no site row)"
  api ProfileService/DeleteInbound "{\"inboundId\":\"$(inbound_of "$pv" | jq -r .id)\"}" >/dev/null || die "DeleteInbound of the 443 inbound failed"
  wait_for 60 "the six vless inbounds ACTIVE after the 443 inbound is gone" inbounds_active "$want" || die "inbounds after deleting the 443 inbound: $(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -c '.inbounds[] | {protocol, port, state}')"

  # ---- a user and the Happ subscription: six vless:// lines
  local vera vera_url lines
  new_user vera "$(make_group e2e-vless "[\"$px\",\"$pt\",\"$pp\",\"$tp\",\"$ts\",\"$tw\"]")"
  vera=$U_ID vera_url=$U_URL
  vless_lines() { curl -sk -m 15 -A 'Happ/3.0' -D "$WORK/vless-sub.hdr" "$vera_url" | base64 -d 2>/dev/null | grep '^vless://' || true; }
  six_lines() { [ "$(vless_lines | wc -l)" = 6 ]; }
  wait_for 40 "six vless:// lines in the Happ subscription" six_lines || die "the Happ subscription has $(vless_lines | wc -l) vless:// lines, want 6"
  grep -q '^HTTP/[0-9.]* 200' "$WORK/vless-sub.hdr" || die "the Happ fetch is not 200"
  lines=$(vless_lines)
  [ "$(curl -sk -m 15 -A 'Happ/3.0' "$vera_url" | base64 -d 2>/dev/null | grep -c '^hysteria2://' || true)" = 0 ] || die "the VLESS-only user has a hysteria2 line"
  [ "$(grep -o '^vless://[^@]*' <<<"$lines" | sort -u | wc -l)" = 1 ] || die "the six lines do not carry one user id (one credential per device)"
  write_vless2xray
  local -A port conf pid
  local label uuid sp
  while IFS= read -r l; do
    sp=$(free_port tcp)
    read -r label uuid < <(python3 "$WORK/vless2xray.py" "$l" "$sp" "$WORK/xray-c$sp.json") || die "cannot convert a vless:// line to an xray config"
    SECRETS+=("$uuid")
    port[$label]=$sp conf[$label]=$WORK/xray-c$sp.json
  done <<<"$lines"
  [ "${#port[@]}" = 6 ] && [ -n "${port[tcp]:-}" ] && [ -n "${port[xhttp-auto]:-}" ] && [ -n "${port[xhttp-packet-up]:-}" ] \
    && [ -n "${port[tls-xhttp-packet-up]:-}" ] && [ -n "${port[tls-xhttp-stream-up]:-}" ] && [ -n "${port[tls-ws]:-}" ] \
    || die "the lines are not xhttp (auto), tcp, xhttp (packet-up) and the three TLS ones (xhttp default = packet-up, stream-up, ws): ${!port[*]}"
  grep 'type=tcp' <<<"$lines" | grep -q 'flow=xtls-rprx-vision' || die "the tcp line carries no Vision flow"
  [ "$(grep -c 'security=tls' <<<"$lines")" = 3 ] || die "want three TLS lines"
  ! grep 'security=tls' <<<"$lines" | grep -q 'flow=\|pbk=\|sid=' || die "a TLS line carries REALITY or flow parameters"
  pass "Happ subscription: 200, six vless:// lines (${!port[*]}), one user id, no other protocol; the TLS lines name the CDN (host = sni = cdn.edge.test) and the XHTTP one defaults to packet-up; converted to xray client configs"

  # ---- real xray clients; the first request of each (REALITY measures its target once per inbound), then 20 MB each
  local rlabels=(xhttp-auto tcp xhttp-packet-up) tlabels=(tls-xhttp-packet-up tls-xhttp-stream-up tls-ws)
  local labels=("${rlabels[@]}" "${tlabels[@]}")
  for l in "${labels[@]}"; do
    start_xray "$l" "${conf[$l]}" "${port[$l]}" || { tail -n 8 "$WORK/client-xray-$l.log" | redact; die "the xray client ($l) did not start"; }
    pid[$l]=$LAST_PID
  done
  local -A first
  local out src
  for l in "${labels[@]}"; do
    out=$(VL_T=60 vl_get "${port[$l]}" "vless-first-$l")
    first[$l]=${out#* }
    [ "${out%% *}" = 200 ] || { tail -n 8 "$WORK/client-xray-$l.log" | redact; die "the first request through $l failed: '$out'"; }
    src=$(curl -s -m 15 --socks5-hostname "127.0.0.1:${port[$l]}" "http://$WHOAMI/vless-who-$l" | tr -d '\n')
    [ "$src" = "$DIRECT_SRC" ] || die "vless $l: the fake internet saw '$src', expected the node $DIRECT_SRC"
  done
  say "first request through each client: xhttp ${first[xhttp-auto]} s, tcp ${first[tcp]} s, packet-up ${first[xhttp-packet-up]} s, tls packet-up ${first[tls-xhttp-packet-up]} s, tls stream-up ${first[tls-xhttp-stream-up]} s, tls ws ${first[tls-ws]} s (the first began $(python3 -c "print(round($(date +%s.%N) - $T_ACTIVE, 1))") s after the panel showed the inbounds ACTIVE)"
  pass "six xray clients connect through the node, and the fake internet sees the node ($DIRECT_SRC) from each"

  local before got delta ratio peak rss
  peak=$(vmrss_mb "$NODE_PID")
  sleep 11 # the stats batch of the small requests above must arrive before the baselines are read
  for l in "${labels[@]}"; do
    before=$(used_of "$vera")
    out=$(VL_T=120 vl_get "${port[$l]}" bytes/20000000 -w '%{size_download} %{time_total}')
    got=${out%% *}
    [ "$got" = 20000000 ] || die "20 MB through $l: got '$out'"
    vl_followed() { [ "$(used_of "$vera")" -ge $((before + 19000000)) ]; }
    wait_for 40 "usedBytes to follow the $l transfer" vl_followed || die "the panel shows $(($(used_of "$vera") - before)) bytes for a 20 MB transfer through $l"
    sleep 11 # one more stats cycle: a number that is still growing would be a double count
    delta=$(($(used_of "$vera") - before))
    ratio=$(python3 -c "print(round($delta / 20000000, 4))")
    python3 -c "import sys; sys.exit(0 if 0.95 <= $ratio <= 1.10 else 1)" || die "$l: the panel counted $delta bytes for 20000000 moved (ratio $ratio, want 0.95-1.10)"
    rss=$(vmrss_mb "$NODE_PID")
    python3 -c "import sys; sys.exit(0 if $rss > $peak else 1)" && peak=$rss
    pass "$l: 20 MB through the node in ${out#* } s, the panel counted $delta bytes (ratio $ratio)"
  done

  # ---- the node counted the key exchange of the ClientHellos of the three REALITY xray clients (vless-hello-kex/1): this xray
  # (chrome and firefox fingerprints of its uTLS) offers an X25519MLKEM768 share before X25519, so every hello is pq; the TLS
  # profiles end in the node's own TLS front and count nothing
  local hk_pq hk_classic hk_unknown
  hk_pq_seen() { read -r hk_pq hk_classic hk_unknown < <(hello_kex "$vera"); [ "$hk_pq" -ge 3 ]; }
  wait_for 40 "the node's hello counters for the xray clients (pq >= 3)" hk_pq_seen \
    || die "the panel counted pq $hk_pq, classic $hk_classic, unknown $hk_unknown ClientHellos of the REALITY xray clients (want pq >= 3): $(api UserService/GetUserConnection "{\"userId\":\"$vera\",\"hours\":1}" | jq -c '[.helloKex[]? | {deviceId, helloPq, helloClassic, helloUnknown}]')"
  [ "$hk_classic" = 0 ] || die "the panel counted $hk_classic classic ClientHellos for xray clients with the chrome and firefox fingerprints (pq $hk_pq)"
  pass "hello key exchange (vless-hello-kex/1): after the xray clients' traffic over REALITY XHTTP, RAW+Vision and packet-up the panel has pq=$hk_pq classic=$hk_classic unknown=$hk_unknown for the user"

  # ---- disable: the running downloads die and new connections are refused; enable restores
  local -A dl dead
  local t_off t_gone kicks="" ndead=0 egress_open
  # the node's connections to the fake internet: the kick is seen here at once, while a curl at --limit-rate keeps draining
  # the socket buffers of the client chain (some MB) for several more seconds
  egress_open() { ss -Htn state established dst "$WHOAMI" | wc -l; }
  for l in "${labels[@]}"; do
    curl -s --limit-rate 1M -o "$WORK/vless-long-$l.bin" -m 120 --socks5-hostname "127.0.0.1:${port[$l]}" "http://$WHOAMI/bytes/60000000" >/dev/null 2>&1 &
    dl[$l]=$!
    PIDS+=("$!")
  done
  vl_started() { [ "$(stat -c %s "$WORK/vless-long-$1.bin" 2>/dev/null || echo 0)" -gt 200000 ]; }
  for l in "${labels[@]}"; do wait_for 20 "the long download through $l to start" vl_started "$l" || die "the long download through $l did not start"; done
  [ "$(egress_open)" -ge "${#labels[@]}" ] || die "the node has $(egress_open) connection(s) to the fake internet during ${#labels[@]} long downloads, want ${#labels[@]}"
  t_off=$(date +%s.%N)
  api UserService/SetUsersEnabled "{\"userIds\":[\"$vera\"],\"enabled\":false}" | jq -e '.users[0].status == "USER_STATUS_DISABLED"' >/dev/null || die "SetUsersEnabled(false) did not disable"
  for ((i = 0; i < 150; i++)); do [ "$(egress_open)" = 0 ] && break; sleep 0.1; done
  t_gone=$(date +%s.%N)
  [ "$(egress_open)" = 0 ] || die "the node still holds $(egress_open) connection(s) to the fake internet 15 s after the user was disabled"
  t_gone=$(python3 -c "print(round($t_gone - $t_off, 1))")
  python3 -c "import sys; sys.exit(0 if $t_gone <= 5 else 1)" || die "the node closed the sessions of the disabled user only after $t_gone s (want <= 5)"
  for ((i = 0; i < 600 && ndead < ${#labels[@]}; i++)); do
    for l in "${labels[@]}"; do
      if [ -z "${dead[$l]:-}" ] && ! alive "${dl[$l]}"; then dead[$l]=$(date +%s.%N) ndead=$((ndead + 1)); fi
    done
    sleep 0.1
  done
  for l in "${labels[@]}"; do
    [ -n "${dead[$l]:-}" ] || die "the running download through $l kept going 60 s after the user was disabled"
    if wait "${dl[$l]}" 2>/dev/null; then die "the download through $l finished normally instead of being cut"; fi
    [ "$(stat -c %s "$WORK/vless-long-$l.bin")" -lt 60000000 ] || die "the whole file arrived through $l"
    kicks="$kicks $l $(python3 -c "print(round(${dead[$l]} - $t_off, 1))") s;"
  done
  for l in "${labels[@]}"; do # a new request through the old client, then through a fresh client process
    out=$(VL_T=20 vl_get "${port[$l]}" vless-refused)
    [ "${out%% *}" != 200 ] || die "the old $l client still reaches the internet with the user disabled"
    stop_pid "${pid[$l]}"
    start_xray "$l" "${conf[$l]}" "${port[$l]}" || die "the xray client ($l) did not restart"
    pid[$l]=$LAST_PID
    out=$(VL_T=20 vl_get "${port[$l]}" vless-refused)
    [ "${out%% *}" != 200 ] || die "a fresh $l client connected although the user is disabled"
  done
  pass "disabled user: the node closed all its sessions to the fake internet ${t_gone} s after SetUsersEnabled(false); the curl downloads (at 1 MB/s, draining client-side buffers) ended after$kicks new requests are refused (old client and a fresh client process, all six)"
  local t_on back=""
  api UserService/SetUsersEnabled "{\"userIds\":[\"$vera\"],\"enabled\":true}" | jq -e '.users[0].status == "USER_STATUS_ACTIVE"' >/dev/null || die "SetUsersEnabled(true) did not enable"
  t_on=$(date +%s.%N)
  for l in "${labels[@]}"; do
    vl_again() { [ "$(VL_T=10 vl_get "${port[$l]}" vless-again | cut -d' ' -f1)" = 200 ]; }
    wait_for 40 "$l to work after enabling" vl_again || die "after re-enabling the user no request gets through $l"
    back="$back $l $(python3 -c "print(round($(date +%s.%N) - $t_on, 1))") s;"
  done
  pass "re-enabled user: requests work again through all six clients after$back"

  # ---- the Mihomo profile of the same user: mihomo -t, then traffic through each proxy
  local hk_p0=$hk_pq hk_c0=$hk_classic
  m3_vless_mihomo "$vera_url"
  if [ -s "$WORK/mihomo-vless.yaml" ]; then # mihomo ran: what its REALITY hellos looked like (no support-x25519mlkem768 in the profile; informational)
    sleep 12 # one more stats batch
    read -r hk_pq hk_classic hk_unknown < <(hello_kex "$vera")
    say "hello key exchange of the mihomo clients (profile without support-x25519mlkem768): pq +$((hk_pq - hk_p0)), classic +$((hk_classic - hk_c0)) (informational)"
  fi

  # ---- the memory of the node with every inbound this run has made
  for l in "${labels[@]}"; do stop_pid "${pid[$l]}"; done
  sleep 15 # idle
  local idle protos
  idle=$(vmrss_mb "$NODE_PID")
  protos=$(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -r '[.inbounds[] | select(.state == "INBOUND_STATE_ACTIVE") | .protocol] | group_by(.) | map("\(length) \(.[0])") | join(", ")')
  python3 -c "import sys; sys.exit(0 if float('$idle') <= 100 else 1)" || die "node RSS is $idle MB idle with the inbounds ($protos), over the 100 MB budget"
  pass "node RSS with the inbounds [$protos]: $idle MB idle after the traffic (peak sampled during the 20 MB transfers: $peak MB), budget <= 100 MB"

  # ---- the first handshake after an agent start (design/vless.md, REALITY first connections): restart the agent, send the
  # first request through each of the three REALITY inbounds the moment their listeners exist, then a second one
  for l in "${rlabels[@]}"; do
    start_xray "$l" "${conf[$l]}" "${port[$l]}" || die "the xray client ($l) did not start"
    pid[$l]=$LAST_PID
  done
  stop_pid "$NODE_PID"
  local t_start t_listen first_s="" second_s="" hs=()
  t_start=$(date +%s.%N)
  start_node
  NODE_PID=$LAST_PID
  all_listen() { local p; for p in $vports; do listening "$p" || return 1; done; }
  for ((i = 0; i < 600; i++)); do all_listen && break; sleep 0.05; done
  all_listen || die "the vless listeners did not come back after the agent restart"
  t_listen=$(date +%s.%N)
  for l in "${rlabels[@]}"; do
    (VL_T=60 vl_get "${port[$l]}" "vless-hs1-$l" >"$WORK/hs1-$l.out") &
    hs+=("$!")
    PIDS+=("$!")
  done
  wait "${hs[@]}" || true
  for l in "${rlabels[@]}"; do
    out=$(<"$WORK/hs1-$l.out")
    [ "${out%% *}" = 200 ] || die "the first request through $l after the agent restart failed: '$out'"
    first_s="$first_s $l ${out#* } s;"
    out=$(VL_T=30 vl_get "${port[$l]}" "vless-hs2-$l")
    [ "${out%% *}" = 200 ] || die "the second request through $l failed: '$out'"
    second_s="$second_s $l ${out#* } s;"
  done
  say "agent restart: the three listeners were up $(python3 -c "print(round($t_listen - $t_start, 1))") s after the start; the first requests began at once"
  pass "first REALITY handshake after an agent start (client-visible, requests sent when the listeners came up):$first_s the second request:$second_s"
  for l in "${rlabels[@]}"; do stop_pid "${pid[$l]}"; done
  wait_for 90 "the node ONLINE and its inbounds ACTIVE again" inbounds_active "$want" || die "the inbounds are not ACTIVE after the agent restart"

  # ---- the old clients: apps that cannot send a post-quantum share keep working against this node. Last, because it adds ~90 users
  # (the memory budget above is the node's with the users of the steps before)
  m3_vless_oldclients "$px" "$pt"
}

# cert_name_at <port> <server name>: the names of the certificate a TLS listener shows for a server name ("" = handshake refused)
cert_name_at() {
  timeout 10 openssl s_client -connect "127.0.0.1:$1" -servername "$2" </dev/null 2>/dev/null \
    | openssl x509 -noout -ext subjectAltName 2>/dev/null | sed -n 's/^ *DNS://p' || true
}

# m3_vless_cdn: a CDN of its own process (scripts/e2e/cdnfront) in front of two inbounds whose certificate is a Let's Encrypt one.
# A CDN asks the origin for the CDN host, a name the node holds no certificate of and must not order one for. The stand has no
# ACME server: the certificate of the node's name waits in the agent's ACME cache, as if it had been issued earlier.
# Runs after m3_vless (its client converter) and takes its inbounds away again.
m3_vless_cdn() {
  step "tunnels.6b VLESS over TLS behind a CDN with a Let's Encrypt certificate: XHTTP packet-up and WebSocket through a proxy that asks the node for the CDN host"
  local origin=acme-origin.edge.test host=cdn.edge.test cache=$NODE_STATE/certs/acme
  local t l i sp uuid label out src want kinds=(xhttp ws)
  local -A nport cport prof cport_of conf pid
  mkdir -p "$cache"
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 90 -subj "/CN=$origin" -addext "subjectAltName=DNS:$origin" \
    -keyout "$WORK/acme-origin.key" -out "$WORK/acme-origin.pem" 2>/dev/null || die "openssl made no certificate for $origin"
  (umask 077; cat "$WORK/acme-origin.key" "$WORK/acme-origin.pem" >"$cache/$origin") # autocert's entry: the key, then the chain

  want=$(($(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq '.inbounds | length') + 2))
  for t in "${kinds[@]}"; do
    nport[$t]=$(free_port tcp) cport[$t]=$(free_port tcp)
    prof[$t]=$(make_profile vless "e2e-vless-acme-$t" "$(vless_tls_settings "${nport[$t]}" "$t" \
      ".tls_mode = \"acme_domain\" | .sni = \"$origin\" | .cdn.port = ${cport[$t]}")")
    [ -n "${prof[$t]}" ] && [ "${prof[$t]}" != null ] || die "CreateProfile(vless, acme_domain, $t) returned no id"
    make_inbound "${prof[$t]}"
  done
  wait_for 90 "the two Let's Encrypt inbounds ACTIVE" inbounds_active "$want" \
    || die "the Let's Encrypt inbounds did not become ACTIVE: $(api NodeService/GetNode "{\"nodeId\":\"$NODE_ID\"}" | jq -c '.inbounds[] | select(.state != "INBOUND_STATE_ACTIVE") | {protocol, port, state, lastError}')"

  # ---- what the node shows for a name
  for t in "${kinds[@]}"; do
    for i in "$origin" "$host"; do
      out=$(cert_name_at "${nport[$t]}" "$i")
      [ "$out" = "$origin" ] || die "$t: for the server name $i the node shows a certificate of '$out', want $origin"
    done
    out=$(cert_name_at "${nport[$t]}" third.edge.test)
    [ -z "$out" ] || die "$t: the node answered the server name third.edge.test with a certificate of '$out', want a refusal"
  done
  pass "the node shows the certificate of its own name for that name and for the CDN host, and refuses a third name"

  # ---- the CDN, one listener per inbound
  for t in "${kinds[@]}"; do
    spawn "$BIN/cdnfront" -listen "127.0.0.1:${cport[$t]}" -host "$host" -origin "127.0.0.1:${nport[$t]}" -origin-name "$origin" \
      -origin-ca "$WORK/acme-origin.pem" >"$WORK/cdnfront-$t.log" 2>&1
    pid[cdn-$t]=$LAST_PID
    wait_for 10 "the CDN ($t)" listening "${cport[$t]}" && alive "$LAST_PID" || die "cdnfront ($t) did not start: $(cat "$WORK/cdnfront-$t.log")"
  done

  # ---- a user, two lines that lead to the CDN, a real xray client for each
  local lines url
  new_user ruth "$(make_group e2e-vless-acme "$(jq -nc --arg a "${prof[xhttp]}" --arg b "${prof[ws]}" '[$a, $b]')")"
  url=$U_URL
  cdn_lines() { curl -sk -m 15 -A 'Happ/3.0' "$url" | base64 -d 2>/dev/null | grep '^vless://' || true; }
  two_lines() { [ "$(cdn_lines | wc -l)" = 2 ]; }
  wait_for 40 "two vless:// lines in the subscription" two_lines || die "the subscription has $(cdn_lines | wc -l) vless:// lines, want 2"
  lines=$(cdn_lines)
  while IFS= read -r l; do
    sp=$(free_port tcp)
    read -r label uuid < <(python3 "$WORK/vless2xray.py" "$l" "$sp" "$WORK/xray-c$sp.json") || die "cannot convert a vless:// line to an xray config"
    SECRETS+=("$uuid")
    cport_of[$label]=$sp conf[$label]=$WORK/xray-c$sp.json
  done <<<"$lines"
  [ -n "${cport_of[tls-xhttp-packet-up]:-}" ] && [ -n "${cport_of[tls-ws]:-}" ] || die "the lines are not XHTTP packet-up and WebSocket: ${!cport_of[*]}"
  for l in tls-xhttp-packet-up tls-ws; do
    start_xray "acme-$l" "${conf[$l]}" "${cport_of[$l]}" || { tail -n 8 "$WORK/client-xray-acme-$l.log" | redact; die "the xray client ($l) did not start"; }
    pid[$l]=$LAST_PID
    src=$(curl -s -m 30 --socks5-hostname "127.0.0.1:${cport_of[$l]}" "http://$WHOAMI/vless-cdn-$l" | tr -d '\n' || true)
    [ "$src" = "$DIRECT_SRC" ] || { cat "$WORK"/cdnfront-*.log | tail -n 5; die "$l behind the CDN: the fake internet saw '$src', expected the node $DIRECT_SRC"; }
    out=$(VL_T=120 vl_get "${cport_of[$l]}" bytes/5000000 -w '%{size_download} %{time_total}')
    [ "${out%% *}" = 5000000 ] || { cat "$WORK"/cdnfront-*.log | tail -n 5; die "5 MB through $l behind the CDN: got '$out'"; }
    pass "$l behind the CDN: the fake internet sees the node, 5 MB in ${out#* } s"
  done
  ! grep -q 'X-Forwarded-For' "$WORK/node.log" || die "the node logs the X-Forwarded-For of the CDN: $(grep -c 'X-Forwarded-For' "$WORK/node.log") lines"
  pass "no line about the CDN's X-Forwarded-For in the node's log"

  for i in "${pid[@]}"; do stop_pid "$i"; done
  for t in "${kinds[@]}"; do
    api ProfileService/DeleteInbound "{\"inboundId\":\"$(inbound_of "${prof[$t]}" | jq -r .id)\"}" >/dev/null || die "DeleteInbound of the $t inbound failed"
  done
  wait_for 60 "the inbounds ACTIVE after the two are gone" inbounds_active "$((want - 2))" || die "the inbounds are not ACTIVE after the Let's Encrypt ones were deleted"
}

# ================================================================ old clients against the upgraded node

# oc_expect <kind> <version> <fingerprint> <flag>: the key exchange the ClientHello of an old client offers (pq, classic or any), as
# measured by this step: Xray's chrome sends X25519MLKEM768 from 25.5.16 (25.4.30 and older build HelloChrome_120, a classical
# hello), firefox and safari from 26.3.23, ios and edge never; sing-box strips the share in every version; Mihomo sends it only for
# chrome and only with support-x25519mlkem768 (1.19.9 and later, 1.19.8 ignores the key); random is any
oc_expect() {
  case $1 in
    xray)
      case $3 in
        random) echo any ;;
        ios | edge) echo classic ;;
        chrome) case $2 in 25.3.6 | 25.4.30) echo classic ;; *) echo pq ;; esac ;;
        *) case $2 in 25.3.6 | 25.4.30 | 25.5.16 | 26.2.6) echo classic ;; *) echo pq ;; esac ;;
      esac ;;
    singbox) echo classic ;;
    mihomo)
      if [ "$3" = random ]; then echo any
      elif [ "$4" = 1 ] && [ "$2" != 1.19.8 ] && [ "$3" = chrome ]; then echo pq
      else echo classic; fi ;;
  esac
}

# The servers of the fake internet the extra checks need, one process in its namespace: HTTPS on :8443 (TLS 1.3 only, a self-signed
# certificate) with /pattern/N, N bytes of a fixed pseudo-random stream; a UDP echo on :4433; a DNS server on :5353 that answers
# every A query with 198.51.100.7. `inetextras.py sha N` prints the sha256 of /pattern/N.
write_inet_extras() {
  cat >"$WORK/inetextras.py" <<'PY'
import hashlib, http.server, socket, socketserver, ssl, sys, threading

def chunk(k):
    return hashlib.shake_256(b"mistgate-pattern-%d" % k).digest(65536)

def pattern(n):
    k = 0
    while n > 0:
        c = chunk(k)[:min(n, 65536)]
        yield c
        n -= len(c)
        k += 1

if sys.argv[1] == "sha":
    h = hashlib.sha256()
    for c in pattern(int(sys.argv[2])):
        h.update(c)
    print(h.hexdigest())
    sys.exit(0)

host, cert, key = sys.argv[1:4]

class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def do_GET(self):
        n = int(self.path.split("?")[0].split("/")[2])
        self.send_response(200)
        self.send_header("Content-Length", str(n))
        self.send_header("Connection", "close")
        self.end_headers()
        try:
            for c in pattern(n):
                self.wfile.write(c)
            self.wfile.flush()
            self.connection.unwrap()  # close_notify: a clean TLS close
        except (OSError, ssl.SSLError):
            pass
        self.close_connection = True

class S(socketserver.ThreadingMixIn, http.server.HTTPServer):
    daemon_threads = True
    allow_reuse_address = True

def udp(port, answer):
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.bind((host, port))
    while True:
        d, a = s.recvfrom(65535)
        r = answer(d)
        if r is not None:
            s.sendto(r, a)

def dns(q):
    if len(q) < 17:
        return None
    i = 12
    while i < len(q) and q[i] != 0:
        i += q[i] + 1
    qend = i + 5
    return q[:2] + b"\x81\x80" + q[4:6] + b"\x00\x01\x00\x00\x00\x00" + q[12:qend] + b"\xc0\x0c\x00\x01\x00\x01\x00\x00\x00\x3c\x00\x04" + bytes([198, 51, 100, 7])

threading.Thread(target=udp, args=(4433, lambda d: d), daemon=True).start()
threading.Thread(target=udp, args=(5353, dns), daemon=True).start()
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.minimum_version = ssl.TLSVersion.TLSv1_3
ctx.load_cert_chain(cert, key)
srv = S((host, 8443), H)
srv.socket = ctx.wrap_socket(srv.socket, server_side=True)
srv.serve_forever()
PY
  cat >"$WORK/udpprobe.py" <<'PY'
# A SOCKS5 UDP client: udpprobe.py <socks port> dns|echo <dest ip> <dest port>. dns: an A query, the answer must hold 198.51.100.7.
# echo: a short datagram, one that looks like a QUIC Initial (long header, version 1, 1200 bytes) and a random one; all must come back
# unchanged, and the first must not be slower than the rest by 150 ms.
import os, socket, struct, sys, time

port, mode, dst, dport = int(sys.argv[1]), sys.argv[2], sys.argv[3], int(sys.argv[4])
tcp = socket.create_connection(("127.0.0.1", port), timeout=10)
tcp.sendall(b"\x05\x01\x00")
assert tcp.recv(2) == b"\x05\x00", "no SOCKS5 greeting"
tcp.sendall(b"\x05\x03\x00\x01\x00\x00\x00\x00\x00\x00")

def need(sock, n):
    b = b""
    while len(b) < n:
        c = sock.recv(n - len(b))
        assert c, "the SOCKS5 server closed the connection"
        b += c
    return b

head = need(tcp, 4)
assert head[1] == 0, "UDP ASSOCIATE refused: %r" % head
atyp = head[3]
if atyp == 1:
    addr = need(tcp, 4)
elif atyp == 4:
    addr = need(tcp, 16)
else:
    addr = need(tcp, need(tcp, 1)[0])
relay_port = struct.unpack(">H", need(tcp, 2))[0]
relay_ip = "127.0.0.1"  # the relay is the inbound's own address, whatever it reports (0.0.0.0, ::, 127.0.0.1)
u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
u.settimeout(10)

def exchange(payload, tries=3):
    hdr = b"\x00\x00\x00\x01" + socket.inet_aton(dst) + struct.pack(">H", dport)
    for _ in range(tries):
        u.sendto(hdr + payload, (relay_ip, relay_port))
        try:
            d, _ = u.recvfrom(65535)
            at = d[3]
            return d[10:] if at == 1 else d[22:] if at == 4 else d[7 + d[4]:]
        except socket.timeout:
            continue
    raise SystemExit("no UDP answer through the tunnel")

if mode == "dns":
    q = os.urandom(2) + b"\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00" + b"\x07example\x04test\x00\x00\x01\x00\x01"
    a = exchange(q)
    assert a[:2] == q[:2] and bytes([198, 51, 100, 7]) in a, "wrong DNS answer %r" % a
else:
    quic = bytes([0xc3, 0, 0, 0, 1, 8]) + os.urandom(8) + bytes([8]) + os.urandom(8) + os.urandom(1200 - 24)
    # The first datagram is short (under 20 bytes): the node must not hold it back to sniff it (xray-core waits 200 ms for a longer one).
    seq = (b"first-datagram-1", quic, os.urandom(40), quic)
    times = []
    for p in seq:
        t0 = time.monotonic()
        assert exchange(p) == p, "the echo differs"
        times.append(time.monotonic() - t0)
    assert times[0] - min(times[1:]) < 0.15, "the first datagram of the flow took %.0f ms, the next %.0f ms" % (times[0] * 1000, min(times[1:]) * 1000)
print("ok")
PY
}

# oc_label_of <vless:// line>: the label vless2xray.py gives the line (tcp, xhttp-auto, xhttp-packet-up, tls-ws ...)
oc_label_of() { python3 "$WORK/vless2xray.py" "$1" 0 "$WORK/oc-label.json" 2>/dev/null | cut -d' ' -f1; }

# oc_launch <n> <kind> <version> <fingerprint> <flag> <label> <subscription url> <udp 0|1>: write the client's config for the line
# or proxy named by <label> from the subscription the panel serves to this user, start the client, wait until it listens. Sets OC_SP
# (socks/mixed port) and OC_PID; OC_NOTE is "client cannot ..." when the client does not support the transport, and then nothing runs.
oc_launch() {
  local n=$1 kind=$2 ver=$3 fp=$4 flag=$5 label=$6 url=$7 udp=$8
  local conf=$WORK/old-$n.json log=$WORK/client-old-$n.log ua line l i tag uuid
  OC_SP=$(free_port tcp) OC_PID="" OC_NOTE=""
  case $kind in xray) ua="Happ/3.0" ;; singbox) ua="sing-box/$ver" ;; *) ua="mihomo/$ver" ;; esac
  if [ "$kind" = xray ]; then
    line="" i=0
    while [ -z "$line" ] && [ $i -lt 20 ]; do
      i=$((i + 1))
      while IFS= read -r l; do
        if [ "$(oc_label_of "$l")" = "$label" ]; then line=$l; break; fi
      done < <(curl -sk -m 15 -A "$ua" "$url" | base64 -d 2>/dev/null | grep '^vless://' || true)
      [ -n "$line" ] || sleep 1
    done
    [ -n "$line" ] || die "no $label line in the subscription of user $n"
    SECRETS+=("$(sed 's|^vless://\([^@]*\)@.*|\1|' <<<"$line")")
    python3 "$WORK/vless2xray.py" "$line" "$OC_SP" "$conf.0" >/dev/null || die "cannot convert the $label line of client $n to an xray config"
    # Xray 25 has no pinnedPeerCertSha256 on TLS (it is allowInsecure there); the lab certificate is the node's own
    jq --arg fp "$fp" --argjson udp "$udp" --arg ver "$ver" '
      (if .outbounds[0].streamSettings.security == "reality" then .outbounds[0].streamSettings.realitySettings.fingerprint = $fp
       else .outbounds[0].streamSettings.tlsSettings.fingerprint = $fp end)
      | .inbounds[0].settings.udp = ($udp == 1) | .inbounds[0].settings.ip = "127.0.0.1"
      | if .outbounds[0].streamSettings.security == "tls" and ($ver | startswith("25.")) then
          .outbounds[0].streamSettings.tlsSettings |= (del(.pinnedPeerCertSha256) | .allowInsecure = true) else . end' "$conf.0" >"$conf"
    spawn "${OC_BIN[xray-$ver]}" run -c "$conf" >"$log" 2>&1
  elif [ "$kind" = singbox ]; then
    [ "$label" = tcp ] || { OC_NOTE="client cannot: sing-box carries REALITY over RAW only here"; return 0; }
    curl -sk -m 15 -A "$ua" "$url" -o "$conf.0"
    jq -e '.outbounds' "$conf.0" >/dev/null 2>&1 || die "no sing-box document for user $n: $(head -c 200 "$conf.0" | redact)"
    tag=$(jq -r '[.outbounds[] | select(.type == "vless" and .tls.reality.enabled == true)][0].tag' "$conf.0")
    [ -n "$tag" ] && [ "$tag" != null ] || die "the sing-box document of user $n has no REALITY outbound"
    SECRETS+=("$(jq -r --arg t "$tag" '.outbounds[] | select(.tag == $t) | .uuid' "$conf.0")")
    jq --argjson lp "$OC_SP" --arg tag "$tag" --arg fp "$fp" '
      .inbounds = [{type: "mixed", tag: "mixed-in", listen: "127.0.0.1", listen_port: $lp}]
      | (.outbounds[] | select(.type == "selector")).default = $tag
      | (.outbounds[] | select(.tag == $tag)).tls.utls.fingerprint = $fp' "$conf.0" >"$conf"
    mkdir -p "$WORK/old-sb-$n"
    spawn "${OC_BIN[singbox-$ver]}" run -D "$WORK/old-sb-$n" -c "$conf" >"$log" 2>&1
  else
    curl -sk -m 15 -A "$ua" "$url" -o "$conf.0"
    grep -q '^proxies:' "$conf.0" || die "no Mihomo profile for user $n: $(head -c 200 "$conf.0" | redact)"
    uuid=$(python3 - "$conf.0" "$conf" "$OC_SP" "$fp" "$flag" "$label" <<'PY' || die "cannot build the Mihomo config of client $n ($label)"
import hashlib, socket, ssl, sys, yaml
src, out, port, fp, flag, label = sys.argv[1:7]
d = yaml.safe_load(open(src))
want = {  # label -> (network, reality, mode)
    "tcp": ("tcp", True, None), "xhttp-auto": ("xhttp", True, "auto"), "xhttp-packet-up": ("xhttp", True, "packet-up"),
    "xhttp-stream-up": ("xhttp", True, "stream-up"), "tls-xhttp-packet-up": ("xhttp", False, "packet-up"),
    "tls-xhttp-stream-up": ("xhttp", False, "stream-up"), "tls-ws": ("ws", False, None)}[label]
def mode(x):
    return (x.get("xhttp-opts") or {}).get("mode")
cand = [x for x in d["proxies"] if x.get("network") == want[0] and ("reality-opts" in x) == want[1] and (want[2] is None or mode(x) == want[2])]
p = cand[0]
p["client-fingerprint"] = fp
if "reality-opts" in p:
    if flag == "1":
        p["reality-opts"]["support-x25519mlkem768"] = True
else:
    # the "CDN" is the node itself: dial it and trust its self-signed certificate by its pin
    ctx = ssl.create_default_context()
    ctx.check_hostname, ctx.verify_mode = False, ssl.CERT_NONE
    with socket.create_connection(("127.0.0.1", p["port"]), timeout=10) as raw, ctx.wrap_socket(raw, server_hostname=p["servername"]) as t:
        p["fingerprint"] = hashlib.sha256(t.getpeercert(binary_form=True)).hexdigest()
    p["server"] = "127.0.0.1"
d = {"mixed-port": int(port), "allow-lan": False, "mode": "rule", "log-level": "info", "proxies": [p], "rules": ["MATCH," + p["name"]]}
yaml.safe_dump(d, open(out, "w"), allow_unicode=True)
print(p["uuid"])
PY
)
    SECRETS+=("$uuid")
    mkdir -p "$WORK/old-mh-$n"
    case $label in *xhttp*) # the YAML parses, but a Mihomo without the transport carries the traffic nowhere
      if ! grep -aq xhttp-opts "${OC_BIN[mihomo-$ver]}"; then OC_NOTE="client cannot: Mihomo $ver has no XHTTP transport (no xhttp-opts in the binary)"; return 0; fi ;;
    esac
    if ! "${OC_BIN[mihomo-$ver]}" -t -d "$WORK/old-mh-$n" -f "$conf" >"$log" 2>&1; then
      if grep -qiE 'xhttp|unsupport|unknown|not support' "$log"; then OC_NOTE="client cannot: $(grep -iE 'xhttp|unsupport|unknown|not support' "$log" | head -1 | cut -c1-120)"; return 0; fi
      redact <"$log" | tail -n 5
      die "mihomo $ver rejects the $label config of client $n"
    fi
    spawn "${OC_BIN[mihomo-$ver]}" -d "$WORK/old-mh-$n" -f "$conf" >"$log" 2>&1
  fi
  OC_PID=$LAST_PID
  if ! { wait_for 20 "old client $n ($kind $ver $fp $label) to listen" listening "$OC_SP" && alive "$OC_PID"; }; then
    if [ "$kind" = xray ] && grep -qiE 'mode|unsupported|unknown' "$log"; then # the old core does not know the transport setting
      OC_NOTE="client cannot: $(grep -iE 'mode|unsupported|unknown' "$log" | head -1 | cut -c1-120)"
      stop_pid "$OC_PID"
      OC_PID=""
    fi
  fi
}

# oc_https <socks port>: 20 MB over HTTPS (TLS 1.3 inside the tunnel, so Vision leaves the copy loop for the raw socket) from the
# fake internet, the sha256 checked, curl exit 0 (a close that is not clean, or short, fails it)
oc_https() {
  local out rc=0
  out=$(curl -s -k --tlsv1.3 -m 120 -o "$WORK/oc-https.bin" -w '%{size_download}' --socks5-hostname "127.0.0.1:$1" "https://$WHOAMI:8443/pattern/20000000") || rc=$?
  [ "$rc" = 0 ] && [ "$out" = 20000000 ] && [ "$(sha256sum <"$WORK/oc-https.bin" | cut -d' ' -f1)" = "$OC_HTTPS_SHA" ]
}

# oc_udp <socks port> <kind>: a DNS query and a QUIC-looking datagram (echoed) through the tunnel's UDP
oc_udp() {
  # sing-box's served document hijacks DNS (a query is answered by the client itself, never tunnelled): only the echo goes through it
  if [ "$2" != singbox ]; then python3 "$WORK/udpprobe.py" "$1" dns "$WHOAMI" 5353 >"$WORK/oc-udp.err" 2>&1 || return 1; fi
  python3 "$WORK/udpprobe.py" "$1" echo "$WHOAMI" 4433 >"$WORK/oc-udp.err" 2>&1
}

# oc_run <rows file> <n> <url> <spec>: one client of the matrix. spec = kind|version|fingerprint|label|flag|extras (extras: s = HTTPS
# 20 MB, u = UDP). Appends "n<TAB>client<TAB>fp<TAB>label<TAB>http<TAB>https<TAB>udp<TAB>expected" to the rows file.
oc_run() {
  local rows=$1 n=$2 url=$3 kind ver ufp label flag extras out http=no https=- udp=- udpflag=0 exp
  IFS='|' read -r kind ver ufp label flag extras <<<"$4"
  case $extras in *u*) udpflag=1 ;; esac
  oc_launch "$n" "$kind" "$ver" "$ufp" "$flag" "$label" "$url" "$udpflag" || true
  if [ -n "$OC_NOTE" ]; then
    http="$OC_NOTE"
  else
    local i
    for ((i = 0; i < 4; i++)); do
      out=$(VL_T=30 vl_get "$OC_SP" "oldclient-$n")
      if [ "${out%% *}" = 200 ]; then http=ok; break; fi
      sleep 2
    done
    if [ "$http" != ok ]; then http=no; echo "--- $kind $ver $ufp $label did not connect:" >&2; tail -n 6 "$WORK/client-old-$n.log" | redact >&2; fi
    case $extras in *s*) if [ "$http" = ok ]; then if oc_https "$OC_SP"; then https=ok; else https=FAIL; fi; fi ;; esac
    case $extras in *u*) if [ "$http" = ok ]; then if oc_udp "$OC_SP" "$kind"; then udp=ok; else udp=FAIL; echo "--- $kind $ver UDP: $(tail -n 2 "$WORK/oc-udp.err" | tr '\n' ' ')" >&2; tail -n 4 "$WORK/client-old-$n.log" | redact >&2; fi; fi ;; esac
    stop_pid "$OC_PID"
  fi
  exp=$(oc_expect "$kind" "$ver" "$ufp" "$flag")
  case $label in tls-*) exp=none ;; esac # the TLS profiles end in the node's own TLS front: no hello is counted
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$n" "$kind $ver" "$ufp" "$label$([ "$flag" = 1 ] && echo '+flag')" "$http" "$https" "$udp" "$exp" >>"$rows"
}

# oc_report <rows file> <uid array name>: counters of every user, the table, and the verdicts; prints the table, returns the
# failures as a text in OC_BAD
oc_report() {
  local rows=$1 n who ufp lab http https udp exp pq cl un class res table="" nrows
  local -n uids=$2
  OC_BAD="" nrows=$(wc -l <"$rows")
  for ((n = 1; n <= nrows; n++)); do
    IFS=$'\t' read -r _ who ufp lab http https udp exp < <(sed -n "${n}p" "$rows")
    read -r pq cl un < <(hello_kex "${uids[$n]}")
    class=none
    if [ "$pq" -gt 0 ] && [ "$cl" = 0 ]; then class=pq
    elif [ "$cl" -gt 0 ] && [ "$pq" = 0 ]; then class=classic
    elif [ "$pq" -gt 0 ] && [ "$cl" -gt 0 ]; then class=mixed; fi
    res=ok
    if [ "$http" != ok ]; then
      case $http in "client cannot"*) res="$http" ;; *) res=NOT-CONNECTED ;; esac
    elif [ "$exp" = none ]; then :
    elif [ "$exp" = any ]; then [ "$class" = pq ] || [ "$class" = classic ] || res="CLASS(want pq or classic)"
    elif [ "$class" != "$exp" ]; then res="CLASS(want $exp)"; fi
    [ "$https" != FAIL ] || res="$res HTTPS-FAIL"
    [ "$udp" != FAIL ] || res="$res UDP-FAIL"
    table="$table
  $(printf '%-16s %-9s %-22s http=%-3s https20MB=%-4s udp=%-4s hello pq=%s classic=%s unknown=%s -> %-7s %s' "$who" "$ufp" "$lab" "${http:0:3}" "$https" "$udp" "$pq" "$cl" "$un" "$class" "$res")"
    case $res in ok | "client cannot"*) ;; *) OC_BAD="$OC_BAD
  $who $ufp $lab: $res (pq=$pq classic=$cl unknown=$un)" ;; esac
  done
  say "old clients against the upgraded node (compatibility on):$table"
}

# m3_vless_oldclients <REALITY XHTTP profile id> <REALITY RAW+Vision profile id>: clients of older releases against this (the
# upgraded) node, each as a user of its own. Xray 25.3.6 25.4.30 25.5.16 26.2.6 26.3.27, sing-box 1.12.25 and 1.14.4, Mihomo 1.19.8
# and 1.19.33, built from source into $M3_CACHE (a client that cannot be built fails the step), with the fingerprints chrome,
# firefox, safari, ios, edge and random over REALITY; chrome over both transports for every Xray. The node accepts classical hellos
# (third_party/reality/MISTGATE.md), so every one must pass traffic, and the panel's hello counters of its user must show the class
# its hello has (oc_expect). The chrome RAW+Vision clients of the main releases also pull 20 MB over HTTPS (Vision's direct copy)
# and send UDP (xudp: DNS and a QUIC-looking echo). Then Xray 25.3.6 and Mihomo 1.19.8 over REALITY packet-up and stream-up and
# over the TLS profiles of the Go front (XHTTP packet-up, stream-up, WebSocket); where the client cannot do a transport, the row says
# "client cannot".
m3_vless_oldclients() {
  local px=$1 pt=$2 fps="chrome firefox safari ios edge random" v fp n=0 i t0=$SECONDS
  local -A xref=([25.3.6]=v1.250306.0 [25.4.30]=87ab8e512882 [25.5.16]=v1.250516.0 [26.2.6]=v1.260206.0 [26.3.27]=v1.260327.0)
  local xv="25.3.6 25.4.30 25.5.16 26.2.6 26.3.27"
  declare -gA OC_BIN=()
  local specs=() # kind|version|fingerprint|label|flag|extras

  say "old clients: building Xray $xv, sing-box 1.12.25 1.14.4, Mihomo 1.19.8 1.19.33 ($M3_CACHE); the node's own Xray 26.11.9 is built already"
  for v in $xv; do
    OC_BIN[xray-$v]=$(xray_bin "${xref[$v]}") || die "NOT BUILT: xray-core $v (${xref[$v]})"
  done
  OC_BIN[xray-26.11.9]=$XRAY
  for v in 1.12.25 1.14.4; do
    OC_BIN[singbox-$v]=$(singbox_bin "$v") || { tail -n 5 "$WORK/build-singbox-$v.log" 2>/dev/null; die "NOT BUILT: sing-box $v"; }
  done
  for v in 1.19.8 1.19.33; do
    OC_BIN[mihomo-$v]=$(mihomo_bin "$v") || { tail -n 5 "$WORK/build-mihomo.log" 2>/dev/null; die "NOT BUILT: mihomo $v"; }
  done

  # the fake internet's extra servers: HTTPS (TLS 1.3), a UDP echo, a DNS answerer
  write_inet_extras
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -subj /CN=big.example.test -days 2 \
    -keyout "$WORK/inet-key.pem" -out "$WORK/inet-cert.pem" >/dev/null 2>&1 || die "openssl cannot make the certificate of the HTTPS server of the lab"
  spawn nsenter -t "$inet_PID" -n -- python3 "$WORK/inetextras.py" "$WHOAMI" "$WORK/inet-cert.pem" "$WORK/inet-key.pem" >"$WORK/inetextras.log" 2>&1
  local extras_pid=$LAST_PID
  inet_https_up() { curl -sk --tlsv1.3 -m 3 -o /dev/null "https://$WHOAMI:8443/pattern/1"; }
  wait_for 15 "the lab's HTTPS server" inet_https_up || die "the lab's HTTPS server does not answer: $(cat "$WORK/inetextras.log")"
  OC_HTTPS_SHA=$(python3 "$WORK/inetextras.py" sha 20000000)

  # the matrix. Xray: the REALITY transport alternates with the version for the six fingerprints, and chrome runs over the other
  # one too, so every release is met by both RAW+Vision and XHTTP with the default fingerprint; the node's own version runs
  # everything on both. sing-box and Mihomo speak RAW+Vision (no XHTTP in sing-box, none in Mihomo 1.19.8).
  i=0
  for v in $xv; do
    for fp in $fps; do
      specs+=("xray|$v|$fp|$([ $((i % 2)) = 0 ] && echo tcp || echo xhttp-auto)|0|")
    done
    specs+=("xray|$v|chrome|$([ $((i % 2)) = 0 ] && echo xhttp-auto || echo tcp)|0|")
    i=$((i + 1))
  done
  for fp in $fps; do specs+=("xray|26.11.9|$fp|tcp|0|" "xray|26.11.9|$fp|xhttp-auto|0|"); done
  for v in 1.12.25 1.14.4; do for fp in $fps; do specs+=("singbox|$v|$fp|tcp|0|"); done; done
  for v in 1.19.8 1.19.33; do for fp in $fps; do specs+=("mihomo|$v|$fp|tcp|0|"); done; done
  specs+=("mihomo|1.19.8|chrome|tcp|1|" "mihomo|1.19.33|chrome|tcp|1|" "mihomo|1.19.33|firefox|tcp|1|" "mihomo|1.19.33|safari|tcp|1|")
  # HTTPS 20 MB and UDP ride on the chrome RAW+Vision client of the main releases
  local k
  for k in "${!specs[@]}"; do
    case ${specs[$k]} in
      "xray|25.3.6|chrome|tcp|0|" | "xray|26.3.27|chrome|tcp|0|" | "xray|26.11.9|chrome|tcp|0|" | "singbox|1.12.25|chrome|tcp|0|" | "singbox|1.14.4|chrome|tcp|0|" | "mihomo|1.19.8|chrome|tcp|0|" | "mihomo|1.19.33|chrome|tcp|0|")
        specs[$k]="${specs[$k]}su" ;;
    esac
  done

  local grp
  grp=$(make_group e2e-oldclients "[\"$px\",\"$pt\"]")
  local -a uid url
  local spec rows="$WORK/oldclients.tsv"
  for spec in "${specs[@]}"; do
    n=$((n + 1))
    new_user "oc$n" "$grp"
    uid[$n]=$U_ID url[$n]=$U_URL
  done
  : >"$rows"
  sleep 8 # the keys of the new users reach the node
  n=0
  for spec in "${specs[@]}"; do
    n=$((n + 1))
    oc_run "$rows" "$n" "${url[$n]}" "$spec"
  done
  local nmain=$n

  # ---- more REALITY transports and the TLS profiles of the Go front, with the oldest Xray and Mihomo 1.19.8
  # (pp, tp, ts, tw: the profiles of tunnels.6, m3_vless's variables)
  local pps g2
  pps=$(make_profile vless e2e-vless-streamup "$(vless_settings "$(free_port tcp)" xhttp www.example.com '.xhttp.mode = "stream-up"')")
  [ -n "$pps" ] && [ "$pps" != null ] || die "CreateProfile(vless stream-up) returned no id"
  make_inbound "$pps"
  wait_for 90 "the stream-up inbound ACTIVE" inbounds_active_all || die "the REALITY stream-up inbound did not become ACTIVE"
  g2=$(make_group e2e-oldclients2 "[\"$pp\",\"$pps\",\"$tp\",\"$ts\",\"$tw\"]")
  specs=()
  for fp in chrome; do
    specs+=("xray|25.3.6|$fp|xhttp-packet-up|0|" "xray|25.3.6|$fp|xhttp-stream-up|0|" "xray|25.3.6|$fp|tls-xhttp-packet-up|0|" "xray|25.3.6|$fp|tls-xhttp-stream-up|0|" "xray|25.3.6|$fp|tls-ws|0|")
    specs+=("mihomo|1.19.8|$fp|xhttp-packet-up|0|" "mihomo|1.19.8|$fp|xhttp-stream-up|0|" "mihomo|1.19.8|$fp|tls-xhttp-packet-up|0|" "mihomo|1.19.8|$fp|tls-xhttp-stream-up|0|" "mihomo|1.19.8|$fp|tls-ws|0|")
  done
  local -a uid2 url2
  local m=0
  for spec in "${specs[@]}"; do
    m=$((m + 1))
    new_user "oe$m" "$g2"
    uid2[$m]=$U_ID url2[$m]=$U_URL
  done
  local rows2="$WORK/oldclients2.tsv"
  : >"$rows2"
  sleep 8
  m=0
  for spec in "${specs[@]}"; do
    m=$((m + 1))
    oc_run "$rows2" "$((nmain + m))" "${url2[$m]}" "$spec"
  done

  # ---- the counters, after the stats batch that carries the last hellos
  sleep 12
  local bad=""
  oc_report "$rows" uid
  bad="$OC_BAD"
  oc_report "$rows2" uid2
  bad="$bad$OC_BAD"
  say "node RSS after the old clients: $(vmrss_mb "$NODE_PID") MB ($((nmain + m)) users, as many more REALITY connections and the TLS ones)"
  stop_pid "$extras_pid"
  if grep -nE 'panic|fatal error|runtime error|checkptr' "$WORK/node.log" >"$WORK/oc-panics.log"; then
    head -n 3 "$WORK/oc-panics.log" >&2
    bad="$bad
  the node log holds a panic or runtime error"
  fi
  [ -z "$bad" ] || die "old clients: these differ from what was expected:$bad"
  pass "old clients ($((nmain + m)) runs in $((SECONDS - t0)) s: Xray $xv 26.11.9, sing-box 1.12.25 1.14.4, Mihomo 1.19.8 1.19.33; REALITY over RAW+Vision and XHTTP, packet-up and stream-up, the TLS profiles; HTTPS 20 MB with sha256 and UDP on the chrome RAW+Vision clients): every one that can do the transport connected, and every hello was counted in the class its core sends"
}

# m3_vless_mihomo <subscription url>: mihomo -t on the profile the user gets, then a real mihomo per proxy
m3_vless_mihomo() {
  local url=$1 mh n i name code port
  if ! mh=$(mihomo_bin); then
    tail -n 3 "$WORK/build-mihomo.log" 2>/dev/null
    note "mihomo v1.19.33 is not in $M3_CACHE and could not be built: the VLESS Mihomo steps are skipped"
    return 0
  fi
  have_vyaml() { curl -sk -m 15 -A 'mihomo/1.19.33' -D "$WORK/mhv.hdr" "$url" -o "$WORK/mihomo-vless.yaml" && grep -q '^proxies:' "$WORK/mihomo-vless.yaml"; }
  wait_for 40 "a Mihomo profile for the VLESS user" have_vyaml || die "no Mihomo profile for the VLESS user: $(head -c 300 "$WORK/mihomo-vless.yaml" | redact)"
  grep -qi '^content-type: text/yaml' "$WORK/mhv.hdr" || die "the Mihomo profile is not served as text/yaml"
  python3 - "$WORK/mihomo-vless.yaml" <<'PY' || die "the VLESS Mihomo profile is not what the clients expect"
import sys, yaml
d = yaml.safe_load(open(sys.argv[1]))
p = d["proxies"]
assert len(p) == 6 and all(x["type"] == "vless" for x in p), [x["type"] for x in p]
assert sorted(x["network"] for x in p) == ["tcp", "ws", "xhttp", "xhttp", "xhttp", "xhttp"], [x["network"] for x in p]
reality = [x for x in p if "reality-opts" in x]
tls = [x for x in p if "reality-opts" not in x]
assert len(reality) == 3 and all(x["reality-opts"].get("public-key") for x in reality), "no REALITY key"
assert [x for x in p if x["network"] == "tcp"][0]["flow"] == "xtls-rprx-vision"
# the CDN rendering: server = servername = Host = the CDN name, certificate verified (no skip), packet-up by default
assert len(tls) == 3 and all(x["tls"] and x["server"] == x["servername"] == "cdn.edge.test" and not x["skip-cert-verify"] and "flow" not in x for x in tls), tls
ws = [x for x in tls if x["network"] == "ws"][0]
assert ws["ws-opts"]["headers"]["Host"] == "cdn.edge.test" and ws["ws-opts"]["path"].startswith("/"), ws
xt = {x["xhttp-opts"]["mode"]: x for x in tls if x["network"] == "xhttp"}
assert sorted(xt) == ["packet-up", "stream-up"] and all(x["xhttp-opts"]["host"] == "cdn.edge.test" for x in xt.values()), xt
names = [x["name"] for x in p]
assert len(set(names)) == 6 and set(names) <= set(d["proxy-groups"][0]["proxies"]), names
PY
  mkdir -p "$WORK/mhv-test"
  "$mh" -t -d "$WORK/mhv-test" -f "$WORK/mihomo-vless.yaml" >"$WORK/mihomo-vless-t.log" 2>&1 || { redact <"$WORK/mihomo-vless-t.log" | tail -n 5; die "mihomo -t rejects the VLESS profile the panel served"; }
  pass "the VLESS Mihomo profile: text/yaml, six vless proxies (REALITY tcp+Vision, xhttp, xhttp; TLS xhttp packet-up, xhttp stream-up, ws, each server = servername = Host = the CDN name), and \`mihomo -t\` accepts it as served"

  # one proxy at a time through a real mihomo in a namespace of its own; the node's address in the profile is replaced by
  # the veth gateway, as in the other Mihomo step
  mk_ns cli6 198.18.56
  for ((i = 0; i < 6; i++)); do
    port=$((21000 + i))
    name=$(python3 - "$WORK/mihomo-vless.yaml" "$i" "$WORK/mhv-$i.yaml" "$cli6_GW" "$port" <<'PY'
import hashlib, socket, ssl, sys, yaml
src, i, out, gw, port = sys.argv[1], int(sys.argv[2]), sys.argv[3], sys.argv[4], int(sys.argv[5])
d = yaml.safe_load(open(src))
for p in d["proxies"]:
    if "reality-opts" not in p:
        # a TLS proxy names the "CDN"; the node is the CDN here, so the client dials the node's address (the veth gateway) and
        # trusts the self-signed origin certificate by its pin
        ctx = ssl.create_default_context()
        ctx.check_hostname, ctx.verify_mode = False, ssl.CERT_NONE
        with socket.create_connection(("127.0.0.1", p["port"]), timeout=10) as raw, ctx.wrap_socket(raw, server_hostname=p["servername"]) as t:
            p["fingerprint"] = hashlib.sha256(t.getpeercert(binary_form=True)).hexdigest()
    p["server"] = gw
d.update({"mixed-port": port, "allow-lan": False, "mode": "rule", "log-level": "info"})
d["rules"] = ["MATCH," + d["proxies"][i]["name"]]
yaml.safe_dump(d, open(out, "w"), allow_unicode=True)
print(d["proxies"][i]["network"])
PY
)
    mkdir -p "$WORK/mhv-$i"
    spawn nsenter -t "$cli6_PID" -n -- "$mh" -d "$WORK/mhv-$i" -f "$WORK/mhv-$i.yaml" >"$WORK/client-mihomo-vless-$i.log" 2>&1
    MHV=$LAST_PID
    mhv_log=$WORK/client-mihomo-vless-$i.log
    mhv_ready() { grep -q listening "$mhv_log"; }
    wait_for 15 "mihomo to listen" mhv_ready || { tail -n 5 "$mhv_log" | redact; die "mihomo (vless $name) did not start"; }
    code=""
    for ((n = 0; n < 6; n++)); do
      code=$(cns "$cli6_PID" curl -s -m 25 --socks5-hostname "127.0.0.1:$port" "http://$WHOAMI/mihomo-vless$i" 2>/dev/null | tr -d '\n' || true)
      [ "$code" = "$DIRECT_SRC" ] && break
      sleep 2
    done
    if [ "$code" != "$DIRECT_SRC" ]; then
      tail -n 8 "$mhv_log" | redact
      die "mihomo through the vless proxy $i ($name): the fake internet saw '$code', expected the node ($DIRECT_SRC)"
    fi
    say "mihomo vless proxy $i ($name): the fake internet sees the node"
    stop_pid "$MHV"
  done
  pass "real mihomo ($(basename "$mh")): all six VLESS proxies of the served profile (REALITY tcp+Vision, xhttp, xhttp packet-up; TLS xhttp packet-up, xhttp stream-up, ws) pass traffic to the fake internet via the node"
}

# ================================================================ Xray JSON and sing-box
# singbox_bin <version, e.g. 1.12.25>: the sing-box client, built from source (never downloaded) and cached. The tags are the two
# the profiles need: with_quic (hysteria2) and with_utls (the uTLS fingerprint and REALITY); the gvisor TUN stack, the clash API and
# the rest of the release tags are for the TUN inbound and the services that the e2e replaces by a mixed inbound.
singbox_bin() {
  local ver=$1 p tmp
  p=$M3_CACHE/sing-box-$ver
  if [ ! -x "$p" ]; then
    mkdir -p "$M3_CACHE"
    tmp=$(mktemp -d "$M3_CACHE/sing-box-build.XXXXXX")
    (cd "$WORK" && GOBIN=$tmp GOFLAGS=-mod=mod GOTOOLCHAIN=auto go install -tags with_quic,with_utls "github.com/sagernet/sing-box/cmd/sing-box@v$ver") >"$WORK/build-singbox-$ver.log" 2>&1 \
      && mv "$tmp/sing-box" "$p" || { rm -rf "$tmp"; return 1; }
    rm -rf "$tmp"
  fi
  echo "$p"
}

write_json_helpers() {
  cat >"$WORK/fakedns.py" <<'PY'
# The resolver of the fake internet (UDP 53). "adblock-like": a name under blocked.example gets 0.0.0.0, every other A query
# 198.51.100.7, other types an empty answer. Every query is logged: "<unix time> <source> <name> <type>".
import socket, struct, sys, time

host, log = sys.argv[1], sys.argv[2]
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.bind((host, 53))
while True:
    q, a = s.recvfrom(1500)
    if len(q) < 17:
        continue
    i, labels = 12, []
    while i < len(q) and q[i]:
        labels.append(q[i + 1:i + 1 + q[i]].decode("ascii", "replace"))
        i += q[i] + 1
    name = ".".join(labels).lower()
    qtype = struct.unpack(">H", q[i + 1:i + 3])[0]
    with open(log, "a") as f:
        f.write("%.3f %s %s %d\n" % (time.time(), a[0], name, qtype))
    ip = None
    if qtype == 1:
        ip = "0.0.0.0" if name.endswith("blocked.example") else "198.51.100.7"
    head = q[:2] + b"\x81\x80" + q[4:6] + (b"\x00\x01" if ip else b"\x00\x00") + b"\x00\x00\x00\x00"
    ans = (b"\xc0\x0c\x00\x01\x00\x01\x00\x00\x00\x3c\x00\x04" + socket.inet_aton(ip)) if ip else b""
    s.sendto(head + q[12:i + 5] + ans, a)
PY
  cat >"$WORK/socksdns.py" <<'PY'
# socksdns.py <socks port> <name> <destination ip>: one A query to <destination>:53 through the SOCKS5 UDP ASSOCIATE of a local
# proxy. Prints the addresses of the answer, or "rcode=N answers=M" / "timeout".
import socket, struct, sys

port, name, dest = int(sys.argv[1]), sys.argv[2], sys.argv[3]
c = socket.create_connection(("127.0.0.1", port), timeout=10)
c.sendall(b"\x05\x01\x00")
assert c.recv(2) == b"\x05\x00", "socks greeting"
c.sendall(b"\x05\x03\x00\x01\x00\x00\x00\x00\x00\x00")
r = c.recv(32)
assert len(r) >= 10 and r[1] == 0, "udp associate refused: %r" % r
bnd = (socket.inet_ntoa(r[4:8]), struct.unpack(">H", r[8:10])[0])
if bnd[0] == "0.0.0.0":
    bnd = ("127.0.0.1", bnd[1])
u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
u.settimeout(8)
qn = b"".join(bytes([len(x)]) + x.encode() for x in name.split(".")) + b"\x00"
q = struct.pack(">HHHHHH", 0x4242, 0x0100, 1, 0, 0, 0) + qn + struct.pack(">HH", 1, 1)
u.sendto(b"\x00\x00\x00\x01" + socket.inet_aton(dest) + struct.pack(">H", 53) + q, bnd)
try:
    d, _ = u.recvfrom(1500)
except socket.timeout:
    print("timeout")
    sys.exit(0)
d = d[{1: 10, 4: 22}.get(d[3], 10):]
rcode, an = d[3] & 15, struct.unpack(">H", d[6:8])[0]
if rcode or not an:
    print("rcode=%d answers=%d" % (rcode, an))
    sys.exit(0)
i = 12
while d[i]:
    i += d[i] + 1
i += 5
ips = []
for _ in range(an):
    if d[i] & 0xC0 == 0xC0:
        i += 2
    else:
        while d[i]:
            i += d[i] + 1
        i += 1
    t, _, _, ln = struct.unpack(">HHIH", d[i:i + 10])
    i += 10
    if t == 1:
        ips.append(socket.inet_ntoa(d[i:i + 4]))
    i += ln
print(" ".join(ips))
PY
}

# tls_pin <port> <server name>: the sha256 (hex) of the leaf certificate a TLS listener of this namespace presents
tls_pin() {
  python3 - "$1" "$2" <<'PY'
import hashlib, socket, ssl, sys
ctx = ssl.create_default_context()
ctx.check_hostname, ctx.verify_mode = False, ssl.CERT_NONE
with socket.create_connection(("127.0.0.1", int(sys.argv[1])), timeout=10) as raw, ctx.wrap_socket(raw, server_hostname=sys.argv[2]) as t:
    print(hashlib.sha256(t.getpeercert(binary_form=True)).hexdigest())
PY
}

# json_secrets <document>...: the credentials a profile carries (user ids, passwords, hysteria auth, Salamander passwords) join SECRETS
json_secrets() {
  local k
  while read -r k; do SECRETS+=("$k"); done < <(jq -r '[.. | objects | (.id?, .uuid?, .password?, .auth?) | strings | select(length >= 8)] | unique[]' "$@")
}

# m3_json: the Xray JSON and sing-box documents of a fixture user, run by the real clients (Xray from go.mod, sing-box 1.12.25 and
# 1.14.4 built from source) one server at a time, each in the namespace cli7, which has nothing but the veth to this namespace. The
# user's group holds the profiles that are already on the node (the Hysteria2 inbound of step 2, the VLESS inbounds of --vless and the
# WARP twin of --warp), so the coverage is the matrix of the plan:
#
#   server                      Xray     sing-box
#   hy2 Salamander, self-signed ok       absent (a pin of the whole certificate is not expressible before 1.15)
#   VLESS REALITY XHTTP         ok       absent (no XHTTP)
#   VLESS REALITY TCP Vision    ok       ok
#   VLESS TLS WebSocket         ok       ok
#   WARP twins (hy2, VLESS)     WARP     WARP (the VLESS one; the hy2 one is absent)
#
# The one hy2 + Salamander cell of sing-box that has no panel document here (the e2e node has no ACME name, so every hy2 inbound is
# self-signed) is covered by a probe: a hand-made hy2 outbound with the credentials of the Xray document.
m3_json() {
  step "tunnels.7 Xray JSON and sing-box: the documents of the subscription run in real clients (Xray, sing-box ${SB_VERSIONS:-1.12.25}), placeholders, DNS"
  local t0 ver sb i k port label tag src auto_i auto_name want_x_docs
  t0=$(date +%s)
  write_json_helpers
  mk_ns cli7 198.18.57
  : >"$WORK/fakedns.log"
  spawn nsenter -t "$inet_PID" -n -- python3 "$WORK/fakedns.py" "$WHOAMI" "$WORK/fakedns.log" >>"$WORK/fakedns.out.log" 2>&1
  fakedns_up() { [ -n "$(cns "$inet_PID" ss -Hlun 'sport = :53')" ]; }
  wait_for 5 "the resolver of the fake internet" fakedns_up || die "the fake resolver did not start"

  # ---- the user: a group with the profiles of this run and a DNS preset that points at the fake resolver
  local pre profiles=("$PROFILE_ID" "$VL_XHTTP" "$VL_TCP" "$VL_WS") twin="" grp want_x want_s
  mutate_to pre DnsService/CreateDnsPreset "$(jq -nc --arg a "$WHOAMI" '{name:"e2e-fake-dns", description:"the resolver of the fake internet", servers:[{kind:"DNS_SERVER_KIND_PLAIN", address:$a}], ipv4Only:true}')" \
    || die "CreateDnsPreset failed: $pre"
  pre=$(jq -r '.preset.id // ""' <<<"$pre")
  [ -n "$pre" ] || die "CreateDnsPreset returned no preset id"
  if [ -n "$M3_WARP" ]; then # the WARP twins: the Hysteria2 one of step tunnels.5, and a VLESS REALITY one that sing-box can carry
    twin=$(make_profile vless e2e-vless-tcp-warp "$(vless_settings "$(free_port tcp)" tcp www.example.net '.egress = "warp"')")
    [ -n "$twin" ] && [ "$twin" != null ] || die "CreateProfile(vless, egress warp) returned no id"
    make_inbound "$twin"
    wait_for 90 "the WARP twin ACTIVE" inbounds_active_all || die "the WARP twin did not start: $(inbound_of "$twin" | jq -c '{state, lastError}')"
    profiles+=("$HY2WARP" "$twin")
  fi
  grp=$(api GroupService/CreateGroup "$(jq -nc --argjson p "$(printf '%s\n' "${profiles[@]}" | jq -R . | jq -sc .)" --arg d "$pre" '{name:"e2e-json", profileIds:$p, dnsPresetId:$d}')" | jq -r .group.id)
  new_user gina "$grp"
  local gina=$U_ID j_url=$U_URL
  want_x=${#profiles[@]} want_s=2
  want_x_docs=$want_x
  [ "$want_x" -lt 2 ] || want_x_docs=$((want_x + 1))
  [ -z "$twin" ] || want_s=3 # (REALITY TCP, WS, and the WARP twin)

  local -A lab lport
  for k in "hy2 $PROFILE_ID" "xhttp $VL_XHTTP" "tcp $VL_TCP" "ws $VL_WS" "hy2warp ${HY2WARP:-none}" "tcpwarp ${twin:-none}"; do
    [ "${k#* }" != none ] || continue
    port=$(inbound_of "${k#* }" | jq -r .port)
    [ -n "$port" ] && [ "$port" != null ] || die "no inbound port for ${k%% *}"
    lab[$port]=${k%% *} lport[${k%% *}]=$port
  done
  exp_src() { case $1 in *warp) echo "$WARP_SRC" ;; *) echo "$DIRECT_SRC" ;; esac; }

  # ---- fetch: both documents by ?format=, sing-box once more by its default rule (UA), headers, gzip
  hdr() { tr -d '\r' <"$1" | sed -n "s/^$2: *//Ip" | head -1; } # (the main script defines this one only in the base steps)
  local XF=$WORK/json-xray.json SF=$WORK/json-singbox.json UF=$WORK/json-singbox-ua.json GF=$WORK/json-singbox-gz
  jget() { # <format param> <user agent> <body file> <header file> [accept-encoding]
    curl -sk -m 15 -A "$2" -D "$4" -o "$3" ${5:+-H "Accept-Encoding: $5"} "$j_url${1:+?format=$1}"
  }
  docs_ready() {
    jget xray-json 'v2rayNG/1.10.20' "$XF" "$WORK/json-xray.hdr" && jget sing-box 'v2rayNG/1.10.20' "$SF" "$WORK/json-singbox.hdr" \
      && jq -e --argjson n "$want_x_docs" 'type == "array" and length == $n' "$XF" >/dev/null \
      && jq -e --argjson n "$want_s" '[.outbounds[] | select(.type == "hysteria2" or .type == "vless")] | length == $n' "$SF" >/dev/null
  }
  wait_for 60 "the Xray JSON ($want_x servers plus Auto when eligible) and the sing-box profile ($want_s servers)" docs_ready \
    || die "the documents are not what the group holds: xray $(jq -c 'if type == "array" then length else "not an array" end' "$XF" 2>&1 | head -c 80), sing-box $(jq -c '[.outbounds[] | .type]' "$SF" 2>&1 | head -c 200)"
  json_secrets "$XF" "$SF"
  jget '' 'SFA (sing-box 1.14.4; language en_US)' "$UF" "$WORK/json-singbox-ua.hdr" || die "the fetch by the sing-box UA failed"
  jget sing-box 'v2rayNG/1.10.20' "$GF.gz" "$WORK/json-singbox-gz.hdr" gzip || die "the gzip fetch failed"
  local h
  for h in json-xray json-singbox json-singbox-ua json-singbox-gz; do
    grep -q '^HTTP/[0-9.]* 200' "$WORK/$h.hdr" || die "$h: not 200: $(head -1 "$WORK/$h.hdr")"
    hdr "$WORK/$h.hdr" content-type | grep -qi '^application/json' || die "$h: Content-Type is '$(hdr "$WORK/$h.hdr" content-type)', want JSON"
    [ -z "$(hdr "$WORK/$h.hdr" routing)" ] || die "$h: a Routing header went out with a JSON profile"
    hdr "$WORK/$h.hdr" subscription-userinfo | grep -Eq '^upload=[0-9]+; download=[0-9]+; total=[0-9]+; expire=[0-9]+$' \
      || die "$h: bad subscription-userinfo: $(hdr "$WORK/$h.hdr" subscription-userinfo)"
  done
  hdr "$WORK/json-singbox-gz.hdr" content-encoding | grep -qi '^gzip$' || die "gzip: no Content-Encoding: gzip when the client accepts it"
  gzip -dc "$GF.gz" >"$GF.json" 2>/dev/null || die "gzip: the body does not decompress"
  json_secrets "$UF"
  [ "$(jq -S . "$SF")" = "$(jq -S . "$UF")" ] || die "the sing-box default rule (UA SFA) did not hand out the same profile as ?format=sing-box"
  [ "$(jq -S . "$SF")" = "$(jq -S . "$GF.json")" ] || die "the gzip body differs from the plain one"
  pass "fetch: ?format=xray-json (a JSON array of $want_x_docs) and ?format=sing-box, and sing-box by the UA 'SFA (sing-box ...)' without the parameter (the same profile): 200, application/json, no Routing, Subscription-Userinfo present, gzip when accepted and identical once decompressed"

  # ---- which server is in which document: the present cells and the absent ones
  local -A in_x in_s
  auto_i="" auto_name=""
  if [ "$want_x" -gt 1 ]; then
    auto_i=$(jq -r '[to_entries[] | select(any(.value.routing.balancers[]?; .tag == "auto")) | (.key | tonumber)] | if length == 1 then .[0] else empty end' "$XF")
    [ -n "$auto_i" ] || die "the Xray array does not contain exactly one Auto balancer config"
    auto_name=$(jq -r --argjson i "$auto_i" '.[$i].remarks' "$XF")
    [ "$(jq -r '.[0].remarks' "$XF")" = "$auto_name" ] || die "the Xray Auto config is not the first array element"
    jq -e --argjson i "$auto_i" --argjson n "$want_x" --arg prefix "proxy-" --arg probe "https://www.gstatic.com/generate_204" '
      .[$i] as $c |
      [$c.outbounds[] | select(.tag | startswith($prefix)) | .tag] as $proxyTags |
      [$c.inbounds[].tag, $c.outbounds[].tag, $c.routing.balancers[].tag] as $allTags |
      ($proxyTags == [range(1; $n + 1) | $prefix + tostring]) and
      ([$allTags[] | select(startswith($prefix))] == $proxyTags) and
      ($c.routing.balancers == [{tag:"auto", selector:[$prefix], strategy:{type:"leastPing"}, fallbackTag:"proxy-1"}]) and
      ($c.observatory.subjectSelector == [$prefix] and $c.observatory.probeURL == $probe and $c.observatory.probeInterval == "5m" and $c.observatory.enableConcurrency == true) and
      ([ $c.routing.rules[] | select(.balancerTag == "auto") ] | length > 0) and
      (all($c.routing.rules[]; .outboundTag != "proxy"))' "$XF" >/dev/null \
      || die "the Xray Auto config has the wrong proxy selector, leastPing balancer, fallback, observatory or routing rules"
  fi
  for ((i = 0; i < want_x_docs; i++)); do
    if [ -n "$auto_name" ] && [ "$(jq -r --argjson i "$i" '.[$i].remarks' "$XF")" = "$auto_name" ]; then continue; fi
    port=$(jq -r --argjson i "$i" '.[$i].outbounds[] | select(.tag == "proxy") | (.settings.port // .settings.vnext[0].port)' "$XF")
    label=${lab[$port]:-}
    [ -n "$label" ] || die "the Xray document has an element on port $port that no profile of the group owns"
    [ -z "${in_x[$label]:-}" ] || die "the Xray document holds $label twice"
    in_x[$label]=$i
  done
  jq -e 'all(.[]; (.remarks | type == "string" and length > 0))' "$XF" >/dev/null || die "an Xray element has no remarks"
  [ "$(jq '[.[].remarks] | unique | length' "$XF")" = "$want_x_docs" ] || die "the remarks of the Xray elements are not unique"
  for k in "${lab[@]}"; do [ -n "${in_x[$k]:-}" ] || die "Xray JSON: the server $k is missing"; done
  while read -r port; do
    label=${lab[$port]:-}
    [ -n "$label" ] || die "the sing-box profile has a server on port $port that no profile of the group owns"
    in_s[$label]=1
  done < <(jq -r '.outbounds[] | select(.type == "hysteria2" or .type == "vless") | .server_port' "$SF")
  for k in tcp ws tcpwarp; do
    case $k in tcpwarp) [ -n "$twin" ] || continue ;; esac
    [ -n "${in_s[$k]:-}" ] || die "sing-box: the server $k is missing"
  done
  for k in hy2 xhttp hy2warp; do
    [ -z "${in_s[$k]:-}" ] || die "sing-box: the server $k must be absent (self-signed Hysteria2 and XHTTP are not expressible) but is in the profile"
  done
  jq -e '[.outbounds[] | select(.type == "hysteria2" or .transport.type == "xhttp")] | length == 0' "$SF" >/dev/null || die "the sing-box profile has a hysteria2 or xhttp outbound"
  # automatic server choice is on by default: with more than one server the selector starts on an urltest "Auto" over them
  jq -e '.outbounds[] | select(.type == "urltest") | select(.tag == "Auto") | (.outbounds | length) == '"$want_s" "$SF" >/dev/null || die "the sing-box profile has no Auto urltest over the $want_s servers"
  jq -e '.outbounds[] | select(.type == "selector") | (.outbounds[0] == "Auto" and .default == "Auto" and (.outbounds - ["direct", "Auto"] | length) == '"$want_s"')' "$SF" >/dev/null || die "the sing-box selector does not start on Auto and list exactly the $want_s servers"
  pass "coverage: Xray JSON has Auto first plus all $want_x servers (${!in_x[*]}); sing-box has ${!in_s[*]}, an Auto urltest over them as the selector's default, and neither the self-signed hysteria2 inbounds nor XHTTP"

  # ---- the sing-box documents are valid for the cores as served
  for ver in $SB_VERSIONS; do
    sb=$M3_CACHE/sing-box-$ver
    for h in "$SF" "$UF"; do
      "$sb" check -c "$h" >"$WORK/client-singbox-check.log" 2>&1 || { redact <"$WORK/client-singbox-check.log" | tail -n 5; die "sing-box $ver rejects the profile the panel served"; }
    done
  done
  pass "sing-box check accepts the profile as served with every version under test ($SB_VERSIONS)"

  # ---- block_ads on the preset: the block is the first rule, and the cores still take the documents (the Xray run below
  # keeps the documents fetched above: a real xray without geosite.dat would not start one with geosite:category-ads-all)
  ads_preset() { # <true|false>
    mutate DnsService/UpdateDnsPreset "$(jq -nc --arg id "$pre" --arg a "$WHOAMI" --argjson on "$1" '{id:$id, name:"e2e-fake-dns", description:"the resolver of the fake internet", servers:[{kind:"DNS_SERVER_KIND_PLAIN", address:$a}], ipv4Only:true, blockAds:$on}')" >/dev/null
  }
  ads_preset true || die "UpdateDnsPreset (blockAds on) failed"
  local AF=$WORK/json-singbox-ads.json MF=$WORK/mihomo-ads.yaml mh ads_mh="mihomo not available"
  ads_ready() {
    jget sing-box 'v2rayNG/1.10.20' "$AF" "$WORK/json-singbox-ads.hdr" \
      && jq -e '[.route.rules[] | select(.action == "reject" and ((.rule_set // []) | index("geosite-category-ads-all")) != null)] | length == 1' "$AF" >/dev/null
  }
  wait_for 60 "the sing-box profile with the ads block" ads_ready || die "sing-box: no reject rule for geosite-category-ads-all after blockAds: $(jq -c '.route.rules' "$AF" 2>&1 | head -c 300)"
  jq -e '.dns.rules[0].action == "predefined" and (.dns.rules[0].rule_set | index("geosite-category-ads-all")) != null' "$AF" >/dev/null \
    || die "sing-box: the ads block is not the first DNS rule: $(jq -c '.dns.rules[0]' "$AF" 2>&1 | head -c 200)"
  for ver in $SB_VERSIONS; do
    "$M3_CACHE/sing-box-$ver" check -c "$AF" >"$WORK/client-singbox-check.log" 2>&1 || { redact <"$WORK/client-singbox-check.log" | tail -n 5; die "sing-box $ver rejects the profile with the ads block"; }
  done
  if mh=$(mihomo_bin); then
    curl -sk -m 15 -A 'mihomo/1.19.33' -o "$MF" "$j_url" || die "the Mihomo profile with the ads block did not download"
    python3 - "$MF" <<'PY' || die "the Mihomo profile does not start with the ads block"
import sys, yaml
d = yaml.safe_load(open(sys.argv[1]))
assert d["rules"][0] == "RULE-SET,geosite-category-ads-all,REJECT", d["rules"][:3]
assert "geosite-category-ads-all" in (d.get("rule-providers") or {}), list(d.get("rule-providers") or {})
PY
    mkdir -p "$WORK/mha-test"
    "$mh" -t -d "$WORK/mha-test" -f "$MF" >"$WORK/mihomo-ads-t.log" 2>&1 || { redact <"$WORK/mihomo-ads-t.log" | tail -n 5; die "mihomo -t rejects the profile with the ads block"; }
    ads_mh="mihomo -t accepts the Mihomo profile, whose first rule rejects the list"
  fi
  ads_preset false || die "UpdateDnsPreset (blockAds off) failed"
  pass "block_ads: sing-box gets the list as the first DNS rule (NXDOMAIN) and a reject route, and sing-box check accepts it ($SB_VERSIONS); $ads_mh"

  # ---- Xray: every element in a client of its own; the node (or the WARP address) is what the fake internet sees; DNS is intercepted
  local pin conf cp dns_ok dns_bad auto_conf auto_log auto_pid auto_dead auto_ws_tag auto_ws_sni auto_pin auto_src
  cns_listening() { [ -n "$(cns "$cli7_PID" ss -Hltn "sport = :$1")" ]; } # <port>
  j_who() { # <socks port> <path>: the address whoami saw through a client ("" = none); retries, the first REALITY handshake can take seconds
    local r out=""
    for ((r = 0; r < 6; r++)); do
      out=$(cns "$cli7_PID" curl -s -m 20 --socks5-hostname "127.0.0.1:$1" "http://$WHOAMI/$2" 2>/dev/null | tr -d '\n' || true)
      [ -n "$out" ] && break
      sleep 2
    done
    printf %s "$out"
  }
  for label in "${!in_x[@]}"; do
    i=${in_x[$label]}
    pin=""
    if [ "$label" = ws ]; then # the "CDN" is the node: the client dials it and trusts its self-signed origin certificate by its pin
      pin=$(tls_pin "$(jq -r --argjson i "$i" '.[$i].outbounds[] | select(.tag == "proxy") | .settings.vnext[0].port' "$XF")" "$(jq -r --argjson i "$i" '.[$i].outbounds[] | select(.tag == "proxy") | .streamSettings.tlsSettings.serverName' "$XF")")
    fi
    conf=$WORK/json-xray-$label.json
    jq --argjson i "$i" --arg gw "$cli7_GW" --arg pin "$pin" '.[$i]
      | (.outbounds[] | select(.tag == "proxy") | .settings) |= (if has("address") then .address = $gw else . end | if has("vnext") then .vnext[].address = $gw else . end)
      | if $pin != "" then (.outbounds[] | select(.tag == "proxy") | .streamSettings.tlsSettings).pinnedPeerCertSha256 = $pin else . end' "$XF" >"$conf"
    spawn nsenter -t "$cli7_PID" -n -- "$XRAY" run -c "$conf" >"$WORK/client-xray-json-$label.log" 2>&1
    cp=$LAST_PID
    wait_for 15 "xray ($label) to listen" cns_listening 10808 && alive "$cp" || { redact <"$WORK/client-xray-json-$label.log" | tail -n 8; die "xray ($label) did not start with the served element"; }
    src=$(j_who 10808 "json-xray-$label")
    [ "$src" = "$(exp_src "$label")" ] || { redact <"$WORK/client-xray-json-$label.log" | tail -n 8; die "xray $label: the fake internet saw '$src', expected $(exp_src "$label")"; }
    # DNS: a query to an address that does not exist, so only an interception can answer it; the answers come from the preset's resolver
    dns_bad=$(cns "$cli7_PID" python3 "$WORK/socksdns.py" 10808 ads.blocked.example 192.0.2.99 2>&1 | tail -n 1)
    dns_ok=$(cns "$cli7_PID" python3 "$WORK/socksdns.py" 10808 fine.ok.example 192.0.2.99 2>&1 | tail -n 1)
    [ "$dns_ok" = 198.51.100.7 ] || { redact <"$WORK/client-xray-json-$label.log" | tail -n 8; die "xray $label: DNS for an allowed name answered '$dns_ok' (want the resolver's 198.51.100.7)"; }
    [ "$dns_bad" = 0.0.0.0 ] || { redact <"$WORK/client-xray-json-$label.log" | tail -n 8; die "xray $label: DNS for a blocked name answered '$dns_bad' (want the blocked answer 0.0.0.0)"; }
    awk -v e="$(exp_src "$label")" '$3 == "ads.blocked.example" && $2 == e {f = 1} END {exit !f}' "$WORK/fakedns.log" \
      || die "xray $label: the resolver of the preset never saw the blocked name from $(exp_src "$label") (it saw: $(awk '$3 ~ /blocked/ {print $2}' "$WORK/fakedns.log" | sort -u | tr '\n' ' '))"
    say "xray $label: the fake internet sees $src; DNS to a dead address: blocked name -> $dns_bad, other -> $dns_ok (via the preset's resolver)"
    stop_pid "$cp"
  done
  local hk7_pq hk7_classic hk7_unknown
  hk7_seen() { read -r hk7_pq hk7_classic hk7_unknown < <(hello_kex "$gina"); [ "$hk7_pq" -ge 2 ]; }
  wait_for 40 "the node's hello counters for the xray clients of the JSON document (pq >= 2)" hk7_seen \
    || die "the panel counted pq $hk7_pq, classic $hk7_classic, unknown $hk7_unknown ClientHellos for the REALITY xray clients of the JSON document (want pq >= 2)"
  pass "hello key exchange: the real xray clients of the Xray JSON document (REALITY XHTTP and TCP Vision, fingerprint chrome) sent post-quantum hellos: pq=$hk7_pq classic=$hk7_classic unknown=$hk7_unknown"
  if [ "$want_x" -gt 1 ]; then
    # Pin the WebSocket certificate just as the individual-server check does, then kill proxy-1, the configured fallback. Auto can
    # reach whoami only after its first observatory results exclude that dead outbound.
    auto_ws_tag=$(jq -r --argjson i "$auto_i" --argjson p "${lport[ws]}" '.[$i].outbounds[] | select((.settings.vnext[0].port // .settings.port) == $p) | .tag' "$XF")
    [ -n "$auto_ws_tag" ] || die "the Xray Auto config has no WebSocket outbound for the TLS pin check"
    auto_ws_sni=$(jq -r --argjson i "$auto_i" --arg tag "$auto_ws_tag" '.[$i].outbounds[] | select(.tag == $tag) | .streamSettings.tlsSettings.serverName // empty' "$XF")
    [ -n "$auto_ws_sni" ] || die "the Xray Auto WebSocket outbound has no TLS server name"
    auto_pin=$(tls_pin "${lport[ws]}" "$auto_ws_sni") || die "could not read the Xray Auto WebSocket certificate pin"
    auto_dead=$(free_port udp)
    auto_conf=$WORK/json-xray-auto.json auto_log=$WORK/client-xray-json-auto.log
    jq --argjson i "$auto_i" --arg gw "$cli7_GW" --arg who "$WHOAMI" --arg tag "$auto_ws_tag" --arg pin "$auto_pin" --argjson dead "$auto_dead" '
      .[$i]
      | .observatory.probeURL = ("http://" + $who + "/xray-auto-probe")
      | .observatory.probeInterval = "2s"
      | (.outbounds[] | select(.tag | startswith("proxy-")) | .settings) |=
          (if has("address") then .address = $gw else . end | if has("vnext") then .vnext[].address = $gw else . end)
      | (.outbounds[] | select(.tag == "proxy-1") | .settings.port) = $dead
      | (.outbounds[] | select(.tag == $tag) | .streamSettings.tlsSettings).pinnedPeerCertSha256 = $pin' "$XF" >"$auto_conf" \
      || die "could not prepare the Xray Auto config with the fake probe URL and one dead outbound"
    spawn nsenter -t "$cli7_PID" -n -- "$XRAY" run -c "$auto_conf" >"$auto_log" 2>&1
    auto_pid=$LAST_PID
    wait_for 15 "Xray Auto to listen" cns_listening 10808 && alive "$auto_pid" \
      || { redact <"$auto_log" | tail -n 8; die "Xray Auto did not start with its balancer and observatory"; }
    auto_probe_seen() { grep -q ' /xray-auto-probe' "$WORK/whoami.log"; }
    wait_for 20 "the Xray Auto observatory to probe the fake internet" auto_probe_seen && alive "$auto_pid" \
      || { redact <"$auto_log" | tail -n 8; die "Xray Auto did not send a probe to the fake HTTP endpoint"; }
    auto_src=$(j_who 10808 "json-xray-auto-after-probe")
    if [ "$auto_src" != "$DIRECT_SRC" ] && { [ -z "$twin" ] || [ "$auto_src" != "$WARP_SRC" ]; }; then
      redact <"$auto_log" | tail -n 8
      die "Xray Auto did not route around dead proxy-1 after probing: the fake internet saw '$auto_src', expected the node or its WARP egress"
    fi
    sleep 3
    auto_src=$(j_who 10808 "json-xray-auto-stays-live")
    if [ "$auto_src" != "$DIRECT_SRC" ] && { [ -z "$twin" ] || [ "$auto_src" != "$WARP_SRC" ]; }; then
      redact <"$auto_log" | tail -n 8
      die "Xray Auto stopped passing after observatory probes: the fake internet saw '$auto_src', expected the node or its WARP egress"
    fi
    say "xray Auto: observatory reached the fake HTTP endpoint; with fallback proxy-1 dead, requests kept reaching the fake internet from $auto_src"
    stop_pid "$auto_pid"
  fi
  pass "real xray ($(basename "$XRAY")): all $want_x server elements run (hy2 with its pin, REALITY XHTTP and TCP Vision, TLS WebSocket${twin:+, both WARP twins}), and the Auto element switches away from dead proxy-1 after probing; the fake internet sees the node (the WARP address for the twins), and DNS to an unreachable resolver is intercepted and answered from the preset (blocked name -> 0.0.0.0)"

  # ---- sing-box: the TUN inbound is replaced by a mixed one, the selector is pointed at one server at a time
  local mport sconf sdir sp sbl hk7_p0 hk7_c0
  sleep 12 # the hellos of the xray clients above (the Auto one included) are all in the panel; sing-box adds to this
  read -r hk7_p0 hk7_c0 _ < <(hello_kex "$gina")
  for ver in $SB_VERSIONS; do
    sb=$M3_CACHE/sing-box-$ver
    for label in "${!in_s[@]}"; do
      tag=$(jq -r --argjson p "${lport[$label]}" '.outbounds[] | select(.type == "vless" and .server_port == $p) | .tag' "$SF")
      [ -n "$tag" ] || die "sing-box: no outbound for $label in the profile"
      mport=$(free_port tcp)
      sconf=$WORK/json-singbox-$ver-$label.json sdir=$WORK/sb-$ver-$label sbl=$WORK/client-singbox-$ver-$label.log
      mkdir -p "$sdir"
      jq --arg gw "$cli7_GW" --argjson lp "$mport" --arg tag "$tag" --argjson ins "$([ "$label" = ws ] && echo true || echo false)" '
        .inbounds = [{type: "mixed", tag: "mixed-in", listen: "127.0.0.1", listen_port: $lp}]
        | (.outbounds[] | select(.type == "selector")).default = $tag
        | (.outbounds[] | select(.type == "vless" or .type == "hysteria2")).server = $gw
        | if $ins then (.outbounds[] | select(.tag == $tag)).tls.insecure = true else . end' "$SF" >"$sconf"
      spawn nsenter -t "$cli7_PID" -n -- "$sb" run -D "$sdir" -c "$sconf" >"$sbl" 2>&1
      sp=$LAST_PID
      wait_for 15 "sing-box ($ver $label) to listen" cns_listening "$mport" && alive "$sp" || { redact <"$sbl" | tail -n 8; die "sing-box $ver ($label) did not start with the served profile"; }
      src=$(j_who "$mport" "json-singbox-$ver-$label")
      [ "$src" = "$(exp_src "$label")" ] || { redact <"$sbl" | tail -n 8; die "sing-box $ver $label: the fake internet saw '$src', expected $(exp_src "$label")"; }
      say "sing-box $ver $label: the fake internet sees $src"
      stop_pid "$sp"
    done
    # the hy2 + Salamander probe (not the panel's document: see the comment of m3_json)
    mport=$(free_port tcp) sconf=$WORK/json-singbox-$ver-hy2probe.json sdir=$WORK/sb-$ver-hy2probe sbl=$WORK/client-singbox-$ver-hy2probe.log
    mkdir -p "$sdir"
    jq -n --argjson i "${in_x[hy2]}" --slurpfile x "$XF" --arg gw "$cli7_GW" --argjson lp "$mport" '
      $x[0][$i].outbounds[] | select(.tag == "proxy") | .streamSettings as $s
      | {log: {level: "warn"},
         inbounds: [{type: "mixed", tag: "mixed-in", listen: "127.0.0.1", listen_port: $lp}],
         outbounds: [{type: "hysteria2", tag: "probe", server: $gw, server_port: .settings.port, password: $s.hysteriaSettings.auth,
                      obfs: {type: "salamander", password: $s.finalmask.udp[0].settings.password},
                      tls: {enabled: true, insecure: true, alpn: ["h3"]}}],
         route: {final: "probe"}}' >"$sconf"
    spawn nsenter -t "$cli7_PID" -n -- "$sb" run -D "$sdir" -c "$sconf" >"$sbl" 2>&1
    sp=$LAST_PID
    wait_for 15 "sing-box ($ver hy2 probe) to listen" cns_listening "$mport" && alive "$sp" || { redact <"$sbl" | tail -n 8; die "sing-box $ver (hy2 probe) did not start"; }
    src=$(j_who "$mport" "json-singbox-$ver-hy2probe")
    [ "$src" = "$DIRECT_SRC" ] || { redact <"$sbl" | tail -n 8; die "sing-box $ver hy2 probe: the fake internet saw '$src', expected $DIRECT_SRC"; }
    stop_pid "$sp"
  done
  # sing-box strips the X25519MLKEM768 share from the REALITY hello whatever its version: every hello it sent is classic
  sleep 12 # one more stats batch
  read -r hk7_pq hk7_classic hk7_unknown < <(hello_kex "$gina")
  [ "$hk7_classic" -gt "$hk7_c0" ] || die "the panel counted no classic ClientHello for the sing-box REALITY clients (pq $hk7_pq, classic $hk7_classic, unknown $hk7_unknown)"
  [ "$hk7_pq" = "$hk7_p0" ] || die "sing-box ($SB_VERSIONS) sent post-quantum ClientHellos: pq $hk7_p0 -> $hk7_pq (it strips X25519MLKEM768 from the REALITY hello)"
  pass "hello key exchange: real sing-box ($SB_VERSIONS) over REALITY RAW sent classic hellos only: classic +$((hk7_classic - hk7_c0)), pq +$((hk7_pq - hk7_p0)); the user's totals are pq=$hk7_pq classic=$hk7_classic unknown=$hk7_unknown"
  pass "real sing-box ($SB_VERSIONS): the served profile runs server by server (${!in_s[*]}), the fake internet sees the node (the WARP address for the twin); a hand-made hysteria2 + Salamander outbound with the credentials of the Xray document also reaches it"

  # ---- placeholders: a disabled person gets one entry that connects nowhere
  local note t_fail rc
  api UserService/SetUsersEnabled "{\"userIds\":[\"$gina\"],\"enabled\":false}" | jq -e '.users[0].status == "USER_STATUS_DISABLED"' >/dev/null || die "could not disable the fixture user"
  placeholders() {
    jget xray-json 'v2rayNG/1.10.20' "$XF" "$WORK/json-xray.hdr" && jget sing-box 'v2rayNG/1.10.20' "$SF" "$WORK/json-singbox.hdr" \
      && jq -e 'type == "array" and length == 1' "$XF" >/dev/null
  }
  wait_for 40 "the placeholder documents of a disabled person" placeholders || die "a disabled person's Xray document is not a single entry: $(head -c 200 "$XF" | redact)"
  jq -e '.[0].remarks | IN("Access paused", "Доступ приостановлен", "访问已暂停")' "$XF" >/dev/null || die "the Xray placeholder is not the state note: $(jq -c '.[0].remarks' "$XF")"
  note=$(jq -r '.[0].remarks' "$XF")
  jq -e '.[0].outbounds | length == 1 and .[0].protocol == "socks" and .[0].settings.servers[0].address == "127.0.0.1" and .[0].settings.servers[0].port == 1' "$XF" >/dev/null || die "the Xray placeholder is not a lone socks outbound to 127.0.0.1:1"
  jq -e --arg n "$note" '[.outbounds[] | select(.type != "direct")] | length == 2 and (.[0].type == "selector") and (.[0].outbounds == [$n]) and (.[1].tag == $n) and (.[1].type == "socks") and (.[1].server_port == 1)' "$SF" >/dev/null \
    || die "the sing-box placeholder is not a selector with one socks entry named '$note'"
  for k in xray singbox; do
    mport=$(free_port tcp)
    if [ "$k" = xray ]; then
      jq '.[0]' "$XF" >"$WORK/json-ph-xray.json"
      spawn nsenter -t "$cli7_PID" -n -- "$XRAY" run -c "$WORK/json-ph-xray.json" >"$WORK/client-xray-json-ph.log" 2>&1
      sbl=$WORK/client-xray-json-ph.log port=10808
    else
      mkdir -p "$WORK/sb-ph"
      jq --argjson lp "$mport" '.inbounds = [{type: "mixed", tag: "mixed-in", listen: "127.0.0.1", listen_port: $lp}]' "$SF" >"$WORK/json-ph-singbox.json"
      spawn nsenter -t "$cli7_PID" -n -- "$M3_CACHE/sing-box-1.12.25" run -D "$WORK/sb-ph" -c "$WORK/json-ph-singbox.json" >"$WORK/client-singbox-ph.log" 2>&1
      sbl=$WORK/client-singbox-ph.log port=$mport
    fi
    sp=$LAST_PID
    wait_for 15 "the placeholder client ($k) to listen" cns_listening "$port" && alive "$sp" || { redact <"$sbl" | tail -n 8; die "the $k client did not start with the placeholder"; }
    t_fail=$(date +%s.%N) rc=0
    cns "$cli7_PID" curl -s -m 10 -o /dev/null --socks5-hostname "127.0.0.1:$port" "http://$WHOAMI/json-placeholder-$k" || rc=$?
    t_fail=$(python3 -c "print(round($(date +%s.%N) - $t_fail, 1))")
    [ "$rc" != 0 ] || die "a request through the $k placeholder succeeded"
    python3 -c "import sys; sys.exit(0 if $t_fail <= 5 else 1)" || die "the $k placeholder took $t_fail s to fail (want it to fail fast, under 5 s)"
    [ -z "$(log_srcs json-placeholder-$k)" ] || die "a request through the $k placeholder reached the fake internet"
    say "placeholder in $k: curl failed in $t_fail s (exit $rc), nothing reached the fake internet"
    stop_pid "$sp"
  done
  api UserService/SetUsersEnabled "{\"userIds\":[\"$gina\"],\"enabled\":true}" | jq -e '.users[0].status == "USER_STATUS_ACTIVE"' >/dev/null || die "could not enable the fixture user again"
  wait_for 40 "the real documents after enabling" docs_ready || die "after enabling the person the documents are not back to the servers"
  pass "disabled person: both formats are one entry named '$note' (Xray remarks, sing-box selector and tag) on a socks outbound to 127.0.0.1:1; running it fails fast and nothing reaches the fake internet; enabled again, the servers are back"
  pass "tunnels.7 took $(($(date +%s) - t0)) s"
}
