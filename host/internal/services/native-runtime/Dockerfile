# single Nelvi Native Runtime system container.
FROM golang:1.27.4-alpine AS manager-build
WORKDIR /build
RUN printf 'module nelvi.host\n\ngo 1.27.4\n' > go.mod
COPY manager/ internal/services/native-runtime/manager/
COPY sandbox/ internal/services/native-runtime/sandbox/
COPY common/ internal/services/native-runtime/common/
COPY nga/ internal/services/native-runtime/nga/
COPY ngs/ internal/services/native-runtime/ngs/
COPY nms/ internal/services/native-runtime/nms/
COPY nwc/ internal/services/native-runtime/nwc/
COPY bindinggen/ internal/services/native-runtime/bindinggen/
COPY nwc-runtime/ internal/services/native-runtime/nwc-runtime/
COPY graphics/build-nwc.sh /build/build-nwc.sh
RUN CGO_ENABLED=0 go build ./internal/services/native-runtime/nga ./internal/services/native-runtime/ngs ./internal/services/native-runtime/nms ./internal/services/native-runtime/nwc
RUN CGO_ENABLED=0 go build -trimpath -o /out/nelvi-native-manager ./internal/services/native-runtime/manager
FROM alpine:3.22 AS nwc-codecs
WORKDIR /build
RUN apk add --no-cache gcc musl-dev bash pkgconf make g++ binutils linux-headers nasm perl diffutils xz wget ca-certificates
COPY graphics/build-codecs.sh /build/build-codecs.sh
RUN sh /build/build-codecs.sh
FROM nwc-codecs AS nwc-build
RUN apk add --no-cache libxkbcommon-dev xkeyboard-config gtk+3.0-dev
COPY --from=manager-build /usr/local/go /usr/local/go
COPY --from=manager-build /build /build
ENV PATH="/usr/local/go/bin:${PATH}" GOTOOLCHAIN=local
WORKDIR /build
RUN sh /build/build-nwc.sh
FROM alpine:3.22 AS nwc-smoke
RUN apk add --no-cache libxkbcommon xkeyboard-config util-linux
COPY --from=nwc-build /out/nelvi-nwc /out/nelvi-nwc
RUN mkdir -m 0700 /tmp/nelvi-wayland && chown 65532:65532 /tmp/nelvi-wayland \
    && chmod 0555 /out/nelvi-nwc && setpriv --reuid=65532 --regid=65532 --clear-groups --no-new-privs /out/nelvi-nwc --self-test || { echo NWC_TARGET_IMAGE_SELFTEST_FAILED >&2; exit 1; }

FROM golang:1.27.4-alpine AS relay-build
WORKDIR /build
RUN printf 'module nelvi.host\n\ngo 1.27.4\n' > go.mod
COPY relay/ internal/services/native-runtime/relay/
RUN CGO_ENABLED=0 go build -trimpath -o /out/nelvi-native-relay ./internal/services/native-runtime/relay
FROM alpine:3.22 AS apk-worker
RUN mkdir -p /install/input /install/rootfs /proc /dev /tmp

FROM alpine:3.22 AS runtime-common
RUN apk add --no-cache bash util-linux coreutils ca-certificates iproute2 nftables e2fsprogs
RUN printf 'nameserver 127.0.0.1\noptions timeout:2 attempts:2\n' > /opt/nelvi-resolv.conf && chmod 0444 /opt/nelvi-resolv.conf
ARG NELVI_P2_SOURCE
LABEL org.nelvi.component="native-runtime-system" \
      org.nelvi.native.runtime-contract="nelvi.native-runtime/v2" \
      org.nelvi.native.p2-source="$NELVI_P2_SOURCE" \
      org.nelvi.native.execution-engine="nelvi-direct-v1"
COPY --from=apk-worker / /opt/nelvi-apk-worker/
COPY graphics/start.sh graphics/sway.conf graphics/wayvnc.conf /opt/nelvi-graphics/
RUN chmod 0444 /opt/nelvi-graphics/start.sh /opt/nelvi-graphics/sway.conf /opt/nelvi-graphics/wayvnc.conf \
    && chmod 0555 /opt/nelvi-graphics && chmod 0755 /opt
COPY entrypoint.sh /usr/local/bin/nelvi-native-system-start
COPY --from=nwc-codecs /out/codec-licenses/ /usr/share/licenses/nelvi-native-codecs/
HEALTHCHECK --interval=2s --timeout=2s --start-period=10s --retries=3 CMD test -f /run/nelvi-native-ready
ENTRYPOINT ["/bin/bash", "/usr/local/bin/nelvi-native-system-start"]


# Managed system containers bind the verified active release at startup.
# Keep regular files at the existing sandbox mount and identity paths.
FROM runtime-common AS release-runtime
LABEL org.nelvi.artifact-reference="v1"
RUN touch /opt/nelvi-release-artifacts /usr/local/bin/nelvi-native-manager /usr/local/bin/nelvi-native-relay /usr/local/bin/nelvi-nwc \
    && chmod 0444 /opt/nelvi-release-artifacts && chmod 0555 /usr/local/bin/nelvi-native-manager /usr/local/bin/nelvi-native-relay /usr/local/bin/nelvi-nwc \
    && test ! -e /usr/bin/runc

# Native Lab and explicit standalone preparation share the same build stages.
FROM runtime-common AS candidate
COPY --from=relay-build /out/nelvi-native-relay /usr/local/bin/nelvi-native-relay
RUN chmod 0555 /usr/local/bin/nelvi-native-relay
COPY --from=manager-build /out/nelvi-native-manager /usr/local/bin/nelvi-native-manager
COPY --from=nwc-smoke /out/nelvi-nwc /usr/local/bin/nelvi-nwc
RUN chmod 0555 /usr/local/bin/nelvi-nwc
RUN test ! -e /usr/bin/runc
