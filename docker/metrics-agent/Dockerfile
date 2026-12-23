# syntax=docker/dockerfile:1.7
FROM golang:1.27.4-bookworm AS build
RUN --mount=type=secret,id=nelvi_build_authorization,required=true sh -ec 'test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32 || { echo "Nelvi: use install.sh or update.sh for builds" >&2; exit 1; }'
WORKDIR /src/backend
COPY src/backend/go.mod ./
COPY src/backend ./
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/nelvi-metrics-agent ./cmd/nelvi-metrics-agent

FROM debian:bookworm-slim
ARG NELVI_VERSION=dev
LABEL org.opencontainers.image.version="$NELVI_VERSION" org.nelvi.version="$NELVI_VERSION"
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/nelvi-metrics-agent /app/nelvi-metrics-agent
ENV NELVI_METRICS_AGENT_ADDR=:8090
EXPOSE 8090
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 CMD ["/app/nelvi-metrics-agent","healthcheck"]
ENTRYPOINT ["/app/nelvi-metrics-agent"]
