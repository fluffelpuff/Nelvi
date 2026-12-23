[English](NELVI-FRONTEND-DOCKER-BUILD-CONTRACT.md) · **Deutsch** · [简体中文](NELVI-FRONTEND-DOCKER-BUILD-CONTRACT.zh-CN.md)

# Nelvi – verbindlicher Frontend-Docker-Build-Contract

**Status: VERPFLICHTEND.** Gilt für jede Änderung am Frontend, an `src/tools`,
am NAR/Nexa-App-System und an den Release-/Build-Skripten. Gilt auch für
kleine Hotfixes und alle zukünftigen RC-Versionen.

## Invarianten

1. **Docker-Build-Kontext ist maßgeblich.** Die Frontend-Build-Stage darf nur auf
   Dateien zugreifen, die von `docker/frontend/Dockerfile` per `COPY` tatsächlich
   verfügbar gemacht werden. Im aktuellen Stand sind das `src/package*.json`,
   Angular-Konfiguration, `src/frontend`, `src/apps`, `src/tools` und eine
   schreibgeschützte Kopie des Dockerfiles zur Prüfung. **`src/backend` wird
   ausdrücklich nicht in das Frontend-Image kopiert.**
2. **Keine Backend-Dateileser in Frontend-Tests.** Tests, die Go-Quellen,
   Backend-Registries, Distributionen oder andere nicht kopierte Dateien prüfen,
   dürfen nicht in `check:frontend` laufen. Ein kombinierter Contract muss
   getrennte Varianten für Frontend und vollständigen Quellbaum unterstützen.
   Backend-Assertions verbleiben in `check:contracts`; Tests dürfen nicht
   ersatzlos entfallen.
3. **Fail closed bei jedem Build.** `npm run check:frontend` muss am Anfang den
   Contract selbst prüfen, die komplette Suite mit den ausschließlich im Docker-
   Build verfügbaren Dateien erneut ausführen und per Mutationstest nachweisen,
   dass ein absichtlicher Backend-Dateizugriff mit `ENOENT` scheitert. Damit ist
   die Prüfung auch automatisch Bestandteil von `npm run build:frontend`.
4. **Dockerfile und Scope müssen synchron bleiben.** Der Scope-Test prüft die
   `COPY`-Instruktionen des Build-Stages gegen die freigegebene Liste in
   `src/tools/test-frontend-build-context.mjs`. Bei einer gewollten Änderung
   müssen beide Seiten bewusst angepasst werden. Nicht erkannte `COPY`-Varianten
   oder fehlende Eingabedateien sind harte Fehler.
5. **Echter Angular-Produktionsbuild ist Freigabebedingung.** Statische JS-Checks
   ersetzen keinen `ng build --configuration production`. Vor einer Freigabe muss
   ein erfolgreiches `docker build -f docker/frontend/Dockerfile .` vorliegen.
   Der CI-Workflow `.github/workflows/frontend-docker-build-contract.yml`
   führt genau diesen Build bei Push und Pull Request aus. Ein rotes Ergebnis
   blockiert die Releasefreigabe; Repository-Branchschutz muss diesen Check
   als erforderlich konfigurieren.
6. **Isolierte Tests müssen die installierten npm-Abhängigkeiten sehen.** Die
   Docker-Build-Stage führt `npm ci` aus, *bevor* sie den Frontend-Quellcode
   kopiert. Der temporäre Quellcode-Scope aus
   `test-frontend-build-context.mjs` muss dieses vorhandene `node_modules`
   verlinken (nicht erneut installieren oder vollständig kopieren), damit
   `require('typescript')` aus `test-app-resource-manager.mjs` exakt den
   projektspezifischen Compiler findet. Die Prüfung muss die tatsächliche
   Modulauflösung verifizieren. Ein globales `npm root -g` ist **verboten**:
   das Node-Docker-Image muss keinen globalen Compiler installieren.
7. **Keine falschen Erfolgsangaben.** Kann der Docker-Build nicht ausgeführt
   werden, wird er als *nicht verifiziert* dokumentiert. Erfolgreiche
   Quellcode-Tests allein dürfen nicht als erfolgreicher Docker-Build gelten.

## Pfadregel für alle Frontend-Vertragstests

Frontend-Tests werden sowohl im Monorepo als auch in der isolierten Docker-
Build-Stage mit Arbeitsverzeichnis `src/` ausgeführt. Dateien müssen deshalb
immer mit Pfaden relativ zu `src/` gelesen werden, z. B.
`apps/settings/ui/settings.nxsh` (nicht `../src/apps/settings/ui/settings.nxsh`).
Das gilt ebenso für `frontend/` und `tools/`.

`src/tools/test-frontend-build-contract.mjs` durchläuft die tatsächlich in
`check:frontend` aufgerufenen Skripte (einschließlich verschachtelter
`npm run`-Befehle) und verbietet solche Repository-Pfade bereits **vor** dem
teuren isolierten Testlauf. Die isolierte Suite bleibt als zweite, maßgebliche
Prüfung erhalten. Tests dürfen fehlende Dateien nicht stillschweigend übergehen.

## Obligatorische Entwicklungs- und Freigabeprüfungen

Aus dem Verzeichnis `src/`:

```sh
npm run check:frontend                # automatisch inklusive Scope + Negativtest
npm run check:contracts               # alle vollständigen Backend-Verträge
npm run check:frontend:production     # benötigt npm ci / Angular-Abhängigkeiten
```

Aus dem Projektverzeichnis:

```sh
docker build --progress=plain -f docker/frontend/Dockerfile -t nelvi-frontend:contract .
```

Zusätzlich ist `npm run check:release` im `src/`-Verzeichnis der komplette
Release-Testlauf. Das manuelle `check:frontend:docker-context` bleibt als
separater Diagnosebefehl verfügbar.

## Vorgehen für neue gemeinsame Frontend-/Backend-Contracts

- Backend-Prüfungen bleiben in `check:<feature>` unter `check:contracts`.
- Frontend-spezifische Prüfungen kommen in `check:<feature>:frontend` mit
  `--frontend-only` (oder in ein explizit frontend-spezifisches Testskript).
- `check:frontend` führt **nur** die frontend-spezifische Variante aus.
- Keine `COPY src/backend`-Erweiterung als vermeintlicher Quickfix: sie würde
  unnötige Build-Abhängigkeiten erzeugen und die Architekturgrenze aufweichen.
- Vor der Übergabe wird der echte Docker-Build ausgeführt; falls er technisch
  nicht verfügbar ist, wird das offen ausgewiesen und keine Produktions-
  Build-Garantie behauptet.

## Regressionstest für den konkreten RC10.50/51-Fehlertyp

`node tools/test-frontend-build-context.mjs --self-test` erzeugt eine kurzlebige
Docker-konforme Kopie des Frontends, injiziert dort einen Zugriff auf
`backend/internal/narstore/runtime_index.go` und erwartet zwingend einen
fehlgeschlagenen Testlauf mit `ENOENT`. Der normale Quellbaum bleibt unverändert.
Das ist ein Negativtest, kein Umgehen oder Abschalten der Prüfung.
