# syntax=docker/dockerfile:1.7
FROM golang:1.27.4-bookworm AS build
RUN --mount=type=secret,id=nelvi_build_authorization,required=true sh -ec 'test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32 || { echo "Nelvi: use install.sh or update.sh for builds" >&2; exit 1; }'
RUN apt-get update && apt-get install -y --no-install-recommends libpq-dev libcurl4-openssl-dev libhiredis-dev pkg-config && rm -rf /var/lib/apt/lists/*
ARG NELVI_DISTRIBUTION=nelvi
ARG NELVI_BUILD_MODE=MAIN
ARG NELVI_IMPLEMENTATION
ARG NELVI_VERSION
WORKDIR /src/backend
COPY src/VERSION src/release-contract.json src/release-implementations.json /src/
COPY src/backend/go.mod ./
COPY src/backend ./
COPY src/apps /src/apps
COPY src/sdk/nexa /src/sdk/nexa
COPY src/nexa-release.json /src/nexa-release.json
COPY src/distributions /src/distributions
COPY src/examples/nar /src/examples/nar
COPY src/examples/nservice /src/examples/nservice
RUN --mount=type=cache,target=/root/.cache/go-build test -z "$NELVI_VERSION" -o "$NELVI_VERSION" = "$(cat /src/VERSION)" \
 && test -f "/src/distributions/$NELVI_DISTRIBUTION/distribution.json" \
 && go run ./cmd/nelvi-nexa-fetch -release /src/nexa-release.json -out /usr/local/bin \
 && CGO_ENABLED=1 go run ./cmd/nelvi-nar repo-apps -root /src -core -distribution "$NELVI_DISTRIBUTION" \
 && tags="$(go run ./cmd/nelvi-build-selection /src "$NELVI_BUILD_MODE")" \
 && { test -z "$NELVI_IMPLEMENTATION" || case ",$tags," in *",nelvi_impl_$NELVI_IMPLEMENTATION,"*) true;; *) false;; esac; } \
 && CGO_ENABLED=1 GOOS=linux go build -tags="$tags" -trimpath -ldflags='-s -w' -o /out/nelvi ./cmd/nelvi \
 && CGO_ENABLED=1 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/nelvi-nar ./cmd/nelvi-nar \
 && CGO_ENABLED=1 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/nelvi-distribution ./cmd/nelvi-distribution \
 && /out/nelvi-distribution build -source "/src/distributions/$NELVI_DISTRIBUTION" -output /out/distribution
FROM debian:bookworm-slim
ARG NELVI_VERSION=dev
ENV NELVI_INSTALLED_VERSION="$NELVI_VERSION"
ARG NELVI_BUILD_MODE=MAIN
ARG NELVI_IMPLEMENTATION
LABEL org.opencontainers.image.version="$NELVI_VERSION" org.nelvi.version="$NELVI_VERSION" org.nelvi.build-mode="$NELVI_BUILD_MODE" org.nelvi.implementation="$NELVI_IMPLEMENTATION"
ARG NELVI_SERVER_URL=http://localhost:8080
LABEL org.nelvi.server-url="$NELVI_SERVER_URL"
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates libpq5 libcurl4 php-cli && rm -rf /var/lib/apt/lists/* && mkdir -p /app/distribution /data /bundles /tmp/nelvi-addons /tmp/nelvi-services /tmp/nelvi-workers && chown -R 65532:65532 /app /data /bundles /tmp/nelvi-*
COPY --from=build --chown=65532:65532 /out/nelvi /app/nelvi
COPY --from=build --chown=65532:65532 /out/nelvi-nar /app/nelvi-nar
# The Core compiles published Compose pages.
COPY --from=build /usr/local/bin/nexac /usr/local/bin/nexac
COPY --from=build --chown=65532:65532 /out/distribution/ /app/distribution/
USER 65532:65532
ENV NELVI_NODE_KIND=core NELVI_ADDR=:8080 NELVI_DISTRIBUTION_DIR=/app/distribution NELVI_DATA_DIR=/data NELVI_NAR_STORE_DIR=/data/nar-store NELVI_BUNDLE_DIR=/bundles NELVI_ADDON_PHP_BINARY=/usr/bin/php NELVI_SERVICE_PHP_BINARY=/usr/bin/php NELVI_SERVICE_TEMP_DIR=/tmp/nelvi-services NELVI_WORKER_PHP_BINARY=/usr/bin/php NELVI_WORKER_TEMP_DIR=/tmp/nelvi-workers NELVI_HEALTHCHECK_URL=http://127.0.0.1:8080/health/ready
EXPOSE 8080
ENTRYPOINT ["/app/nelvi"]
