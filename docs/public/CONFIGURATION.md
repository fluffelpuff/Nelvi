**English** · [Deutsch](CONFIGURATION.de.md) · [简体中文](CONFIGURATION.zh-CN.md)

# Nelvi 1.0.0 – Configuration

Nelvi reads environment variables. `.env.example` is a **development example**, not a safe default for public instances. `compose.yml` has additional development fallbacks; `docker/compose.production.yml` requires explicit values for important secrets.

## Important variables and responsibilities

| Area | Variables | Note |
| --- | --- | --- |
| Public access | `NELVI_HTTP_PORT`, `NELVI_SERVER_URL`, `NELVI_PUBLIC_ORIGIN` | Configure the server URL and origin consistently with the external endpoint. |
| PostgreSQL | `NELVI_POSTGRES_PASSWORD`, `NELVI_POSTGRES_DSN`, `NELVI_PERSISTENCE_BACKEND` | Do not store credentials in version control. |
| Redis | `NELVI_REDIS_URL`, `NELVI_EVENT_BUS_BACKEND`, `NELVI_JOB_QUEUE_BACKEND`, `NELVI_LOCK_BACKEND` | Redis serves event and job processing, not as the only backup source. |
| S3 object storage | `NELVI_S3_ENDPOINT`, `NELVI_S3_BUCKET`, `NELVI_S3_ACCESS_KEY`, `NELVI_S3_SECRET_KEY`, `NELVI_BLOB_BACKEND` | Ensure blob access and volume persistence. |
| Core and service authentication | `NELVI_SERVICE_TOKEN`, `NELVI_SERVICE_TOKEN_FILE` | Internal token, never hand it out to clients. The bundled Compose files use the direct value. |
| Secrets | `NELVI_SECRETS_MASTER_KEY`, `NELVI_SECRETS_MASTER_KEY_FILE` | The key must be kept separately and recoverably; an empty value locks the secret functions. |
| First setup | `NELVI_BOOTSTRAP_USER`, `NELVI_BOOTSTRAP_PASSWORD`, `NELVI_BOOTSTRAP_PASSWORD_FILE` | Set only deliberately for an unattended first setup. |
| Browser security | `NELVI_WS_ALLOWED_ORIGINS`, `NELVI_WS_ALLOW_MISSING_ORIGIN` | Restrict origins explicitly; allow a missing origin only deliberately. |
| Metrics | `NELVI_METRICS_ENABLED`, `NELVI_METRICS_TOKEN` | Secure monitoring access separately. |
| Managed apps | `NELVI_MANAGED_ARTIFACTS`, `NELVI_NAR_STORE_DIR` | Deployment-managed packages are subject to separate administration rules. |
| Backup | `NELVI_BACKUP_DIR`, `NELVI_SAFE_MODE`, `NELVI_RECOVERY_MODE` | Restoring is an offline operation. |
| Workspace sessions | `NELVI_WS_HEARTBEAT_INTERVAL`, `NELVI_WS_HEARTBEAT_TIMEOUT`, `NELVI_WORKSPACE_LEASE_TTL`, `NELVI_WORKSPACE_LEASE_RENEW_BEFORE`, `NELVI_WORKSPACE_RECOVERY_RETENTION` | Default: heartbeat 30 seconds, WebSocket timeout 90 seconds, lease 120 seconds, recovery 24 hours. |

## Checking the managed instance

```sh
./nelvi.sh runtime audit --instance ID --json
```

Compose files are internal runtime contracts. No direct deployment on the host engine. Do not copy configuration and credentials into public logs or tickets.

## Changing passwords and keys

Change credentials in a coordinated way for all affected services. Do **not** replace the Secrets-Master-Key material carelessly: secrets that are already encrypted are bound to the previous key. Before changes, plan a backup, a restore test and a documented fallback.

See [Security](SECURITY.md), [Backup and restore](BACKUP-RESTORE.md) and [Operations](OPERATIONS.md).

## Lifecycle of workspace sessions

A workspace and the sign-in session are different objects. On the server, Nelvi uses a time-limited workspace lock (lease). By default the WebSocket heartbeat runs every 30 seconds; the workspace lease ends **120 seconds after its last successful renewal** if no further heartbeat confirmations arrive. A short interruption can be bridged within the still valid lease without a change of owner. After it expires, another client may take over the session; a new lease generation is assigned and an old client can no longer write recovery changes.

The Core runs maintenance at start and every 30 seconds in normal operation. It sets expired active sessions to `SUSPENDED` and removes recovery points that are no longer held after **24 hours without an update**, including the associated provider data. Leases that are still active are not deleted. The recovery list hides entries that are too old even before the next maintenance run.

The defaults can be adjusted through the variables above as a Go duration (`30s`, `2m`, `24h`). Every confirmed heartbeat renews the server-side lease by another 120 seconds. The time limit therefore runs from the last **successful heartbeat**, not from the last visible user click. Changes to the retention time should be aligned with data protection and backup requirements. A backup may still contain older recovery information.

**Connection behavior.** The Workspace treats every message from the Core as a sign of life. If the connection stays silent for longer than the heartbeat time limit, for example after sleep or a network change, the client drops it itself and reconnects. When the network returns or a tab becomes visible again, it checks at once instead of waiting. New connections follow an exponential backoff of 0.5 to 15 seconds with a random share. Open requests fail with a retryable error when the connection is lost and are not sent again automatically. The Core expects the `hello` within 15 seconds after the connection is established. When shutting down, it accepts no new WebSocket connections (HTTP 503) and closes existing ones with code 1001, so that clients reconnect at once.
