[English](NSERVICE-DEVELOPMENT.md) · [Deutsch](NSERVICE-DEVELOPMENT.de.md) · **简体中文**

# 使用 NDK 开发 NService — Nelvi 1.0.0

本指南介绍基于容器的 `.nservice` 服务当前的源项目与构建流程。NDK 会从服务源项目生成一个规范的 NAR v1 服务制品。运行时、权限、安装、镜像构建和容器生命周期仍由现有的 Nelvi Core 和 Service Controller 负责。

## 创建项目

NDK 为现有的源运行时 Go、Node.js、Python 和 PHP 提供服务项目模板：

```sh
ndk create --type service --runtime go --id org.example.mail --name "Mail Service" ./mail-service
```

其他可用的源模板为 `node`、`python` 和 `php`。现有的运行时 `binary` 仍可用于手动提供的可执行文件；它没有源代码模板，因为 NDK 无法为开发者生成跨平台的可执行程序。

## 项目结构

生成的项目包含：

- `service.json` – 源项目元数据以及规范的 `nar.ServiceSpec` 约定
- 运行时入口点
- 所选语言的本地 NService SDK 实现
- 对于 Go，另外还有 `go.mod`
- `.gitignore` 和一份简短的项目说明

`service.json` 中的 `files` 列表将本地源文件与现有的 `nar.ServiceContainerFile` 字段 `resource`、`path` 和 `executable` 关联起来。构建器将这些源文件读取为 NAR 资源，并把得到的资源引用写入 `service.container.files`。运行时和 API 字段直接解码到 `nar.ServiceSpec` 中；不存在第二套服务运行时模型。

## 构建与检查

```sh
cd mail-service
ndk doctor
ndk validate .
ndk build
ndk inspect dist/org.example.mail.nservice
ndk verify dist/org.example.mail.nservice --public-key publisher.pub
ndk dependencies --source . --artifacts ./service-artifacts
ndk dev --check --artifacts ./service-artifacts
```

默认情况下，制品生成在 `dist/<service-id>.nservice`。`ndk build` 与 `ndk package` 等效。项目文件发生变化时，`ndk dev` 会重新构建服务制品。使用 `--check` 时，NDK 还会运行本地语言检查（Go：`go test ./...`，Node.js：`node --check`，Python：AST 语法检查，PHP：`php -l`）。`--artifacts DIR` 会在每次构建前根据本地 `.nservice` 制品解析声明的服务依赖。这不会在 Nelvi 运行时之外启动任何服务。应用的浏览器预览不适用于服务。

构建器使用与 Nelvi Core 相同的 NAR v1 校验。它会检查资源引用、运行时、入口文件、容器路径、健康检查、API 方法、权限、配置、密钥、工作进程和服务依赖等内容。通过符号链接指向项目目录之外的源文件会被拒绝。

## SDK 与 Core 集成

这些模板封装了现有的经过身份认证的 host-call 约定 `nelvi.service/1`。它们使用由现有 Service Controller 设置的环境变量：

- `NELVI_CORE_URL`
- `NELVI_SERVICE_TOKEN`
- `NELVI_SERVICE_API_PORT`
- `NELVI_FILE_SERVICE_URL` – 仅在声明了 `nelvi.files.use` 时提供

SDK 客户端调用现有的 Core 主机桥。它不实现自有的 RPC 传输、存储、密钥存储或文件服务。用于配置、密钥、服务调用、事件和通知的方法都委托给现有的 host call。文件访问和文件传输使用现有的 `files.*` host call、现有的 File Service 数据面及其短期有效的传输票据。

进行文件操作时，服务必须在其顶层 `permissions` 列表中显式声明 `nelvi.files.use`。只有这样，现有的 Service Controller 才会注入 `NELVI_FILE_SERVICE_URL`。没有这一能力，文件传输将不可用。为此，各 SDK 提供 `fileRoots`/`FileRoots`、`listFiles`/`ListFiles`、`statFile`/`StatFile`、`createFileFolder`/`CreateFileFolder`、`moveFile`/`MoveFile`、`deleteFile`/`DeleteFile`、`listFileVersions`/`ListFileVersions`、`restoreFileVersion`/`RestoreFileVersion`、`uploadFile`/`UploadFile` 和 `downloadFile`/`DownloadFile`（各采用该语言惯用的写法）。Go、Node.js 和 Python 以流的方式传输文件；PHP 以字符串形式接收上传内容，以流资源形式提供下载。

模板按照 `nelvi.service/1` 提供一个私有的 `POST /v1/invoke` 端点。它仅用于由 Core 中转的服务 API 调用。服务 API 端口不会在主机或公共网络上发布。每个方法的权限都必须在 `service.apiMethods` 中声明，并且还必须包含在服务制品顶层的 `permissions` 列表中。

所提供的示例方法 `ping` 演示了一次服务调用以及一次通过 `data.set` 进行的 host call。它只是一个模板，而不是额外的 Core 功能。

## 配置、密钥与依赖

在 `service.configuration` 下声明配置字段，在 `service.secrets` 下声明密钥别名，在 `service.serviceDependencies` 下声明服务依赖。请为此使用现有的 NAR 字段和规则。实际的密钥值既不应写入 `service.json`，也不应写入源代码或已签名的制品。管理员稍后会通过 Nelvi 的集中管理将组织密钥绑定到声明的别名上。

服务之间的调用需要现有的能力 `nelvi.services.invoke`。Core 会在每次调用时检查声明的依赖、目标版本、API 方法、组织归属和权限。

## 签名与依赖

`ndk sign` 使用 Ed25519 对构建好的 NAR 制品进行签名。`ndk verify` 检查加密签名，并可选择通过 `--public-key` 和 `--key-id` 绑定到预期的发布者密钥。`ndk validate --require-signature` 会拒绝未签名的制品。仅有有效签名并不代表发布者受信任；这一点仍由 Nelvi Core 的安装策略单独决定。

`ndk dependencies --source DIR --artifacts DIR` 根据本地 `.nservice` 制品解析在 `nar.ServiceDependency` 中声明的依赖。版本信息需精确匹配。API 方法以及双方所需的权限由规范的 NAR 软件包集校验器进行检查；NDK 不保留这些规则的自有副本。

## 运行时与安装

NDK 生成 `.nservice` 制品。特定于运行时的镜像构建、容器启动、健康检查和生命周期仍由现有的 Nelvi Service Controller 负责。NDK 构建成功并不说明某个服务已经在真实的 Nelvi 安装中完成安装、配置或实际测试。
