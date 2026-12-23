#!/usr/bin/env bash
set -euo pipefail
if [[ $# != 1 ]]; then echo 'Usage: test-native-execution.sh INSTANCE' >&2; exit 2; fi
cd "$(dirname "$0")/.."
NELVI_NATIVE_TEST_INSTANCE="$1" go test ./internal/update -run '^TestNativeExecutionPlatform$' -count=1 -v -timeout=95m
