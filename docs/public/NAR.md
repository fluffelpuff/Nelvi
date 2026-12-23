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
