[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Workflow — NService-Referenzprojekt

Quellcode einer Referenzanwendung. Das unveränderte, vom NDK erzeugte SDK in `sdk/`, die vorhandene Core-Host-Call-Bridge und den NAR-Paketierungsvertrag verwenden.

Lokal `node --test test/*.test.mjs` ausführen, danach `ndk validate .` und `ndk build`. Das entstandene `dist/org.example.workflow.nservice` über das Admin Center installieren. NService-Container benötigen eine konfigurierte Docker Engine; die Unit-Tests simulieren weder Netzwerkisolation noch ein Docker-Deployment.

Methoden: `run` und `queue-receipt`. Erfordert, dass die Referenzservices `profile` und `documents` installiert, aktiv und derselben Organisation zugeordnet sind. Verwendet den vorhandenen Transport `services.invoke` und die deklarierten Methoden. `queue-receipt` erfordert den vorhandenen PHP-NAR-Worker-Executor auf dem Core-Knoten; der Servicecontainer selbst läuft mit Node.js. Das Beispiel ist bewusst offline: Es führt keine SMTP- oder öffentlichen Internetaufrufe aus.
