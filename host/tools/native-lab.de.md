[English](native-lab.md) · **Deutsch** · [简体中文](native-lab.zh-CN.md)

# Native Runtime Lab (nur DEV)

Eine registrierte Entwicklungsinstanz verwenden, die verworfen werden darf. Das Lab
ist von Produktivdaten getrennt und verwendet die vorhandene DinD-Runtime und
ihren kanonischen Manager. Im entpackten Quellstamm (Go und Docker auf dem Host):

```bash
bash host/tools/native-lab.sh INSTANCE rebuild
bash host/tools/native-lab.sh INSTANCE start firefox
bash host/tools/native-lab.sh INSTANCE ui
```

Die ausgegebene private Loopback-URL öffnen, um sich automatisch wieder mit einer
bestehenden, bereiten Sitzung zu verbinden. Der erste Start installiert Firefox,
wenn kein Installationsnachweis existiert oder die aktuellen Schriftabhängigkeiten
für die Grafik fehlen. Nach einem Neubau nur des Managers verwendet `start` die
vorherige unveränderliche APK-Revision weiter, sofern der Manager sie bestätigt;
keine erneute Paketinstallation und kein Engine-Test als Voraussetzung. Ein
ausdrückliches `install firefox` steht weiterhin für eine frische Paketinstallation
zur Verfügung, wenn die installierte Wurzel die aktuellen Anforderungen nicht mehr
erfüllt. Profile nicht zurücksetzen oder verwerfen, um einen App-Start zu reparieren.

`logs` für Fehler verwenden, `stop firefox`, um eine eigene Sitzung zu beenden,
und `status` für den Laufzeitzustand. Ausdrückliche Diagnosen bleiben als `test
engine`, `test apk-resolve`, `test graphics`, `test limits`, `test recovery`
und `test all` verfügbar; sie sind keine Voraussetzung für den normalen Start.

Native App Container haben keine CPU- oder RAM-Grenzen. Das Native Lab setzt
auch keine Task- oder I/O-Kontingente. Das Lab verwendet das vorhandene Native
Gateway mit einem eigenen, isolierten DEV-Steuervolume, wenn der registrierte
DinD-Egress-Guard bereit ist. Der nur für root zugängliche Lab-Peer hält die
vorhandene, erneuerbare Gateway-Lease für genau die Firefox-Sitzung. Es wird
keine produktive Gateway-Berechtigung geteilt; Native App Container erhalten
keine direkte Netzwerkschnittstelle. Sind Guard oder Anbindung nicht verfügbar,
bleibt Firefox offline, und das Terminal meldet NATIVE_LAB_EGRESS_OFFLINE.
NATIVE_LAB_EGRESS_ATTACHED bestätigt eine Anbindung durch den Manager, kein
erfolgreiches Laden einer Webseite. Die bestehende Egress-Richtlinie des Produkts
bleibt unverändert. Pakete wählt und prüft der produktive Manager gegen signierte
Alpine-Indizes. Das erste RFB-Bild erfordert ein Compositor-Fenster; Eingabe,
Internet und Workspace-Integration müssen auf dem echten Zielhost geprüft werden.
Die lokale Capability-URL und der RFB-Stream dürfen nicht weitergegeben werden.
Es wird kein VNC-Port veröffentlicht. `reset` ist ausdrücklich und nur für das
verifizierte Lab zerstörend.

Die eigenen Titelleisten-Bedienelemente von Firefox werden mit der normalen
Linux-Richtlinie im privaten Sitzungs-Overlay an Sway übergeben. Die
veröffentlichte Paketwurzel und das dauerhafte Profil werden nicht verändert.
WayVNC sendet die Cursorform getrennt, statt einen zweiten Zeiger in den
Framebuffer einzubrennen. Die Lab-UI baut ihre lokale CLI einmal;
Größenänderungen werden zusammengefasst, von Sway bestätigt und am bereits
verbundenen RFB-Client beobachtet. Der Start erfordert weiterhin das tatsächliche
erste Bild. Ein Fehler bei der Größenänderung meldet jetzt einen begrenzten
Stufencode des Managers statt eines unspezifischen 503. Echte
Fenstersteuerung, Cursorform, Größenänderung und öffentlicher Webzugriff müssen
auf dem Docker-Zielhost geprüft werden.

Das Native Lab baut seinen Egress-Agenten bei `rebuild` unabhängig aus dem
aktuellen Quellcode. Der separate Agent läuft im Netzwerk-Namespace des
vorhandenen verifizierten DinD-Guards und verwendet einen privaten, nur für das
Lab bestimmten Socket und eine schreibgeschützte Gateway-Einbindung. Der
produktive Guard besitzt weiterhin die Firewall- und Routing-Richtlinie. Seine
ursprüngliche Live-Generation ist festgelegt; Verlust oder Ersatz schließt den
Lab-Transport, und der Supervisor verbindet sich mit einer verifizierten neuen
Generation. Es sind kein reguläres Nelvi-Update, kein Ersatz des produktiven
Agenten und keine neue Firewall nötig. Für die Online-Nutzung ist weiterhin ein
vorhandener, gesunder verwalteter DinD-Guard nötig; fehlende Guard-Infrastruktur
führt geschlossen in den Offline-Modus. `reset` stoppt auch den Lab-Agenten. Das
historische Nachweisfeld `budgetRejected` bleibt lesbar, ist für neu angelegte
Bereiche aber null.

