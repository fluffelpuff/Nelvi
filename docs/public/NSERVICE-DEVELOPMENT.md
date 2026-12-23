**English** · [Deutsch](NSERVICE-DEVELOPMENT.de.md) · [简体中文](NSERVICE-DEVELOPMENT.zh-CN.md)

# NService development with the NDK — Nelvi 1.0.0

This guide describes the current source project and build process for container-based `.nservice` services. From a service source project, the NDK creates a canonical NAR v1 service artifact. Runtime, permissions, installation, image build and container lifecycle stay with the existing Nelvi Core and Service Controller.

## Creating a project

The NDK supports service project templates for the existing source runtimes Go, Node.js, Python and PHP:

```sh
ndk create --type service --runtime go --id org.example.mail --name "Mail Service" ./mail-service
```

Further available source templates are `node`, `python` and `php`. The existing runtime `binary` stays available for manually provided executable files; it has no source template, because the NDK cannot create a cross-platform executable program for the developer.

## Project structure

A generated project contains:

- `service.json` – source project metadata and the canonical `nar.ServiceSpec` contract
- the runtime entry point
- the local NService SDK implementation for the chosen language
- for Go, additionally `go.mod`
- `.gitignore` and a short project guide

The `files` list in `service.json` connects local source files with the existing `nar.ServiceContainerFile` fields `resource`, `path` and `executable`. The builder reads these source files as NAR resources and sets the resulting resource references in `service.container.files`. Runtime and API fields are decoded directly into `nar.ServiceSpec`; there is no second service runtime model.

## Building and checking

```sh
cd mail-service
ndk doctor
ndk validate .
ndk build
ndk inspect dist/org.example.mail.nservice
ndk verify dist/org.example.mail.nservice --public-key publisher.pub
ndk dependencies --source . --artifacts ./service-artifacts
ndk dev --check --artifacts ./service-artifacts
```

By default the artifact is created under `dist/<service-id>.nservice`. `ndk build` and `ndk package` are equivalent. `ndk dev` builds the service artifact again when project files change. With `--check`, the NDK also runs the local language check (Go: `go test ./...`, Node.js: `node --check`, Python: AST syntax check, PHP: `php -l`). `--artifacts DIR` resolves declared service dependencies against local `.nservice` artifacts before every build. This starts no service outside the Nelvi runtime. The app browser preview is not intended for services.

The builder uses the same NAR v1 validation as Nelvi Core. Among other things, it checks resource references, runtime, entry file, container paths, health check, API methods, permissions, configuration, secrets, workers and service dependencies. Source files that lead out of the project directory through symlinks are rejected.

## SDK and Core integration

The templates wrap the existing authenticated host-call contract `nelvi.service/1`. They use the environment variables set by the existing Service Controller:

- `NELVI_CORE_URL`
- `NELVI_SERVICE_TOKEN`
- `NELVI_SERVICE_API_PORT`
- `NELVI_FILE_SERVICE_URL` – only when `nelvi.files.use` is declared

The SDK client calls the existing Core host bridge. It implements no RPC transport, store, secret storage or file service of its own. The methods for configuration, secrets, service calls, events and notifications delegate to the existing host calls. File access and file transfers use the existing `files.*` host calls, the existing File Service data plane and its short-lived transfer tickets.

For file operations, the service must declare `nelvi.files.use` explicitly in its top-level `permissions` list. Only then does the existing Service Controller inject `NELVI_FILE_SERVICE_URL`. Without this capability, file transfers stay unavailable. For this, the SDKs provide `fileRoots`/`FileRoots`, `listFiles`/`ListFiles`, `statFile`/`StatFile`, `createFileFolder`/`CreateFileFolder`, `moveFile`/`MoveFile`, `deleteFile`/`DeleteFile`, `listFileVersions`/`ListFileVersions`, `restoreFileVersion`/`RestoreFileVersion`, `uploadFile`/`UploadFile` and `downloadFile`/`DownloadFile` (each in the spelling usual for the language). Go, Node.js and Python stream file transfers; PHP takes the upload content as a string and the download as a stream resource.

The templates provide a private `POST /v1/invoke` endpoint according to `nelvi.service/1`. It is intended only for service API calls mediated by the Core. The service API port is not published on the host or in the public network. The permission for every method must be declared in `service.apiMethods` and also be contained in the top-level `permissions` list of the service artifact.

The provided example method `ping` demonstrates a service call and a host call through `data.set`. It is a template, not an additional Core function.

## Configuration, secrets and dependencies

Declare configuration fields under `service.configuration`, secret aliases under `service.secrets` and service dependencies under `service.serviceDependencies`. Use the existing NAR fields and rules for this. Actual secret values belong neither in `service.json` nor in the source code or the signed artifact. An administrator later binds organization secrets to the declared aliases through the central Nelvi administration.

Service-to-service calls need the existing capability `nelvi.services.invoke`. The Core checks the declared dependency, target version, API method, organization assignment and permissions on every call.

## Signatures and dependencies

`ndk sign` signs a built NAR artifact with Ed25519. `ndk verify` checks the cryptographic signature and can optionally be bound to an expected publisher key with `--public-key` and `--key-id`. `ndk validate --require-signature` rejects unsigned artifacts. A valid signature alone does not mean publisher trust; that is still decided separately by the Nelvi Core installation policy.

`ndk dependencies --source DIR --artifacts DIR` resolves the dependencies declared in `nar.ServiceDependency` against local `.nservice` artifacts. Version information is matched exactly. API methods and the permissions required on both sides are checked by the canonical NAR bundle validator; the NDK keeps no copy of its own of these rules.

## Runtime and installation

The NDK creates the `.nservice` artifact. The existing Nelvi Service Controller still takes care of the runtime-specific image build, container start, health check and lifecycle. A successful NDK build is no statement that a service has already been installed, configured or live-tested in a real Nelvi installation.
