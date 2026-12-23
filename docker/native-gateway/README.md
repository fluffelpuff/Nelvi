**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Native Gateway system image (development)

This image source is not part of the active deployment. P11 provisions exactly one dedicated gateway on the verified inner daemon. Only trusted system components receive the root-owned `/run/nelvi-native-gateway` transport directory. Individual session socket exposure must not expose the directory or control socket. The existing managed guard directory is required read-only with access to its Unix socket; the gateway does not open a direct Internet connection. The candidate must run with network disabled, no published ports or Docker socket, and only the capabilities needed to own scoped sockets and access the verified guard (exact capability and group configuration subject to live verification). Installation acquisition is root-only and is never exposed to package scripts. No manual deployment bypass or production activation is authorized by this source workstand.
