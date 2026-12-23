**English** · [Deutsch](APP-API.de.md) · [简体中文](APP-API.zh-CN.md)

# Nelvi 1.0.0 – Core API for apps

## Contract source

The Core method `system.api.describe` provides the current method description at runtime. An app may only use methods that are `appCallable`. In addition, the server checks static rights and, for `dynamicPermission`, the concrete resource and context rights. The following catalog is **no general release for all apps**.

With a separate Enterprise Workspace deployment, the Core additionally limits the method description and method execution to the respective access. Methods not permitted in the Consumer Workspace return `WORKSPACE_ADMIN_REQUIRED`, regardless of the administrator role. The other app and resource rights stay in effect.

In the Enterprise Consumer Workspace, runtime session reads, lifecycle actions and session events are limited to the caller’s own sessions in the active organization and the originally admitted verified Workspace domain, even for an administrator. The optional `accessScope` field in runtime session results is Core-assigned, opaque authority information; apps cannot supply, change or use it to authenticate. An unbound legacy runtime is not admitted on a split Enterprise ingress. Native stream attachments and runtime recovery also retain the original Workspace admission. Provider reads omit internal endpoint and metadata fields; development fixture providers and administrative provider inventory events are excluded. Administrative native installation, image preparation and finalization jobs are not exposed through consumer job methods or job events. Terminal reconnects remain bound to the original workspace host and ingress; terminal background commands and output revalidate the current domain assignment. OAuth resource streams revalidate the original Core session, domain, app authorization and connection while streaming and stop when that authority is no longer valid. Apps must handle access denials and stream cancellation without retrying through another ingress.

Interactive worker commands, NAR workers and addon-delegated worker jobs retain their Core-assigned original Workspace access scope. Consumer job reads, cancellation and job events require the same verified domain, active organization and owner. `accessScope` in job results is opaque read-only metadata, not an input or a credential. Nested worker jobs inherit the original scope. Scoped jobs and addon host calls revalidate current access; unbound interactive jobs are not admitted after an Enterprise ingress split. Autonomous service and schedule jobs retain their own service authority.

An app calls methods through the functions from [NEXA.md](NEXA.md), for example:

```text
SystemInfoView info = await nelvi::SystemInfo();
```

The respective method, its data model, the organization and all required permissions must actually exist. The catalog contains method flags, but not all method-specific parameter and response schemas. These must be checked against the respective schema registrations or the runtime description.

## Nested IAM groups

Group creation and update (`groups.create`, `groups.update`, `organizations.groups.create`, `organizations.groups.update`) accept `memberGroupIds` (optional array of same-scope group IDs). Omission preserves links on update; an empty array removes them. Responses expose these direct links. Membership of a child implies membership of its parents, transitively. Cycles, unknown and cross-organization groups and built-in groups as children are rejected. Only platform-root administrators can change global/root links. Global administrative ingress evaluates current effective global membership for human accounts; organization-only membership cannot grant it. Management assignment lists contain direct assignments, while session identity and authorization contain resolved groups and effective role. `assignedRole` identifies the persisted role when admin authority is resolved. Do not copy effective session groups into editable direct assignments.

## Error form

Errors are reported back in a structured way through the Nelvi protocol, for example with `code`, `message`, `category`, `retryable` and `details`. Clients must expect permission errors, invalid parameters and unavailable resources; do not treat error responses as empty successful results.

## App-callable Core methods

The table comes from `src/backend/internal/server/method_registry.go`. "Dynamic check" means an additional context- or resource-related server check. The table is compared against the registry on every complete documentation check.

