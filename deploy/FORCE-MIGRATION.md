**English** · [Deutsch](FORCE-MIGRATION.de.md) · [简体中文](FORCE-MIGRATION.zh-CN.md)

# One-time FORCE conversion (development-only)

Launch `./nelvi.sh`, choose **Update**, select the legacy Docker installation, set optional desktop client builds, and confirm **Run one-time FORCE conversion**.

The conversion builds the target release first, then performs logical PostgreSQL export/import into a separate new volume. It preserves the old Docker containers/volumes and writes private journals under `NELVI_HOME`. Earlier unsuccessful migration attempts will not block the fresh target ID. Do not delete existing Docker volumes, journal directories or backups.

The new runtime will use a different instance/Compose project identity. Public ports may conflict with those still published by old but stopped containers; the canonical host launcher is responsible for target-port safety. A real Docker migration has not been demonstrated by offline tests.

The legacy conversion code will be removed from the **next** source build after successful machine conversion. The version of this package remains `26.11.0.2611174`.
