[English](APP-API.md) · [Deutsch](APP-API.de.md) · **简体中文**

# Nelvi 1.0.0 – 面向应用的 Core API

## 约定来源

Core 方法 `system.api.describe` 在运行时提供当前的方法描述。应用只能使用标记为 `appCallable` 的方法。此外，服务器还会检查静态权限，并在 `dynamicPermission` 情况下检查具体的资源和上下文权限。下面的目录**并不意味着向所有应用普遍开放**。

在单独部署 Enterprise Workspace 时，Core 还会将方法描述和方法执行限制在相应的访问入口内。在 Consumer Workspace 中不允许的方法会返回 `WORKSPACE_ADMIN_REQUIRED`，与管理员角色无关。其余的应用和资源权限仍然有效。

在 Enterprise Consumer Workspace 中，对运行时会话的读取、生命周期操作和会话事件仅限于调用者在当前组织中、并在最初获准的已验证 Workspace 域名下的自有会话，管理员也不例外。运行时会话结果中的可选字段 `accessScope` 是由 Core 分配的、不透明的授权信息；应用不能提供、修改它，也不能用它进行身份认证。未绑定的旧版运行时不会在分离的 Enterprise 入口上获准。原生流连接和运行时恢复同样保留最初的 Workspace 准入。对提供方（provider）的读取会省略内部端点和元数据字段；开发用的固定测试提供方以及管理性的提供方清单事件不包括在内。管理性的原生安装、镜像准备和收尾任务不会通过面向使用者的任务方法或任务事件暴露。终端重新连接仍绑定在原来的 Workspace 主机和入口上；终端的后台命令和输出会重新验证当前的域名分配。OAuth 资源流在传输期间会重新验证原来的 Core 会话、域名、应用授权和连接，一旦该授权失效即停止。应用必须处理访问被拒和流被取消的情况，而不能通过其他入口重试。

交互式工作进程命令、NAR 工作进程以及由附加组件委派的工作任务，都保留由 Core 分配的原始 Workspace 访问范围。读取、取消面向使用者的任务以及任务事件，都要求相同的已验证域名、当前组织和所有者。任务结果中的 `accessScope` 是不透明的只读元数据，既不是输入，也不是访问凭据。嵌套的工作任务继承原始范围。带范围的任务和附加组件的 host call 会重新验证当前访问；Enterprise 入口分离之后，未绑定的交互式任务不会获准。自主运行的服务任务和计划任务保留其自身的服务授权。

应用通过 [NEXA.zh-CN.md](NEXA.zh-CN.md) 中的函数调用方法，例如：

```text
SystemInfoView info = await nelvi::SystemInfo();
```

相应的方法、其数据模型、组织以及所有必需的权限都必须确实存在。目录包含方法标记，但并不包含所有特定于方法的参数和响应模式。这些必须根据相应的模式注册或运行时描述进行检查。

## 嵌套的 IAM 组

创建和更新组（`groups.create`、`groups.update`、`organizations.groups.create`、`organizations.groups.update`）时接受 `memberGroupIds`（可选的、同一范围内的组 ID 数组）。更新时省略该字段会保留现有链接；空数组会删除这些链接。响应中会给出这些直接链接。属于子组即传递性地属于其所有上级组。循环、未知组、跨组织的组以及作为子组的内置组都会被拒绝。只有平台根组织的管理员才能更改全局/根链接。全局管理入口会针对人类账户评估当前生效的全局成员身份；仅有组织内成员身份无法获得该入口。管理用的分配列表包含直接分配，而会话身份和授权包含解析后的组和生效角色。在解析管理员权限时，`assignedRole` 表示所保存的角色。不要将会话中生效的组复制到可编辑的直接分配中。

## 错误格式

错误通过 Nelvi 协议以结构化方式返回，例如包含 `code`、`message`、`category`、`retryable` 和 `details`。客户端必须预料到权限错误、无效参数和不可用的资源；不要把错误响应当作空的成功结果处理。

## 应用可调用的 Core 方法

该表来自 `src/backend/internal/server/method_registry.go`。“动态检查”表示额外进行与上下文或资源相关的服务器检查。每次完整的文档检查都会将此表与注册表进行比对。

