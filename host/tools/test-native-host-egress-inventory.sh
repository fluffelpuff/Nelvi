#!/usr/bin/env bash
set -euo pipefail
umask 077
# Real filesystem fixtures only. No firewall, Docker or systemd mutation.
[[ $(uname -s) == Linux && $(id -u) == 0 ]] || { echo 'BLOCKED: Linux root ownership fixture required' >&2; exit 77; }
root=$(cd -- "$(dirname -- "$0")/../.." && pwd)
source "$root/host/tools/native-host-egress-dev.sh"
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
installed=$work/installed
mkdir -m 0700 "$installed"
printf 'eth0\n9.9.9.9\n65532\n192.168.0.0/16\n' > "$installed/arguments"
chmod 0600 "$installed/arguments"
pin() {
  installedidentity=$(stat -Lc '%d:%i' "$installed")
  inventoryidentity=$(inventory_fingerprint "$installed/arguments")
  verify_managed_inventory
}
reject() {
  if verify_managed_inventory; then echo "FAIL: $1 accepted" >&2; exit 1; fi
  echo "PASS: $1 rejected"
}
pin
printf '10.0.0.0/8\n' >> "$installed/arguments"
reject changed-content
pin
cp -p "$installed/arguments" "$installed/new"
mv -f "$installed/new" "$installed/arguments"
reject replaced-inode
pin
chmod 0644 "$installed/arguments"
reject changed-mode
chmod 0600 "$installed/arguments"
pin
mv "$installed/arguments" "$installed/old"
reject missing-file
ln -s old "$installed/arguments"
reject symlink
rm "$installed/arguments"
mv "$installed/old" "$installed/arguments"
pin
chown 65532:65532 "$installed/arguments"
reject foreign-owner
chown 0:0 "$installed/arguments"
pin
mv "$installed" "$work/old-directory"
mkdir -m 0700 "$installed"
cp -p "$work/old-directory/arguments" "$installed/arguments"
reject replaced-directory
echo 'PASS: managed inventory identity fixtures (not live guard revocation)'
