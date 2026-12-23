package registry

import "nelvi/internal/coremodel"

var corePermissionDefinitions = []coremodel.PermissionDefinition{
	{ID: "nelvi.registry.read", Label: "Core Registry lesen", Description: "Registrierte Schemas, Bundles und Capabilities lesen."},
	{ID: "nelvi.system.read", Label: "Systeminformationen lesen"},
	{ID: "nelvi.audit.read", Label: "Command-Audit lesen", Description: "Persistente Audit-Datensätze erfolgreicher Command-Transaktionen lesen.", Dangerous: true},
	{ID: "nelvi.secrets.read", Label: "Secret-Metadaten lesen", Description: "Secret-Referenzen, Scopes und Verschlüsselungsmetadaten lesen; niemals Secret-Werte.", Dangerous: true},
	{ID: "nelvi.secrets.manage", Label: "Secrets verwalten", Description: "Secrets anlegen, Metadaten ändern, Werte rotieren und Secrets löschen. Klartextwerte werden niemals zurückgegeben.", Dangerous: true},
	{ID: "nelvi.network.read", Label: "Network Gateway lesen", Description: "Gateway-Status, Policies und Network-Audit lesen.", Dangerous: true},
	{ID: "nelvi.oauth2.connect", Label: "Externe OAuth2-Konten verbinden", Description: "Erfordert die ausdrückliche Freigabe beim Identitätsanbieter und bindet die Verbindung an App, Benutzer und Organisation.", Dangerous: true},
	{ID: "nelvi.oauth2.request", Label: "OAuth2-Verbindung für Netzwerkanfragen verwenden", Description: "Proxy-Anfragen mit serverseitig verwalteten Tokens nur zu konfigurierten HTTPS-Origins; keine Tokenfreigabe an Apps.", Dangerous: true},
	{ID: "nelvi.network.request", Label: "Network Gateway verwenden", Description: "Kontrollierte externe HTTP/HTTPS-Requests über die systemweite Allowlist ausführen.", Dangerous: true},
	{ID: "nelvi.notifications.create", Label: "Benachrichtigungen erzeugen", Description: "Backend-Komponenten dürfen persistierbare Nelvi-Benachrichtigungsereignisse erzeugen."},
	{ID: "nelvi.services.invoke", Label: "Deklarierte Service-APIs aufrufen", Description: "Nur für Container-Services: ausdrücklich deklarierte Service-Abhängigkeiten über die bestehende NService-Host-Bridge aufrufen."},
	{ID: "nelvi.addons.read", Label: "Addon Runtime lesen", Description: "Addon-Registry, Runtime-Health und Addon-Audit lesen.", Dangerous: true},
	{ID: "nelvi.jobs.read", Label: "Worker-Jobs lesen", Description: "Persistente Worker-Jobs, Zustände und Ergebnisse administrativ lesen.", Dangerous: true},
	{ID: "nelvi.jobs.manage", Label: "Worker-Jobs verwalten", Description: "Worker-Jobs abbrechen und fehlgeschlagene Jobs manuell erneut einreihen.", Dangerous: true},
	{ID: "nelvi.files.use", Label: "Dateien verwenden", Description: "Eigene und für die App freigegebene virtuelle Nelvi-Dateien verwenden."},
	{ID: "nelvi.files.share", Label: "Dateien teilen", Description: "Dateien im gemeinsamen Namensraum anlegen und Zugriffsrechte vergeben."},
	{ID: "nelvi.files.manage", Label: "Dateisystem verwalten", Description: "Alle virtuellen Nelvi-Dateien, Scopes und Freigaben administrieren.", Dangerous: true},
	{ID: "nelvi.background.read", Label: "Runtime-Status lesen"},
	{ID: "nelvi.runtime.use", Label: "Runtime Provider verwenden", Description: "Verfügbare Runtime Provider auflösen und eigene Runtime-Sitzungen für Native Linux Apps verwenden."},
	{ID: "nelvi.runtime.manage", Label: "Runtime Provider verwalten", Description: "Runtime Provider und Runtime-Sitzungen systemweit einsehen und verwalten.", Dangerous: true},
	{ID: "nelvi.settings.read", Label: "Eigene Einstellungen lesen"},
	{ID: "nelvi.settings.write", Label: "Eigene Einstellungen ändern"},
	{ID: "nelvi.settings.manage", Label: "Settings-Scopes verwalten", Description: "Systemweite sowie fremde User-/App-Settings lesen und ändern.", Dangerous: true},
	{ID: "nelvi.users.manage", Label: "Benutzer verwalten", Dangerous: true},
	{ID: "nelvi.platform.manage", Label: "Nelvi-Plattform verwalten", Description: "Plattformweite Ressourcen außerhalb eines Organisationskontexts verwalten.", Dangerous: true},
	{ID: "nelvi.organizations.read", Label: "Organisation lesen"},
	{ID: "nelvi.organizations.domains.manage", Label: "Workspace-Domains verwalten", Description: "Wird nur nach ausdrücklicher Domain-Delegation und organisationsgebundener Prüfung erlaubt.", Dangerous: true},
	{ID: "nelvi.organizations.domains.delegate", Label: "Workspace-Domainverwaltung delegieren", Dangerous: true},
	{ID: "nelvi.organizations.manage", Label: "Organisation verwalten", Description: "Mitglieder, Gruppen und App-Zuordnungen der aktiven Organisation verwalten.", Dangerous: true},
	{ID: "nelvi.groups.manage", Label: "Rechtegruppen verwalten", Dangerous: true},
	{ID: "nelvi.serviceAccounts.manage", Label: "Servicekonten verwalten", Description: "Nicht-interaktive Identitäten für Automatisierung und Integrationen verwalten.", Dangerous: true},
	{ID: "nelvi.tokens.manage", Label: "API-Tokens verwalten", Description: "API-Tokens fremder Identitäten erstellen, auflisten und widerrufen.", Dangerous: true},
	{ID: "nelvi.sessions.manage", Label: "Sitzungen verwalten", Description: "Aktive Sitzungen fremder Identitäten einsehen und widerrufen.", Dangerous: true},
	{ID: "nelvi.registry.reload", Label: "Bundle Registry neu laden", Dangerous: true},
	{ID: "nelvi.repositories.read", Label: "Repository-Katalog lesen"},
	{ID: "nelvi.repositories.manage", Label: "Repositories verwalten", Dangerous: true},
	{ID: "nelvi.bundles.read", Label: "Bundle-Installationen lesen"},
	{ID: "nelvi.bundles.manage", Label: "Bundles installieren und verwalten", Description: "Installieren, aktualisieren, aktivieren, deaktivieren, zurückrollen und deinstallieren.", Dangerous: true},
	{ID: "nelvi.terminal.execute", Label: "Nelvi Terminal ausführen", Dangerous: true},
}

