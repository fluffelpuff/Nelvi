**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

<p align="center">
  <img src="src/distributions/nelvi/branding/icon.png" width="96" height="96" alt="Nelvi">
</p>

<h1 align="center">Nelvi</h1>

<p align="center">
  <strong>A self-hosted all-in-one system for administration, everyday work and private cloud: a full desktop in the browser, internal and public websites, and a simple API for your own apps.</strong>
</p>

<p align="center">
  <a href="docs/public/README.md">Documentation</a> ·
  <a href="docs/public/INSTALLATION.md">Installation</a> ·
  <a href="docs/public/DEVELOPMENT.md">Build an app</a> ·
  <a href="docs/public/ARCHITECTURE.md">Architecture</a> ·
  <a href="docs/public/SECURITY.md">Security</a>
</p>

---

> [!WARNING]
> **Nelvi 1.0.0 is in development (DEV).** There is no released version yet. Interfaces may still change, and the software is not approved for production use. The [release approval](docs/public/RELEASE.md) lists what is still outstanding.

## What is Nelvi?

Nelvi is a browser-based desktop and application platform. Users sign in and get a complete workspace with windows, a taskbar and apps, on a desktop computer, a tablet or a phone. Administrators install apps as signed packages, release them to organizations and decide who may use what. Everything runs on your own server.

Applications are written in **Nexa**, a language for user interface and logic in one program. An app is compiled once with the Nelvi Developer Kit (NDK), shipped as a signed package and runs in the browser in an isolated virtual machine of its own per window. Every call into the platform is checked on the server.

## Highlights

| | |
| --- | --- |
| **Desktop in the browser** | Movable, overlapping windows, taskbar and app menu. Other display modes per organization: Single App View, Tab, Sidebar and Dashboard Mode. A launcher layout and touch operation on phones and tablets. |
| **Organizations and tenants** | Every identity belongs to exactly one home organization. Access to subordinate organizations only with a release. Permissions are checked per package, organization, user and API call. |
| **Signed app packages** | One package format (NAR) for apps (`.napp`), container services (`.nservice`), add-ons (`.naddon`) and bundles (`.nbundle`). Ed25519 signatures and separate publisher trust. |
| **Apps in Nexa** | User interface and logic in one Nexa program, run in the client in an isolated VM per window. The Core runs no application logic. |
| **Backend services (NService)** | Container services in Go, Node.js, Python or PHP, each on its own isolated network, with generated SDKs for configuration, secrets, files, events and workers. |
| **Compose websites** | Create pages in the workspace, save drafts and publish them under your own domains through a separate public service. |
| **Self-hosted and isolated** | Each instance runs in its own Docker engine (Docker-in-Docker). Updates keep data, credentials and settings, and the previous release stays available. |
| **Developer Kit** | A standalone CLI for Windows, Linux, FreeBSD and macOS: create, build, sign, check and preview apps, plus a VS Code extension and an offline reference kit for AI assistants. |

## Included system apps

Admin Center · App Store · Organization · User & Group Management · Settings · Files · Preview · Music · Video · Terminal · Secrets · Network · Performance · Background Management · Add-ons · Compose

## Quick start

**Requirements:** Linux or macOS, Docker with Compose v2, Go 1.27.4 or newer, enough disk space and free local ports.

```sh
git clone https://github.com/fluffelpuff/Nelvi.git
cd Nelvi
./nelvi.sh install
```

`nelvi.sh` builds the native host manager from source on first start and opens the installation wizard. The wizard asks for the instance, organization, workspace address and administrator, generates all credentials and builds every image locally. For a non-interactive installation:

```sh
./nelvi.sh install --instance demo --organization Demo --origin http://localhost:8080 --confirm --plain
```

Then open `http://localhost:8080` in the browser. Further commands:

```sh
./nelvi.sh            # menu for all instances
./nelvi.sh update     # update while keeping data and settings
./nelvi.sh instances status --json
```

Details: [Installation](docs/public/INSTALLATION.md) · [Configuration](docs/public/CONFIGURATION.md) · [Operations](docs/public/OPERATIONS.md) · [Backup and restore](docs/public/BACKUP-RESTORE.md)

## Build your first app

```sh
ndk create --id org.example.hello --name "Hello" hello
cd hello
ndk build              # compiles the app into dist/org.example.hello.napp
ndk dev --preview      # live preview at http://127.0.0.1:4173/
```

A minimal Nexa program:

```text
@use nelvi "nelvi"

component Main() {
	fn greet() {
		nelvi::Notify("Hello from Nelvi", "success");
	}

	viewnml {
		<section title="Welcome" description="" icon="" variant="">
			<button label="Greet" icon="" tone="primary" presentation="normal" active={false} disabled={false} busy={false} on:click={greet} />
		</section>
	}
}
```

