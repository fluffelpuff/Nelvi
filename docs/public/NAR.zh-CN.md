[English](NAR.md) · [Deutsch](NAR.de.md) · **简体中文**

# Nelvi 1.0.0 – NAR 软件包格式与源清单

## 两个层面

**`app.json` 只是 NDK 的源清单**（`schema: "nelvi.app-source/v1"`）。它不会以 JSON 形式交付给 Nelvi OS。`ndk build` 会把项目文件夹转换为**单个以规范方式编码的 CBOR 制品**。资源嵌入在文档中，并通过资源 ID 而不是文件路径引用。

## 支持的 NAR 格式

<!-- BEGIN GENERATED:NAR-FORMATS -->
| 文件扩展名 | NAR 格式 |
| --- | --- |
| `.napp` | `nelvi.app` |
| `.nservice` | `nelvi.service` |
| `.naddon` | `nelvi.addon` |
| `.nbundle` | `nelvi.bundle` |
<!-- END GENERATED:NAR-FORMATS -->

## NDK 源清单（`app.json`）

<!-- BEGIN GENERATED:APP-MANIFEST-FIELDS -->
| JSON 字段 | Go 类型 | 序列化时可选 |
| --- | --- | --- |
| `type` | `string` | 是 |
| `native` | `*nar.NativeAppSpec` | 是 |
| `nativeBuild` | `*NativeBuildSource` | 是 |
| `nativeInstall` | `*nar.NativeInstallSpec` | 是 |
| `iconFile` | `string` | 是 |
| `schema` | `string` | 否 |
| `id` | `string` | 否 |
| `name` | `string` | 否 |
| `version` | `string` | 否 |
| `publisher` | `string` | 否 |
| `description` | `string` | 否 |
| `icon` | `string` | 否 |
| `entry` | `string` | 否 |
| `launchPermission` | `string` | 否 |
| `permissions` | `[]string` | 否 |
| `singleInstance` | `bool` | 否 |
| `guestAccess` | `bool` | 是 |
| `targets` | `[]string` | 是 |
| `delivery` | `string` | 是 |
| `defaultLocale` | `string` | 是 |
| `locales` | `map[string]string` | 是 |
| `windows` | `[]WindowDefinition` | 否 |
| `fileAssociations` | `[]nar.FileAssociation` | 是 |
| `pickFileOnLaunch` | `bool` | 是 |
| `oauthIntegrations` | `[]nar.OAuthIntegration` | 是 |
| `serviceDependencies` | `[]nar.ServiceDependency` | 是 |
<!-- END GENERATED:APP-MANIFEST-FIELDS -->

### 原生 Linux APK 软件包（运行时 v2，DEV）

`nativeInstall` 是 `app.json` 以及规范签名的 NAR 应用数据中的顶层声明。请保留 `type: "native-linux"`、仅限 Workspace 的启动权限、单个初始窗口以及现有的 `native` 资源、网络和持久化请求。省略 `native.image`、`native.imageId` 和 `nativeBuild`。示例片段（用于说明的 Firefox 请求，并非实际批准的发布者制品，也不是经过测试的软件包依赖闭包）：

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

仓库值是逻辑标识符，而不是 URL 或信任锚。软件包值是普通名称，而不是 shell 片段、标志或依赖表达式。启动器是一个以访客系统中 `/usr/bin/<可执行文件>` 开头的 argv 数组；它既不是主机路径，也不是 shell 命令。不接受任意的 OCI、挂载、设备、能力（capability）或钩子字段。未知字段会导致校验失败。上限：最多 16 个仓库、64 个软件包名称、32 个 argv 元素，每个参数 4096 字节。现有的 NAR Ed25519 签名覆盖该声明。`ndk validate`、`build`、`inspect`、`sign` 和 `verify` 使用共享的 Go 约定。加密校验既不代表发布者获得批准，也不代表 APK 仓库获得批准。

