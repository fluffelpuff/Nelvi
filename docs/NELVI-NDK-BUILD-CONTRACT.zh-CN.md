[English](NELVI-NDK-BUILD-CONTRACT.md) · [Deutsch](NELVI-NDK-BUILD-CONTRACT.de.md) · **简体中文**

# Nelvi NDK 发布约定

对 `ndk/`、NAR v1 校验与打包、`src/backend/internal/nar`、`src/backend/internal/narsource` 或 NDK 发布脚本的每一次更改都必须遵守。

1. **共享的规范实现：**NDK 必须使用单体仓库中的 Go 代码 `nelvi/internal/nar` 和 `nelvi/internal/narsource`；不得有分叉的制品编解码器或不一致的校验器。NDK 是独立的模块和产品。
2. **运行时独立性：**发行归档只包含 NDK 可执行文件、帮助/README 和 TypeScript SDK 声明。它们不得嵌入服务器二进制文件、Angular 前端、数据库或 Docker 工具。允许构建时的源代码依赖。
3. **跨平台：**为 `windows`、`linux`、`freebsd` 和 `darwin` 分别构建并打包 `amd64` 与 `arm64` 版本，使用 `CGO_ENABLED=0`；任一目标失败，发布即失败。
4. **安全构建：**`ndk build` 使用 Core 的 NAR 解码器校验生成的制品；无效项目和无效签名都会以关闭方式失败。`ndk create` 不得覆盖项目；`ndk keygen` 不得覆盖私钥，并且必须以严格的权限创建私钥。
5. **强制冒烟测试：**Go 测试覆盖 脚手架 → 校验 → 构建 → 检查 → 签名 → 校验，以及针对格式错误和被篡改制品的否定性测试。交叉编译的二进制文件会在可用的原生 CI 运行器上进行冒烟测试。仅交叉编译并不能验证原生运行。
6. **保持 Docker 上下文分离：**`ndk/` 不会被复制到前端镜像中。不要在 `check:frontend` 中加入读取后端的操作。NDK 测试属于 `check:contracts` / `check:release` 以及单独的 NDK CI。
7. **独立的版本管理：**Nelvi OS 使用根目录下的 `VERSION`；NDK 拥有自己的版本和发布制品。破坏兼容性的 NAR 协议更改必须在同一次提交中更新并测试两套实现。
8. **如实的发布状态：**可构建的二进制文件不能证明能在平台上运行；测试套件成功不能证明 Docker/Angular 构建成功。

检查：

```sh
GOWORK=off go test -C ndk ./...
python3 ndk/tools/release.py
cd src && npm run check:contracts
```

## Nelvi 1.0.0 LLM 工具包约定

- `ndk llm export` 必须在全部八个命令行目标上离线可用。
- 所包含的 API 规范和 Nexa 声明（`src/sdk/nexa/*.nxsh`）与其规范来源逐字节一致（`python3 ndk/tools/sync_llm_kit.py --check`）。
- NDK 导出一个带有 SHA-256 文件清单的可复现 ZIP，并且绝不替换已存在的文件。
- 示例应用源代码由与常规应用相同的 Go NAR 构建器进行校验。
- 内部开发标识不得出现在公开的 LLM 软件包中。
- 完整的文档与 NDK 约定位于前端 Docker COPY 上下文之外；`check:frontend` 不得依赖它。
- 平台发布除了 NDK 二进制文件之外，还在 `llm/` 下包含同一个 ZIP，并另外提供一个带 SHA-256 条目的可下载 ZIP。

## 开发者预览的不变量

