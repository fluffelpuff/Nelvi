# Nelvi 1.0.0 — Full LLM Context

Generated from canonical Nelvi 1.0.0 technical documentation. Read `AI_INSTRUCTIONS.md` for binding rules; this combined file is a convenience copy, not a separate API authority.


---

<!-- SOURCE: docs/README.md -->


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


---

<!-- SOURCE: docs/WORKSPACE.md -->


**English** · [Deutsch](WORKSPACE.de.md) · [简体中文](WORKSPACE.zh-CN.md)

# Nelvi Workspace 1.0.0

Nelvi Workspace has several independent display modes on top of shared, unchanged app runtime, organization and session services. The respective view changes no Core permission.

## Desktop Mode

The existing desktop user interface with freely movable and overlapping windows, taskbar, app menu and the familiar window actions stays unchanged. The display mode is **not** chosen in the desktop top bar.

On tablets, the same Desktop Mode adapts the controls automatically to the last actual finger or mouse interaction. On smartphones (up to and including 640 CSS pixels), Desktop Mode is shown as a mobile launcher. The launcher is not a separate workspace mode.

## Single App View

Single App View is an **independent workspace surface**. The administrator of the current organization sets an app ID. Only the windows of that app are shown, without freely selectable apps, classic desktop taskbar or app switcher. If the assigned app is not available in the user's app catalog, which is filtered on the server, an error message appears instead; Nelvi starts no alternative application.

The small Single App top bar allows changing the theme, signing out and opening a **settings modal**. In this view, settings open no additional desktop window. When the mode changes, existing app instances and their recovery data are kept in principle; the affected application is not restarted only because of the display. The desktop geometry is not overwritten by the Single App display.

## Organization-controlled display modes

In **Settings → General**, an authorized organization administrator sets the following values:

- **Default mode:** default for users without a choice of their own.
- **Allowed modes:** which views users may optionally choose (Desktop Mode, Single App View, Tab Mode, Sidebar Mode or released combinations).
- **App ID for Single App View:** an application currently available to the administrator; the app catalog still checks the individual release for every user.

By default only Desktop Mode is enabled. The organization defaults are stored in the Go Core and sent to the signed-in user with `settings.get`. Only if several modes are allowed does a personal mode selection appear in the user settings. Invalid, outdated or previously stored alternatives have no effect. Policy changes are reported to signed-in clients per organization.

The reserved workspace settings cannot be bypassed through the generic settings key/value write path. The backend checks the policy, the administrator role and the app assignment. These display limits do not replace the normal API, NAR and organization permissions.

## Tab Mode

Tab Mode is an independent workspace surface with a tab bar instead of a desktop taskbar and freely movable windows. Users can open several currently released applications through "Apps", switch between their running windows and close tabs. When closing app tabs, the existing protection for unsaved changes still applies. An app is opened only through the app catalog that is already filtered by organization and user; existing permissions are not bypassed.

The app instances and their programs keep running unchanged when the display mode changes. Stored desktop window geometries are kept. On narrow screens the tab bar scrolls horizontally; the desktop launcher is not shown in Tab Mode.

The organization administrator can set Tab Mode as default or as an allowed alternative. If it is not released, it is not offered and the Core does not accept it either. Settings open as a regular app in Tab Mode.

## Sidebar Mode

Sidebar Mode is an **independent workspace surface** with a fixed app navigation on the left, a search field and a central application area. The operating concept follows a clear, permanently visible navigation, as known from web-based collaboration platforms. It is not a second desktop taskbar. A slim top bar offers theme changes, settings and sign-out. On narrow displays, the navigation becomes a collapsible sidebar.

The navigation lists only apps from the authenticated Nelvi catalog filtered by organization. Instances that are already open are focused instead of creating new ones by default. Terminal and app windows keep their state; Desktop Mode window sizes are not overwritten when switching. The normal NAR, user and organization rights apply unchanged. The organization administrator can enable Sidebar Mode as default or as a released alternative.

## Dashboard Mode

Dashboard Mode is an independent workspace surface with a configurable start area. The widgets **Apps**, **Active applications**, **Clock** and **Account** can be arranged and enabled. A started app window takes up the central area and can be left again through the dashboard navigation. Desktop window geometries stay stored and are not overwritten.

## Architecture and usability

The app instances stay in a shared, permanently mounted Angular host. The visual surfaces **Single App**, **Tabs**, **Sidebar** and **Dashboard** have separate SCSS modules, while mobile safe areas and input profiles are managed together. In Single App View, the window manager also limits focus and interaction to the app ID from the organization policy. Windows that are not allowed are kept for a later return to the desktop, but are **inert** and hidden from assistive technologies. When leaving Single App, the previously focused window is selected again where possible.

For tablet input, dragging and resizing are tracked by the respective pointer ID; additional fingers do not end another gesture. A `pointercancel` resets aborted geometry changes. These changes are pure UI safeguards; the actual app authorization still takes place in the Core.

## Technical limits

A successful source and Go test proves neither a complete browser end-to-end test nor a successful Angular or Docker production build. Such checks must be accepted separately. The mobile view still runs in a web browser; native operating system gestures are not fully under Nelvi's control.


---

<!-- SOURCE: docs/TECHNICAL-SPECIFICATIONS.md -->


**English** · [Deutsch](TECHNICAL-SPECIFICATIONS.de.md) · [简体中文](TECHNICAL-SPECIFICATIONS.zh-CN.md)

# Nelvi 1.0.0 – Technical interfaces

The following documents are the **authoritative public technical documentation for Nelvi 1.0.0**. They describe implemented interfaces, not future functions. The documentation contract detects changes to the machine-checkable catalogs.

| Topic | Specification |
| --- | --- |
| Package format, source manifest and build | [NAR and NDK](NAR.md) |
| User interface and logic of apps | [Nexa](NEXA.md) |
| Core RPC, app callability and errors | [App API](APP-API.md) |
| Hierarchical tenant assignment | [Organizations](ORGANIZATIONS.md) |
| Permissions and security boundaries | [Permissions](PERMISSIONS.md) |

## Limits of validity

- Documented function names guarantee **no** individual permission. The server checks every request in the specific user, app and organization context.
- A package that built successfully or validated syntactically is not yet evidence of a faultless window start or of the complete execution of all handlers.
- The NDK source manifest (`app.json`), the binary artifact (NAR) and the Nexa program are three different layers; their fields must not be mixed.
- Existing technical documents outside the public area are source material for checks, but **not the guaranteed 1.0.0 interface**.

This documentation is still a release draft; final publication requires the checks under [Release approval](RELEASE.md).


---

<!-- SOURCE: docs/NAR.md -->


**English** · [Deutsch](NAR.de.md) · [简体中文](NAR.zh-CN.md)

# Nelvi 1.0.0 – NAR package format and source manifest

## Two levels

**`app.json` is only the NDK source manifest** (`schema: "nelvi.app-source/v1"`). It is not delivered to Nelvi OS as JSON. `ndk build` turns the project folder into a **single canonically encoded CBOR artifact**. The resources are embedded in the document and referenced through resource IDs, not through file paths.

## Supported NAR formats

<!-- BEGIN GENERATED:NAR-FORMATS -->
| File extension | NAR format |
| --- | --- |
| `.napp` | `nelvi.app` |
| `.nservice` | `nelvi.service` |
| `.naddon` | `nelvi.addon` |
| `.nbundle` | `nelvi.bundle` |
<!-- END GENERATED:NAR-FORMATS -->

## NDK source manifest (`app.json`)

<!-- BEGIN GENERATED:APP-MANIFEST-FIELDS -->
| JSON field | Go type | Optional when serialized |
| --- | --- | --- |
| `type` | `string` | yes |
| `native` | `*nar.NativeAppSpec` | yes |
| `nativeBuild` | `*NativeBuildSource` | yes |
| `nativeInstall` | `*nar.NativeInstallSpec` | yes |
| `iconFile` | `string` | yes |
| `schema` | `string` | no |
| `id` | `string` | no |
| `name` | `string` | no |
| `version` | `string` | no |
| `publisher` | `string` | no |
| `description` | `string` | no |
| `icon` | `string` | no |
| `entry` | `string` | no |
| `launchPermission` | `string` | no |
| `permissions` | `[]string` | no |
| `singleInstance` | `bool` | no |
| `guestAccess` | `bool` | yes |
| `targets` | `[]string` | yes |
| `delivery` | `string` | yes |
| `defaultLocale` | `string` | yes |
| `locales` | `map[string]string` | yes |
| `windows` | `[]WindowDefinition` | no |
| `fileAssociations` | `[]nar.FileAssociation` | yes |
| `pickFileOnLaunch` | `bool` | yes |
| `oauthIntegrations` | `[]nar.OAuthIntegration` | yes |
| `serviceDependencies` | `[]nar.ServiceDependency` | yes |
<!-- END GENERATED:APP-MANIFEST-FIELDS -->

### Native Linux APK packages (runtime v2, DEV)

`nativeInstall` is a top-level declaration in `app.json` and in the canonical
signed NAR app payload. Retain `type: "native-linux"`, workspace-only launch
permissions, a single initial window and the existing `native` resource,
network and persistence requests. Omit `native.image`, `native.imageId` and
`nativeBuild`. Example fragment (illustrative Firefox request, not an actual
approved publisher artifact or a tested package closure):

```json
{
  "nativeInstall": {
    "baseContract": "nelvi.native-runtime/v2",
    "distribution": "alpine:3.22",
    "repositories": ["main", "community"],
    "packages": ["firefox"],
    "launcher": ["/usr/bin/firefox"]
  }
}
```

Repository values are logical identifiers, not URLs or trust anchors. Package
values are plain names, not shell fragments, flags or dependency expressions.
The launcher is an argv array rooted at a guest `/usr/bin/<executable>`; it is
not a host path or shell command. No arbitrary OCI, mount, device, capability
or hook fields are accepted. Unknown fields fail validation. Bounds: at most
16 repositories, 64 package names, 32 argv elements, 4096 bytes per argument.
The existing NAR Ed25519 signature covers the declaration. `ndk validate`,
`build`, `inspect`, `sign` and `verify` use the shared Go contract. Cryptographic
verification is not publisher approval or APK repository approval.

The canonical trusted resolver still needs to bind the approved repository
keys, exact signed index snapshots, complete dependency closure, architecture,
package digests, runtime base and artifact identity to the P4 revision. Until
that resolver and installation integration exist, Core/store installation of
v2 packages is deliberately rejected; no v1 Docker-image fallback is allowed.
Existing v1 packages retain their original contract until the planned cutover.
No claim of real Firefox compatibility or availability is made by this example.

### Native Linux build packages

In the source manifest, native Linux apps can declare `nativeBuild` instead of a reference to an external
OCI image. The NDK takes the exact runtime release,
the fixed Debian snapshot, the package names and the limited launcher and
configuration files into the canonical, signed NAR resource `native.build`.
The `nelvi-native-build:` reference formed from it denotes the build instructions,
not a finished OCI image. The managed controller creates the image on its
Docker engine during installation; only the checked result gets a
binding OCI image ID in the existing image registry. The existing
publisher trust check stays binding. Arbitrary Dockerfiles or
host build options are not part of this contract. The external, digest-bound
registry reference stays supported as an alternative. The actual host acceptance
of the build path is not yet complete.

### Personal OAuth2 integrations

```json
"oauthIntegrations": [
  { "provider": "example", "scopes": ["files.read"],
    "registration": {
      "name": "Example Account",
      "authorizationEndpoint": "https://identity.example.org/authorize",
      "tokenEndpoint": "https://identity.example.org/token",
      "registrationEndpoint": "https://identity.example.org/register",
      "allowedOrigins": ["https://api.example.org"]
    }
  }
]
```

`registration` is an optional non-secret, publisher-declared RFC 7591 provider
registration descriptor. It may also contain `issuer` and `jwksUri` for OIDC.
Alternatively, an OIDC provider may declare `discoverRegistration: true` and
a pinned `issuer` instead of `registrationEndpoint`; Nelvi reads only the
issuer's verified discovery metadata, checks pinned endpoint equality and
requires the RFC 7591 registration endpoint to match the authorization origin.
When the provider does not advertise an RFC 7591 endpoint, Nelvi reports
`registration_unsupported` and does not guess a client ID. This is not a
substitute for provider-specific or hosted-app approval.

If the provider supports public dynamic registration, Nelvi validates the NAR,
creates the provider through its **existing encrypted provider store**, obtains
the provider-issued OAuth client credentials and binds the callback to the
current Workspace host. Neither the administrator nor the user enters IDs.
Reinstallation is idempotent; new scopes or changed endpoints require renewed
installation approval. The app declares `nelvi.oauth2.connect` and optionally
`nelvi.oauth2.request` but neither may be a `launchPermission`. Approval of an
installed NAR grants those OAuth operations only to that app for eligible users,
not globally. The user consents at the external provider when signing in.
Providers without permitted automatic registration cannot be made ready by
Nelvi alone; the Core reports the dependency instead of fabricating success.

The installation preview shows the OAuth requirements for every app in the package.
It is available for local packages and in the App Store. The confirmation
applies to the checked package file and the installed predecessor.
Updates with changed OAuth requirements use this preview. Releases with unchanged requirements keep valid personal
connections. Disabled and removed apps cannot use the connections.

### Target platform of a signed app package

New app packages can set their execution environment explicitly in `app.json` with `"targets": ["workspace"]`,
`"targets": ["compose"]` or `"targets": ["workspace", "compose"]`.
The NDK includes this property
in the **canonically signed NAR data**. The Core enforces the choice when
producing the Workspace catalog and releasing resources, and when publishing Compose apps
and checking grants.

