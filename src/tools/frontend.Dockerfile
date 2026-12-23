# syntax=docker/dockerfile:1.7
FROM node:24-bookworm-slim AS build
RUN --mount=type=secret,id=nelvi_build_authorization,required=true sh -ec 'test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32 || { echo "Nelvi: use install.sh or update.sh for builds" >&2; exit 1; }'
WORKDIR /src
COPY src/package.json src/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY src/angular.json src/tsconfig*.json ./
COPY src/release-contract.json src/release-implementations.json ./
COPY src/VERSION ./VERSION
COPY src/ngsw-config.json ./ngsw-config.json
COPY src/frontend/src ./frontend/src
COPY src/frontend/public ./frontend/public
# Managed system-app sources are required by check:managed-apps before Angular compilation.
COPY src/apps ./apps
COPY src/distributions ./distributions
COPY src/tools ./tools
# Keep an exact copy of this Dockerfile inside the build stage for contract verification.
COPY docker/frontend/Dockerfile ./tools/frontend.Dockerfile
ARG NELVI_SERVER_URL=http://localhost:8080
ARG NELVI_DISTRIBUTION=nelvi
ARG NELVI_BUILD_MODE=MAIN
ARG NELVI_IMPLEMENTATION
ARG NELVI_VERSION
RUN test -z "$NELVI_VERSION" -o "$NELVI_VERSION" = "$(cat VERSION)" && node tools/generate-client-build-config.mjs --server-url "$NELVI_SERVER_URL" --distribution "$NELVI_DISTRIBUTION" && NELVI_IMPLEMENTATION="$NELVI_IMPLEMENTATION" NELVI_BUILD_MODE="$NELVI_BUILD_MODE" npm run build:frontend
FROM nginx:1.27-alpine
ARG NELVI_VERSION=dev
ARG NELVI_BUILD_MODE=MAIN
ARG NELVI_IMPLEMENTATION
LABEL org.opencontainers.image.version="$NELVI_VERSION" org.nelvi.version="$NELVI_VERSION" org.nelvi.build-mode="$NELVI_BUILD_MODE" org.nelvi.implementation="$NELVI_IMPLEMENTATION"
ARG NELVI_SERVER_URL=http://localhost:8080
LABEL org.nelvi.server-url="$NELVI_SERVER_URL"
# Official nginx entrypoint performs envsubst on templates at runtime.
# Distinct Surface vhost must never inherit the default Workspace SPA routes.
RUN rm -f /etc/nginx/conf.d/default.conf
COPY docker/frontend/nginx.conf /etc/nginx/templates/default.conf.template
COPY docker/frontend/security-headers.conf /etc/nginx/nelvi/
COPY docker/frontend/nexa-location.conf /etc/nginx/nelvi/nexa-location.conf
COPY --from=build /src/dist/ /usr/share/nginx/html/
EXPOSE 8080 8081
