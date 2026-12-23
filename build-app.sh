#!/bin/sh
# Build-locked native Nelvi Workspace; the canonical codebase is shared.
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
URL=''; MODE='serverside'; PLATFORM='mac'; ARCH='both'; OUT=''; PLAIN=0
SEEN_URL=0; SEEN_MODE=0; SEEN_PLATFORM=0; SEEN_ARCH=0
usage() {
  cat <<'HELP'
Usage: ./build-app.sh [--url https://nelvi.example.com] [--mode serverside|clientside]
                      [--platform mac|windows|linux|freebsd] [--arch arm64|x64|both]
                      [--out directory] [--plain|--no-tui]
Without required values in a terminal, the centered Nelvi build wizard asks for them.
With a pinned URL outside a terminal, omitted options default to serverside/mac/both.
Supported targets: macOS (arm64/x64), Windows (arm64/x64), Linux (arm64/x64).
FreeBSD (x64): experimental portable application requiring native FreeBSD electron44;
FreeBSD executable binaries are not available from official upstream Electron.
The selected origin and execution mode are locked at build time. No user setting.
Results are unsigned/unnotarized developer bundles; Docker + internet required.
HELP
}
while [ "$#" -gt 0 ]; do
  case "$1" in
    --url|--mode|--platform|--arch|--out)
      [ "$#" -ge 2 ] || { echo "Missing value for $1" >&2; exit 2; }
      key=$1; value=$2; shift 2;;
    --url=*|--mode=*|--platform=*|--arch=*|--out=*)
      key=${1%%=*}; value=${1#*=}; shift;;
    --plain|--no-tui) PLAIN=1; shift; continue;;
    -h|--help) usage; exit 0;;
    *) echo "Unknown argument: $1" >&2; usage >&2; exit 2;;
  esac
  case "$key" in
    --url) URL=$value; SEEN_URL=1;;
    --mode) MODE=$value; SEEN_MODE=1;;
    --platform) PLATFORM=$value; SEEN_PLATFORM=1;;
    --arch) ARCH=$value; SEEN_ARCH=1;;
    --out) OUT=$value;;
  esac
done
case "$MODE" in serverside|clientside) ;; *) echo 'Use --mode serverside|clientside' >&2; exit 2;; esac
case "$PLATFORM" in mac|macos) PLATFORM=mac;; windows|win) PLATFORM=windows;; linux|freebsd) ;; *) echo 'Use --platform mac|windows|linux|freebsd' >&2; exit 2;; esac
case "$ARCH" in arm64|x64|both) ;; *) echo 'Use --arch arm64|x64|both' >&2; exit 2;; esac
# FreeBSD currently packages only amd64 and relies on a native Electron port.
if [ "$PLATFORM" = freebsd ] && [ "$SEEN_ARCH" -eq 0 ]; then ARCH=x64; fi
# The existing terminal presentation is a shared standalone component (no CSS/UI changes).
interactive=0
if [ "$PLAIN" -eq 0 ] && [ -t 0 ] && [ -t 1 ] && [ "${TERM:-}" != dumb ] &&
   command -v node >/dev/null 2>&1 &&
   node -e 'process.exit(Number(process.versions.node.split(".")[0])<22?1:0)' >/dev/null 2>&1; then
  interactive=1
fi
if [ "$interactive" -eq 1 ] &&
   { [ "$SEEN_URL" -eq 0 ] || [ "$SEEN_MODE" -eq 0 ] || [ "$SEEN_PLATFORM" -eq 0 ] || [ "$SEEN_ARCH" -eq 0 ]; }; then
  temp=$(mktemp "${TMPDIR:-/tmp}/nelvi-build-menu.XXXXXXXX")
  trap 'rm -f "$temp"' EXIT HUP INT TERM
  if ! NELVI_BUILD_MENU_OUT="$temp" NELVI_BUILD_MENU_VERSION="$(cat "$ROOT/VERSION")" \
      NELVI_BUILD_MENU_URL="$URL" NELVI_BUILD_MENU_MODE="$MODE" \
      NELVI_BUILD_MENU_PLATFORM="$PLATFORM" NELVI_BUILD_MENU_ARCH="$ARCH" \
      NELVI_BUILD_MENU_SEEN_URL="$SEEN_URL" NELVI_BUILD_MENU_SEEN_MODE="$SEEN_MODE" \
      NELVI_BUILD_MENU_SEEN_PLATFORM="$SEEN_PLATFORM" NELVI_BUILD_MENU_SEEN_ARCH="$SEEN_ARCH" \
      node "$ROOT/deploy/lib/build-app-menu.mjs"; then
    echo 'Build cancelled.' >&2
    exit 1
  fi
  URL=$(sed -n '1p' "$temp")
  MODE=$(sed -n '2p' "$temp")
  PLATFORM=$(sed -n '3p' "$temp")
  ARCH=$(sed -n '4p' "$temp")
  rm -f "$temp"
  trap - EXIT HUP INT TERM
fi
[ -n "$URL" ] || { echo 'Missing required --url (run without --plain in an interactive terminal to configure).' >&2; exit 2; }
case "$URL" in http://*|https://*) ;; *) echo 'URL must begin with http:// or https://' >&2; exit 2;; esac
# Never bake in credentials, paths, query parameters or fragments.
if command -v node >/dev/null 2>&1; then
  node -e 'try { const u=new URL(process.argv[1]); if(!["http:","https:"].includes(u.protocol)||u.username||u.password||u.pathname!=="/"||u.search||u.hash) process.exit(2) } catch {process.exit(2)}' "$URL" || { echo 'Use a clean Core origin without credentials, path or query.' >&2; exit 2; }
