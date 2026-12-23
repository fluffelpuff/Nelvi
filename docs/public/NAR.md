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
