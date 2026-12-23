[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Nelvi NDK — Nelvi Developer Kit

Eigenständige, plattformübergreifende CLI für die Entwicklung von NAR-v1-Apps und Container-Services. Das NDK wird im Nelvi-Monorepo gepflegt und unabhängig von **Nelvi OS 1.0.0** verteilt. Die NDK-CLI hat ihre eigene, unabhängige Werkzeugversion `1.0.15`.

## Aufbau im Repository

`ndk/` ist ein eigenes Go-Modul (`nelvi/ndk`) im Nelvi-Monorepo.
Es importiert über eine lokale Modulersetzung zur Build-Zeit *denselben*
NAR-v1-Codec und denselben `narsource`-Validator wie das Go-Backend. Es enthält
**keinen** laufenden Nelvi Core, kein Docker, kein PostgreSQL und kein Redis und
benötigt sie auch nicht. Zum Bauen einer App wird der Nexa-Compiler `nexac` im
`PATH` oder in `NELVI_NEXAC` benötigt, in der Version aus `nexa-release.json`.
Builds aus dem Quellcode benötigen das benachbarte Verzeichnis `src/backend/`;
Release-Binaries nicht.

## Aktuelle Sprachreferenzen

- [`NEXA_COMPONENTS.de.md`](NEXA_COMPONENTS.de.md) listet alle Tags mit ihren Eigenschaften, Slots und Ereignissen.
- [`NEXA_API.de.md`](NEXA_API.de.md) listet alle Host-Funktionen mit ihrer Core-Methode und ihren Berechtigungen sowie alle Ereignisse.

Beide werden zusammen mit dem Offline-Kompatibilitätsvertrag aus `src/sdk/nexa` und der Core-Methodenregistry erzeugt. Sie werden in den Plattformarchiven unter `docs/` und im Offline-LLM-Kit unter `references/` ausgeliefert. Die Sprache Nexa dokumentiert Nexa selbst.

```sh
python3 ndk/tools/sync_api_reference.py --check
# Nach Änderungen an den Deklarationen oder den Core-Methoden:
python3 ndk/tools/sync_api_reference.py --write
```

## Verbindliche Desktop-UX-Regeln

Der kanonische Desktop-Design- und Interaktionsvertrag ist [`docs/public/DESKTOP-UX.de.md`](../docs/public/DESKTOP-UX.de.md). Er liegt als `docs/DESKTOP-UX.md` im Offline-LLM-Kit des NDK. Nur die für die App relevanten Muster anwenden. Den gemeinsamen Komponenten- und Fensterkonventionen folgen, statt app-eigene Stile, künstlich klickbare Zeilen, doppelte Admin-Speicher oder simulierte Produktionsberechtigungen anzulegen.

## Bauen und testen

Vom Stamm des Monorepos aus:

```sh
GOWORK=off go test -C ndk ./...
GOWORK=off go build -C ndk -o ../ndk-local ./cmd/ndk
python3 ndk/tools/release.py  # acht Plattformarchive + SHA256SUMS.txt
```

## Unterstützte Release-Ziele

Windows, Linux, FreeBSD und macOS (Go `darwin`), jeweils für `amd64` und `arm64`.
Cross-Kompilierung belegt die Baubarkeit, nicht einen erfolgreichen nativen Lauf
auf allen Zielbetriebssystemen. macOS-Binaries sind nicht notarisiert. Native
Smoke-Tests in der CI einrichten, wo Runner verfügbar sind.

## Verwendung

```sh
ndk create --id org.example.demo --name "Demo" demo
cd demo
ndk validate .
ndk build
ndk inspect dist/org.example.demo.napp
ndk keygen --private ../keys/publisher.key --public ../keys/publisher.pub
ndk sign --key ../keys/publisher.key --key-id publisher dist/org.example.demo.napp
ndk verify --public-key ../keys/publisher.pub --key-id publisher dist/org.example.demo.napp
ndk compatibility --source . --target 1.0.0
ndk dependencies --source . --artifacts ./service-artifacts
ndk dev                  # Quelldateien beobachten und neu bauen
ndk dev --check --artifacts ./service-artifacts  # Laufzeitprüfung des Service + Auflösung der Abhängigkeiten
ndk dev --preview        # lokale Browser-Vorschau nur für Apps unter http://127.0.0.1:4173/
```

Das Artefakt ist bereit für die lokale Installation in Nelvi OS. Ein
Ed25519-Schlüsselpaar mit `ndk keygen` erzeugen; den privaten Schlüssel außerhalb
des Quell-Repositorys aufbewahren. Mit `ndk sign` signieren und mit `ndk verify`
prüfen. Die Prüfung kontrolliert die kryptografische Integrität und kann einen
erwarteten öffentlichen Schlüssel festlegen; Herausgebervertrauen begründet sie
nicht. Deployment-Autorisierung und Herausgebervertrauen bleiben eine getrennte,
serverseitige Entscheidung im Nelvi Core. `ndk validate --require-signature`
verlangt ein signiertes Artefakt.

Für die Entwicklung nativer Linux-Pakete siehe [Native Linux NAPP](NATIVE_LINUX_APPS.de.md). Das v2-APK-Manifest kann in DEV gebaut und signiert werden; die Installation bleibt bis zur vertrauenswürdigen Auflösung und Laufzeitintegration gesperrt. Die aktuelle v1-Laufzeit verlangt weiterhin genehmigte Images.

## Aktueller Umfang

Dieses NDK liefert Projektgerüste für Apps und Container-Services, Build und
Validierung von `.napp` und `.nservice`, NAR-v1-Inspektion, Erzeugung von
Ed25519-Schlüsseln, Signieren und Prüfen, exakte lokale Auflösung von
Service-Abhängigkeiten mit dem kanonischen NAR-Bundle-Validator,
laufzeitbezogene Diagnosen, Neubau bei Änderungen und VS-Code-Tasks. `package`
ist ein Alias für `build`. Es kann `.naddon`- und `.nbundle`-Artefakte validieren.
Außerdem legt es containerbasierte `.nservice`-Quellprojekte an, validiert, baut,
inspiziert und beobachtet sie, mit der kanonischen NAR-`ServiceSpec` und dem
vorhandenen Service-Controller-Vertrag. `dev --preview` bietet eine
browserbasierte **Entwicklervorschau**, keine vollständige Nelvi-OS-Laufzeit. Sie
führt das kompilierte Nexa-Programm mit der Fensterkomponente und den Tags des
Workspace aus und lädt bei Änderungen live neu; Compiler- und Programmfehler
erscheinen in ihrem Protokoll. Core-Funktionen, Mandantenberechtigungen,
Dateizugriff und Fensterverwaltung werden bewusst **nicht** simuliert: Solche
Aufrufe antworten mit einem Fehler; sie in Nelvi OS testen. Der lokale Server
bindet nur an `127.0.0.1` und stellt das Projektverzeichnis nicht bereit. Die
VS-Code-Integration besteht aus Projekt-Tasks; für die Sprache die Erweiterung
von Nexa installieren.


## NService-Quellprojekte

Einen Container-Service mit `ndk create --type service --runtime go DIR` anlegen.
Quellvorlagen gibt es für Go, Node.js, Python und PHP. Die erzeugte
`service.json` trägt die kanonische NAR-`ServiceSpec`; ihre `files`-Einträge
ergänzen nur Pfade aus dem Quellbaum für die Ressourcenpaketierung. `ndk build`
erzeugt `dist/<service-id>.nservice`, `ndk validate` prüft Quelle oder Artefakt,
und `ndk dev` baut das Artefakt neu, wenn sich Quelldateien ändern. Für
Container-Services führt `ndk dev --check` die Syntax- und Build-Prüfungen der
lokalen Laufzeit aus, und `--artifacts DIR` löst vor jedem Build die deklarierten
`.nservice`-Abhängigkeiten auf. Dieser Ablauf führt den Service nicht außerhalb des
Nelvi Core aus. Der nur für Apps gedachte Modus `dev --preview` wird für
Backend-Services nicht verwendet.

Die erzeugten SDKs rufen den vorhandenen, authentifizierten Core-Host-Call-Endpunkt
auf und kapseln vorhandene Fähigkeiten wie Konfiguration, Secret-Auflösung,
Service-Aufruf, Worker-Start, Ereignisse, Benachrichtigungen und die vorhandene
File-Service-API. Die Dateiübertragung verwendet die vom Controller eingespeiste
`NELVI_FILE_SERVICE_URL` nur, wenn der Service `nelvi.files.use` deklariert;
Upload und Download verwenden die vorhandenen einmalig verwendbaren Transfer-Tickets.
Die SDKs legen keinen zweiten Transport, Speicher, File Service, Scheduler und kein
zweites Berechtigungsmodell an. Der HTTP-Handler des Service setzt den vorhandenen
Vertrag `nelvi.service/1` `/v1/invoke` um.
Erzeugung des Laufzeit-Images und Deployment bleiben Aufgabe des Nelvi Core und des
vorhandenen Service-Controllers. Den Vertrag für Quellprojekte beschreibt
`docs/public/NSERVICE-DEVELOPMENT.de.md`.

## KI-gestützte App-Entwicklung (Referenzkit für Nelvi 1.0.0)

Die NDK-Programmdatei enthält das mit dem Quellcode synchronisierte technische Offline-Referenzkit:

```sh
ndk llm export
# legt Nelvi-NDK-LLM-Kit-1.0.0.zip im Arbeitsverzeichnis an
```

Dasselbe ZIP liegt in allen NDK-Plattformdistributionen unter `llm/`.
Dieses ZIP zusammen mit den Anforderungen an die App in ein KI-Werkzeug hochladen.
Vor dem Erzeugen von Code `AI_INSTRUCTIONS.md` im ZIP lesen. Die KI darf keine
undokumentierten Schemas von Core-Methoden, Laufzeitberechtigungen oder Browser-APIs
annehmen. Das entstandene Projekt braucht weiterhin `ndk validate`, `ndk build` und
Tests gegen eine echte Nelvi-OS-Instanz. Die Referenzdokumente werden aus den
kanonischen Quellen unter `docs/public/` erzeugt mit:

```sh
python3 ndk/tools/sync_llm_kit.py --check
# nach einer beabsichtigten Dokumentationsänderung:
python3 ndk/tools/sync_llm_kit.py --write
```

`--check` wird in den vollständigen Dokumentations- und NDK-Verträgen erzwungen,
nicht im reinen Frontend-Docker-Build-Kontext.

## Build der Entwicklervorschau

Die Vorschau ist das Angular-Projekt `nelvi-ndk-preview` in `src/`. `release.py`
baut sie und bettet das Ergebnis in jede NDK-Programmdatei ein; dafür werden die
installierten npm-Pakete von `src/` benötigt. Ein mit einfachem `go build` gebautes
`ndk` hat keine Vorschau und meldet das. Wer ein Release-Binary verwendet, braucht
kein Node.js.

Erzeugte Container-Service-SDKs erhalten in interaktiven Handlern die ursprüngliche Workspace-Berechtigung. Go-Handler müssen den übergebenen Kontext weitergeben. Autonome Service-Arbeit behält eine eigene Instanzberechtigung; Aufruf-Zugangsdaten nie protokollieren und nach einer delegierten Ablehnung nie auf die Instanz-Zugangsdaten ausweichen.

## VS-Code-Integration (Erweiterung 1.0.15 / Nelvi 1.0.0)

Das Monorepo enthält unter `ndk/vscode/extension/` eine installierbare
Offline-Erweiterung. `Nelvi-NDK-1.0.15.vsix` bauen mit:

```sh
python3 ndk/tools/build_vscode_extension.py
```

Installation über **VS Code → Extensions → … → Install from VSIX…**. Sie ergänzt
Einträge in der Befehlspalette für `ndk build`, `ndk validate`, `ndk verify`,
`ndk dependencies`, `ndk doctor` und `ndk dev --preview`. Erfordert eine installierte
NDK-CLI und einen vertrauenswürdigen Workspace mit `app.json` oder `service.json`;
sie bettet keinen Nelvi-Server ein. Alle acht NDK-Release-Archive enthalten unter
`vscode/` genau dieselbe `.vsix`.

## Kompatibilitätsprüfungen (Nelvi 1.0.0)

`ndk compatibility [--source DIR|FILE.napp] [--target 1.0.0] [--json]`
liest die Core-Funktionen, die ein kompiliertes Programm verwendet, und prüft, dass
sie aus Apps aufrufbar sind (`appCallable`) und dass `app.json` ihre Berechtigungen
deklariert. `ndk build` und `ndk validate` führen für Apps dieselben Prüfungen aus;
Fehler blockieren einen Build. Unbekannte Funktionen, Tags und Eigenschaften weist
bereits der Compiler ab. Warnungen nennen Funktionen, deren Autorisierung von der
angesprochenen Ressource abhängt.

Der Offline-Vertrag wird mit `python3 ndk/tools/sync_api_reference.py --write` erzeugt.
Eine statische Prüfung kann nicht belegen, dass eine Organisation eine Berechtigung
gewährt oder dass sich die App in Nelvi OS korrekt verhält. Es gibt keine
automatische Herausgeberzertifizierung.

## NService-Referenzprojekte

Unter `../src/examples/nservice/` liegen drei vollständig paketierbare, mit `ndk create --type service` erzeugte Node-Projekte. Sie verwenden das unveränderte, vom NDK generierte SDK: `profile` (Konfiguration/Secrets/Daten), `documents` (File-Service-Tickets und Events) und `workflow` (deklarierte Service-to-Service-APIs, Notifications und der bestehende NAR-PHP-Worker). Jedes Projekt enthält `node --test`-Funktionstests und kann mit `ndk validate .` und `ndk build` geprüft werden. Auch ganzzahlige Konfigurationsstandardwerte werden im bestehenden NAR-Source-Build nun kanonisch kodiert; eingebettete PHP-Worker erhalten den bestehenden NAR-Ressourcentyp `php`. Kein neuer RPC-, Dateispeicher-, Worker- oder Berechtigungsmechanismus.
