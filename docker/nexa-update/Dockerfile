# syntax=docker/dockerfile:1.7
# Temporary toolchain for ./nelvi.sh update-nexa only. Never runs a Nelvi service.
# It runs inside the compiler carrier: npm locks the new Nexa packages, Go installs
# the new compiler from the release file and check:nexa compiles every application.
FROM golang:1.27.4-bookworm AS golang-toolchain
FROM node:24-bookworm-slim
COPY --from=golang-toolchain /usr/local/go /usr/local/go
ENV PATH="/usr/local/go/bin:${PATH}"
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /work
