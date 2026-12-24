[English](README.md) · [Deutsch](README.de.md) · **简体中文**

<p align="center">
  <img src="src/distributions/nelvi/branding/icon.png" width="96" height="96" alt="Nelvi">
</p>

<h1 align="center">Nelvi</h1>

<p align="center">
  <strong>一个用于管理、日常工作和私有云的自托管一体化系统：浏览器中的完整桌面、内部和公开网站，以及用于开发自有应用的简洁 API。</strong>
</p>

<p align="center">
  <a href="docs/public/README.zh-CN.md">文档</a> ·
  <a href="docs/public/INSTALLATION.zh-CN.md">安装</a> ·
  <a href="docs/public/DEVELOPMENT.zh-CN.md">开发应用</a> ·
  <a href="docs/public/ARCHITECTURE.zh-CN.md">架构</a> ·
  <a href="docs/public/SECURITY.zh-CN.md">安全</a>
</p>

---

> [!WARNING]
> **Nelvi 1.0.0 仍在开发中（DEV）。** 目前还没有正式发布的版本。接口仍可能变化，该软件尚未获准用于生产环境。尚待完成的事项列在[发布审批](docs/public/RELEASE.zh-CN.md)中。

## Nelvi 是什么？

Nelvi 是一个基于浏览器的桌面和应用平台。用户登录后即可获得一个完整的工作区，包含窗口、任务栏和应用，可在台式电脑、平板或手机上使用。管理员以签名软件包的形式安装应用，将其发布给各个组织，并决定谁可以使用什么。一切都运行在你自己的服务器上。

应用使用 **Nexa** 编写，这是一种将界面和逻辑放在同一个程序中的语言。应用只需用 Nelvi Developer Kit（NDK）编译一次，以签名软件包的形式交付，并在浏览器中为每个窗口运行在独立、隔离的虚拟机里。对平台的每一次调用都会在服务器端检查。

## 亮点

| | |
| --- | --- |
| **浏览器中的桌面** | 可移动、可重叠的窗口，任务栏和应用菜单。每个组织还可使用其他显示模式：Single App View、标签页、侧边栏和仪表盘模式。在手机和平板上提供启动器布局和触控操作。 |
| **组织与租户** | 每个身份恰好属于一个主组织。只有经过授权才能访问下级组织。权限按软件包、组织、用户和 API 调用分别检查。 |
| **签名的应用软件包** | 统一的软件包格式（NAR），用于应用（`.napp`）、容器服务（`.nservice`）、扩展（`.naddon`）和软件包集（`.nbundle`）。Ed25519 签名，发布者信任单独管理。 |
| **用 Nexa 编写应用** | 界面和逻辑位于同一个 Nexa 程序中，在客户端中为每个窗口运行在隔离的虚拟机里。Core 不运行任何应用逻辑。 |
| **后端服务（NService）** | 使用 Go、Node.js、Python 或 PHP 编写的容器服务，每个服务都在自己的隔离网络中，并配有自动生成的 SDK，用于配置、密钥、文件、事件和工作进程。 |
| **Compose 网站** | 在工作区中创建页面、保存草稿，并通过独立的公共服务在自己的域名下发布。 |
| **自托管且相互隔离** | 每个实例都运行在自己的 Docker 引擎中（Docker-in-Docker）。更新会保留数据、凭据和设置，上一个发行版也会保留。 |
| **开发工具包** | 适用于 Windows、Linux、FreeBSD 和 macOS 的独立命令行工具：创建、构建、签名、检查和预览应用，另附 VS Code 扩展以及供 AI 助手使用的离线参考工具包。 |

## 内置系统应用

Admin Center · App Store · 组织 · 用户和组管理 · 设置 · 文件 · 预览 · 音乐 · 视频 · 终端 · 密钥 · 网络 · 性能 · 后台管理 · 扩展 · Compose

## 快速开始

**前提条件：** Linux 或 macOS、带 Compose v2 的 Docker、Go 1.27.4 或更新版本、足够的磁盘空间以及空闲的本地端口。

```sh
git clone https://github.com/fluffelpuff/Nelvi.git
cd Nelvi
./nelvi.sh install
```

`nelvi.sh` 在首次启动时会从源代码构建原生的主机管理器，并打开安装向导。向导会询问实例、组织、工作区地址和管理员，生成所有凭据，并在本地构建所有镜像。非交互式安装：

```sh
./nelvi.sh install --instance demo --organization Demo --origin http://localhost:8080 --confirm --plain
```

然后在浏览器中打开 `http://localhost:8080`。其他命令：

```sh
./nelvi.sh            # 所有实例的菜单
./nelvi.sh update     # 在保留数据和设置的情况下更新
./nelvi.sh instances status --json
```

详情：[安装](docs/public/INSTALLATION.zh-CN.md) · [配置](docs/public/CONFIGURATION.zh-CN.md) · [运维](docs/public/OPERATIONS.zh-CN.md) · [备份与恢复](docs/public/BACKUP-RESTORE.zh-CN.md)

## 构建你的第一个应用

```sh
ndk create --id org.example.hello --name "Hello" hello
cd hello
ndk build              # 将应用编译为 dist/org.example.hello.napp
ndk dev --preview      # 实时预览，地址 http://127.0.0.1:4173/
```

一个最小的 Nexa 程序：

```text
@use nelvi "nelvi"

component Main() {
	fn greet() {
		nelvi::Notify("Hello from Nelvi", "success");
	}

	viewnml {
		<section title="Welcome" description="" icon="" variant="">
			<button label="Greet" icon="" tone="primary" presentation="normal" active={false} disabled={false} busy={false} on:click={greet} />
		</section>
	}
}
```

