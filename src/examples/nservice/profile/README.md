**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Profile — NService reference project

Reference application source. Use the unmodified NDK-generated SDK in `sdk/`, the existing Core host-call bridge and NAR packaging contract.

Run `node --test test/*.test.mjs` locally, then `ndk validate .` and `ndk build`. Install the resulting `dist/org.example.profile.nservice` through the Admin Center. NService containers require a configured Docker Engine; unit tests do not simulate network isolation or a Docker deployment.

Methods: `describe` (typed configuration and service-owned data), `credential-ready` (returns only whether optional organization secret alias `integration.token` is bound). Administrators must bind a secret before using `credential-ready`. Never expose secret values.
