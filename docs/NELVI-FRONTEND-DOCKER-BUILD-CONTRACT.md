**English** · [Deutsch](NELVI-FRONTEND-DOCKER-BUILD-CONTRACT.de.md) · [简体中文](NELVI-FRONTEND-DOCKER-BUILD-CONTRACT.zh-CN.md)

# Nelvi – binding frontend Docker build contract

**Status: MANDATORY.** Applies to every change to the frontend, to `src/tools`,
to the NAR/Nexa app system and to the release and build scripts. Also applies to
small hotfixes and all future RC versions.

## Invariants

1. **The Docker build context is authoritative.** The frontend build stage may only access
   files that `docker/frontend/Dockerfile` actually makes available through `COPY`.
   Currently these are `src/package*.json`,
   the Angular configuration, `src/frontend`, `src/apps`, `src/tools` and a
   read-only copy of the Dockerfile for checking. **`src/backend` is
   explicitly not copied into the frontend image.**
2. **No backend file readers in frontend tests.** Tests that check Go sources,
   backend registries, distributions or other files that are not copied
   must not run in `check:frontend`. A combined contract must support
   separate variants for the frontend and the complete source tree.
   Backend assertions stay in `check:contracts`; tests must not be dropped
   without replacement.
3. **Fail closed on every build.** At its start, `npm run check:frontend` must
   check the contract itself, run the complete suite again with only the files available in the Docker
   build and prove by a mutation test that an intentional backend file access fails with `ENOENT`. This makes
   the check automatically part of `npm run build:frontend` as well.
4. **Dockerfile and scope must stay in sync.** The scope test checks the
   `COPY` instructions of the build stage against the approved list in
   `src/tools/test-frontend-build-context.mjs`. For an intended change,
   both sides must be adjusted deliberately. Unrecognized `COPY` variants
   or missing input files are hard errors.
5. **A real Angular production build is a release condition.** Static JS checks
   do not replace `ng build --configuration production`. Before a release,
   a successful `docker build -f docker/frontend/Dockerfile .` must exist.
   The CI workflow `.github/workflows/frontend-docker-build-contract.yml`
   runs exactly this build on push and pull request. A red result
   blocks the release approval; repository branch protection must configure this check
   as required.
6. **Isolated tests must see the installed npm dependencies.** The
   Docker build stage runs `npm ci` *before* it copies the frontend source
   code. The temporary source scope from
   `test-frontend-build-context.mjs` must link this existing `node_modules`
   (not install it again or copy it completely), so that
   `require('typescript')` from `test-app-resource-manager.mjs` finds exactly the
   project-specific compiler. The check must verify the actual
   module resolution. A global `npm root -g` is **forbidden**:
   the Node Docker image must not install a global compiler.
7. **No false claims of success.** If the Docker build cannot be run,
   it is documented as *not verified*. Successful
   source tests alone must not count as a successful Docker build.

## Path rule for all frontend contract tests

Frontend tests run both in the monorepo and in the isolated Docker
build stage with the working directory `src/`. Files must therefore
always be read with paths relative to `src/`, for example
`apps/settings/ui/settings.nxsh` (not `../src/apps/settings/ui/settings.nxsh`).
The same applies to `frontend/` and `tools/`.

`src/tools/test-frontend-build-contract.mjs` walks the scripts actually called in
`check:frontend` (including nested
`npm run` commands) and forbids such repository paths already **before** the
expensive isolated test run. The isolated suite stays as the second, authoritative
check. Tests must not silently skip missing files.

## Mandatory development and release checks

From the `src/` directory:

```sh
npm run check:frontend                # automatically including scope + negative test
npm run check:contracts               # all complete backend contracts
npm run check:frontend:production     # needs npm ci / Angular dependencies
```

From the project directory:

```sh
docker build --progress=plain -f docker/frontend/Dockerfile -t nelvi-frontend:contract .
```

In addition, `npm run check:release` in the `src/` directory is the complete
release test run. The manual `check:frontend:docker-context` stays available as a
separate diagnostic command.

## Procedure for new shared frontend/backend contracts

- Backend checks stay in `check:<feature>` under `check:contracts`.
- Frontend-specific checks go into `check:<feature>:frontend` with
  `--frontend-only` (or into an explicitly frontend-specific test script).
- `check:frontend` runs **only** the frontend-specific variant.
- No `COPY src/backend` extension as a supposed quick fix: it would
  create unnecessary build dependencies and soften the architecture boundary.
- Before handover the real Docker build is run; if it is technically
  not available, this is stated openly and no production
  build guarantee is claimed.

## Regression test for the concrete RC10.50/51 error type

`node tools/test-frontend-build-context.mjs --self-test` creates a short-lived
Docker-conformant copy of the frontend, injects an access to
`backend/internal/narstore/runtime_index.go` there and strictly expects a
failed test run with `ENOENT`. The normal source tree stays unchanged.
This is a negative test, not a way of bypassing or switching off the check.
