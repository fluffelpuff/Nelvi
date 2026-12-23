[English](COMPOSE-PUBLISHING.md) · [Deutsch](COMPOSE-PUBLISHING.de.md) · **简体中文**

# Nelvi 1.0.0 – Compose 发布

Nelvi Compose **只能通过 Workspace 应用 `nelvi.compose` 进行管理**。
独立的公开 Compose 服务既没有管理界面，也没有管理用的 HTTP 端点。

## 发布流程

1. 在 Workspace 中打开应用 **Compose**，选择一个网站，并在**页面**下创建一个路径为 `/` 的首页。
2. 在页面编辑器中显式地**将更改保存为草稿**。未保存的输入保持私有。
3. 在**发布**下准备并确认该操作。Core 会根据不含可执行内容的 Compose 页面格式检查所有已保存且未归档的页面。
4. 只有当该网站至少有一个域名已通过验证并完成分配后，公开的 Compose 服务才能通过该主机提供已发布的内容。
5. **将网站下线**会立即停用当前的发布；之后公开服务返回 404。历史发布和草稿保持不变。
6. 在**发布历史**中，可以选择较早的版本，并在明确确认后恢复。恢复会创建一个包含早期内容副本的**新**发布修订版；草稿不会因此被重置。

## 安全与一致性规则

- 发布、撤回、恢复和查询历史需要 `nelvi.organizations.manage` 权限，以及在服务器端经过检查的组织成员身份。
- 公开查询只读取针对已验证主机的、已激活且不可变的快照，绝不读取草稿文档或管理表。
- 乐观锁（网站使用 `expectedRevision`，当前发布使用 `expectedActiveRevision`）可防止覆盖在此期间已被更改的发布修订版。
- 发布只包含允许的块 `heading`、`text`、`button` 和 `divider`。未知字段、可执行的 HTML 和 JavaScript 会被拒绝。
- 发布列表只返回元数据：修订版、激活状态、页面数量和时间戳。
- 与以往一样，归档网站会解除域名绑定，并永久删除其公开快照。

## 供 Workspace 应用使用的 Core 方法

| 方法 | 参数 | 结果 |
| --- | --- | --- |
| `compose.publications.list` | `siteId` | 包含发布元数据的 `items` |
| `compose.publications.publish` | `siteId`、`expectedRevision`、`expectedActiveRevision` | 新快照的元数据 |
| `compose.publications.unpublish` | `siteId`、`expectedActiveRevision` | `unpublished: true` |
| `compose.publications.restore` | `siteId`、`revision`、`expectedActiveRevision` | 新恢复修订版的元数据 |

这些方法是带有 Workspace 应用权限的 Core 协议方法，**不是公开的 Compose Web API**。

## 已认证的 Compose 访客

已发布的 Compose 应用可以使用其访客现有的 **Nelvi Core 身份**，而无需接管 Workspace 会话。为此，该应用必须以已签名的 NAR 形式安装、被允许用于 `compose`、在组织中获得授权，并且其主机/路径/应用槽位已发布。未向访客公开开放的应用会显示自己的登录界面；对于访客应用，用户可以切换到登录。

登录首先使用现有的 Nelvi IAM 账户，不提供自有的公开注册表单。Core 只签发一个有效期为五分钟、绑定到用户、组织、主机、路径和槽位的访客授权。JavaScript 拿不到会话令牌：Compose 主机将其保存为 `HttpOnly`/`SameSite=Strict` Cookie。每次调用时，都会重新检查已发布的应用、用户权限和应用权限。

公开方法白名单只包含 `entities.get`、`entities.query`、`entities.create`、`entities.update` 和 `entities.delete`。每个操作既需要相应的**已签名应用权限**，也需要**访客的 IAM 权限**（针对相应的已注册实体类型）。Core 会校验模式（schema）和组织边界。`entities.update` 和 `entities.delete` 需要 `expectedRevision`（乐观锁）；**三种写操作都需要有效的 `idempotencyKey`**，并使用现有的、带冲突检查的事务性 Core 写操作。Compose 适配器会从函数参数中取出该键字段，并在实体负载之外传输。

这些函数名为 `nelvi::GetEntity`、`nelvi::QueryEntities`、`nelvi::CreateEntity`、`nelvi::UpdateEntity` 和 `nelvi::DeleteEntity`；它们的数据类型位于 `sdk/nexa/nelvi.nxsh` 中。

**重要：**每一次新的有意变更都需要一个新键；网络重试时必须重复使用同一个键。即使是已登录的访客，也**不会**因此获得对所有记录的普遍权限：拥有组织范围 IAM 写权限的实体类型，在用于公开客户门户之前，还需要为用户自有的记录设置额外的服务器端记录/所有者规则。Workspace 功能、其他 Core 方法、文件操作、对其他应用的调用以及通用的 WebSocket 桥接仍被禁止。面向匿名访客的应用仍然没有 Core 访问权。

在首个实现中，访客会话按 Core 进程保存在内存中。若有多个 Core 副本，必须确保会话亲和性，或将会话迁移到共享的、可撤销的会话存储中。公开的 Compose 主机必须可以通过 HTTPS 访问；只有 localhost 可以使用本地 HTTP Cookie。服务访问凭据绝不能进入浏览器环境。若要用于生产运行，该应用还需要一次真正成功的 Angular/Docker 构建，以及浏览器和安全验收测试。

## 交互式页面元素

除了静态标题、文本、链接和公开集合之外，Compose 页面运行时现在还支持**标签页**、**手风琴/常见问题（FAQ）**和**模态对话框**。网站管理员在页面编辑器中添加 **“Tabs / FAQ / Dialog +”**，并在*交互*下配置显示类型，以及格式为 `标签 | 内容` 的条目（每行一个条目）。然后应用该块、保存页面并更新发布。

- 标签页和手风琴需要 2–8 个条目；对话框需要恰好一个条目。
- 条目是**纯文本**，不含 HTML、JavaScript、文件访问或 Core 操作。整个组件对未登录的匿名访客同样可用。
- 标签页支持方向键、Home 和 End 键。手风琴和对话框使用原生按钮操作；对话框窗口使用原生 `dialog` 元素，支持按 Escape 关闭并进行焦点引导。
- 交互仅限于相应组件内部，**不会**通过 Nelvi Core 能力执行。受保护的数据仍保持受保护状态。
- Workspace 画布显示描述性预览；真正的交互发生在已发布的网站上。

新的严格校验文档结构示例：

```json
{"type":"interactive","interaction":{"kind":"tabs","items":[{"label":"概览","text":"欢迎"},{"label":"联系","text":"给我们留言"}]}}
```

发布仍需经过现有的 Compose 审核和发布流程。现有的 `version: 1` 文档无需迁移。
