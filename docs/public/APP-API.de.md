[English](APP-API.md) · **Deutsch** · [简体中文](APP-API.zh-CN.md)

# Nelvi 1.0.0 – Core-API für Apps

## Vertragsquelle

Die Core-Methode `system.api.describe` stellt die aktuelle Methodenbeschreibung zur Laufzeit bereit. Eine App darf nur Methoden verwenden, die `appCallable` sind. Zusätzlich prüft der Server statische Rechte sowie bei `dynamicPermission` die konkreten Ressourcen-/Kontextrechte. Der folgende Katalog ist **keine allgemeine Freigabe für alle Apps**.

Bei getrennter Enterprise-Workspace-Bereitstellung beschränkt der Core die Methodenbeschreibung und Methodenausführung zusätzlich auf den jeweiligen Zugang. Im Consumer Workspace nicht zugelassene Methoden liefern `WORKSPACE_ADMIN_REQUIRED`, unabhängig von der Administratorrolle. Die übrigen App- und Ressourcenrechte bleiben wirksam.

Im Enterprise Consumer Workspace sind Lesezugriffe auf Laufzeitsitzungen, Lifecycle-Aktionen und Sitzungsereignisse auf die eigenen Sitzungen des Aufrufers in der aktiven Organisation und auf die ursprünglich zugelassene, verifizierte Workspace-Domain beschränkt, auch für Administratoren. Das optionale Feld `accessScope` in Ergebnissen von Laufzeitsitzungen ist eine vom Core vergebene, undurchsichtige Berechtigungsangabe; Apps können es weder liefern noch ändern noch zur Authentifizierung verwenden. Eine nicht gebundene Alt-Laufzeit wird an einem getrennten Enterprise-Zugang nicht zugelassen. Native Stream-Anbindungen und die Wiederherstellung von Laufzeiten behalten ebenfalls die ursprüngliche Workspace-Zulassung. Lesezugriffe auf Provider lassen interne Endpunkt- und Metadatenfelder weg; Entwicklungs-Fixture-Provider und administrative Provider-Inventarereignisse sind ausgeschlossen. Administrative native Installations-, Image-Vorbereitungs- und Abschlussjobs werden nicht über Consumer-Jobmethoden oder Jobereignisse sichtbar. Terminal-Neuverbindungen bleiben an den ursprünglichen Workspace-Host und -Zugang gebunden; Hintergrundbefehle und Ausgaben des Terminals prüfen die aktuelle Domainzuordnung erneut. OAuth-Ressourcenstreams prüfen während des Streamens die ursprüngliche Core-Sitzung, Domain, App-Autorisierung und Verbindung erneut und enden, sobald diese Berechtigung nicht mehr gilt. Apps müssen Zugriffsverweigerungen und Stream-Abbrüche behandeln, ohne es über einen anderen Zugang erneut zu versuchen.

Interaktive Worker-Befehle, NAR-Worker und von Add-ons delegierte Worker-Jobs behalten den vom Core vergebenen ursprünglichen Workspace-Zugriffsbereich. Lesen, Abbrechen und Jobereignisse von Consumer-Jobs erfordern dieselbe verifizierte Domain, aktive Organisation und denselben Eigentümer. `accessScope` in Jobergebnissen sind undurchsichtige, schreibgeschützte Metadaten, weder Eingabe noch Zugangsnachweis. Verschachtelte Worker-Jobs erben den ursprünglichen Bereich. Bereichsgebundene Jobs und Host-Aufrufe von Add-ons prüfen den aktuellen Zugriff erneut; nicht gebundene interaktive Jobs werden nach einer Enterprise-Zugangstrennung nicht zugelassen. Autonome Service- und Zeitplanjobs behalten ihre eigene Service-Berechtigung.

Eine App ruft Methoden über die Funktionen aus [NEXA.de.md](NEXA.de.md) auf, zum Beispiel:

```text
SystemInfoView info = await nelvi::SystemInfo();
```

Dabei müssen die jeweilige Methode, ihr Datenmodell, die Organisation und sämtliche erforderlichen Berechtigungen tatsächlich vorhanden sein. Der Katalog enthält Methodenkennzeichen, jedoch nicht sämtliche methodenspezifischen Parameter-/Antwortschemata. Diese müssen aus den jeweiligen Schemaregistrierungen beziehungsweise der Laufzeitbeschreibung geprüft werden.

