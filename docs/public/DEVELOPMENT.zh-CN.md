[English](DEVELOPMENT.md) · [Deutsch](DEVELOPMENT.de.md) · **简体中文**

# Nelvi 1.0.0 – 开发应用

Nelvi 开发工具包（NDK）从单体仓库（monorepo）构建为一个独立的 Go 命令行工具。它支持 Windows、Linux、FreeBSD 和 macOS。仅创建软件包既不需要 Docker，也不需要运行中的 Nelvi Core。

在创建或修改桌面应用之前，必须遵守[具有约束力的桌面 UX 标准](DESKTOP-UX.zh-CN.md)。其中描述的模式只在需要相应功能时才应用；UX 实验室不是后端或权限系统。

## 构建 NDK

需要 Go 1.27.4 或更高版本。在项目根目录下：

```sh
GOWORK=off go test -C ndk ./...
GOWORK=off go build -C ndk -o ../ndk-local ./cmd/ndk
./ndk-local version
```

在 Windows（PowerShell）下，对应的源码构建命令为：

```powershell
$env:GOWORK = "off"
go test -C ndk ./...
go build -C ndk -o ../ndk-local.exe ./cmd/ndk
.\ndk-local.exe version
```

NDK 从单体仓库构建，构建完成后无需运行中的 Core 即可使用。源码构建仍需要 `src/backend/` 下共享的 NAR 代码。

## 创建应用项目

在搜索路径中已安装 `ndk` 的情况下：

```sh
ndk create --id org.example.demo --name "Demo" demo
cd demo
ndk validate .
ndk build
```

对于新的纯 Compose 应用，创建时可以选择 `--target compose`。公开的本地访客视图必须由开发者通过 `--guest-access` 显式开放；此外，网站管理员还必须开放相应的已发布应用槽位。`--target both` 允许创建一个有意同时面向两种运行时开发的软件包。不带参数时，NDK 创建新的 Workspace 应用。现有的 NAR 软件包保持不变。

```sh
ndk create --target compose --guest-access --id org.example.webform webform
cd webform && ndk build
```

此选项**不会**为匿名访客启用任何 Core API，也不能替代已签名的 NAR 软件包构建或真正的浏览器安全检查。

应用项目包含一个 `app.json` 清单、一个用 Nexa 编写的界面（`ui/*.nxsh`）以及 Nelvi 的 Nexa 声明（`sdk/nexa`）。构建时需要 `PATH` 中的 Nexa 编译器 `nexac`，或者设置环境变量 `NELVI_NEXAC`。完成的 `.napp` 位于项目文件夹 `dist/` 中，之后可由获得授权的管理员在 Nelvi OS 中安装和授权。

`ndk dev` 会监视项目文件，并在发生更改时重新构建。使用 `--preview` 时，还会启动一个本地浏览器预览：

```sh
ndk dev --preview
# Browser: http://127.0.0.1:4173/
# Optional: ndk dev --preview --port 4180
```

预览可在无 Docker、无运行中 Nelvi Core 的情况下离线工作。它使用与 Workspace **相同的窗口和界面组件**运行编译后的程序。文件更改会自动重新构建并通过实时重载生效；编译错误和程序错误显示在页面日志中。

预览中没有 Core 功能、文件访问和权限：此类调用会报错。窗口管理必须在 Nelvi 实例上测试。预览服务器只绑定到 `127.0.0.1`，并且不会提供显式预览数据之外的任何项目文件。实际的应用启动仍须在 Nelvi OS 上检查。

## 检查与 Nelvi 1.0.0 的兼容性

`ndk compatibility --source . --target 1.0.0` 从编译后的程序中确定所使用的 Core 功能，并检查 `appCallable` 和已声明的静态权限。使用 `--json` 时，会输出机器可读的错误和警告。`ndk validate` 和 `ndk build` 也会考虑同样的错误。

```sh
ndk compatibility --source . --target 1.0.0
ndk compatibility --source dist/org.example.demo.napp --json
```

目前 **1.0.0** 是唯一可用的目标版本规范；不得假定其他目标版本兼容。与资源相关的动态服务器权限无法离线检查，会产生警告。仅声明某项权限**不会**授予任何访问权。检查成功并不是安全认证，也不能替代在真实 Nelvi OS 实例上的权限测试和启动测试。