规范的可信解析器仍需将已批准的仓库密钥、精确的已签名索引快照、完整的依赖闭包、架构、软件包摘要、运行时基础和制品标识绑定到 P4 修订版。在该解析器和安装集成完成之前，通过 Core/存储安装 v2 软件包会被有意拒绝；不允许回退到 v1 Docker 镜像。现有的 v1 软件包在计划的切换之前保留其原始约定。此示例并不声称真正兼容或提供 Firefox。

### 原生 Linux 构建软件包

原生 Linux 应用可以在源清单中声明 `nativeBuild`，以替代对外部 OCI 镜像的引用。NDK 将精确的运行时发行版、固定的 Debian 快照、软件包名称以及有限的启动器和配置文件纳入规范的、已签名的 NAR 资源 `native.build`。由此形成的 `nelvi-native-build:` 引用表示构建说明，而不是已完成的 OCI 镜像。受管控制器在安装时在其 Docker 引擎上生成镜像；只有经过检查的结果才会在现有镜像注册表中获得一个具有约束力的 OCI 镜像 ID。现有的发布者信任检查仍具有约束力。任意 Dockerfile 或主机构建选项不属于此约定。外部的、绑定摘要（digest）的注册表引用仍作为替代方案受到支持。构建路径在实际主机上的验收尚未完成。

### 个人 OAuth2 集成

```json
"oauthIntegrations": [
  { "provider": "example", "scopes": ["files.read"],
    "registration": {
      "name": "Example Account",
      "authorizationEndpoint": "https://identity.example.org/authorize",
      "tokenEndpoint": "https://identity.example.org/token",
      "registrationEndpoint": "https://identity.example.org/register",
      "allowedOrigins": ["https://api.example.org"]
    }
  }
]
```

`registration` 是一个可选的、非机密的、由发布者声明的 RFC 7591 提供方注册描述。对于 OIDC，它还可以包含 `issuer` 和 `jwksUri`。另外，OIDC 提供方也可以声明 `discoverRegistration: true` 和一个固定的 `issuer`，以替代 `registrationEndpoint`；此时 Nelvi 只读取该 issuer 经过验证的发现（discovery）元数据，检查与固定端点是否一致，并要求 RFC 7591 注册端点与授权的 Origin 相符。如果提供方未提供 RFC 7591 端点，Nelvi 会报告 `registration_unsupported`，并且不会猜测客户端 ID。这不能替代特定于提供方的批准或托管应用的批准。

如果提供方支持公开的动态注册，Nelvi 会校验 NAR，通过其**现有的加密提供方存储**创建提供方，获取由提供方签发的 OAuth 客户端凭据，并将回调绑定到当前的 Workspace 主机。管理员和用户都无需输入任何 ID。重新安装是幂等的；新的作用域（scope）或更改的端点需要重新获得安装批准。应用声明 `nelvi.oauth2.connect`，并可选声明 `nelvi.oauth2.request`，但两者都不能作为 `launchPermission`。对已安装 NAR 的批准只将这些 OAuth 操作授予该应用的合格用户，而不是全局授予。用户在登录外部提供方时给予同意。对于不允许自动注册的提供方，Nelvi 无法单独使其就绪；Core 会报告这一依赖，而不是伪造成功。

安装预览会显示软件包中每个应用的 OAuth 要求。它适用于本地软件包，也可在应用商店中使用。确认针对的是经过检查的软件包文件和已安装的前一版本。OAuth 要求发生变化的更新会使用该预览。要求未变化的发行版会保留有效的个人连接。已停用和已删除的应用无法使用这些连接。

### 已签名应用软件包的目标平台

新的应用软件包可以在 `app.json` 中通过 `"targets": ["workspace"]`、`"targets": ["compose"]` 或 `"targets": ["workspace", "compose"]` 明确指定其执行环境。NDK 会将此属性纳入**规范签名的 NAR 数据**中。Core 在输出 Workspace 目录和授权资源时，以及在发布 Compose 应用和检查授权时，都会强制执行这一选择。

