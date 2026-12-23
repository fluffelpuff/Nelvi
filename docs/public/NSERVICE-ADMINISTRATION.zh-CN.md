[English](NSERVICE-ADMINISTRATION.md) · [Deutsch](NSERVICE-ADMINISTRATION.de.md) · **简体中文**

# Nelvi 1.0.0 – NService 管理

NService 通过现有的 **Admin Center** 集中管理。后台管理（`nelvi.background`）仅用于观察活动、运行状态、健康状况和工作进程（worker）活动。它不包含任何 NService 管理控制操作，也不拥有 `nelvi.platform.manage` 应用权限。

## Admin Center

NService 区域在 Admin Center 中向平台管理员显示。它使用现有的 Core 和 NAR 接口：

- `nar.artifacts.install` 和现有的 NAR 存储，用于安装和更新 `.nservice` 制品；
- `nar.installations.enable`、`nar.installations.disable`、`nar.installations.rollback` 和 `nar.installations.uninstall`，用于软件包生命周期；
- `organizations.bundles.assign` 和 `organizations.bundles.unassign`，用于组织分配；
- `nar.services.start`、`nar.services.stop` 和 `nar.services.restart`，用于服务实例；
- `nar.services.inspect` 和 `nar.services.logs`，用于诊断；
- `nar.services.config.get` 和 `nar.services.config.set`，用于现有的类型化服务配置；
- `nar.services.secrets.bindings`、`nar.services.secrets.bind` 和 `secrets.list`，用于已声明的、与组织相关的密钥别名。

不会引入任何额外的服务存储、配置系统、密钥存储、RPC 传输或文件系统。

## 组织访问

平台管理员可以跨组织管理服务实例及其配置。服务软件包集（bundle）仍通过现有的组织软件包集机制分配给组织。服务只能在已分配并启用其软件包集的组织中启动。

普通组织管理员仍限于其现有的组织分支。通过 `secrets.list` 跨组织列出密钥仅允许平台管理员执行，并且仍只返回密钥元数据，绝不返回密钥值。

## 后台管理

`nelvi.background` 显示服务活动和状态信息。启动、停止、重启、软件包安装、配置、密钥分配、更新和回滚只能在 Admin Center 中执行。

## 持久的启动与停止意图

服务运行时管理器区分当前的容器状态（`state`）和管理员期望的状态（`desiredState`）。期望状态为 `running` 或 `stopped`，并通过现有的 Core 状态 API 返回。

管理员执行的停止操作会持久保存在**现有的 Core 设置存储**中。因此，自动启动的组织服务在 Core 重启后**不会**被意外重新激活。只有显式的管理操作“启动”或“重启”才会解除停止状态。自动的应用依赖启动和协调（reconciliation）周期都会遵守管理员设定的停止状态。

如果在部署过程中执行停止，正在进行的部署会被中止，服务令牌立即失效，最终的容器停止操作会排在可能仍在收尾的部署之后串行执行。Docker 运行时仍使用现有的优雅停止机制。Core 在自身常规重启时不会停止所有仍在运行的 Docker 容器；它们的期望状态会在下次启动时重新协调。

这一实现不需要单独的 NService 数据库，也不需要第二个生命周期管理器。实际的 Docker 隔离仍需在真实的目标安装中检查。

## 参考服务

`src/examples/nservice/{profile,documents,workflow}` 下的新源项目都是完整的 NDK 项目。它们演示了与组织相关的配置和密钥绑定、使用传输票据（transfer ticket）的现有 File Service、由 Core 中转的服务 RPC、通知、事件，以及一个通过现有 PHP NAR 工作进程运行时处理的示例任务。这些项目不会被自动安装。生成的参考制品未签名，在基于信任的安装之前必须使用 NDK 进行签名。控制只在 Admin Center 中进行；`nelvi.background` 保持只读。