## Verschachtelte IAM-Gruppen

Anlegen und Ändern von Gruppen (`groups.create`, `groups.update`, `organizations.groups.create`, `organizations.groups.update`) akzeptieren `memberGroupIds` (optionales Array von Gruppen-IDs desselben Bereichs). Wird das Feld beim Ändern weggelassen, bleiben die Verknüpfungen erhalten; ein leeres Array entfernt sie. Antworten enthalten diese direkten Verknüpfungen. Die Mitgliedschaft in einer untergeordneten Gruppe bedeutet transitiv die Mitgliedschaft in deren übergeordneten Gruppen. Zyklen, unbekannte und organisationsfremde Gruppen sowie eingebaute Gruppen als Untergruppen werden abgewiesen. Nur Administratoren des Plattform-Roots können globale bzw. Root-Verknüpfungen ändern. Der globale administrative Zugang wertet bei menschlichen Konten die aktuell wirksame globale Mitgliedschaft aus; eine reine Organisationsmitgliedschaft kann ihn nicht gewähren. Verwaltungslisten der Zuordnungen enthalten direkte Zuordnungen, während Sitzungsidentität und Autorisierung die aufgelösten Gruppen und die wirksame Rolle enthalten. `assignedRole` bezeichnet die gespeicherte Rolle, wenn die Administratorberechtigung aufgelöst wird. Wirksame Sitzungsgruppen nicht in bearbeitbare direkte Zuordnungen übernehmen.

## Fehlerform

Fehler werden über das Nelvi-Protokoll strukturiert zurückgemeldet, beispielsweise mit `code`, `message`, `category`, `retryable` und `details`. Clients müssen mit Berechtigungsfehlern, ungültigen Parametern und nicht verfügbaren Ressourcen rechnen; Fehlerantworten nicht als leere erfolgreiche Ergebnisse behandeln.

## App-aufrufbare Core-Methoden

Die Tabelle stammt aus `src/backend/internal/server/method_registry.go`. „Dynamische Prüfung“ bedeutet: zusätzliche kontext-/ressourcenbezogene Serverprüfung. Die Tabelle wird bei jeder vollständigen Dokumentationsprüfung gegen die Registry abgeglichen.

