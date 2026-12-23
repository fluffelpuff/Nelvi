**English** · [Deutsch](RELEASE.de.md) · [简体中文](RELEASE.zh-CN.md)

# Nelvi 1.0.0 – Release approval

This document defines the requirements for the later publication of Nelvi 1.0.0. It is **not yet a release confirmation**.

## Beta 1

Beta 1 is a stability release. Its focus is basic operation and the bundled apps: installation and update through `nelvi.sh`, sign-in, organizations, users, files, settings, Admin Center, app installation and Compose.

- The Native Linux Runtime and its graphical access through VNC are not part of the Beta 1 scope. The runtime remains experimental and is switched off on a new installation; only an explicit setting in the host configuration switches it on, and an update keeps that setting. Beta 1 makes no stability promise for Native functions that are switched on.
- Further development of the Native Linux Runtime and of VNC starts after Beta 1.

## Technical evidence

- Run the complete frontend and backend tests successfully.
- Build the Angular production build and the actual Docker images successfully.
- Start the whole stack in a controlled integration environment and test the core functions.
- Check NAR package installation, organization releases, app start and app diagnostics end to end.
- Check NDK builds and app examples; distinguish platform-specific runtime tests from mere cross-compilation.
- Check the operating configuration, backup, restore, credentials and security assumptions.

## Mandatory integration check

The build and integration tests in `.github/workflows/nelvi-integration-gate.yml` must be run before a publication. They build the production version of the Angular frontend, check the Go Core and the NDK, build the Compose stack and check HTTP readiness, the WebSocket handshake and the shielding of internal endpoints. The production secret requirements are checked separately against the Compose configuration.

A test that was not run, was blocked by missing dependencies or failed must not count as passed. A successful CI build alone replaces neither browser and user flows nor a tested restore with PostgreSQL and the object store.

## Documentation

- Compare architecture, NAR, Nexa, public APIs and permissions against the code.
- Check [Installation](INSTALLATION.md), [Configuration](CONFIGURATION.md), [Operations](OPERATIONS.md), [Security](SECURITY.md) and [Backup and restore](BACKUP-RESTORE.md) in real environments and against the documented code.
- Demonstrate a restore including the separately backed-up secrets key and a check of operation after the restart.
- Keep old development notes and internal test identifiers out of the public documentation.
- Run the documentation contract, including all local links, successfully.

A check may be reported as passed only after it was actually performed in the relevant environment.
