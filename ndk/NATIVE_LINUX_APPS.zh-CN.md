[English](NATIVE_LINUX_APPS.md) · [Deutsch](NATIVE_LINUX_APPS.de.md) · **简体中文**

# 原生 Linux NAPP — 开发软件包约定

原生应用使用与普通 Nelvi 应用相同的 NAPP 制品和签名格式。它们包含声明式元数据、可选的图标和语言资源，以及一个已签名的构建配方或一个按摘要固定的 OCI 镜像引用；不包含原生可执行文件，也不包含 Nexa 程序。

`app.json` 示例（示意性的镜像引用，并非已发布或已提供的镜像）：

```json
{
  "schema": "nelvi.app-source/v1",
  "type": "native-linux",
  "id": "org.example.browser",
  "name": "Browser",
  "version": "0.1.0",
  "publisher": "Example",
  "description": "Native browser package",
  "icon": "app",
  "launchPermission": "org.example.browser.launch",
  "permissions": ["org.example.browser.launch", "nelvi.runtime.use"],
  "targets": ["workspace"],
  "delivery": "prebuilt",
  "singleInstance": true,
  "native": {
    "image": "registry.example/native/browser@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "cpuMilli": 1000,
    "memoryMiB": 1024,
    "pids": 256,
    "network": "none",
    "persistence": "none"
  },
  "windows": [
    {"id": "main", "title": "Browser", "initial": true, "singleton": true, "width": 960, "height": 600}
  ]
}
```

省略 `entry`。可选的 `iconFile` 指向源目录中的一个 PNG（最大 512 × 512 且不超过 256 KiB）。现有的 `defaultLocale` 和 `locales` 字段提供翻译后的元数据。`icon` 仍是源清单现有的图标标识符。只允许 `workspace`；支持一个初始窗口。任意的 Docker 参数和主机路径不属于本约定。

```sh
ndk validate .
ndk build
ndk inspect dist/org.example.browser.napp
ndk validate dist/org.example.browser.napp
```

`inspect` 会报告 `appType` 和规范的 `native` 声明。`ndk sign` 和 `ndk verify` 使用现有的 NAR 签名路径。历史上的镜像声明使用 CPU、内存和 PID 元数据。当前基于 APK 的原生应用容器没有 CPU 或内存上限；PID 请求仍受现有策略约束。已安装的原生应用使用受管的提供程序，以及经过验证的本地构建或明确批准的、按摘要固定的派生镜像。由管理员发起的文件、收件箱和仓库安装会在提交软件包之前，在所选的 Docker 守护进程上准备每个已批准的镜像。现有镜像会被复用；缺失的已批准镜像会按其不可变的仓库摘要拉取，并对照配置的镜像 ID 和运行时基础约定进行检查。应用启动始终离线，绝不拉取镜像。控制器实现了 `user-profile` 卷路径和 `public-internet` 代理生命周期，后者需要一个已提供的 Linux 主机出站服务和一个最新的防护。这些是尚待实际验收的 DEV 实现。受管的主机更新器和 DinD 安装程序会准备特定于发行版的 `nelvi-native-runtime` 基础镜像；它本身不是应用，也不提供启动器。基于镜像仓库的应用镜像创建和发布仍是下文所述的可选开发者命令。缺少批准或准备失败都会导致安装被拒绝；基于发布者的批准见下文；自有缓存镜像使用现有的受管引用和垃圾回收约定。校验镜像引用并不能证明镜像可用、镜像仓库可信或可以执行。不支持原生本地预览。NDK 在构建或校验软件包时不会隐式拉取应用镜像。

## 发布者批准的镜像与准备任务

如需自动批准，请基于 Nelvi 运行时基础镜像为目标 Linux 架构构建一个派生镜像，将其发布到镜像仓库，并在开发者的 Docker 引擎上检查其确切的、特定于平台的不可变仓库摘要：

```sh
ndk native-image build registry.example/native/browser:0.1.0 linux/amd64 .
ndk native-image publish registry.example/native/browser:0.1.0
ndk native-image inspect registry.example/native/browser@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
```

