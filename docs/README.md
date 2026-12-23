**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Nelvi 1.0.0 – Documentation portal

The [public documentation](public/README.md) is the **only authoritative product specification** for Nelvi 1.0.0. Its [technical interfaces](public/TECHNICAL-SPECIFICATIONS.md) and [operating guides](public/DEPLOYMENT.md) are consolidated. Until the release check has passed, the documentation set is a draft.

English is the primary language of the documentation. Every page is also available in German (`.de.md`) and Simplified Chinese (`.zh-CN.md`); if a translation differs, the English page applies.

## Responsibilities

- `public/` – public documentation, bound to the version and exportable only through an allowlist
- `NELVI-FRONTEND-DOCKER-BUILD-CONTRACT.md` – internal frontend build and Docker scope contract
- `NELVI-NDK-BUILD-CONTRACT.md` – internal NDK packaging contract

## Maintenance and export

```sh
cd src
npm run check:documentation
npm run audit:documentation
npm run export:documentation
```

The source checks for NAR, Nexa, the App API and operations run only in the complete monorepo. The frontend Docker container deliberately contains no Go backend files. Changes to public documents must pass all checks; additional files can be exported only after they are added to `docs/public/manifest.json`.

Further entry points: [Project overview](entrypoints/README.md) and [Release status](entrypoints/RELEASE.md).
