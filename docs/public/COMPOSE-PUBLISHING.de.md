[English](COMPOSE-PUBLISHING.md) · **Deutsch** · [简体中文](COMPOSE-PUBLISHING.zh-CN.md)

# Nelvi 1.0.0 – Compose Veröffentlichungen

Nelvi Compose wird **ausschließlich über die Workspace-App `nelvi.compose` verwaltet**.
Der separate öffentliche Compose-Dienst hat weder eine Admin-Oberfläche noch administrative HTTP-Endpunkte.

## Veröffentlichungsablauf

1. Im Workspace die App **Compose** öffnen, eine Website auswählen und unter **Seiten** eine Startseite mit dem Pfad `/` erstellen.
2. Änderungen im Seiteneditor ausdrücklich **als Entwurf speichern**. Offene Eingaben bleiben privat.
3. Unter **Veröffentlichen** den Vorgang vorbereiten und bestätigen. Der Core prüft alle gespeicherten, nicht archivierten Seiten gegen das ausführungsfreie Compose-Seitenformat.
4. Erst wenn mindestens eine Domain dieser Website verifiziert zugeordnet ist, kann der öffentliche Compose-Dienst die freigegebenen Inhalte über diesen Host ausliefern.
5. **Website offline nehmen** deaktiviert die aktive Veröffentlichung unmittelbar; der öffentliche Dienst liefert anschließend 404. Historische Veröffentlichungen und Entwürfe bleiben unverändert.
6. Im **Veröffentlichungsverlauf** kann eine ältere Version ausgewählt und nach ausdrücklicher Bestätigung wiederhergestellt werden. Die Wiederherstellung erzeugt eine **neue** Veröffentlichungsrevision mit einer Kopie der früheren Inhalte; der Entwurf wird dabei nicht zurückgesetzt.

## Sicherheits- und Konsistenzregeln

- Publizieren, Zurückziehen, Wiederherstellen und Verlauf abfragen benötigen `nelvi.organizations.manage` sowie die serverseitig geprüfte Organisationszugehörigkeit.
- Öffentliche Abfragen lesen ausschließlich aktivierte, unveränderliche Snapshots für verifizierte Hosts, niemals Entwurfsdokumente oder Verwaltungstabellen.
- Optimistische Sperren (`expectedRevision` für die Website und `expectedActiveRevision` für die aktive Veröffentlichung) verhindern das Überschreiben einer inzwischen geänderten Veröffentlichungsrevision.
- Die Veröffentlichung umfasst nur die erlaubten Blöcke `heading`, `text`, `button` und `divider`. Fremde Felder, ausführbares HTML und JavaScript werden abgewiesen.
- Die Veröffentlichungsliste liefert nur Metadaten: Revision, Aktiv-Status, Seitenanzahl und Zeitstempel.
- Archivieren der Website entzieht Domainbindungen und entfernt ihre öffentlichen Snapshots wie bisher endgültig.

## Core-Methoden für die Workspace-App

| Methode | Parameter | Ergebnis |
| --- | --- | --- |
| `compose.publications.list` | `siteId` | `items` mit Veröffentlichungsmetadaten |
| `compose.publications.publish` | `siteId`, `expectedRevision`, `expectedActiveRevision` | Metadaten des neuen Snapshots |
| `compose.publications.unpublish` | `siteId`, `expectedActiveRevision` | `unpublished: true` |
| `compose.publications.restore` | `siteId`, `revision`, `expectedActiveRevision` | Metadaten der neuen Wiederherstellungsrevision |

Diese Methoden sind Core-Protokollmethoden mit Workspace-App-Berechtigungen und **keine öffentlichen Compose-Web-APIs**.

## Authentifizierte Compose-Besucher

Eine veröffentlichte Compose-App kann die vorhandene **Nelvi-Core-Identität** ihrer Besucher verwenden, ohne eine Workspace-Sitzung zu übernehmen. Dafür müssen die App als signiertes NAR installiert, für `compose` zugelassen, in der Organisation freigegeben und ihr Host/Pfad/App-Slot veröffentlicht sein. Nicht öffentlich als Gast freigegebene Apps zeigen ein eigenes Login; bei Gast-Apps kann ein Benutzer zur Anmeldung wechseln.

Die Anmeldung verwendet zunächst vorhandene Nelvi-IAM-Konten und kein eigenes öffentliches Registrierungsformular. Der Core stellt ausschließlich eine fünf Minuten gültige, benutzer-, organisations-, host-, pfad- und slotgebundene Besucherberechtigung aus. JavaScript erhält kein Sitzungstoken: Der Compose-Host hält sie als `HttpOnly`-/`SameSite=Strict`-Cookie. Bei jedem Aufruf werden veröffentlichte App, Benutzerrechte und App-Permissions erneut geprüft.

