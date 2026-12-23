# Nelvi 1.0.0 — Full LLM Context

Generated from canonical Nelvi 1.0.0 technical documentation. Read `AI_INSTRUCTIONS.md` for binding rules; this combined file is a convenience copy, not a separate API authority.


---

<!-- SOURCE: docs/README.md -->


# Nelvi 1.0.0

Dies ist der **öffentliche Dokumentationsentwurf für Nelvi 1.0.0**. Die Veröffentlichung wird erst freigegeben, wenn die Prüfpunkte unter [Release-Freigabe](RELEASE.md) erfüllt sind. Ein Dokumentationsentwurf ist keine Aussage darüber, dass die Software bereits produktionsfreigegeben wurde.

Nelvi ist eine browserbasierte Desktop- und Anwendungsplattform mit einem Go-Core, einem Angular-Frontend und einer eigenen App-Laufzeit. Anwendungen werden über das Nelvi-App-Paketformat installiert und durch die Plattform verwaltet.

## Einstieg

- [Architektur](ARCHITECTURE.md) – Komponenten und Verantwortlichkeiten
- [Workspace-Anzeigemodi](WORKSPACE.md) – Desktop, Single App View, mobile Launcher-Darstellung und Touch-Bedienung
- [Technische Schnittstellen](TECHNICAL-SPECIFICATIONS.md) – NAR, Nexa, App-API, Organisationen und Berechtigungen
- [Verbindlicher Desktop-UX-Standard](DESKTOP-UX.md) – einheitliche Regeln für Desktop-Apps, Dialoge, Listen und Verwaltung
- [App-Entwicklung mit dem NDK](DEVELOPMENT.md) – eigene Apps erstellen und bauen
- [NService-Entwicklung mit dem NDK](NSERVICE-DEVELOPMENT.md) – Backend-Services erstellen, SDK verwenden und .nservice-Artefakte bauen
- [Installation und Betrieb](DEPLOYMENT.md) – Betriebsübersicht und vertiefende Anleitungen
- [Lokale Installation](INSTALLATION.md) – Docker Compose und Erststart
- [Konfiguration](CONFIGURATION.md) – Variablen, Passwörter und Secrets
- [Betrieb und Diagnose](OPERATIONS.md) – Logs, Fehlerbilder und Wartung
- [Sicherheit](SECURITY.md) – Bedrohungsgrenzen und Betreiberpflichten
- [Backup und Wiederherstellung](BACKUP-RESTORE.md) – geprüfter CLI-Befehlssatz und Wiederanlauf
- [Dokumentations- und Versionsregeln](VERSIONING.md) – öffentlicher Versionsstandard
- [Release-Freigabe](RELEASE.md) – notwendige Prüfungen vor Veröffentlichung

## Dokumentationsstatus

Diese Seiten sind die neue Grundlage für die spätere öffentliche Dokumentation. Die technischen Spezifikationen zu NAR, Nexa, App-API, Organisationen und Berechtigungen wurden anhand der Quellcode-Schnittstellen konsolidiert. Installations-, Konfigurations-, Sicherheits- und Betriebsanleitungen werden anhand des Quellcodes gepflegt; ihre praktische Einsatzfähigkeit muss vor einer Veröffentlichung in einer echten Betriebsumgebung bestätigt werden. Nicht dokumentierte Funktionen dürfen nicht als zugesicherte öffentliche API behandelt werden.


---

<!-- SOURCE: docs/WORKSPACE.md -->


# Nelvi Workspace 1.0.0

Nelvi Workspace besitzt mehrere eigenständige Anzeigemodi über gemeinsamen, unveränderten App-Laufzeit-, Organisations- und Sitzungsdiensten. Die jeweilige Ansicht verändert keine Core-Berechtigung.

## Desktop Mode

Die bisherige Desktop-Oberfläche mit frei verschiebbaren und überlappenden Fenstern, Taskleiste, App-Menü und den bekannten Fensteraktionen bleibt unverändert. Der Anzeigemodus wird **nicht** in der Desktop-Topbar gewählt.

Auf Tablets passt derselbe Desktop Mode die Bedienflächen automatisch an die letzte tatsächliche Finger- oder Mausinteraktion an. Auf Smartphones (bis einschließlich 640 CSS-Pixel) wird Desktop Mode als mobiler Launcher dargestellt. Der Launcher ist kein separater Workspace-Modus.

## Single App View

Single App View ist eine **eigenständige Workspace-Oberfläche**. Der Administrator der aktuellen Organisation legt eine App-ID fest. Ausschließlich deren App-Fenster werden angezeigt, ohne frei wählbare Apps, klassische Desktop-Taskleiste oder App-Switcher. Wenn die zugewiesene App im serverseitig gefilterten App-Katalog des Benutzers nicht verfügbar ist, erscheint stattdessen eine Fehlermeldung; Nelvi startet keine alternative Anwendung.

Die kleine Single-App-Topbar ermöglicht Designwechsel, Abmeldung und den Zugang zu einem **Einstellungsmodal**. Einstellungen öffnen in dieser Ansicht kein zusätzliches Desktop-Fenster. Bei einem Moduswechsel bleiben bestehende App-Instanzen und ihre Wiederherstellungsdaten grundsätzlich bestehen; die betroffene Anwendung wird nicht allein wegen der Darstellung neu gestartet. Die Desktop-Geometrie wird durch die Single-App-Darstellung nicht überschrieben.

## Organisationsgesteuerte Anzeigemodi

In **Einstellungen → Allgemein** legt ein berechtigter Organisationsadministrator folgende Werte fest:

- **Standardmodus:** Standard für Benutzer ohne eigene Auswahl.
- **Erlaubte Modi:** Welche Ansichten Benutzer optional wählen dürfen (Desktop Mode, Single App View, Tab Mode, Sidebar Mode oder freigegebene Kombinationen).
- **App-ID für Single App View:** Eine momentan für den Administrator verfügbare Anwendung; die individuelle Freigabe jedes Nutzers wird beim App-Katalog weiterhin kontrolliert.

Standardmäßig ist allein Desktop Mode aktiviert. Die Organisationsvorgaben werden im Go-Core gespeichert und bei `settings.get` an den angemeldeten Benutzer übermittelt. Nur wenn mehrere Modi erlaubt sind, erscheint in den Benutzereinstellungen eine persönliche Modusauswahl. Unzulässige, veraltete oder zuvor gespeicherte Alternativen haben keine Wirkung. Richtlinienänderungen werden organisationsbezogen an angemeldete Clients gemeldet.

Die reservierten Workspace-Einstellungen lassen sich nicht über den generischen Settings-Key/Value-Schreibweg umgehen. Das Backend prüft die Richtlinie, die Administratorrolle und die App-Zuordnung. Diese Anzeigegrenzen ersetzen nicht die normalen API-, NAR- und Organisationsberechtigungen.

## Tab Mode

Der Tab Mode ist eine eigenständige Workspace-Oberfläche mit einer Tab-Leiste statt Desktop-Taskleiste und frei verschiebbaren Fenstern. Benutzer können mehrere aktuell freigegebene Anwendungen über „Apps“ öffnen, zwischen ihren laufenden Fenstern wechseln und Tabs schließen. Beim Schließen von App-Tabs gelten weiterhin die vorhandenen Schutzmechanismen für ungespeicherte Änderungen. Das Öffnen einer App erfolgt nur über den bereits organisations- und benutzergefilterten App-Katalog; bestehende Berechtigungen werden nicht umgangen.

Die App-Instanzen und ihre Programme laufen unverändert weiter, wenn der Darstellungsmodus gewechselt wird. Gespeicherte Desktop-Fenstergeometrien bleiben bestehen. Auf schmalen Bildschirmen ist die Tab-Leiste horizontal scrollbar; der Desktop-Launcher wird im Tab Mode nicht angezeigt.

Der Organisationsadministrator kann Tab Mode als Standard oder als erlaubte Alternative festlegen. Ist er nicht freigegeben, wird er nicht angeboten und auch vom Core nicht akzeptiert. Einstellungen öffnen als reguläre App im Tab Mode.

## Sidebar Mode

Sidebar Mode ist eine **eigenständige Workspace-Oberfläche** mit einer festen linken App-Navigation, Suchfeld und einem zentralen Anwendungsbereich. Das Bedienkonzept orientiert sich an einer klaren, dauerhaft sichtbaren Navigation, wie man sie aus webbasierten Kollaborationsplattformen kennt. Es ist keine zweite Desktop-Taskleiste. Eine schlanke Topbar bietet Designwechsel, Einstellungen und Abmeldung. Auf schmalen Displays wird die Navigation zu einer einklappbaren Seitenleiste.

Die Navigation listet nur Apps aus dem authentifizierten und organisationsbezogen gefilterten Nelvi-Katalog. Bereits geöffnete Instanzen werden fokussiert, statt standardmäßig neue zu erzeugen. Terminal- und App-Fenster behalten ihren Zustand; Fenstergrößen des Desktop Mode werden beim Wechsel nicht überschrieben. Die normalen NAR-, Benutzer- und Organisationsrechte gelten unverändert. Der Organisationsadministrator kann Sidebar Mode als Standard oder freigegebene Alternative aktivieren.

## Dashboard Mode

Dashboard Mode ist eine eigenständige Workspace-Oberfläche mit einem konfigurierbaren Startbereich. Die Widgets **Apps**, **Aktive Anwendungen**, **Uhr** und **Konto** können angeordnet und aktiviert werden. Ein gestartetes App-Fenster belegt den zentralen Bereich und kann über die Dashboard-Navigation wieder verlassen werden. Desktop-Fenstergeometrien bleiben gespeichert und werden nicht überschrieben.

## Architektur und Bedienbarkeit

Die App-Instanzen bleiben in einem gemeinsamen, dauerhaft gemounteten Angular-Host. Die visuellen Oberflächen **Single App**, **Tabs**, **Sidebar** und **Dashboard** besitzen getrennte SCSS-Module, während mobile Safe-Areas und Eingabeprofile gemeinsam verwaltet werden. Beim Single App View beschränkt zusätzlich der Window Manager die Fokus- und Interaktionsmöglichkeiten auf die App-ID aus der Organisationsrichtlinie. Nicht erlaubte Fenster bleiben für eine spätere Desktop-Rückkehr erhalten, sind aber **inert** und für Assistenztechnologien verborgen. Beim Verlassen von Single App wird das zuvor fokussierte Fenster nach Möglichkeit wieder ausgewählt.

Für Tablet-Eingaben werden Ziehen und Größenänderung anhand der jeweiligen Pointer-ID verfolgt; zusätzliche Finger beenden keine fremde Geste. Ein `pointercancel` setzt abgebrochene Geometrieänderungen zurück. Diese Änderungen sind reine UI-Schutzmechanismen; die tatsächliche App-Autorisierung findet weiterhin im Core statt.

## Technische Grenzen

Ein erfolgreicher Quellcode- und Go-Test beweist weder einen vollständigen Browser-End-to-End-Test noch einen erfolgreichen Angular-/Docker-Produktionsbuild. Derartige Prüfungen sind separat abzunehmen. Die mobile Ansicht läuft weiterhin in einem Web-Browser; native Betriebssystemgesten stehen nicht vollständig unter der Kontrolle von Nelvi.


---

<!-- SOURCE: docs/TECHNICAL-SPECIFICATIONS.md -->


# Nelvi 1.0.0 – Technische Schnittstellen

Die folgenden Dokumente sind die **maßgebliche öffentliche technische Dokumentation für Nelvi 1.0.0**. Sie beschreiben implementierte Schnittstellen, keine zukünftigen Funktionen. Änderungen an den maschinenprüfbaren Katalogen werden durch den Dokumentations-Contract erkannt.

| Thema | Spezifikation |
| --- | --- |
| Paketformat, Quellmanifest und Build | [NAR und NDK](NAR.md) |
| Oberfläche und Logik der Apps | [Nexa](NEXA.md) |
| Core-RPC, App-Aufrufbarkeit und Fehler | [App-API](APP-API.md) |
| Hierarchische Mandantenzuordnung | [Organisationen](ORGANIZATIONS.md) |
| Berechtigungen und Sicherheitsgrenzen | [Berechtigungen](PERMISSIONS.md) |

## Gültigkeitsgrenzen

- Dokumentierte Funktionsnamen garantieren **keine** individuelle Berechtigung. Der Server prüft jede Anfrage im konkreten Benutzer-, App- und Organisationskontext.
- Ein erfolgreich gebautes oder syntaktisch validiertes Paket ist noch kein Nachweis für fehlerfreien Fensterstart oder die vollständige Ausführung aller Handler.
- NDK-Quellmanifest (`app.json`), Binärartefakt (NAR) und Nexa-Programm sind drei verschiedene Schichten; ihre Felder dürfen nicht vermischt werden.
- Bestehende technische Dokumente außerhalb des öffentlichen Bereichs sind Quellmaterial für die Prüfung, aber **nicht die zugesicherte 1.0.0-Schnittstelle**.

Diese Dokumentation ist weiterhin ein Freigabeentwurf; die endgültige Veröffentlichung setzt die Prüfungen unter [Release-Freigabe](RELEASE.md) voraus.


---

<!-- SOURCE: docs/NAR.md -->


# Nelvi 1.0.0 – NAR-Paketformat und Quellmanifest

## Zwei Ebenen

**`app.json` ist nur das NDK-Quellmanifest** (`schema: "nelvi.app-source/v1"`). Es wird nicht als JSON an Nelvi OS ausgeliefert. `ndk build` wandelt den Projektordner in ein **einzelnes kanonisch codiertes CBOR-Artefakt** um. Die Ressourcen liegen eingebettet im Dokument und werden über Ressourcen-IDs referenziert, nicht über Dateipfade.

## Unterstützte NAR-Formate

<!-- BEGIN GENERATED:NAR-FORMATS -->
| Dateiendung | NAR-format |
| --- | --- |
| `.napp` | `nelvi.app` |
| `.nservice` | `nelvi.service` |
| `.naddon` | `nelvi.addon` |
| `.nbundle` | `nelvi.bundle` |
<!-- END GENERATED:NAR-FORMATS -->

## NDK-Quellmanifest (`app.json`)

<!-- BEGIN GENERATED:APP-MANIFEST-FIELDS -->
| JSON-Feld | Go-Typ | Optional bei der Serialisierung |
| --- | --- | --- |
| `type` | `string` | ja |
| `native` | `*nar.NativeAppSpec` | ja |
| `nativeBuild` | `*NativeBuildSource` | ja |
| `nativeInstall` | `*nar.NativeInstallSpec` | ja |
| `iconFile` | `string` | ja |
| `schema` | `string` | nein |
| `id` | `string` | nein |
| `name` | `string` | nein |
| `version` | `string` | nein |
| `publisher` | `string` | nein |
| `description` | `string` | nein |
| `icon` | `string` | nein |
| `entry` | `string` | nein |
| `launchPermission` | `string` | nein |
| `permissions` | `[]string` | nein |
| `singleInstance` | `bool` | nein |
| `guestAccess` | `bool` | ja |
| `targets` | `[]string` | ja |
| `delivery` | `string` | ja |
| `defaultLocale` | `string` | ja |
| `locales` | `map[string]string` | ja |
| `windows` | `[]WindowDefinition` | nein |
| `fileAssociations` | `[]nar.FileAssociation` | ja |
| `pickFileOnLaunch` | `bool` | ja |
| `oauthIntegrations` | `[]nar.OAuthIntegration` | ja |
| `serviceDependencies` | `[]nar.ServiceDependency` | ja |
<!-- END GENERATED:APP-MANIFEST-FIELDS -->

