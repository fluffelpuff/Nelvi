[English](NATIVE_LINUX_APPS.md) · **Deutsch** · [简体中文](NATIVE_LINUX_APPS.zh-CN.md)

# Native Linux NAPP — Paketvertrag für die Entwicklung

Native Apps verwenden dasselbe NAPP-Artefakt- und Signaturformat wie normale Nelvi-Apps. Sie enthalten deklarative Metadaten, optionale Icon- und Sprachressourcen und entweder ein signiertes Build-Rezept oder eine per Digest festgelegte OCI-Image-Referenz; keine nativen Programmdateien und kein Nexa-Programm.

Beispiel für `app.json` (beispielhafte Image-Referenz, kein veröffentlichtes oder bereitgestelltes Image):

```json
{
  "schema": "nelvi.app-source/v1",
  "type": "native-linux",
  "id": "org.example.browser",
  "name": "Browser",
  "version": "0.1.0",
  "publisher": "Example",
  "description": "Native browser package",
  "icon": "app",
  "launchPermission": "org.example.browser.launch",
  "permissions": ["org.example.browser.launch", "nelvi.runtime.use"],
  "targets": ["workspace"],
  "delivery": "prebuilt",
  "singleInstance": true,
  "native": {
    "image": "registry.example/native/browser@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "cpuMilli": 1000,
    "memoryMiB": 1024,
    "pids": 256,
    "network": "none",
    "persistence": "none"
  },
  "windows": [
    {"id": "main", "title": "Browser", "initial": true, "singleton": true, "width": 960, "height": 600}
  ]
}
```

`entry` weglassen. Das optionale `iconFile` verweist auf ein PNG im Quellverzeichnis (höchstens 512 × 512 und 256 KiB). Die vorhandenen Felder `defaultLocale` und `locales` liefern übersetzte Metadaten. `icon` bleibt der vorhandene Icon-Bezeichner des Quellmanifests. Nur `workspace` ist erlaubt; ein Anfangsfenster wird unterstützt. Beliebige Docker-Flags und Host-Pfade sind nicht Teil des Vertrags.

```sh
ndk validate .
ndk build
ndk inspect dist/org.example.browser.napp
ndk validate dist/org.example.browser.napp
```

`inspect` meldet `appType` und die kanonische `native`-Deklaration. `ndk sign` und `ndk verify` verwenden den vorhandenen NAR-Signaturpfad. Die historische Image-Deklaration verwendet CPU-, Speicher- und PID-Metadaten. Die aktuellen APK-basierten Native App Container haben keine CPU- oder RAM-Obergrenzen; PID-Anforderungen unterliegen weiterhin der bestehenden Richtlinie. Installierte native Apps verwenden den verwalteten Provider und geprüfte, lokal gebaute oder ausdrücklich genehmigte, per Digest festgelegte abgeleitete Images. Die vom Administrator ausgelöste Installation aus Datei, Eingang und Repository bereitet jedes genehmigte Image auf dem gewählten Docker-Daemon vor, bevor das Paket übernommen wird. Vorhandene Images werden wiederverwendet; ein fehlendes genehmigtes Image wird über seinen unveränderlichen Repository-Digest geladen und gegen die konfigurierte Image-ID und den Laufzeit-Basisvertrag geprüft. Der App-Start bleibt offline und lädt nie Images. Der Controller setzt den Volume-Pfad `user-profile` und den Proxy-Lifecycle `public-internet` um, der einen bereitgestellten Egress-Dienst auf einem Linux-Host und einen aktuellen Guard erfordert. Dies sind DEV-Umsetzungen, deren praktische Abnahme noch aussteht. Der verwaltete Host-Updater und der DinD-Installer bereiten das release-spezifische Basisimage `nelvi-native-runtime` vor; es ist selbst keine App und stellt keinen Launcher bereit. Registry-basierte Erzeugung und Veröffentlichung von App-Images bleiben optionale Entwicklerbefehle, die unten beschrieben sind. Eine fehlende Genehmigung oder eine fehlgeschlagene Vorbereitung weist die Installation ab; die herausgeberbasierte Genehmigung ist unten beschrieben; eigene Cache-Images verwenden den vorhandenen Vertrag für verwaltete Referenzen und Speicherbereinigung. Die Validierung einer Image-Referenz belegt weder die Verfügbarkeit des Images noch Registry-Vertrauen oder Ausführbarkeit. Eine native lokale Vorschau wird nicht unterstützt. Das NDK lädt beim Paket-Build oder bei der Validierung nicht stillschweigend ein App-Image.

