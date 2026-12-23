[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# Nelvi 1.0.0

这是 **Nelvi 1.0.0 的公开文档草案**。只有在满足[发布审批](RELEASE.zh-CN.md)中的检查项后，才会批准发布。文档草案并不表示该软件已获准用于生产环境。

Nelvi 是一个基于浏览器的桌面和应用平台，由 Go Core、Angular 前端和自有的应用运行时组成。应用通过 Nelvi 应用包格式安装，并由平台统一管理。

## 入门

- [架构](ARCHITECTURE.zh-CN.md) – 组件与职责
- [Workspace 显示模式](WORKSPACE.zh-CN.md) – 桌面、Single App View、移动端启动器布局与触控操作
- [技术接口](TECHNICAL-SPECIFICATIONS.zh-CN.md) – NAR、Nexa、App API、组织与权限
- [强制性桌面 UX 标准](DESKTOP-UX.zh-CN.md) – 桌面应用、对话框、列表与管理界面的统一规则
- [使用 NDK 开发应用](DEVELOPMENT.zh-CN.md) – 创建并构建自己的应用
- [使用 NDK 开发 NService](NSERVICE-DEVELOPMENT.zh-CN.md) – 创建后端服务、使用 SDK 并构建 .nservice 制品
- [安装与运维](DEPLOYMENT.zh-CN.md) – 运维概览与详细指南
- [本地安装](INSTALLATION.zh-CN.md) – Docker Compose 与首次启动
- [配置](CONFIGURATION.zh-CN.md) – 变量、密码与密钥
- [运维与诊断](OPERATIONS.zh-CN.md) – 日志、故障模式与维护
- [安全](SECURITY.zh-CN.md) – 威胁边界与运维者职责
- [备份与恢复](BACKUP-RESTORE.zh-CN.md) – 经过验证的 CLI 命令集与恢复运行
- [文档与版本规则](VERSIONING.zh-CN.md) – 公开版本标准
- [发布审批](RELEASE.zh-CN.md) – 发布前必需的检查

## 文档状态

这些页面是后续公开文档的新基础。NAR、Nexa、App API、组织与权限的技术规范已根据源代码接口进行整合。安装、配置、安全和运维指南依据源代码维护；其实际可用性必须在发布前于真实运行环境中得到确认。未写入文档的功能不得被视为有保证的公开 API。
