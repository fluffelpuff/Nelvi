**English** · [Deutsch](VERSIONING.de.md) · [简体中文](VERSIONING.zh-CN.md)

# Nelvi 1.0.0 – Documentation and versioning rules

## Public product version

Nelvi builds use the scheme **`YY.MM.R.YYMMDDN`**, for example `26.11.0.2611121`.
`R` is the revision level: 0 = base version, 1 = R1, 2 = R2. The start menu shows only `YY.MM` with an optional `R1`, `R2` and so on; Settings shows the full installed version.
`YY` are the last two digits of the year from the UTC build date
`YYMMDD`, `MM` is its month and `N` the daily counter without leading zeros (`1`, `2`, `12`, `192`, …).
Every new build reserves exactly one unique number; all build types share the
counter. Stable is a separate, explicit release of an existing image.
The actually installed version is determined by the Docker tag or image digest.

The authoritative target version of the public documentation is **Nelvi 1.0.0**. Public manuals, installation guides, interface documentation and release notes describe this product state without internal development step numbers.

Internal development states may still be distinguished in technical build metadata, test scripts and unpublished development archives. These internal identifiers are **not part of the public 1.0.0 documentation**.

## Source of truth

- For technical statements, the actual source code and the tested interface apply.
- Outdated logs, unapproved drafts and superseded guides must not get into the public documentation distribution.
- The documentation must not claim availability, production approval or platform tests that have not yet been demonstrated.
- Every published local link must resolve within the delivered documentation package.
- The NDK and the operating system may be built separately; the documented API compatibility must be tested together.

## Languages

English is the primary language of the documentation. Every document is also available in German (`.de.md`) and Simplified Chinese (`.zh-CN.md`) next to the English file. Each page starts with links to its other languages. If a translation differs from the English text, the English text applies.

## Publication

The public export is an explicit **allowlist** of approved documents. Files outside this allowlist must not be published by accident because of their location in the monorepo.

## Source archive and generated artifacts

The complete Nelvi source ZIP contains source, dependency lockfiles,
configuration, resources and build scripts, not compiled application packages,
Docker images, frontend outputs or native host binaries. Installation and
update compile the required artifacts through the existing managed build
process. Local build outputs and their checksums remain outside the source
ZIP; the archive itself has a separate SHA-256 checksum. The independent NDK
platform releases are unaffected by this distinction.
