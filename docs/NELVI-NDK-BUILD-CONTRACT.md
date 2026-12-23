**English** · [Deutsch](NELVI-NDK-BUILD-CONTRACT.de.md) · [简体中文](NELVI-NDK-BUILD-CONTRACT.zh-CN.md)

# Nelvi NDK Release Contract

Mandatory for every change to `ndk/`, NAR v1 validation/packaging,
`src/backend/internal/nar`, `src/backend/internal/narsource`, or the NDK release scripts.

1. **Shared canonical implementation:** NDK must use the `nelvi/internal/nar`
   and `nelvi/internal/narsource` Go code from the monorepo; no forked
   artifact codec or divergent validators. NDK is a separate module and product.
2. **Runtime independence:** Distribution archives contain only the NDK
   executable, help/README and TypeScript SDK declarations. They must not
   embed the server binary, Angular frontend, database or Docker tooling.
   Build-time source dependencies are allowed.
3. **Cross-platform:** Build and package `windows`, `linux`, `freebsd`,
   `darwin` for both `amd64` and `arm64`, with `CGO_ENABLED=0`; fail the
   release when any target fails.
4. **Secure build:** `ndk build` validates the generated artifact using the
   core NAR decoder; invalid projects and invalid signatures fail closed.
   `ndk create` must not overwrite projects; `ndk keygen` must not overwrite
   private keys and must create them with restrictive permissions.
5. **Mandatory smoke tests:** Go tests cover scaffold → validate → build →
   inspect → sign → validate and negative malformed/tampered artifact tests.
   Cross-compiled binaries are smoke-tested on native CI runners where
   available. Cross-compilation alone is not native-runtime verification.
6. **Docker context separation remains:** `ndk/` is not copied to the
   frontend image. Do not add backend reads to `check:frontend`. NDK tests
   belong in `check:contracts` / `check:release` and separate NDK CI.
7. **Independent versioning:** Nelvi OS uses the root `VERSION`; the NDK has
   its own version and release artifacts. Breaking NAR protocol changes must
   update and test both implementations in the same commit.
8. **Honest release status:** A buildable binary is not proof of platform
   execution; a successful test suite is not proof of a Docker/Angular build.

Checks:

```sh
GOWORK=off go test -C ndk ./...
python3 ndk/tools/release.py
cd src && npm run check:contracts
```

## Nelvi 1.0.0 LLM kit contract

- `ndk llm export` must be available offline on all eight CLI targets.
- The included API specifications and the Nexa declarations (`src/sdk/nexa/*.nxsh`) match their canonical sources byte for byte (`python3 ndk/tools/sync_llm_kit.py --check`).
- The NDK exports a reproducible ZIP with a SHA-256 file manifest and never replaces an existing file.
- The example app sources are validated by the same Go NAR builder as regular apps.
- Internal development identifiers must not appear in the public LLM package.
- The complete documentation and NDK contract is outside the frontend Docker COPY context; `check:frontend` must not need it.
- Platform releases contain, in addition to their NDK binary, the same ZIP under `llm/` and a separate downloadable ZIP with a SHA-256 entry.

## Developer Preview invariants

- `ndk dev --preview` must run offline and bind only to `127.0.0.1`; no public
  listener, remote API access, arbitrary file serving or fake permissions.
- The preview is the Angular project `nelvi-ndk-preview` of the Workspace: the
  **canonical** Nexa host, tags and window component, not a copy of them.
  `ndk/tools/release.py` builds it and embeds the result through
  `ndk/internal/preview/web/`; the built files are never part of the sources.
- Failed builds and program errors must appear in the browser diagnostics;
  a failed build must not silently display a stale success state.
- Live-reload must ignore `dist/`, `.git/` and `node_modules/` to avoid
  endless rebuild loops. Existing `ndk dev` behavior must remain available.
- The preview shows the real tags and design, but is no claim of Core API
  execution, tenant permissions or complete Nelvi OS integration.
- The preview is part of the standalone Go binary on all eight targets and
  MUST NOT introduce NDK dependencies into the frontend Docker context.

## Nelvi 1.0.0 VS Code extension invariants

- The VS Code extension is developed exclusively under `ndk/vscode/extension/`
  and published as a standalone installable `.vsix`. It must never be placed
  in the frontend Docker source context.
- The extension provides the NDK commands. Language support for `.nxsh` files
  comes from the Nexa extension and is not duplicated here.
- VSIX packaging is deterministic and offline. Include exactly this `.vsix`
  in each cross-platform NDK release and publish it separately with SHA-256.
- Build/validate/doctor/preview commands use `vscode.ProcessExecution` with
  an argument array, in an explicitly opened Nelvi app project (`app.json`).
  No untrusted-workspace command execution; no shell-interpolated input.
- NDK validation is authoritative; unsupported Core operations remain blocked in developer preview.
- The public VSIX metadata and README must reference only Nelvi 1.0.0,
  never internal development step identifiers.

## Nelvi 1.0.0: Offline compatibility contract

- `ndk compatibility --source . --target 1.0.0` uses the function list belonging to Nelvi 1.0.0, `ndk/internal/compatibility/contracts/functions.json`, and checks the imports of the compiled Nexa program with it.
- The data is generated only from `src/backend/internal/server/method_registry.go` and the Nexa declarations.
- `python3 ndk/tools/sync_api_reference.py --check` is mandatory in the NDK release and the complete monorepo contract check.
- Known methods that are not `appCallable`, unknown API calls and missing manifest permissions block `ndk build` and `ndk validate`.
- Permission checks that depend on the runtime produce warnings, never a faked approval.
- The frontend Docker build gets no new dependency on the backend or on `ndk/`.
- The public product version stays `1.0.0`; internal version identifiers must not get into NDK reference or LLM documents.

## App install lifecycle integration gate

Run `cd src && npm run check:ndk-core-integration` to build the **real**
standalone NDK executable and use its `create`, `validate`, `build` and `inspect`
commands. The test uploads the resulting `.napp` into a test Core, checks the
admin install preview and digest/revision pins, confirms catalog and resource
availability, updates it, verifies one-shot rollback, disables/enables it and
uninstalls it with organization grants revoked.

The preview includes `operation`, `canInstall`, `currentSha256` and
`currentVersion`. The official app manager submits both `expectedSha256`
(artifact bytes) and `expectedCurrentSha256` (the installed revision, or an
explicit empty string for a new install). The Core validates the latter
**inside the NAR store transaction** and returns `NAR_INSTALLATION_CHANGED`
for stale previews. Older API clients without the revision pin remain
compatible; they cannot claim this optimistic-concurrency protection.
Manually uploaded packages cannot overwrite distribution/deployment-owned
or non-replaceable artifacts or change the installed artifact type.

The gate verifies backend APIs and delivered app programs, not an actual
Angular browser launch or full Docker deployment. Those remain release checks.