Existing packages **without `targets`** keep their previous compatibility;
the new property is not added to them afterwards. `targets`
grants **no** public access: that additionally requires
`guestAccess: true` from the developer, `guestAllowed: true` from the website administrator,
an active publication and the signed app. Programs of
public guests stay local only. The Core still checks all
sessions and permissions. The target `compose` provides no Workspace rights.

An app project can be created like this, for example:

```sh
ndk create --id org.example.demo --name "Demo" demo
cd demo
ndk validate .
ndk build
ndk validate dist/org.example.demo.napp
```

The project contains the Nexa sources (`.nxsh`) as normal files. The build compiles the `entry` file together with the other sources of its folder and embeds the program as resource `ui.main` of type `nexa`. All declared windows use this program; the NAR runtime format knows a UI resource ID of its own per window.

The manifest must contain at least one window; in the validated NAR app document, at least one must be marked as `initial`. Every window references an embedded Nexa program.

### `.nservice`: container execution contract, configuration and secrets

Existing services without `execution` stay in the previous `callback` format. New container services declare `execution: "container"`, a supported runtime identifier and an embedded entry point. `container.files` maps embedded NAR resources to safe relative paths under `/app`. Start arguments are passed as an argument list; no shell command is assembled. The contract covers `protocol: "nelvi.service/1"`, a process health check and resource limits.

**Network is blocked for services by default.** The container contract accepts only `networkPolicy: "core-only"`; external and freely definable peer network rules are rejected. `nelvi.files.use` is the narrowly limited exception for the existing File Service data path, as described below. Container services must not declare any `nelvi.network.*` permissions. The Core refuses `network.request` for service processes and service-owned workers; it is no internet proxy.

The service controller uses an explicitly configured local Docker Unix socket. The currently supported Docker Engine must be at least version 28. The expected daemon identifier can be pinned; the production Compose configuration requires this pin. **The selected Docker Engine must be the same engine on which the Core and the service containers run**, because the controller manages Core containers and the related networks within exactly this engine. A dedicated Docker Engine is recommended for production installations. How it is provided is a deployment matter: directly on a host, in a VM, in an LXC or in another suitable environment. Fedora and LXC are no prerequisite and not part of the Nelvi product standard. A remote Docker daemon is not supported yet in this build; an authenticated NService Node Agent is planned for that later.

Every service instance gets an internal Docker network of its own with an isolated gateway. By default only this instance and the Core are connected. If a service also declares `nelvi.files.use`, only the existing Nelvi File Service is added as a further peer to exactly this network. Other service networks are not shared, the controller itself is not connected to them, and the Core does not route between its network interfaces. Service containers get no published ports, no Docker socket, no host mounts and no additional Linux capabilities. The controller builds images offline and does not download base images; administrators must provide approved runtime images locally beforehand.

The service gets `NELVI_CORE_URL` with the fixed endpoint `http://nelvi-core:8080/_nelvi/internal/services/host-call` and a cryptographically random `NELVI_SERVICE_TOKEN` issued per service instance. The Core authenticates this token against the active service instance and performs calls only through the internal host bridge.

Container services can declare a typed, organization-related `configuration`. Supported types are `string`, `integer`, `number` and `boolean`; string fields can define `enum` and `maxLength`. Required fields and default values are validated when saving and reading. Configuration values are stored separately from the normal service data. Sensitive values such as passwords, tokens or API keys do not belong in `configuration`. Missing required fields are reported by the admin RPC as `missingRequired`; with an incomplete configuration the service gets an error from `config.get`, but in this build the service start is not yet blocked automatically.

Secrets are declared as named aliases under `service.secrets`. The signed NAR contains only alias, description and required flag, never the actual secret reference or the value. After installation, an organization administrator binds an alias to a secret of the active organization. In this build only `organization` secrets are released for this; system, bundle and add-on secrets are not passed on to container services. The service can resolve only a declared alias through the internal host call `secrets.resolve`. On every retrieval, the Core checks the service instance, the organization, the alias and the current secret assignment. By default the call returns UTF-8 text; with `encoding: "base64"`, binary secret values can be transferred without loss. Invalid UTF-8 is not replaced silently. The plain text is not returned through a Workspace or WebSocket RPC. In this build, `required` does not yet prevent the start of the service instance automatically; the binding RPC reports missing required aliases through `missingRequired`, and `secrets.resolve` returns an error for an unbound alias.

The related service host calls are `config.get` and `secrets.resolve`. Administrators manage values through `nar.services.config.get`, `nar.services.config.set`, `nar.services.secrets.bindings` and `nar.services.secrets.bind`. `config.set` replaces the complete configuration object; for administrators, `config.get` reports missing required fields through `missingRequired` and outdated or invalid values through `invalidKeys`. Normal generic settings RPCs must not read or change the reserved service configuration and secret binding namespaces.

The central administration of NService is in the existing [Admin Center](NSERVICE-ADMINISTRATION.md). Background management shows only activities and operating states; it is no second service control surface.

For creating your own `.nservice` source projects, the NDK project templates and the provided language SDKs, see [NService development with the NDK](NSERVICE-DEVELOPMENT.md). For the service runtime part, the NDK uses the canonical `nar.ServiceSpec` directly; only the mapping of local source files to NAR resources is build-specific project metadata.

With the permission `nelvi.files.use` declared at the top level of the NAR document, container services can also use the existing virtual Nelvi File Service. This permission is intended for container services with organization scope. It is in the top-level field `permissions` of the NAR document, not inside the `service` object. No separate service file storage is created for this: service files are in the existing `bundle` scope of the related NAR bundle and are subject to its existing organization and bundle storage quota. The service and the apps of the same bundle thus use the same bundle file area. The stored paths stay separate per organization; the existing bundle quota calculation is reused unchanged. Paths are given relative to the bundle root. Supported host calls are `files.roots`, `files.list`, `files.stat`, `files.folder.create`, `files.upload.create`, `files.download.create`, `files.move`, `files.delete`, `files.versions.list` and `files.versions.restore`. ACL shares and other bundle file areas are not released through the service bridge.

Binary data does not go through the JSON host call: `files.upload.create` and `files.download.create` return the short-lived Nelvi transfer tickets already issued by the Core. The service then transfers the bytes through `NELVI_FILE_SERVICE_URL` directly to the existing File Service data path (`/_nelvi/internal/files/upload` or `/_nelvi/internal/files/download`) and uses the header `Authorization: NelviFile <token>`. The public browser data path stays separate; service tickets are accepted only on the internal path. For delegated user access, the File Service also checks the original Workspace session and its current access authorization. The File Service checks the ticket and uses the same metadata, blob, quota and version stores as the Workspace and apps. The service combines the returned relative URL with `NELVI_FILE_SERVICE_URL` and sends the ticket header; the bytes are not pushed base64-encoded through the host bridge. Transfer tokens must not be logged or stored permanently. Without `nelvi.files.use`, neither is the File Service endpoint passed to the container nor is the File Service added to its isolated network.

App service RPC is already implemented: an app declares the service and the allowed API methods in `app.serviceDependencies`. On every call, the Core checks the active organization assignment, the exact service version, the permissions declared on both sides and the user permission. Public Compose guest apps must not call NService containers.

Container services can use the same `ServiceDependency` declaration under `service.serviceDependencies`. This introduces no second RPC protocol: the calling service uses the existing internal host call `services.invoke`, and the Core uses the same `nelvi.service/1` invoke contract as for app service RPC. The calling service must also declare `nelvi.services.invoke` in `permissions`. Every dependency names `serviceId`, optionally an exact `version`, and the allowed `methods`. For every method, the calling and the called service must declare the permission required by `apiMethods`. On every call, the Core checks the active organization context, the installed target version, the running target instance and the scope assignment. The target service must already be started by the existing service runtime and be healthy; a call starts no containers itself. Self-dependencies and cyclic dependency paths are rejected. The call context metadata contains the calling service and instance ID and the organization and user context, but never the host-call token. `nelvi.services.invoke` is a service capability and does not replace a user permission for app service RPC.

**Workspace invocation authority.** Core-issued interactive invocations carry an opaque, short-lived credential in the internal `X-Nelvi-Service-Invocation` header. The generated Go, Node.js, Python and PHP SDKs automatically use it for host calls within the handler (Go handlers must propagate their provided context). The credential is bound to the target service instance generation and is revoked when the invocation ends. Core revalidates the original Workspace session, organization, domain or administrator admission, app access and the API permission chain. Nested service calls inherit and extend the same authority; delegated worker jobs persist the permission chain without persisting the credential. Service-owned transfer tickets created by the handler retain the original Workspace session and permission chain. Autonomous lifecycle work outside an invocation continues to use the independent instance credential. Custom SDKs must forward the invocation credential as the Bearer token on the existing host-call endpoint, never copy it into results, log it or fall back to the instance credential if a delegated call is rejected. This does not turn independent organization services into user-sandboxed code.

Example of service-to-service dependencies in the `.nservice` manifest:

```json
{
  "permissions": ["nelvi.services.invoke", "com.example.store.invoke"],
  "service": {
    "serviceDependencies": [
      { "serviceId": "com.example.store", "version": "1.0.0", "methods": ["put", "get"] }
    ]
  }
}
```

Example of the `service` part of a container service (the `resource` IDs must point to resources in the same `.nservice`):

```json
{
  "execution": "container",
  "runtime": "go",
  "entry": "service.main",
  "memoryMb": 256,
  "cpuMillis": 750,
  "pidsLimit": 96,
  "configuration": [
    { "key": "smtp.host", "type": "string", "description": "SMTP server", "required": true, "maxLength": 255 },
    { "key": "smtp.port", "type": "integer", "default": 587 },
    { "key": "smtp.encryption", "type": "string", "default": "starttls", "enum": ["starttls", "tls"] }
  ],
  "secrets": [
    { "id": "smtp.password", "description": "SMTP account password", "required": true }
  ],
  "container": {
    "protocol": "nelvi.service/1",
    "networkPolicy": "core-only",
    "files": [
      { "resource": "service.main", "path": "main.go" },
      { "resource": "service.module", "path": "go.mod" }
    ],
    "args": [],
    "healthcheck": { "kind": "process", "intervalMs": 5000, "timeoutMs": 1000, "retries": 3 }
  }
}
```

Container resource limits are enforced by Docker when the service container is
created. `memoryMb` is limited to 4096 MiB; `cpuMillis` accepts 100–8000
millicores; and `pidsLimit` accepts 16–4096 processes/threads. Omitted values
use platform defaults of 128 MiB, 1000 millicores (one CPU), and 64 PIDs.
These fields are available only for `execution: "container"`; they do not
grant additional host or network capabilities.

The runtime identifier selects a registered, network-restricted image builder/runtime adapter. A package cannot request arbitrary host paths, a different network policy or an alternate Docker daemon.

## CBOR contracts and limits

The format version of the artifact is `1`. The NAR decoder accepts only the implemented canonical CBOR profile. Unknown package fields, invalid resource references or SHA-256 resource checksums that do not match are rejected. The file extension must match the `format`.

The current upper limits from the Go validation are:

<!-- BEGIN GENERATED:NAR-LIMITS -->
| Go constant | Value (Go expression) |
| --- | --- |
| `MaxArtifactBytes` | `256 * 1024 * 1024` |
| `MaxResourceBytes` | `64 * 1024 * 1024` |
| `MaxResources` | `4096` |
| `MaxComponents` | `1024` |
<!-- END GENERATED:NAR-LIMITS -->

## Signatures, trust and installation

NAR supports Ed25519 package signatures. A **valid signature proves that the package is unchanged relative to the key used, not that the key is trustworthy**. Repository trust, administrative installation rights and organization assignments are checked separately.

The NDK CLI contains `create`, `build`, `package`, `validate`, `inspect`, `dev`, `keygen`, `sign`, `doctor` and `version`. `ndk dev` creates new artifacts after file changes; it does not start a complete local Nelvi UI runtime.

Source reference (internal monorepo): `src/backend/internal/nar/model.go`, `src/backend/internal/nar/document.go`, `src/backend/internal/narsource/app.go`, `ndk/internal/cli/cli.go`.

## Compose visitor capabilities

The signed target `app.targets` with `compose` only allows execution in Compose, **not automatically access to the Core**. For an authenticated public Compose app, the visitor must sign in with a valid IAM account; the Core also checks the published host/page/slot binding, the organization assignment, `launchPermission` and the signed app permissions. The app of a signed-in visitor can use only `entities.get`, `entities.query`, `entities.create`, `entities.update` and `entities.delete`. Every entity type needs the matching operation permission declared in the NAR and assigned to the visitor; writing requires `idempotencyKey`, updates and deletions also `expectedRevision`. Individual customer or owner data needs separate server-side record rules. Apps of anonymous guests still have no Core access.

#### Native Runtime v2 graphical bootstrap packages (DEV 26.12.0.26120122)

Declare application package roots, not the Runtime's graphical bootstrap.
The canonical Alpine 3.22 manager adds its fixed `bash`, `busybox`,
`busybox-binsh`, `dbus`, `sway` and `wayvnc` roots to the offline solver.
The signed app root list is unchanged, and the complete resolved package set
remains verified against the signed indexes and installed inventory. Declare
`main` and `community` as logical repository IDs for graphical v2 apps;
repository URLs, keys and authorization remain deployment-owned. The manager
never adds an undeclared repository or skips signature verification. Missing
runtime or launcher executables/interpreters block immutable publication.


---

<!-- SOURCE: docs/NEXA.md -->


**English** · [Deutsch](NEXA.de.md) · [简体中文](NEXA.zh-CN.md)

# Nelvi 1.0.0 – Applications in Nexa

Nelvi applications and Compose pages are written in **Nexa**. User interface and logic are in one program. The Nexa compiler `nexac` compiles the source files (`.nxsh`) into a program (`.nxb`), which is stored in the app (`.napp`) and runs in the client in a virtual machine of its own per window. The Core runs no application logic.

