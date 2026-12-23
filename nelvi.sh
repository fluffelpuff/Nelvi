#!/bin/sh
# Canonical Nelvi host bootstrap. Host management runs only as a verified
# native Go binary.
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
OS=$(uname -s)
ARCH=$(uname -m)
case "$OS/$ARCH" in
  Darwin/arm64|Darwin/aarch64) SUFFIX=darwin-arm64 ;;
  Darwin/x86_64) SUFFIX=darwin-amd64 ;;
  Linux/x86_64) SUFFIX=linux-amd64 ;;
  Linux/aarch64|Linux/arm64) SUFFIX=linux-arm64 ;;
  *) echo "Nelvi host manager unsupported on this OS/architecture: $OS/$ARCH" >&2; exit 3 ;;
esac
BIN="$ROOT/bin/nelvi-host-$SUFFIX"
MANIFEST="$ROOT/bin/nelvi-host.sha256"
if ! command -v docker >/dev/null 2>&1; then
  echo 'Docker is required. Install Docker and make it available on PATH.' >&2
  exit 3
fi
verify_manager() {
  [ -f "$BIN" ] && [ -f "$MANIFEST" ] || { echo 'Missing native Nelvi host manager or checksum manifest.' >&2; exit 3; }
  EXPECTED=$(awk -v f="nelvi-host-$SUFFIX" '$2 == f {print $1}' "$MANIFEST")
  case "$EXPECTED" in *[!0-9a-f]*|'') echo 'Missing or invalid native manager digest.' >&2; exit 3;; esac
  [ "${#EXPECTED}" -eq 64 ] || { echo 'Invalid native manager digest length.' >&2; exit 3; }
  if command -v shasum >/dev/null 2>&1; then
    ACTUAL=$(shasum -a 256 "$BIN" | awk '{print $1}')
  elif command -v sha256sum >/dev/null 2>&1; then
    ACTUAL=$(sha256sum "$BIN" | awk '{print $1}')
  else
    echo 'SHA-256 verification tool unavailable: refusing native manager.' >&2
    exit 3
  fi
  [ "$EXPECTED" = "$ACTUAL" ] || { echo 'Nelvi host manager hash mismatch.' >&2; exit 3; }
}
# Do not replace an existing manager with an invalid checksum silently.
if [ -f "$BIN" ] && [ -f "$MANIFEST" ]; then
  verify_manager
fi
# Source distributions omit generated native binaries. A checksum alone does
# not prove the binaries were built from this source tree.
SOURCE_STALE=0
SOURCE_DIGEST=""
if [ -f "$ROOT/host/go.mod" ] && [ -f "$ROOT/src/backend/go.mod" ]; then
  SOURCE_DIGEST=$(bash "$ROOT/host/tools/source-digest.sh") || exit 3
  if [ ! -f "$ROOT/bin/nelvi-source.sha256" ] || [ "$(cat "$ROOT/bin/nelvi-source.sha256")" != "$SOURCE_DIGEST" ]; then
    SOURCE_STALE=1
  fi
fi
# Source distributions omit generated native binaries. Use the existing
# canonical cross-build, including the two Linux Egress agents and manifests.
if [ "$SOURCE_STALE" = 1 ] || [ ! -f "$BIN" ] || [ ! -f "$MANIFEST" ] ||
   [ ! -f "$ROOT/bin/nelvi-native-egress.sha256" ] ||
   [ ! -f "$ROOT/bin/nelvi-native-egress-linux-amd64" ] ||
   [ ! -f "$ROOT/bin/nelvi-native-egress-linux-arm64" ]; then
  if ! command -v go >/dev/null 2>&1; then
    echo 'Go 1.27.4 or later is required to build Nelvi from source. Install Go and make it available on PATH.' >&2
    exit 3
  fi
  if [ ! -f "$ROOT/host/tools/build.sh" ] || [ ! -f "$ROOT/host/go.mod" ] || [ ! -f "$ROOT/src/backend/go.mod" ]; then
    echo 'Native build artifacts are missing and the Nelvi source tree is incomplete.' >&2
    exit 3
  fi
  printf '%s\n' 'Building Nelvi native binaries from source...'
  if ! sh "$ROOT/host/tools/build.sh"; then
    echo 'Nelvi native build failed.' >&2
    exit 3
  fi
  [ -f "$BIN" ] && [ -f "$MANIFEST" ] || { echo 'Native build did not produce the host manager and checksum manifest.' >&2; exit 3; }
  verify_manager
  if [ -n "$SOURCE_DIGEST" ]; then
    [ "$(cat "$ROOT/bin/nelvi-source.sha256")" = "$SOURCE_DIGEST" ] &&
      [ "$(bash "$ROOT/host/tools/source-digest.sh")" = "$SOURCE_DIGEST" ] || { echo "Nelvi source changed during build." >&2; exit 3; }
  fi
fi
# macOS 26+ Gatekeeper marks newly downloaded DEV archives as quarantined.
# Only the verified, selected Nelvi binary is released; system settings and
# unrelated files are never changed. Linux and older macOS stay unchanged.
if [ "$OS" = Darwin ] && command -v sw_vers >/dev/null 2>&1 && command -v xattr >/dev/null 2>&1; then
  MAC_MAJOR=$(sw_vers -productVersion | cut -d. -f1)
  case "$MAC_MAJOR" in
    ''|*[!0-9]*) ;;
    *)
      if [ "$MAC_MAJOR" -ge 26 ] && xattr -p com.apple.quarantine "$BIN" >/dev/null 2>&1; then
        xattr -d com.apple.quarantine "$BIN" || {
          echo 'macOS could not clear quarantine on the verified Nelvi binary.' >&2
          exit 3
        }
      fi
      ;;
  esac
fi
exec "$BIN" "$@"
