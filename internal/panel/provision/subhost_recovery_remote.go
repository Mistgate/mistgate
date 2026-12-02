//go:build !js

package provision

// Fixed commands for the managed Linux layout. No role, path, metadata, or identity digest is put in argv;
// only the action and public change identifier are arguments, and all state travels inside SSH streams.
const recoveryScriptPrelude = `set -eu
export LC_ALL=C
exec 2>/dev/null
umask 077
action="$1"
change="$2"
dir=/var/lib/mistgate-node
bin=/usr/local/bin/mistgate-node
unit=mistgate-node.service
meta="$dir/agent.json"
backup="$dir/.subhost-recovery-$change"
new_file="$dir/.subhost-recovery-new.$change"
saved_file="$dir/.subhost-recovery-before.$change"
restore_file="$dir/.subhost-recovery-restore.$change"
limit=262144

[ "$(id -u)" = 0 ] || exit 20
[ -d "$dir" ] && [ ! -L "$dir" ] && [ "$(stat -c '%u:%a' "$dir")" = 0:700 ] || exit 21

agent_stamp() {
  [ "$(systemctl show -p LoadState --value "$unit")" = loaded ] || return 1
  start=$(systemctl show -p ExecStart --value "$unit") || return 1
  case "$start" in
    "{ path=$bin ; argv[]=$bin run --state-dir $dir ; "*) ;;
    *) return 1 ;;
  esac
  [ -f "$bin" ] && [ ! -L "$bin" ] || return 1
  stamp=$(stat -c '%s:%d:%i:%y:%z' "$bin") || return 1
  bin_size=${stamp%%:*}
  [ "$bin_size" -gt 0 ] && [ "$bin_size" -le 268435456 ] || return 1
  printf '%s\n' "$stamp"
}

agent_format() {
  # Go reflection encodes the field name, a tag-length byte, then the exact struct tag.
  # These are agent metadata fields, not generated protobuf fields (whose tags start with protobuf).
  # Also require the route dial implementation (Go pclntab) and the acknowledgement field from StatsBatch.
  grep -aqF -- "$(printf 'SubHostAccess\040json:"sub_host_access,omitempty"')" "$bin" &&
    grep -aqF -- "$(printf 'ControlAgents\037json:"control_agents,omitempty"')" "$bin" &&
    grep -aqF -- 'github.com/mistgate/mistgate/internal/node/agent.(*Agent).dialSubHostAccess' "$bin" &&
    grep -aqF -- 'SubHostMoveReceiptxprotobuf:"bytes,17,opt,name=sub_host_move_receipt,' "$bin"
}

agent_cert() {
  identity="$dir/identity.pem"
  [ -f "$identity" ] && [ ! -L "$identity" ] && [ "$(stat -c '%s' "$identity")" -le 16384 ] || return 1
  cert_public=$(openssl x509 -in "$identity" -noout -pubkey) || return 1
  key_public=$(openssl pkey -in "$identity" -passin pass: -pubout) || return 1
  [ -n "$cert_public" ] && [ "$cert_public" = "$key_public" ] || return 1
  fingerprint=$(openssl x509 -in "$identity" -noout -sha256 -fingerprint) || return 1
  printf '%s\n' "${fingerprint#*=}" | tr -d ':' | tr 'A-F' 'a-f'
}

assert_port() {
  [ "$action" = host ] || return 0
  listeners=$(ss -H -ltnp 'sport = :443') || return 1
  [ -n "$listeners" ] || return 0
  [ "$1" = managed ] || return 1
  pid=$(systemctl show -p MainPID --value "$unit") || return 1
  [ "$pid" != 0 ] && [ -n "$pid" ] || return 1
  printf '%s\n' "$listeners" | awk -v owned="pid=$pid," '
    {
      line=$0; found=0
      while (match(line, /pid=[0-9]+,/)) {
        if (substr(line, RSTART, RLENGTH) != owned) exit 1
        found=1; line=substr(line, RSTART+RLENGTH)
      }
      if (!found) exit 1
    }'
}

check_meta() {
  [ -f "$1" ] && [ ! -L "$1" ] || return 1
  size=$(stat -c '%s' "$1") || return 1
  [ "$size" -gt 0 ] && [ "$size" -le "$limit" ]
}

backup_present() {
  [ -e "$backup" ] || [ -L "$backup" ]
}

check_backup() {
  check_meta "$backup" && [ "$(stat -c '%u:%a' "$backup")" = 0:600 ]
}

file_digest() {
  result=$(sha256sum -- "$1") || return 1
  printf '%s\n' "${result%% *}"
}
`

const recoveryReadScript = `IFS= read -r challenge || exit 20
stamp=$(agent_stamp) || exit 21
version=$(timeout 5 "$bin" version) || exit 21
version=$(printf '%s\n' "$version" | head -n 1)
agent_format || exit 21
[ "$(agent_stamp)" = "$stamp" ] || exit 24
cert=$(agent_cert) || exit 22
assert_port managed || exit 23
check_meta "$meta" || exit 20
meta_size=$size
backup_size=0
if backup_present; then
  check_backup || exit 24
  backup_size=$size
fi
proof=$(printf '%s\n%s\n' "$challenge" "$cert" |
  openssl dgst -sha256 -sign "$dir/identity.pem" -passin pass: |
  openssl base64 -A)
[ -n "$proof" ] || exit 22
printf '%s\n%s\n%s\n%s\n%s\n%s\n' "$version" "$stamp" "$cert" "$proof" "$meta_size" "$backup_size"
head -c "$((meta_size + 1))" -- "$meta"
if [ "$backup_size" -gt 0 ]; then
  head -c "$((backup_size + 1))" -- "$backup"
fi
`

