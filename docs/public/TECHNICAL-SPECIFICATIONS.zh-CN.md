[English](TECHNICAL-SPECIFICATIONS.md) · [Deutsch](TECHNICAL-SPECIFICATIONS.de.md) · **简体中文**

# Nelvi 1.0.0 – 技术接口

以下文档是 **Nelvi 1.0.0 权威的公开技术文档**。它们描述的是已实现的接口，而不是未来的功能。文档约定检查会发现可机器校验目录中的变更。

| 主题 | 规范 |
| --- | --- |
| 软件包格式、源清单与构建 | [NAR 与 NDK](NAR.zh-CN.md) |
| 应用的界面与逻辑 | [Nexa](NEXA.zh-CN.md) |
| Core RPC、应用可调用性与错误 | [App API](APP-API.zh-CN.md) |
| 分层的租户归属 | [组织](ORGANIZATIONS.zh-CN.md) |
| 权限与安全边界 | [权限](PERMISSIONS.zh-CN.md) |

## 适用范围限制

- 文档中列出的函数名称**不**保证任何个人权限。服务器会在具体的用户、应用和组织上下文中检查每个请求。
- 成功构建或通过语法校验的软件包，并不能证明窗口可以无误启动，或所有处理程序都能完整执行。
- NDK 源清单（`app.json`）、二进制制品（NAR）和 Nexa 程序是三个不同的层次；它们的字段不得混用。
- 公开区域之外现有的技术文档是检查所用的源材料，但**不是有保证的 1.0.0 接口**。

本文档仍是发布草案；最终发布需要先完成[发布审批](RELEASE.zh-CN.md)中的检查。
