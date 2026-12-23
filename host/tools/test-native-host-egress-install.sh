#!/usr/bin/env bash
set -euo pipefail
# Non-mutating verification of the managed installer's real packaged input path.
# No systemd, Docker or nftables required. Never runs --install.
[[ $(uname -s) == Linux ]] || exit 77
case $(uname -m) in x86_64) arch=amd64;; aarch64|arm64) arch=arm64;; *) exit 77;; esac
root=$(cd -- "$(dirname -- "$0")/../.." && pwd)
check=$root/host/tools/native-host-egress-install.sh
bash "$check" --check eth0 1.1.1.1 65532 8.8.8.0/24
reject() { if bash "$check" --check "$@" >/dev/null 2>&1; then echo 'Invalid configuration accepted' >&2; exit 1; fi; }
reject eth0 127.0.0.1 65532 8.8.8.0/24
reject eth0 1.1.1.1 0 8.8.8.0/24
reject eth0 1.1.1.1 65532 0.0.0.0/0
reject eth0 1.1.1.1 65532 8.8.8.1/24
reject lo 1.1.1.1 65532 8.8.8.0/24
reject 'eth0;bad' 1.1.1.1 65532 8.8.8.0/24
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
mkdir -p "$work/host/tools" "$work/bin"
cp -- "$check" "$work/host/tools/native-host-egress-install.sh"
cp -- "$root/bin/nelvi-native-egress-linux-$arch" "$root/bin/nelvi-native-egress.sha256" "$work/bin/"
printf 'tampered' >> "$work/bin/nelvi-native-egress-linux-$arch"
if bash "$work/host/tools/native-host-egress-install.sh" --check eth0 1.1.1.1 65532 8.8.8.0/24 >/dev/null 2>&1; then echo 'Tampered binary accepted' >&2; exit 1; fi
echo 'Managed DEV host installer checks passed (no host mutation)'
