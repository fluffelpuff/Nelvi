[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Rezept der offiziellen Nelvi-Distribution

Dieses Verzeichnis ist die Quelldefinition der offiziellen Nelvi-Distribution.

`distribution.json` ist maßgeblich für Artefaktauswahl, Lifecycle-Richtlinie, grundlegendes Produktbranding und Darstellungsvorgaben. Fertige NAR-Dateien liegen unter `artifacts/`; ausgewählte Produktbranding-Dateien liegen unter `branding/`. Der Quellcode der Anwendungen bleibt im `apps/` auf Repository-Ebene und ist nicht Teil der Laufzeit-Distribution.

Die aktuellen offiziellen System-Apps sind ausdrücklich `required=true`, `removable=false`, `disableable=false`, `replaceable=false`, `managed=true`. Diese Werte sind Distributionsrichtlinie, keine Sonderfälle im Core.

Vom Repository-Stamm aus mit `npm run build:distribution` oder ausdrücklich mit `npm run build:distribution:nelvi` bauen. Das Ergebnis ist der eine Image-Baum unter `dist-distribution/image/`.