The language itself is described in the Nexa documentation. This page describes what Nelvi adds.

## Minimal example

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

The program starts with the component `Main`. Further `.nxsh` files in the folder of the entry file are compiled with it.

## What Nelvi provides

The declarations are in `src/sdk/nexa` and, in every project created with `ndk create`, under `sdk/nexa`:

- `nelvi.nxsh`: functions and events with their data types (`nelvi::Name`).
- `nelvi-ui.nxsh`: the tags of the user interface.
- `nelvi-lib.nxsh`: ready-made building blocks and helper functions, themselves written in Nexa.

The NDK references (`NEXA_API.md`, `NEXA_COMPONENTS.md`) list all functions with their Core method and permission, and all tags.

## Core functions

Every Core function calls exactly one method of the [App API](APP-API.md). The Core checks sign-in, organization and permissions on every call. A function in the program is no promise of permission: the required permissions must be in `app.json` and granted to the user.

- Calls to the Core need `await` in an `async fn`.
- `nelvi::Name(…)` ends the handler on an error. `nelvi::TryName(…)` returns the error as second value.
- Free-form values such as settings or results of background jobs arrive as JSON text.

## Windows

All windows of an app use the same program. Every window has a virtual machine and a state of its own.

The Nexa VM is a finished program from the Nexa release. The Workspace loads and checks it once in the background right after sign-in. All windows use this loaded VM, so only the window's own instance still has to start. The service worker stores the VM after the first load. A window opened before the preload has finished waits for the same load.

- `nelvi::OpenWindow(windowType, parameters)` opens a window declared in the manifest. `nelvi::LaunchParameter(name)` reads a value passed to it there.
- `nelvi::SetCommand(…)` registers a command for the command palette, menu and keyboard shortcut. When it runs, the event `CommandInvoked` arrives with the ID of the command.
- `nelvi::PickFile(…)`, `nelvi::PickFiles(…)` and `nelvi::UploadFile(…)` use the Nelvi file dialog and need `nelvi.files.use`.
- `nelvi::Translate(key, parameters)` reads a text from the app's language files. When the user changes the language, the event `LocaleChanged` arrives; an app then reads its texts again instead of restarting the window, so that input is kept.
- `nelvi::SetUnsaved(true)` reports unsaved changes of the window. Closing the window, quitting the app and signing out then ask first; after saving or discarding, the app resets the value with `false`.

Events are received by the tag `<hostEvent name="CommandInvoked" on:raised={handler} />`; the name is given without `nelvi::`.

## User interface

The tags from `nelvi-ui.nxsh` are the only visible elements. HTML, custom style sheets, DOM access and JavaScript are not available. A tag names all its properties. Lists are built with `<for>` and a row component. Display variants are available to every app; the name or ID of an app triggers no special display.

Structure and behavior follow the [desktop UX standard](DESKTOP-UX.md).

## Limits

- The virtual machine runs in the browser sandbox and knows no credentials. Free network access, browser storage and Node.js modules are not reachable.
- A program may be at most 1 MiB in size (`MaxNexaProgramBytes`).
- Nelvi limits memory, run time and calls per window.
- A program runs only if it was built for the Nexa version of the Nelvi installation. This version is in `src/nexa-release.json`. `./nelvi.sh update-nexa` fetches the newest Nexa release, takes the checksums from its `SHA256SUMS`, compiles all apps and examples with the new compiler and writes the file only afterwards. During the Nexa beta the tag carries the label and the files keep the version, for example tag `v1.0.0-beta.2` with `nexa-1.0.0-…` files; `nexa-release.json` records both. A Nexa update therefore always comes with a new Nelvi version.
- `ndk validate` compiles the program and checks the permissions of its functions. The behavior of the app must be tested in Nelvi.

Source reference (internal monorepo): `src/sdk/nexa`, `src/frontend/src/app/apps/nexa`, `src/backend/internal/narsource/nexa.go`.


---

<!-- SOURCE: docs/APP-API.md -->


**English** · [Deutsch](APP-API.de.md) · [简体中文](APP-API.zh-CN.md)

# Nelvi 1.0.0 – Core API for apps

## Contract source

The Core method `system.api.describe` provides the current method description at runtime. An app may only use methods that are `appCallable`. In addition, the server checks static rights and, for `dynamicPermission`, the concrete resource and context rights. The following catalog is **no general release for all apps**.

With a separate Enterprise Workspace deployment, the Core additionally limits the method description and method execution to the respective access. Methods not permitted in the Consumer Workspace return `WORKSPACE_ADMIN_REQUIRED`, regardless of the administrator role. The other app and resource rights stay in effect.

In the Enterprise Consumer Workspace, runtime session reads, lifecycle actions and session events are limited to the caller’s own sessions in the active organization and the originally admitted verified Workspace domain, even for an administrator. The optional `accessScope` field in runtime session results is Core-assigned, opaque authority information; apps cannot supply, change or use it to authenticate. An unbound legacy runtime is not admitted on a split Enterprise ingress. Native stream attachments and runtime recovery also retain the original Workspace admission. Provider reads omit internal endpoint and metadata fields; development fixture providers and administrative provider inventory events are excluded. Administrative native installation, image preparation and finalization jobs are not exposed through consumer job methods or job events. Terminal reconnects remain bound to the original workspace host and ingress; terminal background commands and output revalidate the current domain assignment. OAuth resource streams revalidate the original Core session, domain, app authorization and connection while streaming and stop when that authority is no longer valid. Apps must handle access denials and stream cancellation without retrying through another ingress.

Interactive worker commands, NAR workers and addon-delegated worker jobs retain their Core-assigned original Workspace access scope. Consumer job reads, cancellation and job events require the same verified domain, active organization and owner. `accessScope` in job results is opaque read-only metadata, not an input or a credential. Nested worker jobs inherit the original scope. Scoped jobs and addon host calls revalidate current access; unbound interactive jobs are not admitted after an Enterprise ingress split. Autonomous service and schedule jobs retain their own service authority.

An app calls methods through the functions from [NEXA.md](NEXA.md), for example:

```text
SystemInfoView info = await nelvi::SystemInfo();
```

The respective method, its data model, the organization and all required permissions must actually exist. The catalog contains method flags, but not all method-specific parameter and response schemas. These must be checked against the respective schema registrations or the runtime description.

## Nested IAM groups

Group creation and update (`groups.create`, `groups.update`, `organizations.groups.create`, `organizations.groups.update`) accept `memberGroupIds` (optional array of same-scope group IDs). Omission preserves links on update; an empty array removes them. Responses expose these direct links. Membership of a child implies membership of its parents, transitively. Cycles, unknown and cross-organization groups and built-in groups as children are rejected. Only platform-root administrators can change global/root links. Global administrative ingress evaluates current effective global membership for human accounts; organization-only membership cannot grant it. Management assignment lists contain direct assignments, while session identity and authorization contain resolved groups and effective role. `assignedRole` identifies the persisted role when admin authority is resolved. Do not copy effective session groups into editable direct assignments.

## Error form

Errors are reported back in a structured way through the Nelvi protocol, for example with `code`, `message`, `category`, `retryable` and `details`. Clients must expect permission errors, invalid parameters and unavailable resources; do not treat error responses as empty successful results.

## App-callable Core methods

The table comes from `src/backend/internal/server/method_registry.go`. "Dynamic check" means an additional context- or resource-related server check. The table is compared against the registry on every complete documentation check.

