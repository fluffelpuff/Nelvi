[English](ARCHITECTURE.md) · [Deutsch](ARCHITECTURE.de.md) · **简体中文**

# Nelvi 1.0.0 – 架构

## 组件

| 组件 | 职责 |
| --- | --- |
| Nelvi Desktop (Angular) | 用户界面、桌面、窗口与受管应用 |
| Nelvi Core (Go) | 登录、权限、组织与集中式应用控制 |
| Nelvi File Service (Go) | 上传、下载与文件数据通路 |
| PostgreSQL | 持久化数据 |
| Redis | 事件与任务处理 |
| S3 兼容对象存储 | 文件与对象数据 |
| Nelvi NDK (Go) | 面向应用项目与软件包的独立开发工具 |

前端通过 Core 与控制面通信。文件传输经由 File Service 使用独立的数据通路。基础环境由 Docker Compose 提供。

## 应用系统

平台使用扩展名为 `.napp`、`.nservice`、`.naddon` 和 `.nbundle` 的 NAR 软件包。应用使用 Nexa 编写，在客户端中按窗口各自运行于独立的虚拟机内。安装权限、组织授权和用户访问均在服务器端进行检查。

确切的清单（manifest）、API 和权限规则见[技术规范](TECHNICAL-SPECIFICATIONS.zh-CN.md)。本概览不定义任何额外的 API。

## 源代码

单体仓库包含 `src/backend/`、`src/frontend/`、`src/apps/`、`src/sdk/` 和 `ndk/`。NDK 是同一仓库中的独立 Go 模块，与运行栈分开构建。前端 Docker 构建阶段不需要后端 Go 源文件。
