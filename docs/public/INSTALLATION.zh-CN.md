[English](INSTALLATION.md) · [Deutsch](INSTALLATION.de.md) · **简体中文**

# Nelvi 1.0.0 – 安装

当前开发状态尚未获准用于生产环境。前提条件：带有 Compose v2 的 Docker、充足的存储空间以及空闲的本地端口。

## 安装

```sh
./nelvi.sh install
```

选择语言后，系统配置会在一个共享菜单中显示所有安装参数。版本（Edition）、构建模式、实例名称、组织、Workspace 地址、可用的主机端口、Compose 以及管理员创建均可独立编辑，并可在启动前再次修改。主机管理器负责管理运行环境并生成所需的访问凭据。公开 Compose 发布选项仍是一项产品功能。

如需经明确确认的非交互式安装：

```sh
./nelvi.sh install --instance demo --organization Demo --origin http://localhost:8080 --confirm --plain
```

### 局域网中的 Basic 版

Basic 安装不需要已注册或已验证的 Workspace 域名。若要通过局域网直接以 HTTP 访问，请提供本地 IPv4 地址或主机名并显式指定端口，例如：

```sh
./nelvi.sh install --instance demo --organization Demo --edition basic --origin http://192.168.1.20:8080 --confirm --plain
```

请根据自己的主机调整该地址。对于非回环（non-loopback）的 HTTP 地址，主机管理器会在所有 IPv4 接口上发布 Workspace 端口。而 `http://localhost:8080` 则将发布范围限制在回环接口。HTTPS 访问仍使用现有的 TLS 反向代理路径。Basic 版不会自动注册域名。另外验证过的 Workspace 域名会保留其访问策略；Compose 域名不会用作 Workspace 的访问入口。

HTTP 会在不使用 TLS 的情况下传输登录数据和内容。请仅在可信网络中使用 HTTP，并相应地限制端口。在未加密的局域网 HTTP 下，外部身份提供方、安全上下文之外的 PWA Service Worker 以及隔离的 HTTPS 系统界面均不可用。此 DEV 工作状态尚未实现 IPv6 直接发布。

### Enterprise 版：Admin Workspace 与 Consumer Workspace

```sh
./nelvi.sh install --instance enterprise --organization Demo --edition enterprise --origin http://localhost:8080 --confirm --plain
```

对于新的 Enterprise 实例，`--origin` 是 Admin Workspace 的地址。Consumer 发布会自动使用一个从 8081 起的独立空闲主机端口，且仅绑定在 `127.0.0.1` 上。如有需要，可以通过 `--consumer-port PORT` 显式指定该端口。安装程序会输出实际的 Consumer HTTPS 上游地址；它也以 `consumerHostPort` 保存在实例配置中。两个端口通往同一个 Core，但经由不同的监听器。首次设置不需要域名。

若要提供公开的 Consumer 访问，必须在 Admin Center 中验证并分配一个 Workspace 域名。现有的外部 HTTPS 反向代理（参见 `deploy/workspace-tls.nginx.example.conf`）必须为该域名使用 **Consumer 上游**，而不是 Admin 端口。代理必须终止 TLS、保留已验证域名的 Host，并转发 WebSocket 升级请求。DNS、有效证书和外部代理是公开 HTTPS 运行的前提条件；在此工作状态下 Nelvi 不签发证书。没有这些前提条件时，Consumer 端口仍只是本地上游，而不是公开的 HTTP 服务。

现有的 Enterprise DEV 实例不会迁移到新的 Workspace 架构。新安装直接使用分离的访问入口。常规更新和日后的版本切换仍属于共享的主机约定；完整的重新配置尚未完成。

### 主机端口

TUI 在系统概览中直接提供端口配置。使用 HTTP 时，Workspace/Admin 端口与 Workspace 地址中的端口一致。在 TUI 中修改端口会同时更新该地址。使用 HTTPS 时，本地上游端口可以独立于外部 HTTPS 端口进行选择。未设置的 Consumer、Compose 和 HTTPS 上游端口会自动分配。所选的端口号不得重叠。

```sh
./nelvi.sh install --instance enterprise --organization Demo --edition enterprise --origin https://admin.example.com --workspace-port 9080 --consumer-port 9081 --compose --compose-port 9300 --confirm --plain
```

在此示例中，三个本地上游都保持在回环接口上。Consumer 端口仅适用于 Enterprise 版，Compose 端口仅在启用 Compose 时允许设置。显式的 CLI 端口接受 1–65535；如需自动选择，请省略相应参数。使用 HTTP 时，`--workspace-port`（如已提供）必须与 `--origin` 中的端口一致。端口分配保存在现有的实例配置中，并在激活前与实际的 Docker 绑定进行核对。

## 更新与诊断

```sh
./nelvi.sh update
./nelvi.sh instances status --json
./nelvi.sh runtime audit --instance demo --json
```

### 更改版本与 Consumer 端口

即使发行版本和构建模式保持不变，共享的更新路径也接受对版本（Edition）或 Enterprise Consumer 端口的更改：

```sh
./nelvi.sh update --plain --instances demo --edition enterprise --confirm
./nelvi.sh update --plain --instances demo --consumer-port 9081 --confirm
./nelvi.sh update --plain --instances demo --edition basic --confirm
```

仅当恰好只有一个根组织时，才允许切换到 Basic 版。在 Enterprise 版保持不变时，除非显式更改，Consumer 端口会被保留。若确有更改，会使用现有的维护与恢复日志；未更改的配置不会触发新的维护过程。上一次成功且实际不同的发行制品状态会作为前一个发行版受到保护。外部 HTTPS 转发必须与实际发布的 Consumer 端口相匹配。其他网络设置同样可以在共享的更新菜单中修改。

### 启用或停用 Compose 发布

对于完整 Nelvi 发行版中单个选定的实例，可以在更新菜单中或通过 CLI 启用和停用 Compose 发布，无需更换版本：

```sh
./nelvi.sh update --plain --instances demo --compose-mode on --compose-port 9300 --confirm
./nelvi.sh update --plain --instances demo --compose-mode off --confirm
```

如果未显式指定模式，则保留原有设置。启用时若未指定端口，会自动选择一个空闲端口。停用时会移除相关的系统容器和端口发布，但不会删除持久化数据。之后 Compose 应用重新受可选发行规则的约束。外部代理设置不会被更改。其余可选运行时组件的选择尚未完全实现。

现有实例必须通过主机管理器进行管理。旧的直接 Docker 开发安装不会被自动迁移或删除。经过验证的发行制品以及对持久化数据的保护仍然具有约束力。在进行更改之前，请先备份数据。在 Linux 和 Docker Desktop 上的完整实际验收尚未完成。

## 桌面应用

独立的桌面构建保持不变。参见[开发文档](DEVELOPMENT.zh-CN.md)。
