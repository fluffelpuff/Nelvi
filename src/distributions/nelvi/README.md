**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Official Nelvi distribution recipe

This directory is the source definition for the official Nelvi distribution.

`distribution.json` is authoritative for artifact selection, lifecycle policy, base product branding and presentation defaults. Finished NAR files live under `artifacts/`; selected product branding files live under `branding/`. Application source remains under repository-level `apps/` and is not part of the runtime distribution.

The current official system apps are explicitly `required=true`, `removable=false`, `disableable=false`, `replaceable=false`, `managed=true`. Those values are distribution policy, not Core special-cases.

Build from the repository root with `npm run build:distribution` or explicitly with `npm run build:distribution:nelvi`. The result is the one image tree under `dist-distribution/image/`.
