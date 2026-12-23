[English](PERMISSIONS.md) · **Deutsch** · [简体中文](PERMISSIONS.zh-CN.md)

# Nelvi 1.0.0 – Berechtigungen und Sicherheitsgrenzen

## Mehrere unabhängige Prüfungen

Für die Sichtbarkeit und Nutzung einer App sind **Paketstatus**, **Organisationsfreigabe/Zielgruppe**, **Benutzerberechtigungen** und die **Berechtigung der konkreten API-Operation** relevant. Diese Prüfungen sind nicht austauschbar. Die Installation eines Pakets ist weder seine organisationsweite Freigabe noch eine Erlaubnis, beliebige API-Aufrufe auszuführen.

- Das Manifest benennt die benötigten Permissions und optional eine `launchPermission` für Katalogsichtbarkeit/Start.
- Der Core definiert pro Methode `appCallable`, optionale statische `permissions` und gegebenenfalls `dynamicPermission`.
- Dynamische Methoden (beispielsweise `entities.*`, `files.*` und `settings.*`) prüfen Ressource und Mandantenkontext zusätzlich.
- Die Mandantengrenze bleibt auf die direkte Organisation und ihre erlaubten Nachkommen beschränkt. Ein global klingendes Management-Recht gibt keinen automatischen Zugriff auf andere Mandantenzweige.

## Service-Capabilities

`nelvi.services.invoke` ist eine deklarative Capability für Container-Services. Sie erlaubt ausschließlich Aufrufe der im eigenen `service.serviceDependencies`-Manifest freigegebenen API-Methoden über die bestehende NService-Host-Bridge. Der Core prüft zusätzlich die beidseitige API-Permission, Serviceversion, Organisationszuordnung und Laufzeitbereitschaft. Diese Capability ist keine Benutzerberechtigung und gewährt Apps oder angemeldeten Benutzern keinen zusätzlichen RPC-Zugriff.

## Paketvertrauen

NAR-Signaturen verwenden Ed25519. Die erfolgreiche kryptografische Signaturprüfung bedeutet **nicht**, dass der Aussteller von einer konkreten Nelvi-Installation als vertrauenswürdig eingestuft wird. Ein berechtigter Administrator muss Installations- und Vertrauensrichtlinien separat beachten.

## Nexa

Ein Programm erreicht nur die von Nelvi bereitgestellten Funktionen und Tags; Browser- und Node-APIs stehen nicht zur Verfügung. Diese Grenze ergänzt, aber ersetzt **nicht** die serverseitige Autorisierung.

## Diagnose und Freigabe

Das NDK validiert Paketstruktur und bestimmte Quelldaten. Die NAR-Installationsdiagnose prüft weitere Zustände, testet jedoch nicht sämtliche realen Laufzeitpfade. Vor produktivem Einsatz müssen Berechtigungen, Organisationswechsel, Startverhalten und Nebenwirkungen der App in einer Nelvi-Instanz geprüft werden.

Weitere Details stehen im [App-API-Katalog](APP-API.de.md), im [Organisationsmodell](ORGANIZATIONS.de.md) und in der [NAR-Spezifikation](NAR.de.md).