<!-- BEGIN GENERATED:CORE-APP-METHODS -->
| Method (`appCallable`) | Read-only | Dynamic check | Static permissions |
| --- | --- | --- | --- |
| `addons.audit.list` | yes | no | `nelvi.addons.read`, `nelvi.audit.read` |
| `addons.health` | yes | no | `nelvi.addons.read` |
| `addons.status` | yes | no | `nelvi.addons.read` |
| `apps.catalog` | yes | no | — |
| `apps.services.invoke` | no | yes | — |
| `apps.services.prepare` | no | yes | — |
| `audit.commands.list` | yes | no | `nelvi.audit.read` |
| `auth.oauth2.connection.disconnect` | no | no | `nelvi.oauth2.connect` |
| `auth.oauth2.connection.open` | no | no | `nelvi.oauth2.connect` |
| `auth.oauth2.connection.request` | no | no | `nelvi.oauth2.request` |
| `auth.oauth2.connection.start` | no | no | `nelvi.oauth2.connect` |
| `auth.oauth2.connection.stream` | no | no | `nelvi.oauth2.request` |
| `auth.oauth2.connections` | yes | no | `nelvi.oauth2.connect` |
| `auth.oauth2.my-connections` | yes | no | `nelvi.settings.read` |
| `auth.oauth2.my-disconnect` | no | no | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.delete` | no | no | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.list` | yes | no | `nelvi.settings.read` |
| `auth.oauth2.providers.manage.save` | no | no | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.subject.bind` | no | no | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.subject.unbind` | no | no | `nelvi.settings.write` |
| `background.status` | yes | no | `nelvi.background.read` |
| `bundles.disable` | no | no | `nelvi.bundles.manage` |
| `bundles.enable` | no | no | `nelvi.bundles.manage` |
| `bundles.install` | no | no | `nelvi.bundles.manage` |
| `bundles.list` | yes | no | `nelvi.bundles.read` |
| `bundles.prepare` | no | no | `nelvi.bundles.manage`, `nelvi.files.use` |
| `bundles.rollback` | no | no | `nelvi.bundles.manage` |
| `bundles.uninstall` | no | no | `nelvi.bundles.manage` |
| `commands.execute` | no | yes | — |
| `compose.domains.bind` | no | no | `nelvi.organizations.manage` |
| `compose.domains.list` | yes | no | `nelvi.organizations.manage` |
| `compose.domains.remove` | no | no | `nelvi.organizations.manage` |
| `compose.pages.archive` | no | no | `nelvi.organizations.manage` |
| `compose.pages.create` | no | no | `nelvi.organizations.manage` |
| `compose.pages.get` | yes | no | `nelvi.organizations.read` |
| `compose.pages.list` | yes | no | `nelvi.organizations.read` |
| `compose.pages.revisions` | yes | no | `nelvi.organizations.read` |
| `compose.pages.seo.update` | no | no | `nelvi.organizations.manage` |
| `compose.pages.update` | no | no | `nelvi.organizations.manage` |
| `compose.publications.list` | yes | no | `nelvi.organizations.manage` |
| `compose.publications.publish` | no | no | `nelvi.organizations.manage` |
| `compose.publications.restore` | no | no | `nelvi.organizations.manage` |
| `compose.publications.unpublish` | no | no | `nelvi.organizations.manage` |
| `compose.sites.archive` | no | no | `nelvi.organizations.manage` |
| `compose.sites.chrome.update` | no | no | `nelvi.organizations.manage` |
| `compose.sites.create` | no | no | `nelvi.organizations.manage` |
| `compose.sites.get` | yes | no | `nelvi.organizations.read` |
| `compose.sites.list` | yes | no | `nelvi.organizations.read` |
| `compose.sites.media.update` | no | no | `nelvi.organizations.manage` |
| `compose.sites.project.assign` | no | no | `nelvi.organizations.manage` |
| `compose.sites.templates.resolve` | yes | no | `nelvi.organizations.read` |
| `compose.sites.templates.update` | no | no | `nelvi.organizations.manage` |
| `compose.sites.theme.update` | no | no | `nelvi.organizations.manage` |
| `compose.sites.update` | no | no | `nelvi.organizations.manage` |
| `compose.submissions.delete` | no | no | `nelvi.organizations.manage` |
| `compose.submissions.list` | yes | no | `nelvi.organizations.manage` |
| `compose.templates.libraries.list` | yes | no | `nelvi.organizations.read` |
| `compose.templates.libraries.update` | no | no | `nelvi.organizations.manage` |
| `compose.templates.projects.create` | no | no | `nelvi.organizations.manage` |
| `compose.templates.revisions.list` | yes | no | `nelvi.organizations.read` |
| `compose.templates.revisions.restore` | no | no | `nelvi.organizations.manage` |
| `entities.create` | no | yes | — |
| `entities.delete` | no | yes | — |
| `entities.get` | yes | yes | — |
| `entities.query` | yes | yes | — |
| `entities.update` | no | yes | — |
| `files.archive.list` | yes | yes | — |
| `files.copy` | no | yes | — |
| `files.delete` | no | yes | — |
| `files.download.create` | no | yes | — |
| `files.folder.create` | no | yes | — |
| `files.grants.set` | no | yes | — |
| `files.list` | yes | yes | — |
| `files.move` | no | yes | — |
| `files.quota` | yes | no | `nelvi.files.use` |
| `files.roots` | yes | yes | — |
| `files.shared.children` | yes | yes | — |
| `files.shares.set` | no | yes | — |
| `files.shares.targets` | yes | yes | — |
| `files.stat` | yes | yes | — |
| `files.status` | yes | yes | — |
| `files.upload.create` | no | yes | — |
| `files.versions.list` | yes | yes | — |
| `files.versions.restore` | no | yes | — |
| `groups.create` | no | no | `nelvi.groups.manage` |
| `groups.delete` | no | no | `nelvi.groups.manage` |
| `groups.list` | yes | no | `nelvi.groups.manage` |
| `groups.update` | no | no | `nelvi.groups.manage` |
| `jobs.cancel` | no | yes | — |
| `jobs.clear-terminal` | no | no | `nelvi.jobs.manage` |
| `jobs.get` | yes | yes | — |
| `jobs.list` | yes | no | `nelvi.jobs.read` |
| `jobs.remove` | no | no | `nelvi.jobs.manage` |
| `jobs.retry` | no | no | `nelvi.jobs.manage` |
| `jobs.status` | yes | no | `nelvi.jobs.read` |
| `nar.addons.api.call` | no | yes | — |
| `nar.addons.command.execute` | no | yes | — |
| `nar.addons.list` | yes | no | `nelvi.addons.read` |
| `nar.artifacts.capabilities` | yes | no | `nelvi.bundles.read` |
| `nar.artifacts.inspect` | yes | no | `nelvi.bundles.manage`, `nelvi.files.use` |
| `nar.artifacts.install` | no | no | `nelvi.bundles.manage`, `nelvi.files.use` |
| `nar.bundles.disable` | no | no | `nelvi.bundles.manage` |
| `nar.bundles.enable` | no | no | `nelvi.bundles.manage` |
| `nar.bundles.install` | no | no | `nelvi.bundles.manage`, `nelvi.files.use` |
| `nar.bundles.list` | yes | no | `nelvi.bundles.read` |
| `nar.bundles.uninstall` | no | no | `nelvi.bundles.manage` |
| `nar.components.list` | yes | no | `nelvi.bundles.read` |
| `nar.event-subscriptions.list` | yes | no | `nelvi.background.read` |
| `nar.inbox.inspect` | yes | no | `nelvi.bundles.manage` |
| `nar.inbox.install` | no | no | `nelvi.bundles.manage` |
| `nar.inbox.list` | yes | no | `nelvi.bundles.manage` |
| `nar.installations.diagnose` | yes | no | `nelvi.bundles.read` |
| `nar.installations.disable` | no | no | `nelvi.bundles.manage` |
| `nar.installations.enable` | no | no | `nelvi.bundles.manage` |
| `nar.installations.get` | yes | no | `nelvi.bundles.read` |
| `nar.installations.list` | yes | no | `nelvi.bundles.read` |
| `nar.installations.rollback` | no | no | `nelvi.bundles.manage` |
| `nar.installations.uninstall` | no | no | `nelvi.bundles.manage` |
| `nar.native-images.list` | yes | no | `nelvi.bundles.manage` |
| `nar.native-install-jobs.list` | yes | no | `nelvi.bundles.manage` |
| `nar.schedules.list` | yes | no | `nelvi.background.read` |
| `nar.services.config.get` | yes | no | `nelvi.organizations.read` |
| `nar.services.config.set` | no | no | `nelvi.organizations.manage` |
| `nar.services.inspect` | yes | no | `nelvi.background.read` |
| `nar.services.list` | yes | no | `nelvi.background.read` |
| `nar.services.logs` | yes | no | `nelvi.platform.manage` |
| `nar.services.restart` | no | no | `nelvi.platform.manage` |
| `nar.services.secrets.bind` | no | no | `nelvi.organizations.manage`, `nelvi.secrets.manage` |
| `nar.services.secrets.bindings` | yes | no | `nelvi.organizations.read`, `nelvi.secrets.read` |
| `nar.services.start` | no | no | `nelvi.platform.manage` |
| `nar.services.stop` | no | no | `nelvi.platform.manage` |
| `nar.workers.list` | yes | no | `nelvi.background.read` |
| `nar.workers.start` | no | yes | — |
| `network.audit.list` | yes | no | `nelvi.network.read` |
| `network.request` | no | yes | — |
| `network.status` | yes | no | `nelvi.network.read` |
| `organizations.archive` | no | no | `nelvi.organizations.manage` |
| `organizations.assignments.list` | yes | no | `nelvi.organizations.manage` |
| `organizations.branding.get` | yes | no | `nelvi.organizations.read` |
| `organizations.branding.update` | no | no | `nelvi.organizations.manage` |
| `organizations.bundles.assign` | no | no | `nelvi.organizations.manage` |
| `organizations.bundles.audience.set` | no | no | `nelvi.organizations.manage` |
| `organizations.bundles.list` | yes | no | `nelvi.organizations.read` |
| `organizations.bundles.unassign` | no | no | `nelvi.organizations.manage` |
| `organizations.create` | no | no | `nelvi.organizations.manage` |
| `organizations.delete` | no | no | `nelvi.organizations.manage` |
| `organizations.domains.access.update` | no | no | — |
| `organizations.domains.audience.options` | yes | no | — |
| `organizations.domains.available-for-compose` | yes | no | — |
| `organizations.domains.delegations.list` | yes | no | — |
| `organizations.domains.delegations.set` | no | no | — |
| `organizations.domains.delete` | no | no | — |
| `organizations.domains.list` | yes | no | — |
| `organizations.domains.save` | no | no | — |
| `organizations.domains.verify` | no | no | — |
| `organizations.groups.create` | no | no | `nelvi.organizations.manage` |
| `organizations.groups.delete` | no | no | `nelvi.organizations.manage` |
| `organizations.groups.list` | yes | no | `nelvi.organizations.read` |
| `organizations.groups.update` | no | no | `nelvi.organizations.manage` |
| `organizations.hierarchy` | yes | no | `nelvi.organizations.read` |
| `organizations.list` | yes | no | `nelvi.organizations.read` |
| `organizations.me` | yes | no | `nelvi.organizations.read` |
| `organizations.migration.report` | yes | no | `nelvi.organizations.manage` |
| `organizations.move` | no | no | `nelvi.organizations.manage` |
| `organizations.path` | yes | no | `nelvi.organizations.read` |
| `organizations.permissions.list` | yes | no | `nelvi.organizations.read` |
| `organizations.restore` | no | no | `nelvi.organizations.manage` |
| `organizations.storage.list` | yes | no | `nelvi.organizations.read` |
| `organizations.storage.set` | no | no | `nelvi.organizations.manage` |
| `organizations.update` | no | no | `nelvi.organizations.manage` |
| `organizations.users.assignment.update` | no | no | `nelvi.organizations.manage` |
| `organizations.users.create` | no | no | `nelvi.organizations.manage` |
| `organizations.users.delete` | no | no | `nelvi.organizations.manage` |
| `organizations.users.list` | yes | no | `nelvi.organizations.manage` |
| `organizations.users.password` | no | no | `nelvi.organizations.manage` |
| `organizations.users.update` | no | no | `nelvi.organizations.manage` |
| `permissions.catalog` | yes | no | `nelvi.groups.manage` |
| `registry.reload` | no | no | `nelvi.registry.reload` |
| `registry.snapshot` | yes | no | `nelvi.registry.read` |
| `repositories.add` | no | no | `nelvi.repositories.manage` |
| `repositories.catalog` | yes | no | `nelvi.repositories.read` |
| `repositories.install` | no | no | `nelvi.repositories.manage` |
| `repositories.list` | yes | no | `nelvi.repositories.read` |
| `repositories.refresh` | no | no | `nelvi.repositories.manage` |
| `repositories.remove` | no | no | `nelvi.repositories.manage` |
| `repositories.sync-status` | yes | no | `nelvi.repositories.read` |
| `repositories.trust-key` | no | no | `nelvi.repositories.manage` |
| `repositories.trust-policy` | no | no | `nelvi.repositories.manage` |
| `repositories.untrust-key` | no | no | `nelvi.repositories.manage` |
| `runtime.native.admin.action` | no | no | `nelvi.runtime.manage` |
| `runtime.native.admin.diagnostics` | yes | no | `nelvi.runtime.manage` |
| `runtime.native.admin.diagnostics.raw` | yes | no | `nelvi.runtime.manage`, `nelvi.platform.manage` |
| `runtime.native.quota.get` | yes | no | `nelvi.runtime.manage` |
| `runtime.native.quota.set` | no | no | `nelvi.runtime.manage` |
| `runtime.providers.list` | yes | no | `nelvi.runtime.use` |
| `runtime.providers.resolve` | yes | no | `nelvi.runtime.use` |
| `runtime.sessions.attach` | no | no | `nelvi.runtime.use` |
| `runtime.sessions.create` | no | no | `nelvi.runtime.use` |
| `runtime.sessions.get` | yes | no | `nelvi.runtime.use` |
| `runtime.sessions.list` | yes | no | `nelvi.runtime.use` |
| `runtime.sessions.resize` | no | no | `nelvi.runtime.use` |
| `runtime.sessions.start` | no | no | `nelvi.runtime.use` |
| `runtime.sessions.suspend` | no | no | `nelvi.runtime.use` |
| `runtime.sessions.terminate` | no | no | `nelvi.runtime.use` |
| `schemas.get` | yes | no | `nelvi.registry.read` |
| `schemas.list` | yes | no | `nelvi.registry.read` |
| `secrets.audit.list` | yes | no | `nelvi.secrets.read`, `nelvi.audit.read` |
| `secrets.create` | no | no | `nelvi.secrets.manage` |
| `secrets.delete` | no | no | `nelvi.secrets.manage` |
| `secrets.list` | yes | no | `nelvi.secrets.read` |
| `secrets.rotate` | no | no | `nelvi.secrets.manage` |
| `secrets.status` | yes | no | `nelvi.secrets.read` |
| `secrets.update` | no | no | `nelvi.secrets.manage` |
| `service-accounts.create` | no | no | `nelvi.serviceAccounts.manage` |
| `service-accounts.delete` | no | no | `nelvi.serviceAccounts.manage` |
| `service-accounts.list` | yes | no | `nelvi.serviceAccounts.manage` |
| `service-accounts.update` | no | no | `nelvi.serviceAccounts.manage` |
| `sessions.list` | yes | no | `nelvi.sessions.manage` |
| `sessions.revoke` | no | no | `nelvi.sessions.manage` |
| `sessions.revoke-all` | no | no | `nelvi.sessions.manage` |
| `settings.get` | yes | yes | — |
| `settings.update` | no | yes | — |
| `storage.accessible.list` | yes | no | `nelvi.files.use` |
| `storage.assignments.create` | no | no | `nelvi.organizations.manage` |
| `storage.assignments.list` | yes | no | `nelvi.organizations.read` |
| `storage.assignments.options` | yes | no | `nelvi.organizations.read` |
| `storage.assignments.revoke` | no | no | `nelvi.organizations.manage` |
| `storage.groups.delete` | no | no | `nelvi.organizations.manage` |
| `storage.groups.list` | yes | no | `nelvi.organizations.read` |
| `storage.groups.save` | no | no | `nelvi.organizations.manage` |
| `storage.groups.source.add` | no | no | `nelvi.organizations.manage` |
| `storage.groups.source.remove` | no | no | `nelvi.organizations.manage` |
| `storage.primary.list` | yes | no | `nelvi.organizations.read` |
| `storage.primary.set` | no | no | `nelvi.organizations.manage` |
| `storage.sources.delete` | no | no | `nelvi.organizations.manage` |
| `storage.sources.groupable` | yes | no | `nelvi.organizations.read` |
| `storage.sources.list` | yes | no | `nelvi.organizations.read` |
| `storage.sources.save` | no | no | `nelvi.organizations.manage` |
| `storage.sources.test` | no | no | `nelvi.organizations.manage` |
| `system.activity.snapshot` | yes | no | `nelvi.system.read` |
| `system.api.describe` | yes | no | — |
| `system.cluster` | yes | no | `nelvi.system.read` |
| `system.health.probe` | yes | no | `nelvi.system.read` |
| `system.info` | yes | no | `nelvi.system.read` |
| `system.observability` | yes | no | `nelvi.system.read` |
| `system.performance.snapshot` | yes | no | `nelvi.system.read` |
| `system.performance.subscribe` | yes | no | `nelvi.system.read` |
| `system.performance.unsubscribe` | yes | no | `nelvi.system.read` |
| `system.ping` | yes | no | — |
| `system.recovery` | yes | no | `nelvi.system.read` |
| `system.tests.catalog` | yes | no | `nelvi.system.read` |
| `system.tests.run` | yes | no | `nelvi.system.read` |
| `terminal.session.action.respond` | no | yes | — |
| `terminal.session.close` | no | yes | — |
| `terminal.session.open` | no | yes | — |
| `terminal.session.resize` | no | yes | — |
| `terminal.session.restore` | no | yes | — |
| `terminal.session.write` | no | yes | — |
| `tokens.create` | no | no | `nelvi.tokens.manage` |
| `tokens.list` | yes | no | `nelvi.tokens.manage` |
| `tokens.revoke` | no | no | `nelvi.tokens.manage` |
| `users.create` | no | no | `nelvi.users.manage` |
| `users.delete` | no | no | `nelvi.users.manage` |
| `users.list` | yes | no | `nelvi.users.manage` |
| `users.organization.move` | no | no | `nelvi.users.manage` |
| `users.organizations.list` | yes | no | `nelvi.users.manage` |
| `users.password` | no | no | `nelvi.users.manage` |
| `users.update` | no | no | `nelvi.users.manage` |
| `wallpapers.unsplash.search` | yes | no | `nelvi.settings.read` |
| `wallpapers.unsplash.select` | no | no | `nelvi.settings.write` |
| `wallpapers.unsplash.status` | yes | no | `nelvi.settings.read` |
<!-- END GENERATED:CORE-APP-METHODS -->

