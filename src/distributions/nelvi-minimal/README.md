**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Nelvi Minimal distribution recipe

`nelvi-minimal` proves that a different image composition and base branding can be built from the same Nelvi Core without a Core fork.

It selects no optional distribution artifacts. The shared Core embeds `nelvi.admin-center`, `nelvi.files`, `nelvi.settings` and `nelvi.terminal`; their immutable Core ownership and user permissions are independent of the distribution. This recipe carries its own `distribution.json` plus branding assets.

Build it with `npm run build:distribution:nelvi-minimal`. The result replaces the single image staging tree at `dist-distribution/image/`; it is never installed beside another distribution in one running instance.