将 JSON 结果中的 `image` 和 `imageId` 复制到 `app.json` 中现有的 `native` 对象里；`platform` 仅供参考，不是清单字段。`imageId` 是 OCI 配置摘要，而不是标签或仓库清单摘要。使用 `ndk build` 和 `ndk sign`（现有的签名密钥和密钥 ID）构建并签名 NAPP。目录安装需要一个固定在已启用的严格仓库中的发布者密钥。对于已签名的本地文件安装，Admin Center 会显示经过验证的签名密钥指纹，并且在管理员确认所检查的确切软件包时，可以明确建立本地发布者信任。仅有自签名或旧版仓库的例外都不会批准镜像。本地信任与远程目录信任相互独立。收件箱安装可以复用现有的严格或本地已批准密钥；它不会建立新的信任锚。此单平台固定约定不会自动支持配置 ID 各不相同的多平台索引。

Core 在其 NAR 存储中持久保存批准和准备状态，并将已签名镜像的准备工作提交到现有的持久化工作队列。控制器会验证不可变的镜像身份和运行时配置。准备过程通过现有的任务 API 报告各阶段进度。对于符合条件的已签名软件包，一个持久化的安装任务会固定确切的制品和先前安装的修订版。即使发起请求已经结束，它也会在镜像验证后使用现有的安装处理器完成安装。第一个 API 响应是带有任务 ID 的 NATIVE_INSTALL_PENDING；请通过现有的任务 API 进行监视。需要交互式 OAuth 设置和明确的、仅限运维者的批准的软件包，保留其现有的安装路径。运维者从摘要到 ID 的显式批准仍受支持。NDK 的检查是只读的。显式的构建和发布命令使用开发者配置的 Docker 守护进程和镜像仓库凭据。构建会校验运行时配置和平台；发布会对照确切的本地镜像 ID 检查推送后的仓库摘要。每次调用支持一个目标平台。当已提交的更新日志与所选守护进程在镜像 ID 和架构上一致时，主机可以复用某个发行版的基础镜像。本地镜像清单包括当前、已禁用、回滚、已暂存和会话引用；它并不是整个守护进程范围的删除授权。受管的守护进程范围协调和自有缓存镜像的自动删除需要完整的引用证据。

## 原生应用构建软件包

原生应用可以在 `app.json` 中声明 `nativeBuild`，以代替 `native.image` 和 `native.imageId`。在此模式下，源代码中应省略这两个字段。保留现有的资源请求和窗口元数据。示例片段（请选择受支持的运行时约定和 Debian 快照）：

```json
{
  "nativeBuild": {
    "baseContract": "nelvi.native-runtime/v1",
    "snapshot": "20261126T000000Z",
    "packages": ["firefox-esr"],
    "launcher": "launcher.sh",
    "files": {"firefox-user.js": "proxy-user.js"}
  }
}
```

NDK 会从应用源中读取有大小限制的 Bash 启动器和配置文件，并将其确切字节放入一个规范的 `native.build` NAR 资源中。生成的 `nelvi-native-build:` SHA-256 引用标识的是该配方，而不是 OCI 配置摘要。签名同时覆盖配方和引用。打包和签名此 NAPP 不需要 OCI 镜像、镜像仓库账户，也不需要开发者机器上安装 Docker。安装需要一个现有的严格信任锚，或在 Admin Center 文件安装对话框中进行明确的本地发布者确认。NAR 签名中已经包含 Ed25519 公钥；本地文件安装不需要单独导入公钥或使用仓库。确认之前，请将其 SHA-256 指纹与可信来源进行比较。本地范围会列在现有的发布者信任管理中，并且可以撤销；已撤销或冲突的密钥不能被悄悄重新批准。

一个持久化的安装任务会验证签名和配方，并请求现有的受管 NService 控制器在其所选的 Linux Docker 引擎（amd64 或 arm64）上进行构建。控制器复用已提供的发行版运行时基础镜像，根据守护进程选择架构，生成自己的 Dockerfile，并使用已签名的 Debian 快照索引。构建期间，它不会执行应用提供的 Dockerfile 或应用的启动器。软件包名称、本地文件名、数量和大小都有上限。启动器以现有的非特权原生运行时用户身份执行，额外的配置文件安装在 `/etc/nelvi/native-app/` 下。构建网络使用守护进程默认的隔离构建网络；实际的网络行为和软件包源的可达性需要在主机上测试。不接受应用提供的网络参数、授权（entitlements）、密钥或主机挂载。