## Vom Herausgeber genehmigte Images und Vorbereitungsjobs

Für die automatische Genehmigung ein abgeleitetes Image aus der Nelvi-Laufzeitbasis für die Ziel-Linux-Architektur bauen, es in der Registry veröffentlichen und seinen exakten, plattformspezifischen, unveränderlichen Repository-Digest auf der Docker-Engine des Entwicklers inspizieren:

```sh
ndk native-image build registry.example/native/browser:0.1.0 linux/amd64 .
ndk native-image publish registry.example/native/browser:0.1.0
ndk native-image inspect registry.example/native/browser@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
```

`image` und `imageId` aus dem JSON-Ergebnis in das vorhandene `native`-Objekt in `app.json` übernehmen; `platform` dient nur der Information und ist kein Manifestfeld. Die `imageId` ist der OCI-Konfigurationsdigest, kein Tag und nicht der Digest des Repository-Manifests. Die NAPP mit `ndk build` und `ndk sign` bauen und signieren (vorhandener Signaturschlüssel und Schlüssel-ID). Die Katalog-Installation erfordert einen Herausgeberschlüssel, der in einem aktivierten strikten Repository festgelegt ist. Bei einer signierten lokalen Dateiinstallation zeigt das Admin Center den Fingerabdruck des geprüften Signaturschlüssels an und kann ausdrücklich lokales Herausgebervertrauen begründen, wenn der Administrator das genau inspizierte Paket bestätigt. Eine Selbstsignatur allein oder eine Ausnahme für alte Repositorys genehmigt keine Images. Lokales Vertrauen ist unabhängig vom Vertrauen in entfernte Kataloge. Eine Installation aus dem Eingang kann einen vorhandenen strikten oder lokal genehmigten Schlüssel wiederverwenden; sie begründet keinen neuen Vertrauensanker. Ein Multi-Plattform-Index mit unterschiedlichen Konfigurations-IDs wird von diesem Vertrag für die Festlegung auf eine Plattform nicht automatisch unterstützt.

Der Core speichert Genehmigungs- und Vorbereitungsstatus in seinem NAR-Speicher und übergibt die Vorbereitung signierter Images an die vorhandene dauerhafte Worker-Warteschlange. Der Controller prüft die unveränderliche Image-Identität und die Laufzeitkonfiguration. Die Vorbereitung meldet den Fortschritt ihrer Phasen über die vorhandene Job-API. Für geeignete signierte Pakete legt ein dauerhafter Installationsjob das genaue Artefakt und die zuvor installierte Revision fest. Er verwendet den vorhandenen Installations-Handler, um die Installation nach der Image-Prüfung abzuschließen, auch wenn die auslösende Anfrage endet. Die erste API-Antwort ist NATIVE_INSTALL_PENDING mit einer Job-ID; die vorhandene Job-API beobachten. Pakete, die eine interaktive OAuth-Einrichtung und ausdrückliche, nur dem Betreiber vorbehaltene Genehmigungen erfordern, behalten ihren bisherigen Installationspfad. Ausdrückliche Genehmigungen des Betreibers von Digest zu ID bleiben unterstützt. Die NDK-Inspektion ist rein lesend. Die ausdrücklichen Build- und Veröffentlichungsbefehle verwenden den konfigurierten Docker-Daemon und die Registry-Zugangsdaten des Entwicklers. Der Build prüft Laufzeitkonfiguration und Plattform; die Veröffentlichung prüft den übertragenen Repository-Digest gegen die genaue lokale Image-ID. Sie unterstützen eine Zielplattform je Aufruf. Der Host kann eine Release-Basis wiederverwenden, wenn ein übernommenes Update-Journal und der gewählte Daemon in Image-ID und Architektur übereinstimmen. Das lokale Image-Inventar umfasst aktuelle, deaktivierte, Rollback-, vorbereitete und Sitzungsreferenzen; es ist keine daemonweite Löschberechtigung. Verwaltete daemonweite Koordination und automatisches Löschen eigener Cache-Images erfordern vollständige Referenznachweise.

