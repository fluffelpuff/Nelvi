#!/bin/sh
# CI probes only. Never invoke the outer daemon for a Nelvi runtime command.
set -eu
: "${NELVI_CI_OUTER_DOCKER:?CI outer Docker executable required}"
: "${NELVI_CI_OUTER_ID:?CI owned outer container ID required}"
: "${NELVI_CI_INNER_ID:?CI verified inner daemon ID required}"
[ "$("$NELVI_CI_OUTER_DOCKER" inspect --format '{{.Id}}' nelvi-dind-integration)" = "$NELVI_CI_OUTER_ID" ]
[ "$("$NELVI_CI_OUTER_DOCKER" inspect --format '{{index .Config.Labels "org.nelvi.instance"}}' "$NELVI_CI_OUTER_ID")" = integration ]
[ "$("$NELVI_CI_OUTER_DOCKER" inspect --format '{{index .Config.Labels "org.nelvi.managed"}}' "$NELVI_CI_OUTER_ID")" = true ]
[ "$("$NELVI_CI_OUTER_DOCKER" exec "$NELVI_CI_OUTER_ID" docker info --format '{{.ID}}')" = "$NELVI_CI_INNER_ID" ]
case "${1:-}" in
  compose)
    shift
    exec "$NELVI_CI_OUTER_DOCKER" exec -i -w /opt/nelvi/source "$NELVI_CI_OUTER_ID" docker compose \
      --env-file /opt/nelvi/host/instances/integration/config/deployment.env \
      --env-file /opt/nelvi/host/instances/integration/runtime/runtime-host.env \
      -f /opt/nelvi/source/compose.yml -f /opt/nelvi/source/compose.host-runtime.yml "$@" ;;
  stats)
    exec "$NELVI_CI_OUTER_DOCKER" exec -i "$NELVI_CI_OUTER_ID" docker "$@" ;;
  *) printf 'Unsupported integration probe command\n' >&2; exit 2 ;;
esac
