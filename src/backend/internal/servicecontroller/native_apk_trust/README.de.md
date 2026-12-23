[English](README.md) · **Deutsch** · [简体中文](README.zh-CN.md)

# Vertrauensgrundlagen für native APK-Releases

Der bestehende Docker-Build des Service-Controllers füllt dieses Verzeichnis in
seiner Build-Stage mit den APK-Schlüsseln der nativen Architektur aus dem
offiziellen, per Digest festgelegten Alpine-3.22.0-Image. Kopiert werden nur
öffentliche Schlüssel und eine Architekturkennung. Sie werden in die entstehende
Go-Programmdatei eingebettet; zur Laufzeit eines Jobs wird kein Schlüssel geladen
oder aus einem Manifest übernommen. Dieses Quellverzeichnis hat bewusst keinen
Rückgriff auf ungeprüfte Schlüssel. Reine Quell-Builds ohne das Release-Bundle
können keine Native-v2-Deployment-Richtlinie bilden.
