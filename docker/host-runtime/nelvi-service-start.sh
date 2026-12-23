#!/bin/bash
set -euo pipefail
role=${1:?service role required}
shift
case "$role" in
  nelvi-file-service) exe=nelvi-core; url=http://127.0.0.1:8081/health/ready;;
  nelvi-compose) exe=nelvi-compose; url=http://127.0.0.1:4300/_nelvi/compose/readyz;;
  nelvi-metrics-agent) exe=nelvi-metrics-agent; url=http://127.0.0.1:8090/healthz;;
  nelvi-docker-read-proxy) exe=nelvi-docker-read-proxy; url=http://127.0.0.1:2375/version;;
  *) exit 1;;
esac
IFS= read -r active < /nelvi/instance/runtime/active-release
[[ "$active" =~ ^[0-9]{2}\.(0[1-9]|1[0-2])\.[0-9]{1,3}\.[0-9]{6}[1-9][0-9]*(-dev)?$ ]]
root=/nelvi/releases/$active
binary=$root/bin/$exe
[[ -f "$binary" && -x "$binary" && ! -L "$binary" ]]
if [[ ${1:-} == healthcheck ]]; then
  [[ $# -le 3 && ${2:-$active} == "$active" ]]
  [[ $(readlink /proc/1/exe) == "$binary" ]]
  if [[ -n ${3:-} ]]; then
    [[ $(sha256sum /proc/1/exe | cut -d' ' -f1) == "$3" ]]
  fi
  wget -q --tries=1 -T 3 -O /dev/null "$url"
  exit
fi
[[ $# == 0 ]]
if [[ "$role" == nelvi-compose ]]; then
  [[ -f "$root/compose-frontend/index.html" ]]
  export NELVI_COMPOSE_PUBLIC_DIR=$root/compose-frontend
fi
if [[ "$role" == nelvi-file-service ]]; then
  export NELVI_HEALTHCHECK_URL=$url
fi
exec "$binary"
