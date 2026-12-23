**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Nelvi 1.0.0

This is the **public documentation draft for Nelvi 1.0.0**. Publication is approved only once the checks under [Release approval](RELEASE.md) are met. A documentation draft does not state that the software has already been approved for production.

Nelvi is a browser-based desktop and application platform with a Go Core, an Angular frontend and its own app runtime. Applications are installed through the Nelvi app package format and managed by the platform.

## Getting started

- [Architecture](ARCHITECTURE.md) – components and responsibilities
- [Workspace display modes](WORKSPACE.md) – desktop, Single App View, mobile launcher layout and touch operation
- [Technical interfaces](TECHNICAL-SPECIFICATIONS.md) – NAR, Nexa, App API, organizations and permissions
- [Binding desktop UX standard](DESKTOP-UX.md) – uniform rules for desktop apps, dialogs, lists and administration
- [App development with the NDK](DEVELOPMENT.md) – create and build your own apps
- [NService development with the NDK](NSERVICE-DEVELOPMENT.md) – create backend services, use the SDK and build .nservice artifacts
- [Installation and operation](DEPLOYMENT.md) – operations overview and detailed guides
- [Local installation](INSTALLATION.md) – Docker Compose and first start
- [Configuration](CONFIGURATION.md) – variables, passwords and secrets
- [Operations and diagnostics](OPERATIONS.md) – logs, failure patterns and maintenance
- [Security](SECURITY.md) – threat boundaries and operator duties
- [Backup and restore](BACKUP-RESTORE.md) – verified CLI command set and recovery
- [Documentation and versioning rules](VERSIONING.md) – public version standard
- [Release approval](RELEASE.md) – required checks before publication

## Documentation status

These pages are the new basis for the later public documentation. The technical specifications for NAR, Nexa, App API, organizations and permissions have been consolidated from the source-code interfaces. Installation, configuration, security and operations guides are maintained from the source code; their practical fitness must be confirmed in a real operating environment before publication. Undocumented functions must not be treated as a guaranteed public API.
