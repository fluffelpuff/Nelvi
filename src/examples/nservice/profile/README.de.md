[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Profile — NService-Referenzprojekt

Quellcode einer Referenzanwendung. Das unveränderte, vom NDK erzeugte SDK in `sdk/`, die vorhandene Core-Host-Call-Bridge und den NAR-Paketierungsvertrag verwenden.

Lokal `node --test test/*.test.mjs` ausführen, danach `ndk validate .` und `ndk build`. Das entstandene `dist/org.example.profile.nservice` über das Admin Center installieren. NService-Container benötigen eine konfigurierte Docker Engine; die Unit-Tests simulieren weder Netzwerkisolation noch ein Docker-Deployment.

Methoden: `describe` (typisierte Konfiguration und dem Service gehörende Daten), `credential-ready` (liefert nur, ob der optionale Organisations-Secret-Alias `integration.token` gebunden ist). Administratoren müssen ein Secret binden, bevor `credential-ready` verwendet wird. Secret-Werte nie offenlegen.