**没有 `targets`** 的现有软件包保持其原有的兼容性；不会事后为其添加新属性。`targets` **不会**授予公开访问：为此还需要开发者设置 `guestAccess: true`、网站管理员设置 `guestAllowed: true`、一次有效的发布以及已签名的应用。公开访客的程序只在本地运行。Core 仍会检查所有会话和权限。目标 `compose` 不提供任何 Workspace 权限。

例如，可以这样创建应用项目：

```sh
ndk create --id org.example.demo --name "Demo" demo
cd demo
ndk validate .
ndk build
ndk validate dist/org.example.demo.napp
```

项目中的 Nexa 源文件（`.nxsh`）是普通文件。构建时会将 `entry` 文件与同一文件夹中的其他源文件一起编译，并将程序作为类型为 `nexa` 的资源 `ui.main` 嵌入。所有声明的窗口都使用该程序；NAR 运行时格式为每个窗口记录各自的界面资源 ID。

清单必须至少包含一个窗口；在经过校验的 NAR 应用文档中，至少有一个窗口必须标记为 `initial`。每个窗口都引用一个嵌入的 Nexa 程序。

### `.nservice`：容器执行约定、配置与密钥

没有 `execution` 的现有服务保持原有的 `callback` 格式。新的容器服务声明 `execution: "container"`、一个受支持的运行时标识以及一个嵌入的入口点。`container.files` 将嵌入的 NAR 资源映射到 `/app` 下安全的相对路径。启动参数以参数列表形式传递；不会拼接 shell 命令。该约定包括 `protocol: "nelvi.service/1"`、进程健康检查和资源限制。

**服务默认禁止网络访问。**容器约定只接受 `networkPolicy: "core-only"`；外部的以及可自由定义的对等网络规则都会被拒绝。如下文所述，`nelvi.files.use` 是针对现有 File Service 数据路径的严格受限的例外。容器服务不得声明任何 `nelvi.network.*` 权限。Core 会拒绝服务进程和服务自有工作进程的 `network.request`；它不是互联网代理。

服务控制器使用一个显式配置的本地 Docker Unix 套接字。当前受支持的 Docker Engine 版本至少为 28。可以固定预期的守护进程标识；生产 Compose 配置要求进行此固定。**所选的 Docker Engine 必须与运行 Core 和服务容器的引擎相同**，因为控制器恰好在该引擎内管理 Core 容器及相关网络。生产安装建议使用专用的 Docker Engine。其提供方式属于部署事宜：直接在主机上、在虚拟机中、在 LXC 中或在其他合适的环境中。Fedora 和 LXC 不是前提条件，也不属于 Nelvi 产品标准。本构建尚不支持远程 Docker 守护进程；为此日后计划提供经过认证的 NService Node Agent。

每个服务实例都会获得一个专属的、带有隔离网关的内部 Docker 网络。默认只有该实例和 Core 连接到该网络。如果服务还声明了 `nelvi.files.use`，则只会将现有的 Nelvi File Service 作为另一个对等方加入到这个网络中。其他服务网络不会共享，控制器本身也不连接到这些网络，Core 不会在其网络接口之间进行路由。服务容器不会获得已发布的端口、Docker 套接字、主机挂载或额外的 Linux 能力。控制器离线构建镜像，不会下载基础镜像；管理员必须事先在本地提供经批准的运行时镜像。

服务会获得 `NELVI_CORE_URL`，其值为固定端点 `http://nelvi-core:8080/_nelvi/internal/services/host-call`，以及一个按服务实例分配的、加密随机的 `NELVI_SERVICE_TOKEN`。Core 针对当前活动的服务实例验证该令牌，并且只通过内部主机桥执行调用。

