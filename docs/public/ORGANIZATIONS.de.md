[English](ORGANIZATIONS.md) · **Deutsch** · [简体中文](ORGANIZATIONS.zh-CN.md)

# Nelvi 1.0.0 – Organisations- und Mandantenmodell

## Direkte Zuordnung

Jede menschliche oder technische Identität hat **genau eine direkte Organisationszuweisung** (Home-Organisation). Sie kann in ihrer eigenen aktiven Organisation und – bei gültiger Freigabe – in **untergeordneten** Organisationen arbeiten. Eltern-, Geschwister- und fremde Zweige sind nicht automatisch erreichbar.

Der Systemstamm hat die Kennung `org-default`. Ein Systemadministrator, dessen direkte Zuordnung dort liegt, kann grundsätzlich die untergeordneten Organisationen erreichen. Der Administratorstatus eines Benutzers mit anderer Home-Organisation erweitert dessen Mandantengrenze **nicht** nach oben.

## Aktive Organisation

Die aktuelle Organisation wird im Session-Kontext verwaltet. Die Datenbereiche von Dateien, Secrets, Entities, Jobs und Benachrichtigungen sind an den aktiven Mandanten gebunden. Zugriff auf Daten einer anderen erlaubten untergeordneten Organisation erfordert daher einen expliziten Kontextwechsel – die bloße Sichtbarkeit im Organisationsbaum ist kein globaler Datenzugriff.

## Organisationswechsel und Benutzerumzug

Die direkte Zuweisung wird bei einem Benutzerumzug ersetzt; es gibt keine reguläre parallele Mehrfachzuordnung. Die Umzugslogik schützt Organisationsadministrator-Sonderfälle und gleicht aktive Sessions an den neuen Berechtigungsbereich an. Historische Arbeitsbereich-Sitzungen aus zuvor erreichbaren Mandanten werden nicht stillschweigend in einen anderen Mandanten übertragen.

Organisationsbasierte App-Sichtbarkeit hängt zusätzlich von App-Installation, Aktivierung, Organisationszuweisungen, Zielgruppen und Launch-Berechtigungen ab.

Quellcode-Bezug (internes Monorepo): `src/backend/internal/store/organizations.go`, `src/backend/internal/server/organizations.go`, `src/backend/internal/server/organization_app_audience_test.go`.
