[English](OPERATIONS.md) · **Deutsch** · [简体中文](OPERATIONS.zh-CN.md)

# Nelvi 1.0.0 – Betrieb und Fehlerdiagnose

Die folgenden Befehle verwenden den verwalteten Host Manager.

## Laufenden Stack prüfen

```sh
./nelvi.sh instances status --json
./nelvi.sh runtime audit --instance demo --json
```

Die verwaltete Instanz enthält `nelvi-core`, `nelvi-file-service` und `nelvi-frontend`. Ihre Logs und Gesundheitszustände gehören zur geprüften inneren Engine, nicht zur äußeren Docker Engine.

Ergänzend die tatsächlichen Gesundheitsendpunkte und Funktionen testen; `/health/ready` ist vom Core vorgesehen, aber die Endpunkt-Erreichbarkeit hängt von der Netzwerk-/Proxy-Konfiguration ab. Ein laufender Prozess alleine bedeutet nicht, dass Datenbank, Redis oder Objektzugriff funktionieren.

## Häufige Fehlerbilder

| Fehlerbild | Erste Prüfung | Nächster Schritt |
| --- | --- | --- |
| Frontend-Build scheitert | Exakte Fehlzeile im `nelvi-frontend`-Build, fehlende Quelldatei oder npm-Abhängigkeit | Den echten Frontend-Docker-Build reparieren, nicht per zusätzlichem Backend-COPY umgehen. |
| Anmeldung nicht möglich | Core-Logs, Persistenz, Bootstrap-Konfiguration, Browser-Origin | Administrator- und Sessionkontext prüfen. |
| App erscheint nicht | Installationsstatus, Organisationszuweisung, App-Diagnose, Benutzerberechtigungen | Laufzeit-/Katalogfehler separat prüfen. |
| Dateiübertragung schlägt fehl | File-Service-Logs, Objekt-Store und PostgreSQL | Service-Token, Bucket, Zugangsdaten und Netzwerk prüfen. |
| Hohe CPU-Last | Core-, Redis- und Metrics-Agent-Logs sowie Container-Ressourcen | Erst Messung und reproduzierbares Lastprofil, dann Optimierung. |

## Datenhaltung

Die Instanz enthält persistente Volumes für PostgreSQL, Redis, Objekt-Store, Nelvi-Daten und Bundles. Container und Datenvolumes dürfen nicht als Routine-Reparatur gelöscht werden.

Für Datensicherung das unterstützte Backup-Format `.nelvi-backup` verwenden und Backup-Dateien zusätzlich außerhalb der betroffenen Docker-Volumes sichern. Das Zurückspielen erfordert angehaltene Core-Instanzen. Siehe [Backup und Wiederherstellung](BACKUP-RESTORE.de.md).

## Änderungen sicher ausrollen

Vor einem Versionswechsel: Daten-/Schlüsselsicherung prüfen, Image-/Konfigurationsstand dokumentieren, Wartungsfenster wählen, neuen Stack testen und Wiederanlauf sowie kritische App-Flows überprüfen. Die Tests in der [Release-Freigabe](RELEASE.de.md) sind nicht durch reine Docker-Build-Erfolge ersetzbar.

## Workspace-Sitzungen prüfen

Unterbrochene Verbindungen dürfen nicht dauerhaft einen Workspace blockieren. Nach 120 Sekunden ohne erfolgreiche Lease-Erneuerung wird die Sperre ungültig. Der Core setzt verwaiste Sitzungen beim Start und anschließend regelmäßig auf `SUSPENDED`. Die Fensterzustände bleiben höchstens 24 Stunden seit der letzten Aktualisierung wiederherstellbar. Danach löscht die Wartung Sitzung, Provider-Stände und Mutationsverlauf. Die Authentifizierung wird davon unabhängig verwaltet.

Bei einer vermeintlich gesperrten Sitzung zuerst prüfen, ob der ursprüngliche Browser-Client noch erreichbar ist. Falls nicht, bis zum Lease-Ende warten, die Anmeldeseite neu laden und die Wiederherstellungsoption erneut abrufen. Fehler der automatischen Bereinigung werden im Core-Log als `workspace.lifecycle_cleanup_failed` erfasst. Die Metrik `nelvi_workspace_lifecycle_total` zählt Übergänge zu `SUSPENDED` und entfernte Sessions.

## Skalierungs- und Lastprüfung

Die Organisationsauflistung verwendet einen **anfragegebundenen Hierarchieindex**. Dieser berechnet erreichbare Unterorganisationen und Sortierschlüssel einmal statt durch wiederholte vollständige Baumdurchläufe. Der Index speichert **keine Benutzerberechtigungen** und wird nicht über Anfragen hinweg behalten; Änderungen an Organisationszuordnungen gelten daher ohne Cache-Invalidierung bei der nächsten Anfrage. Gesperrte oder nicht zugeordnete Organisationen werden weiterhin nach den bestehenden Core-Regeln behandelt.

Mit Go lassen sich die Abfragepfade reproduzierbar auf demselben Rechner messen:

```sh
go test -C src/backend ./internal/store -run '^TestOrganizationIndex' -count=1
go test -C src/backend ./internal/store -run '^$' -bench '^BenchmarkOrganizationList$' -benchtime=100ms -count=1
```

Die Benchmarks nutzen synthetische Organisationshierarchien; diese Laufzeiten sind **keine** Aussagen über vollständige Benutzer-Anmeldungen, HTTP-Latenzen oder reale Mandantenlast.

Bei einem bereits lokal gestarteten Nelvi-Stack kann ein **begrenzter, nur auf `127.0.0.1` arbeitender** HTTP-/WebSocket-Test ausgeführt werden:

```sh
python3 src/tools/measure-compose-load.py --port 18080 --http-requests 160 --ws-connections 24 --concurrency 8 --report compose-load-report.json
```

In der isolierten CI erfasst der innere Docker-Probe-Adapter zusätzlich einen *einzelnen* `docker stats`-Schnappschuss. Ohne diesen Adapter kein `--project` verwenden. Die JSON-Ausgabe dokumentiert Anzahl, Fehlerrate, Durchsatz sowie p50/p95/p99 der erfolgreichen Probes. Der Prozess endet mit Exit-Code 1, sobald eine HTTP-Anfrage oder ein WebSocket-Upgrade fehlschlägt. Die HTTP-Probe fordert nur die Startseite an, die WebSocket-Probe prüft den Upgrade-Handshake; authentifizierte Benutzeraktionen, lang andauernde WebSocket-Sitzungen, Datenbank-Durchsatz und reale NAPP-Starts sind **nicht** Bestandteil dieses kleinen Lasttests. Ein erfolgreicher Lauf ist keine Kapazitätszertifizierung.

In der CI-Pipeline laufen dieselben begrenzten Prüfungen nach dem tatsächlichen Compose-Start. Die Berichte bleiben auch bei Fehlern als Artifacts erhalten. Für produktive Kapazitätsplanung sind längere, separat genehmigte Mehrbenutzer-Szenarien und Messungen der PostgreSQL-/Redis-Last notwendig.