<!-- BEGIN GENERATED:CORE-APP-METHODS -->
| Method (`appCallable`) | Read-only | Dynamic check | Static permissions |
| --- | --- | --- | --- |
| `addons.audit.list` | yes | no | `nelvi.addons.read`, `nelvi.audit.read` |
| `addons.health` | yes | no | `nelvi.addons.read` |
| `addons.status` | yes | no | `nelvi.addons.read` |
| `apps.catalog` | yes | no | — |
| `apps.services.invoke` | no | yes | — |
| `apps.services.prepare` | no | yes | — |
| `audit.commands.list` | yes | no | `nelvi.audit.read` |
| `auth.oauth2.connection.disconnect` | no | no | `nelvi.oauth2.connect` |
| `auth.oauth2.connection.open` | no | no | `nelvi.oauth2.connect` |
| `auth.oauth2.connection.request` | no | no | `nelvi.oauth2.request` |
| `auth.oauth2.connection.start` | no | no | `nelvi.oauth2.connect` |
| `auth.oauth2.connection.stream` | no | no | `nelvi.oauth2.request` |
| `auth.oauth2.connections` | yes | no | `nelvi.oauth2.connect` |
| `auth.oauth2.my-connections` | yes | no | `nelvi.settings.read` |
| `auth.oauth2.my-disconnect` | no | no | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.delete` | no | no | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.list` | yes | no | `nelvi.settings.read` |
| `auth.oauth2.providers.manage.save` | no | no | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.subject.bind` | no | no | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.subject.unbind` | no | no | `nelvi.settings.write` |
| `background.status` | yes | no | `nelvi.background.read` |
| `bundles.disable` | no | no | `nelvi.bundles.manage` |
| `bundles.enable` | no | no | `nelvi.bundles.manage` |
| `bundles.install` | no | no | `nelvi.bundles.manage` |
| `bundles.list` | yes | no | `nelvi.bundles.read` |
| `bundles.prepare` | no | no | `nelvi.bundles.manage`, `nelvi.files.use` |
| `bundles.rollback` | no | no | `nelvi.bundles.manage` |
| `bundles.uninstall` | no | no | `nelvi.bundles.manage` |
| `commands.execute` | no | yes | — |
| `compose.domains.bind` | no | no | `nelvi.organizations.manage` |
| `compose.domains.list` | yes | no | `nelvi.organizations.manage` |
| `compose.domains.remove` | no | no | `nelvi.organizations.manage` |
| `compose.pages.archive` | no | no | `nelvi.organizations.manage` |
| `compose.pages.create` | no | no | `nelvi.organizations.manage` |
| `compose.pages.get` | yes | no | `nelvi.organizations.read` |
| `compose.pages.list` | yes | no | `nelvi.organizations.read` |
| `compose.pages.revisions` | yes | no | `nelvi.organizations.read` |
| `compose.pages.seo.update` | no | no | `nelvi.organizations.manage` |
| `compose.pages.update` | no | no | `nelvi.organizations.manage` |
| `compose.publications.list` | yes | no | `nelvi.organizations.manage` |
| `compose.publications.publish` | no | no | `nelvi.organizations.manage` |
| `compose.publications.restore` | no | no | `nelvi.organizations.manage` |
| `compose.publications.unpublish` | no | no | `nelvi.organizations.manage` |
| `compose.sites.archive` | no | no | `nelvi.organizations.manage` |
| `compose.sites.chrome.update` | no | no | `nelvi.organizations.manage` |
| `compose.sites.create` | no | no | `nelvi.organizations.manage` |
| `compose.sites.get` | yes | no | `nelvi.organizations.read` |
| `compose.sites.list` | yes | no | `nelvi.organizations.read` |
| `compose.sites.media.update` | no | no | `nelvi.organizations.manage` |
| `compose.sites.project.assign` | no | no | `nelvi.organizations.manage` |
| `compose.sites.templates.resolve` | yes | no | `nelvi.organizations.read` |
| `compose.sites.templates.update` | no | no | `nelvi.organizations.manage` |
| `compose.sites.theme.update` | no | no | `nelvi.organizations.manage` |
| `compose.sites.update` | no | no | `nelvi.organizations.manage` |
| `compose.submissions.delete` | no | no | `nelvi.organizations.manage` |
| `compose.submissions.list` | yes | no | `nelvi.organizations.manage` |
| `compose.templates.libraries.list` | yes | no | `nelvi.organizations.read` |
| `compose.templates.libraries.update` | no | no | `nelvi.organizations.manage` |
| `compose.templates.projects.create` | no | no | `nelvi.organizations.manage` |
| `compose.templates.revisions.list` | yes | no | `nelvi.organizations.read` |
| `compose.templates.revisions.restore` | no | no | `nelvi.organizations.manage` |
| `entities.create` | no | yes | — |
| `entities.delete` | no | yes | — |
| `entities.get` | yes | yes | — |
| `entities.query` | yes | yes | — |
| `entities.update` | no | yes | — |
| `files.archive.list` | yes | yes | — |
| `files.copy` | no | yes | — |
| `files.delete` | no | yes | — |
| `files.download.create` | no | yes | — |
| `files.folder.create` | no | yes | — |
| `files.grants.set` | no | yes | — |
| `files.list` | yes | yes | — |
| `files.move` | no | yes | — |
| `files.quota` | yes | no | `nelvi.files.use` |
| `files.roots` | yes | yes | — |
| `files.shared.children` | yes | yes | — |
| `files.shares.set` | no | yes | — |
| `files.shares.targets` | yes | yes | — |
| `files.stat` | yes | yes | — |
| `files.status` | yes | yes | — |
| `files.upload.create` | no | yes | — |
| `files.versions.list` | yes | yes | — |
| `files.versions.restore` | no | yes | — |
| `groups.create` | no | no | `nelvi.groups.manage` |
| `groups.delete` | no | no | `nelvi.groups.manage` |
| `groups.list` | yes | no | `nelvi.groups.manage` |
| `groups.update` | no | no | `nelvi.groups.manage` |
| `jobs.cancel` | no | yes | — |
| `jobs.clear-terminal` | no | no | `nelvi.jobs.manage` |
| `jobs.get` | yes | yes | — |
| `jobs.list` | yes | no | `nelvi.jobs.read` |
| `jobs.remove` | no | no | `nelvi.jobs.manage` |
| `jobs.retry` | no | no | `nelvi.jobs.manage` |
| `jobs.status` | yes | no | `nelvi.jobs.read` |
| `nar.addons.api.call` | no | yes | — |
| `nar.addons.command.execute` | no | yes | — |
| `nar.addons.list` | yes | no | `nelvi.addons.read` |
| `nar.artifacts.capabilities` | yes | no | `nelvi.bundles.read` |
| `nar.artifacts.inspect` | yes | no | `nelvi.bundles.manage`, `nelvi.files.use` |
| `nar.artifacts.install` | no | no | `nelvi.bundles.manage`, `nelvi.files.use` |
| `nar.bundles.disable` | no | no | `nelvi.bundles.manage` |
| `nar.bundles.enable` | no | no | `nelvi.bundles.manage` |
| `nar.bundles.install` | no | no | `nelvi.bundles.manage`, `nelvi.files.use` |
| `nar.bundles.list` | yes | no | `nelvi.bundles.read` |
| `nar.bundles.uninstall` | no | no | `nelvi.bundles.manage` |
| `nar.components.list` | yes | no | `nelvi.bundles.read` |
| `nar.event-subscriptions.list` | yes | no | `nelvi.background.read` |
| `nar.inbox.inspect` | yes | no | `nelvi.bundles.manage` |
| `nar.inbox.install` | no | no | `nelvi.bundles.manage` |
| `nar.inbox.list` | yes | no | `nelvi.bundles.manage` |
| `nar.installations.diagnose` | yes | no | `nelvi.bundles.read` |
| `nar.installations.disable` | no | no | `nelvi.bundles.manage` |
| `nar.installations.enable` | no | no | `nelvi.bundles.manage` |
| `nar.installations.get` | yes | no | `nelvi.bundles.read` |
| `nar.installations.list` | yes | no | `nelvi.bundles.read` |
| `nar.installations.rollback` | no | no | `nelvi.bundles.manage` |
| `nar.installations.uninstall` | no | no | `nelvi.bundles.manage` |
| `nar.native-images.list` | yes | no | `nelvi.bundles.manage` |
| `nar.native-install-jobs.list` | yes | no | `nelvi.bundles.manage` |
| `nar.schedules.list` | yes | no | `nelvi.background.read` |
| `nar.services.config.get` | yes | no | `nelvi.organizations.read` |
| `nar.services.config.set` | no | no | `nelvi.organizations.manage` |
| `nar.services.inspect` | yes | no | `nelvi.background.read` |
| `nar.services.list` | yes | no | `nelvi.background.read` |
| `nar.services.logs` | yes | no | `nelvi.platform.manage` |
| `nar.services.restart` | no | no | `nelvi.platform.manage` |
| `nar.services.secrets.bind` | no | no | `nelvi.organizations.manage`, `nelvi.secrets.manage` |
| `nar.services.secrets.bindings` | yes | no | `nelvi.organizations.read`, `nelvi.secrets.read` |
| `nar.services.start` | no | no | `nelvi.platform.manage` |
| `nar.services.stop` | no | no | `nelvi.platform.manage` |
| `nar.workers.list` | yes | no | `nelvi.background.read` |
| `nar.workers.start` | no | yes | — |
| `network.audit.list` | yes | no | `nelvi.network.read` |
| `network.request` | no | yes | — |
| `network.status` | yes | no | `nelvi.network.read` |
| `organizations.archive` | no | no | `nelvi.organizations.manage` |
| `organizations.assignments.list` | yes | no | `nelvi.organizations.manage` |
| `organizations.branding.get` | yes | no | `nelvi.organizations.read` |
| `organizations.branding.update` | no | no | `nelvi.organizations.manage` |
| `organizations.bundles.assign` | no | no | `nelvi.organizations.manage` |
| `organizations.bundles.audience.set` | no | no | `nelvi.organizations.manage` |
| `organizations.bundles.list` | yes | no | `nelvi.organizations.read` |
| `organizations.bundles.unassign` | no | no | `nelvi.organizations.manage` |
| `organizations.create` | no | no | `nelvi.organizations.manage` |
| `organizations.delete` | no | no | `nelvi.organizations.manage` |
| `organizations.domains.access.update` | no | no | — |
| `organizations.domains.audience.options` | yes | no | — |
| `organizations.domains.available-for-compose` | yes | no | — |
| `organizations.domains.delegations.list` | yes | no | — |
| `organizations.domains.delegations.set` | no | no | — |
| `organizations.domains.delete` | no | no | — |
| `organizations.domains.list` | yes | no | — |
| `organizations.domains.save` | no | no | — |
| `organizations.domains.verify` | no | no | — |
| `organizations.groups.create` | no | no | `nelvi.organizations.manage` |
| `organizations.groups.delete` | no | no | `nelvi.organizations.manage` |
| `organizations.groups.list` | yes | no | `nelvi.organizations.read` |
| `organizations.groups.update` | no | no | `nelvi.organizations.manage` |
| `organizations.hierarchy` | yes | no | `nelvi.organizations.read` |
| `organizations.list` | yes | no | `nelvi.organizations.read` |
| `organizations.me` | yes | no | `nelvi.organizations.read` |
| `organizations.migration.report` | yes | no | `nelvi.organizations.manage` |
| `organizations.move` | no | no | `nelvi.organizations.manage` |
| `organizations.path` | yes | no | `nelvi.organizations.read` |
| `organizations.permissions.list` | yes | no | `nelvi.organizations.read` |
| `organizations.restore` | no | no | `nelvi.organizations.manage` |
| `organizations.storage.list` | yes | no | `nelvi.organizations.read` |
| `organizations.storage.set` | no | no | `nelvi.organizations.manage` |
| `organizations.update` | no | no | `nelvi.organizations.manage` |
| `organizations.users.assignment.update` | no | no | `nelvi.organizations.manage` |
| `organizations.users.create` | no | no | `nelvi.organizations.manage` |
| `organizations.users.delete` | no | no | `nelvi.organizations.manage` |
| `organizations.users.list` | yes | no | `nelvi.organizations.manage` |
| `organizations.users.password` | no | no | `nelvi.organizations.manage` |
| `organizations.users.update` | no | no | `nelvi.organizations.manage` |
| `permissions.catalog` | yes | no | `nelvi.groups.manage` |
| `registry.reload` | no | no | `nelvi.registry.reload` |
| `registry.snapshot` | yes | no | `nelvi.registry.read` |
| `repositories.add` | no | no | `nelvi.repositories.manage` |
| `repositories.catalog` | yes | no | `nelvi.repositories.read` |
| `repositories.install` | no | no | `nelvi.repositories.manage` |
| `repositories.list` | yes | no | `nelvi.repositories.read` |
| `repositories.refresh` | no | no | `nelvi.repositories.manage` |
| `repositories.remove` | no | no | `nelvi.repositories.manage` |
| `repositories.sync-status` | yes | no | `nelvi.repositories.read` |
| `repositories.trust-key` | no | no | `nelvi.repositories.manage` |
| `repositories.trust-policy` | no | no | `nelvi.repositories.manage` |
| `repositories.untrust-key` | no | no | `nelvi.repositories.manage` |
| `runtime.native.admin.action` | no | no | `nelvi.runtime.manage` |
| `runtime.native.admin.diagnostics` | yes | no | `nelvi.runtime.manage` |
| `runtime.native.admin.diagnostics.raw` | yes | no | `nelvi.runtime.manage`, `nelvi.platform.manage` |
| `runtime.native.quota.get` | yes | no | `nelvi.runtime.manage` |
| `runtime.native.quota.set` | no | no | `nelvi.runtime.manage` |
| `runtime.providers.list` | yes | no | `nelvi.runtime.use` |
| `runtime.providers.resolve` | yes | no | `nelvi.runtime.use` |
| `runtime.sessions.attach` | no | no | `nelvi.runtime.use` |
| `runtime.sessions.create` | no | no | `nelvi.runtime.use` |
| `runtime.sessions.get` | yes | no | `nelvi.runtime.use` |
| `runtime.sessions.list` | yes | no | `nelvi.runtime.use` |
| `runtime.sessions.resize` | no | no | `nelvi.runtime.use` |
| `runtime.sessions.start` | no | no | `nelvi.runtime.use` |
| `runtime.sessions.suspend` | no | no | `nelvi.runtime.use` |
| `runtime.sessions.terminate` | no | no | `nelvi.runtime.use` |
| `schemas.get` | yes | no | `nelvi.registry.read` |
| `schemas.list` | yes | no | `nelvi.registry.read` |
| `secrets.audit.list` | yes | no | `nelvi.secrets.read`, `nelvi.audit.read` |
| `secrets.create` | no | no | `nelvi.secrets.manage` |
| `secrets.delete` | no | no | `nelvi.secrets.manage` |
| `secrets.list` | yes | no | `nelvi.secrets.read` |
| `secrets.rotate` | no | no | `nelvi.secrets.manage` |
| `secrets.status` | yes | no | `nelvi.secrets.read` |
| `secrets.update` | no | no | `nelvi.secrets.manage` |
| `service-accounts.create` | no | no | `nelvi.serviceAccounts.manage` |
| `service-accounts.delete` | no | no | `nelvi.serviceAccounts.manage` |
| `service-accounts.list` | yes | no | `nelvi.serviceAccounts.manage` |
| `service-accounts.update` | no | no | `nelvi.serviceAccounts.manage` |
| `sessions.list` | yes | no | `nelvi.sessions.manage` |
| `sessions.revoke` | no | no | `nelvi.sessions.manage` |
| `sessions.revoke-all` | no | no | `nelvi.sessions.manage` |
| `settings.get` | yes | yes | — |
| `settings.update` | no | yes | — |
| `storage.accessible.list` | yes | no | `nelvi.files.use` |
| `storage.assignments.create` | no | no | `nelvi.organizations.manage` |
| `storage.assignments.list` | yes | no | `nelvi.organizations.read` |
| `storage.assignments.options` | yes | no | `nelvi.organizations.read` |
| `storage.assignments.revoke` | no | no | `nelvi.organizations.manage` |
| `storage.groups.delete` | no | no | `nelvi.organizations.manage` |
| `storage.groups.list` | yes | no | `nelvi.organizations.read` |
| `storage.groups.save` | no | no | `nelvi.organizations.manage` |
| `storage.groups.source.add` | no | no | `nelvi.organizations.manage` |
| `storage.groups.source.remove` | no | no | `nelvi.organizations.manage` |
| `storage.primary.list` | yes | no | `nelvi.organizations.read` |
| `storage.primary.set` | no | no | `nelvi.organizations.manage` |
| `storage.sources.delete` | no | no | `nelvi.organizations.manage` |
| `storage.sources.groupable` | yes | no | `nelvi.organizations.read` |
| `storage.sources.list` | yes | no | `nelvi.organizations.read` |
| `storage.sources.save` | no | no | `nelvi.organizations.manage` |
| `storage.sources.test` | no | no | `nelvi.organizations.manage` |
| `system.activity.snapshot` | yes | no | `nelvi.system.read` |
| `system.api.describe` | yes | no | — |
| `system.cluster` | yes | no | `nelvi.system.read` |
| `system.health.probe` | yes | no | `nelvi.system.read` |
| `system.info` | yes | no | `nelvi.system.read` |
| `system.observability` | yes | no | `nelvi.system.read` |
| `system.performance.snapshot` | yes | no | `nelvi.system.read` |
| `system.performance.subscribe` | yes | no | `nelvi.system.read` |
| `system.performance.unsubscribe` | yes | no | `nelvi.system.read` |
| `system.ping` | yes | no | — |
| `system.recovery` | yes | no | `nelvi.system.read` |
| `system.tests.catalog` | yes | no | `nelvi.system.read` |
| `system.tests.run` | yes | no | `nelvi.system.read` |
| `terminal.session.action.respond` | no | yes | — |
| `terminal.session.close` | no | yes | — |
| `terminal.session.open` | no | yes | — |
| `terminal.session.resize` | no | yes | — |
| `terminal.session.restore` | no | yes | — |
| `terminal.session.write` | no | yes | — |
| `tokens.create` | no | no | `nelvi.tokens.manage` |
| `tokens.list` | yes | no | `nelvi.tokens.manage` |
| `tokens.revoke` | no | no | `nelvi.tokens.manage` |
| `users.create` | no | no | `nelvi.users.manage` |
| `users.delete` | no | no | `nelvi.users.manage` |
| `users.list` | yes | no | `nelvi.users.manage` |
| `users.organization.move` | no | no | `nelvi.users.manage` |
| `users.organizations.list` | yes | no | `nelvi.users.manage` |
| `users.password` | no | no | `nelvi.users.manage` |
| `users.update` | no | no | `nelvi.users.manage` |
| `wallpapers.unsplash.search` | yes | no | `nelvi.settings.read` |
| `wallpapers.unsplash.select` | no | no | `nelvi.settings.write` |
| `wallpapers.unsplash.status` | yes | no | `nelvi.settings.read` |
<!-- END GENERATED:CORE-APP-METHODS -->

Source reference (internal monorepo): `src/backend/internal/server/method_registry.go`, `src/backend/internal/server/server.go`.

### Core release identity

`system.info` retains the `nelvi.system.read` permission. Its `releaseType` is the compiled source declaration (`DEV`, `Beta Preview`, `Beta`, or `Stable`); `buildMode` is the actual compiled mode (`DEV` or `MAIN`). The `implementation` field identifies the compiled release implementation profile selected by the source release series (for example `v1`). None is an entitlement or a runtime feature toggle. `version` and `installedVersion` identify the running Core binary. A Stable build must use MAIN. The `edition` field is the active installation edition (`basic` or `enterprise`), independent of build mode and service entitlement. Basic has exactly one organization (the existing root organization); `organizations.create` rejects additional organizations with `BASIC_ORGANIZATION_LIMIT`. `organizations.hierarchy` also returns `edition`. Edition changes are host administration operations, not app API mutations.

