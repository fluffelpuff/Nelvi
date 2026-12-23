**English** · [Deutsch](NATIVE_LINUX_APPS.de.md) · [简体中文](NATIVE_LINUX_APPS.zh-CN.md)

# Native Linux NAPP — development package contract

Native apps use the same NAPP artifact and signing format as normal Nelvi apps. They contain declarative metadata, optional icon and locale resources, and either a signed build recipe or a digest-pinned OCI image reference; no native executables, Nexa program.

Example `app.json` (illustrative image reference, not a published or provisioned image):

```json
{
  "schema": "nelvi.app-source/v1",
  "type": "native-linux",
  "id": "org.example.browser",
  "name": "Browser",
  "version": "0.1.0",
  "publisher": "Example",
  "description": "Native browser package",
  "icon": "app",
  "launchPermission": "org.example.browser.launch",
  "permissions": ["org.example.browser.launch", "nelvi.runtime.use"],
  "targets": ["workspace"],
  "delivery": "prebuilt",
  "singleInstance": true,
  "native": {
    "image": "registry.example/native/browser@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "cpuMilli": 1000,
    "memoryMiB": 1024,
    "pids": 256,
    "network": "none",
    "persistence": "none"
  },
  "windows": [
    {"id": "main", "title": "Browser", "initial": true, "singleton": true, "width": 960, "height": 600}
  ]
}
```

Omit `entry`. Optional `iconFile` refers to a PNG inside the source directory (maximum 512 x 512 and 256 KiB). Existing `defaultLocale` and `locales` fields provide translated metadata. `icon` remains the source manifest's existing icon identifier. Only `workspace` is allowed; one initial window is supported. Arbitrary Docker flags and host paths are not part of the contract.

```sh
ndk validate .
ndk build
ndk inspect dist/org.example.browser.napp
ndk validate dist/org.example.browser.napp
```

`inspect` reports `appType` and the canonical `native` declaration. `ndk sign` and `ndk verify` use the existing NAR signature path. The historical image declaration uses CPU, memory and PID metadata. The current APK-based Native App Containers have no CPU or RAM ceilings; PID requests remain subject to the existing policy. Installed native apps use the managed provider and verified locally built or explicitly approved digest-pinned derived images. Administrator-driven file, inbox and repository installation prepares each approved image on the selected Docker daemon before committing the package. Existing images are reused; a missing approved image is pulled by its immutable repository digest and checked against the configured image ID and runtime base contract. App launch remains offline and never pulls. The controller implements the `user-profile` volume path and the `public-internet` proxy lifecycle, which requires a provisioned Linux host Egress service and a current guard. These are DEV implementations pending practical acceptance. The managed host updater and DinD installer prepare the release-specific `nelvi-native-runtime` base image; it is not itself an app and does not provide a launcher. Registry-based app image creation and publication remain optional developer commands described below. A missing approval or failed preparation rejects installation; publisher-based approval is described below; owned cache images use the existing managed reference and garbage-collection contract. Validation of an image reference is not proof of image availability, registry trust, or execution. Native local preview is not supported. The NDK does not implicitly pull an app image during package build or validation.

## Publisher-approved images and preparation jobs

For automated approval, build a derived image from the Nelvi runtime base for the target Linux architecture, publish it to the registry, and inspect its exact platform-specific immutable repository digest on the developer's Docker engine:

```sh
ndk native-image build registry.example/native/browser:0.1.0 linux/amd64 .
ndk native-image publish registry.example/native/browser:0.1.0
ndk native-image inspect registry.example/native/browser@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
```

Copy `image` and `imageId` from the JSON result into the existing `native` object in `app.json`; `platform` is informational, not a manifest field. The `imageId` is the OCI configuration digest, not a tag or the repository manifest digest. Build and sign the NAPP with `ndk build` and `ndk sign` (the existing signing key and key ID). Catalog installation requires a publisher key pinned in an enabled strict repository. For a signed local file installation, Admin Center displays the verified signature key fingerprint and can explicitly establish local publisher trust when the administrator confirms the exact inspected package. A self-signature alone or a legacy repository exception does not approve images. Local trust is independent of remote catalog trust. An inbox install can reuse an existing strict or locally approved key; it does not establish a new trust anchor. A multi-platform index with differing configuration IDs is not automatically supported by this single-platform pin contract.

