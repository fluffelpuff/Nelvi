#!/bin/bash
# The only production guard lives in the owned DinD network namespace.
set -euo pipefail
umask 077
work=/run/nelvi-native-egress
# Keep the stable directory and the generation intent intact on restart.
# The supervisor owns all recovery under its exclusive lock.
if mountpoint -q "$work"; then echo 'External native egress mount forbidden' >&2; exit 1; fi
[[ ! -L $work && -d $work && $(stat -c '%u:%g:%a' "$work") == 0:65532:750 ]] || exit 1
# The upstream entrypoint still owns cgroup delegation and daemon setup.
/usr/local/bin/dockerd-entrypoint.sh "$@" & daemon=$!
guard=''
start_guard() {
  setpriv --pdeathsig TERM /usr/local/lib/nelvi-native-egress/supervise --dind-supervise & guard=$!
}
stop_guard() {
  if [[ -n $guard ]]; then kill -TERM "$guard" 2>/dev/null || true; wait "$guard" 2>/dev/null || true; guard=''; fi
}
shutdown() {
  trap - TERM INT
  stop_guard
  kill -TERM "$daemon" 2>/dev/null || true
  wait "$daemon" || true
  exit 0
}
trap shutdown TERM INT
start_guard
# Supervise the supervisor itself. Docker restart policy covers the carrier
# if its daemon exits; a lost guard must not kill the rest of the service stack.
while kill -0 "$daemon" 2>/dev/null; do
  if ! kill -0 "$guard" 2>/dev/null; then
    status=0; wait "$guard" || status=$?
    printf 'NELVI_EGRESS_SUPERVISOR_EXIT status=%s; restarting\n' "$status" >&2
    sleep 1
    start_guard
  fi
  sleep .5
done
status=0; wait "$daemon" || status=$?
stop_guard
exit "$status"
