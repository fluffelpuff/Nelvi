#!/bin/sh
# Stable PID1 for read-only host releases. Re-read the selected, immutable
# release after an explicitly authorized HUP; don't replace this container.
# The host update controller stops the affected containers, then sets
# the validated release pointer, and only then send HUP to this supervisor.
set -eu
RELEASE_ROOT=${NELVI_HOST_RELEASE_ROOT:-/nelvi/releases}
RUNTIME_ROOT=${NELVI_HOST_INSTANCE_RUNTIME:-/nelvi/instance/runtime}
state=normal
pid=
stop_child() { if [ -n "$pid" ]; then kill -TERM "$pid" 2>/dev/null || :; fi; }
trap 'state=restart; stop_child' HUP
trap 'state=stop; stop_child' TERM INT
release_bin() {
  [ -f "$RUNTIME_ROOT/active-release" ] || { echo 'Nelvi host runtime: no release pointer' >&2; return 1; }
  IFS= read -r active < "$RUNTIME_ROOT/active-release" || :
  if ! printf '%s\n' "$active" | grep -Eq '^[0-9]{2}\.(0[1-9]|1[0-2])\.[0-9]{1,3}\.[0-9]{6}[1-9][0-9]*(-dev)?$'; then
    echo 'Nelvi host runtime: invalid release artifact ID' >&2; return 1
  fi
  binary="$RELEASE_ROOT/$active/bin/nelvi-core"
  [ -x "$binary" ] || { echo 'Nelvi host runtime: release binary unavailable' >&2; return 1; }
  printf '%s\n' "$binary"
}
while :; do
  binary=$(release_bin) || exit 2
  state=normal
  "$binary" "$@" &
  pid=$!
  code=0
  wait "$pid" || code=$?
  if [ "$state" = restart ]; then
    # wait may have been interrupted by the HUP trap, so ensure the old
    # process has actually exited before a second Core is started.
    wait "$pid" 2>/dev/null || :
    pid=
    continue
  fi
  if [ "$state" = stop ]; then
    wait "$pid" 2>/dev/null || :
    exit 0
  fi
  exit "$code"
done
