#!/usr/bin/env bash
# P13 regression acceptance for a fresh canonical native.image.install job on
# a disposable registered test instance. No alternate OCI execution path.
set -euo pipefail

# Require a complete BEGIN -> independently verified CREATED -> PASS chain
# for one attempt and spec identity per phase, in production order. A stale
# PASS, a different attempt, or a skipped create gate never proves execution.
verify_events() {
  awk -v resolve="$1" -v install="$2" '
    BEGIN { phase[1]="resolve"; phase[2]="verify"; phase[3]="initdb"; phase[4]="solve"; phase[5]="install"; nextphase=1 }
    {
      for (i=1; i<=NF-4; i++) {
        if ($i !~ /^P4_WORKER_DIRECT_(BEGIN|CREATED|PASS|FAILED)$/ || i+4!=NF) continue
        s=$(i+1); p=$(i+2); a=$(i+3); h=$(i+4)
        if (nextphase>5 || s!="session=" (nextphase==1 ? resolve : install) || p!="phase=" phase[nextphase]) continue
        if (a!~/^attempt=[a-f0-9]+$/ || length(a)!=24 || h!~/^spec=[a-f0-9]+$/ || length(h)!=69) continue
        key=s " " p " " a " " h
        if ($i=="P4_WORKER_DIRECT_BEGIN" && !(key in state)) state[key]=1
        else if ($i=="P4_WORKER_DIRECT_CREATED" && state[key]==1) state[key]=2
        else if ($i=="P4_WORKER_DIRECT_PASS" && state[key]==2) { print "PASS production native worker " phase[nextphase] " (" key ")"; nextphase++ }
        else if ($i=="P4_WORKER_DIRECT_FAILED") state[key]=-1
      }
    }
    END { if (nextphase!=6) { print "FAIL production native worker " phase[nextphase] ": missing verified attempt chain" > "/dev/stderr"; exit 1 } }
  '
}
if [[ ${1:-} == --self-test && $# == 1 ]]; then
  r=session-aaaaaaaaaaaaaaaaaaaaaaaa; i=session-bbbbbbbbbbbbbbbbbbbbbbbb
  h=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  events() { for p in resolve verify initdb solve install; do
    s=$i; [[ $p != resolve ]] || s=$r
    for k in BEGIN CREATED PASS; do printf 'P4_WORKER_DIRECT_%s session=%s phase=%s attempt=0123456789abcdef spec=%s\n' "$k" "$s" "$p" "$h"; done
  done; }
  verify_events "$r" "$i" < <(events)
  if events | grep -v DIRECT_CREATED | verify_events "$r" "$i" >/dev/null 2>&1; then exit 1; fi
  if events | grep -v "phase=initdb" | verify_events "$r" "$i" >/dev/null 2>&1; then exit 1; fi
  if events | sed '/DIRECT_CREATED/s/attempt=0123456789abcdef/attempt=1123456789abcdef/' | verify_events "$r" "$i" >/dev/null 2>&1; then exit 1; fi
  if events | sed '/DIRECT_PASS/s/spec=0/spec=1/' | verify_events "$r" "$i" >/dev/null 2>&1; then exit 1; fi
  echo 'PASS evidence parser self-test (not a platform test)'; exit 0
fi
if [[ $# != 3 || ! $1 =~ ^[a-zA-Z0-9][a-zA-Z0-9_-]*$ || ! $2 =~ ^job-[a-f0-9]{32}$ || ! $3 =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]]; then
  echo 'Usage: test-native-apk-worker.sh INSTANCE JOB_ID UTC_SINCE (YYYY-MM-DDTHH:MM:SSZ)' >&2; exit 2
fi
instance=$1; job=$2; since=$3
root=$(cd "$(dirname "$0")/../.." && pwd)
version=$(cat "$root/VERSION")
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 1
outer=$(docker ps --no-trunc -q --filter "label=org.nelvi.instance=$instance" --filter label=org.nelvi.dind=true --filter label=org.nelvi.managed=true)
[[ $outer =~ ^[a-f0-9]{64}$ ]] || { echo 'Missing/ambiguous owned Outer Docker instance' >&2; exit 1; }
[[ $(docker inspect --format '{{.Name}}' "$outer") == "/nelvi-dind-$instance" ]] || exit 1
inner() { docker exec "$outer" docker "$@"; }
runtime=$(inner ps --no-trunc -q --filter "label=org.nelvi.instance=$instance" --filter label=org.nelvi.component=native-runtime-system --filter label=org.nelvi.managed=true --filter label=org.nelvi.native.runtime-contract=nelvi.native-runtime/v2)
[[ $runtime =~ ^[a-f0-9]{64}$ ]] || { echo 'Missing/ambiguous owned Native Runtime' >&2; exit 1; }
[[ $(inner inspect --format '{{.Name}}' "$runtime") == "/nelvi-native-runtime-v2-$instance" ]] || exit 1
[[ $(inner inspect --format '{{.State.Health.Status}} {{.HostConfig.Privileged}} {{.HostConfig.ReadonlyRootfs}}' "$runtime") == 'healthy false true' ]] || exit 1
image=$(inner inspect --format '{{.Image}}' "$runtime")
[[ $(inner image inspect --format '{{index .Config.Labels "org.nelvi.version"}}' "$image") == "$version" ]] || { echo 'Runtime image is not the selected release' >&2; exit 1; }
# Canonical source and policy validation against the exact running container.
# Store the inspect JSON only in an owner-private ephemeral host file.
umask 077
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
{
  printf '{"Instance":"%s","Container":"%s","Version":"%s","Runtime":' "$instance" "$runtime" "$version"
  inner inspect "$runtime"
  printf ',"Image":'
  inner image inspect "$image"
  printf '}\n'
} > "$tmp/profile.json"
(cd "$root/host" && NELVI_APK_OCI_PROFILE_EVIDENCE="$tmp/profile.json" go test ./internal/services -run '^TestNativeAPKWorkerProductionProfile$' -count=1 -v)
[[ $(inner image inspect --format '{{index .Config.Labels "org.nelvi.native.execution-engine"}}' "$image") == nelvi-direct-v1 ]] || exit 1
# Match the canonical providerInstallRequest session derivation, including NUL.
if command -v sha256sum >/dev/null 2>&1; then hashcmd=(sha256sum); else hashcmd=(shasum -a 256); fi
session_id() { local hash; hash=$(printf 'nelvi.native-runtime/v2:%s-job\000%s' "$1" "$job" | "${hashcmd[@]}"); hash=${hash%% *}; printf 'session-%s' "${hash:0:24}"; }
resolve=$(session_id resolve); install=$(session_id install)
inner logs --since "$since" "$runtime" 2>&1 | verify_events "$resolve" "$install"
# Check the actual resources, not just historical pass markers.
inner exec "$runtime" sh -ec 'for id do test ! -e "/sys/fs/cgroup/nelvi-native-apps/$id"; done' sh "$resolve" "$install"
[[ $(inner inspect --format '{{.Id}} {{.Image}} {{.State.Health.Status}}' "$runtime") == "$runtime $image healthy" ]] || exit 1
inner info --format 'P13_PLATFORM architecture={{.Architecture}} kernel={{.KernelVersion}} engine={{.ServerVersion}}'
echo "P13_APK_WORKER_PASS release=$version image=$image job=$job"
