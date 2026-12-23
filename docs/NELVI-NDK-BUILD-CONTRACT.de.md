[English](NELVI-NDK-BUILD-CONTRACT.md) · **Deutsch** · [简体中文](NELVI-NDK-BUILD-CONTRACT.zh-CN.md)

# Nelvi-NDK-Release-Vertrag

Verbindlich für jede Änderung an `ndk/`, an der NAR-v1-Validierung und -Paketierung,
an `src/backend/internal/nar`, `src/backend/internal/narsource` oder an den NDK-Release-Skripten.

1. **Gemeinsame kanonische Implementierung:** Das NDK muss den Go-Code
   `nelvi/internal/nar` und `nelvi/internal/narsource` aus dem Monorepo verwenden;
   kein abgespaltener Artefakt-Codec und keine abweichenden Validatoren. Das NDK
   ist ein eigenes Modul und Produkt.
2. **Laufzeitunabhängigkeit:** Distributionsarchive enthalten nur die
   NDK-Programmdatei, Hilfe/README und die TypeScript-SDK-Deklarationen. Sie
   dürfen weder das Server-Binary noch das Angular-Frontend, eine Datenbank oder
   Docker-Werkzeuge einbetten. Quellabhängigkeiten zur Build-Zeit sind erlaubt.
3. **Plattformübergreifend:** `windows`, `linux`, `freebsd` und `darwin` jeweils
   für `amd64` und `arm64` mit `CGO_ENABLED=0` bauen und paketieren; das Release
   scheitert, wenn ein Ziel scheitert.
4. **Sicherer Build:** `ndk build` validiert das erzeugte Artefakt mit dem
   NAR-Decoder des Core; ungültige Projekte und ungültige Signaturen schlagen
   geschlossen fehl. `ndk create` darf keine Projekte überschreiben; `ndk keygen`
   darf keine privaten Schlüssel überschreiben und muss sie mit restriktiven
   Berechtigungen anlegen.
5. **Verpflichtende Smoke-Tests:** Go-Tests decken Gerüst → validieren → bauen →
   inspizieren → signieren → validieren ab sowie Negativtests für fehlerhafte
   und manipulierte Artefakte. Cross-kompilierte Binaries werden, wo verfügbar,
   auf nativen CI-Runnern geprüft. Cross-Kompilierung allein ist keine
   Verifikation der nativen Ausführung.
6. **Die Trennung des Docker-Kontexts bleibt:** `ndk/` wird nicht in das
   Frontend-Image kopiert. Keine Backend-Lesezugriffe in `check:frontend`
   aufnehmen. NDK-Tests gehören in `check:contracts` / `check:release` und in
   eine eigene NDK-CI.
7. **Unabhängige Versionierung:** Nelvi OS verwendet die `VERSION` im
   Projektstamm; das NDK hat eine eigene Version und eigene Release-Artefakte.
   Inkompatible Änderungen am NAR-Protokoll müssen beide Implementierungen im
   selben Commit anpassen und testen.
8. **Ehrlicher Release-Status:** Ein baubares Binary beweist keine Ausführung
   auf der Plattform; eine erfolgreiche Testsuite beweist keinen
   Docker-/Angular-Build.

Prüfungen:

```sh
GOWORK=off go test -C ndk ./...
python3 ndk/tools/release.py
cd src && npm run check:contracts
```

## Nelvi 1.0.0 LLM-Kit-Vertrag

- `ndk llm export` muss offline auf allen acht CLI-Zielen vorhanden sein.
- Die enthaltenen API-Spezifikationen und die Nexa-Deklarationen (`src/sdk/nexa/*.nxsh`) stimmen Byte für Byte mit ihren kanonischen Quellen überein (`python3 ndk/tools/sync_llm_kit.py --check`).
- Das NDK exportiert eine reproduzierbare ZIP mit SHA-256-Dateimanifest und ersetzt niemals eine bestehende Datei.
- Die Beispiel-App-Quellen werden durch denselben Go-NAR-Builder wie reguläre Apps validiert.
- Interne Entwicklungsbezeichnungen dürfen nicht im öffentlichen LLM-Paket auftauchen.
- Der vollständige Dokumentations- und NDK-Contract liegt außerhalb des Frontend-Docker-COPY-Kontexts; `check:frontend` darf ihn nicht benötigen.
- Plattform-Releases enthalten zusätzlich zu ihrem NDK-Binary dieselbe ZIP unter `llm/` und eine separate herunterladbare ZIP mit SHA-256-Eintrag.

## Invarianten der Entwicklervorschau

- `ndk dev --preview` muss offline laufen und darf nur an `127.0.0.1` binden;
  kein öffentlicher Listener, kein entfernter API-Zugriff, keine beliebige
  Dateiauslieferung und keine vorgetäuschten Berechtigungen.
- Die Vorschau ist das Angular-Projekt `nelvi-ndk-preview` des Workspace: der
  **kanonische** Nexa-Host, die Tags und die Fensterkomponente, keine Kopie davon.
  `ndk/tools/release.py` baut es und bettet das Ergebnis über
  `ndk/internal/preview/web/` ein; die gebauten Dateien sind nie Teil der Quellen.
