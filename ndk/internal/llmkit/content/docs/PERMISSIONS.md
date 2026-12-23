**English** · [Deutsch](PERMISSIONS.de.md) · [简体中文](PERMISSIONS.zh-CN.md)

# Nelvi 1.0.0 – Permissions and security boundaries

## Several independent checks

Whether an app is visible and usable depends on the **package state**, the **organization release/audience**, the **user permissions** and the **permission of the specific API operation**. These checks are not interchangeable. Installing a package is neither its organization-wide release nor permission to make arbitrary API calls.

- The manifest names the required permissions and optionally a `launchPermission` for catalog visibility and start.
- The Core defines per method `appCallable`, optional static `permissions` and, where needed, `dynamicPermission`.
- Dynamic methods (for example `entities.*`, `files.*` and `settings.*`) also check the resource and the tenant context.
- The tenant boundary stays limited to the direct organization and its permitted descendants. A management right that sounds global gives no automatic access to other tenant branches.

## Service capabilities

`nelvi.services.invoke` is a declarative capability for container services. It only allows calls to the API methods released in the service's own `service.serviceDependencies` manifest, through the existing NService host bridge. The Core also checks the API permission on both sides, the service version, the organization assignment and runtime readiness. This capability is not a user permission and grants apps or signed-in users no additional RPC access.

## Package trust

NAR signatures use Ed25519. A successful cryptographic signature check does **not** mean that a particular Nelvi installation trusts the issuer. An authorized administrator must observe installation and trust policies separately.

## Nexa

A program reaches only the functions and tags that Nelvi provides; browser and Node APIs are not available. This boundary complements, but does **not** replace, server-side authorization.

## Diagnostics and release

The NDK validates the package structure and certain source data. The NAR installation diagnostics check further states but do not test every real runtime path. Before production use, the permissions, organization changes, start behavior and side effects of the app must be checked in a Nelvi instance.

More details are in the [App API catalog](APP-API.md), the [organization model](ORGANIZATIONS.md) and the [NAR specification](NAR.md).