生成的镜像身份会对照配方和基础镜像进行验证，并记录在现有的 NAR 镜像批准注册表中。安装、更新、回滚和启动都使用记录下来的输出 ID，而不是虚构的镜像仓库摘要。相同的守护进程固定和自有缓存别名参与现有的引用协调。被引用的镜像不能被悄悄替换为不同的构建输出。如果先前引用的镜像丢失，恢复可能会失败，而不会改变其身份。需要一个由主机提供、身份已固定且实现 `nelvi.native-runtime/v1` 的运行时基础镜像，以及对 Debian 快照服务的网络访问。所有配方都必须声明 `baseContract: nelvi.native-runtime/v1`；旧版的 `baseRelease` 声明会被拒绝。初始约定只支持已签名的 Debian 软件包索引，不支持任意软件包仓库、Dockerfile 或自定义编译。NDK 校验并不能确定软件包的可用性以及实际的 OCI 构建/运行时行为。
### 原生 Linux APK 软件包（运行时 v2，DEV）

`nativeInstall` 是 `app.json` 和规范的已签名 NAR 应用载荷中的顶层声明。保留 `type: "native-linux"`、仅限 Workspace 的启动权限、单个初始窗口，以及现有的 `native` 任务、网络和持久化请求。省略 `native.image`、`native.imageId` 和 `nativeBuild`。示例片段（示意性的 Firefox 请求，并非实际批准的发布者制品，也不是经过测试的软件包闭包）：

```json
{
  "nativeInstall": {
    "baseContract": "nelvi.native-runtime/v2",
    "distribution": "alpine:3.22",
    "repositories": ["main", "community"],
    "packages": ["firefox"],
    "launcher": ["/usr/bin/firefox"]
  }
}
```

仓库值是逻辑标识符，而不是 URL 或信任锚。软件包值是普通名称，而不是 shell 片段、参数或依赖表达式。启动器是一个以客户机 `/usr/bin/<executable>` 为根的 argv 数组；它既不是主机路径，也不是 shell 命令。不接受任意的 OCI、挂载、设备、能力或钩子字段。未知字段会导致校验失败。上限：最多 16 个仓库、64 个软件包名称、32 个 argv 元素、每个参数 4096 字节。现有的 NAR Ed25519 签名覆盖该声明。`ndk validate`、`build`、`inspect`、`sign` 和 `verify` 使用共享的 Go 约定。加密验证并不等于发布者批准或 APK 仓库批准。

规范的可信解析器仍需要将已批准的仓库密钥、确切的已签名索引快照、完整的依赖闭包、架构、软件包摘要、运行时基础镜像和制品身份绑定到 P4 修订版。在该解析器和安装集成实现之前，通过 Core/商店安装 v2 软件包会被有意拒绝；不允许回退到 v1 Docker 镜像。现有的 v1 软件包在计划的切换之前保留其原有约定。本示例并不声称与真实的 Firefox 兼容或 Firefox 可用。


#### 原生运行时 v2 图形引导软件包（DEV 26.12.0.26120122）

请声明应用的软件包根，而不是运行时的图形引导。规范的 Alpine 3.22 管理器会向离线求解器添加其固定的 `bash`、`busybox`、`busybox-binsh`、`dbus`、`sway` 和 `wayvnc` 根。已签名的应用根列表保持不变，完整解析出的软件包集合仍会对照已签名的索引和已安装的清单进行验证。对于图形化的 v2 应用，请将 `main` 和 `community` 声明为逻辑仓库 ID；仓库 URL、密钥和授权仍由部署负责。管理器绝不会添加未声明的仓库，也不会跳过签名验证。缺少运行时或启动器所需的可执行文件/解释器会阻止不可变发布。