- Fehlgeschlagene Builds und Programmfehler müssen in der Browser-Diagnose
  erscheinen; ein fehlgeschlagener Build darf nicht stillschweigend einen
  veralteten Erfolgszustand anzeigen.
- Live-Reload muss `dist/`, `.git/` und `node_modules/` ignorieren, um endlose
  Neubau-Schleifen zu vermeiden. Das bestehende Verhalten von `ndk dev` muss
  erhalten bleiben.
- Die Vorschau zeigt die echten Tags und das echte Design, behauptet aber keine
  Ausführung der Core-API, keine Mandantenberechtigungen und keine vollständige
  Nelvi-OS-Integration.
- Die Vorschau ist auf allen acht Zielen Teil des eigenständigen Go-Binaries und
  DARF KEINE NDK-Abhängigkeiten in den Frontend-Docker-Kontext einführen.

## Invarianten der VS-Code-Erweiterung für Nelvi 1.0.0

- Die VS-Code-Erweiterung wird ausschließlich unter `ndk/vscode/extension/`
  entwickelt und als eigenständig installierbare `.vsix` veröffentlicht. Sie darf
  nie in den Frontend-Docker-Quellkontext gelangen.
- Die Erweiterung stellt die NDK-Befehle bereit. Die Sprachunterstützung für
  `.nxsh`-Dateien kommt aus der Nexa-Erweiterung und wird hier nicht doppelt
  umgesetzt.
- Die VSIX-Paketierung ist deterministisch und offline. Genau diese `.vsix` in
  jedes plattformübergreifende NDK-Release aufnehmen und separat mit SHA-256
  veröffentlichen.
- Die Befehle Build/Validate/Doctor/Preview verwenden `vscode.ProcessExecution`
  mit einem Argument-Array in einem ausdrücklich geöffneten Nelvi-App-Projekt
  (`app.json`). Keine Befehlsausführung in nicht vertrauenswürdigen Workspaces;
  keine per Shell interpolierten Eingaben.
- Die NDK-Validierung ist maßgeblich; nicht unterstützte Core-Operationen
  bleiben in der Entwicklervorschau gesperrt.
- Die öffentlichen VSIX-Metadaten und das README dürfen nur Nelvi 1.0.0
  nennen, nie interne Bezeichnungen von Entwicklungsschritten.

## Nelvi 1.0.0: Offline-Kompatibilitätsvertrag

- `ndk compatibility --source . --target 1.0.0` nutzt die zu Nelvi 1.0.0 gehörende Funktionsliste `ndk/internal/compatibility/contracts/functions.json` und prüft damit die Importe des übersetzten Nexa-Programms.
- Die Daten werden ausschließlich aus `src/backend/internal/server/method_registry.go` und den Nexa-Deklarationen erzeugt.
- `python3 ndk/tools/sync_api_reference.py --check` ist Pflicht in NDK-Release und vollständiger Monorepo-Vertragsprüfung.
- Bekannte, aber nicht `appCallable`-Methoden, unbekannte API-Aufrufe und fehlende Manifest-Permissions blockieren `ndk build` und `ndk validate`.
- Laufzeitabhängige Rechteprüfungen erzeugen Warnungen, niemals eine gefälschte Freigabe.
- Der Frontend-Docker-Build erhält keine neue Abhängigkeit zum Backend oder zu `ndk/`.
- Die öffentliche Produktversion bleibt `1.0.0`; interne Versionskennungen dürfen nicht in NDK-Referenz-/LLM-Dokumente gelangen.

## Integrations-Gate für den Lebenszyklus der App-Installation

`cd src && npm run check:ndk-core-integration` baut die **echte** eigenständige
NDK-Programmdatei und verwendet deren Befehle `create`, `validate`, `build` und
`inspect`. Der Test lädt die entstandene `.napp` in einen Test-Core, prüft die
Installationsvorschau für Administratoren sowie die Digest- und
Revisionsbindung, bestätigt die Verfügbarkeit in Katalog und Ressourcen,
aktualisiert sie, prüft das einmalige Rollback, deaktiviert und aktiviert sie
und deinstalliert sie mit entzogenen Organisationsfreigaben.

Die Vorschau enthält `operation`, `canInstall`, `currentSha256` und
`currentVersion`. Der offizielle App-Manager sendet sowohl `expectedSha256`
(Artefakt-Bytes) als auch `expectedCurrentSha256` (die installierte Revision
oder bei einer Neuinstallation ausdrücklich eine leere Zeichenkette). Der Core
prüft Letzteres **innerhalb der NAR-Store-Transaktion** und liefert bei veralteten
Vorschauen `NAR_INSTALLATION_CHANGED`. Ältere API-Clients ohne
Revisionsbindung bleiben kompatibel; sie können diesen Schutz durch optimistische
Nebenläufigkeitskontrolle nicht in Anspruch nehmen. Manuell hochgeladene Pakete
können keine Artefakte überschreiben, die der Distribution oder dem Deployment
gehören oder nicht ersetzbar sind, und den installierten Artefakttyp nicht ändern.

Das Gate prüft Backend-APIs und ausgelieferte App-Programme, keinen echten
Angular-Start im Browser und kein vollständiges Docker-Deployment. Diese bleiben
Release-Prüfungen.