### Native Linux APK packages (runtime v2, DEV)

`nativeInstall` is a top-level declaration in `app.json` and in the canonical
signed NAR app payload. Retain `type: "native-linux"`, workspace-only launch
permissions, a single initial window and the existing `native` resource,
network and persistence requests. Omit `native.image`, `native.imageId` and
`nativeBuild`. Example fragment (illustrative Firefox request, not an actual
approved publisher artifact or a tested package closure):

```json
{
  "nativeInstall": {
    "baseContract": "nelvi.native-runtime/v2",
    "distribution": "alpine:3.22",
    "repositories": ["main", "community"],
    "packages": ["firefox"],
    "launcher": ["/usr/bin/firefox"]
  }
}
```

Repository values are logical identifiers, not URLs or trust anchors. Package
values are plain names, not shell fragments, flags or dependency expressions.
The launcher is an argv array rooted at a guest `/usr/bin/<executable>`; it is
not a host path or shell command. No arbitrary OCI, mount, device, capability
or hook fields are accepted. Unknown fields fail validation. Bounds: at most
16 repositories, 64 package names, 32 argv elements, 4096 bytes per argument.
The existing NAR Ed25519 signature covers the declaration. `ndk validate`,
`build`, `inspect`, `sign` and `verify` use the shared Go contract. Cryptographic
verification is not publisher approval or APK repository approval.

The canonical trusted resolver still needs to bind the approved repository
keys, exact signed index snapshots, complete dependency closure, architecture,
package digests, runtime base and artifact identity to the P4 revision. Until
that resolver and installation integration exist, Core/store installation of
v2 packages is deliberately rejected; no v1 Docker-image fallback is allowed.
Existing v1 packages retain their original contract until the planned cutover.
No claim of real Firefox compatibility or availability is made by this example.

### Native Linux Build-Pakete

Native Linux Apps können im Quellmanifest `nativeBuild` anstelle eines externen
OCI-Image-Verweises deklarieren. Das NDK übernimmt den exakten Runtime-Release,
den festen Debian-Snapshot, die Paketnamen und die begrenzten Launcher- und
Konfigurationsdateien als kanonische, signierte NAR-Ressource `native.build`.
Der daraus gebildete `nelvi-native-build:`-Verweis bezeichnet die Bauanleitung,
nicht ein fertiges OCI-Image. Der verwaltete Controller erzeugt bei der Installation
das Image auf seiner Docker-Engine; erst das geprüfte Ergebnis erhält eine
verbindliche OCI-Image-ID in der bestehenden Image-Registry. Die vorhandene
Herausgeber-Vertrauensprüfung bleibt verbindlich. Beliebige Dockerfiles oder
Host-Build-Optionen sind nicht Teil dieses Vertrags. Der externe, digestgebundene
Registry-Verweis bleibt alternativ unterstützt. Die tatsächliche Host-Abnahme
des Build-Pfads ist noch nicht abgeschlossen.

### Persönliche OAuth2-Integrationen

```json
"oauthIntegrations": [
  { "provider": "example", "scopes": ["files.read"],
    "registration": {
      "name": "Example Account",
      "authorizationEndpoint": "https://identity.example.org/authorize",
      "tokenEndpoint": "https://identity.example.org/token",
      "registrationEndpoint": "https://identity.example.org/register",
      "allowedOrigins": ["https://api.example.org"]
    }
  }
]
```

`registration` is an optional non-secret, publisher-declared RFC 7591 provider
registration descriptor. It may also contain `issuer` and `jwksUri` for OIDC.
Alternatively, an OIDC provider may declare `discoverRegistration: true` and
a pinned `issuer` instead of `registrationEndpoint`; Nelvi reads only the
issuer's verified discovery metadata, checks pinned endpoint equality and
requires the RFC 7591 registration endpoint to match the authorization origin.
When the provider does not advertise an RFC 7591 endpoint, Nelvi reports
`registration_unsupported` and does not guess a client ID. This is not a
substitute for provider-specific or hosted-app approval.

If the provider supports public dynamic registration, Nelvi validates the NAR,
creates the provider through its **existing encrypted provider store**, obtains
the provider-issued OAuth client credentials and binds the callback to the
current Workspace host. Neither the administrator nor the user enters IDs.
Reinstallation is idempotent; new scopes or changed endpoints require renewed
installation approval. The app declares `nelvi.oauth2.connect` and optionally
`nelvi.oauth2.request` but neither may be a `launchPermission`. Approval of an
installed NAR grants those OAuth operations only to that app for eligible users,
not globally. The user consents at the external provider when signing in.
Providers without permitted automatic registration cannot be made ready by
Nelvi alone; the Core reports the dependency instead of fabricating success.

Die Installationsvorschau zeigt OAuth-Anforderungen für jede App im Paket an.
Sie steht für lokale Pakete und im App Store zur Verfügung. Die Bestätigung
gilt für die geprüfte Paketdatei und den installierten Vorgänger.
Aktualisierungen mit geänderten OAuth-Anforderungen verwenden diese Vorschau. Releases mit unveränderten Anforderungen behalten gültige persönliche
Verbindungen. Deaktivierte und entfernte Apps können die Verbindungen nicht nutzen.

### Zielplattform eines signierten App-Pakets

Neue App-Pakete können im `app.json` mit `"targets": ["workspace"]`,
`"targets": ["compose"]` oder `"targets": ["workspace", "compose"]`
explizit ihre Ausführungsumgebung festlegen. Das NDK nimmt diese Eigenschaft
in die **kanonisch signierten NAR-Daten** auf. Der Core setzt die Wahl bei der
Workspace-Katalogausgabe und Ressourcenfreigabe sowie bei der Compose-App-
Veröffentlichung und Grant-Prüfung durch.

Bestehende Pakete **ohne `targets`** behalten ihre bisherige Kompatibilität;
die neue Eigenschaft wird ihnen nicht nachträglich hinzugefügt. `targets`
gewährt **keinen** öffentlichen Zugriff: dafür sind zusätzlich
`guestAccess: true` vom Entwickler, `guestAllowed: true` vom Website-Administrator,
eine aktive Veröffentlichung und die signierte App erforderlich. Programme von
öffentlichen Gästen bleiben ausschließlich lokal. Der Core prüft weiterhin alle
Sitzungen und Berechtigungen. Das Ziel `compose` stellt keine Workspace-Rechte bereit.

Ein App-Projekt kann beispielsweise so erzeugt werden:

```sh
ndk create --id org.example.demo --name "Demo" demo
cd demo
ndk validate .
ndk build
ndk validate dist/org.example.demo.napp
```

Im Projekt stehen die Nexa-Quellen (`.nxsh`) als normale Dateien. Der Build übersetzt die `entry`-Datei mit den übrigen Quellen ihres Ordners und bettet das Programm als Ressource `ui.main` vom Typ `nexa` ein. Alle deklarierten Fenster verwenden dieses Programm; das NAR-Laufzeitformat kennt pro Fenster eine eigene UI-Ressourcen-ID.

Das Manifest muss mindestens ein Fenster enthalten; im validierten NAR-App-Dokument muss mindestens eines als `initial` markiert sein. Jedes Fenster referenziert ein eingebettetes Nexa-Programm.

### `.nservice`: Container-Ausführungsvertrag, Konfiguration und Secrets

Bestehende Services ohne `execution` bleiben im bisherigen `callback`-Format. Neue Container-Dienste deklarieren `execution: "container"`, eine unterstützte Laufzeitkennung und einen eingebetteten Einstiegspunkt. `container.files` ordnet eingebettete NAR-Ressourcen sicheren relativen Pfaden unter `/app` zu. Startargumente werden als Argumentliste übergeben; es wird kein Shell-Kommando zusammengesetzt. Der Vertrag umfasst `protocol: "nelvi.service/1"`, einen Prozess-Healthcheck und Ressourcenlimits.

**Netzwerk ist für Services standardmäßig gesperrt.** Der Container-Vertrag akzeptiert ausschließlich `networkPolicy: "core-only"`; externe und frei definierbare Peer-Netzwerkregeln werden abgewiesen. `nelvi.files.use` ist die eng begrenzte Ausnahme für den vorhandenen File-Service-Datenpfad, wie unten beschrieben. Container-Services dürfen keine `nelvi.network.*`-Berechtigungen deklarieren. Der Core verweigert `network.request` für Service-Prozesse und Service-eigene Worker; er ist kein Internet-Proxy.

Der Servicecontroller verwendet einen explizit konfigurierten lokalen Docker-Unix-Socket. Die aktuell unterstützte Docker-Engine muss mindestens Version 28 besitzen. Der erwartete Daemon-Identifier kann fest gepinnt werden; die Produktions-Compose-Konfiguration verlangt diesen Pin. **Der gewählte Docker Engine muss derselbe Engine sein, auf dem Core und die Service-Container laufen**, weil der Controller Core-Container und die zugehörigen Netzwerke innerhalb genau dieses Engines verwaltet. Für produktive Installationen wird eine dedizierte Docker-Engine empfohlen. Wie diese bereitgestellt wird, ist Deployment-Sache: direkt auf einem Host, in einer VM, in einem LXC oder in einer anderen geeigneten Umgebung. Fedora und LXC sind keine Voraussetzung und kein Bestandteil des Nelvi-Produktstandards. Ein entfernter Docker-Daemon wird in diesem Build noch nicht unterstützt; dafür ist später ein authentifizierter NService Node Agent vorgesehen.

Jede Service-Instanz bekommt ein eigenes internes Docker-Netzwerk mit isoliertem Gateway. Standardmäßig sind nur diese Instanz und Core verbunden. Deklariert ein Service zusätzlich `nelvi.files.use`, wird ausschließlich der vorhandene Nelvi File Service als weiterer Peer in genau dieses Netzwerk aufgenommen. Andere Service-Netzwerke werden nicht geteilt, der Controller selbst ist nicht an ihnen angeschlossen, und Core routet nicht zwischen seinen Netzwerkschnittstellen. Service-Container erhalten keine veröffentlichten Ports, keinen Docker-Socket, keine Host-Mounts und keine zusätzlichen Linux-Capabilities. Der Controller baut Images offline und lädt keine Basisimages nach; Administratoren müssen freigegebene Runtime-Images vorab lokal bereitstellen.

Der Dienst erhält `NELVI_CORE_URL` mit dem fest vorgegebenen Endpunkt `http://nelvi-core:8080/_nelvi/internal/services/host-call` sowie ein kryptografisch zufälliges, pro Service-Instanz vergebenes `NELVI_SERVICE_TOKEN`. Der Core authentifiziert dieses Token gegen die aktive Serviceinstanz und führt Aufrufe ausschließlich über die interne Host-Bridge aus.

Container-Services können eine typisierte, organisationsbezogene `configuration` deklarieren. Unterstützt werden `string`, `integer`, `number` und `boolean`; String-Felder können `enum` und `maxLength` definieren. Pflichtfelder und Standardwerte werden beim Speichern und Lesen validiert. Konfigurationswerte werden getrennt von den normalen Service-Daten gespeichert. Sensible Werte wie Passwörter, Tokens oder API-Schlüssel gehören nicht in `configuration`. Fehlende Pflichtfelder werden durch die Admin-RPC als `missingRequired` gemeldet; der Service erhält bei unvollständiger Konfiguration einen Fehler von `config.get`, der Service-Start wird in diesem Build aber noch nicht automatisch blockiert.

Geheimnisse werden als benannte Aliase unter `service.secrets` deklariert. Das signierte NAR enthält nur Alias, Beschreibung und Pflichtkennzeichnung, niemals den tatsächlichen Secret-Verweis oder den Wert. Ein Organisationsadministrator bindet nach der Installation einen Alias an ein Secret der aktiven Organisation. In diesem Build sind dafür ausschließlich `organization`-Secrets freigegeben; System-, Bundle- und Addon-Secrets werden nicht an Container-Services weitergereicht. Der Service kann ausschließlich einen deklarierten Alias über den internen Host-Call `secrets.resolve` auflösen. Der Core prüft bei jedem Abruf die Serviceinstanz, die Organisation, den Alias und die aktuelle Secret-Zuordnung. Standardmäßig liefert der Aufruf UTF-8-Text; mit `encoding: "base64"` können binäre Secret-Werte verlustfrei übertragen werden. Ungültiges UTF-8 wird nicht stillschweigend ersetzt. Der Klartext wird nicht über eine Workspace-/WebSocket-RPC zurückgegeben. `required` verhindert in diesem Build noch nicht automatisch den Start der Serviceinstanz; die Bindungs-RPC meldet fehlende Pflicht-Aliase über `missingRequired`, und `secrets.resolve` liefert für einen ungebundenen Alias einen Fehler.

Die zugehörigen Service-Host-Calls sind `config.get` und `secrets.resolve`. Administratoren verwalten Werte über `nar.services.config.get`, `nar.services.config.set`, `nar.services.secrets.bindings` und `nar.services.secrets.bind`. `config.set` ersetzt das vollständige Konfigurationsobjekt; `config.get` für Administratoren meldet fehlende Pflichtfelder über `missingRequired` sowie veraltete oder ungültige Werte über `invalidKeys`. Normale generische Settings-RPCs dürfen die reservierten Service-Konfigurations- und Secret-Binding-Namespaces nicht lesen oder verändern.

Die zentrale administrative Verwaltung von NService befindet sich im bestehenden [Admin Center](NSERVICE-ADMINISTRATION.md). Die Hintergrundverwaltung zeigt nur Aktivitäten und Betriebszustände; sie ist keine zweite Service-Steuerungsoberfläche.

Für die Erstellung eigener `.nservice`-Quellprojekte, die NDK-Projektvorlagen und die bereitgestellten Sprach-SDKs siehe [NService-Entwicklung mit dem NDK](NSERVICE-DEVELOPMENT.md). Das NDK verwendet für den Service-Runtime-Teil direkt den kanonischen `nar.ServiceSpec`; nur die Zuordnung lokaler Quelldateien zu NAR-Ressourcen ist build-spezifische Projektmetadaten.

