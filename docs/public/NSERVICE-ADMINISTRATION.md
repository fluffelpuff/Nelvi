**English** · [Deutsch](NSERVICE-ADMINISTRATION.de.md) · [简体中文](NSERVICE-ADMINISTRATION.zh-CN.md)

# Nelvi 1.0.0 – NService administration

NService is administered centrally through the existing **Admin Center**. Background management (`nelvi.background`) serves only to observe activities, runtime state, health and worker activities. It contains no administrative NService control actions and has no `nelvi.platform.manage` app permission.

## Admin Center

The NService area is shown to platform administrators in the Admin Center. It uses the existing Core and NAR interfaces:

- `nar.artifacts.install` and the existing NAR store for installing and updating `.nservice` artifacts;
- `nar.installations.enable`, `nar.installations.disable`, `nar.installations.rollback` and `nar.installations.uninstall` for the package lifecycle;
- `organizations.bundles.assign` and `organizations.bundles.unassign` for organization assignments;
- `nar.services.start`, `nar.services.stop` and `nar.services.restart` for service instances;
- `nar.services.inspect` and `nar.services.logs` for diagnostics;
- `nar.services.config.get` and `nar.services.config.set` for the existing typed service configuration;
- `nar.services.secrets.bindings`, `nar.services.secrets.bind` and `secrets.list` for declared organization-related secret aliases.

No additional service stores, configuration systems, secret stores, RPC transports or file systems are introduced.

## Organization access

Platform administrators can manage service instances and their configuration across organizations. A service bundle is still assigned to organizations through the existing organization bundle mechanism. A service can be started only in an organization to which its bundle is assigned and in which it is enabled.

Regular organization administrators stay limited to their existing organization branch. Listing secrets across organizations through `secrets.list` is allowed only for platform administrators and still returns only secret metadata, never secret values.

## Background management

`nelvi.background` shows service activities and status information. Start, stop, restart, package installation, configuration, secret assignment, updates and rollbacks are performed only in the Admin Center.

## Lasting start and stop request

The service runtime manager distinguishes between the current container state (`state`)
and the administratively requested state (`desiredState`). The requested state is
either `running` or `stopped` and is returned by the existing Core status API.

An administrative stop is stored permanently in the **existing Core settings store**.
This way, an organization service that was started automatically is **not**
reactivated unintentionally after a Core restart. Only the explicit
administrative action Start or Restart lifts the stop again.
Automatic app dependency starts and the reconciliation cycle respect
the administratively stopped state.

If a stop happens during a deployment, the running deployment is
aborted, the service token becomes invalid at once and the final
container stop operation is serialized behind the deployment that may still be
running out. The Docker runtime still uses the existing
graceful stop mechanisms. On its own regular restart, the Core does not stop
all Docker containers that keep running; their requested states
are reconciled at the next start.

This implementation needs no separate NService database and no second
lifecycle manager. The actual Docker isolation must still be checked in a
real target installation.

## Reference services

The new source projects under `src/examples/nservice/{profile,documents,workflow}` are complete NDK projects. They demonstrate organization-related configuration and secret binding, the existing File Service with transfer tickets, Core-mediated service RPC, notifications, events and an example job processed through the existing PHP NAR worker runtime. The projects are not installed automatically. The generated reference artifacts are unsigned and must be signed with the NDK before a trust-based installation. Control happens only in the Admin Center; `nelvi.background` stays read-only.
