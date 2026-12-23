[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Distributionsrezept Nelvi Minimal

`nelvi-minimal` belegt, dass sich aus demselben Nelvi Core ohne Core-Fork eine andere Image-Zusammenstellung und ein anderes Grundbranding bauen lassen.

Es wählt keine optionalen Distributionsartefakte aus. Der gemeinsame Core bettet `nelvi.admin-center`, `nelvi.files`, `nelvi.settings` und `nelvi.terminal` ein; deren unveränderliche Core-Zugehörigkeit und Benutzerberechtigungen sind unabhängig von der Distribution. Dieses Rezept bringt eine eigene `distribution.json` und eigene Branding-Dateien mit.

Mit `npm run build:distribution:nelvi-minimal` bauen. Das Ergebnis ersetzt den einen Image-Staging-Baum unter `dist-distribution/image/`; es wird nie neben einer anderen Distribution in einer laufenden Instanz installiert.
