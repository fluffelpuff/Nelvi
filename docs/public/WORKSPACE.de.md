[English](WORKSPACE.md) · **Deutsch** · [简体中文](WORKSPACE.zh-CN.md)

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