Container-Services können mit der im NAR-Dokument auf oberster Ebene deklarierten Berechtigung `nelvi.files.use` außerdem den vorhandenen virtuellen Nelvi File Service verwenden. Diese Berechtigung ist für Container-Services mit Organisations-Scope vorgesehen. Sie steht im top-level Feld `permissions` des NAR-Dokuments, nicht innerhalb des `service`-Objekts. Dafür wird kein eigener Service-Dateispeicher angelegt: Service-Dateien liegen im bestehenden `bundle`-Scope des zugehörigen NAR-Bundles und unterliegen dessen vorhandener Organisations- und Bundle-Speicherquote. Service und Apps desselben Bundles verwenden damit denselben Bundle-Dateibereich. Die gespeicherten Pfade bleiben je Organisation getrennt; die bestehende Bundle-Quotenberechnung wird unverändert weiterverwendet. Pfade werden relativ zur Bundle-Wurzel angegeben. Unterstützte Host-Calls sind `files.roots`, `files.list`, `files.stat`, `files.folder.create`, `files.upload.create`, `files.download.create`, `files.move`, `files.delete`, `files.versions.list` und `files.versions.restore`. ACL-Freigaben und andere Bundle-Dateibereiche werden nicht über die Service-Bridge freigegeben.

Binärdaten laufen nicht durch den JSON-Host-Call: `files.upload.create` und `files.download.create` geben die bereits vom Core ausgestellten, kurzlebigen Nelvi-Transfer-Tickets zurück. Der Service überträgt die Bytes anschließend über `NELVI_FILE_SERVICE_URL` direkt an den vorhandenen File-Service-Datenpfad (`/_nelvi/internal/files/upload` beziehungsweise `/_nelvi/internal/files/download`) und verwendet den Header `Authorization: NelviFile <token>`. Der öffentliche Browser-Datenpfad bleibt getrennt; Diensttickets werden nur am internen Pfad angenommen. Bei delegierten Benutzerzugriffen prüft der File Service zusätzlich die ursprüngliche Workspace-Sitzung und deren aktuelle Zugangsberechtigung. Der File Service prüft das Ticket und nutzt dieselben Metadaten-, Blob-, Quoten- und Versionsspeicher wie Workspace und Apps. Der Service kombiniert die zurückgegebene relative URL mit `NELVI_FILE_SERVICE_URL` und sendet den Ticket-Header; die Bytes werden nicht base64-kodiert durch die Host-Bridge geschoben. Transfer-Tokens dürfen nicht protokolliert oder dauerhaft gespeichert werden. Ohne `nelvi.files.use` wird weder der File-Service-Endpunkt an den Container übergeben noch der File Service in dessen isoliertes Netzwerk aufgenommen.

App-Service-RPC ist bereits implementiert: Eine App deklariert in `app.serviceDependencies` den Service und die erlaubten API-Methoden. Der Core prüft die aktive Organisationszuordnung, die exakte Serviceversion, die beidseitig deklarierten Berechtigungen und die Benutzerberechtigung bei jedem Aufruf. Öffentliche Compose-Gast-Apps dürfen keine NService-Container aufrufen.

Container-Services können dieselbe `ServiceDependency`-Deklaration unter `service.serviceDependencies` verwenden. Damit wird kein zweites RPC-Protokoll eingeführt: Der aufrufende Service nutzt den bestehenden internen Host-Call `services.invoke`, und der Core verwendet denselben `nelvi.service/1`-Invoke-Vertrag wie bei App-Service-RPC. Der aufrufende Service muss zusätzlich `nelvi.services.invoke` in `permissions` deklarieren. Jede Abhängigkeit nennt `serviceId`, optional eine exakte `version` und die erlaubten `methods`. Für jede Methode müssen aufrufender und aufgerufener Service die von `apiMethods` geforderte Permission deklarieren. Der Core prüft bei jedem Aufruf den aktiven Organisationskontext, die installierte Zielversion, die laufende Zielinstanz und die Scope-Zuordnung. Der Zielservice muss bereits durch die bestehende Service-Runtime gestartet und gesund sein; ein Aufruf startet keine Container selbst. Selbst- und zyklische Abhängigkeitspfade werden abgewiesen. Die Call-Context-Metadaten enthalten aufrufende Service- und Instanz-ID sowie Organisations-/Benutzerkontext, aber niemals das Host-Call-Token. `nelvi.services.invoke` ist eine Service-Capability und ersetzt keine Benutzerberechtigung für App-Service-RPC.

**Workspace invocation authority.** Core-issued interactive invocations carry an opaque, short-lived credential in the internal `X-Nelvi-Service-Invocation` header. The generated Go, Node.js, Python and PHP SDKs automatically use it for host calls within the handler (Go handlers must propagate their provided context). The credential is bound to the target service instance generation and is revoked when the invocation ends. Core revalidates the original Workspace session, organization, domain or administrator admission, app access and the API permission chain. Nested service calls inherit and extend the same authority; delegated worker jobs persist the permission chain without persisting the credential. Service-owned transfer tickets created by the handler retain the original Workspace session and permission chain. Autonomous lifecycle work outside an invocation continues to use the independent instance credential. Custom SDKs must forward the invocation credential as the Bearer token on the existing host-call endpoint, never copy it into results, log it or fall back to the instance credential if a delegated call is rejected. This does not turn independent organization services into user-sandboxed code.

Beispiel für Service-zu-Service-Abhängigkeiten im `.nservice`-Manifest:

```json
{
  "permissions": ["nelvi.services.invoke", "com.example.store.invoke"],
  "service": {
    "serviceDependencies": [
      { "serviceId": "com.example.store", "version": "1.0.0", "methods": ["put", "get"] }
    ]
  }
}
```

Beispiel für den `service`-Teil eines Container-Services (die `resource`-IDs müssen auf Ressourcen im selben `.nservice` zeigen):

```json
{
  "execution": "container",
  "runtime": "go",
  "entry": "service.main",
  "memoryMb": 256,
  "cpuMillis": 750,
  "pidsLimit": 96,
  "configuration": [
    { "key": "smtp.host", "type": "string", "description": "SMTP server", "required": true, "maxLength": 255 },
    { "key": "smtp.port", "type": "integer", "default": 587 },
    { "key": "smtp.encryption", "type": "string", "default": "starttls", "enum": ["starttls", "tls"] }
  ],
  "secrets": [
    { "id": "smtp.password", "description": "SMTP account password", "required": true }
  ],
  "container": {
    "protocol": "nelvi.service/1",
    "networkPolicy": "core-only",
    "files": [
      { "resource": "service.main", "path": "main.go" },
      { "resource": "service.module", "path": "go.mod" }
    ],
    "args": [],
    "healthcheck": { "kind": "process", "intervalMs": 5000, "timeoutMs": 1000, "retries": 3 }
  }
}
```

Container resource limits are enforced by Docker when the service container is
created. `memoryMb` is limited to 4096 MiB; `cpuMillis` accepts 100–8000
millicores; and `pidsLimit` accepts 16–4096 processes/threads. Omitted values
use platform defaults of 128 MiB, 1000 millicores (one CPU), and 64 PIDs.
These fields are available only for `execution: "container"`; they do not
grant additional host or network capabilities.

The runtime identifier selects a registered, network-restricted image builder/runtime adapter. A package cannot request arbitrary host paths, a different network policy or an alternate Docker daemon.

## CBOR-Verträge und Grenzen

Die Formatversion des Artefakts ist `1`. Der NAR-Decoder akzeptiert nur das implementierte kanonische CBOR-Profil. Unbekannte Paketfelder, ungültige Ressourcenreferenzen oder nicht übereinstimmende SHA-256-Ressourcenprüfsummen werden zurückgewiesen. Die Datei-Endung muss zum `format` passen.

Die aktuellen Obergrenzen aus der Go-Validierung sind:

<!-- BEGIN GENERATED:NAR-LIMITS -->
| Go-Konstante | Wert (Go-Ausdruck) |
| --- | --- |
| `MaxArtifactBytes` | `256 * 1024 * 1024` |
| `MaxResourceBytes` | `64 * 1024 * 1024` |
| `MaxResources` | `4096` |
| `MaxComponents` | `1024` |
<!-- END GENERATED:NAR-LIMITS -->

## Signaturen, Vertrauensstellung und Installation

NAR unterstützt Ed25519-Paketsignaturen. Eine **gültige Signatur belegt die Unverändertheit relativ zum verwendeten Schlüssel, nicht dessen Vertrauenswürdigkeit**. Repository-Vertrauen, administrative Installationsrechte und Organisationszuweisungen werden gesondert geprüft.

Die NDK-CLI enthält `create`, `build`, `package`, `validate`, `inspect`, `dev`, `keygen`, `sign`, `doctor` und `version`. `ndk dev` erstellt neue Artefakte nach Dateiveränderungen; eine lokale vollständige Nelvi-UI-Laufzeit wird dadurch nicht gestartet.

Quellcode-Bezug (internes Monorepo): `src/backend/internal/nar/model.go`, `src/backend/internal/nar/document.go`, `src/backend/internal/narsource/app.go`, `ndk/internal/cli/cli.go`.

## Compose-Besucher-Capabilities

Das signierte Ziel `app.targets` mit `compose` erlaubt lediglich die Ausführung in Compose, **nicht automatisch den Zugriff auf Core**. Für eine authentifizierte öffentliche Compose-App muss sich der Besucher mit einem gültigen IAM-Konto anmelden; Core prüft zusätzlich die veröffentlichte Host/Seite/Slot-Bindung, die Organisationszuweisung, `launchPermission` und die signierten App-Permissions. Die App eines angemeldeten Besuchers kann nur `entities.get`, `entities.query`, `entities.create`, `entities.update` und `entities.delete` verwenden. Jeder Entity-Typ braucht die passende, in NAR deklarierte und dem Besucher zugewiesene Operation-Permission; Schreiben erfordert `idempotencyKey`, Updates und Löschungen außerdem `expectedRevision`. Für individuelle Kunden-/Owner-Daten sind gesonderte serverseitige Datensatzregeln erforderlich. Apps anonymer Gäste besitzen weiterhin keinen Core-Zugriff.

#### Native Runtime v2 graphical bootstrap packages (DEV 26.12.0.26120122)

Declare application package roots, not the Runtime's graphical bootstrap.
The canonical Alpine 3.22 manager adds its fixed `bash`, `busybox`,
`busybox-binsh`, `dbus`, `sway` and `wayvnc` roots to the offline solver.
The signed app root list is unchanged, and the complete resolved package set
remains verified against the signed indexes and installed inventory. Declare
`main` and `community` as logical repository IDs for graphical v2 apps;
repository URLs, keys and authorization remain deployment-owned. The manager
never adds an undeclared repository or skips signature verification. Missing
runtime or launcher executables/interpreters block immutable publication.


---

<!-- SOURCE: docs/NEXA.md -->


# Nelvi 1.0.0 – Anwendungen in Nexa

Nelvi-Anwendungen und Compose-Seiten sind in **Nexa** geschrieben. Oberfläche und Logik stehen in einem Programm. Der Nexa-Compiler `nexac` übersetzt die Quelldateien (`.nxsh`) in ein Programm (`.nxb`), das in der App (`.napp`) liegt und im Client in einer eigenen virtuellen Maschine je Fenster läuft. Der Core führt keine Anwendungslogik aus.

Die Sprache selbst ist in der Dokumentation von Nexa beschrieben. Diese Seite beschreibt, was Nelvi dazugibt.

## Minimalbeispiel

```text
@use nelvi "nelvi"

component Main() {
	fn greet() {
		nelvi::Notify("Hallo aus Nelvi", "success");
	}

	viewnml {
		<section title="Willkommen" description="" icon="" variant="">
			<button label="Begrüßen" icon="" tone="primary" presentation="normal" active={false} disabled={false} busy={false} on:click={greet} />
		</section>
	}
}
```

Das Programm beginnt mit der Komponente `Main`. Weitere `.nxsh`-Dateien im Ordner der Einstiegsdatei werden mit übersetzt.

## Was Nelvi bereitstellt

Die Deklarationen liegen in `src/sdk/nexa` und in jedem mit `ndk create` erzeugten Projekt unter `sdk/nexa`:

- `nelvi.nxsh`: Funktionen und Ereignisse mit ihren Datentypen (`nelvi::Name`).
- `nelvi-ui.nxsh`: die Tags der Oberfläche.
- `nelvi-lib.nxsh`: fertige Bausteine und Hilfsfunktionen, die selbst in Nexa geschrieben sind.

Die englischen Referenzen des NDK (`NEXA_API.md`, `NEXA_COMPONENTS.md`) führen alle Funktionen mit Core-Methode und Berechtigung sowie alle Tags auf.

## Funktionen des Core

Jede Funktion des Core ruft genau eine Methode der [App-API](APP-API.md) auf. Der Core prüft Anmeldung, Organisation und Berechtigungen bei jedem Aufruf. Eine Funktion im Programm ist keine Berechtigungszusage: Die nötigen Berechtigungen müssen in `app.json` stehen und dem Benutzer erteilt sein.

- Aufrufe an den Core brauchen `await` in einer `async fn`.
- `nelvi::Name(…)` beendet den Handler bei einem Fehler. `nelvi::TryName(…)` gibt den Fehler als zweiten Wert zurück.
- Frei geformte Werte wie Einstellungen oder Ergebnisse von Hintergrundaufgaben kommen als JSON-Text.

## Fenster

Alle Fenster einer App verwenden dasselbe Programm. Jedes Fenster hat eine eigene virtuelle Maschine und einen eigenen Zustand.

Die Nexa-VM ist ein fertiges Programm aus dem Nexa-Release. Der Workspace lädt und prüft sie einmal direkt nach der Anmeldung im Hintergrund. Alle Fenster verwenden diese geladene VM, daher startet nur noch die eigene Instanz des Fensters. Der Service Worker speichert die VM nach dem ersten Laden. Ein Fenster, das vor dem Ende des Vorladens geöffnet wird, wartet auf denselben Ladevorgang.

- `nelvi::OpenWindow(windowType, parameters)` öffnet ein im Manifest deklariertes Fenster. `nelvi::LaunchParameter(name)` liest dort einen übergebenen Wert.
- `nelvi::SetCommand(…)` meldet einen Befehl für Befehlspalette, Menü und Tastenkürzel an. Beim Ausführen kommt das Ereignis `CommandInvoked` mit der ID des Befehls.
- `nelvi::PickFile(…)`, `nelvi::PickFiles(…)` und `nelvi::UploadFile(…)` verwenden den Dateidialog von Nelvi und benötigen `nelvi.files.use`.
- `nelvi::Translate(key, parameters)` liest einen Text aus den Sprachdateien der App. Wechselt der Benutzer die Sprache, kommt das Ereignis `LocaleChanged`; eine App liest ihre Texte dann neu, statt das Fenster neu zu starten, damit Eingaben erhalten bleiben.
- `nelvi::SetUnsaved(true)` meldet ungespeicherte Änderungen des Fensters. Schließen des Fensters, Beenden der App und Abmelden fragen dann zuerst nach; nach dem Speichern oder Verwerfen setzt die App den Wert mit `false` zurück.

Ereignisse empfängt der Tag `<hostEvent name="CommandInvoked" on:raised={handler} />`; der Name steht ohne `nelvi::`.

## Oberfläche

Die Tags aus `nelvi-ui.nxsh` sind die einzigen sichtbaren Elemente. HTML, eigene Stylesheets, DOM-Zugriff und JavaScript stehen nicht zur Verfügung. Ein Tag nennt alle seine Eigenschaften. Listen entstehen mit `<for>` und einer Zeilenkomponente. Darstellungsvarianten stehen jeder App zur Verfügung; Name oder ID einer App lösen keine Sonderdarstellung aus.

