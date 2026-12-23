[English](NAR.md) · **Deutsch** · [简体中文](NAR.zh-CN.md)

# Nelvi 1.0.0 – NAR-Paketformat und Quellmanifest

## Zwei Ebenen

**`app.json` ist nur das NDK-Quellmanifest** (`schema: "nelvi.app-source/v1"`). Es wird nicht als JSON an Nelvi OS ausgeliefert. `ndk build` wandelt den Projektordner in ein **einzelnes kanonisch codiertes CBOR-Artefakt** um. Die Ressourcen liegen eingebettet im Dokument und werden über Ressourcen-IDs referenziert, nicht über Dateipfade.

## Unterstützte NAR-Formate

<!-- BEGIN GENERATED:NAR-FORMATS -->
| Dateiendung | NAR-Format |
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

### Native-Linux-APK-Pakete (Runtime v2, DEV)

`nativeInstall` ist eine Deklaration auf oberster Ebene in `app.json` und in den
kanonisch signierten NAR-App-Daten. `type: "native-linux"`, reine
Workspace-Startberechtigungen, ein einzelnes Startfenster und die vorhandenen
`native`-Anforderungen für Ressourcen, Netzwerk und Persistenz beibehalten.
`native.image`, `native.imageId` und `nativeBuild` weglassen. Beispielausschnitt
(veranschaulichende Firefox-Anforderung, kein tatsächlich freigegebenes
Herausgeber-Artefakt und keine getestete Paketauflösung):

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

Repository-Werte sind logische Bezeichner, keine URLs oder Vertrauensanker.
Paketwerte sind einfache Namen, keine Shell-Fragmente, Flags oder
Abhängigkeitsausdrücke. Der Launcher ist ein argv-Array, das mit einem
`/usr/bin/<programm>` im Gastsystem beginnt; er ist weder ein Host-Pfad noch ein
Shell-Befehl. Beliebige OCI-, Mount-, Geräte-, Capability- oder Hook-Felder
werden nicht akzeptiert. Unbekannte Felder führen zu einem Validierungsfehler.
Grenzen: höchstens 16 Repositorys, 64 Paketnamen, 32 argv-Elemente und
4096 Byte je Argument. Die vorhandene NAR-Ed25519-Signatur umfasst die
Deklaration. `ndk validate`, `build`, `inspect`, `sign` und `verify` verwenden
den gemeinsamen Go-Vertrag. Eine kryptografische Prüfung ist keine Freigabe des
Herausgebers und keine Freigabe des APK-Repositorys.

Der kanonische vertrauenswürdige Resolver muss die freigegebenen
Repository-Schlüssel, exakte signierte Index-Snapshots, die vollständige
Abhängigkeitsauflösung, Architektur, Paket-Digests, Runtime-Basis und
Artefaktidentität noch an die P4-Revision binden. Solange dieser Resolver und
die Installationsanbindung fehlen, wird die Installation von v2-Paketen über
Core/Store bewusst abgewiesen; ein Rückgriff auf v1-Docker-Images ist nicht
erlaubt. Bestehende v1-Pakete behalten bis zur geplanten Umstellung ihren
ursprünglichen Vertrag. Dieses Beispiel behauptet keine echte Firefox-
Kompatibilität oder -Verfügbarkeit.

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

`registration` ist eine optionale, nicht geheime, vom Herausgeber deklarierte
Provider-Registrierungsbeschreibung nach RFC 7591. Für OIDC kann sie zusätzlich
`issuer` und `jwksUri` enthalten. Alternativ kann ein OIDC-Provider statt
`registrationEndpoint` `discoverRegistration: true` und einen festgelegten
`issuer` deklarieren; Nelvi liest dann nur die verifizierten Discovery-Metadaten
des Issuers, prüft die Übereinstimmung mit den festgelegten Endpunkten und
verlangt, dass der RFC-7591-Registrierungsendpunkt zum Origin der Autorisierung
passt. Bietet der Provider keinen RFC-7591-Endpunkt an, meldet Nelvi
`registration_unsupported` und rät keine Client-ID. Dies ersetzt keine
providerspezifische Freigabe oder Freigabe einer gehosteten App.

Unterstützt der Provider öffentliche dynamische Registrierung, validiert Nelvi
das NAR, legt den Provider über seinen **vorhandenen verschlüsselten
Provider-Speicher** an, bezieht die vom Provider ausgestellten
OAuth-Client-Zugangsdaten und bindet den Callback an den aktuellen
Workspace-Host. Weder der Administrator noch der Benutzer gibt IDs ein. Eine
erneute Installation ist idempotent; neue Scopes oder geänderte Endpunkte
erfordern eine erneute Installationsfreigabe. Die App deklariert
`nelvi.oauth2.connect` und optional `nelvi.oauth2.request`, aber keines davon
darf eine `launchPermission` sein. Die Freigabe eines installierten NAR gewährt
diese OAuth-Operationen nur dieser App für berechtigte Benutzer, nicht global.
Der Benutzer stimmt beim Anmelden beim externen Provider zu. Provider ohne
zulässige automatische Registrierung kann Nelvi nicht allein einsatzbereit
machen; der Core meldet dann die Abhängigkeit, statt einen Erfolg vorzutäuschen.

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

