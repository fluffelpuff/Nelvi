**English** · [Deutsch](BACKUP-RESTORE.de.md) · [简体中文](BACKUP-RESTORE.zh-CN.md)

# Nelvi 1.0.0 – Backup and restore

Nelvi Core contains a CLI of its own for the `.nelvi-backup` format. This documentation describes the **supported command set**, not automatically a tested disaster recovery plan for every installation.

## Content and limits

A backup contains the Nelvi persistence state, referenced blob objects, installed bundle data and workspace recovery data. Transient uploads, Redis streams and active socket and lease states are no complete sources for a restore. The Secrets-Master-Key is **not** written into the backup and must be backed up separately.

## Native Core CLI

In an environment with access to the configured PostgreSQL and blob persistence and the bundle data:

```sh
nelvi backup create --out /secure-path/nelvi.nelvi-backup
nelvi backup verify /secure-path/nelvi.nelvi-backup
nelvi backup inspect /secure-path/nelvi.nelvi-backup
# Only in the documented maintenance window, with all Core instances fully stopped:
nelvi backup restore /secure-path/nelvi.nelvi-backup
```

`verify` and `inspect` check the archive integrity and metadata. `restore` checks the archive again before importing it, but is no promise that the whole installation is ready for operation without further infrastructure work.

## Complete backup of a managed instance

The host manager backs up a whole instance: both volumes of the DinD engine, its image, configuration and credentials, and the installed release. The instance is stopped while its data is copied and started again afterwards.

```sh
./nelvi.sh instances backup --instance ID --backup-dir /absolute/new/folder --confirm
./nelvi.sh instances backup-verify --backup-dir /absolute/folder
./nelvi.sh instances restore --backup-dir /absolute/folder --confirm
./nelvi.sh instances restore --backup-dir /absolute/folder --replace --confirm
```

In the menu, "Create complete backup" is under the instances and "Restore backup" on the start page.

- The target folder must not exist yet and must be outside `NELVI_HOME`. Plan free storage for the volumes and the engine image.
- The backup contains **all credentials and user data unencrypted**. Keep it protected.
- Restore only backups from a trusted source; the restored engine runs privileged.
- The restore keeps the instance name and needs the same processor architecture, free host ports and the unpacked Nelvi source package.
- `--replace` deletes the existing instance with all its data after the backup was checked.
- If a restore is interrupted, run the same command again. Until then the instance is locked.
- The first time, a small helper image is built; this needs network access.

This path has not yet been tried on a real Docker engine. Test a restore before you rely on it.

## Managed instance: PostgreSQL export

The host manager checks the identity of the running instance. The following commands are available for the PostgreSQL
backup path:

```sh
./nelvi.sh runtime audit --instance ID --json
./nelvi.sh upgrades backup-postgres --instance ID --confirm --json
./nelvi.sh upgrades backup-verify --instance ID --backup-dir /absolute/private/backup --json
```

The PostgreSQL backup is no complete `.nelvi-backup`. For the Core CLI,
the verified inner engine, the correct instance and its mounts
must be established. A restore requires a separately agreed
offline maintenance window; there is no direct host Compose start or
automatic restore. Also back up the archive and the secrets key externally.

## Key match and recovery

The restore compares the stored secrets key fingerprint with the currently configured key. `--ignore-secrets-key` bypasses the match check but does **not decrypt** any secrets. Use this option only in explicitly assessed exceptional cases. `NELVI_SAFE_MODE=true` and `NELVI_RECOVERY_MODE=true` are separate operating modes; a damaged persistence state must still be restored offline.

Test regularly: create an archive, verify it on a separate target system, run an actual restore test with an equivalent configuration and key, and check sign-in and file and app access. See [Operations](OPERATIONS.md) and [Security](SECURITY.md).
