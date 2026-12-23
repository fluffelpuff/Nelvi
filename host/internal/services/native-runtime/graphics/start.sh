#!/bin/bash
# Fixed manager-owned launcher for a verified graphical revision. All children
# inherit the sandbox's UID, namespaces, seccomp and resource limits.
set -euo pipefail
umask 077
[[ $(/bin/busybox id -u) == 65532 && $# -gt 0 ]] || exit 42
export XDG_RUNTIME_DIR=/tmp/nelvi-wayland
export WLR_BACKENDS=headless WLR_RENDERER=pixman WLR_LIBINPUT_NO_DEVICES=1 WLR_HEADLESS_OUTPUTS=1
export GDK_BACKEND=wayland
export MOZ_ENABLE_WAYLAND=1
# Let the compositor own window decorations; keep Firefox tabs and address bar.
export MOZ_GTK_TITLEBAR_DECORATION=system GTK_CSD=0
[[ "$HOME" == /tmp/home || "$HOME" == /home/nelvi ]] || exit 42
[[ -d "$XDG_RUNTIME_DIR" && -O "$XDG_RUNTIME_DIR" && -w "$XDG_RUNTIME_DIR" ]] || exit 42
if [[ "$HOME" == /tmp/home ]]; then /bin/busybox mkdir -m 700 "$HOME"; else [[ -d "$HOME" && ! -L "$HOME" && -O "$HOME" && -w "$HOME" ]] || exit 42; fi
pids=()
declare -A components=()
child_exit() {
  printf "NELVI_NATIVE_CHILD_EXIT component=%s status=%s\n" "${1:-unknown}" "$2" >&2
}
cleanup() {
  trap - EXIT INT TERM
  if ((${#pids[@]})); then kill "${pids[@]}" 2>/dev/null || :; wait "${pids[@]}" 2>/dev/null || :; fi
}
trap cleanup EXIT
trap 'exit 143' TERM
trap 'exit 130' INT
alive() {
  local pid status
  for pid in "${pids[@]}"; do
    if ! kill -0 "$pid" 2>/dev/null; then
      if wait "$pid"; then status=0; else status=$?; fi
      # An early clean compositor exit is not a successful start.
      ((status != 0)) || status=42
      child_exit "${components[$pid]:-unknown}" "$status"
      exit "$status"
    fi
  done
}
shopt -s nullglob
/usr/bin/sway -c /opt/nelvi-graphics/sway.conf & pids+=("$!"); components[$!]=sway
# The caller owns the session deadline; this local bound also avoids endless
# startup if the caller disappears. No network listener or package installation.
for ((i=0;i<300;i++)); do
  for sock in "$XDG_RUNTIME_DIR"/wayland-*; do
    if [[ -S "$sock" ]]; then export WAYLAND_DISPLAY=${sock##*/}; break; fi
  done
  ipc=("$XDG_RUNTIME_DIR"/sway-ipc.*.sock)
  if [[ ${WAYLAND_DISPLAY:-} && ${#ipc[@]} == 1 && -S ${ipc[0]} ]]; then break; fi
  alive; /bin/busybox sleep .1
done
[[ ${WAYLAND_DISPLAY:-} && ${#ipc[@]} == 1 && -S ${ipc[0]} ]] || { child_exit sway 42; exit 42; }
export SWAYSOCK=${ipc[0]}
/usr/bin/dbus-run-session -- "$@" & app=$!; pids+=("$app"); components[$app]=application
# Do not advertise a blank compositor as an application. Use Sway's own
# window tree; no additional manager protocol or readiness file is needed.
window_ready=false
for ((i=0;i<300;i++)); do
  alive
  if /usr/bin/swaymsg -s "$SWAYSOCK" -t get_tree -r 2>/dev/null | /bin/busybox grep -E '"app_id"[[:space:]]*:[[:space:]]*"[^"]+"|"shell"[[:space:]]*:[[:space:]]*"xdg_shell"' >/dev/null; then
    window_ready=true; break
  fi
  /bin/busybox sleep .1
done
[[ "$window_ready" == true ]] || { child_exit application 42; exit 42; }
/usr/bin/wayvnc -C /opt/nelvi-graphics/wayvnc.conf -R -u -o HEADLESS-1 -f 30 "$XDG_RUNTIME_DIR/rfb.sock" & pids+=("$!"); components[$!]=wayvnc
for ((i=0;i<300;i++)); do
  [[ -S "$XDG_RUNTIME_DIR/rfb.sock" ]] && break
  alive; /bin/busybox sleep .1
done
[[ -S "$XDG_RUNTIME_DIR/rfb.sock" ]] || { child_exit wayvnc 42; exit 42; }
finished=''
if wait -n -p finished "${pids[@]}"; then status=0; else status=$?; fi
if [[ ${finished:-} != "$app" && $status == 0 ]]; then status=42; fi
child_exit "${components[${finished:-0}]:-unknown}" "$status"
exit "$status"