<!-- BEGIN GENERATED:CORE-APP-METHODS -->
| Methode (`appCallable`) | Nur lesend | Dynamische Prüfung | Statische Permissions |
| --- | --- | --- | --- |
| `addons.audit.list` | ja | nein | `nelvi.addons.read`, `nelvi.audit.read` |
| `addons.health` | ja | nein | `nelvi.addons.read` |
| `addons.status` | ja | nein | `nelvi.addons.read` |
| `apps.catalog` | ja | nein | — |
| `apps.services.invoke` | nein | ja | — |
| `apps.services.prepare` | nein | ja | — |
| `audit.commands.list` | ja | nein | `nelvi.audit.read` |
| `auth.oauth2.connection.disconnect` | nein | nein | `nelvi.oauth2.connect` |
| `auth.oauth2.connection.open` | nein | nein | `nelvi.oauth2.connect` |
| `auth.oauth2.connection.request` | nein | nein | `nelvi.oauth2.request` |
| `auth.oauth2.connection.start` | nein | nein | `nelvi.oauth2.connect` |
| `auth.oauth2.connection.stream` | nein | nein | `nelvi.oauth2.request` |
| `auth.oauth2.connections` | ja | nein | `nelvi.oauth2.connect` |
| `auth.oauth2.my-connections` | ja | nein | `nelvi.settings.read` |
| `auth.oauth2.my-disconnect` | nein | nein | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.delete` | nein | nein | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.list` | ja | nein | `nelvi.settings.read` |
| `auth.oauth2.providers.manage.save` | nein | nein | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.subject.bind` | nein | nein | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.subject.unbind` | nein | nein | `nelvi.settings.write` |
| `background.status` | ja | nein | `nelvi.background.read` |
| `bundles.disable` | nein | nein | `nelvi.bundles.manage` |
| `bundles.enable` | nein | nein | `nelvi.bundles.manage` |
| `bundles.install` | nein | nein | `nelvi.bundles.manage` |
| `bundles.list` | ja | nein | `nelvi.bundles.read` |
| `bundles.prepare` | nein | nein | `nelvi.bundles.manage`, `nelvi.files.use` |
| `bundles.rollback` | nein | nein | `nelvi.bundles.manage` |
| `bundles.uninstall` | nein | nein | `nelvi.bundles.manage` |
| `commands.execute` | nein | ja | — |
| `compose.domains.bind` | nein | nein | `nelvi.organizations.manage` |
| `compose.domains.list` | ja | nein | `nelvi.organizations.manage` |
| `compose.domains.remove` | nein | nein | `nelvi.organizations.manage` |
| `compose.pages.archive` | nein | nein | `nelvi.organizations.manage` |
| `compose.pages.create` | nein | nein | `nelvi.organizations.manage` |
| `compose.pages.get` | ja | nein | `nelvi.organizations.read` |
| `compose.pages.list` | ja | nein | `nelvi.organizations.read` |
| `compose.pages.revisions` | ja | nein | `nelvi.organizations.read` |
| `compose.pages.seo.update` | nein | nein | `nelvi.organizations.manage` |
| `compose.pages.update` | nein | nein | `nelvi.organizations.manage` |
| `compose.publications.list` | ja | nein | `nelvi.organizations.manage` |
| `compose.publications.publish` | nein | nein | `nelvi.organizations.manage` |
| `compose.publications.restore` | nein | nein | `nelvi.organizations.manage` |
| `compose.publications.unpublish` | nein | nein | `nelvi.organizations.manage` |
| `compose.sites.archive` | nein | nein | `nelvi.organizations.manage` |
| `compose.sites.chrome.update` | nein | nein | `nelvi.organizations.manage` |
| `compose.sites.create` | nein | nein | `nelvi.organizations.manage` |
| `compose.sites.get` | ja | nein | `nelvi.organizations.read` |
| `compose.sites.list` | ja | nein | `nelvi.organizations.read` |
| `compose.sites.media.update` | nein | nein | `nelvi.organizations.manage` |
| `compose.sites.project.assign` | nein | nein | `nelvi.organizations.manage` |
| `compose.sites.templates.resolve` | ja | nein | `nelvi.organizations.read` |
| `compose.sites.templates.update` | nein | nein | `nelvi.organizations.manage` |
| `compose.sites.theme.update` | nein | nein | `nelvi.organizations.manage` |
| `compose.sites.update` | nein | nein | `nelvi.organizations.manage` |
| `compose.submissions.delete` | nein | nein | `nelvi.organizations.manage` |
| `compose.submissions.list` | ja | nein | `nelvi.organizations.manage` |
| `compose.templates.libraries.list` | ja | nein | `nelvi.organizations.read` |
| `compose.templates.libraries.update` | nein | nein | `nelvi.organizations.manage` |
| `compose.templates.projects.create` | nein | nein | `nelvi.organizations.manage` |
| `compose.templates.revisions.list` | ja | nein | `nelvi.organizations.read` |
| `compose.templates.revisions.restore` | nein | nein | `nelvi.organizations.manage` |
| `entities.create` | nein | ja | — |
| `entities.delete` | nein | ja | — |
| `entities.get` | ja | ja | — |
| `entities.query` | ja | ja | — |
| `entities.update` | nein | ja | — |
| `files.archive.list` | ja | ja | — |
| `files.copy` | nein | ja | — |
| `files.delete` | nein | ja | — |
| `files.download.create` | nein | ja | — |
| `files.folder.create` | nein | ja | — |
| `files.grants.set` | nein | ja | — |
| `files.list` | ja | ja | — |
| `files.move` | nein | ja | — |
| `files.quota` | ja | nein | `nelvi.files.use` |
| `files.roots` | ja | ja | — |
| `files.shared.children` | ja | ja | — |
| `files.shares.set` | nein | ja | — |
| `files.shares.targets` | ja | ja | — |
| `files.stat` | ja | ja | — |
| `files.status` | ja | ja | — |
| `files.upload.create` | nein | ja | — |
| `files.versions.list` | ja | ja | — |
| `files.versions.restore` | nein | ja | — |
| `groups.create` | nein | nein | `nelvi.groups.manage` |
| `groups.delete` | nein | nein | `nelvi.groups.manage` |
| `groups.list` | ja | nein | `nelvi.groups.manage` |
| `groups.update` | nein | nein | `nelvi.groups.manage` |
| `jobs.cancel` | nein | ja | — |
| `jobs.clear-terminal` | nein | nein | `nelvi.jobs.manage` |
| `jobs.get` | ja | ja | — |
| `jobs.list` | ja | nein | `nelvi.jobs.read` |
| `jobs.remove` | nein | nein | `nelvi.jobs.manage` |
| `jobs.retry` | nein | nein | `nelvi.jobs.manage` |
| `jobs.status` | ja | nein | `nelvi.jobs.read` |
| `nar.addons.api.call` | nein | ja | — |
| `nar.addons.command.execute` | nein | ja | — |
| `nar.addons.list` | ja | nein | `nelvi.addons.read` |
| `nar.artifacts.capabilities` | ja | nein | `nelvi.bundles.read` |
| `nar.artifacts.inspect` | ja | nein | `nelvi.bundles.manage`, `nelvi.files.use` |
| `nar.artifacts.install` | nein | nein | `nelvi.bundles.manage`, `nelvi.files.use` |
| `nar.bundles.disable` | nein | nein | `nelvi.bundles.manage` |
| `nar.bundles.enable` | nein | nein | `nelvi.bundles.manage` |
| `nar.bundles.install` | nein | nein | `nelvi.bundles.manage`, `nelvi.files.use` |
| `nar.bundles.list` | ja | nein | `nelvi.bundles.read` |
| `nar.bundles.uninstall` | nein | nein | `nelvi.bundles.manage` |
| `nar.components.list` | ja | nein | `nelvi.bundles.read` |
| `nar.event-subscriptions.list` | ja | nein | `nelvi.background.read` |
| `nar.inbox.inspect` | ja | nein | `nelvi.bundles.manage` |
| `nar.inbox.install` | nein | nein | `nelvi.bundles.manage` |
| `nar.inbox.list` | ja | nein | `nelvi.bundles.manage` |
| `nar.installations.diagnose` | ja | nein | `nelvi.bundles.read` |
| `nar.installations.disable` | nein | nein | `nelvi.bundles.manage` |
| `nar.installations.enable` | nein | nein | `nelvi.bundles.manage` |
| `nar.installations.get` | ja | nein | `nelvi.bundles.read` |
| `nar.installations.list` | ja | nein | `nelvi.bundles.read` |
| `nar.installations.rollback` | nein | nein | `nelvi.bundles.manage` |
| `nar.installations.uninstall` | nein | nein | `nelvi.bundles.manage` |
| `nar.native-images.list` | ja | nein | `nelvi.bundles.manage` |
| `nar.native-install-jobs.list` | ja | nein | `nelvi.bundles.manage` |
| `nar.schedules.list` | ja | nein | `nelvi.background.read` |
| `nar.services.config.get` | ja | nein | `nelvi.organizations.read` |
| `nar.services.config.set` | nein | nein | `nelvi.organizations.manage` |
| `nar.services.inspect` | ja | nein | `nelvi.background.read` |
| `nar.services.list` | ja | nein | `nelvi.background.read` |
| `nar.services.logs` | ja | nein | `nelvi.platform.manage` |
| `nar.services.restart` | nein | nein | `nelvi.platform.manage` |
| `nar.services.secrets.bind` | nein | nein | `nelvi.organizations.manage`, `nelvi.secrets.manage` |
| `nar.services.secrets.bindings` | ja | nein | `nelvi.organizations.read`, `nelvi.secrets.read` |
| `nar.services.start` | nein | nein | `nelvi.platform.manage` |
| `nar.services.stop` | nein | nein | `nelvi.platform.manage` |
| `nar.workers.list` | ja | nein | `nelvi.background.read` |
| `nar.workers.start` | nein | ja | — |
| `network.audit.list` | ja | nein | `nelvi.network.read` |
| `network.request` | nein | ja | — |
| `network.status` | ja | nein | `nelvi.network.read` |
| `organizations.archive` | nein | nein | `nelvi.organizations.manage` |
| `organizations.assignments.list` | ja | nein | `nelvi.organizations.manage` |
| `organizations.branding.get` | ja | nein | `nelvi.organizations.read` |
| `organizations.branding.update` | nein | nein | `nelvi.organizations.manage` |
| `organizations.bundles.assign` | nein | nein | `nelvi.organizations.manage` |
| `organizations.bundles.audience.set` | nein | nein | `nelvi.organizations.manage` |
| `organizations.bundles.list` | ja | nein | `nelvi.organizations.read` |
| `organizations.bundles.unassign` | nein | nein | `nelvi.organizations.manage` |
| `organizations.create` | nein | nein | `nelvi.organizations.manage` |
| `organizations.delete` | nein | nein | `nelvi.organizations.manage` |
| `organizations.domains.access.update` | nein | nein | — |
| `organizations.domains.audience.options` | ja | nein | — |
| `organizations.domains.available-for-compose` | ja | nein | — |
| `organizations.domains.delegations.list` | ja | nein | — |
| `organizations.domains.delegations.set` | nein | nein | — |
| `organizations.domains.delete` | nein | nein | — |
| `organizations.domains.list` | ja | nein | — |
| `organizations.domains.save` | nein | nein | — |
| `organizations.domains.verify` | nein | nein | — |
| `organizations.groups.create` | nein | nein | `nelvi.organizations.manage` |
| `organizations.groups.delete` | nein | nein | `nelvi.organizations.manage` |
| `organizations.groups.list` | ja | nein | `nelvi.organizations.read` |
| `organizations.groups.update` | nein | nein | `nelvi.organizations.manage` |
| `organizations.hierarchy` | ja | nein | `nelvi.organizations.read` |
| `organizations.list` | ja | nein | `nelvi.organizations.read` |
| `organizations.me` | ja | nein | `nelvi.organizations.read` |
| `organizations.migration.report` | ja | nein | `nelvi.organizations.manage` |
| `organizations.move` | nein | nein | `nelvi.organizations.manage` |
| `organizations.path` | ja | nein | `nelvi.organizations.read` |
| `organizations.permissions.list` | ja | nein | `nelvi.organizations.read` |
| `organizations.restore` | nein | nein | `nelvi.organizations.manage` |
| `organizations.storage.list` | ja | nein | `nelvi.organizations.read` |
| `organizations.storage.set` | nein | nein | `nelvi.organizations.manage` |
| `organizations.update` | nein | nein | `nelvi.organizations.manage` |
| `organizations.users.assignment.update` | nein | nein | `nelvi.organizations.manage` |
| `organizations.users.create` | nein | nein | `nelvi.organizations.manage` |
| `organizations.users.delete` | nein | nein | `nelvi.organizations.manage` |
| `organizations.users.list` | ja | nein | `nelvi.organizations.manage` |
| `organizations.users.password` | nein | nein | `nelvi.organizations.manage` |
| `organizations.users.update` | nein | nein | `nelvi.organizations.manage` |
| `permissions.catalog` | ja | nein | `nelvi.groups.manage` |
| `registry.reload` | nein | nein | `nelvi.registry.reload` |
| `registry.snapshot` | ja | nein | `nelvi.registry.read` |
| `repositories.add` | nein | nein | `nelvi.repositories.manage` |
| `repositories.catalog` | ja | nein | `nelvi.repositories.read` |
| `repositories.install` | nein | nein | `nelvi.repositories.manage` |
| `repositories.list` | ja | nein | `nelvi.repositories.read` |
| `repositories.refresh` | nein | nein | `nelvi.repositories.manage` |
| `repositories.remove` | nein | nein | `nelvi.repositories.manage` |
| `repositories.sync-status` | ja | nein | `nelvi.repositories.read` |
| `repositories.trust-key` | nein | nein | `nelvi.repositories.manage` |
| `repositories.trust-policy` | nein | nein | `nelvi.repositories.manage` |
| `repositories.untrust-key` | nein | nein | `nelvi.repositories.manage` |
| `runtime.native.admin.action` | nein | nein | `nelvi.runtime.manage` |
| `runtime.native.admin.diagnostics` | ja | nein | `nelvi.runtime.manage` |
| `runtime.native.admin.diagnostics.raw` | ja | nein | `nelvi.runtime.manage`, `nelvi.platform.manage` |
| `runtime.native.quota.get` | ja | nein | `nelvi.runtime.manage` |
| `runtime.native.quota.set` | nein | nein | `nelvi.runtime.manage` |
| `runtime.providers.list` | ja | nein | `nelvi.runtime.use` |
| `runtime.providers.resolve` | ja | nein | `nelvi.runtime.use` |
| `runtime.sessions.attach` | nein | nein | `nelvi.runtime.use` |
| `runtime.sessions.create` | nein | nein | `nelvi.runtime.use` |
| `runtime.sessions.get` | ja | nein | `nelvi.runtime.use` |
| `runtime.sessions.list` | ja | nein | `nelvi.runtime.use` |
| `runtime.sessions.resize` | nein | nein | `nelvi.runtime.use` |
| `runtime.sessions.start` | nein | nein | `nelvi.runtime.use` |
| `runtime.sessions.suspend` | nein | nein | `nelvi.runtime.use` |
| `runtime.sessions.terminate` | nein | nein | `nelvi.runtime.use` |
| `schemas.get` | ja | nein | `nelvi.registry.read` |
| `schemas.list` | ja | nein | `nelvi.registry.read` |
| `secrets.audit.list` | ja | nein | `nelvi.secrets.read`, `nelvi.audit.read` |
| `secrets.create` | nein | nein | `nelvi.secrets.manage` |
| `secrets.delete` | nein | nein | `nelvi.secrets.manage` |
| `secrets.list` | ja | nein | `nelvi.secrets.read` |
| `secrets.rotate` | nein | nein | `nelvi.secrets.manage` |
| `secrets.status` | ja | nein | `nelvi.secrets.read` |
| `secrets.update` | nein | nein | `nelvi.secrets.manage` |
| `service-accounts.create` | nein | nein | `nelvi.serviceAccounts.manage` |
| `service-accounts.delete` | nein | nein | `nelvi.serviceAccounts.manage` |
| `service-accounts.list` | ja | nein | `nelvi.serviceAccounts.manage` |
| `service-accounts.update` | nein | nein | `nelvi.serviceAccounts.manage` |
| `sessions.list` | ja | nein | `nelvi.sessions.manage` |
| `sessions.revoke` | nein | nein | `nelvi.sessions.manage` |
| `sessions.revoke-all` | nein | nein | `nelvi.sessions.manage` |
| `settings.get` | ja | ja | — |
| `settings.update` | nein | ja | — |
| `storage.accessible.list` | ja | nein | `nelvi.files.use` |
| `storage.assignments.create` | nein | nein | `nelvi.organizations.manage` |
| `storage.assignments.list` | ja | nein | `nelvi.organizations.read` |
| `storage.assignments.options` | ja | nein | `nelvi.organizations.read` |
| `storage.assignments.revoke` | nein | nein | `nelvi.organizations.manage` |
| `storage.groups.delete` | nein | nein | `nelvi.organizations.manage` |
| `storage.groups.list` | ja | nein | `nelvi.organizations.read` |
| `storage.groups.save` | nein | nein | `nelvi.organizations.manage` |
| `storage.groups.source.add` | nein | nein | `nelvi.organizations.manage` |
| `storage.groups.source.remove` | nein | nein | `nelvi.organizations.manage` |
| `storage.primary.list` | ja | nein | `nelvi.organizations.read` |
| `storage.primary.set` | nein | nein | `nelvi.organizations.manage` |
| `storage.sources.delete` | nein | nein | `nelvi.organizations.manage` |
| `storage.sources.groupable` | ja | nein | `nelvi.organizations.read` |
| `storage.sources.list` | ja | nein | `nelvi.organizations.read` |
| `storage.sources.save` | nein | nein | `nelvi.organizations.manage` |
| `storage.sources.test` | nein | nein | `nelvi.organizations.manage` |
| `system.activity.snapshot` | ja | nein | `nelvi.system.read` |
| `system.api.describe` | ja | nein | — |
| `system.cluster` | ja | nein | `nelvi.system.read` |
| `system.health.probe` | ja | nein | `nelvi.system.read` |
| `system.info` | ja | nein | `nelvi.system.read` |
| `system.observability` | ja | nein | `nelvi.system.read` |
| `system.performance.snapshot` | ja | nein | `nelvi.system.read` |
| `system.performance.subscribe` | ja | nein | `nelvi.system.read` |
| `system.performance.unsubscribe` | ja | nein | `nelvi.system.read` |
| `system.ping` | ja | nein | — |
| `system.recovery` | ja | nein | `nelvi.system.read` |
| `system.tests.catalog` | ja | nein | `nelvi.system.read` |
| `system.tests.run` | ja | nein | `nelvi.system.read` |
| `terminal.session.action.respond` | nein | ja | — |
| `terminal.session.close` | nein | ja | — |
| `terminal.session.open` | nein | ja | — |
| `terminal.session.resize` | nein | ja | — |
| `terminal.session.restore` | nein | ja | — |
| `terminal.session.write` | nein | ja | — |
| `tokens.create` | nein | nein | `nelvi.tokens.manage` |
| `tokens.list` | ja | nein | `nelvi.tokens.manage` |
| `tokens.revoke` | nein | nein | `nelvi.tokens.manage` |
| `users.create` | nein | nein | `nelvi.users.manage` |
| `users.delete` | nein | nein | `nelvi.users.manage` |
| `users.list` | ja | nein | `nelvi.users.manage` |
| `users.organization.move` | nein | nein | `nelvi.users.manage` |
| `users.organizations.list` | ja | nein | `nelvi.users.manage` |
| `users.password` | nein | nein | `nelvi.users.manage` |
| `users.update` | nein | nein | `nelvi.users.manage` |
| `wallpapers.unsplash.search` | ja | nein | `nelvi.settings.read` |
| `wallpapers.unsplash.select` | nein | nein | `nelvi.settings.write` |
| `wallpapers.unsplash.status` | ja | nein | `nelvi.settings.read` |
<!-- END GENERATED:CORE-APP-METHODS -->

