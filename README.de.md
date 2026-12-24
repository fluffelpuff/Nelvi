[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

<p align="center">
  <img src="src/distributions/nelvi/branding/icon.png" width="96" height="96" alt="Nelvi">
</p>

<h1 align="center">Nelvi</h1>

<p align="center">
  <strong>Ein selbst gehostetes Gesamtsystem für Administration, Arbeit und private Cloud: ein vollständiger Desktop im Browser, interne und öffentliche Websites und eine einfache API für eigene Apps.</strong>
</p>

<p align="center">
  <a href="docs/public/README.de.md">Dokumentation</a> ·
  <a href="docs/public/INSTALLATION.de.md">Installation</a> ·
  <a href="docs/public/DEVELOPMENT.de.md">App entwickeln</a> ·
  <a href="docs/public/ARCHITECTURE.de.md">Architektur</a> ·
  <a href="docs/public/SECURITY.de.md">Sicherheit</a>
</p>

---

> [!WARNING]
> **Nelvi 1.0.0 ist in Entwicklung (DEV).** Es gibt noch keine veröffentlichte Version. Schnittstellen können sich noch ändern, und die Software ist nicht für den Produktivbetrieb freigegeben. Was noch aussteht, steht in der [Release-Freigabe](docs/public/RELEASE.de.md).

## Was ist Nelvi?

Nelvi ist eine browserbasierte Desktop- und Anwendungsplattform. Nutzer melden sich an und erhalten einen vollständigen Workspace mit Fenstern, Taskleiste und Apps, am Desktop-Rechner, auf dem Tablet oder auf dem Smartphone. Administratoren installieren Apps als signierte Pakete, geben sie für Organisationen frei und legen fest, wer was nutzen darf. Alles läuft auf deinem eigenen Server.

Anwendungen werden in **Nexa** geschrieben, einer Sprache für Oberfläche und Logik in einem Programm. Eine App wird einmal mit dem Nelvi Developer Kit (NDK) kompiliert, als signiertes Paket ausgeliefert und läuft im Browser in einer eigenen, isolierten virtuellen Maschine je Fenster. Jeder Aufruf an die Plattform wird auf dem Server geprüft.

## Highlights

| | |
| --- | --- |
| **Desktop im Browser** | Verschiebbare, überlappende Fenster, Taskleiste und App-Menü. Weitere Darstellungsmodi je Organisation: Single App View, Tab-, Sidebar- und Dashboard-Modus. Launcher-Layout und Touch-Bedienung auf Smartphone und Tablet. |
| **Organisationen und Mandanten** | Jede Identität gehört zu genau einer Heimatorganisation. Zugriff auf untergeordnete Organisationen nur mit Freigabe. Berechtigungen werden je Paket, Organisation, Benutzer und API-Aufruf geprüft. |
| **Signierte App-Pakete** | Ein Paketformat (NAR) für Apps (`.napp`), Container-Services (`.nservice`), Add-ons (`.naddon`) und Bundles (`.nbundle`). Ed25519-Signaturen und getrenntes Herausgebervertrauen. |
| **Apps in Nexa** | Oberfläche und Logik in einem Nexa-Programm, ausgeführt im Client in einer isolierten VM je Fenster. Der Core führt keine Anwendungslogik aus. |
| **Backend-Services (NService)** | Container-Services in Go, Node.js, Python oder PHP, jeder in einem eigenen isolierten Netzwerk, mit erzeugten SDKs für Konfiguration, Secrets, Dateien, Ereignisse und Worker. |
| **Compose-Websites** | Seiten im Workspace anlegen, Entwürfe speichern und über einen getrennten öffentlichen Dienst unter eigenen Domains veröffentlichen. |
| **Selbst gehostet und isoliert** | Jede Instanz läuft in einer eigenen Docker-Engine (Docker-in-Docker). Updates behalten Daten, Zugangsdaten und Einstellungen, und das vorherige Release bleibt erhalten. |
| **Developer Kit** | Eigenständige CLI für Windows, Linux, FreeBSD und macOS: Apps anlegen, bauen, signieren, prüfen und in der Vorschau ansehen, dazu eine VS-Code-Erweiterung und ein Offline-Referenzkit für KI-Assistenten. |

## Enthaltene System-Apps

Admin Center · App Store · Organisation · Benutzer- und Gruppenverwaltung · Einstellungen · Dateien · Vorschau · Musik · Video · Terminal · Secrets · Netzwerk · Leistung · Hintergrundverwaltung · Add-ons · Compose

## Schnellstart

**Voraussetzungen:** Linux oder macOS, Docker mit Compose v2, Go 1.27.4 oder neuer, genug Speicherplatz und freie lokale Ports.

```sh
git clone https://github.com/fluffelpuff/Nelvi.git
cd Nelvi
./nelvi.sh install
```

`nelvi.sh` baut beim ersten Start den nativen Host-Manager aus dem Quellcode und öffnet den Installationsassistenten. Der Assistent fragt nach Instanz, Organisation, Workspace-Adresse und Administrator, erzeugt alle Zugangsdaten und baut jedes Image lokal. Für eine nicht interaktive Installation:

```sh
./nelvi.sh install --instance demo --organization Demo --origin http://localhost:8080 --confirm --plain
```

Danach `http://localhost:8080` im Browser öffnen. Weitere Befehle:

```sh
./nelvi.sh            # Menü für alle Instanzen
./nelvi.sh update     # Update unter Erhalt von Daten und Einstellungen
./nelvi.sh instances status --json
```

Details: [Installation](docs/public/INSTALLATION.de.md) · [Konfiguration](docs/public/CONFIGURATION.de.md) · [Betrieb](docs/public/OPERATIONS.de.md) · [Sicherung und Wiederherstellung](docs/public/BACKUP-RESTORE.de.md)

## Die erste eigene App

```sh
ndk create --id org.example.hello --name "Hello" hello
cd hello
ndk build              # kompiliert die App nach dist/org.example.hello.napp
ndk dev --preview      # Live-Vorschau unter http://127.0.0.1:4173/
```

Ein minimales Nexa-Programm:

```text
@use nelvi "nelvi"

component Main() {
	fn greet() {
		nelvi::Notify("Hello from Nelvi", "success");
	}

	viewnml {
		<section title="Welcome" description="" icon="" variant="">
			<button label="Greet" icon="" tone="primary" presentation="normal" active={false} disabled={false} busy={false} on:click={greet} />
		</section>
	}
}
```

Das Paket mit `ndk sign` signieren und über das Admin Center installieren. Zum Bauen wird der Nexa-Compiler `nexac` benötigt (Version festgelegt in [`src/nexa-release.json`](src/nexa-release.json)).

Details: [App-Entwicklung](docs/public/DEVELOPMENT.de.md) · [Nexa in Nelvi](docs/public/NEXA.de.md) · [API-Referenz](ndk/NEXA_API.de.md) · [Komponenten](ndk/NEXA_COMPONENTS.de.md) · [NDK](ndk/README.de.md) · [NService-Entwicklung](docs/public/NSERVICE-DEVELOPMENT.de.md)

## Architektur

```text
 Browser / PWA / macOS-App
 ┌───────────────────────────────────────────────┐
 │ Angular-Workspace  ·  Nexa-VM je App-Fenster  │
 └──────────────┬────────────────────┬───────────┘
     Steuerung  │ HTTPS / WebSocket  │ Dateidatenpfad
 ┌──────────────▼──────────┐   ┌─────▼───────────────┐
 │ Nelvi Core (Go)         │   │ File Service (Go)   │
 │ Anmeldung, Rechte,      │   │ Upload, Download    │
 │ Organisationen, Apps    │   └─────────────────────┘
 └──┬─────────┬────────┬───┘
    │         │        │
 PostgreSQL  Redis   NService-Container (isolierte Netzwerke)

 Alles oben läuft in einer eigenen Docker-Engine je Instanz (DinD),
 verwaltet vom nativen Host-Manager ./nelvi.sh
```

| Komponente | Technik | Aufgabe |
| --- | --- | --- |
| Workspace | Angular | Desktop, Fenster, Darstellungsmodi, Nexa-VM |
| Core | Go | Anmeldung, Sitzungen, Berechtigungen, Organisationen, App-Steuerung |
| File Service | Go | Upload, Download und Dateidatenpfad |
| Host-Manager | Go | Installation, Update, Rekonfiguration, Entfernen |
| NDK | Go | Entwickler-CLI, unabhängig vom Betriebsstack |
| Daten | PostgreSQL, Redis, S3-kompatibler Speicher | Dauerhafte Daten, Ereignisse und Jobs, Dateien |

Mehr: [Architektur](docs/public/ARCHITECTURE.de.md) · [Technische Spezifikationen](docs/public/TECHNICAL-SPECIFICATIONS.de.md) · [App-API](docs/public/APP-API.de.md) · [NAR-Paketformat](docs/public/NAR.de.md)

## Aufbau des Repositorys

| Pfad | Inhalt |
| --- | --- |
| [`src/backend/`](src/backend) | Nelvi Core, File Service und gemeinsame Go-Pakete |
| [`src/frontend/`](src/frontend) | Angular-Workspace |
| [`src/apps/`](src/apps) | Quellcode der System-Apps |
| [`src/sdk/`](src/sdk) | Nexa-Deklarationen der Plattform für Apps |
| [`host/`](host) | Nativer Host-Manager hinter `nelvi.sh` |
| [`ndk/`](ndk) | Nelvi Developer Kit (eigenes Go-Modul) |
| [`docker/`](docker), [`deploy/`](deploy) | Container-Images und Deployment-Dateien |
| [`docs/`](docs) | Dokumentation |

## Dokumentation

Die gesamte Dokumentation ist auf Englisch und zusätzlich auf Deutsch und vereinfachtem Chinesisch verfügbar. Einstieg ist die [Dokumentationsübersicht](docs/public/README.de.md).

| Nutzen | Entwickeln | Betreiben |
| --- | --- | --- |
| [Workspace](docs/public/WORKSPACE.de.md) | [App-Entwicklung](docs/public/DEVELOPMENT.de.md) | [Installation](docs/public/INSTALLATION.de.md) |
| [Organisationen](docs/public/ORGANIZATIONS.de.md) | [Nexa](docs/public/NEXA.de.md) | [Konfiguration](docs/public/CONFIGURATION.de.md) |
| [Berechtigungen](docs/public/PERMISSIONS.de.md) | [App-API](docs/public/APP-API.de.md) | [Betrieb](docs/public/OPERATIONS.de.md) |
| [Desktop-UX-Standard](docs/public/DESKTOP-UX.de.md) | [NService-Entwicklung](docs/public/NSERVICE-DEVELOPMENT.de.md) | [NService-Verwaltung](docs/public/NSERVICE-ADMINISTRATION.de.md) |
| [Compose-Veröffentlichung](docs/public/COMPOSE-PUBLISHING.de.md) | [NAR-Format](docs/public/NAR.de.md) | [Sicherheit](docs/public/SECURITY.de.md) |
| | [Technische Spezifikationen](docs/public/TECHNICAL-SPECIFICATIONS.de.md) | [Sicherung und Wiederherstellung](docs/public/BACKUP-RESTORE.de.md) |

## Projektstand und Versionen

Nelvi-Versionen folgen dem Schema `YY.MM.R.YYMMDDN`, zum Beispiel `26.12.0.26122316`. Die aktuelle Version steht in [`VERSION`](VERSION). Das NDK hat eine eigene Version. Details: [Versionierung](docs/public/VERSIONING.de.md) · [Release](docs/public/RELEASE.de.md).

Der aktuelle Schwerpunkt ist eine stabile erste Beta. Remote-Desktop (VNC) und die native Linux-App-Laufzeit sind experimentell und nicht Teil der ersten Beta.

## Sicherheit

Nelvi prüft Authentifizierung, Autorisierung und Organisationsgrenzen auf dem Server; Apps laufen in einer isolierten virtuellen Maschine und erhalten keinen direkten Zugriff auf das System. Der [Sicherheitsleitfaden](docs/public/SECURITY.de.md) beschreibt die Betriebsgrenzen und die nötige Härtung durch Betreiber. Vermutete Sicherheitslücken bitte vertraulich an den Maintainer melden, nicht als öffentliches Issue.
