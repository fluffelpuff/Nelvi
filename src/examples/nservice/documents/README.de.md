[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Documents — NService-Referenzprojekt

Quellcode einer Referenzanwendung. Das unveränderte, vom NDK erzeugte SDK in `sdk/`, die vorhandene Core-Host-Call-Bridge und den NAR-Paketierungsvertrag verwenden.

Lokal `node --test test/*.test.mjs` ausführen, danach `ndk validate .` und `ndk build`. Das entstandene `dist/org.example.documents.nservice` über das Admin Center installieren. NService-Container benötigen eine konfigurierte Docker Engine; die Unit-Tests simulieren weder Netzwerkisolation noch ein Docker-Deployment.

Methoden: `save`, `read`, `versions`. Verwendet nur den kanonischen Bundle-File-Service und einmalig verwendbare Transfer-Tickets. `nelvi.files.use` ist erforderlich. Ereignisse tragen den Namensraum `org.example.documents.saved`. Jedes Service-Bundle hat einen eigenen, isolierten Dateibereich.
