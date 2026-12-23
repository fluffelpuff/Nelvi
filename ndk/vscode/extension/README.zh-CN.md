[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# Nelvi Developer Kit – VS Code 扩展

一个离线工作的 VS Code 扩展（1.0.15），用于为 **Nelvi 1.0.0** 开发应用和容器服务。在 Windows、Linux、FreeBSD 和 macOS 上，只要有兼容的 VS Code 扩展宿主即可使用。

- 命令面板：**Nelvi: Build NAR Artifact**、**Validate Project**、**Check App Compatibility**、**Verify Built Artifact**、**Resolve Service Dependencies**、**Diagnose Project**、**Start Developer Preview** 和 **Open Developer Preview in Browser**。
- 这些命令使用 `PATH` 中已安装的 `ndk` 命令行工具；如位于其他位置，请设置 `nelvi.ndk.executable`。使用前请打开一个包含 `app.json` 或 `service.json` 的文件夹。兼容性分析和浏览器预览仅适用于应用。

在 VS Code 中通过 **Extensions → … → Install from VSIX…** 安装 `.vsix`，或运行 `code --install-extension Nelvi-NDK-1.0.15.vsix`。

该扩展独立打包：它不包含 Go NDK 可执行文件，也不包含 Nelvi OS。默认预览地址为 http://127.0.0.1:4173/，必须先启动预览才能打开。

对于 `.nxsh` 文件，请安装随 Nexa 一起提供的 Nexa 扩展；它会读取 `sdk/nexa` 中的 Nelvi 声明。该扩展不进行任何外部调用，也没有遥测。