Die zentrale administrative Verwaltung von NService befindet sich im bestehenden [Admin Center](NSERVICE-ADMINISTRATION.de.md). Die Hintergrundverwaltung zeigt nur Aktivitäten und Betriebszustände; sie ist keine zweite Service-Steuerungsoberfläche.

Für die Erstellung eigener `.nservice`-Quellprojekte, die NDK-Projektvorlagen und die bereitgestellten Sprach-SDKs siehe [NService-Entwicklung mit dem NDK](NSERVICE-DEVELOPMENT.de.md). Das NDK verwendet für den Service-Runtime-Teil direkt den kanonischen `nar.ServiceSpec`; nur die Zuordnung lokaler Quelldateien zu NAR-Ressourcen ist build-spezifische Projektmetadaten.

Container-Services können mit der im NAR-Dokument auf oberster Ebene deklarierten Berechtigung `nelvi.files.use` außerdem den vorhandenen virtuellen Nelvi File Service verwenden. Diese Berechtigung ist für Container-Services mit Organisations-Scope vorgesehen. Sie steht im top-level Feld `permissions` des NAR-Dokuments, nicht innerhalb des `service`-Objekts. Dafür wird kein eigener Service-Dateispeicher angelegt: Service-Dateien liegen im bestehenden `bundle`-Scope des zugehörigen NAR-Bundles und unterliegen dessen vorhandener Organisations- und Bundle-Speicherquote. Service und Apps desselben Bundles verwenden damit denselben Bundle-Dateibereich. Die gespeicherten Pfade bleiben je Organisation getrennt; die bestehende Bundle-Quotenberechnung wird unverändert weiterverwendet. Pfade werden relativ zur Bundle-Wurzel angegeben. Unterstützte Host-Calls sind `files.roots`, `files.list`, `files.stat`, `files.folder.create`, `files.upload.create`, `files.download.create`, `files.move`, `files.delete`, `files.versions.list` und `files.versions.restore`. ACL-Freigaben und andere Bundle-Dateibereiche werden nicht über die Service-Bridge freigegeben.

Binärdaten laufen nicht durch den JSON-Host-Call: `files.upload.create` und `files.download.create` geben die bereits vom Core ausgestellten, kurzlebigen Nelvi-Transfer-Tickets zurück. Der Service überträgt die Bytes anschließend über `NELVI_FILE_SERVICE_URL` direkt an den vorhandenen File-Service-Datenpfad (`/_nelvi/internal/files/upload` beziehungsweise `/_nelvi/internal/files/download`) und verwendet den Header `Authorization: NelviFile <token>`. Der öffentliche Browser-Datenpfad bleibt getrennt; Diensttickets werden nur am internen Pfad angenommen. Bei delegierten Benutzerzugriffen prüft der File Service zusätzlich die ursprüngliche Workspace-Sitzung und deren aktuelle Zugangsberechtigung. Der File Service prüft das Ticket und nutzt dieselben Metadaten-, Blob-, Quoten- und Versionsspeicher wie Workspace und Apps. Der Service kombiniert die zurückgegebene relative URL mit `NELVI_FILE_SERVICE_URL` und sendet den Ticket-Header; die Bytes werden nicht base64-kodiert durch die Host-Bridge geschoben. Transfer-Tokens dürfen nicht protokolliert oder dauerhaft gespeichert werden. Ohne `nelvi.files.use` wird weder der File-Service-Endpunkt an den Container übergeben noch der File Service in dessen isoliertes Netzwerk aufgenommen.

App-Service-RPC ist bereits implementiert: Eine App deklariert in `app.serviceDependencies` den Service und die erlaubten API-Methoden. Der Core prüft die aktive Organisationszuordnung, die exakte Serviceversion, die beidseitig deklarierten Berechtigungen und die Benutzerberechtigung bei jedem Aufruf. Öffentliche Compose-Gast-Apps dürfen keine NService-Container aufrufen.