`nativeRuntime` is `false` while the host configuration has the experimental Native Runtime switched off; apps hide their Native Runtime surfaces then. It is a display hint, not an authorization.

### Developer Console (DEV builds only)

The Workspace Developer Console is opened from the command palette or with Ctrl+Shift+F12 by an authorized technical administrator in a Basic Workspace or Enterprise Admin Workspace. It provides Console, Network, Runtime & Apps, App Inspector, Events, Performance, Security, Storage, Commands and Build views. It inspects the active Workspace and logical component tree, not the browser DOM or arbitrary guest memory. Diagnostic records are bounded metadata; credentials, guest state values and request payloads are not included. Close the Console to release its subscriptions.

`developer.access` and `developer.logs.stream` are private Workspace methods, not app or NService APIs. They require `nelvi.system.read` and technical administrator authority, and are not registered in MAIN builds. An Enterprise Consumer Workspace cannot use these methods, even with an administrator identity. Do not add them to app permissions or use them for application diagnostics. Regular administrative diagnostics remain independent of DEV/MAIN. To change the compiled build mode, use the Host Manager, not an app setting.


---

<!-- SOURCE: docs/ORGANIZATIONS.md -->


**English** · [Deutsch](ORGANIZATIONS.de.md) · [简体中文](ORGANIZATIONS.zh-CN.md)

# Nelvi 1.0.0 – Organization and tenant model

## Direct assignment

Every human or technical identity has **exactly one direct organization assignment** (home organization). It can work in its own active organization and – with a valid release – in **subordinate** organizations. Parent, sibling and unrelated branches are not reachable automatically.

The system root has the identifier `org-default`. A system administrator whose direct assignment is there can in principle reach the subordinate organizations. The administrator status of a user with a different home organization does **not** extend that user's tenant boundary upwards.

## Active organization

The current organization is kept in the session context. The data areas of files, secrets, entities, jobs and notifications are bound to the active tenant. Access to data of another permitted subordinate organization therefore requires an explicit context switch – mere visibility in the organization tree is no global data access.

## Organization change and moving users

The direct assignment is replaced when a user is moved; there is no regular parallel multiple assignment. The move logic protects special cases of organization administrators and aligns active sessions with the new permission scope. Historical workspace sessions from previously reachable tenants are not silently carried over into another tenant.

Organization-based app visibility also depends on app installation, activation, organization assignments, audiences and launch permissions.

Source reference (internal monorepo): `src/backend/internal/store/organizations.go`, `src/backend/internal/server/organizations.go`, `src/backend/internal/server/organization_app_audience_test.go`.


---

<!-- SOURCE: docs/PERMISSIONS.md -->


**English** · [Deutsch](PERMISSIONS.de.md) · [简体中文](PERMISSIONS.zh-CN.md)

# Nelvi 1.0.0 – Permissions and security boundaries

## Several independent checks

Whether an app is visible and usable depends on the **package state**, the **organization release/audience**, the **user permissions** and the **permission of the specific API operation**. These checks are not interchangeable. Installing a package is neither its organization-wide release nor permission to make arbitrary API calls.

- The manifest names the required permissions and optionally a `launchPermission` for catalog visibility and start.
- The Core defines per method `appCallable`, optional static `permissions` and, where needed, `dynamicPermission`.
- Dynamic methods (for example `entities.*`, `files.*` and `settings.*`) also check the resource and the tenant context.
- The tenant boundary stays limited to the direct organization and its permitted descendants. A management right that sounds global gives no automatic access to other tenant branches.

## Service capabilities

`nelvi.services.invoke` is a declarative capability for container services. It only allows calls to the API methods released in the service's own `service.serviceDependencies` manifest, through the existing NService host bridge. The Core also checks the API permission on both sides, the service version, the organization assignment and runtime readiness. This capability is not a user permission and grants apps or signed-in users no additional RPC access.

## Package trust

NAR signatures use Ed25519. A successful cryptographic signature check does **not** mean that a particular Nelvi installation trusts the issuer. An authorized administrator must observe installation and trust policies separately.

## Nexa

A program reaches only the functions and tags that Nelvi provides; browser and Node APIs are not available. This boundary complements, but does **not** replace, server-side authorization.

## Diagnostics and release

The NDK validates the package structure and certain source data. The NAR installation diagnostics check further states but do not test every real runtime path. Before production use, the permissions, organization changes, start behavior and side effects of the app must be checked in a Nelvi instance.

More details are in the [App API catalog](APP-API.md), the [organization model](ORGANIZATIONS.md) and the [NAR specification](NAR.md).


---

<!-- SOURCE: docs/DEVELOPMENT.md -->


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


---

<!-- SOURCE: docs/DESKTOP-UX.md -->


**English** · [Deutsch](DESKTOP-UX.de.md) · [简体中文](DESKTOP-UX.zh-CN.md)

# Nelvi 1.0.0 — Desktop UX Contract (binding for desktop applications)

**Status:** binding desktop authoring contract for Nelvi-managed applications. **Basis:** reviewed UX-Labor 0.1.23 source and the existing shared Nexa/Window runtime. **Scope:** desktop/workspace application UI; apply a pattern only when its function exists. This is a design and interaction contract, **not** a claim that the current Admin Center already conforms.

## Authority and boundaries

1. Reuse existing Window Chrome, Nexa components, program state and commands, dialog host, standard navigation and established macOS-style **desktop interaction patterns**. No web dashboard redesign, second shell, app-specific CSS, arbitrary HTML, DOM access or parallel navigation/dialog frameworks.
2. General behavior belongs in the shared components, their variants or existing design tokens. Do not introduce global app-ID-specific selectors or require each app to recreate a shared component.
3. Never infer back-end permissions from the UI. Installation, account and quota changes use canonical Nelvi services and server-side authorization when migrated to production. UX-Labor demo actions **must remain simulated**.
4. The rules below describe intended presentation and workflow. NDK validation cannot establish visual correctness or successful live Core behavior. Review significant changes in a running Nelvi workspace and execute functional/permission tests for real actions. Do not add visual/UI-style regression tests as mandatory build gates without separate owner approval.

## Universal desktop layout rules

| ID | Applicability | Binding rule |
| --- | --- | --- |
| UX-01 | Any managed desktop app | Existing Window Chrome, titlebar and window controls remain intact. No replacement topbar or custom browser-style frame. |
| UX-02 | When a sidebar is present | Sidebar spans top to bottom; shared status bar begins at the content column, never beneath the sidebar. On collapsed/absent sidebar, the standard full-width status bar applies. The shared split-view is the sole geometry source. |
| UX-03 | Sidebar navigation | Put navigation and optional contextual search in the sidebar. Keep parent selection, search context and standard back/forward history when showing a subpage. No duplicate search in the content toolbar for the same scope. |
| UX-04 | Content toolbar | Navigation group and page title on the left; relevant actions and small mutually exclusive view filters on the right. Do not place the same navigation destination both in the sidebar and as a redundant primary button. |
| UX-05 | Filters | Use one horizontal `stack direction="row" variant="segmented"` with `command-button presentation="segment"`; no stacked `presentation="nav"` buttons or dropdowns masquerading as segments. Maintain exactly one active selection in a single-choice filter. |
| UX-06 | Object and property groups | `list variant="grouped"` and `property-list variant="rows"` share **one** rounded outer surface with a visible subtle 1px border. Interior rows are separated subtly. Never remove the group outline, round each row or nest extra card outlines around it. |
| UX-07 | Sections and tables | One section label, outside the group, if needed. A genuine multicolumn data table may have one column-header row; no stacked section-card header + action row + table header for an object list. |
| UX-08 | Interactivity | A row is clickable only for a **row-specific** detail or domain action. Static information has no chevron, pointer affordance or fake identical inspector dialog. One section-wide editing operation uses one clearly labeled toolbar action. |
| UX-09 | Dialogs and subpages | Use a compact native dialog for a bounded edit/confirmation; put final actions in the existing `dialog-actions` footer. Use a subpage for a complex domain object with multiple coherent sections/actions, keeping parent sidebar selection and standard history. |
| UX-10 | Setup and installation | Use a non-fullscreen native wizard: Select → Validate → Components & permissions → Review/confirm. Back/Next/Cancel/Finish share the dialog footer. Do not represent demo file selection, trust or OAuth checks as real checks. |
| UX-11 | Resize and motion | Layout adapts immediately and calmly. No bouncing, large item-flight animations, hiding layout jumps with gratuitous fades or post-resize motion. Respect `prefers-reduced-motion` and platform focus/keyboard rules. |
| UX-12 | Commands | Every command registered with `nelvi::SetCommand` needs a handler for its `CommandInvoked` event. Put dialog buttons into the `actions` slot; do not mix form-submit and footer-action modes. NDK packaging is necessary but not sufficient. |
| UX-13 | Toolbar actions | Show **only operations the current view can actually perform**. Names identify the real task (e.g., “Add domain…”, “Assign quota…”, “Edit…”); do not render a generic “Add…” on read-only status/audit/usage screens. Clear previous page actions when changing views. |
| UX-14 | Shared data | Multiple management perspectives must view/edit the same underlying entities and authorizations. Avoid a second package, group, quota or permission store created only for presentation. Draft edits use Save/Discard; server decides actual authority. |

## Domain-specific application of the universal rules

These are **conditional patterns**, not reasons to add unnecessary pages to unrelated apps.

- **Packages / catalog / repositories:** Installed Apps, Bundles, Services and Add-ons are managed together under **Packages**, filtered by horizontal segments. **Catalog** is a separate page *in the same administrative app*, not a second Store app. **Repositories** manage sources. “Install from file…” belongs in the Packages or Catalog toolbar, not the sidebar. Details show relevant origin, version, permissions, dependencies and genuinely supported management operations. Installation is a wizard.
- **Access grants:** Offer *Users / Apps / Groups* perspectives over the **same authorization model**. Each selected entity opens a contextual management subpage. Distinguish direct grants from group-inherited and general access; do not let a direct toggle claim to revoke inherited rights. Saving and discarding are explicit and server-enforced.
- **Organizations:** Organization detail uses *Overview / Users / Groups* subpages, preserving its selected context, search and navigation history. Present membership data as static rows until a row-specific action really exists; keep one contextual Edit button on the overview.
- **Storage:** Storage sources, storage groups and assignments get coherent detail subpages when needed. **Quotas** (create/edit limits by user, group or organization) and **Usage** (read-only measured consumption) are separate navigation goals. No duplicate quotas for the same recipient/scope; do not conflate simulated and measured values.
- **Static settings / status:** Branding and settings can have a single “Edit…” for their grouped fields. System status, logs, usage and audit are not invented editing surfaces; only actions backed by real capabilities appear.

## Canonical Nexa sketch (not a complete app)

```text
<splitView sidebarWidth="244px" variant="desktop">
	<pane role="sidebar" variant="navigation" title="" icon="" material="" selectionTone="" sidebarLayout="">
		<searchField value={query} placeholder="Search" variant="sidebar" on:change={setQuery} />
		<section title="Management" description="" icon="" variant="sidebar">
			<button label="Packages" icon="" tone="" presentation="sidebar" active={view == "packages"} disabled={false} busy={false} on:click={showPackages} />
		</section>
	</pane>
	<pane role="content" variant="desktop" title="" icon="" material="" selectionTone="" sidebarLayout="">
		<toolbar align="between" variant="desktop">
			<button label="Back" icon="chevronLeft" tone="" presentation="icon" active={false} disabled={!canBack} busy={false} on:click={goBack} />
		</toolbar>
		<list variant="grouped">
			<for each={rows} as="row" key={row.id}>
				<listRow primary={row.name} secondary={row.detail} status="" icon={row.icon} variant="" clickable={false} />
			</for>
		</list>
	</pane>
</splitView>
```

Implement every handler and supply actual state. The rendering/split geometry and status bar remain the shared host's responsibility. The exact properties of each tag are in `sdk/nexa/nelvi-ui.nxsh`; the compiler rejects others.

## Definition of done — adoption on any app

- [ ] Identify the view's actual domain jobs and distinguish read-only, single-edit and detailed-object tasks.
- [ ] Reuse existing Nexa components, application services and server permissions; no parallel shell, modal host, CSS or data store.
- [ ] Review sidebar, search, current selection, navigation stack, toolbar and status-bar boundaries with and without a sidebar.
- [ ] Review visible grouped exterior borders, corner clipping, separators, section headers and genuine data-table headers in both themes.
- [ ] Check every clickable row performs a distinct object operation; strip fake chevrons/actions from static rows.
- [ ] Check segmented filters are horizontal and mutually exclusive; controls are keyboard/focus accessible.
- [ ] Confirm that context actions only appear on relevant pages; dialogs have correct footer action semantics and wizards have cancel/back/next/confirm.
- [ ] For real changes, test success, authorization denied, validation errors, retry, rollback, data consistency and audit where applicable.
- [ ] Run the NDK checks and review the app **in a running Nelvi workspace**. Do not claim that a package build proves live UX.

**Migration rule:** Applying this contract to an existing app is a **separate, scoped change**. Do not bulk-replace its business logic, existing services, shell or permissions. Record deviations and explicitly validate each migrated view. If a shared capability is missing, extend a shared component rather than inventing an app-only workaround.


---

<!-- SOURCE: docs/SECURITY.md -->


**English** · [Deutsch](SECURITY.de.md) · [简体中文](SECURITY.zh-CN.md)

# Nelvi 1.0.0 – Security and operating limits

This document is an operator checklist, **not** a promise of general security, data protection or certification compliance.

## Boundaries and permissions

