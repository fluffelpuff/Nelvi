[English](RELEASE.md) · **Deutsch** · [简体中文](RELEASE.zh-CN.md)

# Nelvi 1.0.0 – Release-Freigabe

Dieses Dokument definiert die Anforderungen für die spätere Veröffentlichung von Nelvi 1.0.0. Es ist noch **keine Freigabebestätigung**.

## Beta 1

Beta 1 ist eine Stabilitätsausgabe. Im Mittelpunkt stehen der Grundbetrieb und die mitgelieferten Apps: Installation und Update über `nelvi.sh`, Anmeldung, Organisationen, Benutzer, Dateien, Einstellungen, Admin Center, App-Installation und Compose.

- Die Native Linux Runtime und ihr grafischer Zugang über VNC gehören nicht zum Umfang von Beta 1. Die Runtime bleibt experimentell und ist bei einer neuen Installation ausgeschaltet; nur eine ausdrückliche Einstellung in der Host-Konfiguration schaltet sie ein, und ein Update behält diese Einstellung bei. Für eingeschaltete Native-Funktionen gibt es in Beta 1 keine Stabilitätszusage.
- Die Weiterentwicklung der Native Linux Runtime und von VNC beginnt nach Beta 1.

## Technische Nachweise

- Vollständige Frontend- und Backend-Tests erfolgreich ausführen.
- Angular-Produktionsbuild und die tatsächlichen Docker-Images erfolgreich erstellen.
- Den gesamten Stack in einer kontrollierten Integrationsumgebung starten und Kernfunktionen testen.
- NAR-Paketinstallation, Organisationsfreigaben, App-Start und App-Diagnose Ende-zu-Ende prüfen.
- NDK-Builds und App-Beispiele prüfen; plattformspezifische Laufzeittests von reiner Cross-Kompilierung unterscheiden.
- Betriebskonfiguration, Backup, Restore, Zugangsdaten und Sicherheitsannahmen prüfen.

## Verbindliche Integrationsprüfung

Die Build- und Integrationstests in `.github/workflows/nelvi-integration-gate.yml` sind vor einer Veröffentlichung auszuführen. Sie erstellen die Produktionsfassung des Angular-Frontends, prüfen den Go-Core und das NDK, bauen den Compose-Stack und prüfen HTTP-Bereitschaft, WebSocket-Handshake und die Abschirmung interner Endpunkte. Die produktiven Secret-Anforderungen werden separat gegen die Compose-Konfiguration kontrolliert.

Ein nicht ausgeführter, wegen fehlender Abhängigkeiten blockierter oder fehlgeschlagener Test darf nicht als bestanden gelten. Ein erfolgreicher CI-Build allein ersetzt weder Browser- und Benutzerabläufe noch einen getesteten Restore mit PostgreSQL und dem Objekt-Store.

## Dokumentation

- Architektur, NAR, Nexa, öffentliche APIs und Berechtigungen gegen den Code abgleichen.
- [Installation](INSTALLATION.de.md), [Konfiguration](CONFIGURATION.de.md), [Betrieb](OPERATIONS.de.md), [Sicherheit](SECURITY.de.md) und [Backup/Wiederherstellung](BACKUP-RESTORE.de.md) anhand realer Umgebungen und gegen den dokumentierten Code prüfen.
- Einen Restore inklusive getrennt gesichertem Secrets-Schlüssel und Prüfung des Betriebs nach Wiederanlauf nachweisen.
- Alte Entwicklungsnotizen und interne Testkennungen aus der öffentlichen Dokumentation ausschließen.
- Den Dokumentations-Contract einschließlich aller lokalen Links erfolgreich ausführen.

Ein Prüfschritt darf erst als bestanden ausgewiesen werden, nachdem er in der relevanten Umgebung tatsächlich durchgeführt wurde.
