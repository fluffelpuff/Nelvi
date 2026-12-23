[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# Nelvi 1.0.0


Nelvi 是一个基于浏览器的桌面与应用平台，由 Go Core、Angular 前端和 NAR 应用运行时组成。本代码库正在为产品版本 **1.0.0** 做准备；生产发布尚未确认。

## 入门

### macOS Workspace 应用（DEV）

原生 macOS 客户端使用**与浏览器和 PWA 相同的 Angular Workspace**。交付模式在构建时固定，无法在设置中更改：

```sh
./build-app.sh --url https://你的服务器 --mode serverside --platform mac --arch both
./build-app.sh --url https://你的服务器 --mode clientside --platform mac --arch both
```

- **Serverside**（默认）：Workspace 文件从配置的 Nelvi 服务器加载。不在本地同步 NAPP 资源。
- **Clientside**：同一个 Workspace（包括 Nexa 运行时）随应用一起在本地提供。登录后，只有经 Core 授权的客户端 NAR 资源（程序、语言、素材）会通过现有的资源管理器（Resource Manager）同步、计算哈希，并加密缓存在 macOS 用户存储中。注销时会删除本地缓存。身份、权限、会话以及所有服务器端功能仍由 Core 负责。

两种变体的服务器地址都在构建时固定。归档文件使用不同的 `serverside`/`clientside` 文件名，位于 `dist/desktop/macos/` 下，并且**未签名**。没有实现完整的离线运行，因为登录、应用目录和 Core API 仍依赖服务器。

## 安装与构建

```sh
./nelvi.sh install
./nelvi.sh update
```

主机管理器负责管理所有实例。详情请参阅安装指南。

- [Nelvi 1.0.0 文档](../public/README.zh-CN.md) – 公开手册、架构和接口
- [安装](../public/INSTALLATION.zh-CN.md) – 受管安装与首次启动
- [运维](../public/OPERATIONS.zh-CN.md) – 诊断、维护和日志
- [应用开发](../public/DEVELOPMENT.zh-CN.md) – 使用 Nelvi 开发工具包（NDK）创建自己的应用
- [NDK Nexa 组件](../../ndk/NEXA_COMPONENTS.zh-CN.md) – 所有标签及其属性、插槽和事件
- [NDK Nexa API](../../ndk/NEXA_API.zh-CN.md) – 所有函数及其 Core 方法和权限
- [安全](../public/SECURITY.zh-CN.md) – 运行限制和必要的安全加固
- [发布审批](../public/RELEASE.zh-CN.md) – 尚待提供的发布证明

## 源代码

- `src/backend/` – 用 Go 编写的 Nelvi Core
- `src/frontend/` – Angular 用户界面
- `src/apps/` – 受管的系统应用
- `ndk/` – 跨平台的 Nelvi 开发工具包（独立的 Go 模块）
- `docs/public/` – 公开文档导出的唯一来源
- `docs/` – 文档门户和内部构建约定

## 检查文档

```sh
cd src
npm run check:documentation
npm run export:documentation
```

导出只使用 `docs/public/manifest.json` 白名单中的文件。完整的约定检查与前端 Docker 检查分开运行；构建基础设施需要真实的 Docker 文件上下文，参见[前端构建约定](../NELVI-FRONTEND-DOCKER-BUILD-CONTRACT.zh-CN.md)。

可选的 Compose 容器使用 CGO 编译其 Go 服务，并在 Debian Bookworm 上配合 libpq 运行。

## Docker 构建版本

新构建使用不可变的 UTC 标识 `YY.MM.R.YYMMDDN`（例如 `26.11.0.2611124`），其中每日计数器不带前导零，位数也不固定。历史版本不会重命名。发布状态 *Stable* 与此无关：实际运行的版本由所提供的 Docker 镜像决定。发布系统不会替换正在运行的容器。

发行版品牌（名称、徽标、图标、颜色和 PWA 标识）在前端构建时从 `src/distributions/$NELVI_DISTRIBUTION/` 编译进去。首次启动不需要为此发起 Core HTTP 请求。组织品牌仍与会话绑定。

启动时，浏览器会在显示桌面之前通过 `/nelvi-frontend-version.json`（no-store）检查所交付的前端版本。现有的 Angular PWA 逻辑会自动更新；如果更新未被确认，桌面将保持锁定。没有手动的更新提示横幅组件。常规的应用存储和恢复功能保持不变。
