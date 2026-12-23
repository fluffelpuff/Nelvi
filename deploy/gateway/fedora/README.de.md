[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Eigenständiges Gateway unter Fedora

Den **vorhandenen Nginx-Dienst** der Distribution verwenden (`dnf install nginx` und
`systemctl enable --now nginx`), NICHT einen weiteren Gateway-Container oder -Dienst.
Die Vorlage als Nginx-`conf.d`-Include installieren, nachdem
`NELVI_PUBLIC_HOST`, `NELVI_TLS_CERT` und `NELVI_TLS_KEY` durch den echten
Hostnamen und die TLS-Zertifikatspfade ersetzt wurden (`envsubst '${NELVI_PUBLIC_HOST} ${NELVI_TLS_CERT} ${NELVI_TLS_KEY}'` oder gleichwertig).

Die vollständige Konfiguration mit `nginx -t` prüfen, bevor `systemctl reload nginx` ausgeführt wird.

Der Frontend-Compose-Dienst darf unter Fedora nur `127.0.0.1:18080:8080`
veröffentlichen. Den öffentlichen Port :443 besitzt der Nginx des Hosts, nicht
Nelvi-Docker. Dieselbe `NELVI_PUBLIC_ORIGIN=https://<host>` für Core und Browser beibehalten.

Das Host-Gateway nie in das Haupt-Compose-Projekt aufnehmen. Manuelle Root-Operationen
auf Host oder Docker bleiben außerhalb der Autorisierungsgarantien des Wrappers.

## Verwaltete Updates

`./nelvi.sh update` für direkte Container-Updates verwenden.
Das Gateway leitet an den veröffentlichten Loopback-Port der verwalteten Instanz
weiter. Seine externe TLS-Konfiguration muss der Betreiber des Hosts prüfen.
Weder ein historischer Node-Deployment-Wrapper noch ein direktes Compose-Update
auf dem Host wird unterstützt.