- `ndk dev --preview` 必须离线运行，并且只绑定到 `127.0.0.1`；不得有公开监听、远程 API 访问、任意文件提供或伪造的权限。
- 预览是 Workspace 的 Angular 项目 `nelvi-ndk-preview`：即**规范的** Nexa 宿主、标签和窗口组件，而不是它们的副本。`ndk/tools/release.py` 负责构建它，并通过 `ndk/internal/preview/web/` 嵌入构建结果；构建出的文件绝不属于源代码。
- 构建失败和程序错误必须显示在浏览器诊断中；构建失败时不得悄悄显示过时的成功状态。
- 实时重载必须忽略 `dist/`、`.git/` 和 `node_modules/`，以避免无休止的重新构建循环。`ndk dev` 的现有行为必须保持可用。
- 预览展示真实的标签和设计，但并不声称能执行 Core API、具备租户权限或完整集成 Nelvi OS。
- 预览在全部八个目标上都是独立 Go 二进制文件的一部分，并且**不得**把 NDK 依赖引入前端 Docker 上下文。

## Nelvi 1.0.0 VS Code 扩展的不变量

- VS Code 扩展只在 `ndk/vscode/extension/` 下开发，并作为可独立安装的 `.vsix` 发布。它绝不能被放入前端 Docker 源代码上下文中。
- 该扩展提供 NDK 命令。`.nxsh` 文件的语言支持来自 Nexa 扩展，在此不重复实现。
- VSIX 打包是确定性的且离线进行。每个跨平台 NDK 发布中都要恰好包含这个 `.vsix`，并附带 SHA-256 单独发布。
- 构建/校验/诊断/预览命令在显式打开的 Nelvi 应用项目（`app.json`）中，使用带参数数组的 `vscode.ProcessExecution`。不在不受信任的工作区中执行命令；不接受经 shell 插值的输入。
- NDK 校验具有决定性；不受支持的 Core 操作在开发者预览中保持被阻止。
- 公开的 VSIX 元数据和 README 只能提及 Nelvi 1.0.0，绝不能出现内部开发步骤标识。

## Nelvi 1.0.0：离线兼容性约定

- `ndk compatibility --source . --target 1.0.0` 使用属于 Nelvi 1.0.0 的函数列表 `ndk/internal/compatibility/contracts/functions.json`，并据此检查编译后 Nexa 程序的导入。
- 这些数据只从 `src/backend/internal/server/method_registry.go` 和 Nexa 声明生成。
- `python3 ndk/tools/sync_api_reference.py --check` 在 NDK 发布和完整的单体仓库约定检查中都是必需的。
- 已知但不是 `appCallable` 的方法、未知的 API 调用以及缺失的清单权限都会阻止 `ndk build` 和 `ndk validate`。
- 依赖运行时的权限检查会产生警告，绝不会伪造批准。
- 前端 Docker 构建不会新增对后端或 `ndk/` 的依赖。
- 公开的产品版本仍为 `1.0.0`；内部版本标识不得进入 NDK 参考文档或 LLM 文档。

## 应用安装生命周期集成关卡

运行 `cd src && npm run check:ndk-core-integration`，会构建**真正的**独立 NDK 可执行文件，并使用其 `create`、`validate`、`build` 和 `inspect` 命令。该测试会把生成的 `.napp` 上传到一个测试 Core 中，检查管理员安装预览以及摘要和修订版绑定，确认目录和资源的可用性，对其进行更新，验证一次性回滚，停用并重新启用它，最后在撤销组织授权的情况下将其卸载。

预览包含 `operation`、`canInstall`、`currentSha256` 和 `currentVersion`。官方应用管理器会同时提交 `expectedSha256`（制品字节）和 `expectedCurrentSha256`（已安装的修订版；新安装时为显式的空字符串）。Core **在 NAR 存储事务内部**校验后者，并对过时的预览返回 `NAR_INSTALLATION_CHANGED`。不带修订版绑定的旧版 API 客户端仍然兼容；但它们无法获得这种乐观并发保护。手动上传的软件包不能覆盖归属于发行版/部署的或不可替换的制品，也不能更改已安装制品的类型。

该关卡验证的是后端 API 和所交付的应用程序，而不是真正的 Angular 浏览器启动或完整的 Docker 部署。这些仍属于发布检查。
