#!/bin/sh
# Canonical Egress compiler invocation for distribution and Native Lab.
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
case "$1" in amd64|arm64) ;; *) exit 2;; esac
cd "$ROOT/src/backend"
CGO_ENABLED=0 GOOS=linux GOARCH="$1" go build -trimpath -buildvcs=false -ldflags='-s -w' -o "$2" ./cmd/nelvi-native-egress