Für Aufbau und Verhalten gilt der [Desktop-UX-Standard](DESKTOP-UX.md).

## Grenzen

- Die virtuelle Maschine läuft in der Browser-Sandbox und kennt keine Zugangsdaten. Freier Netzwerkzugriff, Browser-Speicher und Node.js-Module sind nicht erreichbar.
- Ein Programm darf höchstens 1 MiB groß sein (`MaxNexaProgramBytes`).
- Nelvi begrenzt Speicher, Laufzeit und Aufrufe je Fenster.
- Ein Programm läuft nur, wenn es für die Nexa-Version der Nelvi-Installation gebaut wurde. Diese Version steht in `src/nexa-release.json`. `./nelvi.sh update-nexa` holt das neueste Nexa-Release, übernimmt die Prüfsummen aus dessen `SHA256SUMS`, übersetzt alle Apps und Beispiele mit dem neuen Compiler und schreibt die Datei erst danach. Ein Nexa-Update erscheint so immer mit einer neuen Nelvi-Version.
- `ndk validate` übersetzt das Programm und prüft die Berechtigungen seiner Funktionen. Das Verhalten der App muss in Nelvi getestet werden.

Quellcode-Bezug (internes Monorepo): `src/sdk/nexa`, `src/frontend/src/app/apps/nexa`, `src/backend/internal/narsource/nexa.go`.


---

<!-- SOURCE: docs/APP-API.md -->


# Nelvi 1.0.0 – Core-API für Apps

## Vertragsquelle

Die Core-Methode `system.api.describe` stellt die aktuelle Methodenbeschreibung zur Laufzeit bereit. Eine App darf nur Methoden verwenden, die `appCallable` sind. Zusätzlich prüft der Server statische Rechte sowie bei `dynamicPermission` die konkreten Ressourcen-/Kontextrechte. Der folgende Katalog ist **keine allgemeine Freigabe für alle Apps**.

Bei getrennter Enterprise-Workspace-Bereitstellung beschränkt der Core die Methodenbeschreibung und Methodenausführung zusätzlich auf den jeweiligen Zugang. Im Consumer Workspace nicht zugelassene Methoden liefern `WORKSPACE_ADMIN_REQUIRED`, unabhängig von der Administratorrolle. Die übrigen App- und Ressourcenrechte bleiben wirksam.

In the Enterprise Consumer Workspace, runtime session reads, lifecycle actions and session events are limited to the caller’s own sessions in the active organization and the originally admitted verified Workspace domain, even for an administrator. The optional `accessScope` field in runtime session results is Core-assigned, opaque authority information; apps cannot supply, change or use it to authenticate. An unbound legacy runtime is not admitted on a split Enterprise ingress. Native stream attachments and runtime recovery also retain the original Workspace admission. Provider reads omit internal endpoint and metadata fields; development fixture providers and administrative provider inventory events are excluded. Administrative native installation, image preparation and finalization jobs are not exposed through consumer job methods or job events. Terminal reconnects remain bound to the original workspace host and ingress; terminal background commands and output revalidate the current domain assignment. OAuth resource streams revalidate the original Core session, domain, app authorization and connection while streaming and stop when that authority is no longer valid. Apps must handle access denials and stream cancellation without retrying through another ingress.

Interactive worker commands, NAR workers and addon-delegated worker jobs retain their Core-assigned original Workspace access scope. Consumer job reads, cancellation and job events require the same verified domain, active organization and owner. `accessScope` in job results is opaque read-only metadata, not an input or a credential. Nested worker jobs inherit the original scope. Scoped jobs and addon host calls revalidate current access; unbound interactive jobs are not admitted after an Enterprise ingress split. Autonomous service and schedule jobs retain their own service authority.

Eine App ruft Methoden über die Funktionen aus [NEXA.md](NEXA.md) auf, zum Beispiel:

```text
SystemInfoView info = await nelvi::SystemInfo();
```

Dabei müssen die jeweilige Methode, ihr Datenmodell, die Organisation und sämtliche erforderlichen Berechtigungen tatsächlich vorhanden sein. Der Katalog enthält Methodenkennzeichen, jedoch nicht sämtliche methodenspezifischen Parameter-/Antwortschemata. Diese müssen aus den jeweiligen Schemaregistrierungen beziehungsweise der Laufzeitbeschreibung geprüft werden.

## Nested IAM groups

Group creation and update (`groups.create`, `groups.update`, `organizations.groups.create`, `organizations.groups.update`) accept `memberGroupIds` (optional array of same-scope group IDs). Omission preserves links on update; an empty array removes them. Responses expose these direct links. Membership of a child implies membership of its parents, transitively. Cycles, unknown and cross-organization groups and built-in groups as children are rejected. Only platform-root administrators can change global/root links. Global administrative ingress evaluates current effective global membership for human accounts; organization-only membership cannot grant it. Management assignment lists contain direct assignments, while session identity and authorization contain resolved groups and effective role. `assignedRole` identifies the persisted role when admin authority is resolved. Do not copy effective session groups into editable direct assignments.

## Fehlerform

Fehler werden über das Nelvi-Protokoll strukturiert zurückgemeldet, beispielsweise mit `code`, `message`, `category`, `retryable` und `details`. Clients müssen mit Berechtigungsfehlern, ungültigen Parametern und nicht verfügbaren Ressourcen rechnen; Fehlerantworten nicht als leere erfolgreiche Ergebnisse behandeln.

## App-aufrufbare Core-Methoden

Die Tabelle stammt aus `src/backend/internal/server/method_registry.go`. `dynamisch` bedeutet: zusätzliche kontext-/ressourcenbezogene Serverprüfung. Die Tabelle wird bei jeder vollständigen Dokumentationsprüfung gegen die Registry abgeglichen.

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

### Core release identity

`system.info` retains the `nelvi.system.read` permission. Its `releaseType` is the compiled source declaration (`DEV`, `Beta Preview`, `Beta`, or `Stable`); `buildMode` is the actual compiled mode (`DEV` or `MAIN`). The `implementation` field identifies the compiled release implementation profile selected by the source release series (for example `v1`). None is an entitlement or a runtime feature toggle. `version` and `installedVersion` identify the running Core binary. A Stable build must use MAIN. The `edition` field is the active installation edition (`basic` or `enterprise`), independent of build mode and service entitlement. Basic has exactly one organization (the existing root organization); `organizations.create` rejects additional organizations with `BASIC_ORGANIZATION_LIMIT`. `organizations.hierarchy` also returns `edition`. Edition changes are host administration operations, not app API mutations.

`nativeRuntime` is `false` while the host configuration has the experimental Native Runtime switched off; apps hide their Native Runtime surfaces then. It is a display hint, not an authorization.

### Developer Console (DEV builds only)

The Workspace Developer Console is opened from the command palette or with Ctrl+Shift+F12 by an authorized technical administrator in a Basic Workspace or Enterprise Admin Workspace. It provides Console, Network, Runtime & Apps, App Inspector, Events, Performance, Security, Storage, Commands and Build views. It inspects the active Workspace and logical component tree, not the browser DOM or arbitrary guest memory. Diagnostic records are bounded metadata; credentials, guest state values and request payloads are not included. Close the Console to release its subscriptions.

`developer.access` and `developer.logs.stream` are private Workspace methods, not app or NService APIs. They require `nelvi.system.read` and technical administrator authority, and are not registered in MAIN builds. An Enterprise Consumer Workspace cannot use these methods, even with an administrator identity. Do not add them to app permissions or use them for application diagnostics. Regular administrative diagnostics remain independent of DEV/MAIN. To change the compiled build mode, use the Host Manager, not an app setting.


---

<!-- SOURCE: docs/ORGANIZATIONS.md -->


# Nelvi 1.0.0 – Organisations- und Mandantenmodell

## Direkte Zuordnung

Jede menschliche oder technische Identität hat **genau eine direkte Organisationszuweisung** (Home-Organisation). Sie kann in ihrer eigenen aktiven Organisation und – bei gültiger Freigabe – in **untergeordneten** Organisationen arbeiten. Eltern-, Geschwister- und fremde Zweige sind nicht automatisch erreichbar.

Der Systemstamm hat die Kennung `org-default`. Ein Systemadministrator, dessen direkte Zuordnung dort liegt, kann grundsätzlich die untergeordneten Organisationen erreichen. Der Administratorstatus eines Benutzers mit anderer Home-Organisation erweitert dessen Mandantengrenze **nicht** nach oben.

## Aktive Organisation

Die aktuelle Organisation wird im Session-Kontext verwaltet. Die Datenbereiche von Dateien, Secrets, Entities, Jobs und Benachrichtigungen sind an den aktiven Mandanten gebunden. Zugriff auf Daten einer anderen erlaubten untergeordneten Organisation erfordert daher einen expliziten Kontextwechsel – die bloße Sichtbarkeit im Organisationsbaum ist kein globaler Datenzugriff.

## Organisationswechsel und Benutzerumzug

Die direkte Zuweisung wird bei einem Benutzerumzug ersetzt; es gibt keine reguläre parallele Mehrfachzuordnung. Die Umzugslogik schützt Organisationsadministrator-Sonderfälle und gleicht aktive Sessions an den neuen Berechtigungsbereich an. Historische Arbeitsbereich-Sitzungen aus zuvor erreichbaren Mandanten werden nicht stillschweigend in einen anderen Mandanten übertragen.

Organisationsbasierte App-Sichtbarkeit hängt zusätzlich von App-Installation, Aktivierung, Organisationszuweisungen, Zielgruppen und Launch-Berechtigungen ab.

Quellcode-Bezug (internes Monorepo): `src/backend/internal/store/organizations.go`, `src/backend/internal/server/organizations.go`, `src/backend/internal/server/organization_app_audience_test.go`.


---

<!-- SOURCE: docs/PERMISSIONS.md -->


# Nelvi 1.0.0 – Berechtigungen und Sicherheitsgrenzen

## Mehrere unabhängige Prüfungen

Für die Sichtbarkeit und Nutzung einer App sind **Paketstatus**, **Organisationsfreigabe/Zielgruppe**, **Benutzerberechtigungen** und die **Berechtigung der konkreten API-Operation** relevant. Diese Prüfungen sind nicht austauschbar. Die Installation eines Pakets ist weder seine organisationsweite Freigabe noch eine Erlaubnis, beliebige API-Aufrufe auszuführen.

- Das Manifest benennt die benötigten Permissions und optional eine `launchPermission` für Katalogsichtbarkeit/Start.
- Der Core definiert pro Methode `appCallable`, optionale statische `permissions` und gegebenenfalls `dynamicPermission`.
- Dynamische Methoden (beispielsweise `entities.*`, `files.*` und `settings.*`) prüfen Ressource und Mandantenkontext zusätzlich.
- Die Mandantengrenze bleibt auf die direkte Organisation und ihre erlaubten Nachkommen beschränkt. Ein global klingendes Management-Recht gibt keinen automatischen Zugriff auf andere Mandantenzweige.

## Service-Capabilities

`nelvi.services.invoke` ist eine deklarative Capability für Container-Services. Sie erlaubt ausschließlich Aufrufe der im eigenen `service.serviceDependencies`-Manifest freigegebenen API-Methoden über die bestehende NService-Host-Bridge. Der Core prüft zusätzlich die beidseitige API-Permission, Serviceversion, Organisationszuordnung und Laufzeitbereitschaft. Diese Capability ist keine Benutzerberechtigung und gewährt Apps oder angemeldeten Benutzern keinen zusätzlichen RPC-Zugriff.

## Paketvertrauen

NAR-Signaturen verwenden Ed25519. Die erfolgreiche kryptografische Signaturprüfung bedeutet **nicht**, dass der Aussteller von einer konkreten Nelvi-Installation als vertrauenswürdig eingestuft wird. Ein berechtigter Administrator muss Installations- und Vertrauensrichtlinien separat beachten.

## Nexa

Ein Programm erreicht nur die von Nelvi bereitgestellten Funktionen und Tags; Browser- und Node-APIs stehen nicht zur Verfügung. Diese Grenze ergänzt, aber ersetzt **nicht** die serverseitige Autorisierung.

## Diagnose und Freigabe

Das NDK validiert Paketstruktur und bestimmte Quelldaten. Die NAR-Installationsdiagnose prüft weitere Zustände, testet jedoch nicht sämtliche realen Laufzeitpfade. Vor produktivem Einsatz müssen Berechtigungen, Organisationswechsel, Startverhalten und Nebenwirkungen der App in einer Nelvi-Instanz geprüft werden.

Weitere Details stehen im [App-API-Katalog](APP-API.md), im [Organisationsmodell](ORGANIZATIONS.md) und in der [NAR-Spezifikation](NAR.md).


---

<!-- SOURCE: docs/DEVELOPMENT.md -->


# Nelvi 1.0.0 – Apps entwickeln

Das Nelvi Development Kit (NDK) wird aus dem Monorepo als eigenständige Go-CLI erstellt. Es unterstützt Windows, Linux, FreeBSD und macOS. Für die reine Paketerstellung wird weder Docker noch ein laufender Nelvi-Core benötigt.

Vor dem Erstellen oder Überarbeiten einer Desktop-App gilt der [verbindliche Desktop-UX-Standard](DESKTOP-UX.md). Die dort beschriebenen Muster sind nur anzuwenden, wenn die jeweilige Funktion benötigt wird; das UX-Labor ist kein Backend- oder Berechtigungssystem.

## NDK bauen

Voraussetzung ist Go 1.27.4 oder neuer. Vom Projektstamm aus:

```sh
GOWORK=off go test -C ndk ./...
GOWORK=off go build -C ndk -o ../ndk-local ./cmd/ndk
./ndk-local version
```

Unter Windows (PowerShell) lauten die entsprechenden Quell-Build-Befehle:

```powershell
$env:GOWORK = "off"
go test -C ndk ./...
go build -C ndk -o ../ndk-local.exe ./cmd/ndk
.\ndk-local.exe version
```

Das NDK wird aus dem Monorepo gebaut, kann danach aber ohne laufenden Core verwendet werden. Für Quell-Builds wird weiterhin der gemeinsame NAR-Code unter `src/backend/` benötigt.

## Ein App-Projekt anlegen

Mit einem installierten `ndk` im Suchpfad:

```sh
ndk create --id org.example.demo --name "Demo" demo
cd demo
ndk validate .
ndk build
```

Für neue reine Compose-Apps kann beim Anlegen `--target compose` gewählt werden.
Eine öffentliche lokale Gastansicht muss der Entwickler ausdrücklich mit
`--guest-access` freigeben; zusätzlich muss der Website-Administrator den
betreffenden veröffentlichten App-Slot freigeben. `--target both` erlaubt ein
bewusst für beide Laufzeiten entwickeltes Paket. Ohne Parameter legt das NDK
neue Workspace-Apps an. Vorhandene NAR-Pakete bleiben unverändert.

