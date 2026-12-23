# Nelvi NDK — Nelvi Developer Kit

Standalone, cross-platform NAR v1 app and container-service development CLI. The NDK is maintained in the Nelvi monorepo and distributed independently of **Nelvi OS 1.0.0**. The NDK CLI has its own independent `1.0.15` tool version.

## Repository layout

`ndk/` is its own Go module (`nelvi/ndk`) within the Nelvi monorepo.
It imports the *same* NAR v1 codec and `narsource` validator used by the
Go backend via a local build-time module replacement. It does **not** include
or require a running Nelvi Core, Docker, PostgreSQL, or Redis. Building an app
needs the Nexa compiler `nexac` in `PATH` or in `NELVI_NEXAC`, in the version of
`nexa-release.json`. Source builds
require the sibling `src/backend/` directory; release binaries do not.

## Current English language references

- [`NEXA_COMPONENTS.md`](NEXA_COMPONENTS.md) lists all tags with their properties, slots and events.
- [`NEXA_API.md`](NEXA_API.md) lists all host functions with their Core method and permissions, and all events.

Both are generated from `src/sdk/nexa` and the Core method registry, together with the offline compatibility contract. They are shipped in the platform archives under `docs/` and in the offline LLM kit under `references/`. The Nexa language is documented by Nexa.

```sh
python3 ndk/tools/sync_api_reference.py --check
# After changing the declarations or the Core methods:
python3 ndk/tools/sync_api_reference.py --write
```

## Binding desktop UX rules

The canonical desktop design/interaction contract is [`docs/public/DESKTOP-UX.md`](../docs/public/DESKTOP-UX.md). It is included as `docs/DESKTOP-UX.md` in the offline NDK LLM kit. Apply only patterns relevant to the app. Follow the shared component and window conventions rather than creating per-app styles, artificial clickable rows, duplicate admin stores or simulated production authorizations.

## Build and test

From the monorepo root:

```sh
GOWORK=off go test -C ndk ./...
GOWORK=off go build -C ndk -o ../ndk-local ./cmd/ndk
python3 ndk/tools/release.py  # eight platform archives + SHA256SUMS.txt
```

## Supported release targets

Windows, Linux, FreeBSD and macOS (Go `darwin`), for each `amd64` and `arm64`.
Cross-compilation establishes buildability, not a successful native run on
all target operating systems. macOS binaries are not notarized. Configure
CI native smoke tests where runners are available.

## Use

```sh
ndk create --id org.example.demo --name "Demo" demo
cd demo
ndk validate .
ndk build
ndk inspect dist/org.example.demo.napp
ndk keygen --private ../keys/publisher.key --public ../keys/publisher.pub
ndk sign --key ../keys/publisher.key --key-id publisher dist/org.example.demo.napp
ndk verify --public-key ../keys/publisher.pub --key-id publisher dist/org.example.demo.napp
ndk compatibility --source . --target 1.0.0
ndk dependencies --source . --artifacts ./service-artifacts
ndk dev                  # watch source files and rebuild
ndk dev --check --artifacts ./service-artifacts  # service runtime check + dependency resolution
ndk dev --preview        # app-only local browser preview on http://127.0.0.1:4173/
```

The artifact is ready for local installation in Nelvi OS. Generate an Ed25519
key pair with `ndk keygen`; keep the private key outside the source repository.
Sign with `ndk sign` and verify with `ndk verify`.
Verification checks cryptographic integrity and can pin an expected public key;
it does not establish publisher trust. Deployment authorization/publisher
trust remains a separate server-side decision in Nelvi Core. `ndk validate
--require-signature` requires a signed artifact.

For native Linux package development, see [Native Linux NAPP](NATIVE_LINUX_APPS.md). The v2 APK manifest can be built and signed in DEV; installation remains blocked until trusted resolution and runtime integration. The current v1 runtime still requires approved images.

## Current scope

This NDK supplies app and container-service project scaffolding, `.napp` and
`.nservice` build/validation, NAR v1 inspection, Ed25519 key generation,
signing and verification, exact local service-dependency resolution using the
canonical NAR bundle validator, runtime-aware diagnostics, build-on-change and
VS Code tasks. `package` aliases `build`. It can validate `.naddon` and
`.nbundle` artifacts. It also creates, validates, builds, inspects and watches
container-based `.nservice` source projects using the canonical NAR
`ServiceSpec` and existing service-controller contract. `dev --preview` provides a browser-based **developer preview**, not a complete
Nelvi OS runtime. It runs the compiled Nexa program with the window component
and the tags of the Workspace and live-reloads on changes; compiler and program
errors are shown in its log. Core functions, tenant permissions, file access and
window management are deliberately **not** simulated: such calls answer an error;
test them in Nelvi OS. The local server
binds only to `127.0.0.1` and does not serve the project directory. VS Code
integration is project tasks; for the language install the extension of Nexa.


## NService source projects

