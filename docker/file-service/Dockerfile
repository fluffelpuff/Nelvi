# syntax=docker/dockerfile:1.7
FROM golang:1.27.4-bookworm AS build
RUN --mount=type=secret,id=nelvi_build_authorization,required=true sh -ec 'test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32 || { echo "Nelvi: use install.sh or update.sh for builds" >&2; exit 1; }'
RUN apt-get update && apt-get install -y --no-install-recommends libpq-dev libcurl4-openssl-dev libhiredis-dev pkg-config && rm -rf /var/lib/apt/lists/*
ARG NELVI_BUILD_MODE=MAIN
ARG NELVI_IMPLEMENTATION
WORKDIR /src/backend
COPY src/VERSION src/release-contract.json src/release-implementations.json /src/
COPY src/backend/go.mod ./
COPY src/backend ./
COPY src/apps /src/apps
COPY src/sdk/nexa /src/sdk/nexa
COPY src/nexa-release.json /src/nexa-release.json
RUN --mount=type=cache,target=/root/.cache/go-build go run ./cmd/nelvi-nexa-fetch -release /src/nexa-release.json -out /usr/local/bin \
 && CGO_ENABLED=1 go run ./cmd/nelvi-nar repo-apps -root /src -core \
 && tags="$(go run ./cmd/nelvi-build-selection /src "$NELVI_BUILD_MODE")" \
 && { test -z "$NELVI_IMPLEMENTATION" || case ",$tags," in *",nelvi_impl_$NELVI_IMPLEMENTATION,"*) true;; *) false;; esac; } \
 && CGO_ENABLED=1 GOOS=linux go build -tags="$tags" -trimpath -ldflags='-s -w' -o /out/nelvi ./cmd/nelvi

FROM debian:bookworm-slim
ARG NELVI_VERSION=dev
ARG NELVI_BUILD_MODE=MAIN
ARG NELVI_IMPLEMENTATION
ENV NELVI_INSTALLED_VERSION="$NELVI_VERSION"
LABEL org.opencontainers.image.version="$NELVI_VERSION" org.nelvi.version="$NELVI_VERSION" org.nelvi.build-mode="$NELVI_BUILD_MODE" org.nelvi.implementation="$NELVI_IMPLEMENTATION"
ARG NELVI_SERVER_URL=http://localhost:8080
LABEL org.nelvi.server-url="$NELVI_SERVER_URL"
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates libpq5 libcurl4 && rm -rf /var/lib/apt/lists/*
COPY --from=build --chown=65532:65532 /out/nelvi /app/nelvi
USER 65532:65532
ENV NELVI_NODE_KIND=file-service NELVI_ADDR=:8081 NELVI_HEALTHCHECK_URL=http://127.0.0.1:8081/health/ready
EXPOSE 8081
ENTRYPOINT ["/app/nelvi"]
