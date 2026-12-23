#!/bin/bash
# Exercise the actual supervisor functions without starting a GUI or modifying
# the runtime's fixed paths, environment or application security boundary.
set -euo pipefail
source_file=$(cd -- "$(dirname -- "$0")/.." && pwd)/start.sh
run_case() {
  local mode=$1 expected_component=$2 expected_status=$3 actual status
  if actual=$(bash -c '
    set -euo pipefail
    source <(sed -n '\''/^pids=()/,/^sway -c/{ /^sway -c/!p; }'\'' "$1")
    sleep 10 & track_child sway "$!"
    if [[ $2 == startup ]]; then
      (exit 2) & track_child egress-listener "$!"
      sleep .1
      require_children_alive
    else
      (sleep .1; exit 11) & track_child application "$!"
      supervise_children
    fi
  ' bash "$source_file" "$mode" 2>&1); then status=0; else status=$?; fi
  [[ $status == "$expected_status" && $actual == *"NELVI_NATIVE_CHILD_EXIT component=$expected_component status=$expected_status"* ]] || {
    printf 'Unexpected child-exit result (%s): %s\n' "$status" "$actual" >&2
    exit 1
  }
}
run_case startup egress-listener 2
run_case running application 11
printf 'OK native runtime supervision: startup and running child exit attribution\n'
