[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Verwaltete Laufzeit (interne Architektur)

Nelvi verwendet pro verwalteter Instanz einen eigenen inneren Docker-Daemon. Die
Docker-Engine des Hosts trägt die Instanz, ihre Daten-Volumes und Zugangsports;
sie betreibt den Nelvi-Service-Stack und App-Workloads nicht direkt. Der
Go-Host-Manager legt die innere Engine an und prüft sie. Ein alternativer
Engine-Modus wird nicht angeboten.

`./nelvi.sh install` und `./nelvi.sh update` aus dem Quell-Release verwenden.
`./nelvi.sh runtime audit --instance ID --json` prüft Zugehörigkeit und
Daemon-Identität. Die Engine ist nur über ihren internen Unix-Socket erreichbar;
die äußere Docker-API wird nicht an innere App-Workloads weitergegeben.

Die eigenen Volumes `nelvi-dind-ID-engine-data` und
`nelvi-dind-ID-installation-data` enthalten den Zustand des inneren Daemons und
die Installationsdateien. Sie nicht entfernen und das Wartungsjournal nicht umgehen.

Die Bereitstellung nativer Images ist unabhängig von der verwalteten
Internetfähigkeit. Die aktuelle Umsetzung des nativen Egress erfordert eine
verifizierte äußere Linux-Grenze und ein Inventar des Betreibers. Docker Desktop
bleibt bei reinen Images, bis diese Grenze umgesetzt und getestet ist. Kein nur
innerer Guard gewährt Internetzugang.
