#!/usr/bin/env bash
# Linux DEV supervisor. Managed mode uses the same path and rules, with a
# prebuilt, root-installed agent and a stable systemd runtime directory.
# Usage: script uplink dns controller-gid denied-prefix [denied-prefix ...]
# The dedicated link and firewall are on the actual outer Linux host, not DinD.
# Pin the existing operator-owned inventory to the lifetime of a generation.
# This is local Linux evidence, not proof of completeness or upstream aliases.
inventory_fingerprint() {
  local path=$1 before after digest
  [[ ! -L $path && -f $path && $(stat -Lc '%u:%a' "$path") == 0:600 ]] || return 1
  before=$(stat -Lc '%d:%i:%u:%a:%s:%y:%z' "$path") || return 1
  [[ $(stat -Lc '%s' "$path") -le 262144 ]] || return 1
  digest=$(sha256sum "$path") || return 1
  after=$(stat -Lc '%d:%i:%u:%a:%s:%y:%z' "$path") || return 1
  [[ $before == "$after" && ! -L $path ]] || return 1
  printf '%s\n%s\n' "$before" "${digest%% *}"
}
verify_managed_inventory() {
  if [[ ${dind:-0} == 1 ]]; then
    [[ ! -L $installed && $(stat -Lc "%d:%i" "$installed") == "$installedidentity" && ! -L $installed/agent && $(stat -Lc "%d:%i:%u:%a:%s:%y:%z" "$installed/agent") == "$agentidentity" && $(sha256sum "$installed/agent") == "$agentdigest" ]]
    return
  fi
  if [[ -n ${authority_daemon:-} ]]; then
    [[ $(inventory_fingerprint "$installed/authority-daemon") == "$authority_marker" ]] || return 1
    [[ $("$installed/agent" authority-verify /etc/nelvi/native-egress.authority "$authority_daemon" "$installed/arguments") == "$authority_generation" ]] || return 1
    if (( SECONDS >= ${authority_next_check:-0} )); then
      [[ $(timeout 1s docker --host unix:///var/run/docker.sock info --format "{{.ID}}") == "$authority_daemon" ]] || return 1
      authority_next_check=$((SECONDS+1))
    fi
  elif [[ -e $installed/authority-daemon || -L $installed/authority-daemon ]]; then
    return 1
  fi
  [[ ! -L $installed && -d $installed && $(stat -Lc '%u:%a' "$installed") == 0:700 &&
     $(stat -Lc '%d:%i' "$installed") == "$installedidentity" &&
     $(inventory_fingerprint "$installed/arguments") == "$inventoryidentity" ]]
}
# DinD recovery is scoped to the private carrier. The generation intent is
# committed before the first network mutation. Random names plus an atomic
# nft ownership marker permit cleanup even if SIGKILL interrupts setup.
dind_log() {
  local message=$* dir=/var/lib/docker/nelvi-recovery line
  line="$(date -u +%FT%TZ) $message"
  printf '%s\n' "$line" >&2
  # The engine volume survives carrier replacement. No secrets or raw Docker
  # inspection output are logged here. Keep at most two bounded files.
  (
    umask 077
    mountpoint -q /var/lib/docker || exit 0
    [[ -d /var/lib/docker && ! -L /var/lib/docker ]] || exit 0
    mkdir -m 0700 -- "$dir" 2>/dev/null || true
    [[ ! -L $dir && -d $dir && $(stat -c '%u:%a' "$dir") == 0:700 ]] || exit 0
    [[ ! -L $dir/lock && ! -L $dir/events.log && ! -L $dir/events.previous ]] || exit 0
    [[ ! -e $dir/lock || ( -f $dir/lock && $(stat -c '%u:%a:%h' "$dir/lock") == 0:600:1 ) ]] || exit 0
    exec 6>>"$dir/lock"
    flock -w 1 6 || exit 0
    for f in "$dir/events.log" "$dir/events.previous"; do
      [[ ! -e $f || ( -f $f && $(stat -c '%u:%a:%h' "$f") == 0:600:1 ) ]] || exit 0
    done
    if [[ -f $dir/events.log && $(stat -c %s "$dir/events.log") -ge 1048576 ]]; then
      mv -fT -- "$dir/events.log" "$dir/events.previous" || exit 0
    fi
    printf '%s\n' "$line" >> "$dir/events.log"
  ) 2>/dev/null || true
}

dind_names() {
  [[ $1 =~ ^[0-9a-f]{32}$ ]] || return 1
  generation=$1
  ns="nelvi-egress-$generation"
  ingress="ne${generation:0:13}"
  marker="owner_$generation"
}

# Only exact, generated names are eligible. No other link, namespace, table or
# Docker rule may be removed. Return failure if observation itself fails.
dind_link_exists() {
  local links
  links=$(ip -o link show) || return 2
  awk -v own="$1" '$2 == own ":" || index($2, own "@") == 1 {found=1} END {exit !found}' <<< "$links"
}

dind_remove_forward() {
  local binary=$1 tag=$2 dev=$3 up=$4 rules status; shift 4
  # Docker may have replaced or removed its chain while the guard was down.
  rules=$("$binary" -w 2 -S) || return 1
  if ! grep -Fxq -- '-N DOCKER-USER' <<< "$rules"; then return 0; fi
  local -a rule=("$@" -m comment --comment "$tag" -j ACCEPT)
  if "$binary" -w 2 -C DOCKER-USER "${rule[@]}" 2>/dev/null; then
    "$binary" -w 2 -D DOCKER-USER "${rule[@]}" || return 1
  else
    status=$?; [[ $status == 1 ]] || return 1
  fi
  if "$binary" -w 2 -C DOCKER-USER "${rule[@]}" 2>/dev/null; then return 1; else [[ $? == 1 ]]; fi
}

dind_clean_work() {
  local name path
  [[ ! -L $work && -d $work && $(stat -c '%u:%g:%a' "$work") == 0:65532:750 ]] || return 1
  for name in ready guard-state guard.nft agent namespace; do
    path=$work/$name
    [[ ! -L $path && ( ! -e $path || ( -f $path && $(stat -c %u "$path") == 0 ) ) ]] || return 1
  done
  rm -f -- "$work/ready" "$work/guard-state" "$work/guard.nft" "$work/agent" "$work/namespace" || return 1
  if [[ -e $work/private || -L $work/private ]]; then
    [[ ! -L $work/private && -d $work/private ]] || return 1
    case $(stat -c '%u:%g:%a' "$work/private") in
      65532:65532:750|65532:65532:700|0:0:700|0:65532:700) ;;
      *) return 1 ;;
    esac
    [[ ! -L $work/private/egress.sock && ( ! -e $work/private/egress.sock || -S $work/private/egress.sock ) ]] || return 1
    rm -f -- "$work/private/egress.sock" && rmdir -- "$work/private" || return 1
  fi
  [[ -z $(ls -A -- "$work") ]]
}

dind_recover_generation() {
  local saved_token saved_uplink saved_ipt saved_work saved_net extra tables detail status path
  [[ ! -L $recovery && -f $recovery && $(stat -c '%u:%a:%h' "$recovery") == 0:600:1 && $(stat -c %s "$recovery") -le 256 ]] || return 1
  read -r saved_token saved_uplink saved_ipt saved_work saved_net extra < "$recovery" || return 1
  [[ -z $extra && $saved_uplink =~ ^[a-zA-Z][a-zA-Z0-9_.-]{0,14}$ && $saved_ipt =~ ^iptables(-legacy|-nft)?$ && $saved_work =~ ^[0-9]+:[0-9]+$ && $saved_net =~ ^[0-9]+:[0-9]+$ ]] || return 1
  [[ ! -L $work && -d $work && $(stat -c '%u:%g:%a' "$work") == 0:65532:750 ]] || return 1
  [[ $saved_work == "$(stat -Lc '%d:%i' "$work")" || $saved_net != "$(stat -Lc '%d:%i' /proc/self/ns/net)" ]] || return 1
  dind_names "$saved_token" || return 1
  # Revoke all new leases immediately, including the Lab's linked heartbeat.
  [[ ! -L $work/ready && ! -L $work/guard-state ]] || return 1
  rm -f -- "$work/ready" "$work/guard-state" || return 1
  if dind_link_exists "$ingress"; then
    detail=$(ip -d -o link show dev "$ingress") || return 1
    [[ $detail =~ (^|[[:space:]])veth([[:space:]]|$) ]] || return 1
    ip link set dev "$ingress" down && ip link del dev "$ingress" || return 1
  else
    status=$?; [[ $status == 1 ]] || return 1
  fi
  path=${netns_dir:-/run/netns}/$ns
  if [[ -e $path || -L $path ]]; then
    [[ ! -L $path && $(stat -c %u "$path") == 0 ]] || return 1
    if ! ip netns del "$ns"; then
      # An unmounted handle can survive a carrier restart. A regular empty
      # file with this generation's exact random name is safe to remove.
      if [[ -e $path ]]; then
        if mountpoint -q "$path"; then umount -- "$path" || return 1; else [[ $? == 32 ]] || return 1; fi
        [[ -f $path && ! -L $path && $(stat -c '%u:%s:%h' "$path") == 0:0:1 ]] || return 1
        rm -f -- "$path" || return 1
      fi
    fi
    [[ ! -e $path && ! -L $path ]] || return 1
  fi
  dind_remove_forward "$saved_ipt" "$marker" "$ingress" "$saved_uplink" -i "$ingress" -o "$saved_uplink" -s "$source/32" || return 1
  dind_remove_forward "$saved_ipt" "$marker" "$ingress" "$saved_uplink" -i "$saved_uplink" -o "$ingress" -d "$source/32" -m conntrack --ctstate ESTABLISHED || return 1
  tables=$(nft list tables) || return 1
  if grep -Fxq 'table inet nelvi_native_egress' <<< "$tables"; then
    # The marker is installed in the same atomic batch as the filter rules.
    # Changed owned rules may be repaired; a replacement table is not ours.
    nft list chain inet nelvi_native_egress "$marker" >/dev/null 2>&1 || return 1
    nft delete table inet nelvi_native_egress || return 1
  fi
  dind_clean_work || return 1
  rm -f -- "$recovery" || return 1
  dind_log "EGRESS_GENERATION_RECLAIMED generation=$saved_token"
}

dind_guard_ready() {
  local base=/run/nelvi-native-egress p ns=nelvi-egress-dev net now stamp
  [[ ! -L $base/ready && -f $base/ready && $(stat -c '%u:%a' "$base/ready") == 0:600 && -S $base/private/egress.sock && ! -L $base/guard-state && -f $base/guard-state && $(stat -c '%u:%a' "$base/guard-state") == 0:600 ]] || return 1
  read -r p < "$base/ready" || return 1
  [[ $p =~ ^[1-9][0-9]*$ ]] && kill -0 "$p" 2>/dev/null || return 1
  if [[ -e $base/namespace || -L $base/namespace ]]; then
    [[ ! -L $base/namespace && -f $base/namespace && $(stat -c '%u:%a' "$base/namespace") == 0:600 ]] || return 1
    read -r ns < "$base/namespace" || return 1
    [[ $ns =~ ^nelvi-egress-[0-9a-f]{32}$ ]] || return 1
  fi
  net=$(stat -Lc '%d:%i' "/run/netns/$ns") || return 1
  [[ $(stat -Lc '%d:%i' "/proc/$p/ns/net") == "$net" ]] || return 1
  now=$(date +%s); stamp=$(stat -c %Y "$base/guard-state") || return 1
  (( now >= stamp && now - stamp < 3 ))
}

dind_terminate_child() {
  local p=$1 i
  kill -TERM "$p" 2>/dev/null || true
  for i in {1..20}; do
    if ! kill -0 "$p" 2>/dev/null; then wait "$p" 2>/dev/null || true; return; fi
    sleep .25
  done
  kill -KILL "$p" 2>/dev/null || true
  wait "$p" 2>/dev/null || true
}

# Docker events are diagnostic evidence, not authority to delete resources.
# Full kernel snapshots below remain authoritative even when events are lost.
# The stream reconnects after daemon loss; record only bounded safe fields.
dind_events() {
  local since=0 line stamp type action actor code
  trap 'exit 0' TERM INT
  since=$(date +%s)
  while :; do
    while IFS=' ' read -r stamp type action actor code; do
      [[ $stamp =~ ^[0-9]+$ && $actor =~ ^[0-9a-f]{12,64}$ ]] || continue
      since=$stamp
      case "$type:$action" in
        container:die|container:oom|container:restart|container:start|container:stop|network:create|network:destroy|network:connect|network:disconnect)
          [[ ${code:-} =~ ^[0-9]{1,3}$ ]] || code=-
          dind_log "DOCKER_EVENT type=$type action=$action id=$actor exit=$code" ;;
      esac
    done < <(timeout 15s docker --host unix:///var/run/docker.sock events --since "$since" --filter type=container --filter type=network --format '{{.Time}} {{.Type}} {{.Action}} {{.Actor.ID}} {{index .Actor.Attributes "exitCode"}}' 2>/dev/null)
    # Replay at most one stream window; duplicates are diagnostic only.
    stamp=$(date +%s); if (( stamp - since > 30 )); then since=$((stamp-30)); fi
    sleep 1
  done
}

# Sourcing defines functions without executing the supervisor. Regression
# tests replace all kernel commands and use private filesystem fixtures.
[[ ${BASH_SOURCE[0]} == "$0" ]] || return 0
set -euo pipefail
umask 077
[[ $(uname -s) == Linux && $(id -u) == 0 ]] || { echo 'Linux root required' >&2; exit 77; }
managed=0
if [[ $# == 1 && $1 == --wait-ready ]]; then
  for i in {1..120}; do
    if dind_guard_ready 2>/dev/null; then exit 0; fi
    sleep .25
  done
  exit 1
fi
if [[ $# == 1 && $1 == --dind-status ]]; then
  if dind_guard_ready 2>/dev/null; then echo 'EGRESS_READY'; else echo 'EGRESS_RECOVERING'; fi
  timeout 3s docker --host unix:///var/run/docker.sock ps -a --filter label=org.nelvi.managed=true --format '{{.ID}} {{.Status}}'
  exit
fi
if [[ $# == 1 && $1 == --dind-events ]]; then dind_events; exit; fi
# DinD-only managed mode: the root-owned local routing namespace is the
# inventory authority. No external files, physical adapter or host socket.
if [[ $# == 1 && $1 == --dind-supervise ]]; then
  child=''; delay=1; daemon=''; events=''
  stop_dind() {
    trap - TERM INT
    if [[ -n $child ]]; then dind_terminate_child "$child"; fi
    if [[ -n $events ]]; then dind_terminate_child "$events"; fi
    exit 0
  }
  trap stop_dind TERM INT
  setpriv --pdeathsig TERM "$0" --dind-events & events=$!
  while :; do
    if ! kill -0 "$events" 2>/dev/null; then wait "$events" || true; setpriv --pdeathsig TERM "$0" --dind-events & events=$!; fi
    if daemon=$(timeout 3s docker --host unix:///var/run/docker.sock info --format '{{.ID}}' 2>/dev/null) && [[ -n $daemon ]]; then
      started=$SECONDS
      setpriv --pdeathsig TERM "$0" --dind-once & child=$!
      last_ready=$started; was_ready=0; status=0
      while kill -0 "$child" 2>/dev/null; do
        if dind_guard_ready 2>/dev/null; then last_ready=$SECONDS; was_ready=1; fi
        if (( (was_ready && SECONDS-last_ready >= 5) || (!was_ready && SECONDS-started >= 45) )); then
          dind_log 'EGRESS_WATCHDOG_TIMEOUT'; dind_terminate_child "$child"; status=124; break
        fi
        sleep .5
      done
      if [[ $status == 0 ]]; then wait "$child" || status=$?; fi; child=''
      dind_log "EGRESS_GENERATION_EXIT status=$status duration=$((SECONDS-started))s"
      if (( SECONDS-started >= 10 )); then delay=1; fi
    else
      dind_log 'EGRESS_WAITING_FOR_INNER_DOCKER'
    fi
    # Unbounded attempts, bounded exponential delay. No permanent retry cap.
    sleep "$delay" & child=$!; wait "$child" || true; child=''
    delay=$((delay*2)); if (( delay > 15 )); then delay=15; fi
  done
fi
dind=0
if [[ $# == 1 && $1 == --dind-once ]]; then
  managed=1; dind=1
  installed=/usr/local/lib/nelvi-native-egress
  [[ ! -L $installed && -d $installed && $(stat -Lc '%u:%a' "$installed") == 0:700 && ! -L $installed/agent && $(stat -Lc '%u:%a' "$installed/agent") == 0:755 ]] || exit 1
  installedidentity=$(stat -Lc '%d:%i' "$installed")
  agentidentity=$(stat -Lc '%d:%i:%u:%a:%s:%y:%z' "$installed/agent")
  agentdigest=$(sha256sum "$installed/agent")
  daemon=$(timeout 3s docker --host unix:///var/run/docker.sock info --format '{{.ID}}')
  [[ -n $daemon ]] || exit 1
  # Recover before selecting an uplink: the old generation might be the
  # reason the routing inventory is inconsistent or the subnet occupied.
  work=/run/nelvi-native-egress
  recovery=/run/nelvi-native-egress-generation
  netns_dir=/run/netns
  [[ ! -L /run && $(stat -c %u /run) == 0 && ! -L $netns_dir ]] || exit 1
  source=10.253.253.2
  [[ ! -L /run/nelvi-native-egress-dev.lock ]] || exit 1
  exec 9>/run/nelvi-native-egress-dev.lock
  flock -n 9 || exit 1
  if [[ -e $recovery || -L $recovery ]]; then
    dind_recover_generation || { dind_log 'EGRESS_RECOVERY_OWNERSHIP_OR_KERNEL_CHECK_FAILED'; exit 1; }
  fi
  # Exactly one ordinary default route; never choose an ambiguous uplink.
  defaults=$(ip -4 route show default)
  [[ $(printf '%s\n' "$defaults" | wc -l) == 1 ]] || exit 1
  uplink=$(awk '{for(i=1;i<NF;i++) if($i=="dev") print $(i+1)}' <<< "$defaults")
  [[ $uplink =~ ^[a-zA-Z][a-zA-Z0-9_.-]{0,14}$ && $uplink != lo ]] || exit 1
  # The resolver is part of the guard policy, never supplied by an app or
  # Docker's private DNS. The observed inventory is added below.
  set -- "$uplink" 1.1.1.1 65532 127.0.0.0/8
fi
# The signed installation uses one supervising parent for bounded generation
# recovery. A new generation is never started while an update owns the host
# or coordination lock. Initial startup is already owned by the installer.
if [[ $# == 1 && $1 == --managed-authority ]]; then
  export PATH=/usr/sbin:/usr/bin:/sbin:/bin
  child=''; recovery_locked=0; ever_ready=0; attempts=0
  release_recovery() {
    if [[ $recovery_locked == 1 ]]; then
      exec 7<&- 8>&-
      recovery_locked=0
    fi
  }
  stop_recovery() {
    trap - TERM INT
    if [[ -n $child ]]; then kill -TERM "$child" 2>/dev/null || true; wait "$child" 2>/dev/null || true; fi
    release_recovery
    exit 0
  }
  trap stop_recovery TERM INT
  acquire_recovery() {
    local lock=/run/nelvi-native-egress-update.lock dir=/run/nelvi-native-egress
    [[ ! -L /run && -d /run && $(stat -Lc "%u" /run) == 0 ]] || return 1
    if [[ ! -e $lock && ! -L $lock ]]; then (set -o noclobber; : > "$lock") 2>/dev/null || true; fi
    [[ ! -L $lock && -f $lock && $(stat -Lc '%u:%a' "$lock") == 0:600 && ! -L $dir && -d $dir && $(stat -Lc '%u:%a' "$dir") == 0:750 ]] || return 1
    exec 8<>"$lock"
    if ! flock -n 8; then exec 8>&-; return 1; fi
    exec 7<"$dir"
    if ! flock -n 7; then exec 7<&- 8>&-; return 1; fi
    recovery_locked=1
  }
  while :; do
    if (( ever_ready )); then
      if (( attempts >= 3 )); then exit 1; fi
      attempts=$((attempts+1))
      sleep 5 & child=$!; wait "$child" || true; child=''
      if ! acquire_recovery; then continue; fi
    fi
    "$0" --managed-authority-once 7<&- 8>&- & child=$!
    ready_this=0
    while kill -0 "$child" 2>/dev/null; do
      if [[ $ready_this == 0 && -f /run/nelvi-native-egress/ready && ! -L /run/nelvi-native-egress/ready && -S /run/nelvi-native-egress/private/egress.sock ]] && read -r ready_pid < /run/nelvi-native-egress/ready && [[ $ready_pid =~ ^[1-9][0-9]*$ ]] && kill -0 "$ready_pid" 2>/dev/null; then
        ready_this=1; ever_ready=1
        release_recovery
      fi
      sleep .25
    done
    wait "$child" || true; child=''
    release_recovery
    (( ever_ready )) || exit 1
  done
fi
if [[ $# == 1 && ( $1 == --managed || $1 == --managed-authority-once ) ]]; then
  managed=1
  export PATH=/usr/sbin:/usr/bin:/sbin:/bin
  installed=/usr/local/lib/nelvi-native-egress
  # Never evaluate shell configuration or consume environment-provided paths.
  [[ ! -L $installed && -d $installed && $(stat -Lc '%u:%a' "$installed") == 0:700 && ! -L $installed/agent && $(stat -Lc '%u:%a' "$installed/agent") == 0:755 ]] || exit 1
  installedidentity=$(stat -Lc '%d:%i' "$installed")
  inventoryidentity=$(inventory_fingerprint "$installed/arguments") || exit 1
  authority_daemon=""
  if [[ $1 == --managed-authority-once ]]; then
    authority_marker=$(inventory_fingerprint "$installed/authority-daemon") || exit 1
    read -r authority_daemon < "$installed/authority-daemon"
    [[ -n $authority_daemon && $(timeout 1s docker --host unix:///var/run/docker.sock info --format "{{.ID}}") == "$authority_daemon" ]] || exit 1
    authority_snapshot=$("$installed/agent" authority-verify /etc/nelvi/native-egress.authority "$authority_daemon" "$installed/arguments" --snapshot) || exit 1
    mapfile -t authorized <<< "$authority_snapshot"
    authority_generation=${authorized[0]}
    arguments=("${authorized[@]:1}")
  elif [[ -e $installed/authority-daemon || -L $installed/authority-daemon ]]; then
    exit 1
  fi
  if [[ -z $authority_daemon ]]; then mapfile -t arguments < "$installed/arguments"; fi
  verify_managed_inventory || exit 1
  set -- "${arguments[@]}"
fi
[[ $# -ge 4 && $# -le 4099 ]] || { echo 'Uplink, DNS, controller GID and denied inventory required' >&2; exit 77; }
for tool in ip nft setpriv flock sha256sum; do command -v "$tool" >/dev/null || { echo "BLOCKED: missing $tool" >&2; exit 77; }; done
if [[ $managed == 0 ]]; then command -v go >/dev/null || exit 77; fi
uplink=$1 dns=$2 gid=$3; shift 3
[[ $uplink =~ ^[a-zA-Z][a-zA-Z0-9_.-]{0,14}$ && $gid =~ ^[1-9][0-9]{0,8}$ ]] || exit 1
[[ $(cat /proc/sys/net/ipv4/ip_forward) == 1 ]] || { echo 'Host forwarding not enabled; refusing to change global settings' >&2; exit 1; }
# The historical host-only path retains its fixed link. DinD uses a unique
# generation below, never adopting existing resources by a fixed name.
ns=nelvi-egress-dev; ingress=nelvi-egress0; peer=egress0
source=10.253.253.2; gateway=10.253.253.1; subnet=10.253.253.0/30
[[ $uplink != "$ingress" && $uplink != lo ]] || exit 1
ip link show dev "$uplink" >/dev/null
[[ -z $(ip -4 route show table all match "$subnet" | grep -v '^default' || true) ]] || { echo 'DEV subnet already routed' >&2; exit 1; }
# The lock is host-local, and the existing table is never overwritten.
if [[ $dind == 0 ]]; then
  exec 9>/run/nelvi-native-egress-dev.lock
  flock -n 9 || exit 1
fi
tables=$(nft list tables) || exit 1
if ip link show dev "$ingress" >/dev/null 2>&1 || [[ -e /run/netns/$ns || -L /run/netns/$ns ]] || grep -Fxq 'table inet nelvi_native_egress' <<< "$tables"; then echo 'Existing egress resources; refusing to reuse' >&2; exit 1; fi
work=/run/nelvi-native-egress
# Stable outer-host directory for a deliberate read-only controller bind.
# Never reuse a previous generation or overwrite existing host resources.
if [[ $managed == 1 ]]; then
  # systemd preserves the directory across service restarts. A directory bind
  # can therefore retain its identity, but every new socket is a new lease.
  [[ ! -L $work && $(stat -Lc '%u' "$work") == 0 && -z $(ls -A -- "$work") ]] || { echo 'Unclean managed runtime directory; refusing reuse' >&2; exit 1; }
else
  (umask 077; mkdir -- "$work") || { echo "Existing native egress directory; refusing reuse" >&2; exit 1; }
fi
workidentity=$(stat -Lc "%d:%i" "$work")
namespace=0; link=0; firewall=0; pid=''; ruleshash=''; linkindex=''; nsidentity=''; privateidentity=''; ipt=''; forward_out=0; forward_in=0
if [[ $dind == 1 ]]; then
  [[ $(stat -c '%u:%g:%a' "$work") == 0:65532:750 ]] || exit 1
  # Select the actual Docker iptables backend, rather than a mutable alias.
  case $(iptables --version) in *nf_tables*) preferred=iptables-nft;; *legacy*) preferred=iptables-legacy;; *) preferred=iptables;; esac
  for candidate in "$preferred" iptables; do
    if command -v "$candidate" >/dev/null && "$candidate" -w 2 -S DOCKER-USER >/dev/null 2>&1; then ipt=$candidate; break; fi
  done
  [[ -n $ipt ]] || exit 1
  token=$(tr -d '-' < /proc/sys/kernel/random/uuid)
  dind_names "$token" || exit 1
  [[ ! -e /run/netns/$ns && ! -L /run/netns/$ns && $ingress != "$uplink" ]] || exit 1
  if dind_link_exists "$ingress"; then exit 1; else [[ $? == 1 ]] || exit 1; fi
  # The single atomic intent precedes all resource creation. A temporary
  # file is not authority; an interrupted write creates no resources.
  tmp=$(mktemp /run/nelvi-egress-intent.XXXXXXXX)
  printf '%s %s %s %s %s\n' "$generation" "$uplink" "$ipt" "$workidentity" "$(stat -Lc '%d:%i' /proc/self/ns/net)" > "$tmp"
  sync "$tmp"
  mv -T -- "$tmp" "$recovery"
  sync -f /run
  dind_log "EGRESS_GENERATION_START generation=$generation"
fi
cleanup() {
  if [[ $dind == 1 ]]; then
    # Reclaim on normal shutdown as well as after an interrupted generation.
    # Agent death closes its sockets; the link is removed before firewall rules.
    rm -f -- "$work/ready" "$work/guard-state"
    if [[ -n $pid ]]; then kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; fi
    dind_recover_generation || dind_log 'EGRESS_RECOVERY_PENDING'
    return
  fi
  # Cut the data path before terminating the server or removing rules.
  if [[ $link == 1 && -n $linkindex && $(cat "/sys/class/net/$ingress/ifindex" 2>/dev/null || true) == "$linkindex" ]]; then ip link set dev "$ingress" down || true; ip link del dev "$ingress" || true; fi
  if [[ -n $pid ]]; then kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; fi
  if [[ $namespace == 1 && -n $nsidentity && $(stat -Lc "%d:%i" "/run/netns/$ns" 2>/dev/null || true) == "$nsidentity" ]]; then ip netns del "$ns" || true; fi
  if [[ $forward_out == 1 ]]; then "$ipt" -D DOCKER-USER -i "$ingress" -o "$uplink" -s "$source/32" -j ACCEPT || true; fi
  if [[ $forward_in == 1 ]]; then "$ipt" -D DOCKER-USER -i "$uplink" -o "$ingress" -d "$source/32" -m conntrack --ctstate ESTABLISHED -j ACCEPT || true; fi
  # Preserve changed rules as evidence; never delete a replacement ruleset.
  if [[ $firewall == 1 && -n $ruleshash && $(rulehash || true) == "$ruleshash" ]]; then nft delete table inet nelvi_native_egress || true; fi
  if [[ $(stat -Lc "%d:%i" "$work" 2>/dev/null || true) == "$workidentity" ]]; then
    if [[ $managed == 1 ]]; then
      rm -f -- "$work/ready" "$work/guard-state" "$work/guard.nft" "$work/agent"
      if [[ -n $privateidentity && $(stat -Lc '%d:%i' "$work/private" 2>/dev/null || true) == "$privateidentity" ]]; then rm -rf -- "$work/private"; fi
    else rm -rf -- "$work"; fi
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
rulehash() { nft -s list table inet nelvi_native_egress | sha256sum | cut -d' ' -f1; }
# Docker starts restored containers asynchronously on boot. Wait for a bounded
# quiet interval before taking the guard baseline. Only the signed parent may recover.
if [[ $managed == 1 ]]; then
  outer_snapshot() { { ip -o -4 addr show && ip -4 route show table all && ip -4 rule show && nft -s list ruleset 2>/dev/null; } | sha256sum | cut -d" " -f1; }
  previous=""; quiet=0
  for i in {1..20}; do
    current=$(outer_snapshot)
    if [[ $current == "$previous" ]]; then quiet=$((quiet+1)); else quiet=0; fi
    if (( quiet >= 3 )); then break; fi
    previous=$current; sleep .5
  done
  (( quiet >= 3 )) || { echo "Host network topology did not settle" >&2; exit 1; }
fi
if [[ $dind == 1 ]]; then
  [[ $(ip -4 route show default) == "$defaults" ]] || exit 1
fi
# Include host IPv4 addresses and on-link subnets in addition to the mandatory
# external ingress inventory. The operator remains responsible for the outer
# topology and public aliases; no claim of complete discovery is made.
localout=$(ip -o -4 addr show | awk '{print $4}')
[[ -n $localout ]] || exit 1
mapfile -t localnets <<< "$localout"
# The rule generator requires masked prefixes. Add local host addresses /32;
# the local-address and connected-route checks also run throughout the lease.
for addr in "${localnets[@]}"; do set -- "$@" "${addr%/*}/32"; done
if [[ $managed == 1 ]]; then
  # Copy into the protected runtime path: the unprivileged agent cannot
  # traverse the root-only installation directory.
  install -m 0755 "$installed/agent" "$work/agent"
else
  root=$(cd -- "$(dirname -- "$0")/../.." && pwd)
  (cd "$root/src/backend" && CGO_ENABLED=0 go build -o "$work/agent" ./cmd/nelvi-native-egress)
fi
observed=$(ip -j -4 route show table all | "$work/agent" observed-route-prefixes) || exit 1
while IFS= read -r prefix; do [[ -z $prefix ]] && continue; set -- "$@" "$prefix"; done <<< "$observed"
"$work/agent" host-rules "$ingress" "$uplink" "$source" "$dns" "$@" > "$work/guard.nft"
if [[ $dind == 1 ]]; then printf 'add chain inet nelvi_native_egress %s\n' "$marker" >> "$work/guard.nft"; fi
# Only this dedicated source/link is masqueraded; no existing chains are edited.
printf 'add chain inet nelvi_native_egress native_snat { type nat hook postrouting priority srcnat; policy accept; }\nadd rule inet nelvi_native_egress native_snat iifname "%s" oifname "%s" ip saddr %s masquerade\n' "$ingress" "$uplink" "$source" >> "$work/guard.nft"
nft -c -f "$work/guard.nft"
nft -f "$work/guard.nft"; firewall=1; ruleshash=$(rulehash)
# Docker may set FORWARD to DROP. Permit only the owned link in its
# chain; the later nft guard still validates every packet and DNAT.
if [[ $dind == 1 ]]; then
  "$ipt" -w 2 -I DOCKER-USER 1 -i "$ingress" -o "$uplink" -s "$source/32" -m comment --comment "$marker" -j ACCEPT; forward_out=1
  "$ipt" -w 2 -I DOCKER-USER 1 -i "$uplink" -o "$ingress" -d "$source/32" -m conntrack --ctstate ESTABLISHED -m comment --comment "$marker" -j ACCEPT; forward_in=1
fi
# Firewall installed before the link is created or any route exists.
ip netns add "$ns"; namespace=1; nsidentity=$(stat -Lc "%d:%i" "/run/netns/$ns")
ip link add "$ingress" type veth peer name "$peer" netns "$ns"; link=1; linkindex=$(cat "/sys/class/net/$ingress/ifindex")
ip addr add "$gateway/30" dev "$ingress"
ip -n "$ns" addr add "$source/30" dev "$peer"
ip -n "$ns" link set lo up
ip link set "$ingress" up
ip -n "$ns" link set "$peer" up
ip -n "$ns" route add default via "$gateway" dev "$peer"
snapshot() { { ip -o -4 addr show && ip -4 route show table all && ip -4 rule show && ip -n "$ns" -o -4 addr show && ip -n "$ns" -4 route show table all && ip -n "$ns" -4 rule show; } | sha256sum | cut -d' ' -f1; }
topology=$(snapshot)
# Ensure no new external protected prefixes appeared between inventory collection and guard activation.
observed_after=$(ip -j -4 route show table all | "$work/agent" observed-route-prefixes "$ingress") || exit 1
local_after=$(ip -o -4 addr show | awk -v own="$ingress" '$2 != own {print $4}')
[[ $local_after == "$localout" ]] || { echo "Native egress local address inventory changed during setup" >&2; exit 1; }
[[ $observed_after == "$observed" ]] || { echo "Native egress route inventory changed during setup" >&2; exit 1; }
fullrules=$(nft -s list ruleset 2>/dev/null | sha256sum | cut -d' ' -f1)
if [[ $dind == 1 ]]; then
  case $ipt in iptables-legacy) iptsave=iptables-legacy-save;; iptables-nft) iptsave=iptables-nft-save;; *) iptsave=iptables-save;; esac
  ipt_rules() { "$iptsave" | sed -e '/^#/d' -e 's/ \[[0-9][0-9]*:[0-9][0-9]*\]$/ [0:0]/' | sha256sum | cut -d" " -f1; }
  ipt_baseline=$(ipt_rules) || exit 1
fi
# Controller can traverse and connect but cannot replace socket or agent.
chgrp "$gid" "$work"; chmod 0750 "$work"
mkdir "$work/private"; privateidentity=$(stat -Lc '%d:%i' "$work/private"); chown "65532:$gid" "$work/private"; chmod 0750 "$work/private"
chmod 0755 "$work/agent"
ip netns exec "$ns" setpriv --reuid 65532 --regid "$gid" --clear-groups --no-new-privs --bounding-set=-all --pdeathsig KILL "$work/agent" host-serve "$work/private/egress.sock" "$source" "$dns" "$@" 9>&- & pid=$!
for i in {1..40}; do [[ -S $work/private/egress.sock ]] && break; kill -0 "$pid" || exit 1; sleep .05; done
[[ -S $work/private/egress.sock ]] || exit 1
[[ $(stat -Lc '%u:%g:%a' "$work/private/egress.sock") == "65532:$gid:660" ]] || exit 1
if [[ $managed == 1 ]]; then
  verify_managed_inventory || { echo 'Native egress inventory changed; refusing readiness' >&2; exit 1; }
  if [[ $dind == 1 ]]; then printf '%s\n' "$ns" > "$work/namespace"; fi
  (umask 077; printf '%s\n' 'nelvi.native-egress-guard/v1' "$dns" "$@" > "$work/guard-state"; printf '%s\n' "$pid" > "$work/ready")
fi
if [[ $dind == 1 ]]; then dind_log "EGRESS_READY generation=$generation"; fi
printf 'DEV socket: %s\n' "$work/private/egress.sock"
# Loss/change of the guard or route snapshot tears down the path and all sockets.
# Polling is not an atomic kernel guarantee against concurrent privileged edits.
while kill -0 "$pid" 2>/dev/null; do
  [[ $(stat -Lc "%d:%i" "$work") == "$workidentity" && $(rulehash) == "$ruleshash" && $(nft -s list ruleset 2>/dev/null | sha256sum | cut -d' ' -f1) == "$fullrules" && $(snapshot) == "$topology" && $(stat -Lc "%d:%i" "/run/netns/$ns") == "$nsidentity" && $(cat "/sys/class/net/$ingress/ifindex") == "$linkindex" ]] || { echo 'Native egress guard changed; cutting DEV link' >&2; exit 1; }
  if [[ $dind == 1 ]]; then
    if (( SECONDS >= ${next_daemon_check:-0} )); then
      [[ $(timeout 1s docker --host unix:///var/run/docker.sock info --format '{{.ID}}' 2>/dev/null) == "$daemon" ]] || { dind_log 'EGRESS_INNER_DOCKER_UNAVAILABLE_OR_CHANGED'; exit 1; }
      next_daemon_check=$((SECONDS+2))
    fi
    [[ $(ipt_rules) == "$ipt_baseline" ]] || exit 1
    "$ipt" -w 2 -C DOCKER-USER -i "$ingress" -o "$uplink" -s "$source/32" -m comment --comment "$marker" -j ACCEPT && "$ipt" -w 2 -C DOCKER-USER -i "$uplink" -o "$ingress" -d "$source/32" -m conntrack --ctstate ESTABLISHED -m comment --comment "$marker" -j ACCEPT || exit 1
  fi
  if [[ $managed == 1 ]]; then
    verify_managed_inventory || { echo 'Native egress inventory changed; cutting DEV link' >&2; exit 1; }
    touch -m -- "$work/guard-state"
  fi
  sleep .25
done
exit 1
