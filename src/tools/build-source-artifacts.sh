#!/usr/bin/env bash
# Developer/CI fixtures and first-party packages, never release ZIP inputs.
# Runtime builds use the same Go repo-apps compiler for the selected recipe.
set -euo pipefail
cd -- "$(dirname -- "$0")/.."
root=$PWD
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
# Run generators on the build host, independent of any cross-build settings.
export CGO_ENABLED=1
unset GOOS GOARCH
# Nexa applications need nexac: NELVI_NEXAC, or nexac in PATH, or the release pinned in nexa-release.json (Linux).
if [ -z "${NELVI_NEXAC:-}" ] && ! command -v nexac >/dev/null 2>&1; then
  go run -C backend ./cmd/nelvi-nexa-fetch -release "$root/nexa-release.json" -out "$work/nexa" >/dev/null
  export NELVI_NEXAC="$work/nexa/nexac"
fi
# One compiler build for all app sources and deterministic fixtures.
go build -C backend -trimpath -o "$work/nelvi-nar" ./cmd/nelvi-nar
"$work/nelvi-nar" repo-apps -root "$root" -core -all
"$work/nelvi-nar" reference-fixtures -root "$root"
mkdir -p "$root/examples/packages"
go build -C backend -trimpath -o "$work/nelvi-bundle" ./cmd/nelvi-bundle
for recipe in notes php-echo; do
  case "$recipe" in notes) name=notes;; php-echo) name=phpecho;; esac
  "$work/nelvi-bundle" -source "$root/examples/bundles/$recipe" -output "$root/examples/packages/example-$name-1.0.0.nelvi"
done