Container-Services können dieselbe `ServiceDependency`-Deklaration unter `service.serviceDependencies` verwenden. Damit wird kein zweites RPC-Protokoll eingeführt: Der aufrufende Service nutzt den bestehenden internen Host-Call `services.invoke`, und der Core verwendet denselben `nelvi.service/1`-Invoke-Vertrag wie bei App-Service-RPC. Der aufrufende Service muss zusätzlich `nelvi.services.invoke` in `permissions` deklarieren. Jede Abhängigkeit nennt `serviceId`, optional eine exakte `version` und die erlaubten `methods`. Für jede Methode müssen aufrufender und aufgerufener Service die von `apiMethods` geforderte Permission deklarieren. Der Core prüft bei jedem Aufruf den aktiven Organisationskontext, die installierte Zielversion, die laufende Zielinstanz und die Scope-Zuordnung. Der Zielservice muss bereits durch die bestehende Service-Runtime gestartet und gesund sein; ein Aufruf startet keine Container selbst. Selbst- und zyklische Abhängigkeitspfade werden abgewiesen. Die Call-Context-Metadaten enthalten aufrufende Service- und Instanz-ID sowie Organisations-/Benutzerkontext, aber niemals das Host-Call-Token. `nelvi.services.invoke` ist eine Service-Capability und ersetzt keine Benutzerberechtigung für App-Service-RPC.

**Berechtigung von Workspace-Aufrufen.** Vom Core ausgelöste interaktive Aufrufe tragen im internen Header `X-Nelvi-Service-Invocation` einen undurchsichtigen, kurzlebigen Zugangsnachweis. Die generierten SDKs für Go, Node.js, Python und PHP verwenden ihn automatisch für Host-Calls innerhalb des Handlers (Go-Handler müssen den bereitgestellten Kontext weitergeben). Der Nachweis ist an die Generation der Ziel-Serviceinstanz gebunden und wird widerrufen, wenn der Aufruf endet. Der Core prüft erneut die ursprüngliche Workspace-Sitzung, die Organisation, die Domain- oder Administratorzulassung, den App-Zugriff und die Kette der API-Berechtigungen. Verschachtelte Service-Aufrufe erben dieselbe Berechtigung und erweitern sie; delegierte Worker-Jobs speichern die Berechtigungskette, ohne den Nachweis zu speichern. Vom Handler erzeugte, dem Service gehörende Transfer-Tickets behalten die ursprüngliche Workspace-Sitzung und Berechtigungskette. Autonome Lifecycle-Arbeit außerhalb eines Aufrufs verwendet weiterhin den unabhängigen Instanznachweis. Eigene SDKs müssen den Aufrufnachweis als Bearer-Token am vorhandenen Host-Call-Endpunkt weitergeben, ihn nie in Ergebnisse kopieren oder protokollieren und bei einem abgewiesenen delegierten Aufruf nicht auf den Instanznachweis ausweichen. Dadurch werden unabhängige Organisationsdienste nicht zu benutzerbezogen abgeschottetem Code.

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

Ressourcengrenzen von Containern setzt Docker beim Anlegen des Servicecontainers
durch. `memoryMb` ist auf 4096 MiB begrenzt; `cpuMillis` akzeptiert 100–8000
Millicores; `pidsLimit` akzeptiert 16–4096 Prozesse bzw. Threads. Weggelassene
Werte verwenden die Plattformvorgaben 128 MiB, 1000 Millicores (eine CPU) und
64 PIDs. Diese Felder gibt es nur für `execution: "container"`; sie gewähren
keine zusätzlichen Host- oder Netzwerkfähigkeiten.

Die Laufzeitkennung wählt einen registrierten, netzwerkbeschränkten Image-Builder bzw. Runtime-Adapter aus. Ein Paket kann keine beliebigen Host-Pfade, keine andere Netzwerkrichtlinie und keinen anderen Docker-Daemon anfordern.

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

#### Grafische Bootstrap-Pakete der Native Runtime v2 (DEV 26.12.0.26120122)

Die Paketwurzeln der Anwendung deklarieren, nicht den grafischen Bootstrap der
Runtime. Der kanonische Alpine-3.22-Manager fügt seine festen Wurzeln `bash`,
`busybox`, `busybox-binsh`, `dbus`, `sway` und `wayvnc` dem Offline-Solver
hinzu. Die signierte Wurzelliste der App bleibt unverändert, und die
vollständig aufgelöste Paketmenge wird weiterhin gegen die signierten Indizes
und das installierte Inventar geprüft. Für grafische v2-Apps `main` und
`community` als logische Repository-IDs deklarieren; Repository-URLs,
Schlüssel und Autorisierung bleiben Sache des Deployments. Der Manager fügt nie
ein nicht deklariertes Repository hinzu und überspringt nie die
Signaturprüfung. Fehlende ausführbare Dateien oder Interpreter der Runtime oder
des Launchers blockieren die unveränderliche Veröffentlichung.
