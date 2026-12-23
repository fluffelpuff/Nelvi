[English](FORCE-MIGRATION.md) · **Deutsch** · [简体中文](FORCE-MIGRATION.zh-CN.md)

# Einmalige FORCE-Umwandlung (nur Entwicklung)

`./nelvi.sh` starten, **Update** wählen, die alte Docker-Installation auswählen, optionale Desktop-Client-Builds festlegen und **Einmalige FORCE-Umwandlung ausführen** bestätigen.

Die Umwandlung baut zuerst das Ziel-Release und führt dann einen logischen PostgreSQL-Export und -Import in ein separates neues Volume aus. Sie behält die alten Docker-Container und -Volumes und schreibt private Journale unter `NELVI_HOME`. Frühere erfolglose Migrationsversuche blockieren die neue Ziel-ID nicht. Bestehende Docker-Volumes, Journalverzeichnisse oder Sicherungen nicht löschen.

Die neue Laufzeit verwendet eine andere Instanz- bzw. Compose-Projektidentität. Öffentliche Ports können mit denen kollidieren, die alte, aber gestoppte Container noch veröffentlichen; für die Sicherheit der Zielports ist der kanonische Host-Launcher zuständig. Eine echte Docker-Migration wurde durch Offline-Tests nicht nachgewiesen.

Der Code für die Umwandlung alter Installationen wird nach erfolgreicher Umwandlung der Maschine aus dem **nächsten** Quell-Build entfernt. Die Version dieses Pakets bleibt `26.11.0.2611174`.
