#!/usr/bin/env bash
set -euo pipefail
[[ $(id -u) == 0 ]] || { echo 'SKIP root-owned filesystem fixture requires uid 0'; exit 77; }
root=$(cd -- "$(dirname -- "$0")" && pwd)
# shellcheck source=native-host-egress-dev.sh
source "$root/native-host-egress-dev.sh"
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
umask 077
work=$fixture/work; recovery=$fixture/intent; netns_dir=$fixture/netns
source=10.253.253.2
mkdir "$work" "$netns_dir"; chgrp 65532 "$work"; chmod 750 "$work"
token=1234567890abcdef1234567890abcdef
dind_names "$token"
create_intent() { printf '%s eth0 iptables %s %s\n' "$token" "$(stat -Lc '%d:%i' "$work")" "$(stat -Lc '%d:%i' /proc/self/ns/net)" > "$recovery"; }
dind_log() { :; }
# Only simulated kernel mutations; an unexpected call fails the test.
ip() {
  case "$*" in
    '-o link show') [[ ! -e $fixture/link ]] || printf '8: %s@if9: <UP>\n' "$ingress"; return 0;;
    "-d -o link show dev $ingress") echo '8: veth link';;
    "link set dev $ingress down") :;;
    "link del dev $ingress") rm "$fixture/link";;
    "netns del $ns") [[ ! -e $fixture/invalid-netns ]] || return 1; rm "$netns_dir/$ns";;
    *) echo "unexpected ip: $*" >&2; return 99;;
  esac
}
iptables() {
  case "$*" in
    '-w 2 -S') echo '-N DOCKER-USER';;
    "-w 2 -C DOCKER-USER -i $ingress -o eth0 -s $source/32 -m comment --comment $marker -j ACCEPT") [[ -e $fixture/forward-out ]];;
    "-w 2 -D DOCKER-USER -i $ingress -o eth0 -s $source/32 -m comment --comment $marker -j ACCEPT") [[ ! -e $fixture/link ]] && rm "$fixture/forward-out";;
    "-w 2 -C DOCKER-USER -i eth0 -o $ingress -d $source/32 -m conntrack --ctstate ESTABLISHED -m comment --comment $marker -j ACCEPT") [[ -e $fixture/forward-in ]];;
    "-w 2 -D DOCKER-USER -i eth0 -o $ingress -d $source/32 -m conntrack --ctstate ESTABLISHED -m comment --comment $marker -j ACCEPT") [[ ! -e $fixture/link ]] && rm "$fixture/forward-in";;
    *) echo "unexpected iptables: $*" >&2; return 99;;
  esac
}
nft() {
  case "$*" in
    'list tables') [[ ! -e $fixture/table ]] || echo 'table inet nelvi_native_egress'; return 0;;
    "list chain inet nelvi_native_egress $marker") [[ $(cat "$fixture/table") == "$marker" ]];;
    'delete table inet nelvi_native_egress') [[ ! -e $fixture/link ]] && rm "$fixture/table";;
    *) echo "unexpected nft: $*" >&2; return 99;;
  esac
}
umount() { echo 'unexpected unmount' >&2; return 99; }
mountpoint() { [[ $* == "-q $netns_dir/$ns" ]] || return 99; return 32; }
# Interrupted setup with exact marker and residual namespace/link.
create_intent; : > "$fixture/link"; : > "$netns_dir/$ns"; echo "$marker" > "$fixture/table"; : > "$work/ready"
: > "$fixture/forward-out"; : > "$fixture/forward-in"
dind_recover_generation
[[ ! -e $recovery && ! -e $fixture/link && ! -e $fixture/table && ! -e $fixture/forward-in && ! -e $fixture/forward-out && ! -e $netns_dir/$ns && -z $(ls -A "$work") ]]
# Carrier restart left an invalid, unmounted, empty namespace handle.
create_intent; : > "$fixture/invalid-netns"; : > "$netns_dir/$ns"
dind_recover_generation; [[ ! -e $recovery && ! -e $netns_dir/$ns ]]; rm "$fixture/invalid-netns"
# Intent committed but no resources yet: clean recovery also succeeds.
create_intent; dind_recover_generation; [[ ! -e $recovery ]]
# Foreign replacement table cannot be deleted.
create_intent; echo foreign > "$fixture/table"
if dind_recover_generation; then echo 'foreign table adopted' >&2; exit 1; fi
[[ -e $recovery && $(cat "$fixture/table") == foreign ]]; rm "$fixture/table"; dind_recover_generation
# A replaced directory identity in the same carrier must not be used.
printf '%s eth0 iptables 0:1 %s\n' "$token" "$(stat -Lc '%d:%i' /proc/self/ns/net)" > "$recovery"
if dind_recover_generation; then echo 'replacement work accepted' >&2; exit 1; fi
rm "$recovery"
# Reject a symlink journal without following it.
ln -s /dev/null "$recovery"
if dind_recover_generation; then echo 'symlink intent accepted' >&2; exit 1; fi
[[ -L $recovery ]]
echo 'DinD generation recovery fixtures passed (no real network operations)'
