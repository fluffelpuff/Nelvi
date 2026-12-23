[English](NELVI-WORKSPACE-BRANDING-COMPATIBILITY-CONTRACT.md) · [Deutsch](NELVI-WORKSPACE-BRANDING-COMPATIBILITY-CONTRACT.de.md) · **简体中文**

# Nelvi Workspace — 品牌与技术命名空间兼容性约定

## 产品标识

本发行版面向用户的官方产品名称为 **Nelvi Workspace**。

官方产品徽标**必须**显示 **Nelvi Workspace**。登录/启动品牌、文档/窗口标识、产品元数据以及其他产品级界面**必须**使用 **Nelvi Workspace**，而不是以前单独的产品名称 `Nelvi`。

其他发行版变体可以附加一个发行版限定词（例如 **Nelvi Workspace Minimal**），同时仍属于同一个 Nelvi Workspace 产品系列。

`Nelvi Workspace` 是品牌/产品标识。它**不会**重命名 Nelvi 平台的技术命名空间或上级的 Nelvi 品牌。

## 稳定的技术命名空间

品牌变更**不得**仅仅为了与可见的产品名称一致而重命名现有的技术约定。

除非另行批准一次明确版本化的、破坏兼容性的 API 迁移，以下既有命名空间保持稳定：

- HTTP/数据面/后端路由：`/_nelvi/...`
- RPC 方法、事件主题、权限、应用/组件标识以及类似的带命名空间的标识：`nelvi....`
- 环境/配置变量：`NELVI_...`
- 已经使用它的二进制文件、容器、镜像和技术性软件包/制品名称：`nelvi-...`
- Nelvi 模式、媒体类型和协议标识，例如 `nelvi.*`、`nelvi/...` 和 `application/nelvi-*`

可见的品牌重塑之后仍然有效的示例：

- `/_nelvi/files/upload`
- `/_nelvi/distribution/branding`
- `nelvi.files`
- `nelvi.identity.updated`
- `nelvi.files.use`
- `NELVI_HEALTH_RECOVERY_MIN_INTERVAL`
- `nelvi-core`

## 新接口的规则

如果新接口属于一个已经有既定 Nelvi 命名空间/前缀的领域，它**必须**使用相同的既定前缀和命名约定。

示例：

- 如果某个子系统已经使用 Nelvi 后端路由命名空间，那么新的后端 HTTP 路由应位于 `/_nelvi/...` 之下；
- 如果所属家族采用这种命名方式，新的 RPC 方法、事件主题或权限就使用现有的 `nelvi.` 命名空间；
- 新的 Nelvi 环境变量使用 `NELVI_`；
- 现有 `nelvi-` 家族中新的技术性二进制文件/容器保留 `nelvi-`。

如果某个子系统目前有意不使用前缀，本约定并不要求仅仅为了品牌而发明一个。请遵循该子系统现有的约定。

## 破坏兼容性的变更

更改技术前缀属于 API/协议迁移，而不是品牌任务。它需要自己的版本化兼容计划、迁移路径和约定更新。

因此，可见的重命名

`Nelvi` → `Nelvi Workspace`

本身**不得**导致如下技术重命名：

- `/_nelvi/...` → `/_nelvi_workspace/...`
- 将 `nelvi.*` → `nelvi.workspace.*` 作为整体的命名空间迁移
- `NELVI_*` → `NELVI_WORKSPACE_*`
- `nelvi-core` → `nelvi-workspace-core`

可见的界面文字、徽标、标题、登录/启动品牌和产品元数据使用 **Nelvi Workspace**，而这些技术约定仍保留在 **Nelvi** 命名空间中。
