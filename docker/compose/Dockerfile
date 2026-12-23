# syntax=docker/dockerfile:1.7
FROM node:24-bookworm-slim AS angular
RUN --mount=type=secret,id=nelvi_build_authorization,required=true sh -ec 'test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32 || { echo "Nelvi: use install.sh or update.sh for builds" >&2; exit 1; }'
WORKDIR /src
COPY src/package.json src/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY src/angular.json src/tsconfig*.json ./
COPY src/compose ./compose
# The Compose host imports the exact Workspace engine sources, not a copy.
COPY src/frontend/src/app ./frontend/src/app
# The same CSP-safe Critical CSS step used by Workspace; no Compose-specific loader.
COPY src/tools/nelvi-secure-critical-css.mjs src/tools/nelvi-deferred-styles.js ./tools/
# Compressed copies of the scripts, delivered as they are (public_server.go).
RUN npm run build:compose

FROM golang:1.27.4-bookworm AS go-build
# The shared Nelvi cluster registry uses pgclient (libpq via CGO).
RUN apt-get update && apt-get install -y --no-install-recommends libpq-dev pkg-config && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY src/backend/go.mod ./
COPY src/backend ./
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=1 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/nelvi-compose ./cmd/nelvi-compose

FROM debian:bookworm-slim
ARG NELVI_VERSION=dev
LABEL org.opencontainers.image.version="$NELVI_VERSION" org.nelvi.version="$NELVI_VERSION"
# Match the glibc and libpq ABI of the build stage; the CGO binary is not musl/static.
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates libpq5 && rm -rf /var/lib/apt/lists/*
COPY --from=go-build --chown=65532:65532 /out/nelvi-compose /usr/local/bin/nelvi-compose
COPY --from=angular --chown=65532:65532 /src/dist-compose/ /srv/nelvi-compose/
ENV NELVI_COMPOSE_PUBLIC_DIR=/srv/nelvi-compose NELVI_COMPOSE_ADDR=:4300
EXPOSE 4300
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/nelvi-compose"]
