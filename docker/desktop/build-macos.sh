#!/bin/sh
set -eu
: "${NELVI_SERVER_URL:?Specify --url when calling build-app.sh}"
: "${NELVI_VERSION:?NELVI_VERSION is required}"
: "${NELVI_MAC_ARCH:?NELVI_MAC_ARCH is required}"
: "${NELVI_MAC_MODE:?NELVI_MAC_MODE is required}"
case "$NELVI_MAC_MODE" in serverside|clientside) ;; *) echo 'Expected serverside or clientside' >&2; exit 2;; esac
case "$NELVI_MAC_ARCH" in arm64|x64|both) ;; *) echo 'Expected arm64, x64 or both' >&2; exit 2;; esac
# The image runs as the invoking host UID/GID, which has no guaranteed passwd
# entry and may resolve its home to /. Never let electron/get use /.cache.
# The downloaded Darwin runtimes and npm cache live in the writable bind mount.
export HOME=/tmp/nelvi-mac-build/home
export XDG_CACHE_HOME=/cache
export ELECTRON_CACHE=/cache/electron
export electron_config_cache=/cache/electron
# A host-only build: the final output mount receives only zipped .app bundles.
mkdir -p "$HOME" /tmp/nelvi-mac-build/app /tmp/nelvi-mac-build/tools /out /cache/npm /cache/electron
# Give a clear error if Docker Desktop cannot write the host-backed cache.
cache_probe=$(mktemp /cache/electron/.nelvi-cache-write-XXXXXX) || {
  echo 'ERROR: Electron cache /cache/electron is not writable by this Docker UID; check .cache/desktop-macos permissions on host.' >&2
  exit 1
}
rm -f "$cache_probe"
cd /tmp/nelvi-mac-build/app
cp /source/src/desktop/electron/main.cjs .
cp /source/src/desktop/electron/preload.cjs .
cp /source/src/desktop/electron/backend-proxy.cjs .
cp /source/src/desktop/electron/prepare-package.mjs .
cp /source/src/desktop/electron/package.json .
cp /source/src/desktop/electron/nelvi.icns /tmp/nelvi-mac-build/nelvi.icns
if [ "$NELVI_MAC_MODE" = clientside ]; then
  # Compile the canonical Angular Workspace in an isolated temporary directory.
  # The source tree is mounted read-only, and backend source is not copied.
  build=/tmp/nelvi-mac-build/frontend
  mkdir -p "$build/frontend" "$build/distributions" "$build/tools"
  cp /source/src/package.json /source/src/package-lock.json "$build/"
  cp /source/src/angular.json /source/src/ngsw-config.json /source/src/tsconfig*.json "$build/"
  cp /source/src/VERSION /source/src/release-contract.json /source/src/release-implementations.json "$build/"
  for script in build-workspace.mjs generate-release-build-config.mjs release-contract.mjs release-selection.mjs build-version-registry.mjs; do
    cp "/source/src/tools/$script" "$build/tools/"
  done
  cp -R /source/src/frontend/src /source/src/frontend/public "$build/frontend/"
  cp -R /source/src/distributions/. "$build/distributions/"
  cp /source/src/tools/generate-client-build-config.mjs "$build/tools/"
  cd "$build"
  npm ci --cache /cache/npm --no-audit --no-fund
  node tools/generate-client-build-config.mjs --server-url "$NELVI_SERVER_URL" --distribution nelvi
  # Frontend media dependencies remain the same as in the browser/PWA build.
  cp /source/src/tools/stage-and-verify-pdf-worker.mjs /source/src/tools/stage-and-verify-xterm-styles.mjs "$build/tools/"
  node tools/stage-and-verify-pdf-worker.mjs
  node tools/stage-and-verify-xterm-styles.mjs
  node tools/build-workspace.mjs desktop
  # Electron's CSP blocks the inline onload handler that critical CSS emits.
  cp /source/src/tools/nelvi-secure-critical-css.mjs /source/src/tools/nelvi-deferred-styles.js "$build/tools/"
  node tools/nelvi-secure-critical-css.mjs dist
  test -s "$build/dist/index.html" || { echo 'ERROR: Client-side Workspace build did not emit index.html' >&2; exit 1; }
  cp -R "$build/dist/." /tmp/nelvi-mac-build/app/renderer/
  cd /tmp/nelvi-mac-build/app
  NELVI_RENDERER_MODE=bundled node prepare-package.mjs
else
  NELVI_RENDERER_MODE=remote node prepare-package.mjs
fi
# Do not install/download a Linux Electron runtime: Electron Packager obtains
# the actual official Darwin binary for each requested architecture.
printf '%s\n' '{"name":"nelvi-macos-builder","private":true,"version":"1.0.0","dependencies":{"@electron/packager":"20.3.0"}}' > /tmp/nelvi-mac-build/tools/package.json
cd /tmp/nelvi-mac-build/tools
npm install --cache /cache/npm --no-audit --no-fund --ignore-scripts --prefer-offline --package-lock=false
export NODE_PATH=/tmp/nelvi-mac-build/tools/node_modules
if [ "$NELVI_MAC_ARCH" = both ]; then
  NELVI_PACK_ARCH=arm64 node /usr/local/bin/nelvi-package-macos
  NELVI_PACK_ARCH=x64 node /usr/local/bin/nelvi-package-macos
else
  NELVI_PACK_ARCH="$NELVI_MAC_ARCH" node /usr/local/bin/nelvi-package-macos
fi