## Build-Pakete für native Apps

Eine native App kann in `app.json` `nativeBuild` statt `native.image` und `native.imageId` deklarieren. In diesem Modus diese beiden Felder im Quellcode weglassen. Die vorhandenen Ressourcenanforderungen und Fenstermetadaten beibehalten. Beispielausschnitt (den unterstützten Laufzeitvertrag und Debian-Snapshot wählen):

```json
{
  "nativeBuild": {
    "baseContract": "nelvi.native-runtime/v1",
    "snapshot": "20261126T000000Z",
    "packages": ["firefox-esr"],
    "launcher": "launcher.sh",
    "files": {"firefox-user.js": "proxy-user.js"}
  }
}
```

Das NDK liest den begrenzten Bash-Launcher und die Konfigurationsdateien aus der App-Quelle und legt ihre genauen Bytes in einer kanonischen NAR-Ressource `native.build` ab. Die erzeugte SHA-256-Referenz `nelvi-native-build:` bezeichnet dieses Rezept, keinen OCI-Konfigurationsdigest. Die Signatur deckt Rezept und Referenz ab. Zum Paketieren und Signieren dieser NAPP sind weder ein OCI-Image noch ein Registry-Konto noch eine Docker-Installation auf dem Entwicklerrechner nötig. Die Installation erfordert einen vorhandenen strikten Vertrauensanker oder eine ausdrückliche lokale Herausgeberbestätigung im Dateiinstallationsdialog des Admin Center. Die NAR-Signatur enthält bereits den öffentlichen Ed25519-Schlüssel; für die lokale Dateiinstallation sind kein gesonderter Import eines öffentlichen Schlüssels und kein Repository nötig. Vor der Bestätigung seinen SHA-256-Fingerabdruck mit einer vertrauenswürdigen Quelle vergleichen. Der lokale Geltungsbereich erscheint in der vorhandenen Verwaltung des Herausgebervertrauens und kann widerrufen werden; widerrufene oder kollidierende Schlüssel können nicht stillschweigend erneut genehmigt werden.

Ein dauerhafter Installationsjob prüft Signatur und Rezept und beauftragt den vorhandenen verwalteten NService-Controller, auf seiner gewählten Linux-Docker-Engine (amd64 oder arm64) zu bauen. Der Controller verwendet die bereits bereitgestellte Laufzeitbasis des Release, wählt die Architektur anhand des Daemons, erzeugt sein eigenes Dockerfile und verwendet die signierten Debian-Snapshot-Indizes. Er führt beim Build weder ein von der App geliefertes Dockerfile noch den Launcher der App aus. Paketnamen, lokale Dateinamen, Anzahl und Größen sind begrenzt. Der Launcher läuft als der vorhandene unprivilegierte Benutzer der nativen Laufzeit, und zusätzliche Konfigurationsdateien werden unter `/etc/nelvi/native-app/` installiert. Das Build-Netzwerk ist das standardmäßige isolierte Build-Netzwerk des Daemons; das tatsächliche Netzwerkverhalten und die Erreichbarkeit der Paketquellen müssen auf dem Host getestet werden. Von der App gelieferte Netzwerk-Flags, Entitlements, Secrets oder Host-Mounts werden nicht akzeptiert.

Die entstehende Image-Identität wird gegen Rezept und Basisimage geprüft und in der vorhandenen NAR-Registry für Image-Genehmigungen festgehalten. Installation, Update, Rollback und Start verwenden die festgehaltene Ausgabe-ID, keinen erfundenen Registry-Digest. Dieselbe Daemon-Festlegung und die Aliasse eigener Cache-Images nehmen am vorhandenen Abgleich der Referenzen teil. Ein referenziertes Image kann nicht stillschweigend durch eine andere Build-Ausgabe ersetzt werden. Geht ein zuvor referenziertes Image verloren, kann die Wiederherstellung fehlschlagen, statt seine Identität zu ändern. Erforderlich sind eine vom Host bereitgestellte, in ihrer Identität festgelegte Laufzeitbasis, die `nelvi.native-runtime/v1` umsetzt, und Netzwerkzugriff auf den Debian-Snapshot-Dienst. Alle Rezepte müssen `baseContract: nelvi.native-runtime/v1` deklarieren; alte `baseRelease`-Deklarationen werden abgewiesen. Der erste Vertrag unterstützt nur signierte Debian-Paketindizes, keine beliebigen Paket-Repositorys, Dockerfiles oder eigene Kompilierung. Paketverfügbarkeit und das tatsächliche Build- und Laufzeitverhalten von OCI werden durch die NDK-Validierung nicht belegt.
### Native-Linux-APK-Pakete (Runtime v2, DEV)

