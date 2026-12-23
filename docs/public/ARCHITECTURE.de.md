[English](ARCHITECTURE.md) · **Deutsch** · [简体中文](ARCHITECTURE.zh-CN.md)

# Nelvi 1.0.0 – Architektur

## Komponenten

| Komponente | Verantwortung |
| --- | --- |
| Nelvi Desktop (Angular) | Benutzeroberfläche, Desktop, Fenster und verwaltete Apps |
| Nelvi Core (Go) | Anmeldung, Berechtigungen, Organisationen und zentrale App-Steuerung |
| Nelvi File Service (Go) | Upload, Download und Datei-Datenpfad |
| PostgreSQL | Persistente Daten |
| Redis | Ereignis- und Aufgabenverarbeitung |
| S3-kompatibler Objektspeicher | Datei- und Objektdaten |
| Nelvi NDK (Go) | Eigenständige Entwicklungswerkzeuge für App-Projekte und Pakete |

Das Frontend kommuniziert mit der Steuerung über den Core. Dateiübertragungen nutzen einen getrennten Datenpfad über den File Service. Die Basisumgebung wird durch Docker Compose bereitgestellt.

## App-System

Die Plattform verwendet NAR-Pakete mit den Erweiterungen `.napp`, `.nservice`, `.naddon` und `.nbundle`. Apps sind in Nexa geschrieben und laufen im Client in einer eigenen virtuellen Maschine je Fenster. Installationsberechtigungen, Organisationsfreigaben und Benutzerzugriffe werden serverseitig geprüft.

Die genauen Manifest-, API- und Berechtigungsregeln stehen in den [technischen Spezifikationen](TECHNICAL-SPECIFICATIONS.de.md). Diese Übersicht definiert keine zusätzlichen APIs.

## Quellcode

Das Monorepo enthält `src/backend/`, `src/frontend/`, `src/apps/`, `src/sdk/` und `ndk/`. Das NDK ist ein eigenes Go-Modul im selben Repository und wird unabhängig vom Betriebssystem-Stack gebaut. Die Frontend-Docker-Build-Stufe benötigt keine Backend-Go-Quelldateien.
