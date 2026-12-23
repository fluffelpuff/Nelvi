[English](INSTALLATION.md) · **Deutsch** · [简体中文](INSTALLATION.zh-CN.md)

# Nelvi 1.0.0 – Installation

Dieser Entwicklungsstand ist noch nicht für den Produktionsbetrieb freigegeben. Voraussetzungen: Docker mit Compose v2, ausreichend Speicher und freie lokale Ports.

## Installation

```sh
./nelvi.sh install
```

Nach der Sprachauswahl zeigt die Systemkonfiguration alle Installationsparameter in einem gemeinsamen Menü. Edition, Build-Modus, Instanzname, Organisation, Workspace-Adresse, verfügbare Host-Ports, Compose und Administrator-Erstellung lassen sich unabhängig bearbeiten und vor dem Start erneut ändern. Der Host Manager verwaltet die Runtime und erzeugt die benötigten Zugangsdaten. Die Option für öffentliches Compose-Publishing bleibt eine Produktfunktion.

Für einen ausdrücklich bestätigten nichtinteraktiven Aufbau:

```sh
./nelvi.sh install --instance demo --organization Demo --origin http://localhost:8080 --confirm --plain
```

### Basic im lokalen Netzwerk

Eine Basic-Installation benötigt keine registrierte oder verifizierte Workspace-Domain. Für den direkten HTTP-Zugang über das LAN wird die lokale IPv4-Adresse oder der Hostname mit explizitem Port angegeben, beispielsweise:

```sh
./nelvi.sh install --instance demo --organization Demo --edition basic --origin http://192.168.1.20:8080 --confirm --plain
```

Die Adresse muss an den eigenen Host angepasst werden. Bei einer Nicht-Loopback-HTTP-Adresse veröffentlicht der Host Manager den Workspace-Port an allen IPv4-Schnittstellen. `http://localhost:8080` beschränkt die Veröffentlichung dagegen auf Loopback. HTTPS-Zugänge verwenden weiterhin den vorhandenen TLS-Reverse-Proxy-Pfad. Keine automatische Domainregistrierung erfolgt in Basic. Eine zusätzlich verifizierte Workspace-Domain behält ihre Zugangsrichtlinie; Compose-Domains werden nicht als Workspace-Zugänge verwendet.

HTTP überträgt Anmeldedaten und Inhalte ohne TLS. Verwende HTTP nur in einem vertrauenswürdigen Netz und schränke den Port entsprechend ein. Externe Identitätsanbieter, PWA-Service-Worker außerhalb eines Secure Context und isolierte HTTPS-Systemoberflächen stehen bei unverschlüsseltem LAN-HTTP nicht zur Verfügung. IPv6-Direkt-Publishing ist in diesem DEV-Arbeitsstand noch nicht implementiert.

### Enterprise: Admin Workspace und Consumer Workspace

```sh
./nelvi.sh install --instance enterprise --organization Demo --edition enterprise --origin http://localhost:8080 --confirm --plain
```

Für neue Enterprise-Instanzen ist `--origin` die Adresse des Admin Workspace. Die Consumer-Veröffentlichung verwendet automatisch einen separaten freien Host-Port ab 8081, ausschließlich auf `127.0.0.1`. Bei Bedarf kann dieser Port mit `--consumer-port PORT` ausdrücklich festgelegt werden. Der Installer gibt den tatsächlichen Consumer-HTTPS-Upstream aus; er steht ebenfalls als `consumerHostPort` in der Instanzkonfiguration. Beide Ports führen zum selben Core, jedoch über unterschiedliche Listener. Eine Domain ist für die Ersteinrichtung nicht erforderlich.

Für öffentlichen Consumer-Zugang muss eine Workspace-Domain im Admin Center verifiziert und zugeordnet sein. Der bestehende externe HTTPS-Reverse-Proxy (siehe `deploy/workspace-tls.nginx.example.conf`) muss für diese Domain den **Consumer-Upstream**, nicht den Admin-Port, verwenden. Der Proxy muss TLS terminieren, den Host der verifizierten Domain erhalten und WebSocket-Upgrades weiterleiten. DNS, gültige Zertifikate und der externe Proxy sind Voraussetzungen für öffentlichen HTTPS-Betrieb; Nelvi stellt in diesem Arbeitsstand keine Zertifikate aus. Ohne diese Voraussetzungen bleibt der Consumer-Port ein lokaler Upstream, nicht ein öffentliches HTTP-Angebot.

