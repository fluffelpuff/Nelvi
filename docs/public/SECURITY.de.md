[English](SECURITY.md) · **Deutsch** · [简体中文](SECURITY.zh-CN.md)

# Nelvi 1.0.0 – Sicherheit und Betriebsgrenzen

Dieses Dokument ist eine Betreiber-Checkliste, **keine** Zusage allgemeiner Sicherheits-, Datenschutz- oder Zertifizierungskonformität.

## Grenzen und Berechtigungen

- Der Core prüft App-Aufrufe und Berechtigungen serverseitig im Benutzer-, App- und Organisationskontext; eine installierte App erhält nicht automatisch Zugriff auf alle Daten. Details: [Berechtigungen](PERMISSIONS.de.md).
- Admin-Installation, Paketvalidierung, Signaturprüfung, Publisher-Vertrauen und Organisationsfreigabe sind getrennte Entscheidungen. Eine kryptografisch gültige Signatur allein ist kein Vertrauensnachweis.
- Apps laufen in der virtuellen Maschine von Nexa; sie ist keine Node.js- oder Browser-Laufzeit. Nur dokumentierte APIs einsetzen.
- Technische Administratoren in einer Kundenorganisation erhalten **keinen** systemweiten Zugriff auf Instanzeinstellungen und System-Secrets. Diese Operationen sind Plattformadministratoren mit Home-Organisation am Nelvi-Root vorbehalten.
- Benutzerbezogene Einstellungen anderer Identitäten sind nur bei tatsächlicher Berechtigung **und** innerhalb des zugewiesenen Organisationsbaums erreichbar. Gemischte Einstellungsanforderungen werden vor Änderungen auf alle notwendigen Berechtigungen geprüft.
- Die technischen Nelvi-Systemgruppen sind keine Organisationsgruppen; sie dürfen nicht über eine Organisationszuordnung delegiert werden. Alte Gruppen mit Wildcard (`*`) können darüber keine Plattformrechte vergeben.

## Betreiberpflichten vor Netzwerkfreigabe

1. Alle Entwicklungswerte aus `.env.example` bzw. Compose-Fallbacks durch eigene lange Geheimnisse ersetzen; Zugangsdaten niemals im Repository oder Client hinterlegen.
2. Externe Anbindung über geeignetes TLS, Reverse-Proxy und Netzsegmentierung absichern. Datenbank, Redis, Objekt-Store und interne Dienst-APIs dürfen nicht unnötig öffentlich erreichbar sein.
3. `NELVI_PUBLIC_ORIGIN` und `NELVI_WS_ALLOWED_ORIGINS` auf tatsächliche vertrauenswürdige Origins beschränken; Origin-Verhalten für verwendete Clients testen.
4. `NELVI_SECRETS_MASTER_KEY` bzw. die entsprechende Datei getrennt von den Datenvolumes geschützt sichern. Bei Verlust sind verschlüsselte Secrets ggf. nicht wiederherstellbar.
5. Logs und Metriken vor unzulässiger Offenlegung schützen; Zugang zu Metriken nur für berechtigte Systeme bereitstellen.
6. Rollen und Organisationshierarchie mit negativen Zugriffstests überprüfen, bevor Kundendaten eingebracht werden.
7. Updates und Sicherungen inklusive Wiederherstellung regelmäßig erproben; öffentliche Freigabe erst nach Ende-zu-Ende-Tests.

## nservice-Container und Netzwerkgrenzen

Jede `.nservice`-Containerinstanz wird vom separaten `nelvi-service-controller` verwaltet und erhält ein eigenes internes Docker-Netzwerk, das nur sie selbst und den Core enthält. Servicecontainer erhalten keine Controller-Verbindung, keine gemeinsam genutzten Service-Netzwerke, keine veröffentlichten Ports, keinen Docker-Socket und keine Host-Mounts. Der Core routet nicht zwischen seinen Netzwerkschnittstellen. Externe Netzwerkaufrufe über `network.request` sind für Services und ihre Worker gesperrt; der Core darf nicht als Internet-Proxy verwendet werden.

Der Servicecontroller besitzt über den ausgewählten Docker-Socket weitreichende Verwaltungsrechte für genau diesen Docker-Daemon. Der eingebundene `docker.sock` muss zum bewusst ausgewählten Engine gehören; der Controller darf nicht versehentlich auf einen anderen Docker-Daemon zeigen. Core und NService-Container müssen auf demselben Docker Engine laufen, da der Controller Core-Container und Service-Netzwerke innerhalb dieses Engines verwaltet. Für Produktivinstallationen wird eine dedizierte Docker-Engine empfohlen; deren Bereitstellung ist installationsabhängig und kann direkt auf einem Host, in einer VM oder in einem LXC erfolgen. Fedora und LXC sind keine Produktvoraussetzung. Der Controller erhält ausschließlich den Socket des bewusst ausgewählten Engines. `NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID` pinnt in der Produktionskonfiguration dessen erwartete Daemon-ID; ein abweichender Daemon oder Docker Engine vor Version 28 führt zu einem nicht bereiten Controller (`/readyz` = HTTP 503). Der Daemon-ID-Pin ersetzt keine reale Prüfung der Host-, Kernel- und Netzwerkgrenzen.

Der Controller muss privat bleiben, darf keinen Host-Port veröffentlichen und benötigt ein eigenes zufälliges `NELVI_SERVICE_CONTROLLER_TOKEN`. Servicecontainer erhalten davon unabhängig nur ein zufälliges, kurzlebig verwaltetes Instanz-Token für den eingeschränkten Core-Host-Call-Endpunkt. Freigegebene Runtime-Basisimages müssen Administratoren lokal bereitstellen; der Controller führt keine `docker pull`-Operationen aus.

## Docker-Zugriff des Metrics-Agent

Der optionale `nelvi-metrics-agent` erreicht Docker über den privaten Read-Proxy. Dessen Socket-Pfad wird auf dem Host des ausgewählten Docker-Daemons aufgelöst. Der Socket muss zu genau dem Engine gehören, das für diese Nelvi-Installation vorgesehen ist. Die Mount-Option `:ro` beschränkt **nicht** die Autorität eines Docker-API-Sockets zuverlässig auf lesende Operationen; der Read-Proxy bleibt deshalb eine privilegierte Komponente und muss privat bleiben. Auch ein `:ro`-Mount ist keine Docker-API-Berechtigungsprüfung.

## Backups und Geheimnisse

Das `.nelvi-backup`-Format enthält gespeicherte Daten und verschlüsselte Secrets, **nicht** den Secrets-Master-Key. Den Schlüssel separat und geschützt sichern; Backup-Verschlüsselung auf Transport- und Speicherebene und Berechtigungen organisatorisch sicherstellen. Der Verlust des Backups oder Schlüssels kann nicht allein durch eine signierte NAPP kompensiert werden.

Weitere Details: [Konfiguration](CONFIGURATION.de.md), [Backup und Wiederherstellung](BACKUP-RESTORE.de.md), [Release-Freigabe](RELEASE.de.md).
