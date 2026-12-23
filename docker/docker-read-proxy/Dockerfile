# syntax=docker/dockerfile:1.7
FROM golang:1.27.4-bookworm AS build
RUN --mount=type=secret,id=nelvi_build_authorization,required=true sh -ec 'test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32 || { echo "Nelvi: use install.sh or update.sh for builds" >&2; exit 1; }'
WORKDIR /src/backend
COPY src/backend/go.mod ./
COPY src/backend ./
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/nelvi-docker-read-proxy ./cmd/nelvi-docker-read-proxy
FROM scratch
ARG NELVI_VERSION=dev
LABEL org.opencontainers.image.version="$NELVI_VERSION" org.nelvi.version="$NELVI_VERSION"
COPY --from=build /out/nelvi-docker-read-proxy /nelvi-docker-read-proxy
ENV NELVI_DOCKER_PROXY_ADDR=:2375 NELVI_DOCKER_SOCKET=/var/run/docker.sock
EXPOSE 2375
ENTRYPOINT ["/nelvi-docker-read-proxy"]
