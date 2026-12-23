[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# System-Surface-Smoke (Phase 6, Opt-in)

Ein minimaler NService-Container, der den vorhandenen Aufrufumschlag
`nelvi.service/1` und einen *privaten* `/ui/`-Pfad für HTML, Assets und WebSocket
umsetzt. Es werden kein neuer Docker-Steuerpfad, kein öffentlicher Port, kein SDK
und keine von außen erreichbare URL eingeführt. Dies ist ein Diagnose-Fixture,
für sich allein **keine** vertrauenswürdige Systemoberfläche und **nicht**
automatisch Teil der offiziellen Nelvi-Distribution.

Lokal mit `node --test test/*.test.mjs` ausführen. Mit dem vorhandenen NDK bauen:
`ndk validate . && ndk build`. Um die echte Browser-Integration zu prüfen, muss der
Betreiber dieses Service-Artefakt und eine aufrufende NAPP in eine **gesondert
geprüfte, unveränderliche Distribution** aufnehmen, ihre SHA-256-Hashes in
`systemUiSurfaces` festlegen und den HTTPS-Origin für die System-UI bereitstellen.
Eine manuelle Installation dieses NAR oder `system: true` autorisiert keine
Oberfläche. Die normale Distribution bleibt geschlossen. Port 7070 nicht auf dem Host freigeben.

Die feste Route für das Opt-in-Manifest ist `/ui/`; `surfaceId` kann `smoke` sein.
Der Service sendet eine WebSocket-Antwort `pong` und beantwortet die
Workspace-Nachricht `hello` mit einem Ereignis `ready`. Die Route `/ui/redirect`
versucht absichtlich eine externe Weiterleitung und MUSS vom Reverse Proxy des Core
abgewiesen werden.

## Optionaler Ende-zu-Ende-Test auf Staging

Das vorgebaute Quell-ZIP enthält `src/distributions/nelvi-phase6-smoke`. Auf einer
isolierten Docker-Installation `NELVI_DISTRIBUTION=nelvi-phase6-smoke` setzen,
`NELVI_PUBLIC_ORIGIN` und `NELVI_SYSTEM_UI_HOST` für getrennte HTTPS-Hosts
konfigurieren und den normalen Nelvi-Stack starten. Im Admin Center das Fixture
für die aktive Organisation starten. Im Test Center **System-Surface-Smoke**
auswählen. Der Core muss vor dem Einbetten beide SHA-Pins und die aktive
Organisation durchsetzen.