- The Core checks app calls and permissions on the server in the user, app and organization context; an installed app does not automatically get access to all data. Details: [Permissions](PERMISSIONS.md).
- Admin installation, package validation, signature check, publisher trust and organization release are separate decisions. A cryptographically valid signature alone is no proof of trust.
- Apps run in the Nexa virtual machine; it is no Node.js or browser runtime. Use only documented APIs.
- Technical administrators in a customer organization get **no** system-wide access to instance settings and system secrets. These operations are reserved for platform administrators whose home organization is the Nelvi root.
- User-related settings of other identities are reachable only with an actual permission **and** within the assigned organization tree. Mixed settings requests are checked for all required permissions before changes.
- The technical Nelvi system groups are not organization groups; they must not be delegated through an organization assignment. Old groups with a wildcard (`*`) cannot grant platform rights that way.

## Operator duties before network release

1. Replace all development values from `.env.example` and the Compose fallbacks with your own long secrets; never store credentials in the repository or the client.
2. Secure external access with suitable TLS, a reverse proxy and network segmentation. The database, Redis, the object store and internal service APIs must not be publicly reachable without need.
3. Restrict `NELVI_PUBLIC_ORIGIN` and `NELVI_WS_ALLOWED_ORIGINS` to the actually trusted origins; test the origin behavior for the clients in use.
4. Back up `NELVI_SECRETS_MASTER_KEY` or the corresponding file protected and separate from the data volumes. If it is lost, encrypted secrets may not be recoverable.
5. Protect logs and metrics from improper disclosure; provide access to metrics only for authorized systems.
6. Check roles and the organization hierarchy with negative access tests before customer data is brought in.
7. Try out updates and backups including restore regularly; release publicly only after end-to-end tests.

## nservice containers and network boundaries

Every `.nservice` container instance is managed by the separate `nelvi-service-controller` and gets an internal Docker network of its own that contains only itself and the Core. Service containers get no connection to the controller, no shared service networks, no published ports, no Docker socket and no host mounts. The Core does not route between its network interfaces. External network calls through `network.request` are blocked for services and their workers; the Core must not be used as an internet proxy.

Through the selected Docker socket, the service controller has far-reaching administration rights for exactly this Docker daemon. The mounted `docker.sock` must belong to the deliberately selected engine; the controller must not point to another Docker daemon by mistake. The Core and the NService containers must run on the same Docker Engine, because the controller manages Core containers and service networks within this engine. A dedicated Docker Engine is recommended for production installations; how it is provided depends on the installation and can be directly on a host, in a VM or in an LXC. Fedora and LXC are no product requirement. The controller gets only the socket of the deliberately selected engine. In the production configuration, `NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID` pins its expected daemon ID; a different daemon or a Docker Engine before version 28 leads to a controller that is not ready (`/readyz` = HTTP 503). The daemon ID pin does not replace a real check of the host, kernel and network boundaries.

The controller must stay private, must not publish a host port and needs a random `NELVI_SERVICE_CONTROLLER_TOKEN` of its own. Independently of that, service containers get only a random, short-lived managed instance token for the restricted Core host-call endpoint. Administrators must provide approved runtime base images locally; the controller performs no `docker pull` operations.

## Docker access of the metrics agent

The optional `nelvi-metrics-agent` reaches Docker through the private read proxy. Its socket path is resolved on the host of the selected Docker daemon. The socket must belong to exactly the engine intended for this Nelvi installation. The mount option `:ro` does **not** reliably limit the authority of a Docker API socket to read operations; the read proxy therefore remains a privileged component and must stay private. A `:ro` mount is no Docker API permission check either.

## Backups and secrets

The `.nelvi-backup` format contains stored data and encrypted secrets, **not** the Secrets-Master-Key. Back up the key separately and protected; ensure backup encryption at transport and storage level and permissions organizationally. Losing the backup or the key cannot be compensated by a signed NAPP alone.

More details: [Configuration](CONFIGURATION.md), [Backup and restore](BACKUP-RESTORE.md), [Release approval](RELEASE.md).


---

<!-- SOURCE: references/NEXA_COMPONENTS.md -->


**English** · [Deutsch](NEXA_COMPONENTS.de.md) · [简体中文](NEXA_COMPONENTS.zh-CN.md)

# Nelvi NDK — Nexa components

<!-- Generated by ndk/tools/sync_api_reference.py -->

Tags that Nelvi draws for a Nexa program (`sdk/nexa/nelvi-ui.nxsh`). They are the only visual elements of an application; HTML, style sheets and DOM access are not available. A tag must name all its properties.

Lists of values are passed as text with one entry per line. `<field>` accepts `bind:value`, `<checkbox>` accepts `bind:checked`.

| Tag | Properties | Slots | Events |
| --- | --- | --- | --- |
| `<propertyList>` | `string variant` | `content` | — |
| `<page>` | `string layout`, `string chrome`, `string title`, `string description`, `string icon` | `content` | — |
| `<stack>` | `string direction`, `string gap`, `string variant` | `content` | — |
| `<section>` | `string title`, `string description`, `string icon`, `string variant` | `content` | — |
| `<toolbar>` | `string align`, `string variant` | `content` | — |
| `<text>` | `string value`, `string tone` | — | — |
| `<heading>` | `string value`, `int level` | — | — |
| `<metricCard>` | `string label`, `string value`, `string detail`, `string icon`, `float64 progress`, `string series`, `bool compact` | — | — |
| `<status>` | `string label`, `string value`, `string tone` | — | — |
| `<button>` | `string label`, `string icon`, `string tone`, `string presentation`, `bool active`, `bool disabled`, `bool busy` | — | `click()` |
| `<list>` | `string variant` | `content` | — |
| `<empty>` | `string title`, `string description`, `string icon` | — | — |
| `<record>` | `string primary`, `string icon` | `content`, `actions` | — |
| `<property>` | `string label`, `string value`, `string tone` | — | — |
| `<field>` | `string label`, `string value`, `string kind`, `string placeholder`, `bool required`, `bool disabled`, `string layout`, `int rows`, `string min`, `string max`, `string step`, `string options`, `string optionLabels`, `string help` | — | `change(string value)` |
| `<form>` | `string variant` | `content`, `actions` | — |
| `<wallpaperPicker>` | `string library`, `string selected`, `bool unsplashEnabled`, `bool disabled` | `content` | `libraryChange(string library)`, `select(string id)` |
| `<photoSearch>` | `string query`, `string placeholder`, `string searchLabel`, `bool busy`, `string emptyText` | `content` | `queryChange(string query)`, `search()` |
| `<photoCard>` | `string thumbUrl`, `string label`, `string author`, `string authorUrl`, `string sourceUrl`, `bool disabled` | — | `select()` |
| `<checkbox>` | `string label`, `bool checked`, `bool required`, `bool disabled` | — | `change(bool checked)` |
| `<tileGrid>` | `string variant`, `bool compact` | `content` | — |
| `<tile>` | `string primary`, `string secondary`, `string description`, `string badge`, `string icon`, `string imageUrl`, `bool selected`, `string variant`, `string contextKind`, `bool draggable`, `bool dropTarget`, `bool acceptsDrop` | — | `select()`, `click()`, `doubleClick()`, `dragStart()`, `dragEnd()`, `dragLeave()`, `drop()` |
| `<listRow>` | `string primary`, `string secondary`, `string status`, `string icon`, `string variant`, `bool clickable` | — | `click()`, `doubleClick()` |
| `<fileList>` | `string variant`, `string columns`, `bool selectable`, `bool empty`, `string emptyTitle`, `string emptyIcon` | `content` | — |
| `<fileRow>` | `string cells`, `string icon`, `string variant`, `string widths`, `bool selected`, `bool folder`, `bool draggable`, `bool dragging`, `bool dropTarget`, `bool acceptsDrop`, `string contextKind` | — | `select()`, `click()`, `doubleClick()`, `dragStart()`, `dragEnd()`, `dragLeave()`, `drop()` |
| `<dropZone>` | `bool acceptsDrop` | `content` | `drop()` |
| `<mediaStrip>` | `string urls`, `string captions` | — | — |
| `<tabs>` | `string items`, `string selected`, `string layout` | — | `change(string value)` |
| `<searchField>` | `string value`, `string placeholder`, `string variant` | — | `change(string value)` |
| `<filePreview>` | `string file`, `int revision`, `string name`, `string mime`, `int zoom`, `int rotation`, `string emptyTitle`, `string emptyDescription` | — | — |
| `<terminalView>` | `string output`, `int scrollback`, `bool inputEnabled`, `bool lineMode`, `string prompt`, `string completions`, `bool managed` | — | `input(string data)` |
| `<hostEvent>` | `string name` | — | `raised(string value)` |
| `<composeVisual>` | `string document`, `string fragments`, `string theme`, `string primary`, `string device`, `int selected`, `bool editable` | — | `select(int index)`, `move(int source, int target, string placement)`, `nudge(int index, string direction)`, `edit(int index, string text)`, `image(int index)` |
| `<dialog>` | `bool open`, `string title`, `string size`, `string closeLabel` | `content`, `actions` | `close()` |
| `<splitView>` | `string variant`, `string sidebarWidth` | `content` | — |
| `<pane>` | `string role`, `string variant`, `string title`, `string icon`, `string material`, `string selectionTone`, `string sidebarLayout` | `content` | — |


---

<!-- SOURCE: references/NEXA_API.md -->


**English** · [Deutsch](NEXA_API.de.md) · [简体中文](NEXA_API.zh-CN.md)

# Nelvi NDK — Nexa host functions

<!-- Generated by ndk/tools/sync_api_reference.py -->

Functions and events that Nelvi gives a Nexa program. The declarations, including all structs, are in `sdk/nexa/nelvi.nxsh`; every project created with `ndk create` contains them. The Nexa language itself is documented by Nexa.

## Core functions

Each function calls one Core API method. The Core authenticates and authorizes every call; the permissions below must be declared in `app.json` and granted to the user. A call without `Try` stops the handler with an error; `nelvi::Try…` returns the error as second value.

