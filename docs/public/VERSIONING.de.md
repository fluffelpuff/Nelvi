[English](VERSIONING.md) · **Deutsch** · [简体中文](VERSIONING.zh-CN.md)

# Nelvi 1.0.0 – Dokumentations- und Versionsregeln

## Öffentliche Produktversion

Nelvi-Builds verwenden das Schema **`YY.MM.R.YYMMDDN`**, beispielsweise `26.11.0.2611121`.
`R` ist die Revisionsstufe: 0 = Grundversion, 1 = R1, 2 = R2. Im Startmenü erscheint nur `YY.MM` mit optionalem `R1`, `R2` usw.; in Einstellungen die volle installierte Version.
`YY` sind die letzten beiden Ziffern des Jahres aus dem UTC-Build-Datum
`YYMMDD`, `MM` ist dessen Monat und `N` der tägliche Zähler ohne führende Nullen (`1`, `2`, `12`, `192`, …).
Jeder neue Build reserviert genau eine eindeutige Nummer; alle Buildarten teilen den
Zähler. Stable ist eine separate, ausdrückliche Freigabe eines vorhandenen Images.
Die tatsächlich installierte Version wird durch den Docker-Tag bzw. Image-Digest bestimmt.

Die maßgebliche Zielversion der öffentlichen Dokumentation ist **Nelvi 1.0.0**. Öffentliche Handbücher, Installationsanleitungen, Schnittstellendokumentation und Release Notes beschreiben diesen Produktstand ohne interne Entwicklungsschritt-Nummern.

Interne Entwicklungsstände dürfen weiter in technischen Build-Metadaten, Testskripten und nicht veröffentlichten Entwicklungsarchiven unterschieden werden. Diese internen Kennungen sind **kein Bestandteil der öffentlichen 1.0.0-Dokumentation**.

## Quelle der Wahrheit

- Für technische Aussagen gilt der tatsächliche Quellcode und die getestete Schnittstelle.
- Veraltete Protokolle, nicht freigegebene Entwürfe und ersetzte Anleitungen dürfen nicht in die öffentliche Dokumentationsdistribution gelangen.
- Die Dokumentation darf keine Verfügbarkeit, Produktionsfreigabe oder Plattformtests behaupten, die noch nicht nachgewiesen wurden.
- Jede veröffentlichte lokale Verknüpfung muss innerhalb des ausgelieferten Dokumentationspakets auflösbar sein.
- NDK und Betriebssystem dürfen getrennt gebaut werden; die dokumentierte API-Kompatibilität muss gemeinsam getestet werden.

## Sprachen

Die Hauptsprache der Dokumentation ist Englisch. Jedes Dokument gibt es neben der englischen Datei auch auf Deutsch (`.de.md`) und in vereinfachtem Chinesisch (`.zh-CN.md`). Jede Seite beginnt mit Links zu ihren anderen Sprachen. Weicht eine Übersetzung vom englischen Text ab, gilt der englische Text.

## Veröffentlichung

Der öffentliche Export ist eine ausdrückliche **Positivliste** freigegebener Dokumente. Dateien außerhalb dieser Positivliste dürfen nicht versehentlich aufgrund ihrer Lage im Monorepo mitveröffentlicht werden.

## Quellarchiv und erzeugte Artefakte

Die vollständige Nelvi-Quell-ZIP enthält Quellcode, Lockdateien der Abhängigkeiten,
Konfiguration, Ressourcen und Build-Skripte, aber keine kompilierten Anwendungspakete,
Docker-Images, Frontend-Ausgaben oder nativen Host-Binärdateien. Installation und
Update kompilieren die benötigten Artefakte über den bestehenden verwalteten
Build-Prozess. Lokale Build-Ausgaben und ihre Prüfsummen bleiben außerhalb der
Quell-ZIP; das Archiv selbst hat eine eigene SHA-256-Prüfsumme. Die unabhängigen
Plattform-Releases des NDK sind von dieser Unterscheidung nicht betroffen.
