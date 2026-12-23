**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Managed runtime (internal architecture)

Nelvi uses one owned inner Docker daemon per managed instance. The host Docker
engine carries the instance, its data volumes and ingress ports; it does not
run the Nelvi service stack or app workloads directly. The Go host manager
creates and verifies the inner engine. No alternative engine mode is offered.

Use `./nelvi.sh install` and `./nelvi.sh update` from the source release.
`./nelvi.sh runtime audit --instance ID --json` verifies ownership and daemon
identity. The engine is reachable only over its internal Unix socket; the
outer Docker API is not passed to inner app workloads.

The owned `nelvi-dind-ID-engine-data` and
`nelvi-dind-ID-installation-data` volumes contain the inner daemon state and
installation files. Do not remove them or bypass the maintenance journal.

Native image provisioning is independent of managed internet capability.
The current native egress implementation requires a verified outer Linux
boundary and operator inventory. Docker Desktop remains image-only until
that boundary is implemented and tested. No inner-only guard grants internet.
