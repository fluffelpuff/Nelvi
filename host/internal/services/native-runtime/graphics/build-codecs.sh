#!/bin/sh
# Build the release-owned codecs from independently SHA-256-pinned upstream
# archives. No application APK or shared codec library participates in linking.
set -eu
# libvpx's configure explicitly requires GNU diff, not BusyBox diff.
if ! diff --version >/dev/null 2>&1 || ! cmp --version >/dev/null 2>&1; then
 echo 'NWC_CODEC_BUILD_DIFFUTILS_REQUIRED' >&2; exit 1
fi
prefix=/build/nelvi-codecs
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
wget -q -O "$work/libvpx.tar.gz" https://github.com/webmproject/libvpx/archive/refs/tags/v1.17.0.tar.gz || { echo 'NWC_CODEC_BUILD_DOWNLOAD_FAILED: vpx' >&2; exit 1; }
wget -q -O "$work/opus.tar.gz" https://downloads.xiph.org/releases/opus/opus-1.6.1.tar.gz || { echo 'NWC_CODEC_BUILD_DOWNLOAD_FAILED: opus' >&2; exit 1; }
(cd "$work" && printf '%s\n' \
 '1020f184046187baa2985dbde38e0691f49c44088bca7a1842b0236c6081dc0a  libvpx.tar.gz' \
 '6ffcb593207be92584df15b32466ed64bbec99109f007c82205f0194572411a1  opus.tar.gz' | sha256sum -c -) || { echo 'NWC_CODEC_BUILD_INTEGRITY_FAILED' >&2; exit 1; }
tar -xzf "$work/libvpx.tar.gz" -C "$work"
tar -xzf "$work/opus.tar.gz" -C "$work"
case $(uname -m) in
 x86_64) target=x86_64-linux-gcc ;;
 aarch64) target=arm64-linux-gcc ;;
 *) echo 'NWC_CODEC_BUILD_ARCH_UNSUPPORTED' >&2; exit 1 ;;
esac
jobs=$(getconf _NPROCESSORS_ONLN 2>/dev/null || echo 2)
[ "$jobs" -le 4 ] || jobs=4
(cd "$work/libvpx-1.17.0" || exit 1
 ./configure --target="$target" --prefix="$prefix" \
 --enable-static --disable-shared --enable-pic --disable-examples --disable-tools \
 --disable-docs --disable-unit-tests --disable-vp9 || { if [ -f config.log ]; then tail -n 100 config.log >&2; fi; echo 'NWC_CODEC_BUILD_VPX_CONFIGURE_FAILED' >&2; exit 1; }
 make -j"$jobs" || { echo 'NWC_CODEC_BUILD_VPX_COMPILE_FAILED' >&2; exit 1; }
 make install || { echo 'NWC_CODEC_BUILD_VPX_INSTALL_FAILED' >&2; exit 1; })
(cd "$work/opus-1.6.1" || exit 1
 ./configure --prefix="$prefix" --libdir="$prefix/lib" \
 --enable-static --disable-shared --with-pic --disable-extra-programs --disable-doc || { if [ -f config.log ]; then tail -n 100 config.log >&2; fi; echo 'NWC_CODEC_BUILD_OPUS_CONFIGURE_FAILED' >&2; exit 1; }
 make -j"$jobs" || { echo 'NWC_CODEC_BUILD_OPUS_COMPILE_FAILED' >&2; exit 1; }
 make install || { echo 'NWC_CODEC_BUILD_OPUS_INSTALL_FAILED' >&2; exit 1; })
if [ ! -s "$prefix/lib/libvpx.a" ] || [ ! -s "$prefix/lib/libopus.a" ] || [ ! -s "$prefix/include/vpx/vpx_encoder.h" ] || [ ! -s "$prefix/include/opus/opus.h" ]; then
 echo 'NWC_CODEC_BUILD_ARTIFACT_MISSING' >&2; exit 1
fi
# Do not allow the compiler to silently prefer a shared library.
if find "$prefix/lib" -name '*.so*' | grep -q .; then
 echo 'NWC_CODEC_BUILD_SHARED_LIBRARY' >&2; exit 1
fi
mkdir -p /out/codec-licenses
cp "$work/libvpx-1.17.0/LICENSE" /out/codec-licenses/libvpx-LICENSE
cp "$work/libvpx-1.17.0/PATENTS" /out/codec-licenses/libvpx-PATENTS
cp "$work/opus-1.6.1/COPYING" /out/codec-licenses/opus-COPYING
# cgo uses pkg-config for both packages. Include the static archives' private
# linker dependencies while keeping XKB and musl dynamic for the existing NGA
# optional loader. Only the private prefix contains vpx/opus at build time.
cat > "$prefix/pkg-config-static" <<'WRAPPER'
#!/bin/sh
case " $* " in
 *" vpx "*|*" opus "*) exec /usr/bin/pkgconf --static "$@" ;;
 *) exec /usr/bin/pkgconf "$@" ;;
esac
WRAPPER
chmod 0755 "$prefix/pkg-config-static"