## Native-Graphics-R3-Fixture-Test (neben VNC)

In der vorhandenen lokalen Lab-UI **NGS / GPU testen** verwenden und Auto,
WebGPU, WebGL2 oder Canvas 2D auswählen. Der erste Lauf baut die
Go-Protokollvektoren und kompiliert die vorhandenen gemeinsamen
NGW-TypeScript-Quellen mit dem vorhandenen TypeScript-Compiler
(`src/node_modules/.bin/tsc` oder `tsc` im PATH). Unter Linux führt er zusätzlich
die vorhandenen NWC-Unix-Socket-Regressionstests aus. Das Fixture prüft echte
Render-Ziele des Browsers für Voll- und Teilbilder, beide NGS-ACKs sowie
sprachübergreifende Protokollvektoren für NGS, RTC-Fragmente und PCM. Ein
ausdrücklich nicht verfügbares Backend oder falsche Pixel werden als Fehler
gemeldet. Das Zurücklesen verwendet Canvas-2D-`getImageData`, WebGL2-`readPixels`
mit normalisierter Zeilenreihenfolge oder WebGPU-`copyTextureToBuffer` in der
Render-Übermittlung mit normalisiertem Zeilen-Padding und Kanalreihenfolge.
Weder Vergleichstoleranz noch Ersatz durch dekodierte Bilder ist erlaubt; dies ist
keine Aufnahme eines Bildschirm-Compositors. Das Lab gibt seine Version aus und
weist eine andere Quell- oder kompilierte NGW-Modulversion ab. Die beim Start
ausgegebene frische lokale URL öffnen, nicht einen früheren Lab-Tab. Erzeugte
Dateien sind private temporäre Build-Produkte, keine Release-Eingaben. Dies ist
keine Live-NGS-Verbindung zu einem Native App Container, keine Umstellung von
Firefox/NWC und kein Nachweis einer physischen GPU. Die VNC-Sitzung bleibt unverändert.

## NGW-Live-Transport (lokaler Pion-RTC-Arbeitsstand)

Firefox mit `start firefox-ngs` starten und `ui` öffnen. Der Build der
vorhandenen lokalen Lab-UI löst jetzt seine festgelegten Pion-WebRTC/ICE-Go-Module
automatisch mit der normalen Prüfsummenprüfung für Go-Module auf. Die lokale,
per Capability geschützte NGS-Anbindung versucht reines Daten-RTC, wenn NGW es
anbietet. Sie legt die drei festen, ausgehandelten DataChannels an, hält Steuerung
und Metadaten auf WebSocket und gibt nie SDP- oder Candidate-Daten an den Manager
weiter. Der private NGS-Abschnitt bleibt geordnet. Der Core leitet die echten
Fence- und Steuerergebnisse des Managers weiter und behält die Gates für Metadaten
und die erste Bild-ACK. Bei einem ausdrücklichen RTC-Fehler legt NGW eine frische
reine WS-Anbindung an; die Lab-Zulassung erlaubt einen begrenzten Wartenden,
während der alte Unterprozess eingesammelt wird, nie zwei aktiv steuernde Streams.

Der Lab-Peer ist nur IPv4-Loopback (ICE-lite, kein externes STUN/TURN, keine LAN-
oder Container-Candidates, kein neuer Docker-Port). Browser, die kein lokales ICE
aufbauen können, fallen auf WebSocket zurück. Der angezeigte Transport meldet den
tatsächlich bestätigten Modus. Der markierte Integrationstest verwendet zwei echte
Pion-Peers; er ist kein Nachweis der Interoperabilität mit Firefox oder Browsern,
bevor er ausgeführt wurde. Entfernter verwalteter RTC-Zugang, Relay,
NMS-RTP/Opus/Mikrofon und die vollständige Abnahme sind noch offen. Der
vorhandene VNC-Pfad und das NGW-Fixture behalten ihre ursprünglichen Verträge.

### Fehler beim Bau nativer Images

Bei einem Fehler gibt der kanonische Image-Builder eine spezifische, begrenzte
Diagnose und den Pfad zu seinem privaten Build-Protokoll aus. Die Datei wird
automatisch im vorhandenen Cache-Verzeichnis des Native Lab mit dem Modus 0600
angelegt. Sie enthält bis zu 32 MiB Build-Ausgabe, bei Kürzung zusätzlich die
letzten 64 KiB. Erfolgreiche Builds entfernen ihre temporären Protokolle. Die Datei
vor dem Weitergeben prüfen, weil die Docker-Ausgabe private Informationen enthalten
kann. Der gewöhnliche Deployment-Build verwendet denselben Diagnosemechanismus im
vorhandenen Verzeichnis der Verwaltungsprotokolle.