Sign the package with `ndk sign` and install it through the Admin Center. Building needs the Nexa compiler `nexac` (version pinned in [`src/nexa-release.json`](src/nexa-release.json)).

Details: [App development](docs/public/DEVELOPMENT.md) · [Nexa in Nelvi](docs/public/NEXA.md) · [API reference](ndk/NEXA_API.md) · [Components](ndk/NEXA_COMPONENTS.md) · [NDK](ndk/README.md) · [NService development](docs/public/NSERVICE-DEVELOPMENT.md)

## Architecture

```text
 Browser / PWA / macOS app
 ┌───────────────────────────────────────────────┐
 │ Angular workspace  ·  Nexa VM per app window  │
 └──────────────┬────────────────────┬───────────┘
        control │ HTTPS / WebSocket  │ file data path
 ┌──────────────▼──────────┐   ┌─────▼───────────────┐
 │ Nelvi Core (Go)         │   │ File Service (Go)   │
 │ sign-in, permissions,   │   │ upload, download    │
 │ organizations, apps     │   └─────────────────────┘
 └──┬─────────┬────────┬───┘
    │         │        │
 PostgreSQL  Redis   NService containers (isolated networks)

 Everything above runs inside one Docker engine per instance (DinD),
 managed by the native host manager ./nelvi.sh
```

| Component | Technology | Responsibility |
| --- | --- | --- |
| Workspace | Angular | Desktop, windows, display modes, Nexa VM |
| Core | Go | Sign-in, sessions, permissions, organizations, app control |
| File Service | Go | Upload, download and the file data path |
| Host manager | Go | Installation, update, reconfiguration, removal |
| NDK | Go | Developer CLI, independent of the operating stack |
| Data | PostgreSQL, Redis, S3-compatible storage | Persistent data, events and jobs, files |

More: [Architecture](docs/public/ARCHITECTURE.md) · [Technical specifications](docs/public/TECHNICAL-SPECIFICATIONS.md) · [App API](docs/public/APP-API.md) · [NAR package format](docs/public/NAR.md)

## Repository layout

| Path | Contents |
| --- | --- |
| [`src/backend/`](src/backend) | Nelvi Core, File Service and shared Go packages |
| [`src/frontend/`](src/frontend) | Angular workspace |
| [`src/apps/`](src/apps) | Source of the system apps |
| [`src/sdk/`](src/sdk) | Nexa declarations of the platform for apps |
| [`host/`](host) | Native host manager behind `nelvi.sh` |
| [`ndk/`](ndk) | Nelvi Developer Kit (its own Go module) |
| [`docker/`](docker), [`deploy/`](deploy) | Container images and deployment files |
| [`docs/`](docs) | Documentation |

## Documentation

All documentation is in English and also available in German and Simplified Chinese. Start with the [documentation overview](docs/public/README.md).

| Use | Develop | Operate |
| --- | --- | --- |
| [Workspace](docs/public/WORKSPACE.md) | [App development](docs/public/DEVELOPMENT.md) | [Installation](docs/public/INSTALLATION.md) |
| [Organizations](docs/public/ORGANIZATIONS.md) | [Nexa](docs/public/NEXA.md) | [Configuration](docs/public/CONFIGURATION.md) |
| [Permissions](docs/public/PERMISSIONS.md) | [App API](docs/public/APP-API.md) | [Operations](docs/public/OPERATIONS.md) |
| [Desktop UX standard](docs/public/DESKTOP-UX.md) | [NService development](docs/public/NSERVICE-DEVELOPMENT.md) | [NService administration](docs/public/NSERVICE-ADMINISTRATION.md) |
| [Compose publishing](docs/public/COMPOSE-PUBLISHING.md) | [NAR format](docs/public/NAR.md) | [Security](docs/public/SECURITY.md) |
| | [Technical specifications](docs/public/TECHNICAL-SPECIFICATIONS.md) | [Backup and restore](docs/public/BACKUP-RESTORE.md) |

## Project status and versions

Nelvi versions follow the scheme `YY.MM.R.YYMMDDN`, for example `26.12.0.26122316`. The current version is in [`VERSION`](VERSION). The NDK has its own version. Details: [Versioning](docs/public/VERSIONING.md) · [Release](docs/public/RELEASE.md).

Current focus is a stable first beta. Remote desktop (VNC) and the native Linux app runtime are experimental and are not part of the first beta.

## Security

Nelvi checks authentication, authorization and organization boundaries on the server; apps run in an isolated virtual machine and get no direct access to the system. The [security guide](docs/public/SECURITY.md) describes the operating limits and the hardening required from operators. Please report suspected vulnerabilities privately to the maintainer instead of opening a public issue.
