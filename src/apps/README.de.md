[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Quellen der Nelvi-Anwendungen

Jedes Verzeichnis ist ein Quellpaket `nelvi.app-source/v1`. Quellpakete sind Build-Eingaben, keine Installationsartefakte für die Laufzeit.

RC3.0.9 kennzeichnet alle neun aktuellen Nelvi-System-Apps als `prebuilt`. `nelvi-nar app` kompiliert jedes Quellpaket zu einer kanonischen `.napp` unter `distributions/nelvi/artifacts/`.

Das Laufzeit-Image erhält nur die fertigen Artefakte; es benötigt diese Quellverzeichnisse nicht, um die Apps zu starten.

## Vom Release ausgewählte Quellpakete

`../release-implementations.json` ordnet die ausgewählte Release-Implementierung App-IDs und konkreten Quellverzeichnissen zu. Der erzeugte System-App-Katalog des Core und der NAR-Compiler des Repositorys verwenden dieselbe Auswahl. Jedes ausgewählte Manifest muss zu seiner deklarierten ID und zur ausgewählten Release-Version passen. Ein Distributionsrezept muss jede erforderliche Anwendung auf eine ausgewählte Quelle auflösen; die Zugehörigkeit der Apps wird weiterhin durch die Core-Registry festgelegt. Ein Maintainer kann weitere tatsächliche Release-Profile registrieren; Installationsadministratoren können Anwendungsimplementierungen nicht unabhängig vom Release-Vertrag wählen.
