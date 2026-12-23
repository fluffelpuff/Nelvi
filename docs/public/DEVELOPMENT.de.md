[English](DEVELOPMENT.md) · **Deutsch** · [简体中文](DEVELOPMENT.zh-CN.md)

# Nelvi 1.0.0 – Apps entwickeln

Das Nelvi Development Kit (NDK) wird aus dem Monorepo als eigenständige Go-CLI erstellt. Es unterstützt Windows, Linux, FreeBSD und macOS. Für die reine Paketerstellung wird weder Docker noch ein laufender Nelvi-Core benötigt.

Vor dem Erstellen oder Überarbeiten einer Desktop-App gilt der [verbindliche Desktop-UX-Standard](DESKTOP-UX.de.md). Die dort beschriebenen Muster sind nur anzuwenden, wenn die jeweilige Funktion benötigt wird; das UX-Labor ist kein Backend- oder Berechtigungssystem.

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

Beachte bei der Entwicklung die [NAR-Paket- und Manifestregeln](NAR.de.md), die [Anwendungen in Nexa](NEXA.de.md) und die [App-API](APP-API.de.md).

## Weitere NDK-Kommandos

Die CLI unterstützt zusätzlich `ndk inspect FILE.napp`, `ndk doctor`, `ndk keygen --private FILE [--public FILE]`, `ndk sign --key FILE [--key-id ID] ARTIFACT` und `ndk package` als Alias für `ndk build`. `ndk validate` nimmt Quellverzeichnisse und gültige NAR-Artefakte entgegen; die Paketierung bleibt eine Offline-Aufgabe. Eine Signatur ersetzt weder App-Freigaben noch den vertrauenswürdigen Herausgeber-Schlüssel.

## Betriebssysteme und Releasegrenzen

Die gemeinsame Go-CLI wird für Windows, Linux, FreeBSD und macOS jeweils für AMD64 und ARM64 gebaut. Cross-Kompilierung ist **kein** Nachweis einer erfolgreichen nativen Ausführung auf jedem Zielsystem. macOS-Releases werden nicht automatisch von Apple notarisiert. Für das tatsächliche Ausführen einer App ist weiterhin eine passende Nelvi-OS-Instanz erforderlich.

Eine Einbindung des NDK in das Monorepo ändert nicht die Installations- oder Betreiberanforderungen des [Nelvi-OS-Stacks](INSTALLATION.de.md).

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

### Compose: deklarative Entity-Formulare

Für eine signierte Compose-App mit den nötigen Entity-Capabilities kann der
Compose-Seiteninspektor optional ein deklaratives Besucherformular und eine
schreibgeschützte Liste der eigenen Datensätze des Besuchers hinzufügen. Die App
auswählen, das Entity-Formular aktivieren, den bereits registrierten Entity-Typ
eintragen, bis zu 12 typisierte Felder hinzufügen, den Block übernehmen,
speichern und veröffentlichen. Das Formular nutzt denselben authentifizierten
Besucher-Slot wie die App und gewährt keine zusätzlichen Berechtigungen. Das
signierte App-Manifest und die IAM-Rechte des Besuchers bleiben für alle
Entity-Operationen verpflichtend.


Für containerbasierte Backend-Dienste siehe [NService-Entwicklung mit dem NDK](NSERVICE-DEVELOPMENT.de.md). Apps und Services verwenden weiterhin dieselbe NAR-v1-Basis und die vorhandenen Core-Verträge.
