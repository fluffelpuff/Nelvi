#!/usr/bin/env bash
# Disposable persistence regression using the canonical managed instance.
# No direct service stack on the host daemon. Never adopt existing resources.
set -euo pipefail
umask 077
ROOT=$(cd -- "$(dirname -- "$0")/../.." && pwd)
cd "$ROOT"
for tool in docker jq openssl node; do command -v "$tool" >/dev/null || { echo "BLOCKED: missing $tool" >&2; exit 77; }; done
outer_daemon=$(docker info --format '{{.ID}}')
[[ -n $outer_daemon ]] || exit 1
suffix=$(openssl rand -hex 8)
instance="ci-persistence-$suffix"
outer="nelvi-dind-$instance"
port=${NELVI_INTEGRATION_PORT:-18080}
[[ $port =~ ^[0-9]{4,5}$ ]] && (( 10#$port >= 1024 && 10#$port <= 65535 )) || exit 2
scratch=$(mktemp -d)
export NELVI_HOME="$scratch/home"
export NELVI_INTEGRATION_URL="http://127.0.0.1:$port"
export NELVI_INTEGRATION_ORIGIN="http://localhost:$port"
export NELVI_INTEGRATION_DISPOSABLE=YES
export NELVI_INTEGRATION_ADMIN_USER="ciadmin$suffix"
export NELVI_INTEGRATION_ADMIN_PASSWORD="A1!$(openssl rand -hex 32)"
export NELVI_INTEGRATION_CHILD_PASSWORD="B2!$(openssl rand -hex 32)"
export NELVI_INTEGRATION_STATE_FILE="$scratch/persistence-state.json"
# On failed install/test preserve the isolated evidence; do not guess ownership.
# The host manager writes build failures only to its private log; show the end of it in the CI log.
show_build_logs() {
  local log
  for log in "$NELVI_HOME"/management/logs/*.log; do
    [[ -f $log ]] || continue
    echo "::group::${log##*/} (last 200 lines)" >&2
    tail -n 200 "$log" >&2
    echo "::endgroup::" >&2
  done
}
trap 'status=$?; if (( status != 0 )); then show_build_logs; echo "Integration failed; isolated evidence retained: $scratch ($outer)" >&2; fi' EXIT
[[ -z $(docker ps -aq --filter "name=^/$outer$") ]]
for part in engine-data installation-data; do
  [[ -z $(docker volume ls -q --filter "name=^$outer-$part$") ]]
done
./nelvi.sh install --instance "$instance" --organization "Nelvi Integration" --origin "$NELVI_INTEGRATION_ORIGIN" --confirm --plain --json > "$scratch/install.json"
./nelvi.sh runtime audit --instance "$instance" --json > "$scratch/owner.json"
outer_id=$(docker inspect --format '{{.Id}}' "$outer")
[[ $outer_id =~ ^[0-9a-f]{64}$ ]]
inner_id=$(jq -er '.daemonId' "$scratch/owner.json")
[[ $inner_id != "$outer_daemon" ]]
verify_owner() {
  [[ $(docker info --format '{{.ID}}') == "$outer_daemon" ]]
  [[ $(docker inspect --format '{{.Id}}' "$outer") == "$outer_id" ]]
  [[ $(docker inspect --format '{{index .Config.Labels "org.nelvi.instance"}}' "$outer_id") == "$instance" ]]
  [[ $(docker inspect --format '{{index .Config.Labels "org.nelvi.managed"}}' "$outer_id") == true ]]
  [[ $(docker exec "$outer_id" docker info --format '{{.ID}}') == "$inner_id" ]]
  ./nelvi.sh runtime audit --instance "$instance" --json > "$scratch/owner.json"
  [[ $(jq -er '.daemonId' "$scratch/owner.json") == "$inner_id" ]]
}
verify_owner
./nelvi.sh upgrades container-snapshot --instance "$instance" --json > "$scratch/before.json"
service_id() { jq -er --arg service "$1" '[.containers[] | select(.service==$service) | .id] | if length==1 then .[0] else error("ambiguous service") end' "$scratch/before.json"; }
core=$(service_id nelvi-core); files=$(service_id nelvi-file-service)
pg=$(service_id postgres); redis=$(service_id redis)
docker exec "$outer_id" docker exec "$pg" psql -U nelvi -d nelvi -tAc 'SELECT 1'
docker exec "$outer_id" docker exec "$redis" redis-cli PING
# Read only the exact, manager-generated setup token; never source the env file.
config="$NELVI_HOME/instances/$instance/config/deployment.env"
export NELVI_INTEGRATION_SETUP_TOKEN=$(sed -n 's/^NELVI_WORKSPACE_SETUP_TOKEN=//p' "$config")
[[ ${#NELVI_INTEGRATION_SETUP_TOKEN} -ge 32 ]]
wait_gateway() {
  for attempt in {1..10}; do
    if node src/tools/check-production-integration.mjs; then return 0; fi
    sleep 2
  done
  return 1
}
wait_gateway
node src/tools/check-production-authenticated.mjs seed
unset NELVI_INTEGRATION_SETUP_TOKEN
verify_owner
# Restart the exact audited inner service IDs, not the outer daemon or volumes.
docker exec "$outer_id" docker restart -t 15 "$core" "$files"
wait_gateway
verify_owner
./nelvi.sh upgrades container-snapshot --instance "$instance" --json > "$scratch/after.json"
# Identity and mounts must survive this restart (including database volumes).
jq -S '[.containers[] | {id,service,mounts}] | sort_by(.service)' "$scratch/before.json" > "$scratch/before-mounts.json"
jq -S '[.containers[] | {id,service,mounts}] | sort_by(.service)' "$scratch/after.json" > "$scratch/after-mounts.json"
cmp "$scratch/before-mounts.json" "$scratch/after-mounts.json"
node src/tools/check-production-authenticated.mjs verify
verify_owner
for part in engine-data installation-data; do
  [[ $(docker volume inspect --format '{{index .Labels "org.nelvi.instance"}}' "$outer-$part") == "$instance" ]]
done
docker rm -f "$outer_id"
for part in engine-data installation-data; do docker volume rm "$outer-$part"; done
rm -rf -- "$scratch"
trap - EXIT
printf '%s\n' 'Managed instance persistence integration passed'
