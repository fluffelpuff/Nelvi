#!/usr/bin/env bash
# Explicit DEV tool; no installed service, update or maintenance mutation.
set -euo pipefail
if [[ $# -lt 2 ]]; then
  echo 'Usage: native-lab.sh INSTANCE setup|rebuild|install firefox|start firefox|start firefox-ngs|stop firefox|stop firefox-ngs|status|logs|test engine|test apk-index|test apk-resolve|test apk-install|test graphics|test limits|test recovery|test all|reset|ui' >&2
  exit 2
fi
root=$(cd "$(dirname "$0")/../.." && pwd -P)
if [[ $2 == ui ]]; then
  [[ $# == 2 ]] || exit 2
  umask 077
  tmp=$(mktemp -d)
  trap 'rm -rf -- "$tmp"' EXIT
  (cd "$root/src/backend" && go build -mod=mod -tags nelvi_native_lab -o "$tmp/ui" ./cmd/nelvi-native-lab-ui)
  (cd "$root/host" && go build -tags nelvi_native_lab -o "$tmp/lab" ./cmd/nelvi-native-lab)
  "$tmp/ui" "$root" "$1" "$tmp/lab"
  exit $?
fi
cd "$root/host"
exec go run -tags nelvi_native_lab ./cmd/nelvi-native-lab "$root" "$@"
