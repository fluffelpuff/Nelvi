# syntax=docker/dockerfile:1.7
# The controller is trusted infrastructure: its Docker socket grants host-level container-management power.
# Key-only stage: the official multi-platform Alpine 3.22.0 release index.
# No live repository key download, mutable tag or application input is trusted.
FROM alpine:3.22.0@sha256:8a1f59ffb675680d47db6337b49d22281a139e9d709335b492be023728e11715 AS apk-trust
RUN --mount=type=secret,id=nelvi_build_authorization,required=true set -eu; test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32; mkdir -p /trust; apk --print-arch > /trust/architecture; \
    case "$(cat /trust/architecture)" in x86_64|aarch64) ;; *) exit 1 ;; esac; \
    cp -L /etc/apk/keys/*.rsa.pub /trust/; chmod 0644 /trust/*
FROM golang:1.27.4-bookworm AS build
RUN --mount=type=secret,id=nelvi_build_authorization,required=true sh -ec 'test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32 || { echo "Nelvi: use install.sh or update.sh for builds" >&2; exit 1; }'
# The controller and its trust verification are intentionally CGO-free.
# The release trust bundle remains provisioned by the pinned Alpine stage.
WORKDIR /src/backend
COPY src/backend/go.mod ./go.mod
COPY src/backend/ ./
COPY --from=apk-trust /trust/ ./internal/servicecontroller/native_apk_trust/
RUN CGO_ENABLED=0 NELVI_VERIFY_EMBEDDED_APK_TRUST=1 go test -run "^TestNativeV2ReleaseTrustBundle$" ./internal/servicecontroller
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/nelvi-service-controller ./cmd/nelvi-service-controller

FROM docker:28-cli
ARG NELVI_VERSION=dev
LABEL org.opencontainers.image.version="$NELVI_VERSION" org.nelvi.version="$NELVI_VERSION" org.nelvi.component="service-controller"
COPY --from=build /out/nelvi-service-controller /usr/local/bin/nelvi-service-controller
ENV NELVI_VERSION=${NELVI_VERSION}
ENV NELVI_SERVICE_CONTROLLER_ADDR=:8091 NELVI_SERVICE_CONTROLLER_DOCKER_BINARY=docker NELVI_SERVICE_CONTROLLER_DOCKER_HOST=unix:///var/run/docker.sock NELVI_SERVICE_CONTROLLER_TEMP_DIR=/tmp/nelvi-service-controller DOCKER_CONFIG=/tmp/nelvi-service-controller/docker-config
USER root
ENTRYPOINT ["/usr/local/bin/nelvi-service-controller"]