```sh
ndk create --target compose --guest-access --id org.example.webform webform
cd webform && ndk build
```

Diese Option aktiviert **keine** Core-API für anonyme Besucher und ersetzt
keinen signierten NAR-Paketaufbau oder eine echte Browser-Sicherheitsprüfung.

Das App-Projekt enthält ein `app.json`-Manifest, eine Oberfläche in Nexa (`ui/*.nxsh`) und die Nexa-Deklarationen von Nelvi (`sdk/nexa`). Zum Bauen wird der Nexa-Compiler `nexac` im `PATH` benötigt, alternativ die Umgebungsvariable `NELVI_NEXAC`. Die fertige `.napp` liegt im Projektordner `dist/` und kann anschließend in Nelvi OS durch berechtigte Administratoren installiert und freigegeben werden.

`ndk dev` überwacht Projektdateien und baut bei Änderungen erneut. Mit `--preview`
startet zusätzlich eine lokale Browser-Vorschau:

```sh
ndk dev --preview
# Browser: http://127.0.0.1:4173/
# Optional: ndk dev --preview --port 4180
```

Die Preview arbeitet offline ohne Docker und ohne laufenden Nelvi-Core. Sie führt das
übersetzte Programm mit **denselben Fenster- und Oberflächenkomponenten** wie der
Workspace aus. Dateiänderungen werden automatisch neu gebaut und per Live-Reload
übernommen; Fehler beim Übersetzen und im Programm stehen im Protokoll der Seite.

Funktionen des Core, Dateizugriff und Berechtigungen gibt es in der Vorschau nicht:
Solche Aufrufe melden einen Fehler. Das Fenstermanagement muss auf einer
Nelvi-Instanz getestet werden. Der Preview-Server bindet ausschließlich an `127.0.0.1` und gibt
keine Projektdateien außerhalb der expliziten Preview-Daten aus.
Der tatsächliche App-Start muss weiterhin auf Nelvi OS überprüft werden.

## Kompatibilität mit Nelvi 1.0.0 prüfen

`ndk compatibility --source . --target 1.0.0` ermittelt aus dem übersetzten
Programm die verwendeten Core-Funktionen und kontrolliert `appCallable` und die
deklarierten statischen Berechtigungen. Mit `--json` werden
maschinenlesbare Fehler und Warnungen ausgegeben. Dieselben Fehler werden bei
`ndk validate` und `ndk build` berücksichtigt.

```sh
ndk compatibility --source . --target 1.0.0
ndk compatibility --source dist/org.example.demo.napp --json
```

Derzeit ist **1.0.0** die einzige verfügbare Zielversionsspezifikation; weitere
Zielversionen dürfen nicht als kompatibel angenommen werden. Dynamische,
ressourcenbezogene Serverrechte sind offline nicht prüfbar und erzeugen Warnungen. Die bloße Deklaration einer
Permission gewährt **keinen** Zugriff. Ein erfolgreicher Check ist keine
Sicherheitszertifizierung und ersetzt weder Berechtigungs- noch Starttests
auf einer wirklichen Nelvi-OS-Instanz.

## Abgrenzung

NDK und Nelvi OS teilen sich die Paketdefinitionen aus der gemeinsamen Go-Codebasis. Eine signierte Datei ist nicht automatisch durch eine Nelvi-Instanz zur Installation autorisiert.

## Schnittstellenreferenzen

Beachte bei der Entwicklung die [NAR-Paket- und Manifestregeln](NAR.md), die [Anwendungen in Nexa](NEXA.md) und die [App-API](APP-API.md).

## Weitere NDK-Kommandos

Die CLI unterstützt zusätzlich `ndk inspect FILE.napp`, `ndk doctor`, `ndk keygen --private FILE [--public FILE]`, `ndk sign --key FILE [--key-id ID] ARTIFACT` und `ndk package` als Alias für `ndk build`. `ndk validate` nimmt Quellverzeichnisse und gültige NAR-Artefakte entgegen; die Paketierung bleibt eine Offline-Aufgabe. Eine Signatur ersetzt weder App-Freigaben noch den vertrauenswürdigen Herausgeber-Schlüssel.

## Betriebssysteme und Releasegrenzen

Die gemeinsame Go-CLI wird für Windows, Linux, FreeBSD und macOS jeweils für AMD64 und ARM64 gebaut. Cross-Kompilierung ist **kein** Nachweis einer erfolgreichen nativen Ausführung auf jedem Zielsystem. macOS-Releases werden nicht automatisch von Apple notarisiert. Für das tatsächliche Ausführen einer App ist weiterhin eine passende Nelvi-OS-Instanz erforderlich.

Eine Einbindung des NDK in das Monorepo ändert nicht die Installations- oder Betreiberanforderungen des [Nelvi-OS-Stacks](INSTALLATION.md).

## KI-gestützte App-Entwicklung mit dem NDK

Das NDK enthält ein eigenständiges, offline exportierbares **Nelvi-1.0.0-LLM-Kit** mit geprüften API-Spezifikationen, Nexa-Deklarationen, festen Entwicklungsregeln und validierbaren App-Beispielen:

```sh
ndk llm export
# Ergebnis: Nelvi-NDK-LLM-Kit-1.0.0.zip
```

Die ZIP kann einem KI-Entwicklungswerkzeug als Referenz bereitgestellt werden. Verbindlich bleiben die unveränderten Quell-Verträge der Nelvi-Laufzeit. Bei fehlenden Core-Anfrageschemata muss die KI die Lücke ausdrücklich kennzeichnen, statt Parameter zu erfinden. `ndk validate` und `ndk build` ersetzen keinen echten App-Starttest auf Nelvi OS.

## VS Code Extension

Die offizielle **Nelvi Developer Kit**-Erweiterung wird als `Nelvi-NDK-1.0.15.vsix`
ausgeliefert und ist über **Extensions → … → Install from VSIX…** installierbar:

```sh
code --install-extension Nelvi-NDK-1.0.15.vsix
```

Für `.nxsh`-Dateien gehört die VS-Code-Erweiterung von Nexa dazu; sie liest die Deklarationen in `sdk/nexa`.
In der Befehlspalette stehen **Nelvi: Build NAR Artifact**,
**Validate Project** und **Diagnose Project** für App- und Serviceprojekte zur
Verfügung. App-spezifische Befehle wie Kompatibilitätsanalyse und Browser-
Vorschau sind nur für App-Projekte aktiv. Voraussetzung ist eine
installierte NDK-CLI im `PATH`, alternativ die Einstellung
`nelvi.ndk.executable`. Die Erweiterung benötigt einen vertrauenswürdigen,
geöffneten Projektordner mit `app.json` oder `service.json`.

Entwickler können die Erweiterung aus dem Monorepo ohne npm-Abhängigkeiten
als VSIX paketieren:

```sh
python3 ndk/tools/sync_vscode_reference.py --check
python3 ndk/tools/build_vscode_extension.py
```

Die Editorprüfung ersetzt **nicht** die vollständige `ndk validate .`-Prüfung
und kann keine Core-Berechtigungen oder den tatsächlichen App-Start bestätigen.

### Compose: declarative Entity forms

For a signed Compose app with the required Entity capabilities, the Compose
page inspector can optionally add a declarative visitor form and a read-only
list of the visitor's own records. Select the app, enable the Entity form,
enter the pre-existing registered Entity type, add up to 12 typed fields, apply
the block, save and publish. The form uses the same authenticated visitor
slot as the app and does not grant additional permissions. The signed app
manifest and visitor IAM rights remain mandatory for all Entity operations.


Für containerbasierte Backend-Dienste siehe [NService-Entwicklung mit dem NDK](NSERVICE-DEVELOPMENT.md). Apps und Services verwenden weiterhin dieselbe NAR-v1-Basis und die vorhandenen Core-Verträge.


---

<!-- SOURCE: docs/DESKTOP-UX.md -->


# Nelvi 1.0.0 — Desktop UX Contract (binding for desktop applications)

**Status:** binding desktop authoring contract for Nelvi-managed applications. **Basis:** reviewed UX-Labor 0.1.23 source and the existing shared Nexa/Window runtime. **Scope:** desktop/workspace application UI; apply a pattern only when its function exists. This is a design and interaction contract, **not** a claim that the current Admin Center already conforms.

## Authority and boundaries

1. Reuse existing Window Chrome, Nexa components, program state and commands, dialog host, standard navigation and established macOS-style **desktop interaction patterns**. No web dashboard redesign, second shell, app-specific CSS, arbitrary HTML, DOM access or parallel navigation/dialog frameworks.
2. General behavior belongs in the shared components, their variants or existing design tokens. Do not introduce global app-ID-specific selectors or require each app to recreate a shared component.
3. Never infer back-end permissions from the UI. Installation, account and quota changes use canonical Nelvi services and server-side authorization when migrated to production. UX-Labor demo actions **must remain simulated**.
4. The rules below describe intended presentation and workflow. NDK validation cannot establish visual correctness or successful live Core behavior. Review significant changes in a running Nelvi workspace and execute functional/permission tests for real actions. Do not add visual/UI-style regression tests as mandatory build gates without separate owner approval.

## Universal desktop layout rules

| ID | Applicability | Binding rule |
| --- | --- | --- |
| UX-01 | Any managed desktop app | Existing Window Chrome, titlebar and window controls remain intact. No replacement topbar or custom browser-style frame. |
| UX-02 | When a sidebar is present | Sidebar spans top to bottom; shared status bar begins at the content column, never beneath the sidebar. On collapsed/absent sidebar, the standard full-width status bar applies. The shared split-view is the sole geometry source. |
| UX-03 | Sidebar navigation | Put navigation and optional contextual search in the sidebar. Keep parent selection, search context and standard back/forward history when showing a subpage. No duplicate search in the content toolbar for the same scope. |
| UX-04 | Content toolbar | Navigation group and page title on the left; relevant actions and small mutually exclusive view filters on the right. Do not place the same navigation destination both in the sidebar and as a redundant primary button. |
| UX-05 | Filters | Use one horizontal `stack direction="row" variant="segmented"` with `command-button presentation="segment"`; no stacked `presentation="nav"` buttons or dropdowns masquerading as segments. Maintain exactly one active selection in a single-choice filter. |
| UX-06 | Object and property groups | `list variant="grouped"` and `property-list variant="rows"` share **one** rounded outer surface with a visible subtle 1px border. Interior rows are separated subtly. Never remove the group outline, round each row or nest extra card outlines around it. |
| UX-07 | Sections and tables | One section label, outside the group, if needed. A genuine multicolumn data table may have one column-header row; no stacked section-card header + action row + table header for an object list. |
| UX-08 | Interactivity | A row is clickable only for a **row-specific** detail or domain action. Static information has no chevron, pointer affordance or fake identical inspector dialog. One section-wide editing operation uses one clearly labeled toolbar action. |
| UX-09 | Dialogs and subpages | Use a compact native dialog for a bounded edit/confirmation; put final actions in the existing `dialog-actions` footer. Use a subpage for a complex domain object with multiple coherent sections/actions, keeping parent sidebar selection and standard history. |
| UX-10 | Setup and installation | Use a non-fullscreen native wizard: Select → Validate → Components & permissions → Review/confirm. Back/Next/Cancel/Finish share the dialog footer. Do not represent demo file selection, trust or OAuth checks as real checks. |
| UX-11 | Resize and motion | Layout adapts immediately and calmly. No bouncing, large item-flight animations, hiding layout jumps with gratuitous fades or post-resize motion. Respect `prefers-reduced-motion` and platform focus/keyboard rules. |
| UX-12 | Commands | Every command registered with `nelvi::SetCommand` needs a handler for its `CommandInvoked` event. Put dialog buttons into the `actions` slot; do not mix form-submit and footer-action modes. NDK packaging is necessary but not sufficient. |
| UX-13 | Toolbar actions | Show **only operations the current view can actually perform**. Names identify the real task (e.g., “Add domain…”, “Assign quota…”, “Edit…”); do not render a generic “Add…” on read-only status/audit/usage screens. Clear previous page actions when changing views. |
| UX-14 | Shared data | Multiple management perspectives must view/edit the same underlying entities and authorizations. Avoid a second package, group, quota or permission store created only for presentation. Draft edits use Save/Discard; server decides actual authority. |

## Domain-specific application of the universal rules

These are **conditional patterns**, not reasons to add unnecessary pages to unrelated apps.

- **Packages / catalog / repositories:** Installed Apps, Bundles, Services and Add-ons are managed together under **Packages**, filtered by horizontal segments. **Catalog** is a separate page *in the same administrative app*, not a second Store app. **Repositories** manage sources. “Install from file…” belongs in the Packages or Catalog toolbar, not the sidebar. Details show relevant origin, version, permissions, dependencies and genuinely supported management operations. Installation is a wizard.
- **Access grants:** Offer *Users / Apps / Groups* perspectives over the **same authorization model**. Each selected entity opens a contextual management subpage. Distinguish direct grants from group-inherited and general access; do not let a direct toggle claim to revoke inherited rights. Saving and discarding are explicit and server-enforced.
- **Organizations:** Organization detail uses *Overview / Users / Groups* subpages, preserving its selected context, search and navigation history. Present membership data as static rows until a row-specific action really exists; keep one contextual Edit button on the overview.
- **Storage:** Storage sources, storage groups and assignments get coherent detail subpages when needed. **Quotas** (create/edit limits by user, group or organization) and **Usage** (read-only measured consumption) are separate navigation goals. No duplicate quotas for the same recipient/scope; do not conflate simulated and measured values.
- **Static settings / status:** Branding and settings can have a single “Edit…” for their grouped fields. System status, logs, usage and audit are not invented editing surfaces; only actions backed by real capabilities appear.

## Canonical Nexa sketch (not a complete app)

```text
<splitView sidebarWidth="244px" variant="desktop">
	<pane role="sidebar" variant="navigation" title="" icon="" material="" selectionTone="" sidebarLayout="">
		<searchField value={query} placeholder="Search" variant="sidebar" on:change={setQuery} />
		<section title="Management" description="" icon="" variant="sidebar">
			<button label="Packages" icon="" tone="" presentation="sidebar" active={view == "packages"} disabled={false} busy={false} on:click={showPackages} />
		</section>
	</pane>
	<pane role="content" variant="desktop" title="" icon="" material="" selectionTone="" sidebarLayout="">
		<toolbar align="between" variant="desktop">
			<button label="Back" icon="chevronLeft" tone="" presentation="icon" active={false} disabled={!canBack} busy={false} on:click={goBack} />
		</toolbar>
		<list variant="grouped">
			<for each={rows} as="row" key={row.id}>
				<listRow primary={row.name} secondary={row.detail} status="" icon={row.icon} variant="" clickable={false} />
			</for>
		</list>
	</pane>
</splitView>
```

Implement every handler and supply actual state. The rendering/split geometry and status bar remain the shared host's responsibility. The exact properties of each tag are in `sdk/nexa/nelvi-ui.nxsh`; the compiler rejects others.

## Definition of done — adoption on any app

