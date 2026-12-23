#!/bin/bash
# DEV only, executed as root inside the verified owned DinD. Reuse the
# existing guard namespace and firewall without changing their topology.
# The Lab has its own current agent, private socket and lifecycle.
set -euo pipefail
umask 077
[[ $# == 4 && $(id -u) == 0 ]] || exit 1
op=$1 work=$2 owner=$3 digest=$4
[[ $work =~ ^/run/nelvi-native-lab-[0-9a-f]{24}-egress$ && $owner =~ ^[0-9a-f]{64}$ && $digest =~ ^[0-9a-f]{64}$ ]] || exit 1
prod=/run/nelvi-native-egress
state=$prod/guard-state
owned() {
  [[ ! -L $work && -d $work && $(stat -c '%u:%g:%a' "$work") == 0:65532:750 && ! -L $work/owner && -f $work/owner && $(stat -c '%u:%a' "$work/owner") == 0:600 && $(cat "$work/owner") == "$owner" ]]
}
# The production supervisor alone establishes the policy and refreshes the
# original state inode. Do not copy/refresh its evidence or alter any rules.
# The Lab uses the same inode via a hard link, never a fabricated heartbeat.
production_generation() {
  local p now stamp identity hash net ns=nelvi-egress-dev
  [[ ! -L $prod && -d $prod && $(stat -c '%u:%g:%a' "$prod") == 0:65532:750 && ! -L $state && -f $state && $(stat -c '%u:%a' "$state") == 0:600 && ! -L $prod/ready && -f $prod/ready && -S $prod/private/egress.sock ]] || return 1
  read -r p < "$prod/ready" || return 1
  [[ $p =~ ^[1-9][0-9]*$ ]] && kill -0 "$p" 2>/dev/null || return 1
  now=$(date +%s); stamp=$(stat -c '%Y' "$state") || return 1
  (( now >= stamp && now - stamp < 3 )) || return 1
  identity=$(stat -c '%d:%i' "$state") || return 1
  hash=$(sha256sum "$state") || return 1
  if [[ -e $prod/namespace || -L $prod/namespace ]]; then
    [[ ! -L $prod/namespace && -f $prod/namespace && $(stat -c '%u:%a' "$prod/namespace") == 0:600 ]] || return 1
    read -r ns < "$prod/namespace" || return 1
    [[ $ns =~ ^nelvi-egress-[0-9a-f]{32}$ ]] || return 1
  fi
  net=$(stat -Lc '%d:%i' "/run/netns/$ns") || return 1
  [[ $(stat -Lc '%d:%i' "/proc/$p/ns/net") == "$net" ]] || return 1
  printf '%s %s %s %s %s\n' "$p" "$identity" "${hash%% *}" "$ns" "$net"
}
ready() {
  local generation p net
  owned && [[ ! -e $work/stop && ! -L $work/ready && -f $work/ready && -S $work/private/egress.sock && $(stat -c '%u:%g:%a' "$work/private/egress.sock") == 65532:65532:660 && ! -L $work/agent && $(sha256sum "$work/agent") == "$digest  $work/agent" ]] || return 1
  generation=$(production_generation) || return 1
  [[ ! -L $work/guard-state && $state -ef $work/guard-state ]] || return 1
  read -r p < "$work/ready" || return 1
  [[ $p =~ ^[1-9][0-9]*$ ]] && kill -0 "$p" 2>/dev/null || return 1
  net=${generation##* }
  [[ $(stat -Lc '%d:%i' "/proc/$p/ns/net") == "$net" ]]
}
stop_owned() {
  owned || return 1
  : > "$work/stop"
  # The running supervisor owns and reaps its child. No kill by untrusted PID.
  (
    exec 9>"$work/lock"; flock -w 20 9
    rm -f -- "$work/ready" "$work/guard-state"
    rm -rf -- "$work/private"
  )
}
case $op in
  prepare)
    if [[ ! -e $work && ! -L $work ]]; then
      mkdir -m 0700 -- "$work"
      printf '%s\n' "$owner" > "$work/owner"
      chgrp 65532 "$work"; chmod 0750 "$work"
    fi
    stop_owned
    rm -f -- "$work/incoming"
    ;;
  install)
    owned && [[ -f $work/stop && ! -L $work/incoming && -f $work/incoming && $(sha256sum "$work/incoming") == "$digest  $work/incoming" ]]
    exec 9>"$work/lock"; flock -n 9
    chown 0:0 "$work/incoming"; chmod 0755 "$work/incoming"
    mv -fT -- "$work/incoming" "$work/agent"
    rm -f -- "$work/stop"
    ;;
  stop)
    if [[ ! -e $work && ! -L $work ]]; then exit 0; fi
    stop_owned
    ;;
  wait)
    for i in {1..120}; do if ready; then exit 0; fi; sleep .25; done
    exit 1
    ;;
  ready) ready ;;
  run)
    owned && [[ ! -e $work/stop && ! -L $work/agent && $(sha256sum "$work/agent") == "$digest  $work/agent" ]]
    exec 9>"$work/lock"; flock -n 9
    child=''
    cleanup() {
      # Close the Lab path first; the production socket is never touched.
      rm -f -- "$work/ready" "$work/guard-state"
      if [[ -n $child ]]; then kill -KILL "$child" 2>/dev/null || true; wait "$child" 2>/dev/null || true; child=''; fi
      rm -rf -- "$work/private"
    }
    trap cleanup EXIT
    trap 'exit 0' TERM INT
    cleanup
    while [[ ! -e $work/stop ]]; do
      if ! generation=$(production_generation); then sleep .25; continue; fi
      if ! mapfile -t policy < "$state"; then sleep .25; continue; fi
      [[ ${#policy[@]} -ge 3 && ${#policy[@]} -le 4098 && ${policy[0]} == nelvi.native-egress-guard/v1 ]] || { sleep .25; continue; }
      if [[ $(production_generation || true) != "$generation" ]]; then continue; fi
      mkdir "$work/private"; chown 65532:65532 "$work/private"; chmod 0750 "$work/private"
      read -r _ _ _ ns _ <<< "$generation"
      ip netns exec "$ns" setpriv --reuid 65532 --regid 65532 --clear-groups --no-new-privs --bounding-set=-all --pdeathsig KILL "$work/agent" host-serve "$work/private/egress.sock" 10.253.253.2 "${policy[@]:1}" 9>&- & child=$!
      for i in {1..40}; do [[ -S $work/private/egress.sock ]] && break; kill -0 "$child" 2>/dev/null || break; sleep .05; done
      if [[ -S $work/private/egress.sock && $(production_generation || true) == "$generation" ]]; then
        if ! ln -- "$state" "$work/guard-state"; then cleanup; continue; fi
        if [[ $(production_generation || true) != "$generation" || ! $state -ef $work/guard-state ]]; then cleanup; continue; fi
        printf '%s\n' "$child" > "$work/ready"
        while [[ ! -e $work/stop ]] && kill -0 "$child" 2>/dev/null && [[ $(production_generation || true) == "$generation" && $state -ef $work/guard-state ]]; do sleep .25; done
      fi
      cleanup
      sleep .25
    done
    ;;
  *) exit 1 ;;
esac