| Function | Core method | Permissions |
| --- | --- | --- |
| `AddRepository(AddRepositoryRequest request) -> AddRepositoryResult` | `repositories.add` | `nelvi.repositories.manage` |
| `AddStorageGroupSource(AddStorageGroupSourceRequest request) -> AddStorageGroupSourceResult` | `storage.groups.source.add` | `nelvi.organizations.manage` |
| `AddonStatus() -> AddonStatusResult` | `addons.status` | `nelvi.addons.read` |
| `AppCatalog() -> AppCatalogResult` | `apps.catalog` | — |
| `ArchiveOrganization(ArchiveOrganizationRequest request) -> Organization` | `organizations.archive` | `nelvi.organizations.manage` |
| `ArtifactCapabilities() -> ArtifactCapabilitiesResult` | `nar.artifacts.capabilities` | `nelvi.bundles.read` |
| `AssignOrganizationBundle(AssignOrganizationBundleRequest request) -> OrganizationBundle` | `organizations.bundles.assign` | `nelvi.organizations.manage` |
| `BackgroundStatus() -> BackgroundStatusView` | `background.status` | `nelvi.background.read` |
| `BindLoginSubject(BindLoginSubjectRequest request) -> BindLoginSubjectResult` | `auth.oauth2.providers.manage.subject.bind` | `nelvi.settings.write` |
| `BindServiceSecret(BindServiceSecretRequest request) -> ServiceSecretBindingsView` | `nar.services.secrets.bind` | `nelvi.organizations.manage`, `nelvi.secrets.manage` |
| `CancelJob(string id) -> JobView` | `jobs.cancel` | — (plus a check of the addressed resource) |
| `CreateFolder(CreateFolderRequest request) -> FileView` | `files.folder.create` | — (plus a check of the addressed resource) |
| `CreateGroup(CreateGroupRequest request) -> Group` | `groups.create` | `nelvi.groups.manage` |
| `CreateOrganization(CreateOrganizationRequest request) -> Organization` | `organizations.create` | `nelvi.organizations.manage` |
| `CreateOrganizationGroup(CreateOrganizationGroupRequest request) -> Group` | `organizations.groups.create` | `nelvi.organizations.manage` |
| `CreateOrganizationUser(CreateOrganizationUserRequest request) -> PublicUser` | `organizations.users.create` | `nelvi.organizations.manage` |
| `CreateSecret(CreateSecretRequest request) -> PublicSecret` | `secrets.create` | `nelvi.secrets.manage` |
| `CreateServiceAccount(CreateServiceAccountRequest request) -> PublicUser` | `service-accounts.create` | `nelvi.serviceAccounts.manage` |
| `CreateStorageAssignment(CreateStorageAssignmentRequest request) -> StorageAssignment` | `storage.assignments.create` | `nelvi.organizations.manage` |
| `CreateToken(CreateTokenRequest request) -> CreateTokenResult` | `tokens.create` | `nelvi.tokens.manage` |
| `CreateUser(CreateUserRequest request) -> PublicUser` | `users.create` | `nelvi.users.manage` |
| `CurrentOrganization(string organizationId) -> WorkspaceHostView` | `organizations.me` | `nelvi.organizations.read` |
| `CurrentUser() -> PublicUser` | `auth.session` | not callable from applications |
| `DeleteDomain(DeleteDomainRequest request) -> DeleteDomainResult` | `organizations.domains.delete` | — |
| `DeleteFile(DeleteFileRequest request) -> DeleteFileResult` | `files.delete` | — (plus a check of the addressed resource) |
| `DeleteGroup(string id) -> DeleteGroupResult` | `groups.delete` | `nelvi.groups.manage` |
| `DeleteLoginProvider(string id) -> DeleteLoginProviderResult` | `auth.oauth2.providers.manage.delete` | `nelvi.settings.write` |
| `DeleteOrganization(DeleteOrganizationRequest request) -> DeleteOrganizationResult` | `organizations.delete` | `nelvi.organizations.manage` |
| `DeleteOrganizationGroup(DeleteOrganizationGroupRequest request) -> DeleteOrganizationGroupResult` | `organizations.groups.delete` | `nelvi.organizations.manage` |
| `DeleteOrganizationUser(DeleteOrganizationUserRequest request) -> DeleteOrganizationUserResult` | `organizations.users.delete` | `nelvi.organizations.manage` |
| `DeleteSecret(string id) -> DeleteSecretResult` | `secrets.delete` | `nelvi.secrets.manage` |
| `DeleteServiceAccount(string id) -> DeleteServiceAccountResult` | `service-accounts.delete` | `nelvi.serviceAccounts.manage` |
| `DeleteStorageGroup(string id) -> DeleteStorageGroupResult` | `storage.groups.delete` | `nelvi.organizations.manage` |
| `DeleteStorageSource(string id) -> DeleteStorageSourceResult` | `storage.sources.delete` | `nelvi.organizations.manage` |
| `DeleteUser(string id) -> DeleteUserResult` | `users.delete` | `nelvi.users.manage` |
| `DiagnoseInstallation(string id) -> DiagnoseInstallationResult` | `nar.installations.diagnose` | `nelvi.bundles.read` |
| `DisableInstallation(string id) -> DisableInstallationResult` | `nar.installations.disable` | `nelvi.bundles.manage` |
| `DisconnectMyConnection(DisconnectMyConnectionRequest request) -> DisconnectMyConnectionResult` | `auth.oauth2.my-disconnect` | `nelvi.settings.write` |
| `DomainAudienceOptions(string organizationId) -> DomainAudienceOptionsView` | `organizations.domains.audience.options` | — |
| `EnableInstallation(string id) -> EnableInstallationResult` | `nar.installations.enable` | `nelvi.bundles.manage` |
| `FileStatus(FileStatusRequest request) -> FileStatusView` | `files.status` | — (plus a check of the addressed resource) |
| `InspectArtifact(string fileId) -> InspectArtifactResult` | `nar.artifacts.inspect` | `nelvi.bundles.manage`, `nelvi.files.use` |
| `InspectInboxPackage(string fileName) -> InspectInboxPackageResult` | `nar.inbox.inspect` | `nelvi.bundles.manage` |
| `InspectService(string id) -> ServiceDiagnostics` | `nar.services.inspect` | `nelvi.background.read` |
| `InstallArtifact(InstallArtifactRequest request) -> InstallArtifactResult` | `nar.artifacts.install` | `nelvi.bundles.manage`, `nelvi.files.use` |
| `InstallFromRepository(InstallFromRepositoryRequest request) -> InstallFromRepositoryResult` | `repositories.install` | `nelvi.repositories.manage` |
| `Installation(string id) -> InstallationResult` | `nar.installations.get` | `nelvi.bundles.read` |
| `Job(string id) -> JobView` | `jobs.get` | — (plus a check of the addressed resource) |
| `JobStatus() -> JobStatusResult` | `jobs.status` | `nelvi.jobs.read` |
| `ListAddonAudit(int limit) -> ListAddonAuditResult` | `addons.audit.list` | `nelvi.addons.read`, `nelvi.audit.read` |
| `ListArchive(ListArchiveRequest request) -> ArchiveListView` | `files.archive.list` | — (plus a check of the addressed resource) |
| `ListComponents(bool enabledOnly) -> ListComponentsResult` | `nar.components.list` | `nelvi.bundles.read` |
| `ListDomainDelegations(string organizationId) -> ListDomainDelegationsResult` | `organizations.domains.delegations.list` | — |
| `ListDomains(string organizationId) -> WorkspaceDomainListView` | `organizations.domains.list` | — |
| `ListEventSubscriptions() -> EventSubscriptionListView` | `nar.event-subscriptions.list` | `nelvi.background.read` |
| `ListFiles(ListFilesRequest request) -> FileListView` | `files.list` | — (plus a check of the addressed resource) |
| `ListGroupableSources() -> GroupableSourceListView` | `storage.sources.groupable` | `nelvi.organizations.read` |
| `ListInboxPackages() -> InboxListView` | `nar.inbox.list` | `nelvi.bundles.manage` |
| `ListInstallations() -> ListInstallationsResult` | `nar.installations.list` | `nelvi.bundles.read` |
| `ListJobs(ListJobsRequest request) -> JobListView` | `jobs.list` | `nelvi.jobs.read` |
| `ListLoginProviders() -> OAuthProvidersView` | `auth.oauth2.providers.manage.list` | `nelvi.settings.read` |
| `ListNativeImages() -> ListNativeImagesResult` | `nar.native-images.list` | `nelvi.bundles.manage` |
| `ListNativeInstallJobs() -> JobItemsView` | `nar.native-install-jobs.list` | `nelvi.bundles.manage` |
| `ListNetworkAudit(int limit) -> ListNetworkAuditResult` | `network.audit.list` | `nelvi.network.read` |
| `ListOrganizationAssignments(string organizationId) -> OrganizationAssignmentListView` | `organizations.assignments.list` | `nelvi.organizations.manage` |
| `ListOrganizationBundles(string organizationId) -> OrganizationBundleListView` | `organizations.bundles.list` | `nelvi.organizations.read` |
| `ListOrganizationGroups(string organizationId) -> ListOrganizationGroupsResult` | `organizations.groups.list` | `nelvi.organizations.read` |
| `ListOrganizationPermissions(string organizationId) -> PermissionOptionListView` | `organizations.permissions.list` | `nelvi.organizations.read` |
| `ListOrganizationStorage(string organizationId) -> OrganizationStorageListView` | `organizations.storage.list` | `nelvi.organizations.read` |
| `ListOrganizationUsers(ListOrganizationUsersRequest request) -> PublicUserPage` | `organizations.users.list` | `nelvi.organizations.manage` |
| `ListPackageAddons() -> ListPackageAddonsResult` | `nar.addons.list` | `nelvi.addons.read` |
| `ListPrimaryStorage() -> PrimaryStorageListView` | `storage.primary.list` | `nelvi.organizations.read` |
| `ListRepositories() -> ListRepositoriesResult` | `repositories.list` | `nelvi.repositories.read` |
| `ListSchedules() -> ScheduleListView` | `nar.schedules.list` | `nelvi.background.read` |
| `ListSecretAudit(int limit) -> ListSecretAuditResult` | `secrets.audit.list` | `nelvi.secrets.read`, `nelvi.audit.read` |
| `ListSecrets(ListSecretsRequest request) -> PublicSecretPage` | `secrets.list` | `nelvi.secrets.read` |
| `ListServiceSecretBindings(string id) -> ServiceSecretBindingsView` | `nar.services.secrets.bindings` | `nelvi.organizations.read`, `nelvi.secrets.read` |
| `ListServices() -> ListServicesResult` | `nar.services.list` | `nelvi.background.read` |
| `ListShareTargets(ListShareTargetsRequest request) -> ShareTargetListView` | `files.shares.targets` | — (plus a check of the addressed resource) |
| `ListStorageAssignments() -> StorageAssignmentListView` | `storage.assignments.list` | `nelvi.organizations.read` |
| `ListStorageGroups() -> StorageGroupListView` | `storage.groups.list` | `nelvi.organizations.read` |
| `ListStorageSources() -> StorageSourceListView` | `storage.sources.list` | `nelvi.organizations.read` |
| `ListUsers(ListUsersRequest request) -> PublicUserPage` | `users.list` | `nelvi.users.manage` |
| `ListWorkers() -> WorkerListView` | `nar.workers.list` | `nelvi.background.read` |
| `MoveFile(MoveFileRequest request) -> FileView` | `files.move` | — (plus a check of the addressed resource) |
| `MoveOrganization(MoveOrganizationRequest request) -> Organization` | `organizations.move` | `nelvi.organizations.manage` |
| `MoveUserToOrganization(MoveUserToOrganizationRequest request) -> MoveUserToOrganizationResult` | `users.organization.move` | `nelvi.users.manage` |
| `MyConnections() -> OAuthConnectionListView` | `auth.oauth2.my-connections` | `nelvi.settings.read` |
| `NativeQuota(NativeQuotaRequest request) -> NativeScopedQuota` | `runtime.native.quota.get` | `nelvi.runtime.manage` |
| `NativeSessionAction(NativeSessionActionRequest request) -> NativeSessionActionResult` | `runtime.native.admin.action` | `nelvi.runtime.manage` |
| `NativeSessionDiagnostics(string sessionId) -> NativeSessionDiagnosticsResult` | `runtime.native.admin.diagnostics` | `nelvi.runtime.manage` |
| `NativeSessionRawDiagnostics(string sessionId) -> NativeSessionRawDiagnosticsResult` | `runtime.native.admin.diagnostics.raw` | `nelvi.runtime.manage`, `nelvi.platform.manage` |
| `NetworkStatus() -> NetworkStatusView` | `network.status` | `nelvi.network.read` |
| `OrganizationBranding(string organizationId) -> OrganizationBrandingView` | `organizations.branding.get` | `nelvi.organizations.read` |
| `OrganizationHierarchy(string organizationId) -> OrganizationHierarchyView` | `organizations.hierarchy` | `nelvi.organizations.read` |
| `PerformanceSnapshot() -> Snapshot` | `system.performance.snapshot` | `nelvi.system.read` |
| `ProbeSystemHealth() -> SystemHealthProbeView` | `system.health.probe` | `nelvi.system.read` |
| `RefreshRepository(string id) -> RefreshRepositoryResult` | `repositories.refresh` | `nelvi.repositories.manage` |
| `RemoveRepository(string id) -> RemoveRepositoryResult` | `repositories.remove` | `nelvi.repositories.manage` |
| `RemoveStorageGroupSource(RemoveStorageGroupSourceRequest request) -> RemoveStorageGroupSourceResult` | `storage.groups.source.remove` | `nelvi.organizations.manage` |
| `RepositoryCatalog() -> RepositoryCatalogResult` | `repositories.catalog` | `nelvi.repositories.read` |
| `RepositorySyncStatus() -> RepositorySyncStatusView` | `repositories.sync-status` | `nelvi.repositories.read` |
| `RepositoryTrustPolicy(RepositoryTrustPolicyRequest request) -> RepositoryTrustPolicyResult` | `repositories.trust-policy` | `nelvi.repositories.manage` |
| `RestartService(string id) -> Instance` | `nar.services.restart` | `nelvi.platform.manage` |
| `RestoreOrganization(RestoreOrganizationRequest request) -> Organization` | `organizations.restore` | `nelvi.organizations.manage` |
| `RetryJob(string id) -> JobView` | `jobs.retry` | `nelvi.jobs.manage` |
| `RevokeSession(string id) -> RevokeSessionResult` | `sessions.revoke` | `nelvi.sessions.manage` |
| `RevokeStorageAssignment(string id) -> RevokeStorageAssignmentResult` | `storage.assignments.revoke` | `nelvi.organizations.manage` |
| `RevokeToken(string id) -> RevokeTokenResult` | `tokens.revoke` | `nelvi.tokens.manage` |
| `RollbackInstallation(RollbackInstallationRequest request) -> RollbackInstallationResult` | `nar.installations.rollback` | `nelvi.bundles.manage` |
| `RunTest(string profile) -> RunTestResult` | `system.tests.run` | `nelvi.system.read` |
| `SaveDomain(SaveDomainRequest request) -> WorkspaceDomain` | `organizations.domains.save` | — |
| `SaveLoginProvider(SaveLoginProviderRequest request) -> SaveLoginProviderResult` | `auth.oauth2.providers.manage.save` | `nelvi.settings.write` |
| `SaveStorageGroup(SaveStorageGroupRequest request) -> StorageGroup` | `storage.groups.save` | `nelvi.organizations.manage` |
| `SaveStorageSource(SaveStorageSourceRequest request) -> StorageSource` | `storage.sources.save` | `nelvi.organizations.manage` |
| `SecretStatus() -> StatusData6` | `secrets.status` | `nelvi.secrets.read` |
| `ServiceConfig(string id) -> ServiceConfigView` | `nar.services.config.get` | `nelvi.organizations.read` |
| `ServiceLogs(ServiceLogsRequest request) -> ServiceLogsResult` | `nar.services.logs` | `nelvi.platform.manage` |
| `SetBundleAudience(SetBundleAudienceRequest request) -> OrganizationBundle` | `organizations.bundles.audience.set` | `nelvi.organizations.manage` |
| `SetDomainDelegations(SetDomainDelegationsRequest request) -> WorkspaceDomainDelegation` | `organizations.domains.delegations.set` | — |
| `FileQuota() -> QuotaSummaryView` | `files.quota` | `nelvi.files.use` |
| `SetFileShare(SetFileShareRequest request) -> FileView` | `files.shares.set` | — (plus a check of the addressed resource) |
| `SetNativeQuota(SetNativeQuotaRequest request) -> NativeScopedQuota` | `runtime.native.quota.set` | `nelvi.runtime.manage` |
| `SetOrganizationStorage(SetOrganizationStorageRequest request) -> SetOrganizationStorageResult` | `organizations.storage.set` | `nelvi.organizations.manage` |
| `SetOrganizationUserPassword(SetOrganizationUserPasswordRequest request) -> SetOrganizationUserPasswordResult` | `organizations.users.password` | `nelvi.organizations.manage` |
| `SetServiceConfig(SetServiceConfigRequest request) -> ServiceConfigValuesView` | `nar.services.config.set` | `nelvi.organizations.manage` |
| `SetUserPassword(SetUserPasswordRequest request) -> SetUserPasswordResult` | `users.password` | `nelvi.users.manage` |
| `Settings(SettingsRequest request) -> SettingsResult` | `settings.get` | — (plus a check of the addressed resource) |
| `StartService(StartServiceRequest request) -> Instance` | `nar.services.start` | `nelvi.platform.manage` |
| `StopService(string id) -> Instance` | `nar.services.stop` | `nelvi.platform.manage` |
| `StorageAssignmentOptions() -> StorageAssignmentOptionsResult` | `storage.assignments.options` | `nelvi.organizations.read` |
| `SubscribePerformance() -> SubscribePerformanceResult` | `system.performance.subscribe` | `nelvi.system.read` |
| `SystemActivity() -> SystemActivityView` | `system.activity.snapshot` | `nelvi.system.read` |
| `SystemInfo() -> SystemInfoView` | `system.info` | `nelvi.system.read` |
| `TestCatalog() -> TestCatalogView` | `system.tests.catalog` | `nelvi.system.read` |
| `TestStorageSource(string id) -> TestStorageSourceResult` | `storage.sources.test` | `nelvi.organizations.manage` |
| `TrustRepositoryKey(TrustRepositoryKeyRequest request) -> TrustRepositoryKeyResult` | `repositories.trust-key` | `nelvi.repositories.manage` |
| `UnassignOrganizationBundle(UnassignOrganizationBundleRequest request) -> UnassignOrganizationBundleResult` | `organizations.bundles.unassign` | `nelvi.organizations.manage` |
| `UnbindLoginSubject(UnbindLoginSubjectRequest request) -> UnbindLoginSubjectResult` | `auth.oauth2.providers.manage.subject.unbind` | `nelvi.settings.write` |
| `UninstallInstallation(UninstallInstallationRequest request) -> UninstallInstallationResult` | `nar.installations.uninstall` | `nelvi.bundles.manage` |
| `UnsubscribePerformance(string subscriptionId) -> UnsubscribePerformanceResult` | `system.performance.unsubscribe` | `nelvi.system.read` |
| `UntrustRepositoryKey(UntrustRepositoryKeyRequest request) -> UntrustRepositoryKeyResult` | `repositories.untrust-key` | `nelvi.repositories.manage` |
| `UpdateDomainAccess(UpdateDomainAccessRequest request) -> WorkspaceDomain` | `organizations.domains.access.update` | — |
| `UpdateGroup(UpdateGroupRequest request) -> Group` | `groups.update` | `nelvi.groups.manage` |
| `UpdateOrganization(UpdateOrganizationRequest request) -> Organization` | `organizations.update` | `nelvi.organizations.manage` |
| `UpdateOrganizationBranding(UpdateOrganizationBrandingRequest request) -> OrganizationBrandingView` | `organizations.branding.update` | `nelvi.organizations.manage` |
| `UpdateOrganizationGroup(UpdateOrganizationGroupRequest request) -> Group` | `organizations.groups.update` | `nelvi.organizations.manage` |
| `UpdateOrganizationUser(UpdateOrganizationUserRequest request) -> PublicUser` | `organizations.users.update` | `nelvi.organizations.manage` |
| `UpdateServiceAccount(UpdateServiceAccountRequest request) -> PublicUser` | `service-accounts.update` | `nelvi.serviceAccounts.manage` |
| `UpdateSettings(UpdateSettingsRequest request) -> UpdateSettingsResult` | `settings.update` | — (plus a check of the addressed resource) |
| `UpdateUser(UpdateUserRequest request) -> PublicUser` | `users.update` | `nelvi.users.manage` |
| `UpdateUserAssignment(UpdateUserAssignmentRequest request) -> UpdateUserAssignmentResult` | `organizations.users.assignment.update` | `nelvi.organizations.manage` |
| `VerifyDomain(VerifyDomainRequest request) -> WorkspaceDomain` | `organizations.domains.verify` | — |
| `ClearTerminalJobs() -> RemoveJobsResult` | `jobs.clear-terminal` | `nelvi.jobs.manage` |
| `InstallInboxPackage(InstallInboxPackageRequest request) -> InstallArtifactResult` | `nar.inbox.install` | `nelvi.bundles.manage` |
| `ListGroups(ListPageRequest request) -> GroupPage` | `groups.list` | `nelvi.groups.manage` |
| `ListOrganizations() -> OrganizationListView` | `organizations.list` | `nelvi.organizations.read` |
| `ListServiceAccounts(ListPageRequest request) -> PublicUserPage` | `service-accounts.list` | `nelvi.serviceAccounts.manage` |
| `ListSessions(ListSessionsRequest request) -> SessionPage` | `sessions.list` | `nelvi.sessions.manage` |
| `ListTokens(ListTokensRequest request) -> TokenPage` | `tokens.list` | `nelvi.tokens.manage` |
| `OrganizationPath(string id) -> OrganizationPathView` | `organizations.path` | `nelvi.organizations.read` |
| `PermissionCatalog() -> RegisteredPermission[]` | `permissions.catalog` | `nelvi.groups.manage` |
| `RemoveJob(string id) -> RemoveJobsResult` | `jobs.remove` | `nelvi.jobs.manage` |
| `UserOrganizations(string userId) -> UserOrganizationsView` | `users.organizations.list` | `nelvi.users.manage` |
| `ListComposeSites() -> ComposeSiteList` | `compose.sites.list` | `nelvi.organizations.read` |
| `GetComposeSite(string siteId) -> ComposeSite` | `compose.sites.get` | `nelvi.organizations.read` |
| `CreateComposeSite(CreateComposeSiteRequest request) -> ComposeSite` | `compose.sites.create` | `nelvi.organizations.manage` |
| `UpdateComposeSite(UpdateComposeSiteRequest request) -> ComposeSite` | `compose.sites.update` | `nelvi.organizations.manage` |
| `ArchiveComposeSite(ArchiveComposeSiteRequest request) -> ComposeSite` | `compose.sites.archive` | `nelvi.organizations.manage` |
| `UpdateComposeChrome(UpdateComposeChromeRequest request) -> ComposeSite` | `compose.sites.chrome.update` | `nelvi.organizations.manage` |
| `UpdateComposeSiteTemplates(UpdateComposeSiteTemplatesRequest request) -> ComposeSite` | `compose.sites.templates.update` | `nelvi.organizations.manage` |
| `UpdateComposeTheme(UpdateComposeThemeRequest request) -> ComposeSite` | `compose.sites.theme.update` | `nelvi.organizations.manage` |
| `UpdateComposeMedia(UpdateComposeMediaRequest request) -> ComposeSite` | `compose.sites.media.update` | `nelvi.organizations.manage` |
| `AssignComposeProject(AssignComposeProjectRequest request) -> ComposeSite` | `compose.sites.project.assign` | `nelvi.organizations.manage` |
| `ResolveComposeTemplates(string siteId) -> ComposeTemplates` | `compose.sites.templates.resolve` | `nelvi.organizations.read` |
| `ListComposeTemplateLibraries() -> ComposeTemplateLibraryList` | `compose.templates.libraries.list` | `nelvi.organizations.read` |
| `CreateComposeTemplateProject(string name) -> ComposeTemplateLibrary` | `compose.templates.projects.create` | `nelvi.organizations.manage` |
| `UpdateComposeTemplateLibrary(UpdateComposeTemplateLibraryRequest request) -> ComposeTemplateLibrary` | `compose.templates.libraries.update` | `nelvi.organizations.manage` |
| `ListComposeTemplateRevisions(ComposeTemplateScopeRequest request) -> ComposeTemplateRevisionList` | `compose.templates.revisions.list` | `nelvi.organizations.read` |
| `RestoreComposeTemplates(RestoreComposeTemplatesRequest request) -> string` | `compose.templates.revisions.restore` | `nelvi.organizations.manage` |
| `ListComposePages(string siteId) -> ComposePageList` | `compose.pages.list` | `nelvi.organizations.read` |
| `GetComposePage(ComposePageRequest request) -> ComposePage` | `compose.pages.get` | `nelvi.organizations.read` |
| `CreateComposePage(CreateComposePageRequest request) -> ComposePage` | `compose.pages.create` | `nelvi.organizations.manage` |
| `UpdateComposePage(UpdateComposePageRequest request) -> ComposePage` | `compose.pages.update` | `nelvi.organizations.manage` |
| `ArchiveComposePage(ArchiveComposePageRequest request) -> ComposePage` | `compose.pages.archive` | `nelvi.organizations.manage` |
| `UpdateComposeSeo(UpdateComposeSeoRequest request) -> ComposePage` | `compose.pages.seo.update` | `nelvi.organizations.manage` |
| `ListComposePageRevisions(ComposePageRequest request) -> ComposePageRevisionList` | `compose.pages.revisions` | `nelvi.organizations.read` |
| `ListComposeSubmissions(ListComposeSubmissionsRequest request) -> ComposeSubmissionList` | `compose.submissions.list` | `nelvi.organizations.manage` |
| `DeleteComposeSubmission(DeleteComposeSubmissionRequest request) -> ComposeDeleteResult` | `compose.submissions.delete` | `nelvi.organizations.manage` |
| `ListComposePublications(string siteId) -> ComposePublicationList` | `compose.publications.list` | `nelvi.organizations.manage` |
| `PublishComposeSite(PublishComposeSiteRequest request) -> ComposePublication` | `compose.publications.publish` | `nelvi.organizations.manage` |
| `UnpublishComposeSite(UnpublishComposeSiteRequest request) -> ComposeUnpublishResult` | `compose.publications.unpublish` | `nelvi.organizations.manage` |
| `RestoreComposePublication(RestoreComposePublicationRequest request) -> ComposePublication` | `compose.publications.restore` | `nelvi.organizations.manage` |
| `ListComposeDomains(string siteId) -> ComposeDomainList` | `compose.domains.list` | `nelvi.organizations.manage` |
| `BindComposeDomain(ComposeDomainRequest request) -> ComposeDomain` | `compose.domains.bind` | `nelvi.organizations.manage` |
| `RemoveComposeDomain(ComposeDomainRequest request) -> ComposeRemoveResult` | `compose.domains.remove` | `nelvi.organizations.manage` |
| `ListComposeAvailableDomains() -> ComposeAvailableDomainList` | `organizations.domains.available-for-compose` | — |
| `GetEntity(GetEntityRequest request) -> EntityRecord` | `entities.get` | — (plus a check of the addressed resource) |
| `QueryEntities(QueryEntitiesRequest request) -> EntityPage` | `entities.query` | — (plus a check of the addressed resource) |
| `CreateEntity(CreateEntityRequest request) -> EntityRecord` | `entities.create` | — (plus a check of the addressed resource) |
| `UpdateEntity(UpdateEntityRequest request) -> EntityRecord` | `entities.update` | — (plus a check of the addressed resource) |
| `DeleteEntity(DeleteEntityRequest request) -> DeleteEntityResult` | `entities.delete` | — (plus a check of the addressed resource) |
| `UnsplashStatus() -> UnsplashStatusView` | `wallpapers.unsplash.status` | `nelvi.settings.read` |
| `SearchUnsplash(SearchUnsplashRequest request) -> UnsplashSearchView` | `wallpapers.unsplash.search` | `nelvi.settings.read` |
| `SelectUnsplash(string photoId) -> UpdateSettingsResult` | `wallpapers.unsplash.select` | `nelvi.settings.write` |
| `StatFile(string id) -> FileView` | `files.stat` | — (plus a check of the addressed resource) |

