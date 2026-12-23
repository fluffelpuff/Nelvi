[English](TUI-SETUP.md) · **Deutsch** · [简体中文](TUI-SETUP.zh-CN.md)

# Nelvi-Host-Einrichtung

`./nelvi.sh` öffnet den nativen Go-Host-Manager. `./nelvi.sh install` startet
den Installationsassistenten, `./nelvi.sh update` aktualisiert eine bestehende
verwaltete Instanz. Englisch ist die Standardsprache; Deutsch bleibt eine
ausdrückliche Auswahl.

Der Assistent fragt nach Instanz, Organisation, öffentlicher URL,
Produktfunktionen und Administrator. Es gibt keine Engine-Auswahl. Workspace und
optionale Compose-Veröffentlichung sind Produktfunktionen, keine
Deployment-Architekturen.

Für technisches Inventar und Prüfung:

```sh
./nelvi.sh instances status --json
./nelvi.sh runtime audit --instance ID --json
```

Alle Service-Operationen richten sich an den verifizierten inneren Daemon. Bestehende Volume-Zugehörigkeit und die Verträge zur Vorwärts-Wiederherstellung sind verbindlich.
Nicht unterstützte historische Installationen werden weder automatisch
umgewandelt noch gelöscht. Der Build der Desktop-App hat eine eigene, nur für den Build bestimmte Darstellung.
Siehe [Installation](../docs/public/INSTALLATION.de.md).
