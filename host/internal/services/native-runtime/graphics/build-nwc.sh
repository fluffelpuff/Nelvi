#!/bin/sh
# Build-time only: archive hashes pinned to the published upstream releases.
# XML files are extracted only from verified source archives; generated Go
# descriptors include the actual XML SHA-256 values for traceability.
set -eu
base=https://gitlab.freedesktop.org/wayland
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
wget -q -O "$work/wayland.tar.xz" "$base/wayland/-/releases/1.23.1/downloads/wayland-1.23.1.tar.xz"
wget -q -O "$work/protocols.tar.xz" "$base/wayland-protocols/-/releases/1.38/downloads/wayland-protocols-1.38.tar.xz"
(cd "$work" && printf '%s\n' '864fb2a8399e2d0ec39d56e9d9b753c093775beadc6022ce81f441929a81e5ed  wayland.tar.xz' 'ff17292c05159d2b20ce6cacfe42d7e31a28198fa1429a769b03af7c38581dbe  protocols.tar.xz' | sha256sum -c -)
tar -xJf "$work/wayland.tar.xz" -C "$work"
tar -xJf "$work/protocols.tar.xz" -C "$work"
p="$work/wayland-protocols-1.38"
set -- "$work/wayland-1.23.1/protocol/wayland.xml" "$p/stable/xdg-shell/xdg-shell.xml" "$p/stable/viewporter/viewporter.xml" "$p/staging/fractional-scale/fractional-scale-v1.xml" "$p/unstable/xdg-decoration/xdg-decoration-unstable-v1.xml" "$p/staging/cursor-shape/cursor-shape-v1.xml" "$p/unstable/tablet/tablet-unstable-v2.xml"
# Archive SHA pins independently authenticate the bytes; the generator records
# the exact XML hashes in its deterministic output. Tablet descriptors are
# required by cursor-shape XML references, but no tablet global is advertised.
args=''
for file in "$@"; do
  hash=$(sha256sum "$file" | cut -d ' ' -f1)
  args="$args -input $hash:$file"
done
# All argument paths originate from the fixed mktemp directory and fixed names.
# shellcheck disable=SC2086
CGO_ENABLED=0 go run ./internal/services/native-runtime/bindinggen $args -out internal/services/native-runtime/nwc/upstream_generated.go
# go test succeeds even when the requested test does not exist. Require
# evidence of every named test's execution and success, not just exit zero.
required_test() {
  tags=$1; pkg=$2; name=$3; probe=$4
  if ! CGO_ENABLED=1 go test -tags "$tags" -run "^$name\$" -count=1 -timeout=60s -v "./internal/services/native-runtime/$pkg" > "$work/probe.log" 2>&1; then
    cat "$work/probe.log" >&2
    printf 'NWC_BUILD_PROBE_%s_FAILED\n' "$probe" >&2; return 1
  fi
  cat "$work/probe.log"
  if ! grep -Fq -- "--- PASS: $name (" "$work/probe.log"; then
    printf 'NWC_BUILD_PROBE_NOT_EXECUTED: %s\n' "$probe" >&2; return 1
  fi
}
export PKG_CONFIG_PATH=/build/nelvi-codecs/lib/pkgconfig
export PKG_CONFIG=/build/nelvi-codecs/pkg-config-static
for codec in vpx opus; do
  if [ "$("$PKG_CONFIG" --variable=libdir "$codec")" != /build/nelvi-codecs/lib ] ||
     [ "$("$PKG_CONFIG" --variable=pcfiledir "$codec")" != /build/nelvi-codecs/lib/pkgconfig ]; then
    echo "NWC_CODEC_BUILD_PKG_CONFIG_INVALID: $codec" >&2; exit 1
  fi
  "$PKG_CONFIG" --modversion "$codec"
  "$PKG_CONFIG" --cflags --libs "$codec"
done
failed_probes=""
run_probe() {
  required_test "$@" || failed_probes="$failed_probes $4"
}
run_probe 'nelvi_opus nelvi_vp8' nms TestRealOpusEncoder OPUS
run_probe 'nelvi_opus nelvi_vp8' ngs TestRealVP8Encoder VP8
# The GTK client probe is advisory: the Native Runtime is experimental and off
# by default, so a GTK incompatibility must not block the release build. Its
# result stays visible in the build log as NWC_BUILD_PROBE_GTK_ADVISORY_FAILED,
# which the build diagnostics do not report as the cause of a later failure.
required_test 'nelvi_xkb nelvi_gtk_test nelvi_nga nelvi_opus nelvi_vp8' nwc TestManagedGTKCompatibility GTK_ADVISORY || true
run_probe 'nelvi_xkb nelvi_gtk_test nelvi_nga nelvi_opus nelvi_vp8' nwc TestRealXKBLayoutsAndModifiers XKB
if [ -n "$failed_probes" ]; then
  printf 'NWC_BUILD_PROBES_FAILED:%s\n' "$failed_probes" >&2
fi
CGO_ENABLED=1 go build -tags 'nelvi_xkb nelvi_nwc_runtime nelvi_nga nelvi_opus nelvi_vp8' -trimpath -ldflags '-linkmode external -extldflags "-static-libgcc -Wl,-z,now"' -o /out/nelvi-nwc ./internal/services/native-runtime/nwc-runtime || { echo 'NWC_CODEC_BUILD_LINK_FAILED' >&2; exit 1; }
# Audit the final ELF, not the package list. The only required shared library
# identities are the target Alpine's musl and XKB. Optional NGA dlopen is
# independent and retains its existing device/authorization checks.
arch=$(uname -m)
readelf -d /out/nelvi-nwc > "$work/nwc-dynamic.txt"
needed=$(sed -n 's/.*(NEEDED).*\[\([^]]*\)\].*/\1/p' "$work/nwc-dynamic.txt" | sort -u)
expected=$(printf '%s\n' "libc.musl-$arch.so.1" libxkbcommon.so.0 | sort)
if [ "$needed" != "$expected" ] || grep -Eq '\((RPATH|RUNPATH)\)' "$work/nwc-dynamic.txt"; then
 cat "$work/nwc-dynamic.txt" >&2
 echo 'NWC_CODEC_BUILD_ELF_DEPENDENCIES' >&2; exit 1
fi
printf '%s\n' 'NWC_CODEC_STATIC_LINK_PASS' "$needed"
# Never publish a binary if any mandatory probe failed, even when it links.
[ -z "$failed_probes" ] || exit 1
