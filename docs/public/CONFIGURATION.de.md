[English](CONFIGURATION.md) · **Deutsch** · [简体中文](CONFIGURATION.zh-CN.md)

# Nelvi 1.0.0 – Konfiguration

Nelvi liest Umgebungsvariablen. Die `.env.example` ist ein **Entwicklungsbeispiel**, kein Safe-Default für öffentliche Instanzen. Bei `compose.yml` existieren zusätzliche Entwicklungs-Fallbacks; `docker/compose.production.yml` fordert für wichtige Geheimnisse explizite Werte an.

## Wichtige Variablen und Zuständigkeiten

| Bereich | Variablen | Hinweis |
| --- | --- | --- |
| Öffentlicher Zugriff | `NELVI_HTTP_PORT`, `NELVI_SERVER_URL`, `NELVI_PUBLIC_ORIGIN` | Server-URL/Origin konsistent zum externen Endpunkt konfigurieren. |
| PostgreSQL | `NELVI_POSTGRES_PASSWORD`, `NELVI_POSTGRES_DSN`, `NELVI_PERSISTENCE_BACKEND` | Zugangsdaten nicht in Versionskontrolle hinterlegen. |
| Redis | `NELVI_REDIS_URL`, `NELVI_EVENT_BUS_BACKEND`, `NELVI_JOB_QUEUE_BACKEND`, `NELVI_LOCK_BACKEND` | Redis dient der Ereignis-/Jobverarbeitung, nicht als alleinige Sicherungsquelle. |
| S3-Objektspeicher | `NELVI_S3_ENDPOINT`, `NELVI_S3_BUCKET`, `NELVI_S3_ACCESS_KEY`, `NELVI_S3_SECRET_KEY`, `NELVI_BLOB_BACKEND` | Blob-Zugriff und Volume-Persistenz sicherstellen. |
| Core-/Dienstauthentisierung | `NELVI_SERVICE_TOKEN`, `NELVI_SERVICE_TOKEN_FILE` | Interner Token, niemals an Clients verteilen. Die mitgelieferten Compose-Dateien nutzen den direkten Wert. |
| Secrets | `NELVI_SECRETS_MASTER_KEY`, `NELVI_SECRETS_MASTER_KEY_FILE` | Schlüssel muss separat und wiederherstellbar verwahrt werden; ein leerer Wert sperrt Secret-Funktionen. |
| Erste Einrichtung | `NELVI_BOOTSTRAP_USER`, `NELVI_BOOTSTRAP_PASSWORD`, `NELVI_BOOTSTRAP_PASSWORD_FILE` | Nur bewusst für unbeaufsichtigte Ersteinrichtung setzen. |
| Browser-Sicherheit | `NELVI_WS_ALLOWED_ORIGINS`, `NELVI_WS_ALLOW_MISSING_ORIGIN` | Origins explizit einschränken; fehlende Origin nur bewusst zulassen. |
| Metriken | `NELVI_METRICS_ENABLED`, `NELVI_METRICS_TOKEN` | Monitoring-Zugang separat absichern. |
| Managed Apps | `NELVI_MANAGED_ARTIFACTS`, `NELVI_NAR_STORE_DIR` | Deployment-gemanagte Pakete unterliegen gesonderten Verwaltungsregeln. |
| Backup | `NELVI_BACKUP_DIR`, `NELVI_SAFE_MODE`, `NELVI_RECOVERY_MODE` | Wiederherstellung ist ein Offline-Vorgang. |
| Workspace-Sitzungen | `NELVI_WS_HEARTBEAT_INTERVAL`, `NELVI_WS_HEARTBEAT_TIMEOUT`, `NELVI_WORKSPACE_LEASE_TTL`, `NELVI_WORKSPACE_LEASE_RENEW_BEFORE`, `NELVI_WORKSPACE_RECOVERY_RETENTION` | Standard: Heartbeat 30 Sekunden, WebSocket-Timeout 90 Sekunden, Sperre 120 Sekunden, Wiederherstellung 24 Stunden. |

