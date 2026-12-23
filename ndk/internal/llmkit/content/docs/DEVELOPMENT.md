**English** · [Deutsch](DEVELOPMENT.de.md) · [简体中文](DEVELOPMENT.zh-CN.md)

# Nelvi 1.0.0 – Developing apps

The Nelvi Development Kit (NDK) is built from the monorepo as a standalone Go CLI. It supports Windows, Linux, FreeBSD and macOS. Creating packages alone needs neither Docker nor a running Nelvi Core.

Before creating or reworking a desktop app, the [binding desktop UX standard](DESKTOP-UX.md) applies. The patterns described there are to be used only when the respective function is needed; the UX lab is no backend or permission system.

## Building the NDK

Go 1.27.4 or newer is required. From the project root:

```sh
GOWORK=off go test -C ndk ./...
GOWORK=off go build -C ndk -o ../ndk-local ./cmd/ndk
./ndk-local version
```

On Windows (PowerShell), the corresponding source build commands are:

```powershell
$env:GOWORK = "off"
go test -C ndk ./...
go build -C ndk -o ../ndk-local.exe ./cmd/ndk
.\ndk-local.exe version
```

The NDK is built from the monorepo, but can then be used without a running Core. Source builds still need the shared NAR code under `src/backend/`.

## Creating an app project

With an installed `ndk` in the search path:

```sh
ndk create --id org.example.demo --name "Demo" demo
cd demo
ndk validate .
ndk build
```

For new pure Compose apps, `--target compose` can be chosen when creating the project.
A public local guest view must be released explicitly by the developer with
`--guest-access`; in addition, the website administrator must release the
published app slot concerned. `--target both` allows a package deliberately
developed for both runtimes. Without parameters, the NDK creates
new Workspace apps. Existing NAR packages stay unchanged.

```sh
ndk create --target compose --guest-access --id org.example.webform webform
cd webform && ndk build
```

This option enables **no** Core API for anonymous visitors and replaces
neither a signed NAR package build nor a real browser security check.

The app project contains an `app.json` manifest, a user interface in Nexa (`ui/*.nxsh`) and Nelvi's Nexa declarations (`sdk/nexa`). Building needs the Nexa compiler `nexac` in `PATH`, or alternatively the environment variable `NELVI_NEXAC`. The finished `.napp` is placed in the project folder `dist/` and can then be installed and released in Nelvi OS by authorized administrators.

`ndk dev` watches project files and builds again on changes. With `--preview`,
a local browser preview starts as well:

```sh
ndk dev --preview
# Browser: http://127.0.0.1:4173/
# Optional: ndk dev --preview --port 4180
```

The preview works offline without Docker and without a running Nelvi Core. It runs the
compiled program with **the same window and user interface components** as the
Workspace. File changes are built again automatically and applied by live reload;
compile and program errors appear in the page's log.

Core functions, file access and permissions do not exist in the preview:
such calls report an error. Window management must be tested on a
Nelvi instance. The preview server binds only to `127.0.0.1` and serves
no project files outside the explicit preview data.
The actual app start must still be checked on Nelvi OS.

## Checking compatibility with Nelvi 1.0.0

`ndk compatibility --source . --target 1.0.0` determines the Core functions used from the compiled
program and checks `appCallable` and the
declared static permissions. With `--json`,
machine-readable errors and warnings are written. The same errors are taken into account by
`ndk validate` and `ndk build`.

```sh
ndk compatibility --source . --target 1.0.0
ndk compatibility --source dist/org.example.demo.napp --json
```

Currently **1.0.0** is the only available target version specification; other
target versions must not be assumed to be compatible. Dynamic,
resource-related server rights cannot be checked offline and produce warnings. Merely declaring a
permission grants **no** access. A successful check is no
security certification and replaces neither permission nor start tests
on a real Nelvi OS instance.

## Scope

The NDK and Nelvi OS share the package definitions from the shared Go code base. A signed file is not automatically authorized for installation by a Nelvi instance.

## Interface references

During development, follow the [NAR package and manifest rules](NAR.md), [Applications in Nexa](NEXA.md) and the [App API](APP-API.md).

## Further NDK commands

The CLI also supports `ndk inspect FILE.napp`, `ndk doctor`, `ndk keygen --private FILE [--public FILE]`, `ndk sign --key FILE [--key-id ID] ARTIFACT` and `ndk package` as an alias for `ndk build`. `ndk validate` accepts source directories and valid NAR artifacts; packaging stays an offline task. A signature replaces neither app releases nor the trusted publisher key.

## Operating systems and release limits

The shared Go CLI is built for Windows, Linux, FreeBSD and macOS, each for AMD64 and ARM64. Cross-compiling is **no** proof of successful native execution on every target system. macOS releases are not notarized by Apple automatically. Actually running an app still requires a matching Nelvi OS instance.

Including the NDK in the monorepo does not change the installation or operator requirements of the [Nelvi OS stack](INSTALLATION.md).

## AI-assisted app development with the NDK

The NDK contains a standalone **Nelvi 1.0.0 LLM kit** that can be exported offline, with checked API specifications, Nexa declarations, fixed development rules and app examples that can be validated:

```sh
ndk llm export
# Result: Nelvi-NDK-LLM-Kit-1.0.0.zip
```

The ZIP can be given to an AI development tool as a reference. The unchanged source contracts of the Nelvi runtime stay binding. Where Core request schemas are missing, the AI must mark the gap explicitly instead of inventing parameters. `ndk validate` and `ndk build` do not replace a real app start test on Nelvi OS.

## VS Code extension

The official **Nelvi Developer Kit** extension is shipped as `Nelvi-NDK-1.0.15.vsix`
and can be installed through **Extensions → … → Install from VSIX…**:

```sh
code --install-extension Nelvi-NDK-1.0.15.vsix
```

For `.nxsh` files, Nexa's VS Code extension belongs with it; it reads the declarations in `sdk/nexa`.
The command palette offers **Nelvi: Build NAR Artifact**,
**Validate Project** and **Diagnose Project** for app and service projects.
App-specific commands such as the compatibility analysis and the browser
preview are active only for app projects. An
installed NDK CLI in `PATH` is required, or alternatively the setting
`nelvi.ndk.executable`. The extension needs a trusted,
open project folder with `app.json` or `service.json`.

Developers can package the extension from the monorepo without npm dependencies
as a VSIX:

```sh
python3 ndk/tools/sync_vscode_reference.py --check
python3 ndk/tools/build_vscode_extension.py
```

The editor check does **not** replace the complete `ndk validate .` check
and cannot confirm Core permissions or the actual app start.

### Compose: declarative Entity forms

For a signed Compose app with the required Entity capabilities, the Compose
page inspector can optionally add a declarative visitor form and a read-only
list of the visitor's own records. Select the app, enable the Entity form,
enter the pre-existing registered Entity type, add up to 12 typed fields, apply
the block, save and publish. The form uses the same authenticated visitor
slot as the app and does not grant additional permissions. The signed app
manifest and visitor IAM rights remain mandatory for all Entity operations.


For container-based backend services, see [NService development with the NDK](NSERVICE-DEVELOPMENT.md). Apps and services still use the same NAR v1 basis and the existing Core contracts.
