#!/usr/bin/env bash
set -euo pipefail
[[ $# == 1 ]] || { echo 'Usage: check-source-release.sh RELEASE.zip' >&2; exit 2; }
archive=$1
[[ -f "$archive" && -f "$archive.sha256" ]] || { echo 'Missing archive or checksum' >&2; exit 1; }
# Compare actual bytes, independent of the extraction directory.
if command -v sha256sum >/dev/null 2>&1; then actual=$(sha256sum "$archive" | awk '{print $1}'); else actual=$(shasum -a 256 "$archive" | awk '{print $1}'); fi
read -r expected name extra < "$archive.sha256"
[[ "$actual" == "$expected" && "$name" == "$(basename "$archive")" && -z "${extra:-}" ]] || { echo 'Archive checksum mismatch' >&2; exit 1; }
unzip -tq "$archive"
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
unzip -Z1 "$archive" > "$work/entries"
if grep -Ei '(^[^/]+/(bin|data|\.nelvi)/|/(node_modules|dist|dist-server|dist-compose|dist-ndk-preview|dist-distribution|dist-release|dist-desktop|\.angular|\.cache|__pycache__)/|\.(napp|nservice|naddon|nbundle|nxb|nar|nelvi|nlib|exe|so|dll|dylib|wasm|zip|tar|gz|vsix|o|a)$)' "$work/entries"; then echo 'Generated artifact included in source ZIP' >&2; exit 1; fi
unzip -q "$archive" -d "$work/tree"
roots=("$work/tree"/Nelvi-*)
[[ ${#roots[@]} == 1 && -d "${roots[0]}" ]] || { echo 'Invalid archive root' >&2; exit 1; }
root=${roots[0]}
[[ "$(basename "$root")" == "Nelvi-$(cat "$root/VERSION")" && -x "$root/nelvi.sh" && -x "$root/host/tools/build.sh" ]]
# Static fonts, images, vendor resources and textual source fixtures are valid;
# actual executable/object/archive formats must not be hidden by renaming.
if find "$root" -type f -print0 | xargs -0 file | grep -Ei ':.*(ELF |Mach-O|PE32|MS-DOS executable|current ar archive|WebAssembly \(wasm\)|Zip archive data|gzip compressed data)'; then echo 'Compiled or archived binary in source ZIP' >&2; exit 1; fi
printf 'PASS source-only ZIP: %s files, SHA-256 %s\n' "$(wc -l < "$work/entries" | tr -d ' ')" "$actual"
