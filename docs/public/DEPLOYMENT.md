# Nelvi 1.0.0 – Bereitstellung und Betrieb

Nelvi besteht aus einem Go-Core, einem File Service, einem Angular-Frontend, PostgreSQL, Redis und einem S3-kompatiblen Objektspeicher. Der Host Manager richtet die verwaltete Laufzeit ein. Compose-Dateien sind interne Build- und Runtime-Verträge, kein alternativer Installationsweg. Ein erfolgreicher Quellcode-Test, NDK-Build oder Container-Build ist noch kein produktiver Freigabenachweis.

## Betriebsdokumentation

| Thema | Anleitung |
| --- | --- |
| Start und lokale Installation | [Installation](INSTALLATION.md) |
| Umgebungsvariablen und Zugangsdaten | [Konfiguration](CONFIGURATION.md) |
| Logs, Diagnose und Wartung | [Betrieb](OPERATIONS.md) |
| Zugriffsgrenzen und Härtung | [Sicherheit](SECURITY.md) |
| Daten sichern und wiederherstellen | [Backup und Wiederherstellung](BACKUP-RESTORE.md) |

Vor einem öffentlichen Betrieb sämtliche Beispielpasswörter ersetzen, externes TLS und Netzwerkgrenzen einrichten, Datenwiederherstellung in einer Testumgebung prüfen und die [Release-Freigabe](RELEASE.md) abarbeiten.