The Core persists the approval and preparation status in its NAR store, and submits signed-image preparation to the existing durable worker queue. The controller verifies the immutable image identity and the runtime configuration. Preparation reports phase progress through the existing job API. For eligible signed packages, a durable installation job pins the exact artifact and previous installed revision. It uses the existing install handler to complete the installation after image verification, even if the initiating request ends. The initial API response is NATIVE_INSTALL_PENDING with a job ID; monitor the existing job API. Packages requiring interactive OAuth setup and explicit operator-only approvals retain their existing installation path. Explicit operator digest-to-ID approvals remain supported. The NDK inspection is read-only. The explicit build and publish commands use the developer’s configured Docker daemon and registry credentials. Build validates the runtime configuration and platform; publish checks the pushed repository digest against the exact local image ID. They support one target platform per invocation. The host can reuse a release base when a committed update journal and the selected daemon agree on the image ID and architecture. Local image inventory includes current, disabled, rollback, staged and session references; it is not daemon-wide deletion authorization. Managed daemon-wide coordination and automatic deletion of owned cache images require complete reference evidence.

## Native App Build Packages

A native app can declare `nativeBuild` in `app.json` instead of `native.image` and `native.imageId`. Leave those two fields out of source in this mode. Keep the existing resource requests and window metadata. Example fragment (choose the supported runtime contract and Debian snapshot):

```json
{
  "nativeBuild": {
    "baseContract": "nelvi.native-runtime/v1",
    "snapshot": "20261126T000000Z",
    "packages": ["firefox-esr"],
    "launcher": "launcher.sh",
    "files": {"firefox-user.js": "proxy-user.js"}
  }
}
```

The NDK reads the bounded Bash launcher and configuration files from the app source and places their exact bytes in a canonical `native.build` NAR resource. The generated `nelvi-native-build:` SHA-256 reference identifies this recipe, not an OCI configuration digest. The signature covers both recipe and reference. No OCI image, registry account or Docker installation on the developer machine is needed to package and sign this NAPP. Installation requires an existing strict trust anchor or an explicit local publisher confirmation in the Admin Center file installation dialog. The NAR signature already contains the Ed25519 public key; no separate public-key import or repository is required for local file installation. Compare its SHA-256 fingerprint with a trusted source before confirming. The local scope is listed under the existing publisher trust management and may be revoked; revoked or colliding keys cannot be silently reapproved.

A persistent install job verifies the signature and the recipe and requests the existing managed NService Controller to build on its selected Linux Docker engine (amd64 or arm64). The controller reuses the already provisioned release runtime base, selects architecture from the daemon, generates its own Dockerfile, and uses the signed Debian snapshot indexes. It does not execute an app-provided Dockerfile or app launcher during the build. Package names, local file names, counts and sizes are bounded. The launcher executes as the existing unprivileged native runtime user and additional configuration files are installed under `/etc/nelvi/native-app/`. The build network uses the daemon's default isolated build network; live network behavior and package source reachability need host testing. No app-provided network flags, entitlements, secrets or host mounts are accepted.

The resulting image identity is verified against the recipe and base image and recorded in the existing NAR image approval registry. Installation, update, rollback and launch use the recorded output ID, not a fictional registry digest. The same daemon pin and owned-cache aliases participate in existing reference reconciliation. A referenced image cannot be silently replaced with a different build output. If a previously referenced image is lost, recovery may fail rather than changing its identity. A host-provisioned, identity-pinned runtime base implementing `nelvi.native-runtime/v1` and network access to the Debian snapshot service are required. All recipes must declare `baseContract: nelvi.native-runtime/v1`; legacy `baseRelease` declarations are rejected. The initial contract supports signed Debian package indexes only, not arbitrary package repositories, Dockerfiles or custom compilation. Package availability and actual OCI build/runtime behavior are not established by NDK validation.
### Native Linux APK packages (runtime v2, DEV)

`nativeInstall` is a top-level declaration in `app.json` and in the canonical
signed NAR app payload. Retain `type: "native-linux"`, workspace-only launch
permissions, a single initial window and the existing `native` task,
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
