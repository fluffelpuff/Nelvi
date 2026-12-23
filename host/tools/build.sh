#!/bin/sh
# Developer/CI cross compilation; requires an installed Go toolchain.
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
mkdir -p "$ROOT/bin"
SOURCE_BEFORE=$(bash "$ROOT/host/tools/source-digest.sh")
STAGE=$(mktemp -d "$ROOT/bin/.nelvi-build.XXXXXX")
trap 'rm -rf "$STAGE"' EXIT
trap 'exit 1' HUP INT TERM
for OS in darwin linux; do
  for ARCH in amd64 arm64; do
    (cd "$ROOT/host" && CGO_ENABLED=0 GOOS="$OS" GOARCH="$ARCH" \
      go build -trimpath -buildvcs=false -ldflags='-s -w' \
      -o "$STAGE/nelvi-host-$OS-$ARCH" ./cmd/nelvi-host)
  done
done
: > "$STAGE/nelvi-host.sha256"
for OS in darwin linux; do
  for ARCH in amd64 arm64; do
    NAME="nelvi-host-$OS-$ARCH"
    if command -v shasum >/dev/null 2>&1; then
      DIGEST=$(shasum -a 256 "$STAGE/$NAME" | awk '{print $1}')
    elif command -v sha256sum >/dev/null 2>&1; then
      DIGEST=$(sha256sum "$STAGE/$NAME" | awk '{print $1}')
    else
      echo 'SHA-256 utility required' >&2; exit 1
    fi
    [ "${#DIGEST}" -eq 64 ] || exit 1
    printf '%s  %s\n' "$DIGEST" "$NAME" >> "$STAGE/nelvi-host.sha256"
  done
done
printf 'Go host binaries and hashes built\n'
# The managed outer-host service uses the same native egress agent as the
# container. Package both Linux architectures; no compiler required on host.
: > "$STAGE/nelvi-native-egress.sha256"
for ARCH in amd64 arm64; do
  NAME="nelvi-native-egress-linux-$ARCH"
  sh "$ROOT/host/tools/build-egress.sh" "$ARCH" "$STAGE/$NAME"
  if command -v shasum >/dev/null 2>&1; then
    DIGEST=$(shasum -a 256 "$STAGE/$NAME" | awk '{print $1}')
  elif command -v sha256sum >/dev/null 2>&1; then
    DIGEST=$(sha256sum "$STAGE/$NAME" | awk '{print $1}')
  else exit 1; fi
  [ "${#DIGEST}" -eq 64 ] || exit 1
  printf '%s  %s\n' "$DIGEST" "$NAME" >> "$STAGE/nelvi-native-egress.sha256"
done
SOURCE_AFTER=$(bash "$ROOT/host/tools/source-digest.sh")
[ "$SOURCE_BEFORE" = "$SOURCE_AFTER" ] || { echo 'Nelvi source changed during build.' >&2; exit 3; }
# Do not overwrite cached binaries during a failed compile. Publish the
# source proof last, only once all binaries and checksum manifests exist.
printf '%s\n' "$SOURCE_AFTER" > "$STAGE/nelvi-source.sha256"
rm -f "$ROOT/bin/nelvi-source.sha256"
for FILE in "$STAGE"/nelvi-host-* "$STAGE"/nelvi-native-egress-* "$STAGE"/nelvi-host.sha256 "$STAGE"/nelvi-native-egress.sha256; do
  mv -f "$FILE" "$ROOT/bin/"
done
mv -f "$STAGE/nelvi-source.sha256" "$ROOT/bin/nelvi-source.sha256"
