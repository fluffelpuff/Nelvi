#!/bin/sh
set -eu
: "${NELVI_SERVER_URL:?Core origin is required}"
: "${NELVI_VERSION:?Release version is required}"
: "${NELVI_NATIVE_TARGET:?Target is required}"
: "${NELVI_NATIVE_ARCH:?Architecture is required}"
: "${NELVI_NATIVE_MODE:?Build mode is required}"
case "$NELVI_NATIVE_TARGET:$NELVI_NATIVE_ARCH" in
  linux:arm64|linux:x64|linux:both|windows:arm64|windows:x64|windows:both|freebsd:x64) ;;
  *) echo 'Unsupported target/architecture combination' >&2; exit 2;;
esac
case "$NELVI_NATIVE_MODE" in serverside|clientside) ;; *) echo 'Expected serverside or clientside' >&2; exit 2;; esac
export HOME=/tmp/nelvi-native-build/home
export XDG_CACHE_HOME=/cache
export ELECTRON_CACHE=/cache/electron
export electron_config_cache=/cache/electron
mkdir -p "$HOME" /tmp/nelvi-native-build/app /tmp/nelvi-native-build/tools /out /cache/npm /cache/electron
probe=$(mktemp /cache/electron/.nelvi-cache-write-XXXXXX) || {
  echo 'ERROR: Electron cache not writable by the invoking Docker UID.' >&2; exit 1;
}
rm -f "$probe"
cd /tmp/nelvi-native-build/app
cp /source/src/desktop/electron/main.cjs .
cp /source/src/desktop/electron/preload.cjs .
cp /source/src/desktop/electron/backend-proxy.cjs .
cp /source/src/desktop/electron/prepare-package.mjs .
cp /source/src/desktop/electron/package.json .
cp /source/src/desktop/electron/nelvi.ico .
cp /source/src/desktop/electron/nelvi.png .
if [ "$NELVI_NATIVE_MODE" = clientside ]; then
  # Exactly the canonical Angular workspace; no second app shell.
  build=/tmp/nelvi-native-build/frontend
  mkdir -p "$build/frontend" "$build/distributions" "$build/tools"
  cp /source/src/package.json /source/src/package-lock.json "$build/"
  cp /source/src/angular.json /source/src/ngsw-config.json /source/src/tsconfig*.json "$build/"
  cp /source/src/VERSION /source/src/release-contract.json /source/src/release-implementations.json "$build/"
  for script in build-workspace.mjs generate-release-build-config.mjs release-contract.mjs release-selection.mjs build-version-registry.mjs; do
    cp "/source/src/tools/$script" "$build/tools/"
  done
  cp -R /source/src/frontend/src /source/src/frontend/public "$build/frontend/"
  cp -R /source/src/distributions/. "$build/distributions/"
  for script in generate-client-build-config.mjs stage-and-verify-pdf-worker.mjs stage-and-verify-xterm-styles.mjs; do
    cp "/source/src/tools/$script" "$build/tools/"
  done
  cd "$build"
  npm ci --cache /cache/npm --no-audit --no-fund
  node tools/generate-client-build-config.mjs --server-url "$NELVI_SERVER_URL" --distribution nelvi
  node tools/stage-and-verify-pdf-worker.mjs
  node tools/stage-and-verify-xterm-styles.mjs
  node tools/build-workspace.mjs desktop
  # Electron's CSP blocks the inline onload handler that critical CSS emits.
  cp /source/src/tools/nelvi-secure-critical-css.mjs /source/src/tools/nelvi-deferred-styles.js "$build/tools/"
  node tools/nelvi-secure-critical-css.mjs dist
  test -s "$build/dist/index.html" || { echo 'ERROR: Workspace build did not emit index.html' >&2; exit 1; }
  cp -R "$build/dist/." /tmp/nelvi-native-build/app/renderer/
  cd /tmp/nelvi-native-build/app
  NELVI_RENDERER_MODE=bundled node prepare-package.mjs
else
  NELVI_RENDERER_MODE=remote node prepare-package.mjs
fi
# FreeBSD uses its own Electron port; never download or ship a Linux Electron binary.
if [ "$NELVI_NATIVE_TARGET" = freebsd ]; then
  node /usr/local/bin/nelvi-package-targets
  exit 0
fi
printf '%s\n' '{"name":"nelvi-targets-builder","private":true,"version":"1.0.0","dependencies":{"@electron/packager":"20.3.0"}}' > /tmp/nelvi-native-build/tools/package.json
cd /tmp/nelvi-native-build/tools
npm install --cache /cache/npm --no-audit --no-fund --ignore-scripts --prefer-offline --package-lock=false
export NODE_PATH=/tmp/nelvi-native-build/tools/node_modules
if [ "$NELVI_NATIVE_ARCH" = both ]; then
  NELVI_PACK_ARCH=arm64 node /usr/local/bin/nelvi-package-targets
  NELVI_PACK_ARCH=x64 node /usr/local/bin/nelvi-package-targets
else
  NELVI_PACK_ARCH="$NELVI_NATIVE_ARCH" node /usr/local/bin/nelvi-package-targets
fi
