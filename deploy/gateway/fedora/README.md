**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Fedora standalone gateway

Use the distro's **existing Nginx service** (`dnf install nginx` and
`systemctl enable --now nginx`), NOT another gateway container or service.
Install the template as an Nginx `conf.d` include after substituting
`NELVI_PUBLIC_HOST`, `NELVI_TLS_CERT`, and `NELVI_TLS_KEY` with the real
hostname and TLS certificate paths (`envsubst '${NELVI_PUBLIC_HOST} ${NELVI_TLS_CERT} ${NELVI_TLS_KEY}'` or equivalent).

Test the full config using `nginx -t` before `systemctl reload nginx`.

The frontend Compose service must publish only `127.0.0.1:18080:8080` on
Fedora. Public :443 is owned by host Nginx, not by Nelvi Docker. Keep the
same `NELVI_PUBLIC_ORIGIN=https://<host>` across Core and browser.

Never put the host gateway in the main Compose project. Manual host/Docker root
operations remain outside the wrapper's authorization guarantees.

## Managed updates

Use `./nelvi.sh update` for direct container updates.
The gateway forwards to the managed instance's published loopback port. Its
external TLS configuration must be verified by the host
operator. No historical Node deployment wrapper or direct host Compose update
is supported.