var corePermissionIDs = func() map[string]bool {
	out := make(map[string]bool, len(corePermissionDefinitions))
	for _, p := range corePermissionDefinitions {
		out[p.ID] = true
	}
	return out
}()

// IsCorePermission reports the canonical built-in permission namespace.
func IsCorePermission(id string) bool { return corePermissionIDs[id] }

func (r *Registry) registerCore() {
	source := Source{Kind: "core", ID: "nelvi", Version: coremodel.ModelVersion}

	for _, definition := range corePermissionDefinitions {
		r.permissions[definition.ID] = RegisteredPermission{Definition: definition, Source: source}
	}

	events := []coremodel.EventDefinition{
		{ID: "nelvi.file.created", Version: "1.0.0", Label: "Datei oder Ordner erstellt", Description: "Live-Dateisystemereignis nach erfolgreichem Commit.", Permission: "nelvi.files.use", Replay: true},
		{ID: "nelvi.file.updated", Version: "1.0.0", Label: "Datei oder Ordner geändert", Description: "Live-Dateisystemereignis für Metadaten, Inhalte, Verschiebungen und Freigaben.", Permission: "nelvi.files.use", Replay: true},
		{ID: "nelvi.file.deleted", Version: "1.0.0", Label: "Datei oder Ordner gelöscht", Description: "Live-Dateisystemereignis nach erfolgreicher Löschung oder Ablauf temporärer Dateien.", Permission: "nelvi.files.use", Replay: true},
	}
	for _, definition := range events {
		r.events[definition.ID] = RegisteredEvent{Definition: definition, Source: source}
	}

	// Concrete application source is not part of the Core registry. RC3 keeps the
	// existing managed NAR runtime path while app sources live under /apps and
	// are consumed through the transitional generated source catalog.

}
