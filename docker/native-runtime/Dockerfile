# syntax=docker/dockerfile:1.7
# Generic native runtime base. No end-user application is installed.
FROM golang:1.27.4-bookworm AS build
RUN --mount=type=secret,id=nelvi_build_authorization,required=true sh -ec 'test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32 || exit 1'
WORKDIR /src/backend
COPY src/backend/go.mod ./
COPY src/backend/ ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/nelvi-native-display ./cmd/nelvi-native-display
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/nelvi-native-rfb ./cmd/nelvi-native-rfb
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/nelvi-native-egress ./cmd/nelvi-native-egress

FROM debian:trixie-slim
ARG NELVI_VERSION=dev
LABEL org.nelvi.component="native-runtime-base" \
      org.nelvi.native.runtime-contract="nelvi.native-runtime/v1" \
      org.nelvi.version="$NELVI_VERSION" \
      org.opencontainers.image.version="$NELVI_VERSION"
RUN apt-get update && apt-get install -y --no-install-recommends bash sway wayvnc dbus-daemon fonts-dejavu-core ca-certificates && rm -rf /var/lib/apt/lists/* && groupadd -g 65532 nelvi && useradd -u 65532 -g 65532 -M -d /home/nelvi nelvi && install -d -m 0700 -o 65532 -g 65532 /home/nelvi
COPY --from=build /out/nelvi-native-display /usr/local/bin/nelvi-native-display
COPY --from=build /out/nelvi-native-rfb /usr/local/bin/nelvi-native-rfb
COPY --from=build /out/nelvi-native-egress /usr/local/bin/nelvi-native-egress
COPY docker/native-runtime/sway.conf /etc/nelvi/sway.conf
COPY docker/native-runtime/start.sh /usr/local/bin/nelvi-native-start
COPY docker/native-runtime/wayvnc.conf /etc/nelvi/wayvnc.conf
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/nelvi-native-start"]