## Window and Shell functions

These functions act on the window of the program and need no Core permission unless the file functions are used (`nelvi.files.use`).

- `Notify(string message, string tone) -> void`
- `SetWindowTitle(string title) -> void`
- `OpenWindow(string windowType, string parameters) -> string`
- `OpenSystemSurface(string serviceId, string surfaceId, string serviceInstanceId) -> string`
- `CloseWindow() -> bool`
- `Translate(string key, string parameters) -> string`
- `Locale() -> string`
- `SetCommand(string id, string label, string description, string icon, string category, string shortcut, bool contextMenu) -> void`
- `PreviewAppearance(string field, string value) -> void`
- `PickFiles(string options) -> string`
- `PickFile(string accept, string title) -> FileView`
- `LaunchFile() -> FileView`
- `LaunchParameter(string name) -> string`
- `FormatDateTime(string value) -> string`
- `FormatNumber(float64 value, int maxDigits) -> string`
- `FormatBytes(int bytes) -> string`
- `OpenFile(string file, string parameters) -> string`
- `SetCommandState(string id, bool visible, bool enabled, bool checked, bool busy) -> void`
- `SetCommandKind(string id, string kind, string keywords) -> void`
- `UploadFile(string accept, string scope, string path, bool uniquePath, string sourceID) -> string`
- `SetCommandContext(string id, string kinds, bool palette) -> void`
- `SetChrome(string mode, string sidebarWidth, bool hasSidebar) -> void`
- `SetStatus(string text, string tone) -> void`
- `SetUnsaved(bool unsaved) -> void`

## Events

Receive an event with the tag `<hostEvent name="Name" on:raised={handler} />`, using the name without `nelvi::`.

- `nelvi::CommandInvoked(string)`
- `nelvi::AddonAuditCreated()`
- `nelvi::AuditCommandCreated()`
- `nelvi::ClusterNodeUpdated()`
- `nelvi::FileCreated()`
- `nelvi::FileDeleted()`
- `nelvi::FileUpdated()`
- `nelvi::IdentityUpdated()`
- `nelvi::JobUpdated()`
- `nelvi::LocaleChanged()`
- `nelvi::NarArtifactInstalled()`
- `nelvi::NarArtifactState()`
- `nelvi::NarArtifactUninstalled()`
- `nelvi::NarBundleInstalled()`
- `nelvi::NarBundleState()`
- `nelvi::NarBundleUninstalled()`
- `nelvi::NetworkAuditCreated()`
- `nelvi::PerformanceUpdated()`
- `nelvi::ReplayGap()`
- `nelvi::RepositoriesUpdated()`
- `nelvi::RuntimeProviderRemoved()`
- `nelvi::RuntimeProviderUpdated()`
- `nelvi::RuntimeSessionUpdated()`