Die öffentliche Methoden-Whitelist umfasst ausschließlich `entities.get`, `entities.query`, `entities.create`, `entities.update` und `entities.delete`. Jede Operation benötigt sowohl die entsprechende **signierte App-Permission** als auch eine **IAM-Berechtigung des Besuchers** für den jeweiligen registrierten Entity-Typ. Der Core validiert Schema und Organisationsgrenze. `entities.update` und `entities.delete` erfordern `expectedRevision` (optimistische Sperre); **alle drei Schreiboperationen erfordern einen gültigen `idempotencyKey`** und verwenden die bestehenden transaktionalen Core-Schreiboperationen mit Konfliktprüfung. Das Schlüssel-Feld wird vom Compose-Adapter aus den Parametern der Funktion entnommen und außerhalb der Entity-Nutzdaten übertragen.

Die Funktionen heißen `nelvi::GetEntity`, `nelvi::QueryEntities`, `nelvi::CreateEntity`, `nelvi::UpdateEntity` und `nelvi::DeleteEntity`; ihre Datentypen stehen in `sdk/nexa/nelvi.nxsh`.

**Wichtig:** Jede neue beabsichtigte Mutation braucht einen neuen Schlüssel; bei Netzwerk-Wiederholungen muss derselbe Schlüssel wiederverwendet werden. Auch ein angemeldeter Besucher erhält dadurch **keine** generelle Berechtigung auf alle Datensätze: Ein Entity-Typ mit organisationsweiter IAM-Schreibberechtigung benötigt für benutzereigene Datensätze zusätzliche, serverseitige Datensatz-/Owner-Regeln, bevor er in einem öffentlichen Kundenportal verwendet werden darf. Workspace-Funktionen, andere Core-Methoden, Dateioperationen, Fremd-App-Aufrufe und allgemeine WebSocket-Bridges bleiben gesperrt. Apps anonymer Gäste haben weiterhin keinen Core-Zugriff.

In der ersten Implementierung liegen Besucher-Sitzungen pro Core-Prozess im Speicher. Bei mehreren Core-Replikaten muss man Sitzungsaffinität sicherstellen oder die Sitzungen in einen geteilten, widerrufbaren Session-Store migrieren. Der öffentliche Compose-Host muss über HTTPS erreichbar sein; lediglich localhost darf lokale HTTP-Cookies verwenden. Service-Zugangsdaten dürfen niemals in die Browserumgebung gelangen. Die Anwendung benötigt für den produktiven Betrieb noch einen tatsächlich erfolgreichen Angular-/Docker-Build und Browser-/Security-Abnahmetests.

## Interaktive Seitenelemente

Neben statischen Überschriften, Texten, Links und öffentlichen Sammlungen unterstützt die Compose-Seitenruntime jetzt **Tabs**, **Akkordeons/FAQ** und **modale Dialoge**. Der Website-Administrator fügt im Seiteneditor **„Tabs / FAQ / Dialog +“** hinzu und konfiguriert unter *Interaktion* die Darstellungsart sowie die Einträge im Format `Beschriftung | Inhalt` (eine Zeile pro Eintrag). Danach den Block übernehmen, die Seite speichern und die Veröffentlichung aktualisieren.

- Tabs und Akkordeons benötigen 2–8 Einträge; ein Dialog benötigt genau einen Eintrag.
- Einträge sind **reiner Text**, ohne HTML, JavaScript, Dateizugriff oder Core-Aktionen. Die gesamte Komponente funktioniert für anonyme Besucher ohne Login.
- Tabs unterstützen Pfeiltasten, Pos1 und Ende. Akkordeons und Dialoge besitzen native Button-Bedienung; das Dialogfenster nutzt ein natives `dialog`-Element mit Escape-Schließen und Fokusführung.
- Interaktionen bleiben auf die jeweilige Komponente beschränkt und werden **nicht** über Nelvi-Core-Capabilities ausgeführt. Geschützte Daten bleiben unverändert geschützt.
- Das Workspace-Canvas zeigt eine beschreibende Vorschau; die wirkliche Interaktion findet auf der veröffentlichten Website statt.

Beispiel der neuen strikt validierten Dokumentstruktur:

```json
{"type":"interactive","interaction":{"kind":"tabs","items":[{"label":"Übersicht","text":"Willkommen"},{"label":"Kontakt","text":"Schreib uns eine Nachricht"}]}}
```

Die Veröffentlichung unterliegt weiterhin dem bisherigen Compose-Review- und Publikationsprozess. Bestehende `version: 1`-Dokumente müssen nicht migriert werden.
