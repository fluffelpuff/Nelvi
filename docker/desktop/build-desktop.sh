#!/bin/sh
set -eu
: "${NELVI_SERVER_URL:?NELVI_SERVER_URL is required}"
: "${NELVI_VERSION:?NELVI_VERSION is required}"
: "${NELVI_DESKTOP_TARGET:?NELVI_DESKTOP_TARGET is required}"
rm -rf /work && mkdir -p /work /out
cp -a /source/. /work/
cd /work/src
node tools/generate-client-build-config.mjs --server-url "$NELVI_SERVER_URL"
npm ci --cache /cache/npm --prefer-offline
node tools/build-workspace.mjs desktop
node tools/nelvi-secure-critical-css.mjs dist
cd desktop/electron
rm -rf renderer out
mkdir -p renderer
cp -a ../../dist/. renderer/
npm install --cache /cache/npm --prefer-offline --no-audit --no-fund
NELVI_SERVER_URL="$NELVI_SERVER_URL" NELVI_VERSION="$NELVI_VERSION" node prepare-package.mjs
case "$NELVI_DESKTOP_TARGET" in
  linux) npm run dist:linux ;;
  windows) npm run dist:windows ;;
  *) echo "unsupported container desktop target: $NELVI_DESKTOP_TARGET" >&2; exit 2 ;;
esac
cp -a out/. /out/
