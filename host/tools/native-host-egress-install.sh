#!/usr/bin/env bash
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
# Explicit outer Linux host DEV provisioning. No production or app start flag.
# Usage: native-host-egress-install.sh --check|--install|--upgrade uplink dns gid denied-prefix [...]
# Supply the complete, operator-verified public infrastructure inventory.
# --check-managed|--verify-managed|--reconcile reuse the root-owned inventory.
managed_action=""
authority_daemon=""
authority_dir=/etc/nelvi/native-egress.authority
if [[ $# == 2 && $1 == --install-authority ]]; then
  authority_daemon=$2
  set -- --install
fi
lib=/usr/local/lib/nelvi-native-egress
unit=/etc/systemd/system/nelvi-native-egress.service
tmpfiles=/etc/tmpfiles.d/nelvi-native-egress.conf
if [[ $# == 1 && ( $1 == --check-managed || $1 == --verify-managed || $1 == --reconcile ) ]]; then
  managed_action=$1
  [[ $(id -u) == 0 && $(uname -s) == Linux && $(cat /proc/1/comm) == systemd ]] || { echo "Explicit outer Linux root authority required" >&2; exit 77; }
  [[ ! -L $lib && $(stat -Lc "%u:%a" "$lib") == 0:700 && ! -L $lib/arguments && -f $lib/arguments && $(stat -Lc "%u:%a" "$lib/arguments") == 0:600 ]] || exit 1
  mapfile -t stored < "$lib/arguments"
  set -- --upgrade "${stored[@]}"
fi
[[ -n $authority_daemon || ( $# -ge 5 && $# -le 4100 ) ]] || { echo 'Usage: --check|--install|--upgrade uplink dns gid denied-prefix [...]' >&2; exit 2; }
mode=$1; shift
[[ $mode == --check || $mode == --install || $mode == --upgrade ]] || exit 2
[[ $(uname -s) == Linux ]] || { echo 'Outer Linux host required' >&2; exit 77; }
case $(uname -m) in x86_64) arch=amd64;; aarch64|arm64) arch=arm64;; *) exit 77;; esac
root=$(cd -- "$(dirname -- "$0")/../.." && pwd)
name=nelvi-native-egress-linux-$arch
agent=$root/bin/$name
[[ -f $agent && ! -L $agent && -x $agent && -f $root/bin/nelvi-native-egress.sha256 && ! -L $root/bin/nelvi-native-egress.sha256 ]] || { echo 'Verified release agent missing' >&2; exit 1; }
expected=$(awk -v name="$name" '$2 == name {print $1}' "$root/bin/nelvi-native-egress.sha256")
[[ $expected =~ ^[a-f0-9]{64}$ && $(sha256sum "$agent" | cut -d' ' -f1) == "$expected" ]] || { echo 'Agent checksum mismatch' >&2; exit 1; }
if [[ -n $authority_daemon ]]; then
  [[ $(id -u) == 0 ]] || exit 77
  [[ $(timeout 2s docker --host unix:///var/run/docker.sock info --format "{{.ID}}") == "$authority_daemon" ]] || exit 1
  validated=$("$agent" authority-verify "$authority_dir" "$authority_daemon") || exit 1
  mapfile -t supplied <<< "$validated"
  set -- "${supplied[@]}"
fi
authority_unit() { sed 's@/supervise --managed$@/supervise --managed-authority@' "$root/host/tools/native-host-egress.service"; }
if [[ $mode == --install && -z $authority_daemon && ( -e $authority_dir || -L $authority_dir ) ]]; then
  echo "Signed authority configured; refusing unsigned bootstrap" >&2; exit 1
fi
if [[ $mode == --upgrade ]] && authority_unit | cmp -s - "$unit"; then
  [[ ! -L $lib/authority-daemon && -f $lib/authority-daemon && $(stat -Lc "%u:%a" "$lib/authority-daemon") == 0:600 ]] || exit 1
  read -r authority_daemon < "$lib/authority-daemon"
  [[ $(timeout 2s docker --host unix:///var/run/docker.sock info --format "{{.ID}}") == "$authority_daemon" ]] || exit 1
  "$agent" authority-verify "$authority_dir" "$authority_daemon" "$lib/arguments" >/dev/null
elif [[ $mode == --upgrade && ( -e $lib/authority-daemon || -L $lib/authority-daemon ) ]]; then
  echo "Authority mode and installed unit disagree" >&2; exit 1
fi
uplink=$1 dns=$2 gid=$3; shift 3
[[ $gid =~ ^[1-9][0-9]{0,8}$ ]] || { echo 'Explicit non-root controller group required' >&2; exit 1; }
"$agent" host-rules nelvi-egress0 "$uplink" 10.253.253.2 "$dns" "$@" >/dev/null
if [[ $mode == --check ]]; then echo 'DEV egress configuration and packaged agent verified (no host changes)'; exit 0; fi
[[ $(id -u) == 0 && $(cat /proc/1/comm) == systemd ]] || { echo 'Run on actual outer Linux host with root and systemd' >&2; exit 77; }
for tool in systemctl systemd-tmpfiles ip nft setpriv flock install; do command -v "$tool" >/dev/null || { echo "BLOCKED: missing $tool" >&2; exit 77; }; done
[[ $(cat /proc/sys/net/ipv4/ip_forward) == 1 ]] || { echo 'Host forwarding not enabled; refusing global changes' >&2; exit 1; }
ip link show dev "$uplink" >/dev/null
# A single administrator-controlled service per physical host. Never overwrite
# an installed unit, existing directory or foreign runtime resources.
if [[ -z $managed_action ]]; then
  exec 8>/run/nelvi-native-egress-update.lock
  flock -n 8 || { echo "Managed host operation busy" >&2; exit 1; }
fi
exec 9>/run/nelvi-native-egress-install.lock
flock -n 9 || exit 1
# Upgrade only an installation created by this installer, keeping the exact
# operator-supplied configuration. Stop the old generation before replacing it.
boot_line="d /run/nelvi-native-egress 0750 root $gid -"
check_boot() {
  [[ ! -L $tmpfiles ]] || return 1
  if [[ -e $tmpfiles ]]; then
    [[ -f $tmpfiles && $(stat -Lc "%u:%a" "$tmpfiles") == 0:644 ]] && printf "%s\n" "$boot_line" | cmp -s - "$tmpfiles" || return 1
  fi
}
write_boot() {
  check_boot || return 1
  if [[ ! -e $tmpfiles ]]; then
    local next
    next=$(mktemp /etc/tmpfiles.d/.nelvi-native-egress.XXXXXX)
    printf "%s\n" "$boot_line" > "$next"
    chmod 0644 "$next"
    mv -T -- "$next" "$tmpfiles"
  fi
}
verify_running() {
  [[ -f $tmpfiles ]] && check_boot && cmp -s "$agent" "$lib/agent" && cmp -s "$root/host/tools/native-host-egress-dev.sh" "$lib/supervise" &&
    systemctl is-enabled --quiet nelvi-native-egress.service && systemctl is-active --quiet nelvi-native-egress.service &&
    [[ ! -L /run/nelvi-native-egress && $(stat -Lc "%u:%g:%a" /run/nelvi-native-egress) == "0:$gid:750" &&
       ! -L /run/nelvi-native-egress/guard-state && -f /run/nelvi-native-egress/guard-state &&
       $(stat -Lc "%u:%a" /run/nelvi-native-egress/guard-state) == 0:600 &&
       ! -L /run/nelvi-native-egress/private/egress.sock && -S /run/nelvi-native-egress/private/egress.sock &&
       $(stat -Lc "%u:%g:%a" /run/nelvi-native-egress/private/egress.sock) == "65532:$gid:660" ]] || return 1
  local now modified
  now=$(date +%s); modified=$(stat -Lc %Y /run/nelvi-native-egress/guard-state)
  (( now - modified <= 3 && modified <= now + 1 ))
}
if [[ $mode == --upgrade ]]; then
  [[ ! -L $lib && $(stat -Lc '%u:%a' "$lib") == 0:700 && ! -L $unit && $(stat -Lc '%u:%a' "$unit") == 0:644 ]] || exit 1
  for entry in agent supervise arguments; do [[ -f $lib/$entry && ! -L $lib/$entry && $(stat -Lc '%u' "$lib/$entry") == 0 ]] || exit 1; done
  [[ $(stat -Lc '%a' "$lib/arguments") == 600 ]] || exit 1
  if [[ -n $authority_daemon ]]; then
    authority_unit | cmp -s - "$unit" || exit 1
  else
    cmp -s "$unit" "$root/host/tools/native-host-egress.service" || { echo "Existing unit differs; refusing upgrade" >&2; exit 1; }
  fi
  printf '%s\n' "$uplink" "$dns" "$gid" "$@" | cmp -s - "$lib/arguments" || { echo 'Existing host configuration differs; refusing upgrade' >&2; exit 1; }
  check_boot || { echo "Existing boot configuration differs" >&2; exit 1; }
  if [[ -n $managed_action ]]; then
    [[ ! -L /run/nelvi-native-egress && -d /run/nelvi-native-egress && $(stat -Lc "%u:%g:%a" /run/nelvi-native-egress) == "0:$gid:750" ]] || { echo "Managed runtime group changed" >&2; exit 1; }
  fi
  if [[ $managed_action == --check-managed ]]; then exit 0; fi
  if [[ $managed_action == --verify-managed ]]; then verify_running; exit; fi
  if [[ $managed_action == --reconcile ]] && verify_running; then exit 0; fi
  systemctl stop nelvi-native-egress.service
  [[ ! -L /run/nelvi-native-egress && ( ! -e /run/nelvi-native-egress || -z $(ls -A /run/nelvi-native-egress) ) ]] || { echo 'Unclean runtime; refusing upgrade' >&2; exit 1; }
  install -m 0755 "$agent" "$lib/agent.next"
  install -m 0700 "$root/host/tools/native-host-egress-dev.sh" "$lib/supervise.next"
  mv -fT -- "$lib/agent.next" "$lib/agent"
  mv -fT -- "$lib/supervise.next" "$lib/supervise"
  write_boot
  systemctl start nelvi-native-egress.service
  systemctl enable nelvi-native-egress.service
  verify_running
  echo 'DEV host service upgraded; controller migration and image approval are still required.'
  exit 0
fi
[[ ! -e $lib && ! -L $lib && ! -e $unit && ! -L $unit && ! -e /run/nelvi-native-egress && ! -L /run/nelvi-native-egress ]] || { echo 'Existing egress installation or runtime; refusing replacement' >&2; exit 1; }
check_boot || exit 1
mkdir -m 0700 -- "$lib"
# Do not install dependencies, edit Docker, open ports or change existing rules.
install -m 0755 "$agent" "$lib/agent"
install -m 0700 "$root/host/tools/native-host-egress-dev.sh" "$lib/supervise"
printf '%s\n' "$uplink" "$dns" "$gid" "$@" > "$lib/arguments"
chmod 0600 "$lib/arguments"
if [[ -n $authority_daemon ]]; then
  printf "%s\n" "$authority_daemon" > "$lib/authority-daemon"
  chmod 0600 "$lib/authority-daemon"
  "$agent" authority-verify "$authority_dir" "$authority_daemon" "$lib/arguments" >/dev/null
fi
if [[ -n $authority_daemon ]]; then
  authority_unit > "$unit"
  chmod 0644 "$unit"
else
  install -m 0644 "$root/host/tools/native-host-egress.service" "$unit"
fi
write_boot
systemctl daemon-reload
# Start before enabling boot startup. Failed provisioning keeps the evidence and
# never opens the app gate. No forced restart or automatic retry.
systemctl start nelvi-native-egress.service
systemctl enable nelvi-native-egress.service
verify_running
printf 'DEV host service installed; controller migration and image approval are still required.\n'