容器服务可以声明一个带类型的、与组织相关的 `configuration`。支持的类型为 `string`、`integer`、`number` 和 `boolean`；字符串字段可以定义 `enum` 和 `maxLength`。必填字段和默认值会在保存和读取时校验。配置值与常规服务数据分开存储。密码、令牌或 API 密钥等敏感值不应放入 `configuration`。缺失的必填字段会由管理 RPC 以 `missingRequired` 报告；配置不完整时，服务调用 `config.get` 会得到错误，但在本构建中服务启动尚不会被自动阻止。

密钥以命名别名的形式在 `service.secrets` 下声明。已签名的 NAR 只包含别名、描述和必填标记，绝不包含实际的密钥引用或值。安装后，组织管理员将别名绑定到当前组织的某个密钥上。在本构建中，只有 `organization` 密钥可用于此；系统、软件包集和附加组件的密钥不会传递给容器服务。服务只能通过内部 host call `secrets.resolve` 解析已声明的别名。每次获取时，Core 都会检查服务实例、组织、别名和当前的密钥分配。默认情况下该调用返回 UTF-8 文本；使用 `encoding: "base64"` 可以无损传输二进制密钥值。无效的 UTF-8 不会被悄悄替换。明文不会通过 Workspace 或 WebSocket RPC 返回。在本构建中，`required` 尚不会自动阻止服务实例启动；绑定 RPC 通过 `missingRequired` 报告缺失的必填别名，而 `secrets.resolve` 对未绑定的别名返回错误。

相关的服务 host call 为 `config.get` 和 `secrets.resolve`。管理员通过 `nar.services.config.get`、`nar.services.config.set`、`nar.services.secrets.bindings` 和 `nar.services.secrets.bind` 管理这些值。`config.set` 会替换整个配置对象；对于管理员，`config.get` 通过 `missingRequired` 报告缺失的必填字段，通过 `invalidKeys` 报告过时或无效的值。常规的通用设置 RPC 不得读取或更改保留的服务配置和密钥绑定命名空间。

NService 的集中管理位于现有的 [Admin Center](NSERVICE-ADMINISTRATION.zh-CN.md) 中。后台管理只显示活动和运行状态；它不是第二个服务控制界面。

关于创建自己的 `.nservice` 源项目、NDK 项目模板以及所提供的各语言 SDK，请参见[使用 NDK 开发 NService](NSERVICE-DEVELOPMENT.zh-CN.md)。对于服务运行时部分，NDK 直接使用规范的 `nar.ServiceSpec`；只有本地源文件到 NAR 资源的映射属于特定于构建的项目元数据。

借助在 NAR 文档顶层声明的权限 `nelvi.files.use`，容器服务还可以使用现有的虚拟 Nelvi File Service。该权限适用于具有组织范围的容器服务。它位于 NAR 文档的顶层字段 `permissions` 中，而不在 `service` 对象内。为此不会创建单独的服务文件存储：服务文件位于相关 NAR 软件包集现有的 `bundle` 范围内，并受其现有的组织和软件包集存储配额约束。因此，同一软件包集中的服务和应用使用相同的软件包集文件区域。存储的路径按组织保持隔离；现有的软件包集配额计算原样沿用。路径以相对于软件包集根目录的形式给出。支持的 host call 为 `files.roots`、`files.list`、`files.stat`、`files.folder.create`、`files.upload.create`、`files.download.create`、`files.move`、`files.delete`、`files.versions.list` 和 `files.versions.restore`。ACL 共享和其他软件包集文件区域不会通过服务桥开放。

二进制数据不会经过 JSON host call：`files.upload.create` 和 `files.download.create` 返回由 Core 签发的、短期有效的 Nelvi 传输票据。随后，服务通过 `NELVI_FILE_SERVICE_URL` 将字节直接传输到现有的 File Service 数据路径（`/_nelvi/internal/files/upload` 或 `/_nelvi/internal/files/download`），并使用请求头 `Authorization: NelviFile <token>`。公开的浏览器数据路径保持分离；服务票据只在内部路径上被接受。对于委派的用户访问，File Service 还会检查原来的 Workspace 会话及其当前的访问授权。File Service 检查票据，并使用与 Workspace 和应用相同的元数据、Blob、配额和版本存储。服务将返回的相对 URL 与 `NELVI_FILE_SERVICE_URL` 组合起来并发送票据请求头；字节不会以 base64 编码的形式经由主机桥传输。传输令牌不得被记录到日志或持久保存。没有 `nelvi.files.use` 时，既不会把 File Service 端点传给容器，也不会把 File Service 加入其隔离网络。

