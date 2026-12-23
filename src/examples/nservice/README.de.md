[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Nelvi-NService-Referenzintegration

Drei vollständige `.nservice`-Quellprojekte, gebaut mit dem **vorhandenen** Quellvertrag des Nelvi-NDK. Es werden keine neue Core-API, kein Speichersystem, kein RPC-Transport, kein Secret-Speicher, keine Dateiübertragung und keine Worker-Warteschlange eingeführt.

## Projekte und Fähigkeiten

1. `profile` — typisierte Organisationskonfiguration, dem Service gehörende Daten und optionale Bindung eines Organisations-Secrets.
2. `documents` — kanonische, bundle-bezogene Upload-/Download-/Versions-Tickets des File Service, Ereignisausgabe.
3. `workflow` — vom Core vermitteltes Service-zu-Service-RPC, Ereignisse mit Namensraum, Benachrichtigungen und die vorhandene PHP-NAR-Worker-Warteschlange.

Alle drei sind `node`-Container-Services; `workflow` bettet zusätzlich einen PHP-NAR-Worker ein. Sie verwenden das vom NDK erzeugte Node-SDK unverändert.

## Lokaler Build (NDK installiert)

```sh
for service in profile documents workflow; do
  (cd "$service" && node --test test/*.test.mjs && ndk validate . && ndk build)
done
```

Die Artefakte werden in das `dist/`-Verzeichnis des jeweiligen Projekts geschrieben; das Release-ZIP enthält diese **unsignierten** Referenzartefakte ebenfalls zur Prüfung. Vor dem Import in den Produktivbetrieb die Artefakte mit dem vorhandenen Befehl `ndk sign` signieren und im Core passendes Herausgebervertrauen einrichten.

## Installation und Organisationen

Das **Admin Center** verwenden, nicht die Background-App. `profile` und `documents` installieren und aktivieren, danach `workflow`. Alle drei über die vorhandene NAR-Organisationsverwaltung derselben Organisation zuordnen. `profile.label`, `documents.max-note-bytes` und `workflow.workflow-name` nach Bedarf konfigurieren. Optional den Alias `integration.token` von `profile` an ein vorhandenes Organisations-Secret binden; die Beispiel-API legt seinen Wert nie offen. Der Workflow hat bewusst zwei ausdrückliche Service-Abhängigkeiten und kann keine nicht deklarierten Methoden aufrufen.

Die aufrufende App bzw. der Administrator muss beim Aufruf dieser APIs die methodenspezifischen Berechtigungen besitzen; die bloße Installation ist keine Autorisierung. Die Worker-Ausführung erfordert zusätzlich die vorhandene PHP-Worker-Laufzeit des Core.

## Ende-zu-Ende-Szenario

`org.example.workflow.run` mit `{"name":"demo","content":"Hello"}` über eine bereits autorisierte App oder Core-Integration aufrufen. Es ruft `org.example.profile.describe` auf, speichert über `org.example.documents.save` eine Notiz, veröffentlicht das Ereignis `org.example.workflow.completed` und erzeugt eine Benachrichtigung. `org.example.documents.read` mit `{"name":"demo"}` liest die Notiz über ein Download-Ticket des File Service. `org.example.workflow.queue-receipt` mit `{"reference":"demo"}` startet den deklarierten NAR-PHP-Worker asynchron. Service- und Worker-Aktivität in Background beobachten; Änderungen im Admin Center vornehmen.

Dies sind Entwicklungsreferenzen, keine funktionsfähige SMTP-Integration und keine Anwendungsoberfläche. Sie werden nicht automatisch in einer Nelvi-Distribution installiert. Echtes Docker-Networking, Herausgebervertrauen und Benutzerautorisierung müssen auf einer laufenden Nelvi-Installation geprüft werden.
