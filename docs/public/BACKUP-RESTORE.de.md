[English](BACKUP-RESTORE.md) · **Deutsch** · [简体中文](BACKUP-RESTORE.zh-CN.md)

# Nelvi 1.0.0 – Backup und Wiederherstellung

Nelvi Core enthält eine eigene CLI für das Format `.nelvi-backup`. Diese Dokumentation beschreibt den **unterstützten Befehlssatz**, nicht automatisch einen geprüften Notfallwiederherstellungsplan für jede Installation.

## Inhalt und Grenzen

Ein Backup enthält den Nelvi-Persistenzzustand, referenzierte Blob-Objekte, installierte Bundle-Daten und Workspace-Recovery-Daten. Transiente Uploads, Redis-Streams und aktive Socket-/Lease-Zustände sind keine vollständigen Wiederherstellungsquellen. Der Secrets-Master-Key wird **nicht** in das Backup geschrieben und muss getrennt gesichert werden.

## Native Core-CLI

In einer Umgebung mit Zugriff auf die konfigurierte PostgreSQL-/Blob-Persistenz und Bundle-Daten:

```sh
nelvi backup create --out /sicherer-pfad/nelvi.nelvi-backup
nelvi backup verify /sicherer-pfad/nelvi.nelvi-backup
nelvi backup inspect /sicherer-pfad/nelvi.nelvi-backup
# Nur im dokumentierten Wartungsfenster, bei vollständig gestoppten Core-Instanzen:
nelvi backup restore /sicherer-pfad/nelvi.nelvi-backup
```

`verify` und `inspect` prüfen Archivintegrität und Metadaten. `restore` prüft das Archiv erneut vor dem Einspielen, ist aber keine Zusicherung, dass die gesamte Installation ohne weitere Infrastrukturmaßnahmen betriebsbereit ist.

## Vollständige Sicherung einer verwalteten Instanz

Der Host Manager sichert eine ganze Instanz: beide Volumes der DinD-Engine, ihr Image, Konfiguration und Zugangsdaten sowie das installierte Release. Die Instanz wird angehalten, solange ihre Daten kopiert werden, und danach wieder gestartet.

```sh
./nelvi.sh instances backup --instance ID --backup-dir /absoluter/neuer/ordner --confirm
./nelvi.sh instances backup-verify --backup-dir /absoluter/ordner
./nelvi.sh instances restore --backup-dir /absoluter/ordner --confirm
./nelvi.sh instances restore --backup-dir /absoluter/ordner --replace --confirm
```

Im Menü steht „Vollständige Sicherung erstellen“ bei den Instanzen und „Sicherung wiederherstellen“ auf der Startseite.

- Der Zielordner darf noch nicht existieren und muss außerhalb von `NELVI_HOME` liegen. Plane freien Speicher für die Volumes und das Engine-Image ein.
- Die Sicherung enthält **alle Zugangsdaten und Nutzerdaten unverschlüsselt**. Bewahre sie geschützt auf.
- Spiele nur Sicherungen aus vertrauenswürdiger Quelle ein; die wiederhergestellte Engine läuft privilegiert.
- Die Wiederherstellung behält den Instanznamen und benötigt dieselbe Prozessorarchitektur, freie Host-Ports und das entpackte Nelvi-Quellpaket.
- `--replace` löscht die vorhandene Instanz mit allen Daten, nachdem die Sicherung geprüft wurde.
- Wird eine Wiederherstellung unterbrochen, starte denselben Befehl erneut. Bis dahin ist die Instanz gesperrt.
- Beim ersten Mal wird ein kleines Hilfs-Image gebaut; dafür ist Netzzugang nötig.

Dieser Weg wurde bisher nicht auf einer echten Docker-Engine erprobt. Prüfe eine Wiederherstellung, bevor du dich darauf verlässt.

## Verwaltete Instanz: PostgreSQL-Export

Der Host Manager prüft die Identität der laufenden Instanz. Für den PostgreSQL-
Sicherungspfad stehen folgende Befehle bereit:

```sh
./nelvi.sh runtime audit --instance ID --json
./nelvi.sh upgrades backup-postgres --instance ID --confirm --json
./nelvi.sh upgrades backup-verify --instance ID --backup-dir /absolute/private/backup --json
```

Die PostgreSQL-Sicherung ist kein vollständiges `.nelvi-backup`. Für die Core-CLI
müssen die verifizierte innere Engine, die richtige Instanz und deren Mounts
feststehen. Eine Wiederherstellung erfordert ein gesondert abgestimmtes
Offline-Wartungsfenster; es gibt keinen direkten Host-Compose-Start oder
automatischen Restore. Archiv und Secrets-Key zusätzlich extern sichern.

## Schlüsselabgleich und Recovery

Der Restore vergleicht den gespeicherten Secrets-Key-Fingerprint mit dem aktuell konfigurierten Schlüssel. `--ignore-secrets-key` umgeht die Übereinstimmungsprüfung, **entschlüsselt** aber keine Secrets. Diese Option nur in ausdrücklich bewerteten Ausnahmefällen verwenden. `NELVI_SAFE_MODE=true` und `NELVI_RECOVERY_MODE=true` sind gesonderte Betriebsmodi; ein beschädigter Persistenzzustand muss weiterhin offline wiederhergestellt werden.

Regelmäßig testen: Archiv erzeugen, auf getrenntem Zielsystem verifizieren, tatsächliche Restore-Probe mit gleichwertiger Konfiguration und Schlüssel ausführen, Anmeldung und Datei-/App-Zugriffe prüfen. Siehe [Betrieb](OPERATIONS.de.md) und [Sicherheit](SECURITY.de.md).
