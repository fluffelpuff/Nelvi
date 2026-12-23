#!/bin/sh
set -eu
IFS= read -r active < /nelvi/instance/runtime/active-release
printf '%s\n' "$active" | grep -Eq '^[0-9]{2}\.(0[1-9]|1[0-2])\.[0-9]{1,3}\.[0-9]{6}[1-9][0-9]*(-dev)?$'
binary=/nelvi/releases/$active/bin/nelvi-native-gateway
test -f "$binary" && test -x "$binary" && test ! -L "$binary"
if [ "${1:-}" = verify ]; then
    test "$#" = 3 && test "$2" = "$active"
    test "$(readlink /proc/1/exe)" = "$binary"
    test "$(sha256sum /proc/1/exe | cut -d' ' -f1)" = "$3"
    exit
fi
test "$#" = 0
exec "$binary"
