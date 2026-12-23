**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# System-Surface-Smoke (Phase 6, opt-in)

A minimal NService container implementing the existing `nelvi.service/1`
invocation envelope and a *private* `/ui/` HTML/asset/WebSocket path. No
new Docker control path, public port, SDK, or externally accessible URL is
introduced. This is a diagnostic fixture, **not** a trusted system surface by
itself and **not** automatically part of the official Nelvi distribution.

Run locally with `node --test test/*.test.mjs`. Build with the existing NDK:
`ndk validate . && ndk build`. To exercise the actual browser integration, the
operator must include both this service artifact and a calling NAPP in a
**separately reviewed immutable distribution**, pin their SHA-256 hashes in
`systemUiSurfaces`, and provision the HTTPS system-UI origin. Installing this
NAR manually or setting `system: true` does not authorize a surface. The
normal distribution remains fail-closed. Do not expose port 7070 on the host.

The fixed route for the opt-in manifest is `/ui/`; `surfaceId` can be `smoke`.
The service emits a `pong` WebSocket reply and answers the Workspace `hello`
message with a `ready` event. The `/ui/redirect` route intentionally attempts
an external redirect and MUST be rejected by the Core reverse proxy.

## Optional staging end-to-end

The prebuilt source ZIP carries `src/distributions/nelvi-phase6-smoke`. Set
`NELVI_DISTRIBUTION=nelvi-phase6-smoke` on an isolated Docker installation,
configure `NELVI_PUBLIC_ORIGIN` and `NELVI_SYSTEM_UI_HOST` for separate HTTPS
hosts, and start the normal Nelvi stack. In Admin Center start the fixture for
the active organization. In Test Center select **System-Surface-Smoke**. The
Core must enforce both SHA pins and the active organization before embedding.