Quellcode-Bezug (internes Monorepo): `src/backend/internal/server/method_registry.go`, `src/backend/internal/server/server.go`.

### Release-Identität des Core

`system.info` behält die Berechtigung `nelvi.system.read`. Sein `releaseType` ist die kompilierte Quelldeklaration (`DEV`, `Beta Preview`, `Beta` oder `Stable`); `buildMode` ist der tatsächlich kompilierte Modus (`DEV` oder `MAIN`). Das Feld `implementation` bezeichnet das kompilierte Release-Implementierungsprofil, das die Quell-Releaseserie auswählt (zum Beispiel `v1`). Keines davon ist eine Lizenzberechtigung oder ein Laufzeit-Funktionsschalter. `version` und `installedVersion` bezeichnen das laufende Core-Binary. Ein Stable-Build muss MAIN verwenden. Das Feld `edition` ist die aktive Installationsedition (`basic` oder `enterprise`), unabhängig von Build-Modus und Service-Berechtigung. Basic hat genau eine Organisation (die vorhandene Root-Organisation); `organizations.create` weist weitere Organisationen mit `BASIC_ORGANIZATION_LIMIT` ab. `organizations.hierarchy` liefert ebenfalls `edition`. Editionswechsel sind Operationen der Host-Verwaltung, keine Änderungen über die App-API.

