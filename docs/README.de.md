[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Nelvi 1.0.0 – Dokumentationsportal

Die [öffentliche Dokumentation](public/README.de.md) ist die **einzige maßgebliche Produktspezifikation** für Nelvi 1.0.0. Ihre [technischen Schnittstellen](public/TECHNICAL-SPECIFICATIONS.de.md) und [Betriebsanleitungen](public/DEPLOYMENT.de.md) sind konsolidiert. Der Dokumentationssatz ist bis zur erfolgreichen Freigabeprüfung ein Entwurf.

Englisch ist die Hauptsprache der Dokumentation. Jede Seite gibt es zusätzlich auf Deutsch (`.de.md`) und in vereinfachtem Chinesisch (`.zh-CN.md`); weicht eine Übersetzung ab, gilt die englische Seite.

## Verantwortlichkeiten

- `public/` – öffentliche Dokumentation, versionsgebunden und nur per Positivliste exportierbar
- `NELVI-FRONTEND-DOCKER-BUILD-CONTRACT.md` – interner Frontend-Build- und Docker-Scope-Vertrag
- `NELVI-NDK-BUILD-CONTRACT.md` – interner NDK-Paketierungsvertrag

## Wartung und Export

```sh
cd src
npm run check:documentation
npm run audit:documentation
npm run export:documentation
```

Die Quellcodeprüfungen für NAR, Nexa, App-API und den Betrieb laufen ausschließlich im vollständigen Monorepo. Der Frontend-Docker-Container enthält absichtlich keine Go-Backend-Dateien. Änderungen an öffentlichen Dokumenten müssen sämtliche Prüfungen bestehen; zusätzliche Dateien sind nur nach Aufnahme in `docs/public/manifest.json` exportierbar.

Weitere Einstiegspunkte: [Projektübersicht](entrypoints/README.de.md) und [Release-Status](entrypoints/RELEASE.de.md).
