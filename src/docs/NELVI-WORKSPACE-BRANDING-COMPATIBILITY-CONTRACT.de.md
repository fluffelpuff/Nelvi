[English](NELVI-WORKSPACE-BRANDING-COMPATIBILITY-CONTRACT.md) · **Deutsch** · [简体中文](NELVI-WORKSPACE-BRANDING-COMPATIBILITY-CONTRACT.zh-CN.md)

# Nelvi Workspace — Vertrag zu Branding und Kompatibilität technischer Namensräume

## Produktidentität

Der offizielle, für Menschen sichtbare Produktname dieser Distribution ist **Nelvi Workspace**.

Das offizielle Produktlogo MUSS **Nelvi Workspace** zeigen. Anmelde- und Start-Branding, Dokument- und Fensteridentität, Produktmetadaten und andere Oberflächen auf Produktebene MÜSSEN **Nelvi Workspace** verwenden statt der früheren eigenständigen Produktbezeichnung `Nelvi`.

Abweichende Distributionsvarianten dürfen einen Distributionszusatz anhängen (zum Beispiel **Nelvi Workspace Minimal**) und bleiben dabei in derselben Produktfamilie Nelvi Workspace.

`Nelvi Workspace` ist eine Branding- bzw. Produktidentität. Sie benennt den technischen Namensraum der Nelvi-Plattform und die übergeordnete Marke Nelvi **nicht** um.

## Stabiler technischer Namensraum

Eine Branding-Änderung DARF einen bestehenden technischen Vertrag NICHT allein deshalb umbenennen, damit er zum sichtbaren Produktnamen passt.

Die folgenden etablierten Namensräume bleiben stabil, sofern nicht eine gesonderte, ausdrücklich versionierte inkompatible API-Migration genehmigt wird:

- HTTP-, Datenebenen- und Backend-Routen: `/_nelvi/...`
- RPC-Methoden, Ereignisthemen, Berechtigungen, App- und Komponentenbezeichner und ähnliche Bezeichner mit Namensraum: `nelvi....`
- Umgebungs- und Konfigurationsvariablen: `NELVI_...`
- Binaries, Container, Images und technische Paket- bzw. Artefaktnamen, die ihn bereits verwenden: `nelvi-...`
- Nelvi-Schemata, Medientypen und Protokollbezeichner wie `nelvi.*`, `nelvi/...` und `application/nelvi-*`

Beispiele, die nach dem sichtbaren Rebranding gültig bleiben:

- `/_nelvi/files/upload`
- `/_nelvi/distribution/branding`
- `nelvi.files`
- `nelvi.identity.updated`
- `nelvi.files.use`
- `NELVI_HEALTH_RECOVERY_MIN_INTERVAL`
- `nelvi-core`

## Regel für neue Schnittstellen

Gehört eine neue Schnittstelle zu einem Bereich, der bereits einen etablierten Nelvi-Namensraum bzw. -Präfix hat, MUSS sie dasselbe etablierte Präfix und dieselbe Namenskonvention verwenden.

Beispiele:

- eine neue Backend-eigene HTTP-Route gehört unter `/_nelvi/...`, wenn dieses Subsystem bereits den Nelvi-Namensraum für Backend-Routen verwendet;
- eine neue RPC-Methode, ein neues Ereignisthema oder eine neue Berechtigung verwendet den vorhandenen Namensraum `nelvi.`, wenn ihre Familie so benannt ist;
- eine neue Nelvi-Umgebungsvariable verwendet `NELVI_`;
- ein neues technisches Binary bzw. ein neuer Container in einer bestehenden `nelvi-`-Familie behält `nelvi-`.

Hat ein Subsystem heute bewusst kein Präfix, verlangt dieser Vertrag nicht, allein für das Branding eines zu erfinden. Dann gilt der bestehende Vertrag dieses Subsystems.

## Inkompatible Änderungen

Die Änderung eines technischen Präfixes ist eine API- bzw. Protokollmigration, keine Branding-Aufgabe. Sie erfordert einen eigenen, versionierten Kompatibilitätsplan, einen Migrationspfad und eine Vertragsaktualisierung.

Deshalb DARF die sichtbare Umbenennung

`Nelvi` → `Nelvi Workspace`

für sich allein KEINE technischen Umbenennungen bewirken wie:

- `/_nelvi/...` → `/_nelvi_workspace/...`
- `nelvi.*` → `nelvi.workspace.*` als pauschale Namensraum-Migration
- `NELVI_*` → `NELVI_WORKSPACE_*`
- `nelvi-core` → `nelvi-workspace-core`

Sichtbare UI-Texte, Logos, Titel, Anmelde- und Start-Branding und Produktmetadaten verwenden **Nelvi Workspace**, während diese technischen Verträge im Namensraum **Nelvi** bleiben.
