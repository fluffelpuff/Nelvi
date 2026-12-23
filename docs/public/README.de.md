[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Nelvi 1.0.0

Dies ist der **öffentliche Dokumentationsentwurf für Nelvi 1.0.0**. Die Veröffentlichung wird erst freigegeben, wenn die Prüfpunkte unter [Release-Freigabe](RELEASE.de.md) erfüllt sind. Ein Dokumentationsentwurf ist keine Aussage darüber, dass die Software bereits produktionsfreigegeben wurde.

Nelvi ist eine browserbasierte Desktop- und Anwendungsplattform mit einem Go-Core, einem Angular-Frontend und einer eigenen App-Laufzeit. Anwendungen werden über das Nelvi-App-Paketformat installiert und durch die Plattform verwaltet.

## Einstieg

- [Architektur](ARCHITECTURE.de.md) – Komponenten und Verantwortlichkeiten
- [Workspace-Anzeigemodi](WORKSPACE.de.md) – Desktop, Single App View, mobile Launcher-Darstellung und Touch-Bedienung
- [Technische Schnittstellen](TECHNICAL-SPECIFICATIONS.de.md) – NAR, Nexa, App-API, Organisationen und Berechtigungen
- [Verbindlicher Desktop-UX-Standard](DESKTOP-UX.de.md) – einheitliche Regeln für Desktop-Apps, Dialoge, Listen und Verwaltung
- [App-Entwicklung mit dem NDK](DEVELOPMENT.de.md) – eigene Apps erstellen und bauen
- [NService-Entwicklung mit dem NDK](NSERVICE-DEVELOPMENT.de.md) – Backend-Services erstellen, SDK verwenden und .nservice-Artefakte bauen
- [Installation und Betrieb](DEPLOYMENT.de.md) – Betriebsübersicht und vertiefende Anleitungen
- [Lokale Installation](INSTALLATION.de.md) – Docker Compose und Erststart
- [Konfiguration](CONFIGURATION.de.md) – Variablen, Passwörter und Secrets
- [Betrieb und Diagnose](OPERATIONS.de.md) – Logs, Fehlerbilder und Wartung
- [Sicherheit](SECURITY.de.md) – Bedrohungsgrenzen und Betreiberpflichten
- [Backup und Wiederherstellung](BACKUP-RESTORE.de.md) – geprüfter CLI-Befehlssatz und Wiederanlauf
- [Dokumentations- und Versionsregeln](VERSIONING.de.md) – öffentlicher Versionsstandard
- [Release-Freigabe](RELEASE.de.md) – notwendige Prüfungen vor Veröffentlichung

## Dokumentationsstatus

Diese Seiten sind die neue Grundlage für die spätere öffentliche Dokumentation. Die technischen Spezifikationen zu NAR, Nexa, App-API, Organisationen und Berechtigungen wurden anhand der Quellcode-Schnittstellen konsolidiert. Installations-, Konfigurations-, Sicherheits- und Betriebsanleitungen werden anhand des Quellcodes gepflegt; ihre praktische Einsatzfähigkeit muss vor einer Veröffentlichung in einer echten Betriebsumgebung bestätigt werden. Nicht dokumentierte Funktionen dürfen nicht als zugesicherte öffentliche API behandelt werden.