<!-- BEGIN GENERATED:CORE-APP-METHODS -->
| 方法（`appCallable`） | 只读 | 动态检查 | 静态权限 |
| --- | --- | --- | --- |
| `addons.audit.list` | 是 | 否 | `nelvi.addons.read`, `nelvi.audit.read` |
| `addons.health` | 是 | 否 | `nelvi.addons.read` |
| `addons.status` | 是 | 否 | `nelvi.addons.read` |
| `apps.catalog` | 是 | 否 | — |
| `apps.services.invoke` | 否 | 是 | — |
| `apps.services.prepare` | 否 | 是 | — |
| `audit.commands.list` | 是 | 否 | `nelvi.audit.read` |
| `auth.oauth2.connection.disconnect` | 否 | 否 | `nelvi.oauth2.connect` |
| `auth.oauth2.connection.open` | 否 | 否 | `nelvi.oauth2.connect` |
| `auth.oauth2.connection.request` | 否 | 否 | `nelvi.oauth2.request` |
| `auth.oauth2.connection.start` | 否 | 否 | `nelvi.oauth2.connect` |
| `auth.oauth2.connection.stream` | 否 | 否 | `nelvi.oauth2.request` |
| `auth.oauth2.connections` | 是 | 否 | `nelvi.oauth2.connect` |
| `auth.oauth2.my-connections` | 是 | 否 | `nelvi.settings.read` |
| `auth.oauth2.my-disconnect` | 否 | 否 | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.delete` | 否 | 否 | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.list` | 是 | 否 | `nelvi.settings.read` |
| `auth.oauth2.providers.manage.save` | 否 | 否 | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.subject.bind` | 否 | 否 | `nelvi.settings.write` |
| `auth.oauth2.providers.manage.subject.unbind` | 否 | 否 | `nelvi.settings.write` |
| `background.status` | 是 | 否 | `nelvi.background.read` |
| `bundles.disable` | 否 | 否 | `nelvi.bundles.manage` |
| `bundles.enable` | 否 | 否 | `nelvi.bundles.manage` |
| `bundles.install` | 否 | 否 | `nelvi.bundles.manage` |
| `bundles.list` | 是 | 否 | `nelvi.bundles.read` |
| `bundles.prepare` | 否 | 否 | `nelvi.bundles.manage`, `nelvi.files.use` |
| `bundles.rollback` | 否 | 否 | `nelvi.bundles.manage` |
| `bundles.uninstall` | 否 | 否 | `nelvi.bundles.manage` |
| `commands.execute` | 否 | 是 | — |
| `compose.domains.bind` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.domains.list` | 是 | 否 | `nelvi.organizations.manage` |
| `compose.domains.remove` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.pages.archive` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.pages.create` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.pages.get` | 是 | 否 | `nelvi.organizations.read` |
| `compose.pages.list` | 是 | 否 | `nelvi.organizations.read` |
| `compose.pages.revisions` | 是 | 否 | `nelvi.organizations.read` |
| `compose.pages.seo.update` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.pages.update` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.publications.list` | 是 | 否 | `nelvi.organizations.manage` |
| `compose.publications.publish` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.publications.restore` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.publications.unpublish` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.sites.archive` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.sites.chrome.update` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.sites.create` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.sites.get` | 是 | 否 | `nelvi.organizations.read` |
| `compose.sites.list` | 是 | 否 | `nelvi.organizations.read` |
| `compose.sites.media.update` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.sites.project.assign` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.sites.templates.resolve` | 是 | 否 | `nelvi.organizations.read` |
| `compose.sites.templates.update` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.sites.theme.update` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.sites.update` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.submissions.delete` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.submissions.list` | 是 | 否 | `nelvi.organizations.manage` |
| `compose.templates.libraries.list` | 是 | 否 | `nelvi.organizations.read` |
| `compose.templates.libraries.update` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.templates.projects.create` | 否 | 否 | `nelvi.organizations.manage` |
| `compose.templates.revisions.list` | 是 | 否 | `nelvi.organizations.read` |
| `compose.templates.revisions.restore` | 否 | 否 | `nelvi.organizations.manage` |
| `entities.create` | 否 | 是 | — |
| `entities.delete` | 否 | 是 | — |
| `entities.get` | 是 | 是 | — |
| `entities.query` | 是 | 是 | — |
| `entities.update` | 否 | 是 | — |
| `files.archive.list` | 是 | 是 | — |
| `files.copy` | 否 | 是 | — |
| `files.delete` | 否 | 是 | — |
| `files.download.create` | 否 | 是 | — |
| `files.folder.create` | 否 | 是 | — |
| `files.grants.set` | 否 | 是 | — |
| `files.list` | 是 | 是 | — |
| `files.move` | 否 | 是 | — |
| `files.quota` | 是 | 否 | `nelvi.files.use` |
| `files.roots` | 是 | 是 | — |
| `files.shared.children` | 是 | 是 | — |
| `files.shares.set` | 否 | 是 | — |
| `files.shares.targets` | 是 | 是 | — |
| `files.stat` | 是 | 是 | — |
| `files.status` | 是 | 是 | — |
| `files.upload.create` | 否 | 是 | — |
| `files.versions.list` | 是 | 是 | — |
| `files.versions.restore` | 否 | 是 | — |
| `groups.create` | 否 | 否 | `nelvi.groups.manage` |
| `groups.delete` | 否 | 否 | `nelvi.groups.manage` |
| `groups.list` | 是 | 否 | `nelvi.groups.manage` |
| `groups.update` | 否 | 否 | `nelvi.groups.manage` |
| `jobs.cancel` | 否 | 是 | — |
| `jobs.clear-terminal` | 否 | 否 | `nelvi.jobs.manage` |
| `jobs.get` | 是 | 是 | — |
| `jobs.list` | 是 | 否 | `nelvi.jobs.read` |
| `jobs.remove` | 否 | 否 | `nelvi.jobs.manage` |
| `jobs.retry` | 否 | 否 | `nelvi.jobs.manage` |
| `jobs.status` | 是 | 否 | `nelvi.jobs.read` |
| `nar.addons.api.call` | 否 | 是 | — |
| `nar.addons.command.execute` | 否 | 是 | — |
| `nar.addons.list` | 是 | 否 | `nelvi.addons.read` |
| `nar.artifacts.capabilities` | 是 | 否 | `nelvi.bundles.read` |
| `nar.artifacts.inspect` | 是 | 否 | `nelvi.bundles.manage`, `nelvi.files.use` |
| `nar.artifacts.install` | 否 | 否 | `nelvi.bundles.manage`, `nelvi.files.use` |
| `nar.bundles.disable` | 否 | 否 | `nelvi.bundles.manage` |
| `nar.bundles.enable` | 否 | 否 | `nelvi.bundles.manage` |
| `nar.bundles.install` | 否 | 否 | `nelvi.bundles.manage`, `nelvi.files.use` |
| `nar.bundles.list` | 是 | 否 | `nelvi.bundles.read` |
| `nar.bundles.uninstall` | 否 | 否 | `nelvi.bundles.manage` |
| `nar.components.list` | 是 | 否 | `nelvi.bundles.read` |
| `nar.event-subscriptions.list` | 是 | 否 | `nelvi.background.read` |
| `nar.inbox.inspect` | 是 | 否 | `nelvi.bundles.manage` |
| `nar.inbox.install` | 否 | 否 | `nelvi.bundles.manage` |
| `nar.inbox.list` | 是 | 否 | `nelvi.bundles.manage` |
| `nar.installations.diagnose` | 是 | 否 | `nelvi.bundles.read` |
| `nar.installations.disable` | 否 | 否 | `nelvi.bundles.manage` |
| `nar.installations.enable` | 否 | 否 | `nelvi.bundles.manage` |
| `nar.installations.get` | 是 | 否 | `nelvi.bundles.read` |
| `nar.installations.list` | 是 | 否 | `nelvi.bundles.read` |
| `nar.installations.rollback` | 否 | 否 | `nelvi.bundles.manage` |
| `nar.installations.uninstall` | 否 | 否 | `nelvi.bundles.manage` |
| `nar.native-images.list` | 是 | 否 | `nelvi.bundles.manage` |
| `nar.native-install-jobs.list` | 是 | 否 | `nelvi.bundles.manage` |
| `nar.schedules.list` | 是 | 否 | `nelvi.background.read` |
| `nar.services.config.get` | 是 | 否 | `nelvi.organizations.read` |
| `nar.services.config.set` | 否 | 否 | `nelvi.organizations.manage` |
| `nar.services.inspect` | 是 | 否 | `nelvi.background.read` |
| `nar.services.list` | 是 | 否 | `nelvi.background.read` |
| `nar.services.logs` | 是 | 否 | `nelvi.platform.manage` |
| `nar.services.restart` | 否 | 否 | `nelvi.platform.manage` |
| `nar.services.secrets.bind` | 否 | 否 | `nelvi.organizations.manage`, `nelvi.secrets.manage` |
| `nar.services.secrets.bindings` | 是 | 否 | `nelvi.organizations.read`, `nelvi.secrets.read` |
| `nar.services.start` | 否 | 否 | `nelvi.platform.manage` |
| `nar.services.stop` | 否 | 否 | `nelvi.platform.manage` |
| `nar.workers.list` | 是 | 否 | `nelvi.background.read` |
| `nar.workers.start` | 否 | 是 | — |
| `network.audit.list` | 是 | 否 | `nelvi.network.read` |
| `network.request` | 否 | 是 | — |
| `network.status` | 是 | 否 | `nelvi.network.read` |
| `organizations.archive` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.assignments.list` | 是 | 否 | `nelvi.organizations.manage` |
| `organizations.branding.get` | 是 | 否 | `nelvi.organizations.read` |
| `organizations.branding.update` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.bundles.assign` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.bundles.audience.set` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.bundles.list` | 是 | 否 | `nelvi.organizations.read` |
| `organizations.bundles.unassign` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.create` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.delete` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.domains.access.update` | 否 | 否 | — |
| `organizations.domains.audience.options` | 是 | 否 | — |
| `organizations.domains.available-for-compose` | 是 | 否 | — |
| `organizations.domains.delegations.list` | 是 | 否 | — |
| `organizations.domains.delegations.set` | 否 | 否 | — |
| `organizations.domains.delete` | 否 | 否 | — |
| `organizations.domains.list` | 是 | 否 | — |
| `organizations.domains.save` | 否 | 否 | — |
| `organizations.domains.verify` | 否 | 否 | — |
| `organizations.groups.create` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.groups.delete` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.groups.list` | 是 | 否 | `nelvi.organizations.read` |
| `organizations.groups.update` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.hierarchy` | 是 | 否 | `nelvi.organizations.read` |
| `organizations.list` | 是 | 否 | `nelvi.organizations.read` |
| `organizations.me` | 是 | 否 | `nelvi.organizations.read` |
| `organizations.migration.report` | 是 | 否 | `nelvi.organizations.manage` |
| `organizations.move` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.path` | 是 | 否 | `nelvi.organizations.read` |
| `organizations.permissions.list` | 是 | 否 | `nelvi.organizations.read` |
| `organizations.restore` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.storage.list` | 是 | 否 | `nelvi.organizations.read` |
| `organizations.storage.set` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.update` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.users.assignment.update` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.users.create` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.users.delete` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.users.list` | 是 | 否 | `nelvi.organizations.manage` |
| `organizations.users.password` | 否 | 否 | `nelvi.organizations.manage` |
| `organizations.users.update` | 否 | 否 | `nelvi.organizations.manage` |
| `permissions.catalog` | 是 | 否 | `nelvi.groups.manage` |
| `registry.reload` | 否 | 否 | `nelvi.registry.reload` |
| `registry.snapshot` | 是 | 否 | `nelvi.registry.read` |
| `repositories.add` | 否 | 否 | `nelvi.repositories.manage` |
| `repositories.catalog` | 是 | 否 | `nelvi.repositories.read` |
| `repositories.install` | 否 | 否 | `nelvi.repositories.manage` |
| `repositories.list` | 是 | 否 | `nelvi.repositories.read` |
| `repositories.refresh` | 否 | 否 | `nelvi.repositories.manage` |
| `repositories.remove` | 否 | 否 | `nelvi.repositories.manage` |
| `repositories.sync-status` | 是 | 否 | `nelvi.repositories.read` |
| `repositories.trust-key` | 否 | 否 | `nelvi.repositories.manage` |
| `repositories.trust-policy` | 否 | 否 | `nelvi.repositories.manage` |
| `repositories.untrust-key` | 否 | 否 | `nelvi.repositories.manage` |
| `runtime.native.admin.action` | 否 | 否 | `nelvi.runtime.manage` |
| `runtime.native.admin.diagnostics` | 是 | 否 | `nelvi.runtime.manage` |
| `runtime.native.admin.diagnostics.raw` | 是 | 否 | `nelvi.runtime.manage`, `nelvi.platform.manage` |
| `runtime.native.quota.get` | 是 | 否 | `nelvi.runtime.manage` |
| `runtime.native.quota.set` | 否 | 否 | `nelvi.runtime.manage` |
| `runtime.providers.list` | 是 | 否 | `nelvi.runtime.use` |
| `runtime.providers.resolve` | 是 | 否 | `nelvi.runtime.use` |
| `runtime.sessions.attach` | 否 | 否 | `nelvi.runtime.use` |
| `runtime.sessions.create` | 否 | 否 | `nelvi.runtime.use` |
| `runtime.sessions.get` | 是 | 否 | `nelvi.runtime.use` |
| `runtime.sessions.list` | 是 | 否 | `nelvi.runtime.use` |
| `runtime.sessions.resize` | 否 | 否 | `nelvi.runtime.use` |
| `runtime.sessions.start` | 否 | 否 | `nelvi.runtime.use` |
| `runtime.sessions.suspend` | 否 | 否 | `nelvi.runtime.use` |
| `runtime.sessions.terminate` | 否 | 否 | `nelvi.runtime.use` |
| `schemas.get` | 是 | 否 | `nelvi.registry.read` |
| `schemas.list` | 是 | 否 | `nelvi.registry.read` |
| `secrets.audit.list` | 是 | 否 | `nelvi.secrets.read`, `nelvi.audit.read` |
| `secrets.create` | 否 | 否 | `nelvi.secrets.manage` |
| `secrets.delete` | 否 | 否 | `nelvi.secrets.manage` |
| `secrets.list` | 是 | 否 | `nelvi.secrets.read` |
| `secrets.rotate` | 否 | 否 | `nelvi.secrets.manage` |
| `secrets.status` | 是 | 否 | `nelvi.secrets.read` |
| `secrets.update` | 否 | 否 | `nelvi.secrets.manage` |
| `service-accounts.create` | 否 | 否 | `nelvi.serviceAccounts.manage` |
| `service-accounts.delete` | 否 | 否 | `nelvi.serviceAccounts.manage` |
| `service-accounts.list` | 是 | 否 | `nelvi.serviceAccounts.manage` |
| `service-accounts.update` | 否 | 否 | `nelvi.serviceAccounts.manage` |
| `sessions.list` | 是 | 否 | `nelvi.sessions.manage` |
| `sessions.revoke` | 否 | 否 | `nelvi.sessions.manage` |
| `sessions.revoke-all` | 否 | 否 | `nelvi.sessions.manage` |
| `settings.get` | 是 | 是 | — |
| `settings.update` | 否 | 是 | — |
| `storage.accessible.list` | 是 | 否 | `nelvi.files.use` |
| `storage.assignments.create` | 否 | 否 | `nelvi.organizations.manage` |
| `storage.assignments.list` | 是 | 否 | `nelvi.organizations.read` |
| `storage.assignments.options` | 是 | 否 | `nelvi.organizations.read` |
| `storage.assignments.revoke` | 否 | 否 | `nelvi.organizations.manage` |
| `storage.groups.delete` | 否 | 否 | `nelvi.organizations.manage` |
| `storage.groups.list` | 是 | 否 | `nelvi.organizations.read` |
| `storage.groups.save` | 否 | 否 | `nelvi.organizations.manage` |
| `storage.groups.source.add` | 否 | 否 | `nelvi.organizations.manage` |
| `storage.groups.source.remove` | 否 | 否 | `nelvi.organizations.manage` |
| `storage.primary.list` | 是 | 否 | `nelvi.organizations.read` |
| `storage.primary.set` | 否 | 否 | `nelvi.organizations.manage` |
| `storage.sources.delete` | 否 | 否 | `nelvi.organizations.manage` |
| `storage.sources.groupable` | 是 | 否 | `nelvi.organizations.read` |
| `storage.sources.list` | 是 | 否 | `nelvi.organizations.read` |
| `storage.sources.save` | 否 | 否 | `nelvi.organizations.manage` |
| `storage.sources.test` | 否 | 否 | `nelvi.organizations.manage` |
| `system.activity.snapshot` | 是 | 否 | `nelvi.system.read` |
| `system.api.describe` | 是 | 否 | — |
| `system.cluster` | 是 | 否 | `nelvi.system.read` |
| `system.health.probe` | 是 | 否 | `nelvi.system.read` |
| `system.info` | 是 | 否 | `nelvi.system.read` |
| `system.observability` | 是 | 否 | `nelvi.system.read` |
| `system.performance.snapshot` | 是 | 否 | `nelvi.system.read` |
| `system.performance.subscribe` | 是 | 否 | `nelvi.system.read` |
| `system.performance.unsubscribe` | 是 | 否 | `nelvi.system.read` |
| `system.ping` | 是 | 否 | — |
| `system.recovery` | 是 | 否 | `nelvi.system.read` |
| `system.tests.catalog` | 是 | 否 | `nelvi.system.read` |
| `system.tests.run` | 是 | 否 | `nelvi.system.read` |
| `terminal.session.action.respond` | 否 | 是 | — |
| `terminal.session.close` | 否 | 是 | — |
| `terminal.session.open` | 否 | 是 | — |
| `terminal.session.resize` | 否 | 是 | — |
| `terminal.session.restore` | 否 | 是 | — |
| `terminal.session.write` | 否 | 是 | — |
| `tokens.create` | 否 | 否 | `nelvi.tokens.manage` |
| `tokens.list` | 是 | 否 | `nelvi.tokens.manage` |
| `tokens.revoke` | 否 | 否 | `nelvi.tokens.manage` |
| `users.create` | 否 | 否 | `nelvi.users.manage` |
| `users.delete` | 否 | 否 | `nelvi.users.manage` |
| `users.list` | 是 | 否 | `nelvi.users.manage` |
| `users.organization.move` | 否 | 否 | `nelvi.users.manage` |
| `users.organizations.list` | 是 | 否 | `nelvi.users.manage` |
| `users.password` | 否 | 否 | `nelvi.users.manage` |
| `users.update` | 否 | 否 | `nelvi.users.manage` |
| `wallpapers.unsplash.search` | 是 | 否 | `nelvi.settings.read` |
| `wallpapers.unsplash.select` | 否 | 否 | `nelvi.settings.write` |
| `wallpapers.unsplash.status` | 是 | 否 | `nelvi.settings.read` |
<!-- END GENERATED:CORE-APP-METHODS -->

源代码出处（内部单体仓库）：`src/backend/internal/server/method_registry.go`、`src/backend/internal/server/server.go`。

### Core 的发行版标识

`system.info` 仍需要 `nelvi.system.read` 权限。其 `releaseType` 是编译进去的源代码声明（`DEV`、`Beta Preview`、`Beta` 或 `Stable`）；`buildMode` 是实际编译的模式（`DEV` 或 `MAIN`）。`implementation` 字段标识由源代码发行系列选定的、已编译的发行实现配置（例如 `v1`）。它们都不是授权许可，也不是运行时功能开关。`version` 和 `installedVersion` 标识正在运行的 Core 二进制文件。Stable 构建必须使用 MAIN。`edition` 字段是当前生效的安装版本（`basic` 或 `enterprise`），与构建模式和服务授权无关。Basic 恰好有一个组织（现有的根组织）；`organizations.create` 会以 `BASIC_ORGANIZATION_LIMIT` 拒绝创建更多组织。`organizations.hierarchy` 也会返回 `edition`。版本更换属于主机管理操作，而不是通过应用 API 进行的更改。

当主机配置关闭了实验性的 Native Runtime 时，`nativeRuntime` 为 `false`；此时应用会隐藏其 Native Runtime 界面。它只是显示提示，而不是授权。

### 开发者控制台（仅限 DEV 构建）

Workspace 开发者控制台由获得授权的技术管理员在 Basic Workspace 或 Enterprise Admin Workspace 中，通过命令面板或 Ctrl+Shift+F12 打开。它提供 Console、Network、Runtime & Apps、App Inspector、Events、Performance、Security、Storage、Commands 和 Build 视图。它检查的是当前 Workspace 和逻辑组件树，而不是浏览器 DOM 或任意的访客内存。诊断记录是有限的元数据；不包含访问凭据、访客状态值和请求负载。关闭控制台即可释放其订阅。

`developer.access` 和 `developer.logs.stream` 是私有的 Workspace 方法，不是应用或 NService API。它们需要 `nelvi.system.read` 和技术管理员权限，并且在 MAIN 构建中不会注册。即使拥有管理员身份，Enterprise Consumer Workspace 也无法使用这些方法。不要将它们加入应用权限，也不要用于应用诊断。常规的管理诊断与 DEV/MAIN 无关。若要更改编译的构建模式，请使用主机管理器，而不是应用设置。
