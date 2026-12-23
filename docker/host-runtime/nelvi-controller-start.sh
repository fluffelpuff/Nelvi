#!/bin/sh
set -eu
IFS= read -r active < /nelvi/instance/runtime/active-release
printf '%s\n' "$active" | grep -Eq '^[0-9]{2}\.(0[1-9]|1[0-2])\.[0-9]{1,3}\.[0-9]{6}[1-9][0-9]*(-dev)?$'
binary=/nelvi/releases/$active/bin/nelvi-service-controller
test -f "$binary"
test -x "$binary"
test ! -L "$binary"
if [ "${1:-}" = healthcheck ]; then
    test "$#" -le 3
    test "${2:-$active}" = "$active"
    test "$(readlink /proc/1/exe)" = "$binary"
    if [ -n "${3:-}" ]; then
        test "$(sha256sum /proc/1/exe | cut -d' ' -f1)" = "$3"
    fi
    wget -q -T 5 -O /dev/null http://127.0.0.1:8091/readyz
    exit
fi
test "$#" = 0
export NELVI_VERSION="$active"
exec "$binary"
