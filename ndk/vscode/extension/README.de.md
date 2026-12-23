[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Nelvi Developer Kit – VS-Code-Erweiterung

Eine offline arbeitende VS-Code-Erweiterung (1.0.15) für die Entwicklung von Apps und Container-Services für **Nelvi 1.0.0**. Sie funktioniert unter Windows, Linux, FreeBSD und macOS, wo ein kompatibler VS-Code-Erweiterungshost verfügbar ist.

- Befehlspalette: **Nelvi: Build NAR Artifact**, **Validate Project**, **Check App Compatibility**, **Verify Built Artifact**, **Resolve Service Dependencies**, **Diagnose Project**, **Start Developer Preview** und **Open Developer Preview in Browser**.
- Die Befehle verwenden die installierte `ndk`-CLI aus dem `PATH`; für einen anderen Ort `nelvi.ndk.executable` einstellen. Vor der Verwendung einen Ordner mit `app.json` oder `service.json` öffnen. Kompatibilitätsanalyse und Browser-Vorschau gibt es nur für Apps.

Die `.vsix` in VS Code über **Extensions → … → Install from VSIX…** installieren oder `code --install-extension Nelvi-NDK-1.0.15.vsix` ausführen.

Die Erweiterung wird eigenständig paketiert: Sie liefert weder die Go-NDK-Programmdatei noch Nelvi OS mit. Die Standardvorschau ist http://127.0.0.1:4173/ und muss vor dem Öffnen gestartet sein.

Für `.nxsh`-Dateien die Nexa-Erweiterung installieren, die mit Nexa ausgeliefert wird; sie liest die Nelvi-Deklarationen in `sdk/nexa`. Externe Aufrufe oder Telemetrie der Erweiterung gibt es nicht.