## 界定

NDK 与 Nelvi OS 共用来自共享 Go 代码库的软件包定义。已签名的文件并不会自动被某个 Nelvi 实例授权安装。

## 接口参考

开发时请遵循 [NAR 软件包与清单规则](NAR.zh-CN.md)、[使用 Nexa 编写的应用](NEXA.zh-CN.md)以及[应用 API](APP-API.zh-CN.md)。

## 其他 NDK 命令

该命令行工具还支持 `ndk inspect FILE.napp`、`ndk doctor`、`ndk keygen --private FILE [--public FILE]`、`ndk sign --key FILE [--key-id ID] ARTIFACT`，以及作为 `ndk build` 别名的 `ndk package`。`ndk validate` 接受源目录和有效的 NAR 制品；打包仍是一项离线任务。签名既不能替代应用授权，也不能替代受信任的发布者密钥。

## 操作系统与发布限制

共享的 Go 命令行工具分别为 Windows、Linux、FreeBSD 和 macOS 的 AMD64 与 ARM64 构建。交叉编译**不能**证明在每个目标系统上都能成功原生运行。macOS 版本不会自动由 Apple 公证。实际运行应用仍需要相匹配的 Nelvi OS 实例。

将 NDK 纳入单体仓库不会改变 [Nelvi OS 技术栈](INSTALLATION.zh-CN.md)的安装或运维要求。

## 借助 AI 使用 NDK 开发应用

NDK 包含一个独立的、可离线导出的 **Nelvi 1.0.0 LLM 工具包**，其中有经过检查的 API 规范、Nexa 声明、固定的开发规则以及可校验的应用示例：

```sh
ndk llm export
# 结果：Nelvi-NDK-LLM-Kit-1.0.0.zip
```

该 ZIP 可作为参考提供给 AI 开发工具。具有约束力的仍是 Nelvi 运行时未经改动的源约定。如果缺少 Core 请求模式（schema），AI 必须明确标出这一空缺，而不是编造参数。`ndk validate` 和 `ndk build` 不能替代在 Nelvi OS 上真正的应用启动测试。

## VS Code 扩展

官方的 **Nelvi Developer Kit** 扩展以 `Nelvi-NDK-1.0.15.vsix` 形式提供，可通过 **Extensions → … → Install from VSIX…** 安装：

```sh
code --install-extension Nelvi-NDK-1.0.15.vsix
```

对于 `.nxsh` 文件，还需要 Nexa 的 VS Code 扩展；它会读取 `sdk/nexa` 中的声明。命令面板为应用项目和服务项目提供 **Nelvi: Build NAR Artifact**、**Validate Project** 和 **Diagnose Project**。兼容性分析和浏览器预览等应用专属命令仅对应用项目可用。前提是在 `PATH` 中已安装 NDK 命令行工具，或者设置 `nelvi.ndk.executable`。该扩展需要一个受信任的、已打开的、含有 `app.json` 或 `service.json` 的项目文件夹。

开发者可以在不依赖 npm 的情况下，从单体仓库将扩展打包为 VSIX：

```sh
python3 ndk/tools/sync_vscode_reference.py --check
python3 ndk/tools/build_vscode_extension.py
```

编辑器检查**不能**替代完整的 `ndk validate .` 检查，也无法确认 Core 权限或实际的应用启动。

### Compose：声明式实体（Entity）表单

对于具备所需 Entity 能力的已签名 Compose 应用，Compose 页面检查器可以选择添加一个声明式访客表单，以及访客自有记录的只读列表。选择应用，启用 Entity 表单，填写已注册的 Entity 类型，添加最多 12 个带类型的字段，应用该块，然后保存并发布。该表单使用与应用相同的已认证访客槽位，不会授予额外权限。对所有 Entity 操作而言，已签名的应用清单和访客的 IAM 权限仍是必需的。

关于基于容器的后端服务，请参见[使用 NDK 开发 NService](NSERVICE-DEVELOPMENT.zh-CN.md)。应用和服务仍使用相同的 NAR v1 基础和现有的 Core 约定。