`nativeRuntime` ist `false`, solange die Host-Konfiguration die experimentelle Native Runtime ausgeschaltet hat; Apps blenden dann ihre Native-Runtime-Oberflächen aus. Es ist ein Anzeigehinweis, keine Autorisierung.

### Developer Console (nur DEV-Builds)

Die Developer Console des Workspace öffnet ein berechtigter technischer Administrator in einem Basic Workspace oder Enterprise Admin Workspace über die Befehlspalette oder mit Strg+Umschalt+F12. Sie bietet die Ansichten Console, Network, Runtime & Apps, App Inspector, Events, Performance, Security, Storage, Commands und Build. Sie untersucht den aktiven Workspace und den logischen Komponentenbaum, nicht das Browser-DOM oder beliebigen Gastspeicher. Diagnoseeinträge sind begrenzte Metadaten; Zugangsdaten, Zustandswerte von Gästen und Anfrage-Nutzdaten sind nicht enthalten. Die Console schließen, um ihre Abonnements freizugeben.

`developer.access` und `developer.logs.stream` sind private Workspace-Methoden, keine App- oder NService-APIs. Sie erfordern `nelvi.system.read` und technische Administratorberechtigung und sind in MAIN-Builds nicht registriert. Ein Enterprise Consumer Workspace kann diese Methoden auch mit Administratoridentität nicht verwenden. Sie nicht in App-Berechtigungen aufnehmen und nicht für Anwendungsdiagnosen verwenden. Die regulären administrativen Diagnosen bleiben unabhängig von DEV/MAIN. Den kompilierten Build-Modus über den Host Manager ändern, nicht über eine App-Einstellung.
