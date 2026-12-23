# Nelvi 1.0.0 — LLM Development Kit

This archive contains documentation for creating Nelvi `.napp` applications with the **Nelvi Developer Kit (NDK)**. Upload the ZIP to an AI assistant together with your app requirements. The assistant can prepare an app project; you use the NDK to validate and build it.

## Read first

1. `AI_INSTRUCTIONS.md` — binding generation rules and unsupported assumptions.
2. `docs/NAR.md` — `app.json`, NAR format and package rules.
3. `references/NEXA_COMPONENTS.md` — all tags with properties, slots and events.
4. `references/NEXA_API.md` + `sdk/nexa/` — all host functions with permissions, and the Nexa declarations.
5. `docs/NEXA.md` — how applications work in Nelvi (German).
6. `docs/APP-API.md` + `docs/PERMISSIONS.md` — Core methods and authorization boundaries.
7. `docs/DESKTOP-UX.md` — binding cross-app desktop layout and interaction patterns.
8. `examples/` — NDK-buildable source projects.
9. `FULL_LLM_CONTEXT.md` — convenience combined context, generated from the canonical public docs.

## Build workflow

```sh
ndk create --id org.example.myapp myapp
# replace the generated files with the files produced by your AI assistant
cd myapp
ndk validate .
ndk build
ndk validate dist/org.example.myapp.napp
```

A built package is **not** proof of working runtime behavior. Install and test it in a compatible Nelvi OS instance. Packages require appropriate installation rights and organizational assignment. `ndk dev` watches and rebuilds. `ndk dev --preview` additionally serves an offline browser preview; it does not emulate Core or a full Nelvi OS session.

## Scope and provenance

Target platform: **Nelvi OS 1.0.0**. The public technical documents are copied unchanged from `docs/public/`; the additional English references are copied unchanged from the NDK. The Nexa declarations are those the system applications are built with; `ndk` uses the same Go NAR builder/validator as the OS. The public documentation is a release **draft** until production and integration gates pass.

**Limit:** The Core-method catalog identifies app-callable methods and permission requirements. It does **not** document all per-method request/response schemas. AI assistants must not infer an unlisted request shape and present it as supported. Verify concrete payloads via real schema/runtime descriptions before using a method.
