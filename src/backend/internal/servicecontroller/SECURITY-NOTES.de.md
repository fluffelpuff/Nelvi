[English](SECURITY-NOTES.md) · **Deutsch** · [简体中文](SECURITY-NOTES.zh-CN.md)

# Sicherheitshärtung von NService — Build 26.11.0.20261101003

Docker Engine **28+** ist erforderlich. Der Controller wählt seinen Daemon über einen ausdrücklich angegebenen lokalen Unix-Socket und prüft bei aktivierter strikter Festlegung die konfigurierte Daemon-ID. Der Controller legt für jede Serviceinstanz eine eigene Docker-Bridge mit
`--internal` und dem Gateway-Modus `isolated` an.
Dadurch entfällt die Gateway-Adresse der Host-Bridge; eine normale `--internal`-Bridge
allein verhindert den Zugriff auf Host-Dienste nicht.

Nur der Servicecontainer und der Core dürfen mit seiner Bridge verbunden sein.
Der Controller prüft die echten Docker-Netzwerkoptionen und Teilnehmer, stellt
sicher, dass der Service keine zusätzlichen Netzwerke hat, und prüft die IP des
Core, bevor er Bereitschaft meldet. Der Service hat einen festen `/etc/hosts`-Eintrag
für den Core; externe DNS-Auflösung steht nicht zur Verfügung. Docker-Images werden mit
`--network=none --pull=false` und nur aus vorab geladenen Basisimages gebaut.

Der Controller verweigert fehlgeschlagene Isolationsprüfungen oder stellt den
Service unter Quarantäne. API-Anfragen an Services erfordern weiterhin
Instanz-Tokens. `network.request` bleibt für Service-Prozesse und Worker
deaktiviert. Servicecontainer haben keinen Docker-Socket, keine privilegierten
Capabilities, keine Host-Mounts und keine veröffentlichten Ports.

Erhält der Core nach einem Neustart eine andere Bridge-IP, weist der Controller
alte Deployments ab, und der organisationsbezogene Reconciler muss sicher neu ausrollen.

## Abnahme durch den Betreiber (echtes Docker erforderlich)

Auf Docker Engine 28+ testen:

1. Ein Service-Netzwerk inspizieren: `Internal=true`, `Driver=bridge`,
   `com.docker.network.bridge.gateway_mode_ipv4=isolated`, `EnableIPv6=false`.
2. Die Netzwerkteilnehmer inspizieren: genau der vorgesehene Core und Service.
3. Die Anbindungen des Service inspizieren: genau ein Netzwerk und keine veröffentlichten Ports.
4. Prüfen, dass ein authentifizierter Core-Host-Call gelingt.
5. Ausgehende öffentliche IPv4-/IPv6- und DNS-Anfragen, Zugriff auf das Host-Gateway,
   serviceübergreifenden Zugriff und Zugriff auf den Service einer anderen Organisation testen: alles abgewiesen.
6. Eine zusätzliche Netzwerkanbindung erzwingen oder einen dritten Teilnehmer hinzufügen: Der Controller muss
   den Service unter Quarantäne stellen, und der Core muss App-Anfragen abweisen.
7. Den Core neu starten und bestätigen, dass eine IP-Änderung ein sicheres Neuausrollen auslöst.

Dieser Build wurde in der Entwicklungsumgebung nicht live mit Docker getestet.
Die Sicherheitsgrenze setzt voraus, dass der gewählte Docker-Daemon und die Administratoren seines Hosts vertrauenswürdig sind; die Kontrolle über Docker-Socket und root liegt außerhalb der Service-Sandbox. Die Produktions-Compose-Datei verlangt eine erwartete Daemon-ID, und der Controller meldet keine Bereitschaft, wenn ein anderer Daemon gewählt ist. Das vollständige Compose-Projekt muss auf derselben Engine laufen, damit Core und Servicecontainer die vorgesehene Laufzeit teilen. Wie die Engine bereitgestellt wird, hängt vom Deployment ab; eine VM oder ein LXC ist eine mögliche Isolationsoption, keine Nelvi-Anforderung. Die Prüfung der Daemon-ID ersetzt keine Live-Tests von Host, Kernel, Firewall und Netzwerkisolation. Automatische Verteilung auf mehrere Hosts deckt dieser Build nicht ab.

## Build 26.11.0.20261101001 – Migration der Zugehörigkeit

Neu ausgerollte Servicecontainer, Images und Service-Netzwerke tragen
`org.nelvi.instance`. Der Controller listet nur die ausgewählte Instanz auf;
alte Servicecontainer ohne Label werden bewusst weder übernommen noch gelöscht.
Vor dem Upgrade einer bestehenden Laufzeit ausgemusterte NService-Container ohne
Instanz-Label manuell ermitteln und stoppen. Keine Container anderer
Nelvi-Installationen pauschal löschen. Bei Services im Neustart wird die
Neustart-Richtlinie vor dem Stoppen auf `no` gesetzt; dieses Verhalten erfordert
noch Live-Tests mit Docker 28+.

Build 26.11.0.20261101002 ergänzt die ausdrückliche Auswahl des Docker-Sockets, die Bereitschaftsprüfung auf Docker Engine 28+ und die Festlegung der Daemon-ID. Die gewählte Engine muss das vollständige Nelvi-Compose-Projekt beherbergen. Die Bereitstellung der Laufzeit bleibt Sache des Betreibers bzw. Deployments und ist an keine bestimmte Distribution oder Virtualisierungstechnik gebunden.

## Build 26.11.0.20261101003 – Lifecycle- und Ressourcensteuerung

Die Service-Laufzeit zeigt jetzt einen begrenzten exponentiellen Neustart-Backoff,
den Zeitpunkt des nächsten Versuchs, aufeinanderfolgende Fehler, die Anzahl
automatischer Neustarts, den Zeitpunkt des letzten Fehlers und den Zeitpunkt der
letzten beobachteten Health-Prüfung. Gesunde Bereitschaft setzt die
Wiederholungsfolge zurück. Ausdrücklich pausierte Services und `restart=never`
planen keine Wiederholungen durch den Core. Dies ist ein Wiederholungsplan im
Speicher: dauerhafte Soll-Zustands- bzw. Stopp-Einträge und ein festes Budget an
Wiederholungsversuchen sind noch offen.

Manifeste von Container-Services können `cpuMillis` (100–8000) und
`pidsLimit` (16–4096) deklarieren. Standard sind eine CPU und 64 PIDs; die
bestehende Speichergrenze bleibt bei höchstens 4096 MiB mit dem Standard 128 MiB.
Diese Grenzen werden beim Anlegen des Containers direkt an Docker übergeben.

Bevor ein Update das vorherige Deployment entfernt, muss der Kandidat nach dem
Start eine Prüfung von Health und Netzwerkisolation bestehen. Images
fehlgeschlagener Kandidaten und ersetzte Images werden nach bestem Bemühen mit
nicht erzwungenem `image rm` entfernt; Docker behält jedes Image, das noch von
einem anderen Container referenziert wird. Festplattenkontingente, parallele
Deployment-Sperren je Service, ein Rollback-Ablauf für Administratoren und die
Abnahme auf einer echten Docker Engine sind noch offen. Entscheidet sich ein Betreiber für ein LXC-Deployment, muss dessen Host-, Kernel- und Netzwerkgrenze zusätzlich für diese Umgebung geprüft werden.