Source reference (internal monorepo): `src/backend/internal/server/method_registry.go`, `src/backend/internal/server/server.go`.

### Core release identity

`system.info` retains the `nelvi.system.read` permission. Its `releaseType` is the compiled source declaration (`DEV`, `Beta Preview`, `Beta`, or `Stable`); `buildMode` is the actual compiled mode (`DEV` or `MAIN`). The `implementation` field identifies the compiled release implementation profile selected by the source release series (for example `v1`). None is an entitlement or a runtime feature toggle. `version` and `installedVersion` identify the running Core binary. A Stable build must use MAIN. The `edition` field is the active installation edition (`basic` or `enterprise`), independent of build mode and service entitlement. Basic has exactly one organization (the existing root organization); `organizations.create` rejects additional organizations with `BASIC_ORGANIZATION_LIMIT`. `organizations.hierarchy` also returns `edition`. Edition changes are host administration operations, not app API mutations.

`nativeRuntime` is `false` while the host configuration has the experimental Native Runtime switched off; apps hide their Native Runtime surfaces then. It is a display hint, not an authorization.

### Developer Console (DEV builds only)

The Workspace Developer Console is opened from the command palette or with Ctrl+Shift+F12 by an authorized technical administrator in a Basic Workspace or Enterprise Admin Workspace. It provides Console, Network, Runtime & Apps, App Inspector, Events, Performance, Security, Storage, Commands and Build views. It inspects the active Workspace and logical component tree, not the browser DOM or arbitrary guest memory. Diagnostic records are bounded metadata; credentials, guest state values and request payloads are not included. Close the Console to release its subscriptions.

`developer.access` and `developer.logs.stream` are private Workspace methods, not app or NService APIs. They require `nelvi.system.read` and technical administrator authority, and are not registered in MAIN builds. An Enterprise Consumer Workspace cannot use these methods, even with an administrator identity. Do not add them to app permissions or use them for application diagnostics. Regular administrative diagnostics remain independent of DEV/MAIN. To change the compiled build mode, use the Host Manager, not an app setting.