- [ ] Identify the view's actual domain jobs and distinguish read-only, single-edit and detailed-object tasks.
- [ ] Reuse existing Nexa components, application services and server permissions; no parallel shell, modal host, CSS or data store.
- [ ] Review sidebar, search, current selection, navigation stack, toolbar and status-bar boundaries with and without a sidebar.
- [ ] Review visible grouped exterior borders, corner clipping, separators, section headers and genuine data-table headers in both themes.
- [ ] Check every clickable row performs a distinct object operation; strip fake chevrons/actions from static rows.
- [ ] Check segmented filters are horizontal and mutually exclusive; controls are keyboard/focus accessible.
- [ ] Confirm that context actions only appear on relevant pages; dialogs have correct footer action semantics and wizards have cancel/back/next/confirm.
- [ ] For real changes, test success, authorization denied, validation errors, retry, rollback, data consistency and audit where applicable.
- [ ] Run the NDK checks and review the app **in a running Nelvi workspace**. Do not claim that a package build proves live UX.

**Migration rule:** Applying this contract to an existing app is a **separate, scoped change**. Do not bulk-replace its business logic, existing services, shell or permissions. Record deviations and explicitly validate each migrated view. If a shared capability is missing, extend a shared component rather than inventing an app-only workaround.


---

<!-- SOURCE: docs/SECURITY.md -->


# Nelvi 1.0.0 – Sicherheit und Betriebsgrenzen

Dieses Dokument ist eine Betreiber-Checkliste, **keine** Zusage allgemeiner Sicherheits-, Datenschutz- oder Zertifizierungskonformität.

## Grenzen und Berechtigungen

- Der Core prüft App-Aufrufe und Berechtigungen serverseitig im Benutzer-, App- und Organisationskontext; eine installierte App erhält nicht automatisch Zugriff auf alle Daten. Details: [Berechtigungen](PERMISSIONS.md).
- Admin-Installation, Paketvalidierung, Signaturprüfung, Publisher-Vertrauen und Organisationsfreigabe sind getrennte Entscheidungen. Eine kryptografisch gültige Signatur allein ist kein Vertrauensnachweis.
- Apps laufen in der virtuellen Maschine von Nexa; sie ist keine Node.js- oder Browser-Laufzeit. Nur dokumentierte APIs einsetzen.
- Technische Administratoren in einer Kundenorganisation erhalten **keinen** systemweiten Zugriff auf Instanzeinstellungen und System-Secrets. Diese Operationen sind Plattformadministratoren mit Home-Organisation am Nelvi-Root vorbehalten.
- Benutzerbezogene Einstellungen anderer Identitäten sind nur bei tatsächlicher Berechtigung **und** innerhalb des zugewiesenen Organisationsbaums erreichbar. Gemischte Einstellungsanforderungen werden vor Änderungen auf alle notwendigen Berechtigungen geprüft.
- Die technischen Nelvi-Systemgruppen sind keine Organisationsgruppen; sie dürfen nicht über eine Organisationszuordnung delegiert werden. Alte Gruppen mit Wildcard (`*`) können darüber keine Plattformrechte vergeben.

## Betreiberpflichten vor Netzwerkfreigabe

1. Alle Entwicklungswerte aus `.env.example` bzw. Compose-Fallbacks durch eigene lange Geheimnisse ersetzen; Zugangsdaten niemals im Repository oder Client hinterlegen.
2. Externe Anbindung über geeignetes TLS, Reverse-Proxy und Netzsegmentierung absichern. Datenbank, Redis, Objekt-Store und interne Dienst-APIs dürfen nicht unnötig öffentlich erreichbar sein.
3. `NELVI_PUBLIC_ORIGIN` und `NELVI_WS_ALLOWED_ORIGINS` auf tatsächliche vertrauenswürdige Origins beschränken; Origin-Verhalten für verwendete Clients testen.
4. `NELVI_SECRETS_MASTER_KEY` bzw. die entsprechende Datei getrennt von den Datenvolumes geschützt sichern. Bei Verlust sind verschlüsselte Secrets ggf. nicht wiederherstellbar.
5. Logs und Metriken vor unzulässiger Offenlegung schützen; Zugang zu Metriken nur für berechtigte Systeme bereitstellen.
6. Rollen und Organisationshierarchie mit negativen Zugriffstests überprüfen, bevor Kundendaten eingebracht werden.
7. Updates und Sicherungen inklusive Wiederherstellung regelmäßig erproben; öffentliche Freigabe erst nach Ende-zu-Ende-Tests.

## nservice-Container und Netzwerkgrenzen

Jede `.nservice`-Containerinstanz wird vom separaten `nelvi-service-controller` verwaltet und erhält ein eigenes internes Docker-Netzwerk, das nur sie selbst und den Core enthält. Servicecontainer erhalten keine Controller-Verbindung, keine gemeinsam genutzten Service-Netzwerke, keine veröffentlichten Ports, keinen Docker-Socket und keine Host-Mounts. Der Core routet nicht zwischen seinen Netzwerkschnittstellen. Externe Netzwerkaufrufe über `network.request` sind für Services und ihre Worker gesperrt; der Core darf nicht als Internet-Proxy verwendet werden.

Der Servicecontroller besitzt über den ausgewählten Docker-Socket weitreichende Verwaltungsrechte für genau diesen Docker-Daemon. Der eingebundene `docker.sock` muss zum bewusst ausgewählten Engine gehören; der Controller darf nicht versehentlich auf einen anderen Docker-Daemon zeigen. Core und NService-Container müssen auf demselben Docker Engine laufen, da der Controller Core-Container und Service-Netzwerke innerhalb dieses Engines verwaltet. Für Produktivinstallationen wird eine dedizierte Docker-Engine empfohlen; deren Bereitstellung ist installationsabhängig und kann direkt auf einem Host, in einer VM oder in einem LXC erfolgen. Fedora und LXC sind keine Produktvoraussetzung. Der Controller erhält ausschließlich den Socket des bewusst ausgewählten Engines. `NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID` pinnt in der Produktionskonfiguration dessen erwartete Daemon-ID; ein abweichender Daemon oder Docker Engine vor Version 28 führt zu einem nicht bereiten Controller (`/readyz` = HTTP 503). Der Daemon-ID-Pin ersetzt keine reale Prüfung der Host-, Kernel- und Netzwerkgrenzen.

Der Controller muss privat bleiben, darf keinen Host-Port veröffentlichen und benötigt ein eigenes zufälliges `NELVI_SERVICE_CONTROLLER_TOKEN`. Servicecontainer erhalten davon unabhängig nur ein zufälliges, kurzlebig verwaltetes Instanz-Token für den eingeschränkten Core-Host-Call-Endpunkt. Freigegebene Runtime-Basisimages müssen Administratoren lokal bereitstellen; der Controller führt keine `docker pull`-Operationen aus.

## Docker-Zugriff des Metrics-Agent

Der optionale `nelvi-metrics-agent` erreicht Docker über den privaten Read-Proxy. Dessen Socket-Pfad wird auf dem Host des ausgewählten Docker-Daemons aufgelöst. Der Socket muss zu genau dem Engine gehören, das für diese Nelvi-Installation vorgesehen ist. Die Mount-Option `:ro` beschränkt **nicht** die Autorität eines Docker-API-Sockets zuverlässig auf lesende Operationen; der Read-Proxy bleibt deshalb eine privilegierte Komponente und muss privat bleiben. Auch ein `:ro`-Mount ist keine Docker-API-Berechtigungsprüfung.

## Backups und Geheimnisse

Das `.nelvi-backup`-Format enthält gespeicherte Daten und verschlüsselte Secrets, **nicht** den Secrets-Master-Key. Den Schlüssel separat und geschützt sichern; Backup-Verschlüsselung auf Transport- und Speicherebene und Berechtigungen organisatorisch sicherstellen. Der Verlust des Backups oder Schlüssels kann nicht allein durch eine signierte NAPP kompensiert werden.

Weitere Details: [Konfiguration](CONFIGURATION.md), [Backup und Wiederherstellung](BACKUP-RESTORE.md), [Release-Freigabe](RELEASE.md).


---

<!-- SOURCE: references/NEXA_COMPONENTS.md -->


# Nelvi NDK — Nexa components

<!-- Generated by ndk/tools/sync_api_reference.py -->

Tags that Nelvi draws for a Nexa program (`sdk/nexa/nelvi-ui.nxsh`). They are the only visual elements of an application; HTML, style sheets and DOM access are not available. A tag must name all its properties.

Lists of values are passed as text with one entry per line. `<field>` accepts `bind:value`, `<checkbox>` accepts `bind:checked`.

| Tag | Properties | Slots | Events |
| --- | --- | --- | --- |
| `<propertyList>` | `string variant` | `content` | — |
| `<page>` | `string layout`, `string chrome`, `string title`, `string description`, `string icon` | `content` | — |
| `<stack>` | `string direction`, `string gap`, `string variant` | `content` | — |
| `<section>` | `string title`, `string description`, `string icon`, `string variant` | `content` | — |
| `<toolbar>` | `string align`, `string variant` | `content` | — |
| `<text>` | `string value`, `string tone` | — | — |
| `<heading>` | `string value`, `int level` | — | — |
| `<metricCard>` | `string label`, `string value`, `string detail`, `string icon`, `float64 progress`, `string series`, `bool compact` | — | — |
| `<status>` | `string label`, `string value`, `string tone` | — | — |
| `<button>` | `string label`, `string icon`, `string tone`, `string presentation`, `bool active`, `bool disabled`, `bool busy` | — | `click()` |
| `<list>` | `string variant` | `content` | — |
| `<empty>` | `string title`, `string description`, `string icon` | — | — |
| `<record>` | `string primary`, `string icon` | `content`, `actions` | — |
| `<property>` | `string label`, `string value`, `string tone` | — | — |
| `<field>` | `string label`, `string value`, `string kind`, `string placeholder`, `bool required`, `bool disabled`, `string layout`, `int rows`, `string min`, `string max`, `string step`, `string options`, `string optionLabels`, `string help` | — | `change(string value)` |
| `<form>` | `string variant` | `content`, `actions` | — |
| `<wallpaperPicker>` | `string library`, `string selected`, `bool unsplashEnabled`, `bool disabled` | `content` | `libraryChange(string library)`, `select(string id)` |
| `<photoSearch>` | `string query`, `string placeholder`, `string searchLabel`, `bool busy`, `string emptyText` | `content` | `queryChange(string query)`, `search()` |
| `<photoCard>` | `string thumbUrl`, `string label`, `string author`, `string authorUrl`, `string sourceUrl`, `bool disabled` | — | `select()` |
| `<checkbox>` | `string label`, `bool checked`, `bool required`, `bool disabled` | — | `change(bool checked)` |
| `<tileGrid>` | `string variant`, `bool compact` | `content` | — |
| `<tile>` | `string primary`, `string secondary`, `string description`, `string badge`, `string icon`, `string imageUrl`, `bool selected`, `string variant`, `string contextKind`, `bool draggable`, `bool dropTarget`, `bool acceptsDrop` | — | `select()`, `click()`, `doubleClick()`, `dragStart()`, `dragEnd()`, `dragLeave()`, `drop()` |
| `<listRow>` | `string primary`, `string secondary`, `string status`, `string icon`, `string variant`, `bool clickable` | — | `click()`, `doubleClick()` |
| `<fileList>` | `string variant`, `string columns`, `bool selectable`, `bool empty`, `string emptyTitle`, `string emptyIcon` | `content` | — |
| `<fileRow>` | `string cells`, `string icon`, `string variant`, `string widths`, `bool selected`, `bool folder`, `bool draggable`, `bool dragging`, `bool dropTarget`, `bool acceptsDrop`, `string contextKind` | — | `select()`, `click()`, `doubleClick()`, `dragStart()`, `dragEnd()`, `dragLeave()`, `drop()` |
| `<dropZone>` | `bool acceptsDrop` | `content` | `drop()` |
| `<mediaStrip>` | `string urls`, `string captions` | — | — |
| `<tabs>` | `string items`, `string selected`, `string layout` | — | `change(string value)` |
| `<searchField>` | `string value`, `string placeholder`, `string variant` | — | `change(string value)` |
| `<filePreview>` | `string file`, `int revision`, `string name`, `string mime`, `int zoom`, `int rotation`, `string emptyTitle`, `string emptyDescription` | — | — |
| `<terminalView>` | `string output`, `int scrollback`, `bool inputEnabled`, `bool lineMode`, `string prompt`, `string completions`, `bool managed` | — | `input(string data)` |
| `<hostEvent>` | `string name` | — | `raised(string value)` |
| `<composeVisual>` | `string document`, `string fragments`, `string theme`, `string primary`, `string device`, `int selected`, `bool editable` | — | `select(int index)`, `move(int source, int target, string placement)`, `nudge(int index, string direction)`, `edit(int index, string text)`, `image(int index)` |
| `<dialog>` | `bool open`, `string title`, `string size`, `string closeLabel` | `content`, `actions` | `close()` |
| `<splitView>` | `string variant`, `string sidebarWidth` | `content` | — |
| `<pane>` | `string role`, `string variant`, `string title`, `string icon`, `string material`, `string selectionTone`, `string sidebarLayout` | `content` | — |


---

<!-- SOURCE: references/NEXA_API.md -->


# Nelvi NDK — Nexa host functions

<!-- Generated by ndk/tools/sync_api_reference.py -->

Functions and events that Nelvi gives a Nexa program. The declarations, including all structs, are in `sdk/nexa/nelvi.nxsh`; every project created with `ndk create` contains them. The Nexa language itself is documented by Nexa.

## Core functions

Each function calls one Core API method. The Core authenticates and authorizes every call; the permissions below must be declared in `app.json` and granted to the user. A call without `Try` stops the handler with an error; `nelvi::Try…` returns the error as second value.