使用 `ndk sign` 为软件包签名，然后通过 Admin Center 安装。构建需要 Nexa 编译器 `nexac`（版本固定在 [`src/nexa-release.json`](src/nexa-release.json) 中）。

详情：[应用开发](docs/public/DEVELOPMENT.zh-CN.md) · [Nelvi 中的 Nexa](docs/public/NEXA.zh-CN.md) · [API 参考](ndk/NEXA_API.zh-CN.md) · [组件](ndk/NEXA_COMPONENTS.zh-CN.md) · [NDK](ndk/README.zh-CN.md) · [NService 开发](docs/public/NSERVICE-DEVELOPMENT.zh-CN.md)

## 架构

```text
 浏览器 / PWA / macOS 应用
 ┌───────────────────────────────────────────────┐
 │ Angular 工作区  ·  每个应用窗口一个 Nexa VM   │
 └──────────────┬────────────────────┬───────────┘
       控制     │ HTTPS / WebSocket  │ 文件数据路径
 ┌──────────────▼──────────┐   ┌─────▼───────────────┐
 │ Nelvi Core (Go)         │   │ File Service (Go)   │
 │ 登录、权限、            │   │ 上传、下载          │
 │ 组织、应用              │   └─────────────────────┘
 └──┬─────────┬────────┬───┘
    │         │        │
 PostgreSQL  Redis   NService 容器（隔离网络）

 以上所有组件都运行在每个实例专属的 Docker 引擎中（DinD），
 由原生主机管理器 ./nelvi.sh 管理
```

| 组件 | 技术 | 职责 |
| --- | --- | --- |
| 工作区 | Angular | 桌面、窗口、显示模式、Nexa VM |
| Core | Go | 登录、会话、权限、组织、应用控制 |
| File Service | Go | 上传、下载和文件数据路径 |
| 主机管理器 | Go | 安装、更新、重新配置、移除 |
| NDK | Go | 开发者命令行工具，独立于运行环境 |
| 数据 | PostgreSQL、Redis、兼容 S3 的存储 | 持久数据、事件和任务、文件 |

更多：[架构](docs/public/ARCHITECTURE.zh-CN.md) · [技术规范](docs/public/TECHNICAL-SPECIFICATIONS.zh-CN.md) · [应用 API](docs/public/APP-API.zh-CN.md) · [NAR 软件包格式](docs/public/NAR.zh-CN.md)

## 仓库结构

| 路径 | 内容 |
| --- | --- |
| [`src/backend/`](src/backend) | Nelvi Core、File Service 以及共享的 Go 包 |
| [`src/frontend/`](src/frontend) | Angular 工作区 |
| [`src/apps/`](src/apps) | 系统应用的源代码 |
| [`src/sdk/`](src/sdk) | 平台为应用提供的 Nexa 声明 |
| [`host/`](host) | `nelvi.sh` 背后的原生主机管理器 |
| [`ndk/`](ndk) | Nelvi Developer Kit（独立的 Go 模块） |
| [`docker/`](docker)、[`deploy/`](deploy) | 容器镜像和部署文件 |
| [`docs/`](docs) | 文档 |

## 文档

所有文档均以英文为主，并提供德文和简体中文版本。请从[文档概览](docs/public/README.zh-CN.md)开始。

| 使用 | 开发 | 运维 |
| --- | --- | --- |
| [工作区](docs/public/WORKSPACE.zh-CN.md) | [应用开发](docs/public/DEVELOPMENT.zh-CN.md) | [安装](docs/public/INSTALLATION.zh-CN.md) |
| [组织](docs/public/ORGANIZATIONS.zh-CN.md) | [Nexa](docs/public/NEXA.zh-CN.md) | [配置](docs/public/CONFIGURATION.zh-CN.md) |
| [权限](docs/public/PERMISSIONS.zh-CN.md) | [应用 API](docs/public/APP-API.zh-CN.md) | [运维](docs/public/OPERATIONS.zh-CN.md) |
| [桌面 UX 标准](docs/public/DESKTOP-UX.zh-CN.md) | [NService 开发](docs/public/NSERVICE-DEVELOPMENT.zh-CN.md) | [NService 管理](docs/public/NSERVICE-ADMINISTRATION.zh-CN.md) |
| [Compose 发布](docs/public/COMPOSE-PUBLISHING.zh-CN.md) | [NAR 格式](docs/public/NAR.zh-CN.md) | [安全](docs/public/SECURITY.zh-CN.md) |
| | [技术规范](docs/public/TECHNICAL-SPECIFICATIONS.zh-CN.md) | [备份与恢复](docs/public/BACKUP-RESTORE.zh-CN.md) |

## 项目状态与版本

Nelvi 的版本遵循 `YY.MM.R.YYMMDDN` 格式，例如 `26.12.0.26122316`。当前版本记录在 [`VERSION`](VERSION) 中。NDK 有自己独立的版本。详情：[版本规则](docs/public/VERSIONING.zh-CN.md) · [发布](docs/public/RELEASE.zh-CN.md)。

当前重点是一个稳定的首个 Beta 版本。远程桌面（VNC）和原生 Linux 应用运行时仍处于实验阶段，不属于首个 Beta 版本。

## 安全

Nelvi 在服务器端检查认证、授权和组织边界；应用运行在隔离的虚拟机中，无法直接访问系统。[安全指南](docs/public/SECURITY.zh-CN.md)描述了运行限制以及运维者需要进行的加固。如发现疑似安全漏洞，请私下告知维护者，不要公开提交 issue。
