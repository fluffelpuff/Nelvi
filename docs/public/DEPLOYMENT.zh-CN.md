[English](DEPLOYMENT.md) · [Deutsch](DEPLOYMENT.de.md) · **简体中文**

# Nelvi 1.0.0 – 部署与运维

Nelvi 由 Go Core、File Service、Angular 前端、PostgreSQL、Redis 和 S3 兼容对象存储组成。主机管理器（Host Manager）负责搭建受管运行环境。Compose 文件是内部的构建与运行时约定，而不是另一种安装方式。源代码测试、NDK 构建或容器构建成功，并不构成生产审批的证明。

## 运维文档

| 主题 | 指南 |
| --- | --- |
| 启动与本地安装 | [安装](INSTALLATION.zh-CN.md) |
| 环境变量与访问凭据 | [配置](CONFIGURATION.zh-CN.md) |
| 日志、诊断与维护 | [运维](OPERATIONS.zh-CN.md) |
| 访问边界与加固 | [安全](SECURITY.zh-CN.md) |
| 数据备份与恢复 | [备份与恢复](BACKUP-RESTORE.zh-CN.md) |

在公开运行之前，请替换所有示例密码，配置外部 TLS 和网络边界，在测试环境中验证数据恢复，并逐项完成[发布审批](RELEASE.zh-CN.md)。