应用到服务的 RPC 已经实现：应用在 `app.serviceDependencies` 中声明服务及允许的 API 方法。每次调用时，Core 都会检查当前的组织分配、精确的服务版本、双方声明的权限以及用户权限。公开的 Compose 访客应用不得调用 NService 容器。

容器服务可以在 `service.serviceDependencies` 下使用同样的 `ServiceDependency` 声明。这不会引入第二套 RPC 协议：发起调用的服务使用现有的内部 host call `services.invoke`，Core 使用与应用到服务 RPC 相同的 `nelvi.service/1` 调用约定。发起调用的服务还必须在 `permissions` 中声明 `nelvi.services.invoke`。每个依赖都给出 `serviceId`、可选的精确 `version` 以及允许的 `methods`。对于每个方法，调用方服务和被调用方服务都必须声明 `apiMethods` 所要求的权限。每次调用时，Core 都会检查当前组织上下文、已安装的目标版本、正在运行的目标实例和范围分配。目标服务必须已由现有的服务运行时启动并处于健康状态；调用本身不会启动任何容器。自依赖和循环依赖路径会被拒绝。调用上下文元数据包含调用方服务和实例 ID 以及组织和用户上下文，但绝不包含 host-call 令牌。`nelvi.services.invoke` 是一项服务能力，不能替代应用到服务 RPC 的用户权限。

**Workspace 调用授权。**由 Core 发起的交互式调用会在内部请求头 `X-Nelvi-Service-Invocation` 中携带一个不透明的、短期有效的凭据。生成的 Go、Node.js、Python 和 PHP SDK 会在处理程序内部的 host call 中自动使用它（Go 处理程序必须传递所提供的上下文）。该凭据绑定到目标服务实例的代次（generation），并在调用结束时被撤销。Core 会重新验证原来的 Workspace 会话、组织、域名或管理员准入、应用访问以及 API 权限链。嵌套的服务调用继承并延伸同一授权；委派的工作任务会保存权限链，但不保存凭据。由处理程序创建、归服务所有的传输票据保留原来的 Workspace 会话和权限链。调用之外的自主生命周期工作继续使用独立的实例凭据。自定义 SDK 必须在现有的 host-call 端点上将调用凭据作为 Bearer 令牌转发，绝不能将其复制到结果中或写入日志，在委派调用被拒绝时也不能退回使用实例凭据。这并不会把独立的组织服务变成按用户沙箱隔离的代码。

`.nservice` 清单中服务间依赖的示例：

```json
{
  "permissions": ["nelvi.services.invoke", "com.example.store.invoke"],
  "service": {
    "serviceDependencies": [
      { "serviceId": "com.example.store", "version": "1.0.0", "methods": ["put", "get"] }
    ]
  }
}
```

容器服务 `service` 部分的示例（`resource` ID 必须指向同一 `.nservice` 中的资源）：

```json
{
  "execution": "container",
  "runtime": "go",
  "entry": "service.main",
  "memoryMb": 256,
  "cpuMillis": 750,
  "pidsLimit": 96,
  "configuration": [
    { "key": "smtp.host", "type": "string", "description": "SMTP server", "required": true, "maxLength": 255 },
    { "key": "smtp.port", "type": "integer", "default": 587 },
    { "key": "smtp.encryption", "type": "string", "default": "starttls", "enum": ["starttls", "tls"] }
  ],
  "secrets": [
    { "id": "smtp.password", "description": "SMTP account password", "required": true }
  ],
  "container": {
    "protocol": "nelvi.service/1",
    "networkPolicy": "core-only",
    "files": [
      { "resource": "service.main", "path": "main.go" },
      { "resource": "service.module", "path": "go.mod" }
    ],
    "args": [],
    "healthcheck": { "kind": "process", "intervalMs": 5000, "timeoutMs": 1000, "retries": 3 }
  }
}
```