Bestehende Enterprise-DEV-Instanzen werden nicht auf die neue Workspace-Architektur migriert. Neuinstallationen verwenden die getrennten Zugänge direkt. Reguläre Updates und spätere Editionswechsel bleiben Teil des gemeinsamen Host-Vertrags; die vollständige Rekonfiguration ist noch ausstehend.

### Host-Ports

Die TUI bietet die Portkonfiguration direkt in der Systemübersicht an. Der Workspace-/Admin-Port entspricht bei HTTP dem Port der Workspace-Adresse. Eine Änderung in der TUI aktualisiert diese Adresse. Bei HTTPS kann der lokale Upstream unabhängig vom externen HTTPS-Port gewählt werden. Nicht gesetzte Consumer-, Compose- und HTTPS-Upstream-Ports werden automatisch vergeben. Die ausgewählten Portnummern dürfen sich nicht überschneiden.

```sh
./nelvi.sh install --instance enterprise --organization Demo --edition enterprise --origin https://admin.example.com --workspace-port 9080 --consumer-port 9081 --compose --compose-port 9300 --confirm --plain
```

In diesem Beispiel bleiben alle drei lokalen Upstreams auf Loopback. Der Consumer-Port ist nur für Enterprise, der Compose-Port nur bei aktivem Compose zulässig. Explizite CLI-Ports akzeptieren 1–65535; für automatische Auswahl wird der jeweilige Parameter weggelassen. Für HTTP muss `--workspace-port` (falls angegeben) mit dem Port in `--origin` übereinstimmen. Portzuordnungen werden in der vorhandenen Instanzkonfiguration gespeichert und vor der Aktivierung gegen die tatsächlichen Docker-Bindings geprüft.

## Aktualisierung und Diagnose

```sh
./nelvi.sh update
./nelvi.sh instances status --json
./nelvi.sh runtime audit --instance demo --json
```

### Edition und Consumer-Port ändern

Der gemeinsame Updatepfad akzeptiert auch bei unveränderter Release-Version und unverändertem Build-Modus eine Änderung der Edition oder des Enterprise-Consumer-Ports:

```sh
./nelvi.sh update --plain --instances demo --edition enterprise --confirm
./nelvi.sh update --plain --instances demo --consumer-port 9081 --confirm
./nelvi.sh update --plain --instances demo --edition basic --confirm
```

Ein Wechsel zu Basic ist nur bei genau einer Root-Organisation zulässig. Der Consumer-Port bleibt bei unveränderter Enterprise-Edition erhalten, wenn er nicht ausdrücklich geändert wird. Bei einer tatsächlichen Änderung wird das bestehende Wartungs- und Recovery-Journal verwendet; unveränderte Konfigurationen lösen keinen neuen Wartungsvorgang aus. Der zuletzt erfolgreiche, tatsächlich andere Release-Artefaktstand bleibt als vorheriges Release geschützt. Die externe HTTPS-Weiterleitung muss zum tatsächlich veröffentlichten Consumer-Port passen. Die übrigen Netzwerkeinstellungen können ebenfalls im gemeinsamen Update-Menü geändert werden.

### Compose-Publishing aktivieren oder deaktivieren

Bei einer einzelnen ausgewählten Instanz der vollständigen Nelvi-Distribution kann Compose-Publishing im Update-Menü oder über die CLI aktiviert und deaktiviert werden, auch ohne Versionswechsel:

```sh
./nelvi.sh update --plain --instances demo --compose-mode on --compose-port 9300 --confirm
./nelvi.sh update --plain --instances demo --compose-mode off --confirm
```

Ohne expliziten Modus bleibt die bisherige Einstellung erhalten. Bei einer Aktivierung ohne Portangabe wird ein freier Port automatisch gewählt. Bei der Deaktivierung werden die zugehörigen Systemcontainer und Portfreigaben entfernt, nicht jedoch persistente Daten. Die Compose-App unterliegt danach wieder der optionalen Distributionsregel. Externe Proxy-Einstellungen werden nicht verändert. Die Auswahl der übrigen optionalen Runtime-Komponenten ist noch nicht vollständig implementiert.

Bestehende Instanzen müssen über den Host Manager verwaltet werden. Alte direkte Docker-Entwicklungsinstallationen werden nicht automatisch migriert oder gelöscht. Verifizierte Release-Artefakte und der Schutz persistenter Daten bleiben verbindlich. Sichere vor Änderungen die Daten. Eine vollständige praktische Abnahme unter Linux und Docker Desktop steht noch aus.

## Desktop-App

Der separate Desktop-Build bleibt unverändert. Siehe die [Entwicklungsdokumentation](DEVELOPMENT.de.md).
