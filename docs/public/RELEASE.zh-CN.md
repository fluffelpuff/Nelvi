[English](RELEASE.md) · [Deutsch](RELEASE.de.md) · **简体中文**

# Nelvi 1.0.0 – 发布审批

本文档定义了日后发布 Nelvi 1.0.0 所需满足的要求。它**尚不是发布确认**。

## Beta 1

Beta 1 是一个以稳定性为目标的版本。重点是基础运行和随附的应用：通过 `nelvi.sh` 进行安装与更新、登录、组织、用户、文件、设置、Admin Center、应用安装以及 Compose。

- Native Linux Runtime 及其通过 VNC 提供的图形访问不在 Beta 1 的范围内。该运行时仍处于实验阶段，新安装时默认关闭；只有在主机配置中显式设置才会启用，且更新会保留该设置。对于已启用的 Native 功能，Beta 1 不作任何稳定性承诺。
- Native Linux Runtime 和 VNC 的后续开发将在 Beta 1 之后开始。

## 技术证明

- 成功运行完整的前端与后端测试。
- 成功构建 Angular 生产版本以及实际的 Docker 镜像。
- 在受控的集成环境中启动整个技术栈并测试核心功能。
- 端到端检查 NAR 软件包安装、组织授权、应用启动和应用诊断。
- 检查 NDK 构建和应用示例；区分特定平台的运行时测试与单纯的交叉编译。
- 检查运行配置、备份、恢复、访问凭据和安全假设。

## 强制性集成检查

发布前必须运行 `.github/workflows/nelvi-integration-gate.yml` 中的构建与集成测试。这些测试会构建 Angular 前端的生产版本，检查 Go Core 和 NDK，构建 Compose 技术栈，并检查 HTTP 就绪状态、WebSocket 握手以及内部端点的隔离。生产环境的密钥要求会另行对照 Compose 配置进行检查。

未运行、因缺少依赖而受阻或失败的测试，均不得视为通过。仅凭一次成功的 CI 构建，既不能替代浏览器与用户流程测试，也不能替代使用 PostgreSQL 和对象存储完成的恢复测试。

## 文档

- 将架构、NAR、Nexa、公开 API 和权限与代码进行比对。
- 在真实环境中并对照已记录的代码检查[安装](INSTALLATION.zh-CN.md)、[配置](CONFIGURATION.zh-CN.md)、[运维](OPERATIONS.zh-CN.md)、[安全](SECURITY.zh-CN.md)和[备份与恢复](BACKUP-RESTORE.zh-CN.md)。
- 证明一次包含单独备份的密钥（secrets key）的恢复，并检查重新启动后的运行情况。
- 将旧的开发笔记和内部测试标识排除在公开文档之外。
- 成功运行文档约定检查，包括所有本地链接。

只有在相关环境中实际执行之后，才能将某项检查标记为通过。
