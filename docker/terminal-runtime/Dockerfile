# syntax=docker/dockerfile:1.7
# Build the runtime during Nelvi installation/update, never at terminal-open.
# The existing Go build base already provides Bash and its runtime libraries;
# do not pull Debian images or run apt inside a live terminal session.
FROM golang:1.27.4-bookworm AS runtime-build
RUN --mount=type=secret,id=nelvi_build_authorization,required=true sh -ec 'test "$(wc -c </run/secrets/nelvi_build_authorization)" -ge 32 || exit 1'
WORKDIR /src/backend
COPY src/backend/go.mod ./go.mod
COPY src/backend/ ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /runtime/nelvi/nelvi-terminal-agent ./cmd/nelvi-terminal-agent
RUN set -eu; \
    mkdir -p /runtime/bin /runtime/nelvi/bin; \
    cp /bin/bash /runtime/bin/bash; \
    ldd /bin/bash | awk '{for (i=1; i<=NF; i++) if ($i ~ /^\//) {print $i; break}}' | while IFS= read -r lib; do \
      mkdir -p "/runtime$(dirname "$lib")"; \
      cp -L "$lib" "/runtime$lib"; \
    done; \
    ln -s /nelvi/nelvi-terminal-agent /runtime/nelvi/adapter; \
    for cmd in ls pwd cat mkdir rm cp mv whoami apps ps kill org help; do \
      ln -s /nelvi/adapter "/runtime/nelvi/bin/$cmd"; \
    done

FROM scratch
ARG NELVI_VERSION=dev
LABEL org.opencontainers.image.version="$NELVI_VERSION" \
      org.nelvi.version="$NELVI_VERSION" \
      org.nelvi.component="terminal-runtime"
COPY --from=runtime-build /runtime/ /
COPY docker/terminal-runtime/bashrc /nelvi/bashrc
USER 65532:65532
WORKDIR /tmp
ENTRYPOINT ["/nelvi/nelvi-terminal-agent"]