fi
case "$PLATFORM:$ARCH" in
  mac:arm64|mac:x64|mac:both|windows:arm64|windows:x64|windows:both|linux:arm64|linux:x64|linux:both|freebsd:x64) ;;
  *) echo "Unsupported architecture '$ARCH' for platform '$PLATFORM'" >&2; exit 2;;
esac
command -v docker >/dev/null 2>&1 || { echo 'Docker is required to build the native app.' >&2; exit 127; }
VERSION=$(cat "$ROOT/VERSION")
[ -n "$VERSION" ] || { echo 'Nelvi VERSION is missing' >&2; exit 2; }
case "$PLATFORM" in mac) dir=macos;; *) dir=$PLATFORM;; esac
[ -n "$OUT" ] || OUT="$ROOT/dist/desktop/$dir"
# Platform-specific output isolation; no overwrite of existing release artifacts.
if [ "$PLATFORM" = mac ]; then
  CACHE="$ROOT/.cache/desktop-macos"
  DOCKERFILE="$ROOT/docker/desktop/Dockerfile.macos"
  IMAGE="nelvi-macos-app-builder:$VERSION"
else
  CACHE="$ROOT/.cache/desktop-targets"
  if [ "$PLATFORM" = windows ]; then
    DOCKERFILE="$ROOT/docker/desktop/Dockerfile.windows-targets"
    IMAGE="nelvi-windows-app-builder:$VERSION"
  else
    DOCKERFILE="$ROOT/docker/desktop/Dockerfile.targets"
    IMAGE="nelvi-desktop-app-builder:$VERSION"
  fi
fi
mkdir -p "$OUT" "$CACHE/npm" "$CACHE/electron"
OUT=$(CDPATH= cd -- "$OUT" && pwd)
case "$ARCH" in both) EXPECTED='arm64 x64';; *) EXPECTED=$ARCH;; esac
for a in $EXPECTED; do
  case "$PLATFORM" in
    mac) filename="Nelvi-Workspace-${VERSION}-${MODE}-macOS-${a}.app.zip";;
    windows) filename="Nelvi-Workspace-${VERSION}-${MODE}-Windows-${a}.zip";;
    linux) filename="Nelvi-Workspace-${VERSION}-${MODE}-Linux-${a}.tar.gz";;
    freebsd) filename="Nelvi-Workspace-${VERSION}-${MODE}-FreeBSD-${a}.tar.gz";;
  esac
  [ ! -e "$OUT/$filename" ] || { echo "Refusing to overwrite $OUT/$filename" >&2; exit 2; }
done
build_ui_enabled() {
  [ "$PLAIN" -eq 0 ] && [ -t 0 ] && [ -t 1 ] && [ "${TERM:-}" != dumb ] &&
    command -v node >/dev/null 2>&1 &&
    node -e 'process.exit(Number(process.versions.node.split(".")[0])<22?1:0)' >/dev/null 2>&1
}
build_with_progress() {
  build_step=$1; shift
  if build_ui_enabled; then
    node "$ROOT/deploy/lib/deploy-console.mjs" run --action=build "--step=$build_step" \
      "--version=$VERSION" "--lang=${LANGUAGE:-en}" --engine=command -- "$@"
  else
    "$@"
  fi
}
echo "Building Nelvi $PLATFORM native app ($MODE) for $ARCH with pinned Core origin: $URL"
build_with_progress image docker build -f "$DOCKERFILE" -t "$IMAGE" "$ROOT"
if [ "$PLATFORM" = mac ]; then
  build_with_progress bundle docker run --rm --user "$(id -u):$(id -g)" \
    -v "$ROOT:/source:ro" -v "$OUT:/out" -v "$CACHE:/cache" \
    -e "NELVI_SERVER_URL=$URL" -e "NELVI_MAC_MODE=$MODE" -e "NELVI_VERSION=$VERSION" \
    -e "NELVI_MAC_ARCH=$ARCH" "$IMAGE"
else
  build_with_progress bundle docker run --rm --user "$(id -u):$(id -g)" \
    -v "$ROOT:/source:ro" -v "$OUT:/out" -v "$CACHE:/cache" \
    -e "NELVI_SERVER_URL=$URL" -e "NELVI_NATIVE_MODE=$MODE" -e "NELVI_VERSION=$VERSION" \
    -e "NELVI_NATIVE_ARCH=$ARCH" -e "NELVI_NATIVE_TARGET=$PLATFORM" "$IMAGE"
fi
for a in $EXPECTED; do
  case "$PLATFORM" in
    mac) filename="Nelvi-Workspace-${VERSION}-${MODE}-macOS-${a}.app.zip";;
    windows) filename="Nelvi-Workspace-${VERSION}-${MODE}-Windows-${a}.zip";;
    linux) filename="Nelvi-Workspace-${VERSION}-${MODE}-Linux-${a}.tar.gz";;
    freebsd) filename="Nelvi-Workspace-${VERSION}-${MODE}-FreeBSD-${a}.tar.gz";;
  esac
  [ -s "$OUT/$filename" ] || { echo "Build did not produce expected archive: $OUT/$filename" >&2; exit 1; }
done
echo "Build complete: $OUT"
