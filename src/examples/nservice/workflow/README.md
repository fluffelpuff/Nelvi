**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Workflow — NService reference project

Reference application source. Use the unmodified NDK-generated SDK in `sdk/`, the existing Core host-call bridge and NAR packaging contract.

Run `node --test test/*.test.mjs` locally, then `ndk validate .` and `ndk build`. Install the resulting `dist/org.example.workflow.nservice` through the Admin Center. NService containers require a configured Docker Engine; unit tests do not simulate network isolation or a Docker deployment.

Methods: `run` and `queue-receipt`. Requires both the `profile` and `documents` reference services installed, active and assigned to the same organization. Uses the existing `services.invoke` transport and declared methods. `queue-receipt` requires the existing PHP NAR worker executor on the Core node; the service container itself runs Node.js. The example is intentionally offline: it does not perform SMTP or public Internet calls.
