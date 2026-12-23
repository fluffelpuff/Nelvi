# syntax=docker/dockerfile:1.7
# Temporary host-release compiler only. Never runs a Nelvi service.
# The host manager prepends the canonical Native Runtime build stages.
# Match the canonical Core toolchain while keeping the existing frontend
# and distribution build commands in nelvi-source-provision.mjs.
FROM alpine:3.22.0@sha256:8a1f59ffb675680d47db6337b49d22281a139e9d709335b492be023728e11715 AS apk-trust
RUN --mount=type=secret,id=nelvi_build_authorization,required=true set -eu; test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32; mkdir -p /trust; apk --print-arch > /trust/architecture; \
    case "$(cat /trust/architecture)" in x86_64|aarch64) ;; *) exit 1 ;; esac; \
    cp -L /etc/apk/keys/*.rsa.pub /trust/; chmod 0644 /trust/*
FROM golang:1.27.4-bookworm AS golang-toolchain
FROM node:24-bookworm-slim
COPY --from=golang-toolchain /usr/local/go /usr/local/go
COPY --from=apk-trust /trust/ /nelvi-apk-trust/
ENV PATH="/usr/local/go/bin:${PATH}"
RUN --mount=type=secret,id=nelvi_build_authorization,required=true \
    sh -ec 'test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32 || exit 1'
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates build-essential libpq-dev libcurl4-openssl-dev \
    libhiredis-dev pkg-config \
    && rm -rf /var/lib/apt/lists/*
COPY --from=manager-build /out/nelvi-native-manager /nelvi-native-artifacts/nelvi-native-manager
COPY --from=relay-build /out/nelvi-native-relay /nelvi-native-artifacts/nelvi-native-relay
COPY --from=nwc-smoke /out/nelvi-nwc /nelvi-native-artifacts/nelvi-nwc
WORKDIR /work
