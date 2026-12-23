[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Nelvi-Distributionsrezepte

Dieses Repository kann mehrere **Rezepte für die Build-Zeit** enthalten, aber ein gebautes Nelvi-Image und eine laufende Nelvi-Instanz enthalten genau eine ausgewählte Distribution.

Aktuelle Rezepte:

- `nelvi/` — vollständige offizielle Nelvi-Systemoberfläche.
- `nelvi-minimal/` — nur Dateien, Einstellungen und Systeminformationen; dient als Architekturnachweis für eigene Distributionen.

Jedes Rezept verwendet `nelvi.distribution/v1` und legt Artefaktauswahl, Lifecycle-Richtlinien, grundlegendes Produktbranding und Darstellungsvorgaben fest. Die von `distribution.json` ausgewählten Branding-Dateien liegen im Verzeichnis `branding/` des Rezepts und werden vom Distributions-Builder in den einen Laufzeitbaum kopiert.

Das ausgewählte Rezept wird nach `dist-distribution/image/` geschrieben. `NELVI_DISTRIBUTION` ist ein Auswahlschalter für die Build-Zeit, keine Laufzeiteinstellung, und Nelvi hat keinen Distributionswechsler.

Organisationsbranding ist keine Ersatzdistribution. Es bleibt eine kleine Ergänzung über der Identität der ausgewählten Distribution.

## Unabhängige Build-Ergebnisse je Distribution (S14ad)

Im Verzeichnis `src/` erzeugt `npm run build:distribution:variants` jedes
Rezept als **eigenes**, vollständiges Distributions-Image unter
`dist-distribution/variants/<rezeptverzeichnis>/image/`. Der Befehl verwendet den
vorhandenen NAR-Paketierer und den kanonischen Einstiegspunkt `nelvi-distribution build`;
er erzeugt kein neues Laufzeitformat und installiert nicht mehrere Distributionen in
einer Nelvi-Welt.

Mit `node tools/build-image-distribution.mjs --all --dry-run` lassen sich alle
Artefakte und Ziele vor dem Schreiben ansehen. Um eine Variante zu bauen,
`node tools/build-image-distribution.mjs --distribution nelvi --output
 dist-distribution/image` verwenden (in einer Zeile). Absolute Ausgabepfade werden unterstützt.

Das Entwicklungsrezept `nelvi-minimal` wählt derzeit keine NAPPs aus;
sein erzeugtes Image enthält daher nur sein Distributionsmanifest und das
Branding. Im Core eingebettete System-Apps gehören weiterhin dem Core. Das Rezept
`nelvi-phase6-smoke` dient Entwicklungstests und ist kein Produktivprodukt.
Diese unabhängigen Images sind **Distributionsinhalte**, keine vollständigen
Docker-Installer; der Host wählt beim Bauen seines Core-Images weiterhin genau eine Distribution.

## Reine Quell-ZIPs von Nelvi-Releases

Das ZIP enthält keine erzeugten NAPP-, NAR- oder Host-Binärdateien. `nelvi.sh` baut
die Host- und Egress-Binaries, und der kanonische Host-Compiler erzeugt die Core-Apps und
die ausgewählte Distribution vor dem Bereitstellen des Release. Die Docker-Builds für Core
und File Service verwenden denselben Go-Compiler. Für lokale Entwickler- und CI-Tests im
Verzeichnis `src/` `npm run build:distribution-artifacts` ausführen (die vorhandene
NAR-CLI benötigt Go 1.27.4, einen C-Compiler sowie die Entwicklungs-Header von
libpq/libcurl/hiredis). `npm run check:version` baut und prüft die lokalen Testartefakte.
Der Aufrufer-Digest des Opt-in-Smoke-Rezepts wird durch die Versionssynchronisierung
des Maintainers aktualisiert und bei Builds geprüft, nie stillschweigend ersetzt.
