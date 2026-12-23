**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Nelvi 1.0.0


Nelvi is a browser-based desktop and app platform with a Go Core, an Angular frontend and the NAR app runtime. This code base prepares product version **1.0.0**; a production release has not been confirmed yet.

## Getting started

### macOS Workspace app (DEV)

The native macOS client uses **the same Angular Workspace as the browser and the PWA**. The delivery mode is fixed when it is built and cannot be changed in the settings:

```sh
./build-app.sh --url https://YOUR-SERVER --mode serverside --platform mac --arch both
./build-app.sh --url https://YOUR-SERVER --mode clientside --platform mac --arch both
```

- **Serverside** (default): Workspace files are loaded from the configured Nelvi server. No local synchronization of the NAPP resources.
- **Clientside**: the same Workspace including the Nexa runtime is shipped locally. After sign-in, only client-side NAR resources authorized by the Core (programs, languages, assets) are synchronized through the existing Resource Manager, hashed and cached encrypted in the macOS user storage. On sign-out the local cache is deleted. Identity, permissions, sessions and all server-side functions stay with the Core.

In both variants the server address is fixed at build time. The archives get different `serverside`/`clientside` file names, are placed under `dist/desktop/macos/` and are **unsigned**. Full offline operation is not implemented, because sign-in, the app catalog and the Core APIs stay dependent on the server.

## Installation and builds

```sh
./nelvi.sh install
./nelvi.sh update
```

The host manager manages all instances. For details, see the installation guide.

- [Documentation for Nelvi 1.0.0](../public/README.md) – public manuals, architecture and interfaces
- [Installation](../public/INSTALLATION.md) – managed setup and first start
- [Operations](../public/OPERATIONS.md) – diagnostics, maintenance and logs
- [App development](../public/DEVELOPMENT.md) – create your own apps with the Nelvi Development Kit (NDK)
- [NDK Nexa Components](../../ndk/NEXA_COMPONENTS.md) – all tags with properties, slots and events
- [NDK Nexa API](../../ndk/NEXA_API.md) – all functions with Core method and permissions
- [Security](../public/SECURITY.md) – operating limits and required hardening
- [Release approval](../public/RELEASE.md) – release evidence still outstanding

## Source code

- `src/backend/` – Nelvi Core in Go
- `src/frontend/` – Angular user interface
- `src/apps/` – managed system apps
- `ndk/` – cross-platform Nelvi Development Kit (separate Go module)
- `docs/public/` – sole source for the public documentation export
- `docs/` – documentation portal and internal build contracts

## Checking the documentation

```sh
cd src
npm run check:documentation
npm run export:documentation
```

The export uses only the files of the allowlist in `docs/public/manifest.json`. The complete contract checks run separately from the frontend Docker checks; the build infrastructure needs the real Docker file context, see the [frontend build contract](../NELVI-FRONTEND-DOCKER-BUILD-CONTRACT.md).

The optional Compose container compiles its Go service with CGO and runs with libpq on Debian Bookworm.

## Docker build versions

New builds use the immutable UTC identifier `YY.MM.R.YYMMDDN` (for example `26.11.0.2611124`), with a daily counter without leading zeros and without a fixed number of digits. Historical versions are not renamed. The publication status *Stable* is independent of this: which version actually runs is determined by the provided Docker images. The release system does not swap running containers.

Distribution branding (name, logo, icon, colors and PWA identity) is compiled into the frontend build from `src/distributions/$NELVI_DISTRIBUTION/`. The first start needs no Core HTTP request for this. Organization branding stays bound to the session.

At start, the browser checks the delivered frontend version through `/nelvi-frontend-version.json` (no-store) before the desktop. The existing Angular PWA logic updates automatically; if the update is not confirmed, the desktop stays locked. There is no manual update banner component. Normal app storage and recovery functions are kept.
