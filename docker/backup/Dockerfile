# Short-lived helper of `nelvi.sh instances backup|restore`. It copies the
# volumes of one stopped instance with numeric owners and extended attributes,
# which the BusyBox tar of the engine image cannot preserve.
FROM alpine:3.22
ARG NELVI_VERSION=dev
LABEL org.nelvi.component="backup-tool" org.nelvi.managed="true" org.nelvi.version="${NELVI_VERSION}"
RUN apk add --no-cache tar