容器资源限制在创建服务容器时由 Docker 强制执行。`memoryMb` 上限为 4096 MiB；`cpuMillis` 接受 100–8000 毫核；`pidsLimit` 接受 16–4096 个进程/线程。省略的值使用平台默认值：128 MiB、1000 毫核（一个 CPU）和 64 个 PID。这些字段仅适用于 `execution: "container"`；它们不会授予额外的主机或网络能力。

运行时标识用于选择一个已注册的、受网络限制的镜像构建器/运行时适配器。软件包不能请求任意主机路径、不同的网络策略或其他 Docker 守护进程。

## CBOR 约定与限制

制品的格式版本为 `1`。NAR 解码器只接受已实现的规范 CBOR 配置。未知的软件包字段、无效的资源引用或不匹配的 SHA-256 资源校验和都会被拒绝。文件扩展名必须与 `format` 相符。

Go 校验中当前的上限为：

<!-- BEGIN GENERATED:NAR-LIMITS -->
| Go 常量 | 值（Go 表达式） |
| --- | --- |
| `MaxArtifactBytes` | `256 * 1024 * 1024` |
| `MaxResourceBytes` | `64 * 1024 * 1024` |
| `MaxResources` | `4096` |
| `MaxComponents` | `1024` |
<!-- END GENERATED:NAR-LIMITS -->

## 签名、信任与安装

NAR 支持 Ed25519 软件包签名。**有效的签名只能证明相对于所用密钥未被篡改，并不能证明该密钥可信**。仓库信任、管理员安装权限和组织分配会单独检查。

NDK 命令行工具包含 `create`、`build`、`package`、`validate`、`inspect`、`dev`、`keygen`、`sign`、`doctor` 和 `version`。`ndk dev` 会在文件更改后生成新的制品；它不会启动完整的本地 Nelvi 界面运行时。

源代码出处（内部单体仓库）：`src/backend/internal/nar/model.go`、`src/backend/internal/nar/document.go`、`src/backend/internal/narsource/app.go`、`ndk/internal/cli/cli.go`。

## Compose 访客能力

带有 `compose` 的已签名目标 `app.targets` 只允许在 Compose 中执行，**并不自动获得对 Core 的访问权**。对于经过认证的公开 Compose 应用，访客必须使用有效的 IAM 账户登录；Core 还会检查已发布的主机/页面/槽位绑定、组织分配、`launchPermission` 以及已签名的应用权限。已登录访客的应用只能使用 `entities.get`、`entities.query`、`entities.create`、`entities.update` 和 `entities.delete`。每种实体类型都需要相应的、在 NAR 中声明并已分配给访客的操作权限；写入需要 `idempotencyKey`，更新和删除还需要 `expectedRevision`。针对个别客户或所有者的数据，需要单独的服务器端记录规则。匿名访客的应用仍然没有 Core 访问权。

#### Native Runtime v2 图形引导软件包（DEV 26.12.0.26120122）

请声明应用的软件包根，而不是运行时的图形引导部分。规范的 Alpine 3.22 管理器会将其固定的 `bash`、`busybox`、`busybox-binsh`、`dbus`、`sway` 和 `wayvnc` 根添加到离线求解器中。已签名的应用根列表保持不变，完整解析出的软件包集合仍会根据已签名的索引和已安装的清单进行校验。对于图形化的 v2 应用，请将 `main` 和 `community` 声明为逻辑仓库 ID；仓库 URL、密钥和授权仍由部署方负责。管理器绝不会添加未声明的仓库，也绝不会跳过签名校验。缺少运行时或启动器的可执行文件/解释器时，将阻止不可变的发布。
