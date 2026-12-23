**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Nelvi distribution recipes

This repository can contain multiple **build-time recipes**, but a built Nelvi image and a running Nelvi instance contain exactly one selected distribution.

Current recipes:

- `nelvi/` — full official Nelvi system surface.
- `nelvi-minimal/` — Files, Settings and System Information only; kept as the custom-distribution architecture proof.

Every recipe uses `nelvi.distribution/v1` and defines artifact selection, lifecycle policies, base product branding and presentation defaults. Branding assets selected by `distribution.json` live below the recipe's `branding/` directory and are copied by the distribution builder into the one runtime tree.

The selected recipe is materialized to `dist-distribution/image/`. `NELVI_DISTRIBUTION` is a build-time selector, not a runtime setting, and Nelvi has no distribution switcher.

Organization branding is not a replacement distribution. It will remain a small overlay on the selected distribution identity.

## Independent distribution build outputs (S14ad)

From `src/`, run `npm run build:distribution:variants` to materialize each
recipe as a **separate**, complete distribution image at
`dist-distribution/variants/<recipe-directory>/image/`. The command reuses the
existing NAR packager and the canonical `nelvi-distribution build` entry point;
it does not create a new runtime format or install multiple distributions in
one Nelvi world.

Use `node tools/build-image-distribution.mjs --all --dry-run` to preview every
artifact and destination before performing writes. To build one variant, use
`node tools/build-image-distribution.mjs --distribution nelvi --output
 dist-distribution/image` (on one line). Absolute output paths are supported.

The `nelvi-minimal` development recipe currently declares no selected NAPPs;
its generated image therefore contains only its distribution manifest and
branding. Core-embedded system apps remain owned by Core. The
`nelvi-phase6-smoke` recipe is for development tests, not a production product.
These independent images are **distribution payloads**, not complete Docker
installers; the host still chooses exactly one distribution when building its
Core image.

## Source-only Nelvi release ZIPs

The ZIP contains no generated NAPP, NAR or host binary. `nelvi.sh` builds
host/Egress binaries and the canonical host compiler generates Core apps and
the selected distribution before release staging. Docker Core/file-service
builds use the same Go compiler. For local developer/CI tests, run
`npm run build:distribution-artifacts` from `src/` (Go 1.27.4, a C compiler and
libpq/libcurl/hiredis development headers are required by the existing NAR
CLI). `npm run check:version` builds and verifies the local test artifacts.
The opt-in smoke recipe's caller digest is refreshed by the maintainer's
version sync, and verified, never silently replaced, during builds.
