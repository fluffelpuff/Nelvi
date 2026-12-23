#!/bin/bash
set -euo pipefail
umask 077
[[ $(id -u) != 0 ]] || { echo 'Native runtime requires a non-root UID' >&2; exit 1; }
[[ -x /usr/local/bin/nelvi-native-app ]] || { echo "Native app launcher missing" >&2; exit 1; }
export HOME=/tmp/home XDG_RUNTIME_DIR=/tmp/nelvi-wayland
if [[ ${NELVI_NATIVE_PROFILE:-} == 1 ]]; then
  export HOME=/home/nelvi
  [[ -d "$HOME" && -w "$HOME" && -O "$HOME" ]] || { echo "Native profile unavailable" >&2; exit 1; }
fi
export WLR_BACKENDS=headless WLR_RENDERER=pixman WLR_LIBINPUT_NO_DEVICES=1 WLR_HEADLESS_OUTPUTS=1
export GDK_BACKEND=wayland
mkdir -m 700 -p "$HOME" "$XDG_RUNTIME_DIR"
pids=()
declare -A components=()
track_child() {
  pids+=("$2")
  components[$2]=$1
}
report_child_exit() {
  local pid=$1 status=$2
  printf 'NELVI_NATIVE_CHILD_EXIT component=%s status=%s\n' "${components[$pid]:-unknown}" "$status"
  exit "$status"
}
cleanup() {
  trap - EXIT INT TERM
  if ((${#pids[@]})); then kill "${pids[@]}" 2>/dev/null || :; wait "${pids[@]}" 2>/dev/null || :; fi
}
trap cleanup EXIT
trap 'exit 143' TERM
trap 'exit 130' INT
require_children_alive() {
  local pid stat rest status
  for pid in "${pids[@]}"; do
    if ! kill -0 "$pid" 2>/dev/null || ! IFS= read -r stat < "/proc/$pid/stat"; then
      if wait "$pid"; then status=0; else status=$?; fi
      report_child_exit "$pid" "$status"
    fi
    rest=${stat##*) }
    if [[ ${rest:0:1} == Z || ${rest:0:1} == X ]]; then
      if wait "$pid"; then status=0; else status=$?; fi
      report_child_exit "$pid" "$status"
    fi
  done
}
supervise_children() {
  local finished='' status
  require_children_alive
  if wait -n -p finished "${pids[@]}"; then status=0; else status=$?; fi
  if [[ ${finished:-} ]]; then
    report_child_exit "$finished" "$status"
  fi
  # A child can exit between the preflight and wait -n. Recover its status.
  require_children_alive
  printf 'NELVI_NATIVE_CHILD_EXIT component=unknown status=%s\n' "$status"
  exit "$status"
}
sway -c /etc/nelvi/sway.conf & track_child sway "$!"
shopt -s nullglob
while true; do
  wayland=("$XDG_RUNTIME_DIR"/wayland-*)
  ipc=("$XDG_RUNTIME_DIR"/sway-ipc.*.sock)
  for sock in "${wayland[@]}"; do if [[ -S "$sock" ]]; then export WAYLAND_DISPLAY=${sock##*/}; break; fi; done
  if [[ ${WAYLAND_DISPLAY:-} && ${#ipc[@]} == 1 && -S ${ipc[0]} ]]; then break; fi
  require_children_alive
  sleep .1
done
[[ ${WAYLAND_DISPLAY:-} && ${#ipc[@]} == 1 && -S ${ipc[0]} ]] || { echo 'Sway startup unavailable' >&2; exit 1; }
export SWAYSOCK=${ipc[0]}
while true; do
  if nelvi-native-display 960 600; then break; else status=$?; fi
  if [[ $status == 2 ]]; then echo "Native display initialization rejected" >&2; exit 42; fi
  require_children_alive
  sleep 1
done
# RFB client-driven resize is disabled; the validated resize path owns geometry.
wayvnc -C /etc/nelvi/wayvnc.conf -R -u -o HEADLESS-1 -f 30 "$XDG_RUNTIME_DIR/rfb.sock" & track_child wayvnc "$!"
while true; do
  [[ -S "$XDG_RUNTIME_DIR/rfb.sock" ]] && break
  require_children_alive
  sleep .1
done
[[ -S "$XDG_RUNTIME_DIR/rfb.sock" ]] || { echo 'WayVNC startup unavailable' >&2; exit 1; }
# The controller selects the listener through the immutable NAPP binding.
# No worker exists until Core has committed Running; there is no direct network.
if [[ ${NELVI_NATIVE_EGRESS:-0} == 1 ]]; then
  GOMAXPROCS=1 /usr/local/bin/nelvi-native-egress listen & track_child egress-listener "$!"
  while true; do
    [[ -S "$XDG_RUNTIME_DIR/egress.sock" ]] && break
    require_children_alive
    sleep .1
  done
  [[ -S "$XDG_RUNTIME_DIR/egress.sock" ]] || { echo 'Native egress listener unavailable' >&2; exit 1; }
  export ALL_PROXY=socks5h://127.0.0.1:1080 all_proxy=socks5h://127.0.0.1:1080
fi
# An external derived image supplies the application launcher.
dbus-run-session -- /usr/local/bin/nelvi-native-app & track_child application "$!"
supervise_children
