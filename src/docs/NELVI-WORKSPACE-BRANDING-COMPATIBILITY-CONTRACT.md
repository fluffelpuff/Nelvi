**English** · [Deutsch](NELVI-WORKSPACE-BRANDING-COMPATIBILITY-CONTRACT.de.md) · [简体中文](NELVI-WORKSPACE-BRANDING-COMPATIBILITY-CONTRACT.zh-CN.md)

# Nelvi Workspace — Branding & Technical Namespace Compatibility Contract

## Product identity

The official human-facing product name of this distribution is **Nelvi Workspace**.

The official product logo MUST display **Nelvi Workspace**. Login/boot branding, document/window identity, product metadata and other product-level UI MUST use **Nelvi Workspace** rather than the former standalone product label `Nelvi`.

Alternate distribution variants may append a distribution qualifier (for example **Nelvi Workspace Minimal**) while keeping the same Nelvi Workspace product family.

`Nelvi Workspace` is a branding/product identity. It does **not** rename the technical Nelvi platform namespace or the parent Nelvi brand.

## Stable technical namespace

A branding change MUST NOT rename an existing technical contract solely to match the visible product name.

The following established namespaces remain stable unless a separate, explicitly versioned breaking API migration is approved:

- HTTP/data-plane/backend routes: `/_nelvi/...`
- RPC methods, event topics, permissions, app/component identifiers and similar namespaced identifiers: `nelvi....`
- environment/configuration variables: `NELVI_...`
- binaries, containers, images and technical package/artifact names that already use it: `nelvi-...`
- Nelvi schemas/media-types/protocol identifiers such as `nelvi.*`, `nelvi/...` and `application/nelvi-*`

Examples that remain valid after the visible rebrand:

- `/_nelvi/files/upload`
- `/_nelvi/distribution/branding`
- `nelvi.files`
- `nelvi.identity.updated`
- `nelvi.files.use`
- `NELVI_HEALTH_RECOVERY_MIN_INTERVAL`
- `nelvi-core`

## Rule for new interfaces

When a new interface belongs to an area that already has an established Nelvi namespace/prefix, it MUST use the same established prefix and naming convention.

Examples:

- a new backend-owned HTTP route belongs below `/_nelvi/...` when that subsystem already uses the Nelvi backend route namespace;
- a new RPC method, event topic or permission uses the existing `nelvi.` namespace when its family is namespaced that way;
- a new Nelvi environment variable uses `NELVI_`;
- a new technical binary/container in an existing `nelvi-` family keeps `nelvi-`.

If a subsystem intentionally has no prefix today, this contract does not require inventing one merely for branding. Follow that subsystem's existing contract.

## Breaking changes

Changing a technical prefix is an API/protocol migration, not a branding task. It requires its own versioned compatibility plan, migration path and contract update.

Therefore the visible rename:

`Nelvi` → `Nelvi Workspace`

MUST NOT by itself produce technical renames such as:

- `/_nelvi/...` → `/_nelvi_workspace/...`
- `nelvi.*` → `nelvi.workspace.*` as a blanket namespace migration
- `NELVI_*` → `NELVI_WORKSPACE_*`
- `nelvi-core` → `nelvi-workspace-core`

Visible UI strings, logos, titles, login/boot branding and product metadata use **Nelvi Workspace** while these technical contracts remain **Nelvi**-namespaced.
