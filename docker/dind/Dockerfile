# The outer engine is only the carrier. Its own Linux namespace is the
# managed boundary for the single DinD runtime.
FROM docker:28-dind
ARG NELVI_VERSION=dev
ARG TARGETARCH
LABEL org.nelvi.component="dind-engine" org.nelvi.version="${NELVI_VERSION}" org.nelvi.egress.contract="dind-v1" org.nelvi.egress.transport="unmetered-v1" org.nelvi.egress.recovery="generation-v1"
RUN apk add --no-cache docker-cli-compose bash iproute2 nftables util-linux util-linux-misc coreutils
COPY bin/nelvi-native-egress.sha256 bin/nelvi-native-egress-linux-* /tmp/nelvi-egress/
RUN cd /tmp/nelvi-egress && sha256sum -c nelvi-native-egress.sha256 \
    && case "$TARGETARCH" in amd64|arm64) ;; *) exit 1 ;; esac \
    && install -d -m 0700 /usr/local/lib/nelvi-native-egress \
    && install -m 0755 "nelvi-native-egress-linux-$TARGETARCH" /usr/local/lib/nelvi-native-egress/agent \
    && install -d -m 0750 -o 0 -g 65532 /run/nelvi-native-egress \
    && rm -rf /tmp/nelvi-egress
COPY host/tools/native-host-egress-dev.sh /usr/local/lib/nelvi-native-egress/supervise
COPY docker/dind/egress-entrypoint.sh /usr/local/bin/nelvi-dind-entrypoint.sh
RUN chmod 0755 /usr/local/lib/nelvi-native-egress/supervise /usr/local/bin/nelvi-dind-entrypoint.sh
ENTRYPOINT ["/usr/local/bin/nelvi-dind-entrypoint.sh"]
CMD ["dockerd", "--host=unix:///var/run/docker.sock"]
