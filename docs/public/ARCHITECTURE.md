**English** · [Deutsch](ARCHITECTURE.de.md) · [简体中文](ARCHITECTURE.zh-CN.md)

# Nelvi 1.0.0 – Architecture

## Components

| Component | Responsibility |
| --- | --- |
| Nelvi Desktop (Angular) | User interface, desktop, windows and managed apps |
| Nelvi Core (Go) | Sign-in, permissions, organizations and central app control |
| Nelvi File Service (Go) | Upload, download and the file data path |
| PostgreSQL | Persistent data |
| Redis | Event and job processing |
| S3-compatible object storage | File and object data |
| Nelvi NDK (Go) | Standalone development tools for app projects and packages |

The frontend talks to the control plane through the Core. File transfers use a separate data path through the File Service. The base environment is provided by Docker Compose.

## App system

The platform uses NAR packages with the extensions `.napp`, `.nservice`, `.naddon` and `.nbundle`. Apps are written in Nexa and run in the client in a virtual machine of their own per window. Installation permissions, organization releases and user access are checked on the server.

The exact manifest, API and permission rules are in the [technical specifications](TECHNICAL-SPECIFICATIONS.md). This overview defines no additional APIs.

## Source code

The monorepo contains `src/backend/`, `src/frontend/`, `src/apps/`, `src/sdk/` and `ndk/`. The NDK is a separate Go module in the same repository and is built independently of the operating stack. The frontend Docker build stage needs no backend Go source files.
