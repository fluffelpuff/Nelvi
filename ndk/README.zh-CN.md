[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# Nelvi NDK — Nelvi Developer Kit

独立的、跨平台的 NAR v1 应用和容器服务开发命令行工具。NDK 在 Nelvi 单体仓库中维护，并独立于 **Nelvi OS 1.0.0** 分发。NDK 命令行工具有自己独立的工具版本 `1.0.15`。

## 仓库结构

`ndk/` 是 Nelvi 单体仓库中的一个独立 Go 模块（`nelvi/ndk`）。它通过构建时的本地模块替换，导入与 Go 后端*相同的* NAR v1 编解码器和 `narsource` 校验器。它**不**包含也不需要运行中的 Nelvi Core、Docker、PostgreSQL 或 Redis。构建应用需要 `PATH` 或 `NELVI_NEXAC` 中有 Nexa 编译器 `nexac`，其版本与 `nexa-release.json` 一致。从源代码构建需要同级的 `src/backend/` 目录；发布的二进制文件则不需要。

## 当前的语言参考

- [`NEXA_COMPONENTS.zh-CN.md`](NEXA_COMPONENTS.zh-CN.md) 列出所有标签及其属性、插槽和事件。
- [`NEXA_API.zh-CN.md`](NEXA_API.zh-CN.md) 列出所有宿主函数及其 Core 方法和权限，以及所有事件。

两者都与离线兼容性约定一起，由 `src/sdk/nexa` 和 Core 方法注册表生成。它们随平台归档的 `docs/` 目录以及离线 LLM 工具包的 `references/` 目录一起提供。Nexa 语言本身由 Nexa 负责文档。

```sh
python3 ndk/tools/sync_api_reference.py --check
# 修改声明或 Core 方法之后：
python3 ndk/tools/sync_api_reference.py --write
```

## 具有约束力的桌面 UX 规则

规范的桌面设计/交互约定是 [`docs/public/DESKTOP-UX.zh-CN.md`](../docs/public/DESKTOP-UX.zh-CN.md)。它以 `docs/DESKTOP-UX.md` 的形式包含在 NDK 离线 LLM 工具包中。只应用与应用相关的模式。遵循共享的组件和窗口约定，而不是创建应用专属样式、人为的可点击行、重复的管理存储或模拟的生产授权。

## 构建与测试

在单体仓库根目录下：

```sh
GOWORK=off go test -C ndk ./...
GOWORK=off go build -C ndk -o ../ndk-local ./cmd/ndk
python3 ndk/tools/release.py  # 八个平台归档 + SHA256SUMS.txt
```

## 支持的发布目标

Windows、Linux、FreeBSD 和 macOS（Go `darwin`），各自支持 `amd64` 和 `arm64`。交叉编译只能证明可以构建，不能证明在所有目标操作系统上都能成功原生运行。macOS 二进制文件未经公证。在有可用运行器的地方，请在 CI 中配置原生冒烟测试。

## 使用

```sh
ndk create --id org.example.demo --name "Demo" demo
cd demo
ndk validate .
ndk build
ndk inspect dist/org.example.demo.napp
ndk keygen --private ../keys/publisher.key --public ../keys/publisher.pub
ndk sign --key ../keys/publisher.key --key-id publisher dist/org.example.demo.napp
ndk verify --public-key ../keys/publisher.pub --key-id publisher dist/org.example.demo.napp
ndk compatibility --source . --target 1.0.0
ndk dependencies --source . --artifacts ./service-artifacts
ndk dev                  # 监视源文件并重新构建
ndk dev --check --artifacts ./service-artifacts  # 服务运行时检查 + 依赖解析
ndk dev --preview        # 仅限应用的本地浏览器预览，地址 http://127.0.0.1:4173/
```

该制品可以在 Nelvi OS 中进行本地安装。使用 `ndk keygen` 生成 Ed25519 密钥对；将私钥保存在源代码仓库之外。使用 `ndk sign` 签名，使用 `ndk verify` 验证。验证会检查加密完整性，并可以固定预期的公钥；但它并不建立发布者信任。部署授权/发布者信任仍是 Nelvi Core 中一个独立的服务器端决定。`ndk validate --require-signature` 要求制品已签名。

关于原生 Linux 软件包开发，请参见[原生 Linux NAPP](NATIVE_LINUX_APPS.zh-CN.md)。v2 APK 清单可以在 DEV 中构建和签名；在可信解析和运行时集成完成之前，安装仍被阻止。当前的 v1 运行时仍需要经批准的镜像。

## 当前范围

此 NDK 提供应用和容器服务的项目脚手架、`.napp` 和 `.nservice` 的构建/校验、NAR v1 检查、Ed25519 密钥生成、签名和验证、使用规范 NAR 软件包集校验器进行的精确本地服务依赖解析、感知运行时的诊断、变更时重新构建以及 VS Code 任务。`package` 是 `build` 的别名。它可以校验 `.naddon` 和 `.nbundle` 制品。它还使用规范的 NAR `ServiceSpec` 和现有的服务控制器约定，创建、校验、构建、检查和监视基于容器的 `.nservice` 源项目。`dev --preview` 提供基于浏览器的**开发者预览**，而不是完整的 Nelvi OS 运行时。它使用窗口组件和 Workspace 的标签运行已编译的 Nexa 程序，并在更改时实时重新加载；编译器和程序错误显示在其日志中。Core 功能、租户权限、文件访问和窗口管理有意**不**进行模拟：此类调用会返回错误；请在 Nelvi OS 中测试它们。本地服务器只绑定到 `127.0.0.1`，不提供项目目录。VS Code 集成由项目任务组成；语言支持请安装 Nexa 的扩展。


## NService 源项目

使用 `ndk create --type service --runtime go DIR` 创建容器服务。提供 Go、Node.js、Python 和 PHP 的源模板。生成的 `service.json` 包含规范的 NAR `ServiceSpec`；其 `files` 条目只为资源打包添加源目录树中的路径。`ndk build` 生成 `dist/<service-id>.nservice`，`ndk validate` 校验源代码或制品，`ndk dev` 会在源文件更改时重新构建制品。对于容器服务，`ndk dev --check` 会运行本地运行时的语法/构建检查，`--artifacts DIR` 会在每次构建前解析已声明的 `.nservice` 依赖。此流程不会在 Nelvi Core 之外运行服务。仅限应用的 `dev --preview` 模式不用于后端服务。

生成的 SDK 调用现有的、经过认证的 Core host-call 端点，并封装现有能力，例如配置、密钥解析、服务调用、工作进程启动、事件、通知以及现有的 File Service API。只有当服务声明了 `nelvi.files.use` 时，文件传输才会使用由控制器注入的 `NELVI_FILE_SERVICE_URL`；上传/下载使用现有的一次性传输票据。这些 SDK 不会创建第二套传输、存储、文件服务、调度器或权限模型。服务的 HTTP 处理器实现现有的 `nelvi.service/1` `/v1/invoke` 约定。运行时镜像的创建和部署仍由 Nelvi Core 和现有的服务控制器负责。源项目约定请参见 `docs/public/NSERVICE-DEVELOPMENT.zh-CN.md`。

## AI 辅助应用开发（Nelvi 1.0.0 参考工具包）

NDK 可执行文件包含与源代码同步的离线技术参考工具包：

```sh
ndk llm export
# 在工作目录中创建 Nelvi-NDK-LLM-Kit-1.0.0.zip
```

所有 NDK 平台发行包的 `llm/` 目录下都附带同一个 ZIP。将该 ZIP 连同你的应用需求一起上传到 AI 工具。生成代码之前，请先阅读 ZIP 中的 `AI_INSTRUCTIONS.md`。AI 不得假定未记录的 Core 方法模式、运行时权限或浏览器 API。生成的项目仍需要 `ndk validate`、`ndk build`，以及在真实 Nelvi OS 实例上的测试。参考文档由规范的 `docs/public/` 源文件生成：

```sh
python3 ndk/tools/sync_llm_kit.py --check
# 有意修改文档之后：
python3 ndk/tools/sync_llm_kit.py --write
```

`--check` 在完整的文档和 NDK 约定中强制执行，而不是在仅限前端的 Docker 构建上下文中。

## 开发者预览的构建

预览是 `src/` 中的 Angular 项目 `nelvi-ndk-preview`。`release.py` 会构建它并将结果嵌入每个 NDK 可执行文件；这需要 `src/` 中已安装的 npm 软件包。使用普通 `go build` 构建的 `ndk` 没有预览，并会如此提示。使用发布版二进制文件的开发者不需要 Node.js。

生成的容器服务 SDK 会在交互式处理器中保留原始的 Workspace 权限。Go 处理器必须传递所提供的上下文。自主的服务工作保留独立的实例权限；绝不要记录调用凭据，也绝不要在委托被拒绝后回退到实例凭据。

## VS Code 集成（扩展 1.0.15 / Nelvi 1.0.0）

单体仓库在 `ndk/vscode/extension/` 下包含一个可安装的离线扩展。使用以下命令构建 `Nelvi-NDK-1.0.15.vsix`：

```sh
python3 ndk/tools/build_vscode_extension.py
```

通过 **VS Code → Extensions → … → Install from VSIX…** 安装。它为 `ndk build`、`ndk validate`、`ndk verify`、`ndk dependencies`、`ndk doctor` 和 `ndk dev --preview` 添加命令面板条目。需要已安装的 NDK 命令行工具以及包含 `app.json` 或 `service.json` 的受信任工作区；它不嵌入 Nelvi 服务器。全部八个 NDK 发布归档的 `vscode/` 目录下都包含完全相同的 `.vsix`。

## 兼容性检查（Nelvi 1.0.0）

`ndk compatibility [--source DIR|FILE.napp] [--target 1.0.0] [--json]` 会读取已编译程序使用的 Core 函数，并检查它们是否可从应用调用（`appCallable`），以及 `app.json` 是否声明了它们的权限。`ndk build` 和 `ndk validate` 对应用执行相同的检查；错误会阻止构建。未知的函数、标签和属性已经会被编译器拒绝。警告会指出那些授权取决于所访问资源的函数。

离线约定由 `python3 ndk/tools/sync_api_reference.py --write` 生成。静态检查无法证明某个组织授予了某项权限，也无法证明应用在 Nelvi OS 中行为正确。不存在自动的发布者认证。

## NService 参考项目

`../src/examples/nservice/` 下有三个可完整打包的 Node 项目，均由 `ndk create --type service` 创建。它们使用未经修改、由 NDK 生成的 SDK：`profile`（配置/密钥/数据）、`documents`（File Service 票据和事件）以及 `workflow`（已声明的服务间 API、通知和现有的 NAR PHP 工作进程）。每个项目都包含 `node --test` 功能测试，并可以使用 `ndk validate .` 和 `ndk build` 检查。整数类型的配置默认值现在也在现有的 NAR 源构建中被规范编码；嵌入的 PHP 工作进程获得现有的 NAR 资源类型 `php`。不引入新的 RPC、文件存储、工作进程或权限机制。
