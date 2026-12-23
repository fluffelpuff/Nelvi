[English](NELVI-FRONTEND-DOCKER-BUILD-CONTRACT.md) · [Deutsch](NELVI-FRONTEND-DOCKER-BUILD-CONTRACT.de.md) · **简体中文**

# Nelvi – 具有约束力的前端 Docker 构建约定

**状态：强制。**适用于对前端、`src/tools`、NAR/Nexa 应用系统以及发布和构建脚本的每一次更改。也适用于小型热修复和今后所有的 RC 版本。

## 不变量

1. **Docker 构建上下文具有决定性。**前端构建阶段只能访问 `docker/frontend/Dockerfile` 通过 `COPY` 实际提供的文件。目前这些文件是 `src/package*.json`、Angular 配置、`src/frontend`、`src/apps`、`src/tools`，以及一份用于检查的只读 Dockerfile 副本。**`src/backend` 明确不会被复制到前端镜像中。**
2. **前端测试中不得读取后端文件。**检查 Go 源代码、后端注册表、发行版或其他未被复制的文件的测试，不得在 `check:frontend` 中运行。组合约定必须支持分别面向前端和完整源代码树的变体。后端断言保留在 `check:contracts` 中；测试不得在没有替代的情况下被删除。
3. **每次构建都失败即关闭（fail closed）。**`npm run check:frontend` 必须在开始时检查约定本身，仅使用 Docker 构建中可用的文件再次运行完整测试套件，并通过变异测试证明有意的后端文件访问会以 `ENOENT` 失败。这样，该检查也自动成为 `npm run build:frontend` 的一部分。
4. **Dockerfile 与范围必须保持同步。**范围测试会将构建阶段的 `COPY` 指令与 `src/tools/test-frontend-build-context.mjs` 中经批准的列表进行比对。若要有意更改，必须有意识地同时调整两边。无法识别的 `COPY` 变体或缺失的输入文件都是严重错误。
5. **真正的 Angular 生产构建是发布条件。**静态 JS 检查不能替代 `ng build --configuration production`。发布之前必须有一次成功的 `docker build -f docker/frontend/Dockerfile .`。CI 工作流 `.github/workflows/frontend-docker-build-contract.yml` 会在推送和拉取请求时正好执行这一构建。红色结果会阻止发布审批；仓库的分支保护必须把该检查配置为必需项。
6. **隔离测试必须能看到已安装的 npm 依赖。**Docker 构建阶段会在复制前端源代码*之前*运行 `npm ci`。来自 `test-frontend-build-context.mjs` 的临时源代码范围必须链接这一现有的 `node_modules`（而不是重新安装或完整复制），以便 `test-app-resource-manager.mjs` 中的 `require('typescript')` 准确找到项目专用的编译器。检查必须验证实际的模块解析。**禁止**使用全局的 `npm root -g`：Node Docker 镜像不应安装全局编译器。
7. **不得虚报成功。**如果无法运行 Docker 构建，则记录为*未验证*。仅源代码测试成功不能视为 Docker 构建成功。

## 所有前端约定测试的路径规则

前端测试既在单体仓库中运行，也在工作目录为 `src/` 的隔离 Docker 构建阶段中运行。因此，读取文件时必须始终使用相对于 `src/` 的路径，例如 `apps/settings/ui/settings.nxsh`（而不是 `../src/apps/settings/ui/settings.nxsh`）。这同样适用于 `frontend/` 和 `tools/`。

`src/tools/test-frontend-build-contract.mjs` 会遍历 `check:frontend` 中实际调用的脚本（包括嵌套的 `npm run` 命令），并在代价高昂的隔离测试运行**之前**就禁止此类仓库路径。隔离测试套件仍作为第二项、具有决定性的检查保留。测试不得悄悄跳过缺失的文件。

## 强制性的开发与发布检查

在 `src/` 目录下：

```sh
npm run check:frontend                # 自动包含范围检查和否定性测试
npm run check:contracts               # 所有完整的后端约定
npm run check:frontend:production     # 需要 npm ci / Angular 依赖
```

在项目目录下：

```sh
docker build --progress=plain -f docker/frontend/Dockerfile -t nelvi-frontend:contract .
```

此外，`src/` 目录中的 `npm run check:release` 是完整的发布测试运行。手动的 `check:frontend:docker-context` 仍作为单独的诊断命令保留。

## 新的前后端共享约定的处理方式

- 后端检查保留在 `check:contracts` 下的 `check:<feature>` 中。
- 前端专用检查放入带 `--frontend-only` 的 `check:<feature>:frontend`（或放入明确面向前端的测试脚本）。
- `check:frontend` **只**运行前端专用变体。
- 不要把扩展 `COPY src/backend` 当作所谓的快速修复：这会产生不必要的构建依赖，并削弱架构边界。
- 交付之前要运行真正的 Docker 构建；如果技术上无法运行，必须公开说明，且不得声称有生产构建保证。

## 针对具体 RC10.50/51 错误类型的回归测试

`node tools/test-frontend-build-context.mjs --self-test` 会创建一个短期存在、符合 Docker 要求的前端副本，在其中注入对 `backend/internal/narstore/runtime_index.go` 的访问，并严格要求测试运行以 `ENOENT` 失败。正常的源代码树保持不变。这是一项否定性测试，而不是绕过或关闭检查的手段。
