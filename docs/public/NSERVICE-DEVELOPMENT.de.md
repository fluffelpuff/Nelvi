[English](NSERVICE-DEVELOPMENT.md) · **Deutsch** · [简体中文](NSERVICE-DEVELOPMENT.zh-CN.md)

# NService-Entwicklung mit dem NDK — Nelvi 1.0.0

Diese Anleitung beschreibt den aktuellen Quellprojekt- und Buildprozess für containerbasierte `.nservice`-Dienste. Das NDK erzeugt aus einem Service-Quellprojekt ein kanonisches NAR-v1-Serviceartefakt. Laufzeit, Berechtigungen, Installation, Image-Build und Container-Lifecycle bleiben beim vorhandenen Nelvi Core und Service Controller.

## Projekt erzeugen

Das NDK unterstützt Service-Projektvorlagen für die vorhandenen Quellruntimes Go, Node.js, Python und PHP:

```sh
ndk create --type service --runtime go --id org.example.mail --name "Mail Service" ./mail-service
```

Weitere verfügbare Quellvorlagen sind `node`, `python` und `php`. Die vorhandene Runtime `binary` bleibt für manuell bereitgestellte ausführbare Dateien verfügbar; sie hat keine Quellcodevorlage, weil das NDK kein plattformübergreifend ausführbares Programm für den Entwickler erzeugen kann.

## Projektstruktur

Ein erzeugtes Projekt enthält:

- `service.json` – Quellprojekt-Metadaten und den kanonischen `nar.ServiceSpec`-Vertrag
- den Runtime-Einstiegspunkt
- die lokale NService-SDK-Implementierung für die gewählte Sprache
- bei Go zusätzlich `go.mod`
- `.gitignore` und eine kurze Projektanleitung

Die `files`-Liste in `service.json` verbindet lokale Quelldateien mit den vorhandenen `nar.ServiceContainerFile`-Feldern `resource`, `path` und `executable`. Der Builder liest diese Quelldateien als NAR-Ressourcen ein und setzt die resultierenden Ressourcenreferenzen in `service.container.files`. Runtime- und API-Felder werden direkt in `nar.ServiceSpec` dekodiert; es gibt kein zweites Service-Runtime-Modell.

## Bauen und prüfen

```sh
cd mail-service
ndk doctor
ndk validate .
ndk build
ndk inspect dist/org.example.mail.nservice
ndk verify dist/org.example.mail.nservice --public-key publisher.pub
ndk dependencies --source . --artifacts ./service-artifacts
ndk dev --check --artifacts ./service-artifacts
```

Das Artefakt wird standardmäßig unter `dist/<service-id>.nservice` erstellt. `ndk build` und `ndk package` sind gleichwertig. `ndk dev` baut das Serviceartefakt beim Ändern der Projektdateien erneut. Mit `--check` führt das NDK zusätzlich die lokale Sprachprüfung aus (Go: `go test ./...`, Node.js: `node --check`, Python: AST-Syntaxprüfung, PHP: `php -l`). `--artifacts DIR` löst deklarierte Service-Abhängigkeiten vor jedem Build gegen lokale `.nservice`-Artefakte auf. Das startet keinen Service außerhalb der Nelvi Runtime. Die App-Browser-Vorschau ist für Services nicht vorgesehen.

Der Builder verwendet dieselbe NAR-v1-Validierung wie Nelvi Core. Er prüft unter anderem die Ressourcenreferenzen, Runtime, Entry-Datei, Containerpfade, Healthcheck, API-Methoden, Berechtigungen, Konfiguration, Secrets, Worker und Service-Abhängigkeiten. Quelldateien, die über Symlinks aus dem Projektverzeichnis herausführen, werden abgewiesen.

## SDK und Core-Integration

Die Vorlagen kapseln den bestehenden authentifizierten Host-Call-Vertrag `nelvi.service/1`. Sie verwenden die vom vorhandenen Service Controller gesetzten Umgebungsvariablen:

- `NELVI_CORE_URL`
- `NELVI_SERVICE_TOKEN`
- `NELVI_SERVICE_API_PORT`
- `NELVI_FILE_SERVICE_URL` – only when `nelvi.files.use` is declared

