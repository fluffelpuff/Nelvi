[English](DESKTOP-UX.md) · **Deutsch** · [简体中文](DESKTOP-UX.zh-CN.md)

# Nelvi 1.0.0 — Desktop-UX-Vertrag (verbindlich für Desktop-Anwendungen)

**Status:** verbindlicher Gestaltungsvertrag für von Nelvi verwaltete Desktop-Anwendungen. **Grundlage:** geprüfter Quellcode des UX-Labors 0.1.23 und die vorhandene gemeinsame Nexa-/Fenster-Laufzeit. **Geltungsbereich:** Oberfläche von Desktop- und Workspace-Anwendungen; ein Muster nur anwenden, wenn die zugehörige Funktion existiert. Dies ist ein Gestaltungs- und Interaktionsvertrag, **keine** Aussage, dass das aktuelle Admin Center ihm bereits entspricht.

## Zuständigkeit und Grenzen

1. Vorhandenes Fenster-Chrome, Nexa-Komponenten, Programmzustand und Befehle, Dialog-Host, Standardnavigation und etablierte **Desktop-Interaktionsmuster** im macOS-Stil wiederverwenden. Kein Umbau zum Web-Dashboard, keine zweite Shell, kein app-spezifisches CSS, kein beliebiges HTML, kein DOM-Zugriff und keine parallelen Navigations- oder Dialog-Frameworks.
2. Allgemeines Verhalten gehört in die gemeinsamen Komponenten, ihre Varianten oder vorhandene Design-Tokens. Keine globalen, an App-IDs gebundenen Selektoren einführen und nicht verlangen, dass jede App eine gemeinsame Komponente nachbaut.
3. Backend-Berechtigungen niemals aus der Oberfläche ableiten. Änderungen an Installationen, Konten und Kontingenten verwenden beim Übergang in den Produktivbetrieb die kanonischen Nelvi-Dienste und serverseitige Autorisierung. Demo-Aktionen des UX-Labors **müssen simuliert bleiben**.
4. Die folgenden Regeln beschreiben die vorgesehene Darstellung und den Arbeitsablauf. Die NDK-Validierung kann weder visuelle Korrektheit noch erfolgreiches Live-Verhalten des Core feststellen. Wesentliche Änderungen in einem laufenden Nelvi-Workspace prüfen und für echte Aktionen Funktions- und Berechtigungstests ausführen. Keine visuellen bzw. UI-Stil-Regressionstests ohne gesonderte Freigabe des Owners als verpflichtende Build-Gates einführen.

## Allgemeine Desktop-Layoutregeln

