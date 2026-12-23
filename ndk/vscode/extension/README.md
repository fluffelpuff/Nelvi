**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Nelvi Developer Kit – VS Code Extension

An offline VS Code extension (1.0.15) for **Nelvi 1.0.0** app and container-service development. Works on Windows, Linux, FreeBSD and macOS wherever a compatible VS Code extension host is available.

- Command Palette: **Nelvi: Build NAR Artifact**, **Validate Project**, **Check App Compatibility**, **Verify Built Artifact**, **Resolve Service Dependencies**, **Diagnose Project**, **Start Developer Preview** and **Open Developer Preview in Browser**.
- Commands use the installed `ndk` CLI from your `PATH`; configure `nelvi.ndk.executable` for a custom location. Open a folder with either `app.json` or `service.json` before using them. Compatibility analysis and browser preview remain app-only.

Install the `.vsix` using **Extensions → … → Install from VSIX…** in VS Code, or run `code --install-extension Nelvi-NDK-1.0.15.vsix`.

The extension is independently packaged: it does not ship the Go NDK executable or Nelvi OS. The default preview is http://127.0.0.1:4173/ and must be started before opening it.

For `.nxsh` files install the Nexa extension that ships with Nexa; it reads the Nelvi declarations in `sdk/nexa`. No external calls or extension telemetry are implemented.
