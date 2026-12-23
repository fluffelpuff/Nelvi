#!/usr/bin/env bash
# Bind generated host/Egress binaries to the exact source distribution.
set -euo pipefail
cd "$(dirname "$0")/../.."
if command -v shasum >/dev/null 2>&1; then
  hash=(shasum -a 256)
elif command -v sha256sum >/dev/null 2>&1; then
  hash=(sha256sum)
else
  echo 'SHA-256 utility required' >&2; exit 1
fi
# Paths are relative to the repository, independent of extraction location.
# Only build inputs, never generated bin/ or instance data.
{
  "${hash[@]}" VERSION || exit 1
  find host src/backend -type f ! -path 'src/backend/internal/coreapps/assets/*.napp' -exec "${hash[@]}" {} +
} | LC_ALL=C sort | "${hash[@]}" | awk '{print $1}'
