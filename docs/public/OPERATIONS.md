**English** · [Deutsch](OPERATIONS.de.md) · [简体中文](OPERATIONS.zh-CN.md)

# Nelvi 1.0.0 – Operations and troubleshooting

The following commands use the managed host manager.

## Checking the running stack

```sh
./nelvi.sh instances status --json
./nelvi.sh runtime audit --instance demo --json
```

The managed instance contains `nelvi-core`, `nelvi-file-service` and `nelvi-frontend`. Their logs and health states belong to the verified inner engine, not to the outer Docker Engine.

In addition, test the actual health endpoints and functions; `/health/ready` is provided by the Core, but whether the endpoint is reachable depends on the network and proxy configuration. A running process alone does not mean that the database, Redis or object access work.

## Common failure patterns

| Failure pattern | First check | Next step |
| --- | --- | --- |
| Frontend build fails | Exact failing line in the `nelvi-frontend` build, missing source file or npm dependency | Fix the real frontend Docker build; do not work around it with an additional backend COPY. |
| Sign-in not possible | Core logs, persistence, bootstrap configuration, browser origin | Check the administrator and session context. |
| App does not appear | Installation state, organization assignment, app diagnostics, user permissions | Check runtime and catalog errors separately. |
| File transfer fails | File Service logs, object store and PostgreSQL | Check service token, bucket, credentials and network. |
| High CPU load | Core, Redis and metrics agent logs and container resources | First measure and find a reproducible load profile, then optimize. |

## Data storage

The instance contains persistent volumes for PostgreSQL, Redis, the object store, Nelvi data and bundles. Containers and data volumes must not be deleted as a routine repair.

For backups, use the supported backup format `.nelvi-backup` and also keep backup files outside the affected Docker volumes. Restoring requires stopped Core instances. See [Backup and restore](BACKUP-RESTORE.md).

## Rolling out changes safely

Before a version change: check the data and key backup, document the image and configuration state, choose a maintenance window, test the new stack and verify the restart and critical app flows. The tests in the [release approval](RELEASE.md) cannot be replaced by mere Docker build successes.

## Checking workspace sessions

Interrupted connections must not block a workspace permanently. After 120 seconds without a successful lease renewal, the lease becomes invalid. The Core sets orphaned sessions to `SUSPENDED` at start and regularly afterwards. Window states stay recoverable for at most 24 hours after the last update. After that, maintenance deletes the session, provider states and mutation history. Authentication is managed independently of this.

For a session that seems locked, first check whether the original browser client is still reachable. If not, wait until the lease ends, reload the sign-in page and fetch the recovery option again. Errors of the automatic cleanup are logged in the Core log as `workspace.lifecycle_cleanup_failed`. The metric `nelvi_workspace_lifecycle_total` counts transitions to `SUSPENDED` and removed sessions.

## Scaling and load checks

Listing organizations uses a **request-bound hierarchy index**. It computes reachable sub-organizations and sort keys once instead of through repeated full tree walks. The index stores **no user permissions** and is not kept across requests; changes to organization assignments therefore apply at the next request without cache invalidation. Locked or unassigned organizations are still treated according to the existing Core rules.

With Go, the query paths can be measured reproducibly on the same machine:

```sh
go test -C src/backend ./internal/store -run '^TestOrganizationIndex' -count=1
go test -C src/backend ./internal/store -run '^$' -bench '^BenchmarkOrganizationList$' -benchtime=100ms -count=1
```

The benchmarks use synthetic organization hierarchies; these run times are **not** statements about complete user sign-ins, HTTP latencies or real tenant load.

With a Nelvi stack already started locally, a **bounded** HTTP and WebSocket test that **works only on `127.0.0.1`** can be run:

```sh
python3 src/tools/measure-compose-load.py --port 18080 --http-requests 160 --ws-connections 24 --concurrency 8 --report compose-load-report.json
```

In the isolated CI, the inner Docker probe adapter also captures a *single* `docker stats` snapshot. Do not use `--project` without this adapter. The JSON output documents the count, error rate, throughput and p50/p95/p99 of the successful probes. The process ends with exit code 1 as soon as an HTTP request or a WebSocket upgrade fails. The HTTP probe requests only the start page, the WebSocket probe checks the upgrade handshake; authenticated user actions, long-running WebSocket sessions, database throughput and real NAPP starts are **not** part of this small load test. A successful run is no capacity certification.

In the CI pipeline, the same bounded checks run after the actual Compose start. The reports are kept as artifacts even on failures. Production capacity planning needs longer, separately approved multi-user scenarios and measurements of the PostgreSQL and Redis load.
