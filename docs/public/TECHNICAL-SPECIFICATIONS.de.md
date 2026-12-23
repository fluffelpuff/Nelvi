[English](TECHNICAL-SPECIFICATIONS.md) · **Deutsch** · [简体中文](TECHNICAL-SPECIFICATIONS.zh-CN.md)

# Nelvi 1.0.0 – Technische Schnittstellen

Die folgenden Dokumente sind die **maßgebliche öffentliche technische Dokumentation für Nelvi 1.0.0**. Sie beschreiben implementierte Schnittstellen, keine zukünftigen Funktionen. Änderungen an den maschinenprüfbaren Katalogen werden durch den Dokumentations-Contract erkannt.

| Thema | Spezifikation |
| --- | --- |
| Paketformat, Quellmanifest und Build | [NAR und NDK](NAR.de.md) |
| Oberfläche und Logik der Apps | [Nexa](NEXA.de.md) |
| Core-RPC, App-Aufrufbarkeit und Fehler | [App-API](APP-API.de.md) |
| Hierarchische Mandantenzuordnung | [Organisationen](ORGANIZATIONS.de.md) |
| Berechtigungen und Sicherheitsgrenzen | [Berechtigungen](PERMISSIONS.de.md) |

## Gültigkeitsgrenzen

- Dokumentierte Funktionsnamen garantieren **keine** individuelle Berechtigung. Der Server prüft jede Anfrage im konkreten Benutzer-, App- und Organisationskontext.
- Ein erfolgreich gebautes oder syntaktisch validiertes Paket ist noch kein Nachweis für fehlerfreien Fensterstart oder die vollständige Ausführung aller Handler.
- NDK-Quellmanifest (`app.json`), Binärartefakt (NAR) und Nexa-Programm sind drei verschiedene Schichten; ihre Felder dürfen nicht vermischt werden.
- Bestehende technische Dokumente außerhalb des öffentlichen Bereichs sind Quellmaterial für die Prüfung, aber **nicht die zugesicherte 1.0.0-Schnittstelle**.

Diese Dokumentation ist weiterhin ein Freigabeentwurf; die endgültige Veröffentlichung setzt die Prüfungen unter [Release-Freigabe](RELEASE.de.md) voraus.