| ID | Anwendbarkeit | Verbindliche Regel |
| --- | --- | --- |
| UX-01 | Jede verwaltete Desktop-App | Vorhandenes Fenster-Chrome, Titelleiste und Fenstersteuerung bleiben unverändert. Keine Ersatz-Topbar und kein eigener Rahmen im Browser-Stil. |
| UX-02 | Wenn eine Seitenleiste vorhanden ist | Die Seitenleiste reicht von oben bis unten; die gemeinsame Statusleiste beginnt an der Inhaltsspalte, nie unter der Seitenleiste. Bei eingeklappter oder fehlender Seitenleiste gilt die normale Statusleiste über die volle Breite. Die gemeinsame Split-View ist die einzige Quelle der Geometrie. |
| UX-03 | Navigation in der Seitenleiste | Navigation und optionale kontextbezogene Suche gehören in die Seitenleiste. Beim Anzeigen einer Unterseite die Auswahl der übergeordneten Ebene, den Suchkontext und den normalen Zurück-/Vorwärts-Verlauf beibehalten. Keine doppelte Suche in der Inhalts-Toolbar für denselben Bereich. |
| UX-04 | Inhalts-Toolbar | Navigationsgruppe und Seitentitel links; relevante Aktionen und kleine, sich gegenseitig ausschließende Ansichtsfilter rechts. Dasselbe Navigationsziel nicht sowohl in der Seitenleiste als auch als überflüssige Hauptschaltfläche anbieten. |
| UX-05 | Filter | Eine horizontale `stack direction="row" variant="segmented"` mit `command-button presentation="segment"` verwenden; keine gestapelten `presentation="nav"`-Schaltflächen und keine Dropdowns, die als Segmente auftreten. Bei Einfachauswahl-Filtern immer genau eine aktive Auswahl führen. |
| UX-06 | Objekt- und Eigenschaftsgruppen | `list variant="grouped"` und `property-list variant="rows"` teilen sich **eine** abgerundete äußere Fläche mit einem sichtbaren, dezenten 1-px-Rahmen. Zeilen im Inneren werden dezent getrennt. Nie den Gruppenrahmen entfernen, jede Zeile einzeln abrunden oder zusätzliche Kartenrahmen darum verschachteln. |
| UX-07 | Abschnitte und Tabellen | Höchstens eine Abschnittsbeschriftung, außerhalb der Gruppe. Eine echte mehrspaltige Datentabelle darf eine Spaltenkopfzeile haben; für eine Objektliste keinen gestapelten Abschnittskarten-Kopf + Aktionszeile + Tabellenkopf. |
| UX-08 | Interaktivität | Eine Zeile ist nur für eine **zeilenspezifische** Detail- oder Fachaktion anklickbar. Statische Informationen haben keinen Chevron, keinen Klick-Hinweis und keinen vorgetäuschten, identischen Inspektor-Dialog. Eine abschnittsweite Bearbeitung verwendet eine eindeutig beschriftete Toolbar-Aktion. |
| UX-09 | Dialoge und Unterseiten | Für eine begrenzte Bearbeitung oder Bestätigung einen kompakten nativen Dialog verwenden; die abschließenden Aktionen gehören in die vorhandene `dialog-actions`-Fußzeile. Für ein komplexes Fachobjekt mit mehreren zusammenhängenden Abschnitten oder Aktionen eine Unterseite verwenden und dabei die Auswahl in der übergeordneten Seitenleiste und den normalen Verlauf beibehalten. |
| UX-10 | Einrichtung und Installation | Einen nicht bildschirmfüllenden nativen Assistenten verwenden: Auswählen → Prüfen → Komponenten & Berechtigungen → Überprüfen/Bestätigen. Zurück/Weiter/Abbrechen/Fertigstellen teilen sich die Dialog-Fußzeile. Simulierte Dateiauswahl, Vertrauens- oder OAuth-Prüfungen nicht als echte Prüfungen darstellen. |
| UX-11 | Größenänderung und Bewegung | Das Layout passt sich sofort und ruhig an. Kein Federn, keine großen Flug-Animationen von Elementen, kein Kaschieren von Layoutsprüngen durch unnötige Überblendungen und keine Bewegung nach der Größenänderung. `prefers-reduced-motion` sowie die Fokus- und Tastaturregeln der Plattform beachten. |
| UX-12 | Befehle | Jeder mit `nelvi::SetCommand` registrierte Befehl braucht einen Handler für sein `CommandInvoked`-Ereignis. Dialogschaltflächen gehören in den `actions`-Slot; Formular-Submit- und Fußzeilen-Aktionsmodus nicht mischen. NDK-Paketierung ist notwendig, aber nicht ausreichend. |
| UX-13 | Toolbar-Aktionen | **Nur Operationen anzeigen, die die aktuelle Ansicht tatsächlich ausführen kann.** Die Bezeichnungen benennen die echte Aufgabe (z. B. „Domain hinzufügen…“, „Kontingent zuweisen…“, „Bearbeiten…“); auf schreibgeschützten Status-, Audit- oder Nutzungsansichten kein allgemeines „Hinzufügen…“ anzeigen. Beim Ansichtswechsel die Aktionen der vorherigen Seite entfernen. |
| UX-14 | Gemeinsame Daten | Mehrere Verwaltungsperspektiven müssen dieselben zugrunde liegenden Objekte und Berechtigungen anzeigen und bearbeiten. Keinen zweiten Paket-, Gruppen-, Kontingent- oder Berechtigungsspeicher nur für die Darstellung anlegen. Entwurfsänderungen verwenden Speichern/Verwerfen; der Server entscheidet über die tatsächliche Berechtigung. |

## Fachspezifische Anwendung der allgemeinen Regeln

Dies sind **bedingte Muster**, keine Gründe, fremden Apps unnötige Seiten hinzuzufügen.

- **Pakete / Katalog / Repositorys:** Installierte Apps, Bundles, Services und Add-ons werden gemeinsam unter **Pakete** verwaltet und über horizontale Segmente gefiltert. **Katalog** ist eine eigene Seite *in derselben Verwaltungs-App*, keine zweite Store-App. **Repositorys** verwalten Quellen. „Aus Datei installieren…“ gehört in die Toolbar von Pakete oder Katalog, nicht in die Seitenleiste. Details zeigen relevante Herkunft, Version, Berechtigungen, Abhängigkeiten und die tatsächlich unterstützten Verwaltungsoperationen. Die Installation ist ein Assistent.
- **Zugriffsfreigaben:** Die Perspektiven *Benutzer / Apps / Gruppen* über **dasselbe Berechtigungsmodell** anbieten. Jedes ausgewählte Objekt öffnet eine kontextbezogene Verwaltungsunterseite. Direkte Freigaben von über Gruppen geerbtem und allgemeinem Zugriff unterscheiden; ein direkter Schalter darf nicht vorgeben, geerbte Rechte zu entziehen. Speichern und Verwerfen sind ausdrücklich und werden serverseitig durchgesetzt.
- **Organisationen:** Die Organisationsdetails verwenden die Unterseiten *Übersicht / Benutzer / Gruppen* und behalten den gewählten Kontext, die Suche und den Navigationsverlauf bei. Mitgliedschaftsdaten als statische Zeilen darstellen, bis wirklich eine zeilenspezifische Aktion existiert; auf der Übersicht eine kontextbezogene Bearbeiten-Schaltfläche führen.
- **Speicher:** Speicherquellen, Speichergruppen und Zuordnungen erhalten bei Bedarf zusammenhängende Detail-Unterseiten. **Kontingente** (Grenzen nach Benutzer, Gruppe oder Organisation anlegen und bearbeiten) und **Nutzung** (schreibgeschützter gemessener Verbrauch) sind getrennte Navigationsziele. Keine doppelten Kontingente für denselben Empfänger bzw. Bereich; simulierte und gemessene Werte nicht vermischen.
- **Statische Einstellungen / Status:** Branding und Einstellungen können ein einzelnes „Bearbeiten…“ für ihre gruppierten Felder haben. Systemstatus, Protokolle, Nutzung und Audit sind keine erfundenen Bearbeitungsflächen; nur Aktionen erscheinen, hinter denen echte Fähigkeiten stehen.

