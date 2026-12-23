[English](README.md) · [Deutsch](README.de.md) · **简体中文**

# Nelvi NService 参考集成

三个完整的 `.nservice` 源项目，均使用**现有的** Nelvi NDK 源约定构建。不引入任何新的 Core API、存储系统、RPC 传输、密钥存储、文件传输或工作队列。

## 项目与能力

1. `profile` — 带类型的组织配置、服务自有数据以及可选的组织密钥绑定。
2. `documents` — 规范的、按软件包集划分范围的 File Service 上传/下载/版本票据，以及事件发送。
3. `workflow` — 由 Core 中转的服务间 RPC、带命名空间的事件、通知以及现有的 PHP NAR 工作队列。

这三个都是 `node` 容器服务；`workflow` 还另外嵌入了一个 PHP NAR 工作进程。它们原样使用由 NDK 生成的 Node SDK。

## 本地构建（已安装 NDK）

```sh
for service in profile documents workflow; do
  (cd "$service" && node --test test/*.test.mjs && ndk validate . && ndk build)
done
```

制品会写入各项目的 `dist/` 目录；发布 ZIP 中也包含这些**未签名**的参考制品以供检查。在导入生产环境之前，请使用现有的 `ndk sign` 命令为制品签名，并在 Core 中配置相应的发布者信任。

## 安装与组织

请使用 **Admin Center**，而不是 Background 应用。先安装并启用 `profile` 和 `documents`，然后安装 `workflow`。通过现有的 NAR 组织管理将三者分配给同一个组织。按需配置 `profile.label`、`documents.max-note-bytes` 和 `workflow.workflow-name`。可选择将 `profile` 的 `integration.token` 别名绑定到现有的组织密钥；示例 API 绝不会暴露其值。workflow 有意设置了两个显式的服务依赖，不能调用未声明的方法。

调用这些 API 时，发起调用的应用或管理员必须持有特定于方法的权限；仅仅安装它们并不等于授权。工作进程的执行还需要现有的 Core PHP 工作进程运行时。

## 端到端场景

通过一个已获授权的应用或 Core 集成，以 `{"name":"demo","content":"Hello"}` 调用 `org.example.workflow.run`。它会调用 `org.example.profile.describe`，通过 `org.example.documents.save` 保存一条笔记，发布 `org.example.workflow.completed` 事件，并创建一条通知。以 `{"name":"demo"}` 调用 `org.example.documents.read` 会通过 File Service 下载票据读取该笔记。以 `{"reference":"demo"}` 调用 `org.example.workflow.queue-receipt` 会异步启动已声明的 NAR PHP 工作进程。在 Background 中观察服务和工作进程的活动；在 Admin Center 中进行更改。

这些是开发参考，而不是可用的 SMTP 集成或应用界面。它们不会自动安装到 Nelvi 发行版中。真实的 Docker 网络、发布者信任和用户授权必须在运行中的 Nelvi 安装上验证。