## Prüfung der verwalteten Instanz

```sh
./nelvi.sh runtime audit --instance ID --json
```

Compose-Dateien sind interne Runtime-Verträge. Keine direkte Bereitstellung auf der Host-Engine. Konfiguration und Zugangsdaten nicht in öffentliche Logs oder Tickets kopieren.

## Passwort- und Schlüsselwechsel

Zugangsdatenwechsel koordiniert bei allen betroffenen Services durchführen. Das Secrets-Master-Key-Material **nicht** unbedacht austauschen: Bereits verschlüsselte Secrets sind an den bisherigen Schlüssel gebunden. Vor Änderungen Backup, Restore-Test und eine dokumentierte Rückfallmöglichkeit vorsehen.

Siehe [Sicherheit](SECURITY.de.md), [Backup und Wiederherstellung](BACKUP-RESTORE.de.md) und [Betrieb](OPERATIONS.de.md).

## Lebenszyklus von Workspace-Sitzungen

Ein Workspace und die Anmeldesitzung sind unterschiedliche Objekte. Nelvi nutzt serverseitig eine zeitlich begrenzte Workspace-Sperre (Lease). Der WebSocket-Heartbeat läuft standardmäßig alle 30 Sekunden; die Workspace-Sperre endet **120 Sekunden nach ihrer letzten erfolgreichen Erneuerung**, wenn keine weiteren Heartbeat-Bestätigungen eingehen. Eine kurze Unterbrechung kann innerhalb der noch gültigen Sperre ohne Besitzerwechsel überbrückt werden. Nach ihrem Ablauf darf ein anderer Client die Sitzung übernehmen; dabei wird eine neue Sperrgeneration vergeben und ein alter Client kann keine Recovery-Änderungen mehr schreiben.

Der Core führt beim Start und im Normalbetrieb alle 30 Sekunden eine Wartung aus. Er setzt abgelaufene aktive Sitzungen auf `SUSPENDED` und entfernt nicht mehr gehaltene Wiederherstellungspunkte nach **24 Stunden ohne Aktualisierung** einschließlich der zugehörigen Provider-Daten. Noch aktive Sperren werden nicht gelöscht. Die Wiederherstellungsliste blendet zu alte Einträge bereits vor dem nächsten Wartungslauf aus.

Die Standardwerte lassen sich über die genannten Umgebungsvariablen als Go-Duration (`30s`, `2m`, `24h`) anpassen. Jeder bestätigte Heartbeat erneuert die serverseitige Sperre um weitere 120 Sekunden. Das Zeitlimit läuft damit ab dem letzten **erfolgreichen Heartbeat** und nicht ab dem letzten sichtbaren Benutzerklick. Änderungen an der Aufbewahrungsdauer sollten mit Datenschutz- und Backup-Anforderungen abgestimmt werden. Ein Backup kann ältere Wiederherstellungsinformationen weiterhin enthalten.

**Verbindungsverhalten.** Der Workspace wertet jede Nachricht des Cores als Lebenszeichen. Bleibt die Verbindung länger als das Heartbeat-Zeitlimit still, etwa nach Ruhezustand oder Netzwechsel, verwirft der Client sie selbst und verbindet sich neu. Kommt das Netz zurück oder wird ein Tab wieder sichtbar, prüft er sofort, statt die Wartezeit abzuwarten. Neue Verbindungen folgen einem exponentiellen Backoff von 0,5 bis 15 Sekunden mit Zufallsanteil. Offene Anfragen schlagen bei einem Verbindungsverlust mit einem wiederholbaren Fehler fehl und werden nicht automatisch erneut gesendet. Der Core erwartet das `hello` innerhalb von 15 Sekunden nach dem Verbindungsaufbau. Beim Herunterfahren nimmt er keine neuen WebSocket-Verbindungen mehr an (HTTP 503) und schließt bestehende mit Code 1001, damit die Clients sofort neu verbinden.