## Kanonische Nexa-Skizze (keine vollständige App)

```text
<splitView sidebarWidth="244px" variant="desktop">
	<pane role="sidebar" variant="navigation" title="" icon="" material="" selectionTone="" sidebarLayout="">
		<searchField value={query} placeholder="Search" variant="sidebar" on:change={setQuery} />
		<section title="Management" description="" icon="" variant="sidebar">
			<button label="Packages" icon="" tone="" presentation="sidebar" active={view == "packages"} disabled={false} busy={false} on:click={showPackages} />
		</section>
	</pane>
	<pane role="content" variant="desktop" title="" icon="" material="" selectionTone="" sidebarLayout="">
		<toolbar align="between" variant="desktop">
			<button label="Back" icon="chevronLeft" tone="" presentation="icon" active={false} disabled={!canBack} busy={false} on:click={goBack} />
		</toolbar>
		<list variant="grouped">
			<for each={rows} as="row" key={row.id}>
				<listRow primary={row.name} secondary={row.detail} status="" icon={row.icon} variant="" clickable={false} />
			</for>
		</list>
	</pane>
</splitView>
```

Jeden Handler implementieren und den tatsächlichen Zustand liefern. Darstellung, Split-Geometrie und Statusleiste bleiben Aufgabe des gemeinsamen Hosts. Die genauen Eigenschaften jedes Tags stehen in `sdk/nexa/nelvi-ui.nxsh`; andere weist der Compiler zurück.

## Abnahmekriterien — Übernahme in eine App

- [ ] Die tatsächlichen fachlichen Aufgaben der Ansicht bestimmen und zwischen schreibgeschützten Aufgaben, Einzelbearbeitung und detaillierten Objektaufgaben unterscheiden.
- [ ] Vorhandene Nexa-Komponenten, Anwendungsdienste und Serverberechtigungen wiederverwenden; keine parallele Shell, kein Modal-Host, kein CSS und kein Datenspeicher.
- [ ] Seitenleiste, Suche, aktuelle Auswahl, Navigationsstapel, Toolbar und Grenzen der Statusleiste mit und ohne Seitenleiste prüfen.
- [ ] Sichtbare äußere Gruppenrahmen, Eckenbeschnitt, Trennlinien, Abschnittsköpfe und echte Tabellenköpfe in beiden Designs prüfen.
- [ ] Prüfen, dass jede anklickbare Zeile eine eigene Objektoperation ausführt; vorgetäuschte Chevrons und Aktionen aus statischen Zeilen entfernen.
- [ ] Prüfen, dass Segmentfilter horizontal und gegenseitig ausschließend sind; die Bedienelemente sind per Tastatur und Fokus erreichbar.
- [ ] Bestätigen, dass Kontextaktionen nur auf relevanten Seiten erscheinen; Dialoge haben die richtige Semantik der Fußzeilenaktionen und Assistenten Abbrechen/Zurück/Weiter/Bestätigen.
- [ ] Für echte Änderungen Erfolg, verweigerte Berechtigung, Validierungsfehler, Wiederholung, Rollback, Datenkonsistenz und gegebenenfalls Audit testen.
- [ ] Die NDK-Prüfungen ausführen und die App **in einem laufenden Nelvi-Workspace** prüfen. Nicht behaupten, dass ein Paket-Build die Live-UX belegt.

**Migrationsregel:** Die Anwendung dieses Vertrags auf eine bestehende App ist eine **eigene, abgegrenzte Änderung**. Ihre Geschäftslogik, bestehenden Dienste, Shell oder Berechtigungen nicht pauschal ersetzen. Abweichungen festhalten und jede umgestellte Ansicht ausdrücklich prüfen. Fehlt eine gemeinsame Fähigkeit, eine gemeinsame Komponente erweitern, statt eine Umgehung nur für eine App zu erfinden.
