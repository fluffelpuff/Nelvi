**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Nelvi NService reference integration

Three complete `.nservice` source projects built with the **existing** Nelvi NDK source contract. No new Core API, storage system, RPC transport, secret store, file transfer or worker queue is introduced.

## Projects and capabilities

1. `profile` — typed organization config, service-owned data and optional organization-secret binding.
2. `documents` — canonical bundle-scoped File Service upload/download/version tickets, event emission.
3. `workflow` — Core-mediated Service-to-Service RPC, namespaced events, notifications and the existing PHP NAR worker queue.

All three are `node` container services; `workflow` additionally embeds a PHP NAR worker. They use the NDK-generated Node SDK verbatim.

## Local build (NDK installed)

```sh
for service in profile documents workflow; do
  (cd "$service" && node --test test/*.test.mjs && ndk validate . && ndk build)
done
```

Artifacts are written to each project's `dist/` directory; the release ZIP also includes these **unsigned** reference artifacts for inspection. Before production import, sign artifacts with the existing `ndk sign` command and configure appropriate publisher trust in Core.

## Installation and organizations

Use the **Admin Center**, not the Background app. Install and enable `profile` and `documents`, then `workflow`. Assign all three to the same organization using existing NAR organization management. Configure `profile.label`, `documents.max-note-bytes`, and `workflow.workflow-name` as desired. Optionally bind `profile`'s `integration.token` alias to an existing organization Secret; its value is never exposed by the example API. The workflow deliberately has two explicit service dependencies and cannot call undeclared methods.

The consuming App or administrator must hold method-specific permissions when invoking these APIs; merely installing them is not an authorization grant. Worker execution additionally requires the existing Core PHP worker runtime.

## End-to-end scenario

Invoke `org.example.workflow.run` with `{"name":"demo","content":"Hello"}` via an already authorized app or Core integration. It calls `org.example.profile.describe`, stores a note via `org.example.documents.save`, publishes the `org.example.workflow.completed` event, and creates a notification. `org.example.documents.read` with `{"name":"demo"}` reads the note via a File Service download ticket. `org.example.workflow.queue-receipt` with `{"reference":"demo"}` starts the declared NAR PHP worker asynchronously. Observe service and worker activity in Background; use Admin Center for changes.

These are development references, not functional SMTP integration or an application UI. They are not automatically installed in a Nelvi distribution. Real Docker networking, publisher trust, and user authorization must be verified against a running Nelvi installation.