`nativeInstall` ist eine Deklaration auf oberster Ebene in `app.json` und in den
kanonischen signierten NAR-App-Nutzdaten. `type: "native-linux"`, nur auf den
Workspace bezogene Startberechtigungen, ein einziges Anfangsfenster sowie die
vorhandenen `native`-Anforderungen für Tasks, Netzwerk und Persistenz beibehalten.
`native.image`, `native.imageId` und `nativeBuild` weglassen. Beispielausschnitt
(beispielhafte Firefox-Anforderung, kein tatsächlich genehmigtes Herausgeberartefakt
und keine getestete Paketmenge):

```json
{
  "nativeInstall": {
    "baseContract": "nelvi.native-runtime/v2",
    "distribution": "alpine:3.22",
    "repositories": ["main", "community"],
    "packages": ["firefox"],
    "launcher": ["/usr/bin/firefox"]
  }
}
```

Repository-Werte sind logische Bezeichner, keine URLs oder Vertrauensanker.
Paketwerte sind einfache Namen, keine Shell-Fragmente, Flags oder
Abhängigkeitsausdrücke. Der Launcher ist ein argv-Array mit Wurzel in einem
`/usr/bin/<executable>` des Gastsystems; er ist weder ein Host-Pfad noch ein
Shell-Befehl. Beliebige OCI-, Mount-, Geräte-, Capability- oder Hook-Felder werden
nicht akzeptiert. Unbekannte Felder lassen die Validierung scheitern. Grenzen:
höchstens 16 Repositorys, 64 Paketnamen, 32 argv-Elemente, 4096 Bytes je Argument.
Die vorhandene NAR-Ed25519-Signatur deckt die Deklaration ab. `ndk validate`,
`build`, `inspect`, `sign` und `verify` verwenden den gemeinsamen Go-Vertrag. Die
kryptografische Prüfung ist keine Genehmigung des Herausgebers oder des
APK-Repositorys.

Der kanonische vertrauenswürdige Resolver muss noch die genehmigten
Repository-Schlüssel, genaue signierte Index-Snapshots, die vollständige
Abhängigkeitsmenge, Architektur, Paketdigests, Laufzeitbasis und Artefaktidentität
an die P4-Revision binden. Bis dieser Resolver und die Installationsintegration
existieren, wird die Installation von v2-Paketen über Core bzw. Store bewusst
abgewiesen; ein Rückgriff auf v1-Docker-Images ist nicht erlaubt. Bestehende
v1-Pakete behalten ihren ursprünglichen Vertrag bis zur geplanten Umstellung.
Dieses Beispiel behauptet weder echte Firefox-Kompatibilität noch Verfügbarkeit.


#### Grafische Bootstrap-Pakete für Native Runtime v2 (DEV 26.12.0.26120122)

Paketwurzeln der Anwendung deklarieren, nicht den grafischen Bootstrap der Runtime.
Der kanonische Alpine-3.22-Manager ergänzt den Offline-Solver um seine festen
Wurzeln `bash`, `busybox`, `busybox-binsh`, `dbus`, `sway` und `wayvnc`.
Die signierte Liste der App-Wurzeln bleibt unverändert, und die vollständig
aufgelöste Paketmenge wird weiterhin gegen die signierten Indizes und das
installierte Inventar geprüft. Für grafische v2-Apps `main` und `community` als
logische Repository-IDs deklarieren; Repository-URLs, Schlüssel und Autorisierung
bleiben Sache des Deployments. Der Manager fügt nie ein nicht deklariertes
Repository hinzu und überspringt nie die Signaturprüfung. Fehlende Programmdateien
oder Interpreter für Laufzeit oder Launcher blockieren die unveränderliche
Veröffentlichung.
