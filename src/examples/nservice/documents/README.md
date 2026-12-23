**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Documents — NService reference project

Reference application source. Use the unmodified NDK-generated SDK in `sdk/`, the existing Core host-call bridge and NAR packaging contract.

Run `node --test test/*.test.mjs` locally, then `ndk validate .` and `ndk build`. Install the resulting `dist/org.example.documents.nservice` through the Admin Center. NService containers require a configured Docker Engine; unit tests do not simulate network isolation or a Docker deployment.

Methods: `save`, `read`, `versions`. Uses only the canonical bundle File Service and single-use transfer tickets. `nelvi.files.use` is required. Events are namespaced `org.example.documents.saved`. Each service bundle has its own isolated file scope.
