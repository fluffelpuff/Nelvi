[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Nelvi 1.0.0


Nelvi ist eine browserbasierte Desktop- und App-Plattform mit Go-Core, Angular-Frontend und NAR-App-Laufzeit. Diese Codebasis bereitet die Produktversion **1.0.0** vor; eine Produktionsfreigabe ist noch nicht bestätigt.

## Einstieg

### macOS-Workspace-App (DEV)

Der native macOS-Client verwendet **denselben Angular-Workspace wie Browser und PWA**. Der Auslieferungsmodus wird bei der Erstellung unveränderlich festgelegt und kann nicht in den Einstellungen geändert werden:

```sh
./build-app.sh --url https://DEIN-SERVER --mode serverside --platform mac --arch both
./build-app.sh --url https://DEIN-SERVER --mode clientside --platform mac --arch both
```

- **Serverside** (Standard): Workspace-Dateien werden aus dem konfigurierten Nelvi-Server geladen. Keine lokale Synchronisierung der NAPP-Ressourcen.
- **Clientside**: derselbe Workspace inklusive Nexa-Laufzeit wird lokal mitgeliefert. Nach Anmeldung werden ausschließlich vom Core autorisierte clientseitige NAR-Ressourcen (Programme/Sprachen/Assets) über den bestehenden Resource Manager synchronisiert, gehasht und verschlüsselt im macOS-Benutzerspeicher zwischengespeichert. Bei Abmeldung wird der lokale Cache gelöscht. Identität, Berechtigungen, Sessions und alle serverseitigen Funktionen bleiben beim Core.

Die Serveradresse ist in beiden Varianten beim Build fixiert. Die Archive erhalten unterschiedliche `serverside`/`clientside`-Dateinamen, liegen unter `dist/desktop/macos/` und sind **unsigniert**. Ein vollständiger Offlinebetrieb ist nicht implementiert, denn Login, App-Katalog und Core-APIs bleiben serverabhängig.

## Installation und Builds

```sh
./nelvi.sh install
./nelvi.sh update
```

Der Host Manager verwaltet alle Instanzen. Für Details siehe die Installationsanleitung.

- [Dokumentation für Nelvi 1.0.0](../public/README.de.md) – öffentliche Handbücher, Architektur und Schnittstellen
- [Installation](../public/INSTALLATION.de.md) – verwaltetes Setup und Erststart
- [Betrieb](../public/OPERATIONS.de.md) – Diagnose, Wartung und Logs
- [App-Entwicklung](../public/DEVELOPMENT.de.md) – eigene Apps mit dem Nelvi Development Kit (NDK) erstellen
- [NDK-Nexa-Komponenten](../../ndk/NEXA_COMPONENTS.de.md) – alle Tags mit Eigenschaften, Slots und Ereignissen
- [NDK-Nexa-API](../../ndk/NEXA_API.de.md) – alle Funktionen mit Core-Methode und Berechtigungen
- [Sicherheit](../public/SECURITY.de.md) – Betriebsgrenzen und notwendige Absicherung
- [Release-Freigabe](../public/RELEASE.de.md) – noch ausstehende Freigabenachweise

## Quellcode

- `src/backend/` – Nelvi Core in Go
- `src/frontend/` – Angular-Oberfläche
- `src/apps/` – verwaltete System-Apps
- `ndk/` – plattformübergreifendes Nelvi Development Kit (eigenes Go-Modul)
- `docs/public/` – alleinige Quelle für den öffentlichen Dokumentationsexport
- `docs/` – Dokumentationsportal und interne Build-Contracts

## Dokumentation prüfen

```sh
cd src
npm run check:documentation
npm run export:documentation
```

Der Export verwendet ausschließlich die Dateien der Positivliste in `docs/public/manifest.json`. Die vollständigen Vertragsprüfungen laufen getrennt von den Frontend-Docker-Checks; die Build-Infrastruktur benötigt den realen Docker-Dateikontext, siehe [Frontend-Build-Contract](../NELVI-FRONTEND-DOCKER-BUILD-CONTRACT.de.md).

Der optionale Compose-Container kompiliert seinen Go-Dienst mit CGO und läuft mit libpq auf Debian Bookworm.

## Docker-Buildversionen

Neue Builds verwenden die unveränderliche UTC-Kennung `YY.MM.R.YYMMDDN` (z. B. `26.11.0.2611124`), mit einem Tageszähler ohne führende Nullen und ohne feste Stellenzahl. Historische Versionen werden nicht umbenannt. Der Veröffentlichungsstatus *Stable* bleibt davon unabhängig: Welche Version tatsächlich läuft, bestimmen die bereitgestellten Docker-Images. Das Release-System tauscht keine laufenden Container aus.

Distributionsbranding (Name, Logo, Icon, Farben und PWA-Identität) wird beim Frontend-Build aus `src/distributions/$NELVI_DISTRIBUTION/` kompiliert. Der Erststart benötigt dafür keine Core-HTTP-Anfrage. Organisationsbranding bleibt sitzungsbezogen.

Beim Start prüft der Browser über `/nelvi-frontend-version.json` (No-Store) die ausgelieferte Frontend-Version vor dem Desktop. Die bestehende Angular-PWA-Logik aktualisiert automatisch; bei nicht bestätigter Aktualisierung bleibt der Desktop gesperrt. Es gibt keine manuelle Update-Banner-Komponente. Normale App-Speicher- und Recovery-Funktionen bleiben erhalten.
