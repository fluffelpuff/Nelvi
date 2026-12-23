[English](NSERVICE-ADMINISTRATION.md) · **Deutsch** · [简体中文](NSERVICE-ADMINISTRATION.zh-CN.md)

# Nelvi 1.0.0 – NService-Verwaltung

NService wird zentral über das vorhandene **Admin Center** verwaltet. Die Hintergrundverwaltung (`nelvi.background`) dient ausschließlich der Beobachtung von Aktivitäten, Laufzeitstatus, Health und Worker-Aktivitäten. Sie enthält keine administrativen NService-Steuerungsaktionen und besitzt keine `nelvi.platform.manage`-App-Berechtigung.

## Admin Center

Der NService-Bereich wird Plattformadministratoren im Admin Center angezeigt. Er verwendet die vorhandenen Core- und NAR-Schnittstellen:

- `nar.artifacts.install` und den bestehenden NAR Store für Installation und Updates von `.nservice`-Artefakten;
- `nar.installations.enable`, `nar.installations.disable`, `nar.installations.rollback` und `nar.installations.uninstall` für den Paket-Lifecycle;
- `organizations.bundles.assign` und `organizations.bundles.unassign` für Organisationszuordnungen;
- `nar.services.start`, `nar.services.stop` und `nar.services.restart` für Serviceinstanzen;
- `nar.services.inspect` und `nar.services.logs` für Diagnose;
- `nar.services.config.get` und `nar.services.config.set` für die vorhandene typisierte Service-Konfiguration;
- `nar.services.secrets.bindings`, `nar.services.secrets.bind` und `secrets.list` für deklarierte organisationsbezogene Secret-Aliase.

Es werden keine zusätzlichen Service-Stores, Konfigurationssysteme, Secret-Speicher, RPC-Transporte oder Dateisysteme eingeführt.

## Organisationszugriff

Plattformadministratoren können Serviceinstanzen und deren Konfiguration organisationsübergreifend verwalten. Die Organisationszuordnung eines Service-Bundles erfolgt weiterhin über den bestehenden Organization-Bundle-Mechanismus. Ein Service kann nur in einer Organisation gestartet werden, der sein Bundle zugeordnet und aktiviert ist.

Normale Organisationsadministratoren bleiben auf ihren bestehenden Organisationszweig beschränkt. Die organisationsübergreifende Secret-Auflistung über `secrets.list` ist ausschließlich Plattformadministratoren erlaubt und liefert weiterhin nur Secret-Metadaten, niemals Secret-Werte.

## Hintergrundverwaltung

`nelvi.background` zeigt Service-Aktivitäten und Statusinformationen an. Start, Stop, Neustart, Paketinstallation, Konfiguration, Secret-Zuordnung, Updates und Rollbacks werden ausschließlich im Admin Center ausgeführt.

## Dauerhafter Start- und Stopp-Wunsch

Der Service-Runtime-Manager unterscheidet zwischen dem aktuellen Containerzustand (`state`)
und dem administrativ gewünschten Zustand (`desiredState`). Der gewünschte Zustand ist
entweder `running` oder `stopped` und wird durch die bestehende Core-Status-API
zurückgegeben.

Ein administrativer Stopp wird im **bestehenden Core-Settings-Store** dauerhaft
hinterlegt. Dadurch wird ein automatisch gestarteter Organisationsservice nach
einem Core-Neustart **nicht** unbeabsichtigt reaktiviert. Nur die explizite
administrative Aktion Start oder Neustart hebt den Stopp wieder auf.
Automatische App-Abhängigkeitsstarts und der Reconciliation-Zyklus respektieren
den administrativ gestoppten Zustand.

Wenn ein Stop während eines Deployments erfolgt, wird das laufende Deployment
abgebrochen, der Service-Token sofort ungültig und die abschließende
Container-Stop-Operation hinter das eventuell noch auslaufende Deployment
serialisiert. Die Docker-Runtime verwendet weiterhin die bestehenden
Graceful-Stop-Mechanismen. Der Core stoppt beim regulären eigenen Neustart
nicht sämtliche weiterlaufenden Docker-Container; deren gewünschte Zustände
werden beim erneuten Start reconciled.

Diese Umsetzung benötigt keine separate NService-Datenbank oder einen zweiten
Lifecycle-Manager. Die tatsächliche Docker-Isolation ist weiterhin in einer
realen Zielinstallation zu prüfen.

## Referenzservices

Die neuen Quellprojekte unter `src/examples/nservice/{profile,documents,workflow}` sind vollständige NDK-Projekte. Sie demonstrieren organisationsbezogene Konfiguration und Secret-Bindung, den vorhandenen File Service mit Transfer-Tickets, Core-vermitteltes Service-RPC, Notifications, Events sowie einen über die bestehende PHP-NAR-Worker-Runtime verarbeiteten Beispieljob. Die Projekte sind nicht automatisch installiert. Die erzeugten Referenz-Artefakte sind unsigniert und müssen vor einer vertrauensbasierten Installation mit NDK signiert werden. Die Steuerung erfolgt ausschließlich im Admin Center; `nelvi.background` bleibt lesend.