const recoveryApplyScript = `IFS= read -r want_stamp && IFS= read -r want_cert && IFS= read -r want_meta && IFS= read -r want_backup && IFS= read -r want_size || exit 20
case "$want_size" in ''|*[!0-9]*) exit 20 ;; esac
[ "$want_size" -le "$limit" ] || exit 20

# Hold a separate operation lock even when the agent is stopped. The stable metadata lock is taken
# *after* stopping it, so an agent saving its state during shutdown can still finish.
exec 8<"$dir"
flock -n -x 8 || exit 24

stopped=no
post_digest=
restart_agent() {
  timeout 35 systemctl start "$unit" || return 1
  pid=$(systemctl show -p MainPID --value "$unit") || return 1
  [ "$pid" != 0 ] && [ -n "$pid" ] || return 1
  sleep 1
  systemctl is-active --quiet "$unit" && [ "$pid" = "$(systemctl show -p MainPID --value "$unit")" ]
}
lock_meta() {
  lock="$meta.lock"
  [ ! -L "$lock" ] || return 1
  exec 9>>"$lock"
  flock -w 5 -x 9
}
restore_meta() {
  timeout 15 systemctl stop "$unit" || return 1
  [ "$(systemctl show -p MainPID --value "$unit")" = 0 ] || return 1
  lock_meta || return 1
  # A restarted agent or set-panel may have written newer state. Never replace
  # it, and never restore an earlier invocation's business backup.
  [ "$(agent_cert)" = "$want_cert" ] && check_meta "$meta" &&
    [ "$(file_digest "$meta")" = "$post_digest" ] || return 0
  check_meta "$saved_file" && [ "$(file_digest "$saved_file")" = "$want_meta" ] || return 1
  cat -- "$saved_file" >"$restore_file" &&
    chown --reference="$meta" -- "$restore_file" &&
    chmod 0600 -- "$restore_file" &&
    sync -- "$restore_file" &&
    mv -T -- "$restore_file" "$meta" &&
    sync -- "$dir"
}
finish() {
  status=$?
  trap - EXIT
  trap '' HUP INT TERM
  exec 9>&-
  if [ -n "$post_digest" ]; then
    # Only this invocation's edit can be rolled back.
    if restore_meta; then
      exec 9>&-
      restart_agent || status=25
    else
      status=25
    fi
  elif [ "$stopped" = yes ]; then
    restart_agent || status=25
  fi
  if ! rm -f -- "$new_file" "$restore_file" "$saved_file" || ! sync -- "$dir"; then
    [ "$status" -ne 0 ] || status=20
  fi
  exit "$status"
}

check_cas() {
  stamp=$(agent_stamp) || exit 21
  [ "$stamp" = "$want_stamp" ] || exit 24
  cert=$(agent_cert) || exit 22
  [ "$cert" = "$want_cert" ] || exit 22
  check_meta "$meta" && [ "$(file_digest "$meta")" = "$want_meta" ] || exit 24
  if backup_present; then
    check_backup && [ "$(file_digest "$backup")" = "$want_backup" ] || exit 24
  else
    [ "$want_backup" = none ] || exit 24
  fi
}

check_cas
assert_port managed || exit 23
# An interrupted invocation may have left private files here. These names
# belong only to this change and can be reclaimed while holding its operation lock.
rm -f -- "$new_file" "$saved_file" "$restore_file"
trap finish EXIT
trap 'exit 20' HUP INT TERM
if [ "$want_size" -gt 0 ]; then
  # Get the full bounded upload before stopping the unit. An interrupted upload cannot change agent.json.
  : >"$new_file"
  head -c "$((want_size + 1))" >"$new_file"
  [ "$(stat -c '%s' "$new_file")" = "$want_size" ] || exit 20
  stopped=yes
  timeout 35 systemctl stop "$unit" || exit 25
  [ "$(systemctl show -p MainPID --value "$unit")" = 0 ] || exit 25
  lock_meta || exit 24
  check_cas
  assert_port free || exit 23

  cat -- "$meta" >"$saved_file"
  sync -- "$saved_file"
  if [ "$action" != agent ] && ! backup_present; then
    # Business cancellation (or its replay) needs the protected change backup
    # until the unit starts. An access-only repair has no cancellation path.
    ln -T -- "$saved_file" "$backup" || exit 24
    sync -- "$dir"
  fi
  chown --reference="$meta" -- "$new_file"
  chmod 0600 -- "$new_file"
  sync -- "$new_file"
  post_digest=$(file_digest "$new_file")
  [ "$post_digest" != "$want_meta" ] || { post_digest=; exit 24; }
  mv -T -- "$new_file" "$meta"
  sync -- "$dir"
  exec 9>&-
fi

# A repeat after a lost SSH response or interrupted start may already have the desired bytes. Start
# is a no-op on an active unit and must still succeed before deleting its protected original.
if [ "$want_size" -gt 0 ] || [ "$want_backup" != none ] || [ "$action" != cancel ]; then
  # A no-write replay can restart the unit, but has no edit to roll back.
  restart_agent || exit 25
  post_digest=
  stopped=no
fi
if backup_present; then
  rm -f -- "$backup"
  sync -- "$dir"
fi
`