| Function | Core method | Permissions |
| --- | --- | --- |
| `AddRepository(AddRepositoryRequest request) -> AddRepositoryResult` | `repositories.add` | `nelvi.repositories.manage` |
| `AddStorageGroupSource(AddStorageGroupSourceRequest request) -> AddStorageGroupSourceResult` | `storage.groups.source.add` | `nelvi.organizations.manage` |
| `AddonStatus() -> AddonStatusResult` | `addons.status` | `nelvi.addons.read` |
| `AppCatalog() -> AppCatalogResult` | `apps.catalog` | — |
| `ArchiveOrganization(ArchiveOrganizationRequest request) -> Organization` | `organizations.archive` | `nelvi.organizations.manage` |
| `ArtifactCapabilities() -> ArtifactCapabilitiesResult` | `nar.artifacts.capabilities` | `nelvi.bundles.read` |
| `AssignOrganizationBundle(AssignOrganizationBundleRequest request) -> OrganizationBundle` | `organizations.bundles.assign` | `nelvi.organizations.manage` |
| `BackgroundStatus() -> BackgroundStatusView` | `background.status` | `nelvi.background.read` |
| `BindLoginSubject(BindLoginSubjectRequest request) -> BindLoginSubjectResult` | `auth.oauth2.providers.manage.subject.bind` | `nelvi.settings.write` |
| `BindServiceSecret(BindServiceSecretRequest request) -> ServiceSecretBindingsView` | `nar.services.secrets.bind` | `nelvi.organizations.manage`, `nelvi.secrets.manage` |
| `CancelJob(string id) -> JobView` | `jobs.cancel` | — (plus a check of the addressed resource) |
| `CreateFolder(CreateFolderRequest request) -> FileView` | `files.folder.create` | — (plus a check of the addressed resource) |
| `CreateGroup(CreateGroupRequest request) -> Group` | `groups.create` | `nelvi.groups.manage` |
| `CreateOrganization(CreateOrganizationRequest request) -> Organization` | `organizations.create` | `nelvi.organizations.manage` |
| `CreateOrganizationGroup(CreateOrganizationGroupRequest request) -> Group` | `organizations.groups.create` | `nelvi.organizations.manage` |
| `CreateOrganizationUser(CreateOrganizationUserRequest request) -> PublicUser` | `organizations.users.create` | `nelvi.organizations.manage` |
| `CreateSecret(CreateSecretRequest request) -> PublicSecret` | `secrets.create` | `nelvi.secrets.manage` |
| `CreateServiceAccount(CreateServiceAccountRequest request) -> PublicUser` | `service-accounts.create` | `nelvi.serviceAccounts.manage` |
| `CreateStorageAssignment(CreateStorageAssignmentRequest request) -> StorageAssignment` | `storage.assignments.create` | `nelvi.organizations.manage` |
| `CreateToken(CreateTokenRequest request) -> CreateTokenResult` | `tokens.create` | `nelvi.tokens.manage` |
| `CreateUser(CreateUserRequest request) -> PublicUser` | `users.create` | `nelvi.users.manage` |
| `CurrentOrganization(string organizationId) -> WorkspaceHostView` | `organizations.me` | `nelvi.organizations.read` |
| `CurrentUser() -> PublicUser` | `auth.session` | not callable from applications |
| `DeleteDomain(DeleteDomainRequest request) -> DeleteDomainResult` | `organizations.domains.delete` | — |
| `DeleteFile(DeleteFileRequest request) -> DeleteFileResult` | `files.delete` | — (plus a check of the addressed resource) |
| `DeleteGroup(string id) -> DeleteGroupResult` | `groups.delete` | `nelvi.groups.manage` |
| `DeleteLoginProvider(string id) -> DeleteLoginProviderResult` | `auth.oauth2.providers.manage.delete` | `nelvi.settings.write` |
| `DeleteOrganization(DeleteOrganizationRequest request) -> DeleteOrganizationResult` | `organizations.delete` | `nelvi.organizations.manage` |
| `DeleteOrganizationGroup(DeleteOrganizationGroupRequest request) -> DeleteOrganizationGroupResult` | `organizations.groups.delete` | `nelvi.organizations.manage` |
| `DeleteOrganizationUser(DeleteOrganizationUserRequest request) -> DeleteOrganizationUserResult` | `organizations.users.delete` | `nelvi.organizations.manage` |
| `DeleteSecret(string id) -> DeleteSecretResult` | `secrets.delete` | `nelvi.secrets.manage` |
| `DeleteServiceAccount(string id) -> DeleteServiceAccountResult` | `service-accounts.delete` | `nelvi.serviceAccounts.manage` |
| `DeleteStorageGroup(string id) -> DeleteStorageGroupResult` | `storage.groups.delete` | `nelvi.organizations.manage` |
| `DeleteStorageSource(string id) -> DeleteStorageSourceResult` | `storage.sources.delete` | `nelvi.organizations.manage` |
| `DeleteUser(string id) -> DeleteUserResult` | `users.delete` | `nelvi.users.manage` |
| `DiagnoseInstallation(string id) -> DiagnoseInstallationResult` | `nar.installations.diagnose` | `nelvi.bundles.read` |
| `DisableInstallation(string id) -> DisableInstallationResult` | `nar.installations.disable` | `nelvi.bundles.manage` |
| `DisconnectMyConnection(DisconnectMyConnectionRequest request) -> DisconnectMyConnectionResult` | `auth.oauth2.my-disconnect` | `nelvi.settings.write` |
| `DomainAudienceOptions(string organizationId) -> DomainAudienceOptionsView` | `organizations.domains.audience.options` | — |
| `EnableInstallation(string id) -> EnableInstallationResult` | `nar.installations.enable` | `nelvi.bundles.manage` |
| `FileStatus(FileStatusRequest request) -> FileStatusView` | `files.status` | — (plus a check of the addressed resource) |
| `InspectArtifact(string fileId) -> InspectArtifactResult` | `nar.artifacts.inspect` | `nelvi.bundles.manage`, `nelvi.files.use` |
| `InspectInboxPackage(string fileName) -> InspectInboxPackageResult` | `nar.inbox.inspect` | `nelvi.bundles.manage` |
| `InspectService(string id) -> ServiceDiagnostics` | `nar.services.inspect` | `nelvi.background.read` |
| `InstallArtifact(InstallArtifactRequest request) -> InstallArtifactResult` | `nar.artifacts.install` | `nelvi.bundles.manage`, `nelvi.files.use` |
| `InstallFromRepository(InstallFromRepositoryRequest request) -> InstallFromRepositoryResult` | `repositories.install` | `nelvi.repositories.manage` |
| `Installation(string id) -> InstallationResult` | `nar.installations.get` | `nelvi.bundles.read` |
| `Job(string id) -> JobView` | `jobs.get` | — (plus a check of the addressed resource) |
| `JobStatus() -> JobStatusResult` | `jobs.status` | `nelvi.jobs.read` |
| `ListAddonAudit(int limit) -> ListAddonAuditResult` | `addons.audit.list` | `nelvi.addons.read`, `nelvi.audit.read` |
| `ListArchive(ListArchiveRequest request) -> ArchiveListView` | `files.archive.list` | — (plus a check of the addressed resource) |
| `ListComponents(bool enabledOnly) -> ListComponentsResult` | `nar.components.list` | `nelvi.bundles.read` |
| `ListDomainDelegations(string organizationId) -> ListDomainDelegationsResult` | `organizations.domains.delegations.list` | — |
| `ListDomains(string organizationId) -> WorkspaceDomainListView` | `organizations.domains.list` | — |
| `ListEventSubscriptions() -> EventSubscriptionListView` | `nar.event-subscriptions.list` | `nelvi.background.read` |
| `ListFiles(ListFilesRequest request) -> FileListView` | `files.list` | — (plus a check of the addressed resource) |
| `ListGroupableSources() -> GroupableSourceListView` | `storage.sources.groupable` | `nelvi.organizations.read` |
| `ListInboxPackages() -> InboxListView` | `nar.inbox.list` | `nelvi.bundles.manage` |
| `ListInstallations() -> ListInstallationsResult` | `nar.installations.list` | `nelvi.bundles.read` |
| `ListJobs(ListJobsRequest request) -> JobListView` | `jobs.list` | `nelvi.jobs.read` |
| `ListLoginProviders() -> OAuthProvidersView` | `auth.oauth2.providers.manage.list` | `nelvi.settings.read` |
| `ListNativeImages() -> ListNativeImagesResult` | `nar.native-images.list` | `nelvi.bundles.manage` |
| `ListNativeInstallJobs() -> JobItemsView` | `nar.native-install-jobs.list` | `nelvi.bundles.manage` |
| `ListNetworkAudit(int limit) -> ListNetworkAuditResult` | `network.audit.list` | `nelvi.network.read` |
| `ListOrganizationAssignments(string organizationId) -> OrganizationAssignmentListView` | `organizations.assignments.list` | `nelvi.organizations.manage` |
| `ListOrganizationBundles(string organizationId) -> OrganizationBundleListView` | `organizations.bundles.list` | `nelvi.organizations.read` |
| `ListOrganizationGroups(string organizationId) -> ListOrganizationGroupsResult` | `organizations.groups.list` | `nelvi.organizations.read` |
| `ListOrganizationPermissions(string organizationId) -> PermissionOptionListView` | `organizations.permissions.list` | `nelvi.organizations.read` |
| `ListOrganizationStorage(string organizationId) -> OrganizationStorageListView` | `organizations.storage.list` | `nelvi.organizations.read` |
| `ListOrganizationUsers(ListOrganizationUsersRequest request) -> PublicUserPage` | `organizations.users.list` | `nelvi.organizations.manage` |
| `ListPackageAddons() -> ListPackageAddonsResult` | `nar.addons.list` | `nelvi.addons.read` |
| `ListPrimaryStorage() -> PrimaryStorageListView` | `storage.primary.list` | `nelvi.organizations.read` |
| `ListRepositories() -> ListRepositoriesResult` | `repositories.list` | `nelvi.repositories.read` |
| `ListSchedules() -> ScheduleListView` | `nar.schedules.list` | `nelvi.background.read` |
| `ListSecretAudit(int limit) -> ListSecretAuditResult` | `secrets.audit.list` | `nelvi.secrets.read`, `nelvi.audit.read` |
| `ListSecrets(ListSecretsRequest request) -> PublicSecretPage` | `secrets.list` | `nelvi.secrets.read` |
| `ListServiceSecretBindings(string id) -> ServiceSecretBindingsView` | `nar.services.secrets.bindings` | `nelvi.organizations.read`, `nelvi.secrets.read` |
| `ListServices() -> ListServicesResult` | `nar.services.list` | `nelvi.background.read` |
| `ListShareTargets(ListShareTargetsRequest request) -> ShareTargetListView` | `files.shares.targets` | — (plus a check of the addressed resource) |
| `ListStorageAssignments() -> StorageAssignmentListView` | `storage.assignments.list` | `nelvi.organizations.read` |
| `ListStorageGroups() -> StorageGroupListView` | `storage.groups.list` | `nelvi.organizations.read` |
| `ListStorageSources() -> StorageSourceListView` | `storage.sources.list` | `nelvi.organizations.read` |
| `ListUsers(ListUsersRequest request) -> PublicUserPage` | `users.list` | `nelvi.users.manage` |
| `ListWorkers() -> WorkerListView` | `nar.workers.list` | `nelvi.background.read` |
| `MoveFile(MoveFileRequest request) -> FileView` | `files.move` | — (plus a check of the addressed resource) |
| `MoveOrganization(MoveOrganizationRequest request) -> Organization` | `organizations.move` | `nelvi.organizations.manage` |
| `MoveUserToOrganization(MoveUserToOrganizationRequest request) -> MoveUserToOrganizationResult` | `users.organization.move` | `nelvi.users.manage` |
| `MyConnections() -> OAuthConnectionListView` | `auth.oauth2.my-connections` | `nelvi.settings.read` |
| `NativeQuota(NativeQuotaRequest request) -> NativeScopedQuota` | `runtime.native.quota.get` | `nelvi.runtime.manage` |
| `NativeSessionAction(NativeSessionActionRequest request) -> NativeSessionActionResult` | `runtime.native.admin.action` | `nelvi.runtime.manage` |
| `NativeSessionDiagnostics(string sessionId) -> NativeSessionDiagnosticsResult` | `runtime.native.admin.diagnostics` | `nelvi.runtime.manage` |
| `NativeSessionRawDiagnostics(string sessionId) -> NativeSessionRawDiagnosticsResult` | `runtime.native.admin.diagnostics.raw` | `nelvi.runtime.manage`, `nelvi.platform.manage` |
| `NetworkStatus() -> NetworkStatusView` | `network.status` | `nelvi.network.read` |
| `OrganizationBranding(string organizationId) -> OrganizationBrandingView` | `organizations.branding.get` | `nelvi.organizations.read` |
| `OrganizationHierarchy(string organizationId) -> OrganizationHierarchyView` | `organizations.hierarchy` | `nelvi.organizations.read` |
| `PerformanceSnapshot() -> Snapshot` | `system.performance.snapshot` | `nelvi.system.read` |
| `ProbeSystemHealth() -> SystemHealthProbeView` | `system.health.probe` | `nelvi.system.read` |
| `RefreshRepository(string id) -> RefreshRepositoryResult` | `repositories.refresh` | `nelvi.repositories.manage` |
| `RemoveRepository(string id) -> RemoveRepositoryResult` | `repositories.remove` | `nelvi.repositories.manage` |
| `RemoveStorageGroupSource(RemoveStorageGroupSourceRequest request) -> RemoveStorageGroupSourceResult` | `storage.groups.source.remove` | `nelvi.organizations.manage` |
| `RepositoryCatalog() -> RepositoryCatalogResult` | `repositories.catalog` | `nelvi.repositories.read` |
| `RepositorySyncStatus() -> RepositorySyncStatusView` | `repositories.sync-status` | `nelvi.repositories.read` |
| `RepositoryTrustPolicy(RepositoryTrustPolicyRequest request) -> RepositoryTrustPolicyResult` | `repositories.trust-policy` | `nelvi.repositories.manage` |
| `RestartService(string id) -> Instance` | `nar.services.restart` | `nelvi.platform.manage` |
| `RestoreOrganization(RestoreOrganizationRequest request) -> Organization` | `organizations.restore` | `nelvi.organizations.manage` |
| `RetryJob(string id) -> JobView` | `jobs.retry` | `nelvi.jobs.manage` |
| `RevokeSession(string id) -> RevokeSessionResult` | `sessions.revoke` | `nelvi.sessions.manage` |
| `RevokeStorageAssignment(string id) -> RevokeStorageAssignmentResult` | `storage.assignments.revoke` | `nelvi.organizations.manage` |
| `RevokeToken(string id) -> RevokeTokenResult` | `tokens.revoke` | `nelvi.tokens.manage` |
| `RollbackInstallation(RollbackInstallationRequest request) -> RollbackInstallationResult` | `nar.installations.rollback` | `nelvi.bundles.manage` |
| `RunTest(string profile) -> RunTestResult` | `system.tests.run` | `nelvi.system.read` |
| `SaveDomain(SaveDomainRequest request) -> WorkspaceDomain` | `organizations.domains.save` | — |
| `SaveLoginProvider(SaveLoginProviderRequest request) -> SaveLoginProviderResult` | `auth.oauth2.providers.manage.save` | `nelvi.settings.write` |
| `SaveStorageGroup(SaveStorageGroupRequest request) -> StorageGroup` | `storage.groups.save` | `nelvi.organizations.manage` |
| `SaveStorageSource(SaveStorageSourceRequest request) -> StorageSource` | `storage.sources.save` | `nelvi.organizations.manage` |
| `SecretStatus() -> StatusData6` | `secrets.status` | `nelvi.secrets.read` |
| `ServiceConfig(string id) -> ServiceConfigView` | `nar.services.config.get` | `nelvi.organizations.read` |
| `ServiceLogs(ServiceLogsRequest request) -> ServiceLogsResult` | `nar.services.logs` | `nelvi.platform.manage` |
| `SetBundleAudience(SetBundleAudienceRequest request) -> OrganizationBundle` | `organizations.bundles.audience.set` | `nelvi.organizations.manage` |
| `SetDomainDelegations(SetDomainDelegationsRequest request) -> WorkspaceDomainDelegation` | `organizations.domains.delegations.set` | — |
| `FileQuota() -> QuotaSummaryView` | `files.quota` | `nelvi.files.use` |
| `SetFileShare(SetFileShareRequest request) -> FileView` | `files.shares.set` | — (plus a check of the addressed resource) |
| `SetNativeQuota(SetNativeQuotaRequest request) -> NativeScopedQuota` | `runtime.native.quota.set` | `nelvi.runtime.manage` |
| `SetOrganizationStorage(SetOrganizationStorageRequest request) -> SetOrganizationStorageResult` | `organizations.storage.set` | `nelvi.organizations.manage` |
| `SetOrganizationUserPassword(SetOrganizationUserPasswordRequest request) -> SetOrganizationUserPasswordResult` | `organizations.users.password` | `nelvi.organizations.manage` |
| `SetServiceConfig(SetServiceConfigRequest request) -> ServiceConfigValuesView` | `nar.services.config.set` | `nelvi.organizations.manage` |
| `SetUserPassword(SetUserPasswordRequest request) -> SetUserPasswordResult` | `users.password` | `nelvi.users.manage` |
| `Settings(SettingsRequest request) -> SettingsResult` | `settings.get` | — (plus a check of the addressed resource) |
| `StartService(StartServiceRequest request) -> Instance` | `nar.services.start` | `nelvi.platform.manage` |
| `StopService(string id) -> Instance` | `nar.services.stop` | `nelvi.platform.manage` |
| `StorageAssignmentOptions() -> StorageAssignmentOptionsResult` | `storage.assignments.options` | `nelvi.organizations.read` |
| `SubscribePerformance() -> SubscribePerformanceResult` | `system.performance.subscribe` | `nelvi.system.read` |
| `SystemActivity() -> SystemActivityView` | `system.activity.snapshot` | `nelvi.system.read` |
| `SystemInfo() -> SystemInfoView` | `system.info` | `nelvi.system.read` |
| `TestCatalog() -> TestCatalogView` | `system.tests.catalog` | `nelvi.system.read` |
| `TestStorageSource(string id) -> TestStorageSourceResult` | `storage.sources.test` | `nelvi.organizations.manage` |
| `TrustRepositoryKey(TrustRepositoryKeyRequest request) -> TrustRepositoryKeyResult` | `repositories.trust-key` | `nelvi.repositories.manage` |
| `UnassignOrganizationBundle(UnassignOrganizationBundleRequest request) -> UnassignOrganizationBundleResult` | `organizations.bundles.unassign` | `nelvi.organizations.manage` |
| `UnbindLoginSubject(UnbindLoginSubjectRequest request) -> UnbindLoginSubjectResult` | `auth.oauth2.providers.manage.subject.unbind` | `nelvi.settings.write` |
| `UninstallInstallation(UninstallInstallationRequest request) -> UninstallInstallationResult` | `nar.installations.uninstall` | `nelvi.bundles.manage` |
| `UnsubscribePerformance(string subscriptionId) -> UnsubscribePerformanceResult` | `system.performance.unsubscribe` | `nelvi.system.read` |
| `UntrustRepositoryKey(UntrustRepositoryKeyRequest request) -> UntrustRepositoryKeyResult` | `repositories.untrust-key` | `nelvi.repositories.manage` |
| `UpdateDomainAccess(UpdateDomainAccessRequest request) -> WorkspaceDomain` | `organizations.domains.access.update` | — |
| `UpdateGroup(UpdateGroupRequest request) -> Group` | `groups.update` | `nelvi.groups.manage` |
| `UpdateOrganization(UpdateOrganizationRequest request) -> Organization` | `organizations.update` | `nelvi.organizations.manage` |
| `UpdateOrganizationBranding(UpdateOrganizationBrandingRequest request) -> OrganizationBrandingView` | `organizations.branding.update` | `nelvi.organizations.manage` |
| `UpdateOrganizationGroup(UpdateOrganizationGroupRequest request) -> Group` | `organizations.groups.update` | `nelvi.organizations.manage` |
| `UpdateOrganizationUser(UpdateOrganizationUserRequest request) -> PublicUser` | `organizations.users.update` | `nelvi.organizations.manage` |
| `UpdateServiceAccount(UpdateServiceAccountRequest request) -> PublicUser` | `service-accounts.update` | `nelvi.serviceAccounts.manage` |
| `UpdateSettings(UpdateSettingsRequest request) -> UpdateSettingsResult` | `settings.update` | — (plus a check of the addressed resource) |
| `UpdateUser(UpdateUserRequest request) -> PublicUser` | `users.update` | `nelvi.users.manage` |
| `UpdateUserAssignment(UpdateUserAssignmentRequest request) -> UpdateUserAssignmentResult` | `organizations.users.assignment.update` | `nelvi.organizations.manage` |
| `VerifyDomain(VerifyDomainRequest request) -> WorkspaceDomain` | `organizations.domains.verify` | — |
| `ClearTerminalJobs() -> RemoveJobsResult` | `jobs.clear-terminal` | `nelvi.jobs.manage` |
| `InstallInboxPackage(InstallInboxPackageRequest request) -> InstallArtifactResult` | `nar.inbox.install` | `nelvi.bundles.manage` |
| `ListGroups(ListPageRequest request) -> GroupPage` | `groups.list` | `nelvi.groups.manage` |
| `ListOrganizations() -> OrganizationListView` | `organizations.list` | `nelvi.organizations.read` |
| `ListServiceAccounts(ListPageRequest request) -> PublicUserPage` | `service-accounts.list` | `nelvi.serviceAccounts.manage` |
| `ListSessions(ListSessionsRequest request) -> SessionPage` | `sessions.list` | `nelvi.sessions.manage` |
| `ListTokens(ListTokensRequest request) -> TokenPage` | `tokens.list` | `nelvi.tokens.manage` |
| `OrganizationPath(string id) -> OrganizationPathView` | `organizations.path` | `nelvi.organizations.read` |
| `PermissionCatalog() -> RegisteredPermission[]` | `permissions.catalog` | `nelvi.groups.manage` |
| `RemoveJob(string id) -> RemoveJobsResult` | `jobs.remove` | `nelvi.jobs.manage` |
| `UserOrganizations(string userId) -> UserOrganizationsView` | `users.organizations.list` | `nelvi.users.manage` |
| `ListComposeSites() -> ComposeSiteList` | `compose.sites.list` | `nelvi.organizations.read` |
| `GetComposeSite(string siteId) -> ComposeSite` | `compose.sites.get` | `nelvi.organizations.read` |
| `CreateComposeSite(CreateComposeSiteRequest request) -> ComposeSite` | `compose.sites.create` | `nelvi.organizations.manage` |
| `UpdateComposeSite(UpdateComposeSiteRequest request) -> ComposeSite` | `compose.sites.update` | `nelvi.organizations.manage` |
| `ArchiveComposeSite(ArchiveComposeSiteRequest request) -> ComposeSite` | `compose.sites.archive` | `nelvi.organizations.manage` |
| `UpdateComposeChrome(UpdateComposeChromeRequest request) -> ComposeSite` | `compose.sites.chrome.update` | `nelvi.organizations.manage` |
| `UpdateComposeSiteTemplates(UpdateComposeSiteTemplatesRequest request) -> ComposeSite` | `compose.sites.templates.update` | `nelvi.organizations.manage` |
| `UpdateComposeTheme(UpdateComposeThemeRequest request) -> ComposeSite` | `compose.sites.theme.update` | `nelvi.organizations.manage` |
| `UpdateComposeMedia(UpdateComposeMediaRequest request) -> ComposeSite` | `compose.sites.media.update` | `nelvi.organizations.manage` |
| `AssignComposeProject(AssignComposeProjectRequest request) -> ComposeSite` | `compose.sites.project.assign` | `nelvi.organizations.manage` |
| `ResolveComposeTemplates(string siteId) -> ComposeTemplates` | `compose.sites.templates.resolve` | `nelvi.organizations.read` |
| `ListComposeTemplateLibraries() -> ComposeTemplateLibraryList` | `compose.templates.libraries.list` | `nelvi.organizations.read` |
| `CreateComposeTemplateProject(string name) -> ComposeTemplateLibrary` | `compose.templates.projects.create` | `nelvi.organizations.manage` |
| `UpdateComposeTemplateLibrary(UpdateComposeTemplateLibraryRequest request) -> ComposeTemplateLibrary` | `compose.templates.libraries.update` | `nelvi.organizations.manage` |
| `ListComposeTemplateRevisions(ComposeTemplateScopeRequest request) -> ComposeTemplateRevisionList` | `compose.templates.revisions.list` | `nelvi.organizations.read` |
| `RestoreComposeTemplates(RestoreComposeTemplatesRequest request) -> string` | `compose.templates.revisions.restore` | `nelvi.organizations.manage` |
| `ListComposePages(string siteId) -> ComposePageList` | `compose.pages.list` | `nelvi.organizations.read` |
| `GetComposePage(ComposePageRequest request) -> ComposePage` | `compose.pages.get` | `nelvi.organizations.read` |
| `CreateComposePage(CreateComposePageRequest request) -> ComposePage` | `compose.pages.create` | `nelvi.organizations.manage` |
| `UpdateComposePage(UpdateComposePageRequest request) -> ComposePage` | `compose.pages.update` | `nelvi.organizations.manage` |
| `ArchiveComposePage(ArchiveComposePageRequest request) -> ComposePage` | `compose.pages.archive` | `nelvi.organizations.manage` |
| `UpdateComposeSeo(UpdateComposeSeoRequest request) -> ComposePage` | `compose.pages.seo.update` | `nelvi.organizations.manage` |
| `ListComposePageRevisions(ComposePageRequest request) -> ComposePageRevisionList` | `compose.pages.revisions` | `nelvi.organizations.read` |
| `ListComposeSubmissions(ListComposeSubmissionsRequest request) -> ComposeSubmissionList` | `compose.submissions.list` | `nelvi.organizations.manage` |
| `DeleteComposeSubmission(DeleteComposeSubmissionRequest request) -> ComposeDeleteResult` | `compose.submissions.delete` | `nelvi.organizations.manage` |
| `ListComposePublications(string siteId) -> ComposePublicationList` | `compose.publications.list` | `nelvi.organizations.manage` |
| `PublishComposeSite(PublishComposeSiteRequest request) -> ComposePublication` | `compose.publications.publish` | `nelvi.organizations.manage` |
| `UnpublishComposeSite(UnpublishComposeSiteRequest request) -> ComposeUnpublishResult` | `compose.publications.unpublish` | `nelvi.organizations.manage` |
| `RestoreComposePublication(RestoreComposePublicationRequest request) -> ComposePublication` | `compose.publications.restore` | `nelvi.organizations.manage` |
| `ListComposeDomains(string siteId) -> ComposeDomainList` | `compose.domains.list` | `nelvi.organizations.manage` |
| `BindComposeDomain(ComposeDomainRequest request) -> ComposeDomain` | `compose.domains.bind` | `nelvi.organizations.manage` |
| `RemoveComposeDomain(ComposeDomainRequest request) -> ComposeRemoveResult` | `compose.domains.remove` | `nelvi.organizations.manage` |
| `ListComposeAvailableDomains() -> ComposeAvailableDomainList` | `organizations.domains.available-for-compose` | — |
| `GetEntity(GetEntityRequest request) -> EntityRecord` | `entities.get` | — (plus a check of the addressed resource) |
| `QueryEntities(QueryEntitiesRequest request) -> EntityPage` | `entities.query` | — (plus a check of the addressed resource) |
| `CreateEntity(CreateEntityRequest request) -> EntityRecord` | `entities.create` | — (plus a check of the addressed resource) |
| `UpdateEntity(UpdateEntityRequest request) -> EntityRecord` | `entities.update` | — (plus a check of the addressed resource) |
| `DeleteEntity(DeleteEntityRequest request) -> DeleteEntityResult` | `entities.delete` | — (plus a check of the addressed resource) |
| `UnsplashStatus() -> UnsplashStatusView` | `wallpapers.unsplash.status` | `nelvi.settings.read` |
| `SearchUnsplash(SearchUnsplashRequest request) -> UnsplashSearchView` | `wallpapers.unsplash.search` | `nelvi.settings.read` |
| `SelectUnsplash(string photoId) -> UpdateSettingsResult` | `wallpapers.unsplash.select` | `nelvi.settings.write` |
| `StatFile(string id) -> FileView` | `files.stat` | — (plus a check of the addressed resource) |