Create a container service with `ndk create --type service --runtime go DIR`.
Source templates are available for Go, Node.js, Python and PHP. The generated
`service.json` carries the canonical NAR `ServiceSpec`; its `files` entries add
only source-tree paths for resource packaging. `ndk build` emits
`dist/<service-id>.nservice`, `ndk validate` validates the source or artifact,
and `ndk dev` rebuilds the artifact when source files change. For container
services, `ndk dev --check` runs the local runtime's syntax/build checks and
`--artifacts DIR` resolves declared `.nservice` dependencies before each build.
This workflow does not run the service outside Nelvi Core. The app-only
`dev --preview` mode is not used for backend services.

The generated SDKs call the existing authenticated Core host-call endpoint
and wrap existing capabilities such as configuration, secret resolution,
service invocation, worker start, events, notifications and the existing File
Service API. File transfer uses the controller-injected
`NELVI_FILE_SERVICE_URL` only when the service declares `nelvi.files.use`;
upload/download use existing single-use transfer tickets. The SDKs do not
create a second transport, store, file service, scheduler or permission model.
The service HTTP handler implements the existing `nelvi.service/1` `/v1/invoke`
contract.
Runtime image creation and deployment remain the responsibility of Nelvi Core
and the existing service controller. See
`docs/public/NSERVICE-DEVELOPMENT.md` for the source-project contract.

## AI-assisted app development (Nelvi 1.0.0 reference kit)

The NDK executable includes the source-synchronized offline technical reference kit:

```sh
ndk llm export
# creates Nelvi-NDK-LLM-Kit-1.0.0.zip in the working directory
```

The same ZIP is bundled under `llm/` in all NDK platform distributions.
Upload that ZIP to an AI tool along with your app requirements. Read
`AI_INSTRUCTIONS.md` inside the ZIP before generating code. The AI must not
assume undocumented Core method schemas, runtime permissions, or browser APIs.
The resulting project still needs `ndk validate`, `ndk build`, and tests against
an actual Nelvi OS instance. Reference documents are generated from the
canonical `docs/public/` sources using:

```sh
python3 ndk/tools/sync_llm_kit.py --check
# after an intentional documentation change:
python3 ndk/tools/sync_llm_kit.py --write
```

`--check` is enforced in the full documentation and NDK contracts, not in the
frontend-only Docker build context.

## Developer Preview build

The preview is the Angular project `nelvi-ndk-preview` in `src/`. `release.py`
builds it and embeds the result in every NDK executable; it needs the installed
npm packages of `src/`. An `ndk` built with plain `go build` has no preview and
says so. Developers who use a release binary need no Node.js.

Generated container-service SDKs preserve the original Workspace authority in interactive handlers. Go handlers must propagate the provided context. Autonomous service work retains independent instance authority; never log invocation credentials or fall back to the instance credential after a delegated denial.

## VS Code integration (extension 1.0.15 / Nelvi 1.0.0)

The monorepo includes an installable offline extension under
`ndk/vscode/extension/`. Build `Nelvi-NDK-1.0.15.vsix` with:

```sh
python3 ndk/tools/build_vscode_extension.py
```

Install it with **VS Code → Extensions → … → Install from VSIX…**. It adds
Command Palette entries for `ndk build`, `ndk validate`, `ndk verify`,
`ndk dependencies`, `ndk doctor` and `ndk dev --preview`. Requires an installed NDK CLI and a trusted workspace
with `app.json` or `service.json`; does not embed a Nelvi server. All eight NDK release archives
include the exact same `.vsix` under `vscode/`.

## Compatibility checks (Nelvi 1.0.0)

`ndk compatibility [--source DIR|FILE.napp] [--target 1.0.0] [--json]`
reads the Core functions a compiled program uses and checks that they are callable
from apps (`appCallable`) and that `app.json` declares their permissions. `ndk
build` and `ndk validate` run the same checks for apps; errors block a build.
Unknown functions, tags and properties are already rejected by the compiler.
Warnings name functions whose authorization depends on the addressed resource.

The offline contract is generated by `python3 ndk/tools/sync_api_reference.py --write`.
Static inspection cannot prove that an organization grants a permission, or that
the app behaves correctly in Nelvi OS. There is no automatic publisher certification.

## NService-Referenzprojekte

Unter `../src/examples/nservice/` liegen drei vollständig paketierbare, mit `ndk create --type service` erzeugte Node-Projekte. Sie verwenden das unveränderte, vom NDK generierte SDK: `profile` (Konfiguration/Secrets/Daten), `documents` (File-Service-Tickets und Events) und `workflow` (deklarierte Service-to-Service-APIs, Notifications und der bestehende NAR-PHP-Worker). Jedes Projekt enthält `node --test`-Funktionstests und kann mit `ndk validate .` und `ndk build` geprüft werden. Auch ganzzahlige Konfigurationsstandardwerte werden im bestehenden NAR-Source-Build nun kanonisch kodiert; eingebettete PHP-Worker erhalten den bestehenden NAR-Ressourcentyp `php`. Kein neuer RPC-, Dateispeicher-, Worker- oder Berechtigungsmechanismus.
