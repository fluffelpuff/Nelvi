# syntax=docker/dockerfile:1.7
# Development image; not referenced by the active deployment.
FROM golang:1.27.4-alpine AS build
RUN --mount=type=secret,id=nelvi_build_authorization,required=true sh -ec 'test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32 || { echo "Nelvi: use install.sh or update.sh for builds" >&2; exit 1; }'
WORKDIR /src/backend
COPY src/backend/go.mod ./go.mod
COPY src/backend/ ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/nelvi-native-gateway ./cmd/nelvi-native-gateway
FROM alpine:3.22
LABEL org.nelvi.component="native-gateway-system" org.nelvi.native.runtime-contract="nelvi.native-runtime/v2"
COPY --from=build /out/nelvi-native-gateway /usr/local/bin/nelvi-native-gateway
USER 0:0
ENTRYPOINT ["/usr/local/bin/nelvi-native-gateway"]