## Window and Shell functions

These functions act on the window of the program and need no Core permission unless the file functions are used (`nelvi.files.use`).

- `Notify(string message, string tone) -> void`
- `SetWindowTitle(string title) -> void`
- `OpenWindow(string windowType, string parameters) -> string`
- `OpenSystemSurface(string serviceId, string surfaceId, string serviceInstanceId) -> string`
- `CloseWindow() -> bool`
- `Translate(string key, string parameters) -> string`
- `Locale() -> string`
- `SetCommand(string id, string label, string description, string icon, string category, string shortcut, bool contextMenu) -> void`
- `PreviewAppearance(string field, string value) -> void`
- `PickFiles(string options) -> string`
- `PickFile(string accept, string title) -> FileView`
- `LaunchFile() -> FileView`
- `LaunchParameter(string name) -> string`
- `FormatDateTime(string value) -> string`
- `FormatNumber(float64 value, int maxDigits) -> string`
- `FormatBytes(int bytes) -> string`
- `OpenFile(string file, string parameters) -> string`
- `SetCommandState(string id, bool visible, bool enabled, bool checked, bool busy) -> void`
- `SetCommandKind(string id, string kind, string keywords) -> void`
- `UploadFile(string accept, string scope, string path, bool uniquePath, string sourceID) -> string`
- `SetCommandContext(string id, string kinds, bool palette) -> void`
- `SetChrome(string mode, string sidebarWidth, bool hasSidebar) -> void`
- `SetStatus(string text, string tone) -> void`
- `SetUnsaved(bool unsaved) -> void`

## Events

Receive an event with the tag `<hostEvent name="Name" on:raised={handler} />`, using the name without `nelvi::`.

- `nelvi::CommandInvoked(string)`
- `nelvi::AddonAuditCreated()`
- `nelvi::AuditCommandCreated()`
- `nelvi::ClusterNodeUpdated()`
- `nelvi::FileCreated()`
- `nelvi::FileDeleted()`
- `nelvi::FileUpdated()`
- `nelvi::IdentityUpdated()`
- `nelvi::JobUpdated()`
- `nelvi::LocaleChanged()`
- `nelvi::NarArtifactInstalled()`
- `nelvi::NarArtifactState()`
- `nelvi::NarArtifactUninstalled()`
- `nelvi::NarBundleInstalled()`
- `nelvi::NarBundleState()`
- `nelvi::NarBundleUninstalled()`
- `nelvi::NetworkAuditCreated()`
- `nelvi::PerformanceUpdated()`
- `nelvi::ReplayGap()`
- `nelvi::RepositoriesUpdated()`
- `nelvi::RuntimeProviderRemoved()`
- `nelvi::RuntimeProviderUpdated()`
- `nelvi::RuntimeSessionUpdated()`
