**English** · [Deutsch](SECURITY.de.md) · [简体中文](SECURITY.zh-CN.md)

# Nelvi 1.0.0 – Security and operating limits

This document is an operator checklist, **not** a promise of general security, data protection or certification compliance.

## Boundaries and permissions

- The Core checks app calls and permissions on the server in the user, app and organization context; an installed app does not automatically get access to all data. Details: [Permissions](PERMISSIONS.md).
- Admin installation, package validation, signature check, publisher trust and organization release are separate decisions. A cryptographically valid signature alone is no proof of trust.
- Apps run in the Nexa virtual machine; it is no Node.js or browser runtime. Use only documented APIs.
- Technical administrators in a customer organization get **no** system-wide access to instance settings and system secrets. These operations are reserved for platform administrators whose home organization is the Nelvi root.
- User-related settings of other identities are reachable only with an actual permission **and** within the assigned organization tree. Mixed settings requests are checked for all required permissions before changes.
- The technical Nelvi system groups are not organization groups; they must not be delegated through an organization assignment. Old groups with a wildcard (`*`) cannot grant platform rights that way.

## Operator duties before network release

1. Replace all development values from `.env.example` and the Compose fallbacks with your own long secrets; never store credentials in the repository or the client.
2. Secure external access with suitable TLS, a reverse proxy and network segmentation. The database, Redis, the object store and internal service APIs must not be publicly reachable without need.
3. Restrict `NELVI_PUBLIC_ORIGIN` and `NELVI_WS_ALLOWED_ORIGINS` to the actually trusted origins; test the origin behavior for the clients in use.
4. Back up `NELVI_SECRETS_MASTER_KEY` or the corresponding file protected and separate from the data volumes. If it is lost, encrypted secrets may not be recoverable.
5. Protect logs and metrics from improper disclosure; provide access to metrics only for authorized systems.
6. Check roles and the organization hierarchy with negative access tests before customer data is brought in.
7. Try out updates and backups including restore regularly; release publicly only after end-to-end tests.

## nservice containers and network boundaries

Every `.nservice` container instance is managed by the separate `nelvi-service-controller` and gets an internal Docker network of its own that contains only itself and the Core. Service containers get no connection to the controller, no shared service networks, no published ports, no Docker socket and no host mounts. The Core does not route between its network interfaces. External network calls through `network.request` are blocked for services and their workers; the Core must not be used as an internet proxy.

Through the selected Docker socket, the service controller has far-reaching administration rights for exactly this Docker daemon. The mounted `docker.sock` must belong to the deliberately selected engine; the controller must not point to another Docker daemon by mistake. The Core and the NService containers must run on the same Docker Engine, because the controller manages Core containers and service networks within this engine. A dedicated Docker Engine is recommended for production installations; how it is provided depends on the installation and can be directly on a host, in a VM or in an LXC. Fedora and LXC are no product requirement. The controller gets only the socket of the deliberately selected engine. In the production configuration, `NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID` pins its expected daemon ID; a different daemon or a Docker Engine before version 28 leads to a controller that is not ready (`/readyz` = HTTP 503). The daemon ID pin does not replace a real check of the host, kernel and network boundaries.

The controller must stay private, must not publish a host port and needs a random `NELVI_SERVICE_CONTROLLER_TOKEN` of its own. Independently of that, service containers get only a random, short-lived managed instance token for the restricted Core host-call endpoint. Administrators must provide approved runtime base images locally; the controller performs no `docker pull` operations.

## Docker access of the metrics agent

The optional `nelvi-metrics-agent` reaches Docker through the private read proxy. Its socket path is resolved on the host of the selected Docker daemon. The socket must belong to exactly the engine intended for this Nelvi installation. The mount option `:ro` does **not** reliably limit the authority of a Docker API socket to read operations; the read proxy therefore remains a privileged component and must stay private. A `:ro` mount is no Docker API permission check either.

## Backups and secrets

The `.nelvi-backup` format contains stored data and encrypted secrets, **not** the Secrets-Master-Key. Back up the key separately and protected; ensure backup encryption at transport and storage level and permissions organizationally. Losing the backup or the key cannot be compensated by a signed NAPP alone.

More details: [Configuration](CONFIGURATION.md), [Backup and restore](BACKUP-RESTORE.md), [Release approval](RELEASE.md).
