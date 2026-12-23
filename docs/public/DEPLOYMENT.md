**English** · [Deutsch](DEPLOYMENT.de.md) · [简体中文](DEPLOYMENT.zh-CN.md)

# Nelvi 1.0.0 – Deployment and operation

Nelvi consists of a Go Core, a File Service, an Angular frontend, PostgreSQL, Redis and S3-compatible object storage. The host manager sets up the managed runtime. Compose files are internal build and runtime contracts, not an alternative installation path. A successful source test, NDK build or container build is not yet evidence of production approval.

## Operations documentation

| Topic | Guide |
| --- | --- |
| Start and local installation | [Installation](INSTALLATION.md) |
| Environment variables and credentials | [Configuration](CONFIGURATION.md) |
| Logs, diagnostics and maintenance | [Operations](OPERATIONS.md) |
| Access boundaries and hardening | [Security](SECURITY.md) |
| Backing up and restoring data | [Backup and restore](BACKUP-RESTORE.md) |

Before public operation, replace every example password, set up external TLS and network boundaries, test data recovery in a test environment and work through the [release approval](RELEASE.md).
