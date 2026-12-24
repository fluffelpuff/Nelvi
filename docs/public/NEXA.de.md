[English](NEXA.md) · **Deutsch** · [简体中文](NEXA.zh-CN.md)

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

Jede Funktion des Core ruft genau eine Methode der [App-API](APP-API.de.md) auf. Der Core prüft Anmeldung, Organisation und Berechtigungen bei jedem Aufruf. Eine Funktion im Programm ist keine Berechtigungszusage: Die nötigen Berechtigungen müssen in `app.json` stehen und dem Benutzer erteilt sein.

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

Für Aufbau und Verhalten gilt der [Desktop-UX-Standard](DESKTOP-UX.de.md).

## Grenzen

- Die virtuelle Maschine läuft in der Browser-Sandbox und kennt keine Zugangsdaten. Freier Netzwerkzugriff, Browser-Speicher und Node.js-Module sind nicht erreichbar.
- Ein Programm darf höchstens 1 MiB groß sein (`MaxNexaProgramBytes`).
- Nelvi begrenzt Speicher, Laufzeit und Aufrufe je Fenster.
- Ein Programm läuft nur, wenn es für die Nexa-Version der Nelvi-Installation gebaut wurde. Diese Version steht in `src/nexa-release.json`. `./nelvi.sh update-nexa` holt das neueste Nexa-Release, übernimmt die Prüfsummen aus dessen `SHA256SUMS`, übersetzt alle Apps und Beispiele mit dem neuen Compiler und schreibt die Datei erst danach. Während der Nexa-Beta trägt der Tag die Bezeichnung und die Dateien behalten die Version, zum Beispiel Tag `v1.0.0-beta.2` mit Dateien `nexa-1.0.0-…`; `nexa-release.json` hält beides fest. Ein Nexa-Update erscheint so immer mit einer neuen Nelvi-Version.
- `ndk validate` übersetzt das Programm und prüft die Berechtigungen seiner Funktionen. Das Verhalten der App muss in Nelvi getestet werden.

Quellcode-Bezug (internes Monorepo): `src/sdk/nexa`, `src/frontend/src/app/apps/nexa`, `src/backend/internal/narsource/nexa.go`.
