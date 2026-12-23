# syntax=docker/dockerfile:1.7
FROM golang:1.27.4-bookworm AS build
RUN --mount=type=secret,id=nelvi_build_authorization,required=true sh -ec 'test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32 || { echo "Nelvi: use install.sh or update.sh for builds" >&2; exit 1; }'
WORKDIR /src/backend
COPY src/backend/go.mod ./
COPY src/backend ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/nelvi-runtime-smoke ./cmd/nelvi-runtime-smoke

FROM alpine:3.22
RUN addgroup -S nelvi && adduser -S -G nelvi nelvi
COPY --from=build /out/nelvi-runtime-smoke /app/nelvi-runtime-smoke
USER nelvi
EXPOSE 8090
ENTRYPOINT ["/app/nelvi-runtime-smoke"]
