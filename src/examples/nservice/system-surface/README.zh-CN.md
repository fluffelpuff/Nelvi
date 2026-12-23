[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# System-Surface-Smoke（第 6 阶段，需主动启用）

一个最小的 NService 容器，实现了现有的 `nelvi.service/1` 调用封装，以及一个*私有的* `/ui/` HTML/素材/WebSocket 路径。它不引入新的 Docker 控制路径、公开端口、SDK 或可从外部访问的 URL。这是一个诊断用的测试夹具，其本身**不是**受信任的系统界面，也**不会**自动成为官方 Nelvi 发行版的一部分。

在本地使用 `node --test test/*.test.mjs` 运行。使用现有的 NDK 构建：`ndk validate . && ndk build`。若要检验真实的浏览器集成，运维者必须将此服务制品和一个调用它的 NAPP 一起纳入一个**单独审查的不可变发行版**，在 `systemUiSurfaces` 中固定它们的 SHA-256 哈希，并提供系统界面的 HTTPS Origin。手动安装此 NAR 或设置 `system: true` 都不会授权任何界面。常规发行版保持关闭。不要在主机上暴露 7070 端口。

需主动启用的清单的固定路由为 `/ui/`；`surfaceId` 可以是 `smoke`。该服务会发送 WebSocket 回复 `pong`，并以 `ready` 事件回应 Workspace 的 `hello` 消息。`/ui/redirect` 路由会有意尝试外部重定向，并且**必须**被 Core 的反向代理拒绝。

## 可选的预发布环境端到端测试

预构建的源代码 ZIP 包含 `src/distributions/nelvi-phase6-smoke`。在一个隔离的 Docker 安装上设置 `NELVI_DISTRIBUTION=nelvi-phase6-smoke`，为不同的 HTTPS 主机配置 `NELVI_PUBLIC_ORIGIN` 和 `NELVI_SYSTEM_UI_HOST`，然后启动常规的 Nelvi 技术栈。在 Admin Center 中为当前组织启动该测试夹具。在 Test Center 中选择 **System-Surface-Smoke**。Core 在嵌入之前必须强制检查两个 SHA 固定值以及当前组织。