Der SDK-Client ruft die vorhandene Core-Host-Bridge auf. Er implementiert keinen eigenen RPC-Transport, Store, Secrets-Speicher oder Dateidienst. Die Methoden für Konfiguration, Secrets, Service-Aufrufe, Events und Notifications delegieren an die bereits vorhandenen Host-Calls. Dateizugriffe und Dateiübertragungen verwenden die vorhandenen `files.*`-Host-Calls, die bestehende File-Service-Datenebene und deren kurzlebige Transfer-Tickets.

Für Dateioperationen muss der Service `nelvi.files.use` ausdrücklich in seiner obersten `permissions`-Liste deklarieren. Nur dann injiziert der bestehende Service Controller `NELVI_FILE_SERVICE_URL`. Ohne diese Capability bleiben Dateiübertragungen nicht verfügbar. Die SDKs stellen dafür `fileRoots`/`FileRoots`, `listFiles`/`ListFiles`, `statFile`/`StatFile`, `createFileFolder`/`CreateFileFolder`, `moveFile`/`MoveFile`, `deleteFile`/`DeleteFile`, `listFileVersions`/`ListFileVersions`, `restoreFileVersion`/`RestoreFileVersion`, `uploadFile`/`UploadFile` und `downloadFile`/`DownloadFile` bereit (jeweils sprachübliche Schreibweise). Go, Node.js und Python streamen Dateiübertragungen; PHP nimmt den Uploadinhalt als String und den Download als Stream-Ressource entgegen.

Die Vorlagen stellen einen privaten `POST /v1/invoke`-Endpunkt nach `nelvi.service/1` bereit. Er ist ausschließlich für die vom Core vermittelten Service-API-Aufrufe gedacht. Der Service-API-Port wird nicht auf dem Host oder im öffentlichen Netzwerk veröffentlicht. Die Berechtigung für jede Methode muss in `service.apiMethods` deklariert und zusätzlich in der obersten `permissions`-Liste des Serviceartefakts enthalten sein.

Die bereitgestellte Beispielmethode `ping` demonstriert einen Service-Aufruf und einen Host-Call über `data.set`. Sie ist eine Vorlage, keine zusätzliche Core-Funktion.

## Konfiguration, Secrets und Abhängigkeiten

Deklariere Konfigurationsfelder unter `service.configuration`, Secret-Aliase unter `service.secrets` und Service-Abhängigkeiten unter `service.serviceDependencies`. Verwende dafür die bestehenden NAR-Felder und Regeln. Tatsächliche Secret-Werte gehören weder in `service.json` noch in den Quellcode oder das signierte Artefakt. Ein Administrator bindet Organisations-Secrets später über die zentrale Nelvi-Verwaltung an die deklarierten Aliase.

Für Service-zu-Service-Aufrufe ist die vorhandene Capability `nelvi.services.invoke` erforderlich. Der Core prüft die deklarierte Abhängigkeit, Zielversion, API-Methode, Organisationszuordnung und Berechtigungen bei jedem Aufruf.

## Signaturen und Abhängigkeiten

`ndk sign` signiert ein gebautes NAR-Artefakt mit Ed25519. `ndk verify` prüft die kryptografische Signatur und kann optional mit `--public-key` und `--key-id` an einen erwarteten Herausgeberschlüssel gebunden werden. `ndk validate --require-signature` weist unsignierte Artefakte zurück. Eine gültige Signatur allein bedeutet keine Publisher-Vertrauensstellung; diese wird weiterhin separat durch die Nelvi-Core-Installationsrichtlinie entschieden.

`ndk dependencies --source DIR --artifacts DIR` löst die in `nar.ServiceDependency` deklarierten Abhängigkeiten gegen lokale `.nservice`-Artefakte auf. Versionsangaben werden exakt abgeglichen. API-Methoden und die beidseitig erforderlichen Berechtigungen werden durch den kanonischen NAR-Bundle-Validator geprüft; das NDK führt keine eigene Kopie dieser Regeln.

## Laufzeit und Installation

Das NDK erzeugt das `.nservice`-Artefakt. Der vorhandene Nelvi Service Controller übernimmt weiterhin den Runtime-spezifischen Image-Build, Containerstart, Healthcheck und Lifecycle. Ein erfolgreiches NDK-Build ist keine Aussage darüber, dass ein Service bereits installiert, konfiguriert oder in einer echten Nelvi-Installation live getestet wurde.
